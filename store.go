package main

import (
	"encoding/json"
	"os"
	"sort"
	"sync"
	"time"
)

const (
	maxSamples = 8640 // 12h at 5s
	maxEvents  = 300
	savePoints = 720 // persisted history (~1h at 5s)
)

type Store struct {
	mu  sync.RWMutex
	cfg *Config

	router    RouterInfo
	wans      map[string]*WANState
	wansOrder []string
	series    []Sample
	events    []Event
	insights  []Insight
	balance   BalanceState
	started   time.Time
	nextID    int64
	lastSave  time.Time
	dirty     bool
}

func NewStore(c *Config) *Store {
	s := &Store{
		cfg:     c,
		wans:    map[string]*WANState{},
		started: time.Now(),
		balance: BalanceState{Buckets: map[string]int{}, Weights: map[string]float64{}},
	}
	s.Load()
	return s
}

func (s *Store) Router() RouterInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.router
}

func (s *Store) SetRouter(r RouterInfo) {
	s.mu.Lock()
	s.router = r
	s.dirty = true
	s.mu.Unlock()
}

func (s *Store) WAN(id string) *WANState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if w, ok := s.wans[id]; ok {
		cp := *w
		return &cp
	}
	return nil
}

func (s *Store) WANs() []WANState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.wansLocked()
}

func (s *Store) wansLocked() []WANState {
	out := make([]WANState, 0, len(s.wansOrder))
	for _, id := range s.wansOrder {
		if w, ok := s.wans[id]; ok {
			out = append(out, *w)
		}
	}
	return out
}

// SetWANs merges fresh runtime data with configured WANs, creating unknown
// entries so the UI can show a WAN that has not been probed yet.
func (s *Store) SetWANs(list []WANState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	seen := map[string]bool{}
	for _, w := range list {
		cp := w
		if old, ok := s.wans[w.ID]; ok {
			cp.RxTotal = old.RxTotal
			cp.TxTotal = old.TxTotal
		}
		s.wans[w.ID] = &cp
		seen[w.ID] = true
	}
	order := make([]string, 0, len(s.wans))
	for id := range s.wans {
		order = append(order, id)
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	// Keep configured order first.
	cfg := s.cfg.Snapshot()
	ordered := []string{}
	used := map[string]bool{}
	for _, wc := range cfg.WANs {
		if seen[wc.ID] {
			ordered = append(ordered, wc.ID)
			used[wc.ID] = true
		}
	}
	for _, id := range order {
		if !used[id] {
			ordered = append(ordered, id)
		}
	}
	s.wansOrder = ordered
	s.dirty = true
}

func (s *Store) AddSample(sm Sample) {
	s.mu.Lock()
	s.series = append(s.series, sm)
	if len(s.series) > maxSamples {
		s.series = s.series[len(s.series)-maxSamples:]
	}
	s.dirty = true
	s.mu.Unlock()
}

func (s *Store) AddEvent(ev Event) {
	s.mu.Lock()
	s.nextID++
	ev.ID = s.nextID
	ev.T = time.Now().Unix()
	s.events = append(s.events, ev)
	if len(s.events) > maxEvents {
		s.events = s.events[len(s.events)-maxEvents:]
	}
	s.dirty = true
	s.mu.Unlock()
}

func (s *Store) Events() []Event {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Event, len(s.events))
	copy(out, s.events)
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func (s *Store) SetInsights(in []Insight) {
	s.mu.Lock()
	s.insights = in
	s.dirty = true
	s.mu.Unlock()
}

func (s *Store) Insights() []Insight {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Insight, len(s.insights))
	copy(out, s.insights)
	return out
}

func (s *Store) Balance() BalanceState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b := s.balance
	b.Buckets = map[string]int{}
	for k, v := range s.balance.Buckets {
		b.Buckets[k] = v
	}
	b.Weights = map[string]float64{}
	for k, v := range s.balance.Weights {
		b.Weights[k] = v
	}
	return b
}

func (s *Store) SetBalance(b BalanceState) {
	s.mu.Lock()
	s.balance = b
	s.dirty = true
	s.mu.Unlock()
}

func (s *Store) seriesLocked(n int) []Sample {
	if n <= 0 || n > len(s.series) {
		n = len(s.series)
	}
	out := make([]Sample, n)
	copy(out, s.series[len(s.series)-n:])
	return out
}

