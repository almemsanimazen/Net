package main

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

const aiopsTag = "AIOPS:v1"

type WANManager struct {
	cfg *Config
	ros *ROSClient
	st  *Store

	mu            sync.Mutex
	lastRebalance time.Time
	applying      bool
}

func NewWANManager(c *Config, r *ROSClient, st *Store) *WANManager {
	return &WANManager{cfg: c, ros: r, st: st}
}

type balancePlan struct {
	Buckets map[string]int
	Total   int
	Weights map[string]float64
	Active  []WANState
}

// plan computes the PCC bucket distribution from health-adjusted weights.
func (m *WANManager) plan(states []WANState) balancePlan {
	active := make([]WANState, 0, len(states))
	sum := 0.0
	baseSum := 0.0
	for _, w := range states {
		if w.Status == "down" || !w.Enabled {
			continue
		}
		if w.Gateway == "" && w.IP == "" {
			continue
		}
		ew := effectiveWeight(w)
		sum += ew
		baseSum += w.Weight
		w.Share = ew
		active = append(active, w)
	}
	p := balancePlan{Buckets: map[string]int{}, Weights: map[string]float64{}, Active: active}
	if len(active) == 0 || sum <= 0 {
		return p
	}
	total := int(baseSum * 4)
	if total < 6 {
		total = 6
	}
	if total > 24 {
		total = 24
	}
	if total < len(active) {
		total = len(active)
	}
	p.Total = total

	// Largest remainder allocation.
	type alloc struct {
		id    string
		exact float64
		base  int
		rem   float64
	}
	allocs := make([]alloc, 0, len(active))
	assigned := 0
	for _, w := range active {
		exact := w.Share / sum * float64(total)
		base := int(exact)
		if base < 1 {
			base = 1
		}
		assigned += base
		allocs = append(allocs, alloc{id: w.ID, exact: exact, base: base, rem: exact - float64(int(exact))})
	}
	for assigned > total {
		// Remove from the smallest allocation with more than one bucket.
		sort.Slice(allocs, func(i, j int) bool { return allocs[i].exact < allocs[j].exact })
		for i := range allocs {
			if allocs[i].base > 1 {
				allocs[i].base--
				assigned--
				break
			}
		}
		if assigned > total {
			break
		}
	}
	for assigned < total {
		sort.Slice(allocs, func(i, j int) bool { return allocs[i].rem > allocs[j].rem })
		allocs[0].base++
		allocs[0].rem -= 1
		assigned++
	}
	for _, a := range allocs {
		p.Buckets[a.id] = a.base
		p.Weights[a.id] = round2(a.exact)
	}
	return p
}

func round2(f float64) float64 {
	return float64(int(f*100+0.5)) / 100
}

func (m *WANManager) Strategy() string {
	s := m.cfg.Snapshot().Strategy
	if s != "both-addresses" {
		return "both-addresses-and-ports"
	}
	return s
}

func connMark(id string) string { return "aiops_" + sanitizeID(id) + "_conn" }

