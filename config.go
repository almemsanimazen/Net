package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// WANConfig describes one internet uplink managed by the platform.
type WANConfig struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Iface    string  `json:"iface"`
	Gateway  string  `json:"gateway"`
	Probe    string  `json:"probe"`
	Weight   float64 `json:"weight"`
	Capacity float64 `json:"capacity"` // advertised/contracted speed in Mbps
	Table    string  `json:"table"`
}

type LLMConfig struct {
	Enabled bool   `json:"enabled"`
	BaseURL string `json:"base_url"`
	APIKey  string `json:"api_key"`
	Model   string `json:"model"`
}

// Config is the runtime configuration. All access goes through the mutex so
// settings can be changed from the web UI while the monitor is running.
type Config struct {
	mu *sync.RWMutex

	RouterOSURL  string      `json:"ros_url"`
	Username     string      `json:"username"`
	Password     string      `json:"password"`
	Insecure     bool        `json:"insecure"`
	Listen       string      `json:"listen"`
	PollSeconds  int         `json:"poll_seconds"`
	ProbeSeconds int         `json:"probe_seconds"`
	ProbeCount   int         `json:"probe_count"`
	WANs         []WANConfig `json:"wans"`
	LANIfaces    []string    `json:"lan_ifaces"`
	RouterWAN    string      `json:"router_wan"` // WAN used for router-originated traffic (main table)
	Strategy     string      `json:"strategy"`
	AutoPilot    bool        `json:"autopilot"`
	AutoApply    bool        `json:"auto_apply"`
	ManageDHCP   bool        `json:"manage_dhcp"`
	LLM          LLMConfig   `json:"llm"`
	UIPassword   string      `json:"ui_password"`
	SaveSeconds  int         `json:"save_seconds"`
	DataDir      string      `json:"-"`
	StatePath    string      `json:"-"`
	ConfigPath   string      `json:"-"`
}

func DefaultConfig() *Config {
	return &Config{
		mu:           &sync.RWMutex{},
		RouterOSURL:  "http://172.18.0.1",
		Username:     "aiops",
		Password:     "",
		Insecure:     true,
		Listen:       ":8080",
		PollSeconds:  5,
		ProbeSeconds: 10,
		ProbeCount:   3,
		WANs:         []WANConfig{},
		LANIfaces:    []string{"bridge"},
		Strategy:     "both-addresses-and-ports",
		AutoPilot:    true,
		AutoApply:    false,
		ManageDHCP:   false,
		LLM: LLMConfig{
			Enabled: false,
			BaseURL: "https://api.openai.com/v1",
			Model:   "gpt-4o-mini",
		},
		UIPassword:  "aiops",
		SaveSeconds: 300,
	}
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func envBool(k string, def bool) bool {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

func envInt(k string, def int) int {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func LoadConfig(dir string) *Config {
	c := DefaultConfig()
	c.DataDir = dir
	c.ConfigPath = filepath.Join(dir, "config.json")
	c.StatePath = filepath.Join(dir, "state.json")

	if b, err := os.ReadFile(c.ConfigPath); err == nil {
		_ = json.Unmarshal(b, c)
	}
	// Environment overrides (useful for RouterOS container envlist).
	c.RouterOSURL = env("ROS_URL", c.RouterOSURL)
	c.Username = env("ROS_USER", c.Username)
	c.Password = env("ROS_PASS", c.Password)
	c.Insecure = envBool("ROS_INSECURE", c.Insecure)
	c.Listen = env("LISTEN", c.Listen)
	c.UIPassword = env("UI_PASSWORD", c.UIPassword)
	c.PollSeconds = envInt("POLL_SECONDS", c.PollSeconds)
	c.ProbeSeconds = envInt("PROBE_SECONDS", c.ProbeSeconds)
	c.ProbeCount = envInt("PROBE_COUNT", c.ProbeCount)
	c.SaveSeconds = envInt("SAVE_SECONDS", c.SaveSeconds)
	c.LLM.Enabled = envBool("LLM_ENABLED", c.LLM.Enabled)
	c.LLM.BaseURL = env("LLM_BASE_URL", c.LLM.BaseURL)
	c.LLM.APIKey = env("LLM_API_KEY", c.LLM.APIKey)
	c.LLM.Model = env("LLM_MODEL", c.LLM.Model)
	if v := env("LAN_IFACES", ""); v != "" {
		c.LANIfaces = splitCSV(v)
	}
	if v := env("WANS_JSON", ""); v != "" {
		var w []WANConfig
		if json.Unmarshal([]byte(v), &w) == nil {
			c.WANs = w
		}
	}

	if c.PollSeconds < 2 {
		c.PollSeconds = 2
	}
	if c.ProbeSeconds < 5 {
		c.ProbeSeconds = 5
	}
	if c.ProbeCount < 1 {
		c.ProbeCount = 1
	}
	if c.SaveSeconds < 60 {
		c.SaveSeconds = 60
	}
	if c.Strategy == "" {
		c.Strategy = "both-addresses-and-ports"
	}
	normalizeWANs(c)
	return c
}

func normalizeWANs(c *Config) {
	for i := range c.WANs {
		w := &c.WANs[i]
		if w.ID == "" {
			w.ID = w.Iface
		}
		if w.Iface == "" {
			w.Iface = w.ID
		}
		if w.Name == "" {
			w.Name = w.Iface
		}
		if w.Probe == "" {
			w.Probe = "1.1.1.1"
		}
		if w.Weight <= 0 {
			w.Weight = 1
		}
		if w.Capacity <= 0 {
			w.Capacity = 100
		}
		if w.Table == "" {
			w.Table = "aiops_" + sanitizeID(w.ID)
		}
	}
}

func sanitizeID(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else if r >= 'A' && r <= 'Z' {
			b.WriteRune(r + 32)
		} else {
			b.WriteRune('_')
		}
	}
	return strings.Trim(b.String(), "_")
}

func splitCSV(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Snapshot returns a copy safe for concurrent reads.
func (c *Config) Snapshot() Config {
	c.mu.RLock()
	defer c.mu.RUnlock()
	cp := *c
	cp.WANs = append([]WANConfig(nil), c.WANs...)
	cp.LANIfaces = append([]string(nil), c.LANIfaces...)
	return cp
}

func (c *Config) Mutate(fn func(*Config)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fn(c)
	normalizeWANs(c)
}

func (c *Config) Save() error {
	c.mu.RLock()
	b, err := json.MarshalIndent(c, "", "  ")
	c.mu.RUnlock()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.ConfigPath), 0o755); err != nil {
		return err
	}
	tmp := c.ConfigPath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.ConfigPath)
}

