package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type Server struct {
	cfg *Config
	st  *Store
	mon *Monitor
	ai  *AIEngine
	wm  *WANManager
	ros *ROSClient

	secret []byte
	web    http.Handler
}

func NewServer(c *Config, st *Store, mon *Monitor, ai *AIEngine, wm *WANManager, ros *ROSClient, assets embed.FS) *Server {
	sec := make([]byte, 32)
	_, _ = rand.Read(sec)
	sub, err := fs.Sub(assets, "web")
	if err != nil {
		panic(err)
	}
	s := &Server{cfg: c, st: st, mon: mon, ai: ai, wm: wm, ros: ros, secret: sec,
		web: http.FileServer(http.FS(sub))}
	return s
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, 200, map[string]any{"ok": true, "version": appVersion})
	})
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)
	mux.HandleFunc("GET /api/state", s.auth(s.handleState))
	mux.HandleFunc("POST /api/wan/action", s.auth(s.handleWANAction))
	mux.HandleFunc("POST /api/diag", s.auth(s.handleDiag))
	mux.HandleFunc("GET /api/balance/preview", s.auth(s.handlePreview))
	mux.HandleFunc("POST /api/balance/apply", s.auth(s.handleApply))
	mux.HandleFunc("POST /api/balance/remove", s.auth(s.handleRemove))
	mux.HandleFunc("POST /api/settings", s.auth(s.handleSettings))
	mux.HandleFunc("POST /api/chat", s.auth(s.handleChat))
	mux.Handle("/", s.web)
	return securityHeaders(mux)
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Referrer-Policy", "no-referrer")
		h.ServeHTTP(w, r)
	})
}

