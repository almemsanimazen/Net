package main

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type ifCounter struct {
	rx, tx uint64
	t      time.Time
}

type probeState struct {
	lat     float64
	loss    float64
	jitter  float64
	rawLat  float64
	rawLoss float64
	at      time.Time
	ok      bool
}

type Monitor struct {
	cfg *Config
	ros *ROSClient
	st  *Store
	wm  *WANManager
	ai  *AIEngine

	mu        sync.Mutex
	counters  map[string]ifCounter
	probes    map[string]probeState
	smooth    map[string][2]float64
	badCount  map[string]int
	flaps     map[string][]int64
	lastStat  map[string]string
	lastProbe time.Time

	routerDown bool
	detected   bool
	stop       chan struct{}
}

func NewMonitor(c *Config, r *ROSClient, st *Store) *Monitor {
	return &Monitor{
		cfg:      c,
		ros:      r,
		st:       st,
		counters: map[string]ifCounter{},
		probes:   map[string]probeState{},
		smooth:   map[string][2]float64{},
		badCount: map[string]int{},
		flaps:    map[string][]int64{},
		lastStat: map[string]string{},
		stop:     make(chan struct{}),
	}
}

func (m *Monitor) SetWANManager(w *WANManager) { m.wm = w }
func (m *Monitor) SetAI(a *AIEngine)           { m.ai = a }

func (m *Monitor) Run() {
	// First cycle immediately so the dashboard has data right after boot.
	m.poll()
	m.probeAll()
	go m.probeLoop()
	go m.saveLoop()

	for {
		cfg := m.cfg.Snapshot()
		start := time.Now()
		select {
		case <-m.stop:
			return
		case <-time.After(time.Duration(cfg.PollSeconds) * time.Second):
		}
		m.poll()
		_ = start
	}
}

func (m *Monitor) probeLoop() {
	for {
		cfg := m.cfg.Snapshot()
		select {
		case <-m.stop:
			return
		case <-time.After(time.Duration(cfg.ProbeSeconds) * time.Second):
			m.probeAll()
		}
	}
}

func (m *Monitor) saveLoop() {
	for {
		select {
		case <-m.stop:
			return
		case <-time.After(60 * time.Second):
			_ = m.st.SaveIfDue(false)
		}
	}
}

func (m *Monitor) probeAll() {
	cfg := m.cfg.Snapshot()
	if len(cfg.WANs) == 0 {
		return
	}
	var wg sync.WaitGroup
	for _, w := range cfg.WANs {
		wg.Add(1)
		go func(w WANConfig) {
			defer wg.Done()
			count := cfg.ProbeCount
			res := m.ros.Ping(w.Iface, w.Probe, count)
			ps := probeState{
				lat:     res.Avg,
				loss:    res.Loss,
				rawLat:  res.Avg,
				rawLoss: res.Loss,
				at:      time.Now(),
				ok:      res.Received > 0,
			}
			if res.Jitter > 0 {
				ps.jitter = res.Jitter
			} else if res.Max > res.Min {
				ps.jitter = res.Max - res.Min
			}
			m.mu.Lock()
			if res.Err {
				// The router itself was unreachable: report a failed probe but
				// keep the quality average so recovery is instant.
				ps.lat, ps.loss = 100, 100
			} else {
				prev, seen := m.smooth[w.ID]
				if !seen {
					prev = [2]float64{ps.lat, ps.loss}
				} else {
					prev[0] = prev[0]*0.6 + ps.lat*0.4
					prev[1] = prev[1]*0.6 + ps.loss*0.4
				}
				m.smooth[w.ID] = prev
				ps.lat, ps.loss = prev[0], prev[1]
			}
			m.probes[w.ID] = ps
			m.mu.Unlock()
		}(w)
	}
	wg.Wait()
	m.mu.Lock()
	m.lastProbe = time.Now()
	m.mu.Unlock()
}