// PublicConfig is the sanitized configuration sent to the browser.
type PublicConfig struct {
	RouterOSURL  string      `json:"ros_url"`
	Username     string      `json:"username"`
	Insecure     bool        `json:"insecure"`
	PollSeconds  int         `json:"poll_seconds"`
	ProbeSeconds int         `json:"probe_seconds"`
	ProbeCount   int         `json:"probe_count"`
	WANs         []WANConfig `json:"wans"`
	LANIfaces    []string    `json:"lan_ifaces"`
	RouterWAN    string      `json:"router_wan"`
	Strategy     string      `json:"strategy"`
	AutoPilot    bool        `json:"autopilot"`
	AutoApply    bool        `json:"auto_apply"`
	ManageDHCP   bool        `json:"manage_dhcp"`
	LLMEnabled   bool        `json:"llm_enabled"`
	LLMModel     string      `json:"llm_model"`
	LLMBaseURL   string      `json:"llm_base_url"`
	HasLLMKey    bool        `json:"has_llm_key"`
	HasPassword  bool        `json:"has_password"`
	SaveSeconds  int         `json:"save_seconds"`
	Version      string      `json:"version"`
}

func (c *Config) Public() PublicConfig {
	s := c.Snapshot()
	return PublicConfig{
		RouterOSURL:  s.RouterOSURL,
		Username:     s.Username,
		Insecure:     s.Insecure,
		PollSeconds:  s.PollSeconds,
		ProbeSeconds: s.ProbeSeconds,
		ProbeCount:   s.ProbeCount,
		WANs:         s.WANs,
		LANIfaces:    s.LANIfaces,
		RouterWAN:    s.RouterWAN,
		Strategy:     s.Strategy,
		AutoPilot:    s.AutoPilot,
		AutoApply:    s.AutoApply,
		ManageDHCP:   s.ManageDHCP,
		LLMEnabled:   s.LLM.Enabled,
		LLMModel:     s.LLM.Model,
		LLMBaseURL:   s.LLM.BaseURL,
		HasLLMKey:    s.LLM.APIKey != "",
		HasPassword:  s.UIPassword != "",
		SaveSeconds:  s.SaveSeconds,
		Version:      appVersion,
	}
}