// Preview renders the exact RouterOS script that Apply would install.
func (m *WANManager) Preview() string {
	cfg := m.cfg.Snapshot()
	states := m.st.WANs()
	p := m.plan(states)
	var b strings.Builder
	b.WriteString("# ============================================================\n")
	b.WriteString("# AIOPS v1 - Multi-WAN load balancing configuration\n")
	b.WriteString("# Generated: " + time.Now().Format("2006-01-02 15:04:05") + "\n")
	b.WriteString("# Strategy: " + m.Strategy() + " | buckets: " + fmt.Sprintf("%d", p.Total) + "\n")
	b.WriteString("# Apply from RouterOS terminal or through the platform UI.\n")
	b.WriteString("# ============================================================\n\n")

	b.WriteString("# 1) Routing tables\n")
	for _, w := range p.Active {
		fmt.Fprintf(&b, "/routing/table/add name=%s comment=\"%s:table:%s\"\n", w.TableName(), aiopsTag, w.ID)
	}
	b.WriteString("\n# 2) Default routes per WAN (health-checked)\n")
	for _, w := range p.Active {
		fmt.Fprintf(&b, "/ip/route/add dst-address=0.0.0.0/0 gateway=%s routing-table=%s check-gateway=ping distance=1 comment=\"%s:route:%s\"\n",
			routeGW(w), w.TableName(), aiopsTag, w.ID)
	}
	if len(p.Active) > 0 {
		b.WriteString("\n# 3) Router-originated traffic (main table, failover by distance)\n")
		for i, w := range p.Active {
			fmt.Fprintf(&b, "/ip/route/add dst-address=0.0.0.0/0 gateway=%s check-gateway=ping distance=%d comment=\"%s:main:%s\"\n",
				routeGW(w), i+1, aiopsTag, w.ID)
		}
	}

	b.WriteString("\n# 4) Source NAT per WAN\n")
	for _, w := range p.Active {
		fmt.Fprintf(&b, "/ip/firewall/nat/add chain=srcnat action=masquerade out-interface=%s comment=\"%s:nat:%s\"\n",
			w.Iface, aiopsTag, w.ID)
	}

	b.WriteString("\n# 5) PCC connection marks (one rule per bucket)\n")
	for _, w := range p.Active {
		for i := 0; i < p.Buckets[w.ID]; i++ {
			for _, lan := range cfg.LANIfaces {
				fmt.Fprintf(&b, "/ip/firewall/mangle/add chain=prerouting action=mark-connection connection-mark=no-mark in-interface=%s dst-address-type=!local per-connection-classifier=%s:%d/%d new-connection-mark=%s passthrough=yes comment=\"%s:cm:%s:%d\"\n",
					lan, m.Strategy(), p.Total, i, connMark(w.ID), aiopsTag, w.ID, i)
			}
		}
	}

	b.WriteString("\n# 6) Routing marks\n")
	for _, w := range p.Active {
		for _, lan := range cfg.LANIfaces {
			fmt.Fprintf(&b, "/ip/firewall/mangle/add chain=prerouting action=mark-routing connection-mark=%s in-interface=%s new-routing-mark=%s passthrough=no comment=\"%s:rm:%s\"\n",
				connMark(w.ID), lan, w.TableName(), aiopsTag, w.ID)
		}
	}

	b.WriteString("\n# 7) Share summary\n")
	for _, w := range p.Active {
		fmt.Fprintf(&b, "#   %-12s %-10s weight %.2f -> %d/%d buckets (%.1f%%)\n",
			w.Name, w.Iface, p.Weights[w.ID], p.Buckets[w.ID], p.Total, float64(p.Buckets[w.ID])/float64(p.Total)*100)
	}
	if len(p.Active) == 0 {
		b.WriteString("# No active WANs - nothing to apply.\n")
	}
	return b.String()
}

func (w WANState) TableName() string {
	return "aiops_" + sanitizeID(w.ID)
}

func routeGW(w WANState) string {
	if w.Gateway != "" {
		return w.Gateway
	}
	return w.Iface
}