// Snapshot builds the payload sent to the dashboard.
func (s *Store) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	wans := s.wansLocked()
	tot := Totals{WANs: len(wans)}
	for _, w := range wans {
		tot.RxMbps += w.RxMbps
		tot.TxMbps += w.TxMbps
		if w.Status == "up" || w.Status == "degraded" {
			tot.WANsUp++
		}
	}

	pts := s.seriesLocked(180)
	sv := SeriesView{T: make([]int64, 0, len(pts)), WAN: map[string]map[string][]float64{}}
	for _, w := range wans {
		sv.WAN[w.ID] = map[string][]float64{"lat": {}, "loss": {}, "rx": {}, "tx": {}, "health": {}}
	}
	for _, p := range pts {
		sv.T = append(sv.T, p.T)
		for _, w := range wans {
			ws := p.WAN[w.ID]
			sv.WAN[w.ID]["lat"] = append(sv.WAN[w.ID]["lat"], round1(ws.Lat))
			sv.WAN[w.ID]["loss"] = append(sv.WAN[w.ID]["loss"], round1(ws.Loss))
			sv.WAN[w.ID]["rx"] = append(sv.WAN[w.ID]["rx"], round1(ws.Rx))
			sv.WAN[w.ID]["tx"] = append(sv.WAN[w.ID]["tx"], round1(ws.Tx))
			sv.WAN[w.ID]["health"] = append(sv.WAN[w.ID]["health"], round1(ws.Health))
		}
	}

	evs := make([]Event, len(s.events))
	copy(evs, s.events)
	for i, j := 0, len(evs)-1; i < j; i, j = i+1, j-1 {
		evs[i], evs[j] = evs[j], evs[i]
	}
	if len(evs) > 60 {
		evs = evs[:60]
	}

	ins := make([]Insight, len(s.insights))
	copy(ins, s.insights)

	return Snapshot{
		Router:   s.router,
		WANs:     wans,
		Totals:   tot,
		Series:   sv,
		Events:   evs,
		Insights: ins,
		Balance:  s.balance,
		Config:   s.cfg.Public(),
		Score:    networkScore(wans),
		Now:      time.Now().Unix(),
		Uptime:   int64(time.Since(s.started).Seconds()),
	}
}

func round1(f float64) float64 {
	return float64(int(f*10+0.5)) / 10
}

// networkScore is the weighted average health of all WANs, capped by the
// number of healthy uplinks so a total outage always reads as critical.
func networkScore(wans []WANState) int {
	if len(wans) == 0 {
		return 0
	}
	sum, weight := 0.0, 0.0
	up := 0
	for _, w := range wans {
		wgt := w.Weight
		if wgt <= 0 {
			wgt = 1
		}
		sum += w.Health * wgt
		weight += wgt
		if w.Status == "up" {
			up++
		}
	}
	score := sum / weight
	if up == 0 {
		return 0
	}
	if score < 1 {
		score = 1
	}
	return int(score + 0.5)
}

type persistFile struct {
	Version int          `json:"version"`
	SavedAt int64        `json:"saved_at"`
	Series  []Sample     `json:"series"`
	Events  []Event      `json:"events"`
	Balance BalanceState `json:"balance"`
}

func (s *Store) Load() {
	b, err := os.ReadFile(s.cfg.StatePath)
	if err != nil {
		return
	}
	var pf persistFile
	if json.Unmarshal(b, &pf) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.series = pf.Series
	s.events = pf.Events
	if pf.Balance.Buckets != nil {
		s.balance = pf.Balance
	}
	for _, e := range pf.Events {
		if e.ID > s.nextID {
			s.nextID = e.ID
		}
	}
}

func (s *Store) SaveIfDue(force bool) error {
	s.mu.RLock()
	due := force || (time.Since(s.lastSave) > time.Duration(s.cfg.Snapshot().SaveSeconds)*time.Second)
	dirty := s.dirty
	var pf persistFile
	if due && dirty {
		pf = persistFile{
			Version: 1,
			SavedAt: time.Now().Unix(),
			Series:  s.seriesLocked(savePoints),
			Events:  append([]Event(nil), s.events...),
			Balance: s.balance,
		}
	}
	s.mu.RUnlock()
	if !due || !dirty {
		return nil
	}
	b, err := json.Marshal(&pf)
	if err != nil {
		return err
	}
	tmp := s.cfg.StatePath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.cfg.StatePath); err != nil {
		return err
	}
	s.mu.Lock()
	s.lastSave = time.Now()
	s.dirty = false
	s.mu.Unlock()
	return nil
}