func (m *Monitor) poll() {
	cfg := m.cfg.Snapshot()
	start := time.Now()

	// 1. Router resources
	res, err := m.ros.GetOne("system/resource")
	if err != nil {
		m.handleRouterError(err)
		m.st.SetRouter(RouterInfo{Reachable: false, LastError: err.Error(), Updated: time.Now()})
		m.ai.Analyze()
		return
	}
	m.routerDown = false
	ident, _ := m.ros.GetOne("system/identity")
	health, _ := m.ros.List("system/health")

	ri := m.st.Router()
	ri.Name = ms(ident, "name")
	if ri.Name == "" {
		ri.Name = "MikroTik"
	}
	ri.Model = ms(res, "board-name")
	if ri.Model == "" {
		ri.Model = ms(res, "platform")
	}
	ri.Version = ms(res, "version")
	ri.Uptime = ms(res, "uptime")
	ri.Arch = ms(res, "architecture-name")
	ri.CPU = mf(res, "cpu-load")
	total := mf(res, "total-memory")
	free := mf(res, "free-memory")
	ri.MemTotal = total / (1024 * 1024)
	ri.MemUsed = (total - free) / (1024 * 1024)
	ri.Temp = parseTemp(health)
	ri.Reachable = true
	ri.LastError = ""
	ri.Updated = time.Now()
	_, _, rtt := m.ros.Status()
	ri.LatencyMS = rtt

	// 2. Interfaces and counters
	ifaces, err := m.ros.List("interface")
	if err != nil {
		m.handleRouterError(err)
		return
	}
	now := time.Now()
	rates := map[string][2]float64{}
	m.mu.Lock()
	for _, it := range ifaces {
		name := ms(it, "name")
		rx := uint64(mf(it, "rx-byte"))
		tx := uint64(mf(it, "tx-byte"))
		if prev, ok := m.counters[name]; ok {
			dt := now.Sub(prev.t).Seconds()
			if dt > 0.5 {
				var drx, dtx float64
				if rx >= prev.rx {
					drx = float64(rx - prev.rx)
				}
				if tx >= prev.tx {
					dtx = float64(tx - prev.tx)
				}
				rates[name] = [2]float64{drx * 8 / 1e6 / dt, dtx * 8 / 1e6 / dt}
			}
		}
		m.counters[name] = ifCounter{rx: rx, tx: tx, t: now}
	}
	m.mu.Unlock()

	ifaceByName := map[string]map[string]any{}
	for _, it := range ifaces {
		ifaceByName[ms(it, "name")] = it
	}

	// 3. Routes, addresses, DHCP
	routes, _ := m.ros.List("ip/route")
	addrs, _ := m.ros.List("ip/address")
	dhcps, _ := m.ros.List("ip/dhcp-client")

	// 4. Auto-detect WANs on first run
	if len(cfg.WANs) == 0 && !m.detected {
		if wans := detectWANs(routes, ifaces); len(wans) > 0 {
			m.cfg.Mutate(func(c *Config) { c.WANs = wans })
			_ = m.cfg.Save()
			m.detected = true
			cfg = m.cfg.Snapshot()
			m.st.AddEvent(Event{Severity: "info", Category: "system", Title: "تم اكتشاف خطوط الإنترنت تلقائياً",
				Detail: fmt.Sprintf("عدد الخطوط: %d", len(wans))})
		}
	}

	// 5. Build WAN runtime states
	states := make([]WANState, 0, len(cfg.WANs))
	for _, wc := range cfg.WANs {
		w := WANState{
			ID: wc.ID, Name: wc.Name, Iface: wc.Iface, Probe: wc.Probe,
			Weight: wc.Weight, Capacity: wc.Capacity, Status: "unknown", Health: 95, Enabled: true,
		}
		it := ifaceByName[wc.Iface]
		if it != nil {
			w.Enabled = !mb(it, "disabled")
			if !mb(it, "running") {
				w.Status = "down"
			}
		} else {
			w.Status = "down"
			w.Enabled = false
		}

		// IP address
		for _, a := range addrs {
			if ms(a, "interface") == wc.Iface && !mb(a, "disabled") {
				ad := ms(a, "address")
				if strings.Contains(ad, ".") && !strings.HasPrefix(ad, "127.") {
					w.IP = strings.Split(ad, "/")[0]
					break
				}
			}
		}

		// DHCP gateway
		dhcpGW := ""
		for _, d := range dhcps {
			if ms(d, "interface") == wc.Iface && ms(d, "status") == "bound" {
				dhcpGW = ms(d, "gateway")
				if w.IP == "" {
					w.IP = strings.Split(ms(d, "address"), "/")[0]
				}
			}
		}

		// Gateway resolution and route check
		gw := wc.Gateway
		if gw == "" {
			gw = dhcpGW
		}
		hasRoute := false
		for _, rt := range routes {
			if mb(rt, "disabled") || !mb(rt, "active") || ms(rt, "dst-address") != "0.0.0.0/0" {
				continue
			}
			rgw := ms(rt, "gateway")
			imm := ms(rt, "immediate-gw")
			matches := (gw != "" && (rgw == gw || strings.HasPrefix(imm, gw))) ||
				strings.Contains(imm, wc.Iface) || rgw == wc.Iface
			if matches {
				hasRoute = true
				if gw == "" && rgw != "" && !strings.Contains(rgw, "%") {
					gw = strings.Split(rgw, ",")[0]
				}
			}
			if ms(rt, "routing-table") == wc.Table && mb(rt, "active") {
				hasRoute = true
			}
		}
		w.Gateway = gw
		w.HasRoute = hasRoute
		if w.Enabled && !hasRoute && w.Status != "down" {
			w.Status = "degraded"
		}

		// Counters
		if it != nil {
			w.RxTotal = uint64(mf(it, "rx-byte"))
			w.TxTotal = uint64(mf(it, "tx-byte"))
		}
		if r, ok := rates[wc.Iface]; ok {
			w.RxMbps, w.TxMbps = r[0], r[1]
		}

		// Probe
		m.mu.Lock()
		ps, hasProbe := m.probes[wc.ID]
		bad := m.badCount[wc.ID]
		m.mu.Unlock()
		if hasProbe && time.Since(ps.at) < 3*time.Minute {
			w.Latency = round1(ps.lat)
			w.Loss = round1(ps.loss)
			w.Jitter = round1(ps.jitter)
			w.ProbedAt = ps.at.Unix()
			if ps.rawLoss >= 100 || !ps.ok {
				bad++
			} else {
				bad = 0
			}
			m.mu.Lock()
			m.badCount[wc.ID] = bad
			m.mu.Unlock()
			if w.Enabled {
				switch {
				case ps.rawLoss >= 100 && bad >= 2:
					w.Status = "down"
				case ps.loss >= 50 || ps.rawLat >= 400:
					if w.Status != "down" {
						w.Status = "degraded"
					}
				default:
					if w.Status == "down" && ps.rawLoss < 100 {
						w.Status = "up"
					} else if w.Status != "down" {
						w.Status = "up"
					}
				}
			}
		}
		if w.Status == "" {
			w.Status = "unknown"
		}
		if w.Status == "down" {
			w.Latency, w.Jitter = 0, 0
			w.Loss = 100
		}

		// Flap counter (last 30 min)
		m.mu.Lock()
		if w.Status == "down" {
			key := "st:" + wc.ID
			if m.lastStat[key] != "down" {
				m.flaps[wc.ID] = append(m.flaps[wc.ID], time.Now().Unix())
			}
		}
		cut := time.Now().Add(-30 * time.Minute).Unix()
		fl := m.flaps[wc.ID][:0]
		for _, t := range m.flaps[wc.ID] {
			if t >= cut {
				fl = append(fl, t)
			}
		}
		m.flaps[wc.ID] = fl
		w.Flaps = len(fl)
		m.mu.Unlock()

		w.Health = wanHealth(w)
		states = append(states, w)
	}

	// Shares from current effective weights
	states = assignShares(states)
	m.st.SetWANs(states)
	m.st.SetRouter(ri)

	// 6. Status-change events
	for _, w := range states {
		key := "st:" + w.ID
		prev := m.lastStat[key]
		if prev == "" {
			// First observation: record silently, do not emit "recovered" noise.
			m.lastStat[key] = w.Status
			continue
		}
		if prev != w.Status {
			if w.Status == "down" {
				m.st.AddEvent(Event{Severity: "critical", Category: "wan", Title: "انقطاع الخط " + w.Name,
					Detail: fmt.Sprintf("%s | البوابة: %s | آخر زمن استجابة: %.0fms", w.Iface, dash(w.Gateway), w.Latency)})
			} else if w.Status == "degraded" {
				m.st.AddEvent(Event{Severity: "warning", Category: "wan", Title: "تدهور أداء الخط " + w.Name,
					Detail: fmt.Sprintf("فقدان %.0f%% | زمن %.0fms | تذبذب %.0fms", w.Loss, w.Latency, w.Jitter)})
			} else if w.Status == "up" && prev == "down" {
				m.st.AddEvent(Event{Severity: "info", Category: "wan", Title: "عاد الخط " + w.Name + " للعمل",
					Detail: fmt.Sprintf("زمن الاستجابة %.0fms", w.Latency)})
			}
			m.lastStat[key] = w.Status
		}
	}

	// 7. Sample history
	sm := Sample{T: now.Unix(), CPU: ri.CPU, WAN: map[string]WANSample{}}
	for _, w := range states {
		sm.WAN[w.ID] = WANSample{Lat: w.Latency, Loss: w.Loss, Rx: w.RxMbps, Tx: w.TxMbps, Health: w.Health}
	}
	m.st.AddSample(sm)

	// 8. AI analysis
	insights := m.ai.Analyze()
	_ = insights

	// 9. Autopilot
	if cfg.AutoPilot && m.wm != nil {
		m.wm.AutoRebalance(states)
	}

	_ = start
}