// Apply installs the plan through the REST API.
func (m *WANManager) Apply() (string, error) {
	m.mu.Lock()
	if m.applying {
		m.mu.Unlock()
		return "", fmt.Errorf("عملية تطبيق قيد التنفيذ")
	}
	m.applying = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.applying = false
		m.mu.Unlock()
	}()

	cfg := m.cfg.Snapshot()
	if len(cfg.LANIfaces) == 0 {
		return "", fmt.Errorf("حدد واجهة الشبكة المحلية (LAN) أولاً من الإعدادات")
	}
	states := m.st.WANs()
	p := m.plan(states)
	if len(p.Active) == 0 {
		return "", fmt.Errorf("لا يوجد خط نشط ببوابة معروفة. تحقق من DHCP/المسارات أولاً")
	}
	if ok, lastErr, _ := m.ros.Status(); !ok && lastErr != "" {
		return "", fmt.Errorf("الراوتر غير متاح: %s", lastErr)
	}

	var log strings.Builder
	fail := func(step string, err error) (string, error) {
		fmt.Fprintf(&log, "✗ %s: %v\n", step, err)
		b := m.st.Balance()
		b.LastError = fmt.Sprintf("%s: %v", step, err)
		m.st.SetBalance(b)
		return log.String(), fmt.Errorf("%s: %w", step, err)
	}

	// 1. Tables
	for _, w := range p.Active {
		existing, _ := m.ros.List("routing/table")
		found := false
		for _, t := range existing {
			if ms(t, "name") == w.TableName() {
				found = true
				break
			}
		}
		if !found {
			if _, err := m.ros.Post("routing/table", map[string]any{
				"name": w.TableName(), "comment": aiopsTag + ":table:" + w.ID,
			}); err != nil && !strings.Contains(strings.ToLower(err.Error()), "already") {
				return fail("إنشاء جدول "+w.TableName(), err)
			}
		}
	}
	fmt.Fprintf(&log, "✓ جداول التوجيه جاهزة (%d)\n", len(p.Active))

	// 2. Clean previous managed routes/nat/mangle
	if err := m.cleanTagged("ip/route"); err != nil {
		return fail("تنظيف المسارات القديمة", err)
	}
	if err := m.cleanTagged("ip/firewall/nat"); err != nil {
		return fail("تنظيف قواعد NAT القديمة", err)
	}
	if err := m.cleanTagged("ip/firewall/mangle"); err != nil {
		return fail("تنظيف قواعد المانغل القديمة", err)
	}

	// 3. Routes
	for _, w := range p.Active {
		if _, err := m.ros.Post("ip/route", map[string]any{
			"dst-address": "0.0.0.0/0", "gateway": routeGW(w), "routing-table": w.TableName(),
			"check-gateway": "ping", "distance": "1", "comment": aiopsTag + ":route:" + w.ID,
		}); err != nil {
			return fail("إضافة مسار "+w.Name, err)
		}
	}
	for i, w := range p.Active {
		if _, err := m.ros.Post("ip/route", map[string]any{
			"dst-address": "0.0.0.0/0", "gateway": routeGW(w), "check-gateway": "ping",
			"distance": fmt.Sprintf("%d", i+1), "comment": aiopsTag + ":main:" + w.ID,
		}); err != nil {
			return fail("إضافة المسار الرئيسي "+w.Name, err)
		}
	}
	fmt.Fprintf(&log, "✓ مسارات افتراضية لكل خط (%d)\n", len(p.Active))

	// 4. NAT
	for _, w := range p.Active {
		if _, err := m.ros.Post("ip/firewall/nat", map[string]any{
			"chain": "srcnat", "action": "masquerade", "out-interface": w.Iface,
			"comment": aiopsTag + ":nat:" + w.ID,
		}); err != nil {
			return fail("إضافة NAT للخط "+w.Name, err)
		}
	}
	fmt.Fprintf(&log, "✓ قواعد المصادرة (%d)\n", len(p.Active))

	// 5. Mangle
	rules := 0
	for _, w := range p.Active {
		for i := 0; i < p.Buckets[w.ID]; i++ {
			for _, lan := range cfg.LANIfaces {
				if _, err := m.ros.Post("ip/firewall/mangle", map[string]any{
					"chain": "prerouting", "action": "mark-connection", "connection-mark": "no-mark",
					"in-interface": lan, "dst-address-type": "!local",
					"per-connection-classifier": fmt.Sprintf("%s:%d/%d", m.Strategy(), p.Total, i),
					"new-connection-mark":       connMark(w.ID), "passthrough": "yes",
					"comment": fmt.Sprintf("%s:cm:%s:%d", aiopsTag, w.ID, i),
				}); err != nil {
					return fail("إضافة قاعدة تصنيف الاتصال", err)
				}
				rules++
			}
		}
	}
	for _, w := range p.Active {
		for _, lan := range cfg.LANIfaces {
			if _, err := m.ros.Post("ip/firewall/mangle", map[string]any{
				"chain": "prerouting", "action": "mark-routing", "connection-mark": connMark(w.ID),
				"in-interface": lan, "new-routing-mark": w.TableName(), "passthrough": "no",
				"comment": aiopsTag + ":rm:" + w.ID,
			}); err != nil {
				return fail("إضافة قاعدة توجيه الاتصال", err)
			}
			rules++
		}
	}
	fmt.Fprintf(&log, "✓ قواعد PCC (%d قاعدة)\n", rules)

	// 6. DHCP clients should not install competing default routes.
	if cfg.ManageDHCP {
		dhcps, _ := m.ros.List("ip/dhcp-client")
		n := 0
		for _, d := range dhcps {
			for _, w := range p.Active {
				if ms(d, "interface") == w.Iface && mb(d, "add-default-route") {
					id := ms(d, ".id")
					if id != "" {
						if err := m.ros.Patch("ip/dhcp-client/"+id, map[string]any{"add-default-route": "false"}); err == nil {
							n++
						}
					}
				}
			}
		}
		if n > 0 {
			fmt.Fprintf(&log, "✓ ضبط %d عميل DHCP على عدم إضافة مسار افتراضي\n", n)
		}
	}

	b := BalanceState{
		Applied: true, Strategy: m.Strategy(), Buckets: p.Buckets, Total: p.Total,
		LastApply: time.Now().Unix(), Managed: rules, Script: m.Preview(), Weights: p.Weights, LastError: "",
	}
	m.st.SetBalance(b)
	m.st.AddEvent(Event{Severity: "info", Category: "balance", Title: "تم تطبيق موازنة الحمل",
		Detail: fmt.Sprintf("الاستراتيجية %s، %d خط، %d قاعدة", b.Strategy, len(p.Active), rules)})
	return log.String(), nil
}