func jsonOut(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func errOut(w http.ResponseWriter, code int, msg string) {
	jsonOut(w, code, map[string]any{"error": msg})
}

func (s *Server) cookieValue() string {
	c := s.cfg.Snapshot()
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(c.UIPassword))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) isAuthed(r *http.Request) bool {
	c := s.cfg.Snapshot()
	if c.UIPassword == "" {
		return true
	}
	ck, err := r.Cookie("aiops_session")
	if err != nil {
		return false
	}
	return hmac.Equal([]byte(ck.Value), []byte(s.cookieValue()))
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.isAuthed(r) {
			errOut(w, 401, "unauthorized")
			return
		}
		next(w, r)
	}
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password string `json:"password"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	c := s.cfg.Snapshot()
	if c.UIPassword == "" || in.Password == c.UIPassword {
		http.SetCookie(w, &http.Cookie{
			Name: "aiops_session", Value: s.cookieValue(), Path: "/",
			HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 7 * 24 * 3600,
		})
		jsonOut(w, 200, map[string]any{"ok": true})
		return
	}
	time.Sleep(400 * time.Millisecond)
	errOut(w, 401, "كلمة المرور غير صحيحة")
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: "aiops_session", Value: "", Path: "/", MaxAge: -1})
	jsonOut(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	snap := s.st.Snapshot()
	snap.AuthOK = true
	jsonOut(w, 200, snap)
}

func bodyMap(r *http.Request) map[string]any {
	m := map[string]any{}
	_ = json.NewDecoder(r.Body).Decode(&m)
	return m
}

func (s *Server) handleWANAction(w http.ResponseWriter, r *http.Request) {
	in := bodyMap(r)
	action := str(in, "action")
	wanID := str(in, "wan")
	c := s.cfg.Snapshot()
	var wc *WANConfig
	for i := range c.WANs {
		if c.WANs[i].ID == wanID {
			wc = &c.WANs[i]
			break
		}
	}
	if wc == nil {
		errOut(w, 404, "الخط غير موجود")
		return
	}
	switch action {
	case "ping":
		target := str(in, "target")
		if target == "" {
			target = wc.Probe
		}
		count := 4
		if n, ok := in["count"].(float64); ok && n > 0 && n <= 20 {
			count = int(n)
		}
		res := s.ros.Ping(wc.Iface, target, count)
		jsonOut(w, 200, map[string]any{"result": res, "target": target, "iface": wc.Iface})
	case "enable", "disable":
		if err := s.setInterfaceEnabled(wc.Iface, action == "enable"); err != nil {
			errOut(w, 500, err.Error())
			return
		}
		s.st.AddEvent(Event{Severity: "info", Category: "wan", Title: "تغيير حالة الواجهة " + wc.Iface,
			Detail: "الإجراء: " + action})
		jsonOut(w, 200, map[string]any{"ok": true})
	case "weight":
		wv, _ := in["weight"].(float64)
		if wv <= 0 || wv > 100 {
			errOut(w, 400, "وزن غير صالح")
			return
		}
		s.cfg.Mutate(func(cc *Config) {
			for i := range cc.WANs {
				if cc.WANs[i].ID == wanID {
					cc.WANs[i].Weight = wv
				}
			}
		})
		_ = s.cfg.Save()
		jsonOut(w, 200, map[string]any{"ok": true})
	case "route":
		routes, _ := s.ros.List("ip/route")
		out := []map[string]any{}
		for _, rt := range routes {
			if ms(rt, "dst-address") == "0.0.0.0/0" &&
				(strings.Contains(ms(rt, "gateway"), wc.Gateway) || strings.Contains(ms(rt, "immediate-gw"), wc.Iface) ||
					ms(rt, "routing-table") == wc.Table) {
				out = append(out, rt)
			}
		}
		jsonOut(w, 200, map[string]any{"routes": out})
	default:
		errOut(w, 400, "إجراء غير معروف")
	}
}

func (s *Server) setInterfaceEnabled(name string, enable bool) error {
	ifaces, err := s.ros.List("interface")
	if err != nil {
		return err
	}
	for _, it := range ifaces {
		if ms(it, "name") == name {
			id := ms(it, ".id")
			if id == "" {
				return fmt.Errorf("معرف الواجهة غير متاح")
			}
			return s.ros.Patch("interface/"+id, map[string]any{"disabled": boolStr(!enable)})
		}
	}
	return fmt.Errorf("الواجهة %s غير موجودة", name)
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func str(m map[string]any, k string) string {
	if v, ok := m[k].(string); ok {
		return v
	}
	return ""
}

func (s *Server) handleDiag(w http.ResponseWriter, r *http.Request) {
	in := bodyMap(r)
	action := str(in, "action")
	switch action {
	case "ping":
		wan := str(in, "wan")
		target := str(in, "target")
		if target == "" {
			target = "1.1.1.1"
		}
		count := 4
		if n, ok := in["count"].(float64); ok && n > 0 && n <= 20 {
			count = int(n)
		}
		iface := ""
		c := s.cfg.Snapshot()
		for _, w := range c.WANs {
			if w.ID == wan {
				iface = w.Iface
			}
		}
		res := s.ros.Ping(iface, target, count)
		jsonOut(w, 200, map[string]any{"result": res, "target": target, "iface": iface})
	case "resources":
		res, err := s.ros.GetOne("system/resource")
		if err != nil {
			errOut(w, 500, err.Error())
			return
		}
		jsonOut(w, 200, map[string]any{"resource": res})
	case "routes":
		routes, err := s.ros.List("ip/route")
		if err != nil {
			errOut(w, 500, err.Error())
			return
		}
		out := []map[string]any{}
		for _, rt := range routes {
			if ms(rt, "dst-address") == "0.0.0.0/0" || strings.HasPrefix(ms(rt, "comment"), aiopsTag) {
				out = append(out, rt)
			}
		}
		jsonOut(w, 200, map[string]any{"routes": out})
	case "test":
		res, err := s.ros.GetOne("system/resource")
		if err != nil {
			jsonOut(w, 200, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		jsonOut(w, 200, map[string]any{"ok": true, "version": ms(res, "version"), "board": ms(res, "board-name")})
	default:
		errOut(w, 400, "إجراء غير معروف")
	}
}

func (s *Server) handlePreview(w http.ResponseWriter, r *http.Request) {
	jsonOut(w, 200, map[string]any{"script": s.wm.Preview()})
}

func (s *Server) handleApply(w http.ResponseWriter, r *http.Request) {
	out, err := s.wm.Apply()
	if err != nil {
		jsonOut(w, 500, map[string]any{"error": err.Error(), "log": out})
		return
	}
	jsonOut(w, 200, map[string]any{"ok": true, "log": out})
}

func (s *Server) handleRemove(w http.ResponseWriter, r *http.Request) {
	out, err := s.wm.Remove()
	if err != nil {
		jsonOut(w, 500, map[string]any{"error": err.Error(), "log": out})
		return
	}
	jsonOut(w, 200, map[string]any{"ok": true, "log": out})
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Messages []ChatMessage `json:"messages"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		errOut(w, 400, "طلب غير صالح")
		return
	}
	if len(in.Messages) == 0 {
		errOut(w, 400, "لا توجد رسالة")
		return
	}
	answer, llm, err := s.ai.Chat(in.Messages)
	if err != nil {
		errOut(w, 500, err.Error())
		return
	}
	jsonOut(w, 200, map[string]any{"answer": answer, "llm": llm})
}