func (m *Monitor) handleRouterError(err error) {
	m.mu.Lock()
	wasDown := m.routerDown
	m.routerDown = true
	m.mu.Unlock()
	if !wasDown {
		m.st.AddEvent(Event{Severity: "critical", Category: "router", Title: "تعذر الاتصال بالراوتر",
			Detail: err.Error()})
	}
}

func parseTemp(health []map[string]any) float64 {
	for _, h := range health {
		name := strings.ToLower(ms(h, "name"))
		if strings.Contains(name, "temperature") || name == "temp" {
			v := strings.TrimRight(ms(h, "value"), "C° ")
			return mf(map[string]any{"v": v}, "v")
		}
	}
	return 0
}

func dash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// detectWANs finds interfaces that own an active default route.
func detectWANs(routes []map[string]any, ifaces []map[string]any) []WANConfig {
	comments := map[string]string{}
	for _, it := range ifaces {
		comments[ms(it, "name")] = ms(it, "comment")
	}
	seen := map[string]bool{}
	var out []WANConfig
	for _, rt := range routes {
		if ms(rt, "dst-address") != "0.0.0.0/0" || !mb(rt, "active") || mb(rt, "disabled") {
			continue
		}
		if ms(rt, "routing-table") != "main" && ms(rt, "routing-table") != "" {
			continue
		}
		gw := ms(rt, "gateway")
		imm := ms(rt, "immediate-gw")
		iface := ""
		for name := range comments {
			if strings.Contains(imm, name) || gw == name {
				iface = name
				break
			}
		}
		if iface == "" || seen[iface] || strings.HasPrefix(iface, "lo") {
			continue
		}
		seen[iface] = true
		name := comments[iface]
		if name == "" {
			name = iface
		}
		capacity := parseCapacity(name)
		out = append(out, WANConfig{
			ID: iface, Name: name, Iface: iface, Gateway: strings.Split(gw, ",")[0],
			Probe: "1.1.1.1", Weight: 1, Capacity: capacity, Table: "aiops_" + sanitizeID(iface),
		})
	}
	return out
}

