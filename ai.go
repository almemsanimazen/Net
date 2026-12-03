package main

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

type AIEngine struct {
	cfg *Config
	st  *Store
	mu  sync.Mutex
	llm *LLMClient
}

func NewAI(c *Config, st *Store) *AIEngine {
	return &AIEngine{cfg: c, st: st, llm: NewLLM(c)}
}

// Analyze runs the deterministic rule engine. It always works, even without
// any LLM configured, which keeps the platform useful on an isolated router.
func (a *AIEngine) Analyze() []Insight {
	snap := a.st.Snapshot()
	wans := snap.WANs
	now := time.Now().Unix()
	var out []Insight
	add := func(sev, id, title, detail, wan, action, label string) {
		out = append(out, Insight{ID: id, Severity: sev, Title: title, Detail: detail,
			WAN: wan, Action: action, ActionArg: wan, Label: label, T: now})
	}

	if !snap.Router.Reachable {
		add("critical", "router-down", "الراوتر غير متاح",
			"تعذر الوصول إلى واجهة REST في RouterOS. تحقق من تفعيل خدمة www-ssl ومن بيانات الدخول ومن وصول الحاوية إلى 172.18.0.1.",
			"", "none", "")
	}

	if len(wans) == 0 {
		add("info", "no-wans", "لم يتم العثور على خطوط إنترنت",
			"لم تكتشف المنصة أي مسار افتراضي نشط. تأكد من إعداد DHCP Client أو المسارات الافتراضية ثم أعد المحاولة.",
			"", "none", "")
	}

	down, degraded, best, worst := 0, 0, -1.0, 101.0
	for _, w := range wans {
		if w.Status == "down" {
			down++
			add("critical", "wan-down-"+w.ID, "الخط "+w.Name+" متوقف",
				fmt.Sprintf("الواجهة %s لا تمرر حركة المرور (فقدان %.0f%%). تم استبعاد الخط من التوزيع تلقائياً.", w.Iface, w.Loss),
				w.ID, "rebalance", "إعادة توزيع الآن")
			continue
		}
		if w.Status == "degraded" {
			degraded++
			add("warning", "wan-degraded-"+w.ID, "أداء متدهور على "+w.Name,
				fmt.Sprintf("زمن الاستجابة %.0fms وفقدان %.0f%%. قد يكون السبب ازدحاماً عند المزود أو ضعف إشارة.", w.Latency, w.Loss),
				w.ID, "ping", "فحص الخط")
		}
		if w.Loss >= 5 && w.Loss < 30 {
			add("warning", "wan-loss-"+w.ID, "فقدان حزم على "+w.Name,
				fmt.Sprintf("نسبة الفقدان %.0f%% خلال آخر دورة فحص. راقب الخط أو أبلغ المزود إذا استمرت.", w.Loss),
				w.ID, "ping", "فحص الخط")
		}
		if w.Latency >= 150 && w.Loss < 30 {
			add("warning", "wan-lat-"+w.ID, "زمن استجابة مرتفع على "+w.Name,
				fmt.Sprintf("متوسط زمن الاستجابة %.0fms. قد يؤثر على المكالمات والألعاب.", w.Latency),
				w.ID, "ping", "فحص الخط")
		}
		if w.Jitter >= 30 {
			add("warning", "wan-jitter-"+w.ID, "تذبذب عالٍ على "+w.Name,
				fmt.Sprintf("التذبذب %.0fms وهو مرتفع للمكالمات الصوتية والاجتماعات.", w.Jitter),
				w.ID, "ping", "فحص الخط")
		}
		if w.Capacity > 0 && (w.RxMbps > w.Capacity*0.85 || w.TxMbps > w.Capacity*0.85) {
			add("warning", "wan-sat-"+w.ID, "الخط "+w.Name+" يقترب من طاقته",
				fmt.Sprintf("الاستخدام الحالي %.0f/%.0f ميغابت. فكر في إعادة توزيع الأوزان أو ترقية الخط.", maxf(w.RxMbps, w.TxMbps), w.Capacity),
				w.ID, "rebalance", "إعادة التوزيع")
		}
		if w.Flaps >= 3 {
			add("warning", "wan-flap-"+w.ID, "تقطع متكرر في "+w.Name,
				fmt.Sprintf("سُجل %d انقطاعاً خلال 30 دقيقة. تحقق من الكابل أو مصدر الطاقة أو إعداد الواجهة.", w.Flaps),
				w.ID, "none", "")
		}
		if w.Health > best {
			best = w.Health
		}
		if w.Health < worst {
			worst = w.Health
		}
	}

	if down > 0 && down < len(wans) {
		hint := "اضغط «إعادة توزيع الآن» لتحديث قواعد الراوتر فوراً، أو فعّل التطبيق التلقائي من الإعدادات."
		if snap.Config.AutoApply {
			hint = "المحرك التلقائي سيعيد كتابة قواعد التوزيع على الخطوط السليمة خلال دقيقة."
		}
		add("info", "failover-active", "تم تفعيل التبديل التلقائي",
			fmt.Sprintf("%d من %d خطوط متاحة. %s", len(wans)-down, len(wans), hint),
			"", "rebalance", "تطبيق التوزيع")
	}

	if snap.Router.CPU >= 80 {
		add("warning", "cpu-high", "ضغط عالٍ على معالج الراوتر",
			fmt.Sprintf("استهلاك المعالج %.0f%%. عند اقترانه بارتفاع زمن الاستجابة على كل الخطوط فهذا يعني أن الراوتر نفسه عنق الزجاجة.", snap.Router.CPU),
			"", "none", "")
	}
	if snap.Router.MemTotal > 0 && snap.Router.MemUsed/snap.Router.MemTotal > 0.85 {
		add("warning", "mem-high", "ذاكرة الراوتر شبه ممتلئة",
			fmt.Sprintf("المستخدم %.0f من %.0f ميغابايت. راجع الحاويات والخدمات العاملة.", snap.Router.MemUsed, snap.Router.MemTotal),
			"", "none", "")
	}
	if snap.Router.Temp >= 65 {
		add("warning", "temp-high", "حرارة الراوتر مرتفعة",
			fmt.Sprintf("حرارة اللوحة %.0f°. تأكد من التهوية ومن مكان تركيب الجهاز.", snap.Router.Temp),
			"", "none", "")
	}

	allSlow := len(wans) > 0
	for _, w := range wans {
		if w.Status == "down" || w.Latency < 150 {
			allSlow = false
		}
	}
	if allSlow && snap.Router.CPU > 60 {
		add("critical", "router-bottleneck", "عنق زجاجة محتمل في الراوتر",
			"جميع الخطوط تسجل زمناً مرتفعاً مع حمل معالج مرتفع. راجع قواعد الفلترة/المانغل أو الخدمات الثقيلة على الراوتر.",
			"", "none", "")
	}

	if len(wans) >= 2 && best-worst >= 30 && worst > 0 {
		add("info", "balance-opportunity", "يمكن تحسين توزيع الحركة",
			fmt.Sprintf("الفارق بين أفضل خط (%.0f) وأضعفها (%.0f) كبير. إعادة التوزيع الذكي ستمنح الخط الأفضل حصة أكبر.", best, worst),
			"", "rebalance", "تحسين التوزيع")
	}

	if len(wans) >= 2 && !snap.Balance.Applied {
		add("info", "balance-not-applied", "موازنة الحمل غير مفعّلة",
			"لديك أكثر من خط إنترنت لكن قواعد التوزيع لم تُطبّق بعد. انتقل إلى صفحة موازنة الحمل لمعاينة السكربت وتطبيقه.",
			"", "open-balance", "فتح موازنة الحمل")
	}

	if len(out) == 0 {
		add("ok", "all-good", "الشبكة مستقرة",
			fmt.Sprintf("جميع الخطوط (%d) تعمل ضمن الحدود الطبيعية، ولا توجد مؤشرات أعطال حالياً.", len(wans)),
			"", "none", "")
	}

	// Sort by severity: critical, warning, info, ok.
	rank := map[string]int{"critical": 0, "warning": 1, "info": 2, "ok": 3}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if rank[out[j].Severity] < rank[out[i].Severity] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	if len(out) > 12 {
		out = out[:12]
	}
	a.st.SetInsights(out)
	return out
}