func (m *WANManager) cleanTagged(path string) error {
	items, err := m.ros.List(path)
	if err != nil {
		return err
	}
	for _, it := range items {
		c := ms(it, "comment")
		if strings.HasPrefix(c, aiopsTag) {
			id := ms(it, ".id")
			if id == "" {
				continue
			}
			if err := m.ros.Delete(path + "/" + id); err != nil {
				if strings.Contains(strings.ToLower(err.Error()), "no such item") || strings.Contains(err.Error(), "404") {
					continue // already gone
				}
				return err
			}
		}
	}
	return nil
}

// Remove deletes every object created by the platform.
func (m *WANManager) Remove() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var log strings.Builder
	for _, p := range []string{"ip/firewall/mangle", "ip/firewall/nat", "ip/route"} {
		if err := m.cleanTagged(p); err != nil {
			return log.String(), fmt.Errorf("%s: %w", p, err)
		}
		fmt.Fprintf(&log, "✓ تم تنظيف %s\n", p)
	}
	tables, _ := m.ros.List("routing/table")
	for _, t := range tables {
		if strings.HasPrefix(ms(t, "comment"), aiopsTag) {
			id := ms(t, ".id")
			if id != "" {
				_ = m.ros.Delete("routing/table/" + id)
			}
		}
	}
	m.st.SetBalance(BalanceState{Buckets: map[string]int{}, Weights: map[string]float64{}})
	m.st.AddEvent(Event{Severity: "warning", Category: "balance", Title: "تمت إزالة إعدادات موازنة الحمل",
		Detail: "أصبح الراوتر يستخدم مساراته السابقة. تأكد من وجود مسار افتراضي صالح."})
	return log.String(), nil
}

// AutoRebalance is called by the monitor on every poll. It only rewrites
// rules when the plan actually changed and a cooldown has elapsed.
func (m *WANManager) AutoRebalance(states []WANState) {
	cfg := m.cfg.Snapshot()
	if !cfg.AutoPilot || !cfg.AutoApply {
		return
	}
	b := m.st.Balance()
	if !b.Applied {
		return
	}
	p := m.plan(states)
	if len(p.Active) == 0 {
		return
	}
	if sameBuckets(b.Buckets, p.Buckets) {
		return
	}
	m.mu.Lock()
	if time.Since(m.lastRebalance) < 60*time.Second {
		m.mu.Unlock()
		return
	}
	m.lastRebalance = time.Now()
	m.mu.Unlock()

	go func() {
		if _, err := m.Apply(); err != nil {
			m.st.AddEvent(Event{Severity: "warning", Category: "balance", Title: "تعذر إعادة التوزيع التلقائي", Detail: err.Error()})
			return
		}
		m.st.AddEvent(Event{Severity: "info", Category: "balance", Title: "إعادة توزيع تلقائية",
			Detail: "أعاد المحرك توزيع الحصص بناءً على صحة الخطوط الحالية"})
	}()
}

func sameBuckets(a, b map[string]int) bool {
	// Ignore zero entries.
	norm := func(m map[string]int) map[string]int {
		out := map[string]int{}
		for k, v := range m {
			if v > 0 {
				out[k] = v
			}
		}
		return out
	}
	a, b = norm(a), norm(b)
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