var capRe = regexp.MustCompile(`(?i)(\d{1,4})\s*(m|mb|mbps|ميجا)`)

// parseCapacity extracts a contracted speed from an interface comment such as
// "STC 200M". Unknown speeds default to 1000 Mbps to avoid false saturation
// alarms; the operator can override the value from settings.
func parseCapacity(comment string) float64 {
	if m := capRe.FindStringSubmatch(comment); len(m) == 3 {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil && v >= 1 && v <= 10000 {
			return v
		}
	}
	return 1000
}

// wanHealth converts loss/latency/jitter/saturation into a 0-100 score.
func wanHealth(w WANState) float64 {
	if w.Status == "down" || !w.Enabled {
		return 0
	}
	score := 100.0
	if w.Loss > 10 {
		score -= math.Min(50, (w.Loss-10)*4)
	}
	if w.Latency > 60 {
		score -= math.Min(15, (w.Latency-60)*0.2)
	}
	if w.Jitter > 15 {
		score -= math.Min(10, (w.Jitter-15)*0.6)
	}
	if w.Capacity > 0 {
		util := math.Max(w.RxMbps, w.TxMbps) / w.Capacity * 100
		if util > 80 {
			score -= math.Min(10, (util-80)*0.5)
		}
	}
	if w.Flaps > 0 {
		score -= math.Min(10, float64(w.Flaps)*2)
	}
	if w.Status == "degraded" {
		score = math.Min(score, 60)
	}
	if score < 1 {
		score = 1
	}
	return round1(score)
}

// assignShares computes the effective traffic share based on health-adjusted
// weights (the "smart distribution" used by the AI planner).
func assignShares(states []WANState) []WANState {
	sum := 0.0
	for _, w := range states {
		if w.Status == "up" || w.Status == "degraded" {
			sum += effectiveWeight(w)
		}
	}
	for i := range states {
		if sum <= 0 {
			states[i].Share = 0
			continue
		}
		if states[i].Status == "up" || states[i].Status == "degraded" {
			states[i].Share = round1(effectiveWeight(states[i]) / sum * 100)
		} else {
			states[i].Share = 0
		}
	}
	return states
}

func effectiveWeight(w WANState) float64 {
	if w.Status == "down" || !w.Enabled {
		return 0
	}
	h := w.Health / 100
	if h < 0.15 {
		h = 0.15
	}
	// Health matters more than raw weight; keep a floor so a degraded link
	// still carries a trickle instead of flapping the whole plan.
	return math.Max(0.1, w.Weight*math.Pow(h, 1.6))
}