func maxf(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func (a *AIEngine) Chat(history []ChatMessage) (string, bool, error) {
	cfg := a.cfg.Snapshot()
	ctx := a.contextSummary()
	if cfg.LLM.Enabled && cfg.LLM.APIKey != "" {
		msgs := []ChatMessage{{Role: "system", Content: systemPrompt + "\n\n" + ctx}}
		for _, h := range history {
			if h.Role == "user" || h.Role == "assistant" {
				msgs = append(msgs, h)
			}
		}
		if len(msgs) > 16 {
			msgs = append(msgs[:1], msgs[len(msgs)-15:]...)
		}
		answer, err := a.llm.Chat(msgs)
		if err == nil && strings.TrimSpace(answer) != "" {
			return answer, true, nil
		}
		// Fall back to local analysis but tell the user why.
		local := a.localAnswer(history)
		if err != nil {
			local += "\n\n> تعذر الاتصال بمزود الذكاء الاصطناعي: " + err.Error()
		}
		return local, false, nil
	}
	return a.localAnswer(history), false, nil
}

const systemPrompt = `أنت "مساعد AIOps" داخل منصة مراقبة ميكروتيك. أنت مهندس شبكات خبير متخصص في RouterOS v7 وRB5009 وموازنة خطوط متعددة.
أجب بالعربية الفصحى وبإيجاز عملي. اعتمد فقط على بيانات القياس المرفقة ولا تخترع أرقاماً.
عند تشخيص مشكلة رتّب إجابتك: التشخيص، السبب المحتمل، الخطوات المقترحة (مرقمة)، ثم أمر/إعداد RouterOS جاهز إن كان مناسباً.
لا تقترح إعادة تشغيل الراوتر إلا كخيار أخير. حذّر قبل أي أمر قد يقطع الاتصال.`

func (a *AIEngine) contextSummary() string {
	s := a.st.Snapshot()
	var b strings.Builder
	fmt.Fprintf(&b, "بيانات مباشرة (%s):\n", time.Now().Format("15:04:05"))
	fmt.Fprintf(&b, "الراوتر: %s %s إصدار %s | CPU %.0f%% | ذاكرة %.0f/%.0fMB | حرارة %.0f | متاح=%v\n",
		s.Router.Name, s.Router.Model, s.Router.Version, s.Router.CPU, s.Router.MemUsed, s.Router.MemTotal, s.Router.Temp, s.Router.Reachable)
	fmt.Fprintf(&b, "صحة الشبكة الإجمالية: %d/100\n", s.Score)
	b.WriteString("الخطوط:\n")
	for _, w := range s.WANs {
		fmt.Fprintf(&b, "- %s (%s): حالة=%s، IP=%s، بوابة=%s، زمن=%.0fms، فقدان=%.0f%%، تذبذب=%.0fms، صبيب=%.1f/%.1f Mbps، صحة=%.0f، وزن=%.0f، حصة=%.0f%%\n",
			w.Name, w.Iface, w.Status, dash(w.IP), dash(w.Gateway), w.Latency, w.Loss, w.Jitter, w.RxMbps, w.TxMbps, w.Health, w.Weight, w.Share)
	}
	fmt.Fprintf(&b, "موازنة الحمل: مفعلة=%v، الاستراتيجية=%s، التوزيع=%v\n", s.Balance.Applied, s.Balance.Strategy, s.Balance.Buckets)
	b.WriteString("أحدث الاستنتاجات:\n")
	for _, in := range s.Insights {
		fmt.Fprintf(&b, "- [%s] %s: %s\n", in.Severity, in.Title, in.Detail)
	}
	return b.String()
}

func (a *AIEngine) localAnswer(history []ChatMessage) string {
	q := ""
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role == "user" {
			q = strings.ToLower(history[i].Content)
			break
		}
	}
	s := a.st.Snapshot()
	var b strings.Builder
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(q, w) {
				return true
			}
		}
		return false
	}

	switch {
	case has("بطء", "بطيء", "بطيئة", "بطئ", "slow", "زمن", "latency", "تأخير"):
		b.WriteString("**تحليل زمن الاستجابة**\n\n")
		for _, w := range s.WANs {
			fmt.Fprintf(&b, "- **%s**: %.0fms مع فقدان %.0f%% (صحة %.0f/100).\n", w.Name, w.Latency, w.Loss, w.Health)
		}
		b.WriteString("\nالخطوط الأعلى من 150ms تعتبر مرشحة للمشكلة. إن كان الارتفاع على جميع الخطوط بالتزامن فراجع حمل معالج الراوتر (")
		fmt.Fprintf(&b, "%.0f%%) أو قواعد الفلترة.\n", s.Router.CPU)
		b.WriteString("\n**خطوات مقترحة:**\n1. شغّل فحص Ping لكل خط من صفحة التشخيص لمقارنة المسار المباشر.\n2. إن كان خط واحد فقط متأثراً، أعد توزيع الأوزان مؤقتاً بعيداً عنه.\n3. افحص كابلات الواجهة وسرعة التفاوض (10/100/1000).")
	case has("انقطاع", "متوقف", "down", "فصل", "لا يعمل"):
		b.WriteString("**حالة الخطوط الآن**\n\n")
		for _, w := range s.WANs {
			fmt.Fprintf(&b, "- **%s** (%s): %s، فقدان %.0f%%.\n", w.Name, w.Iface, arabStatus(w.Status), w.Loss)
		}
		b.WriteString("\nإذا كان الخط المتوقف يستخدم DHCP، تحقق من أن الجلسة `bound` في `/ip dhcp-client`. إن كان PPPoE فراجع سجل `/log print` لرسائل المصادقة. المنصة تستبعد الخط المتوقف من قواعد التوزيع تلقائياً عند التفعيل التلقائي.")
	case has("موازنة", "توزيع", "load", "pcc", "دمج"):
		b.WriteString("**موازنة الحمل الحالية**\n\n")
		fmt.Fprintf(&b, "- الحالة: %s\n- الاستراتيجية: %s\n- عدد القنوات: %d\n\n", arabApplied(s.Balance.Applied), s.Balance.Strategy, s.Balance.Total)
		b.WriteString("تعتمد المنصة على Per-Connection Classifier في سلسلة prerouting مع جداول توجيه مستقلة لكل خط وفحص `check-gateway=ping`، وتعدّل الأوزان وفق صحة كل خط. المعاينة الكاملة متاحة في صفحة موازنة الحمل قبل التطبيق.")
	case has("أمان", "حماية", "اختراق", "firewall"):
		b.WriteString("**ملاحظات أمان سريعة**\n\n1. لا تفتح خدمة www-ssl للإنترنت؛ اسمح بها فقط من شبكة الحاويات 172.18.0.0/24.\n2. أنشئ مستخدم `aiops` بصلاحيات محدودة بدل مستخدم admin.\n3. غيّر كلمة مرور لوحة التحكم من الإعدادات.\n4. راجع قواعد input في الفلترة وقصر الوصول على الشبكة المحلية.")
	default:
		fmt.Fprintf(&b, "**ملخص الشبكة**\n\nصحة الشبكة %d/100، الراوتر %s على إصدار %s، المعالج %.0f%% والذاكرة %.0f/%.0fMB.\n\n", s.Score, s.Router.Model, s.Router.Version, s.Router.CPU, s.Router.MemUsed, s.Router.MemTotal)
		for _, w := range s.WANs {
			fmt.Fprintf(&b, "- **%s**: %s | %.0fms | فقدان %.0f%% | صبيب %.1f↓ %.1f↑ Mbps.\n", w.Name, arabStatus(w.Status), w.Latency, w.Loss, w.RxMbps, w.TxMbps)
		}
		b.WriteString("\nاسألني مثلاً: «لماذا الشبكة بطيئة؟» أو «حلل انقطاع خط زين» أو «كيف أضبط موازنة الحمل؟».")
	}
	b.WriteString("\n\n> يعمل هذا الرد بمحرك التحليل المحلي. أضف مفتاح LLM من الإعدادات للحصول على تشخيص تفاعلي أعمق.")
	return b.String()
}

func arabStatus(s string) string {
	switch s {
	case "up":
		return "يعمل"
	case "degraded":
		return "متدهور"
	case "down":
		return "متوقف"
	default:
		return "غير معروف"
	}
}

func arabApplied(b bool) string {
	if b {
		return "مطبقة"
	}
	return "غير مطبقة"
}