type settingsIn struct {
	RouterOSURL  *string      `json:"ros_url"`
	Username     *string      `json:"username"`
	Password     *string      `json:"password"`
	Insecure     *bool        `json:"insecure"`
	PollSeconds  *int         `json:"poll_seconds"`
	ProbeSeconds *int         `json:"probe_seconds"`
	ProbeCount   *int         `json:"probe_count"`
	WANs         *[]WANConfig `json:"wans"`
	LANIfaces    *[]string    `json:"lan_ifaces"`
	RouterWAN    *string      `json:"router_wan"`
	Strategy     *string      `json:"strategy"`
	AutoPilot    *bool        `json:"autopilot"`
	AutoApply    *bool        `json:"auto_apply"`
	ManageDHCP   *bool        `json:"manage_dhcp"`
	LLMEnabled   *bool        `json:"llm_enabled"`
	LLMBase      *string      `json:"llm_base_url"`
	LLMKey       *string      `json:"llm_api_key"`
	LLMModel     *string      `json:"llm_model"`
	UIPassword   *string      `json:"ui_password"`
	SaveSeconds  *int         `json:"save_seconds"`
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	var in settingsIn
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		errOut(w, 400, "JSON غير صالح")
		return
	}
	s.cfg.Mutate(func(c *Config) {
		if in.RouterOSURL != nil && *in.RouterOSURL != "" {
			c.RouterOSURL = strings.TrimRight(*in.RouterOSURL, "/")
		}
		if in.Username != nil && *in.Username != "" {
			c.Username = *in.Username
		}
		if in.Password != nil && *in.Password != "" {
			c.Password = *in.Password
		}
		if in.Insecure != nil {
			c.Insecure = *in.Insecure
		}
		if in.PollSeconds != nil && *in.PollSeconds >= 2 {
			c.PollSeconds = *in.PollSeconds
		}
		if in.ProbeSeconds != nil && *in.ProbeSeconds >= 5 {
			c.ProbeSeconds = *in.ProbeSeconds
		}
		if in.ProbeCount != nil && *in.ProbeCount >= 1 && *in.ProbeCount <= 20 {
			c.ProbeCount = *in.ProbeCount
		}
		if in.WANs != nil {
			c.WANs = *in.WANs
			for i := range c.WANs {
				c.WANs[i].Table = ""
			}
		}
		if in.LANIfaces != nil {
			c.LANIfaces = *in.LANIfaces
		}
		if in.RouterWAN != nil {
			c.RouterWAN = *in.RouterWAN
		}
		if in.Strategy != nil && (*in.Strategy == "both-addresses" || *in.Strategy == "both-addresses-and-ports") {
			c.Strategy = *in.Strategy
		}
		if in.AutoPilot != nil {
			c.AutoPilot = *in.AutoPilot
		}
		if in.AutoApply != nil {
			c.AutoApply = *in.AutoApply
		}
		if in.ManageDHCP != nil {
			c.ManageDHCP = *in.ManageDHCP
		}
		if in.LLMEnabled != nil {
			c.LLM.Enabled = *in.LLMEnabled
		}
		if in.LLMBase != nil {
			c.LLM.BaseURL = *in.LLMBase
		}
		if in.LLMKey != nil && *in.LLMKey != "" {
			c.LLM.APIKey = *in.LLMKey
		}
		if in.LLMModel != nil {
			c.LLM.Model = *in.LLMModel
		}
		if in.UIPassword != nil && *in.UIPassword != "" {
			c.UIPassword = *in.UIPassword
		}
		if in.SaveSeconds != nil && *in.SaveSeconds >= 60 {
			c.SaveSeconds = *in.SaveSeconds
		}
	})
	if err := s.cfg.Save(); err != nil {
		errOut(w, 500, "تعذر حفظ الإعدادات: "+err.Error())
		return
	}
	s.ros.Reconfigure(s.cfg)
	s.st.AddEvent(Event{Severity: "info", Category: "system", Title: "تم تحديث الإعدادات",
		Detail: "طُبقت الإعدادات الجديدة من لوحة التحكم"})
	jsonOut(w, 200, map[string]any{"ok": true})
}

// Start runs the HTTP server.
func (s *Server) Start() error {
	addr := s.cfg.Snapshot().Listen
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("AIOPS listening on %s (router: %s)", addr, s.cfg.Snapshot().RouterOSURL)
	return srv.ListenAndServe()
}

// helper used in logs
func itoa(i int) string { return strconv.Itoa(i) }
