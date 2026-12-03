package main

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ROSClient is a minimal RouterOS v7 REST client. It only uses the standard
// library so the container image stays tiny and dependency-free.
type ROSClient struct {
	mu    sync.RWMutex
	base  string
	user  string
	pass  string
	insec bool
	hc    *http.Client

	reachable bool
	lastErr   string
	info      RouterInfo
	cacheAt   time.Time
	cache     map[string][]map[string]any
}

func NewROS(c *Config) *ROSClient {
	s := c.Snapshot()
	r := &ROSClient{
		base:  strings.TrimRight(s.RouterOSURL, "/"),
		user:  s.Username,
		pass:  s.Password,
		insec: s.Insecure,
		hc: &http.Client{
			Timeout: 20 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig:     &tls.Config{InsecureSkipVerify: s.Insecure},
				MaxIdleConns:        8,
				MaxIdleConnsPerHost: 4,
				IdleConnTimeout:     60 * time.Second,
			},
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	return r
}

func (r *ROSClient) Reconfigure(c *Config) {
	s := c.Snapshot()
	r.mu.Lock()
	r.base = strings.TrimRight(s.RouterOSURL, "/")
	r.user = s.Username
	r.pass = s.Password
	r.insec = s.Insecure
	r.hc.Transport = &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: s.Insecure},
	}
	r.mu.Unlock()
}

func (r *ROSClient) Base() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.base
}

func (r *ROSClient) do(method, path string, body any, out any) error {
	r.mu.RLock()
	base, user, pass := r.base, r.user, r.pass
	r.mu.RUnlock()

	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	u := base + "/rest/" + strings.TrimLeft(path, "/")
	req, err := http.NewRequest(method, u, rd)
	if err != nil {
		return err
	}
	req.SetBasicAuth(user, pass)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	start := time.Now()
	resp, err := r.hc.Do(req)
	if err != nil {
		r.fail(err)
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		r.fail(err)
		return err
	}
	rtt := float64(time.Since(start).Microseconds()) / 1000.0
	if resp.StatusCode >= 400 {
		msg := strings.TrimSpace(string(data))
		var e map[string]any
		if json.Unmarshal(data, &e) == nil {
			if m, ok := e["message"].(string); ok {
				msg = m
			} else if d, ok := e["detail"].(string); ok {
				msg = d
			}
		}
		err := fmt.Errorf("routeros %s %s: %d %s", method, path, resp.StatusCode, msg)
		r.fail(err)
		return err
	}
	r.ok(rtt)
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			// Some endpoints answer with a bare string/number.
			if s, ok := out.(*string); ok {
				*s = strings.TrimSpace(string(data))
				return nil
			}
			return fmt.Errorf("decode %s: %w", path, err)
		}
	}
	return nil
}

func (r *ROSClient) fail(err error) {
	r.mu.Lock()
	r.reachable = false
	r.lastErr = err.Error()
	r.mu.Unlock()
}

func (r *ROSClient) ok(rtt float64) {
	r.mu.Lock()
	r.reachable = true
	r.lastErr = ""
	r.info.LatencyMS = rtt
	r.mu.Unlock()
}

func (r *ROSClient) Status() (bool, string, float64) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.reachable, r.lastErr, r.info.LatencyMS
}

// List returns an array result.
func (r *ROSClient) List(path string) ([]map[string]any, error) {
	var out []map[string]any
	err := r.do("GET", path, nil, &out)
	if err != nil {
		// RouterOS returns an object (not an array) when there is one item in
		// some menus; retry as a single object and wrap it.
		var one map[string]any
		if e2 := r.do("GET", path, nil, &one); e2 == nil && one != nil {
			return []map[string]any{one}, nil
		}
		return nil, err
	}
	return out, nil
}

func (r *ROSClient) GetOne(path string) (map[string]any, error) {
	var out map[string]any
	if err := r.do("GET", path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *ROSClient) Post(path string, body map[string]any) (map[string]any, error) {
	var out map[string]any
	err := r.do("POST", path, body, &out)
	return out, err
}

func (r *ROSClient) Patch(path string, body map[string]any) error {
	return r.do("PATCH", path, body, nil)
}

func (r *ROSClient) Delete(path string) error {
	return r.do("DELETE", path, nil, nil)
}

// Ping runs /ping (REST: POST /rest/ping) from a specific interface and
// aggregates the per-reply records RouterOS returns.
type PingResult struct {
	Sent     int     `json:"sent"`
	Received int     `json:"received"`
	Loss     float64 `json:"loss"`
	Min      float64 `json:"min"`
	Avg      float64 `json:"avg"`
	Max      float64 `json:"max"`
	Jitter   float64 `json:"jitter"`
	Raw      string  `json:"raw"`
	Err      bool    `json:"err"`
}

func (r *ROSClient) Ping(iface, addr string, count int) PingResult {
	body := map[string]any{"address": addr, "count": fmt.Sprintf("%d", count)}
	if iface != "" {
		body["interface"] = iface
	}
	var raw any
	err := r.do("POST", "ping", body, &raw)
	if err != nil && (strings.Contains(err.Error(), "404") || strings.Contains(strings.ToLower(err.Error()), "no such command")) {
		// Older builds expose the command as /tool/ping.
		err = r.do("POST", "tool/ping", body, &raw)
	}
	if err != nil {
		return PingResult{Loss: 100, Raw: err.Error(), Err: true}
	}
	return parsePingResponse(raw, count)
}

// parsePingResponse understands both reply shapes seen in RouterOS 7:
//   - an array with one record per echo reply (current REST API)
//   - a single summary object (older builds / some wrappers)
func parsePingResponse(raw any, count int) PingResult {
	m := map[string]any{}
	switch v := raw.(type) {
	case []any:
		if len(v) == 0 {
			return PingResult{Sent: count, Loss: 100}
		}
		var times []float64
		for _, it := range v {
			rec, ok := it.(map[string]any)
			if !ok {
				continue
			}
			m = rec
			if t := parseROSDuration(ms(rec, "time")); t > 0 {
				times = append(times, t)
			}
		}
		p := PingResult{
			Sent:     int(mf(m, "sent")),
			Received: int(mf(m, "received")),
			Loss:     mf(m, "packet-loss"),
		}
		if len(times) > 0 {
			p.Min, p.Max = times[0], times[0]
			sum := 0.0
			for _, t := range times {
				if t < p.Min {
					p.Min = t
				}
				if t > p.Max {
					p.Max = t
				}
				sum += t
			}
			p.Avg = sum / float64(len(times))
			// Jitter: mean absolute difference between consecutive replies.
			if len(times) > 1 {
				d := 0.0
				for i := 1; i < len(times); i++ {
					diff := times[i] - times[i-1]
					if diff < 0 {
						diff = -diff
					}
					d += diff
				}
				p.Jitter = d / float64(len(times)-1)
			}
		} else {
			p.Min = parseROSDuration(ms(m, "min-rtt"))
			p.Avg = parseROSDuration(ms(m, "avg-rtt"))
			p.Max = parseROSDuration(ms(m, "max-rtt"))
			p.Jitter = parseROSDuration(ms(m, "jitter"))
		}
		if p.Sent == 0 {
			p.Sent = count
		}
		if p.Received == 0 && p.Loss == 0 {
			p.Loss = 100
		}
		b, _ := json.Marshal(raw)
		p.Raw = string(b)
		return p
	case map[string]any:
		m = v
	}
	p := PingResult{
		Sent:     int(mf(m, "sent")),
		Received: int(mf(m, "received")),
		Loss:     mf(m, "packet-loss"),
		Min:      parseROSDuration(ms(m, "min-rtt")),
		Avg:      parseROSDuration(ms(m, "avg-rtt")),
		Max:      parseROSDuration(ms(m, "max-rtt")),
		Jitter:   parseROSDuration(ms(m, "jitter")),
	}
	if p.Sent == 0 {
		p.Sent = count
	}
	if p.Received == 0 && p.Loss == 0 && p.Avg == 0 {
		p.Loss = 100
	}
	b, _ := json.Marshal(m)
	p.Raw = string(b)
	return p
}

// Helpers for RouterOS' stringly typed JSON.

func ms(m map[string]any, k string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[k]; ok && v != nil {
		switch t := v.(type) {
		case string:
			return t
		case float64:
			return strconv.FormatFloat(t, 'f', -1, 64)
		case bool:
			return strconv.FormatBool(t)
		}
	}
	return ""
}

func mf(m map[string]any, k string) float64 {
	s := ms(m, k)
	if s == "" {
		return 0
	}
	s = strings.TrimSuffix(s, "%")
	f, _ := strconv.ParseFloat(s, 64)
	return f
}

func mb(m map[string]any, k string) bool {
	s := strings.ToLower(ms(m, k))
	return s == "true" || s == "yes" || s == "1"
}

func mi(m map[string]any, k string) int {
	return int(mf(m, k))
}

// parseROSDuration converts RouterOS durations such as "1w2d3h4m5s6ms7us"
// into milliseconds.
func parseROSDuration(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	// Plain number means milliseconds in RouterOS ping output.
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f
	}
	units := map[string]float64{
		"ns": 0.000001, "us": 0.001, "ms": 1, "s": 1000,
		"m": 60000, "h": 3600000, "d": 86400000, "w": 604800000,
	}
	var total float64
	num := ""
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= '0' && c <= '9') || c == '.' {
			num += string(c)
			continue
		}
		if c == ' ' || c == ',' {
			continue
		}
		// read unit letters
		j := i
		for j < len(s) && !(s[j] >= '0' && s[j] <= '9') && s[j] != '.' && s[j] != ' ' {
			j++
		}
		unit := s[i:j]
		if num != "" {
			v, _ := strconv.ParseFloat(num, 64)
			if mult, ok := units[unit]; ok {
				total += v * mult
			}
			num = ""
		}
		i = j - 1
	}
	return total
}

func q(path string, params map[string]string) string {
	if len(params) == 0 {
		return path
	}
	v := url.Values{}
	for k, val := range params {
		v.Set(k, val)
	}
	return path + "?" + v.Encode()
}
