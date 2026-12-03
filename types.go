package main

import "time"

const appVersion = "1.0.0"

type RouterInfo struct {
	Name      string    `json:"name"`
	Model     string    `json:"model"`
	Version   string    `json:"version"`
	Uptime    string    `json:"uptime"`
	Arch      string    `json:"arch"`
	CPU       float64   `json:"cpu"`
	MemUsed   float64   `json:"mem_used"`  // MB
	MemTotal  float64   `json:"mem_total"` // MB
	Temp      float64   `json:"temp"`
	Reachable bool      `json:"reachable"`
	LastError string    `json:"last_error"`
	Updated   time.Time `json:"updated"`
	LatencyMS float64   `json:"latency_ms"` // REST round-trip, a useful proxy for router load
}

type WANState struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Iface     string  `json:"iface"`
	IP        string  `json:"ip"`
	Gateway   string  `json:"gateway"`
	Probe     string  `json:"probe"`
	Status    string  `json:"status"` // up | degraded | down | unknown
	Latency   float64 `json:"latency"`
	Loss      float64 `json:"loss"`
	Jitter    float64 `json:"jitter"`
	RxMbps    float64 `json:"rx_mbps"`
	TxMbps    float64 `json:"tx_mbps"`
	Health    float64 `json:"health"`
	Weight    float64 `json:"weight"`
	Share     float64 `json:"share"` // effective share of traffic, percent
	Capacity  float64 `json:"capacity"`
	Enabled   bool    `json:"enabled"`
	DownSince int64   `json:"down_since,omitempty"`
	Flaps     int     `json:"flaps"`
	ProbedAt  int64   `json:"probed_at"`
	HasRoute  bool    `json:"has_route"`
	RxTotal   uint64  `json:"-"`
	TxTotal   uint64  `json:"-"`
}

type WANSample struct {
	Lat    float64 `json:"l"`
	Loss   float64 `json:"o"`
	Rx     float64 `json:"r"`
	Tx     float64 `json:"t"`
	Health float64 `json:"h"`
}

type Sample struct {
	T   int64                `json:"t"`
	CPU float64              `json:"cpu"`
	WAN map[string]WANSample `json:"wan"`
}

type Insight struct {
	ID        string `json:"id"`
	Severity  string `json:"severity"` // critical | warning | info | ok
	Title     string `json:"title"`
	Detail    string `json:"detail"`
	Action    string `json:"action,omitempty"`
	ActionArg string `json:"action_arg,omitempty"`
	Label     string `json:"action_label,omitempty"`
	WAN       string `json:"wan,omitempty"`
	T         int64  `json:"t"`
}

type Event struct {
	ID       int64  `json:"id"`
	T        int64  `json:"t"`
	Severity string `json:"severity"`
	Category string `json:"category"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
}

type BalanceState struct {
	Applied   bool               `json:"applied"`
	Strategy  string             `json:"strategy"`
	Buckets   map[string]int     `json:"buckets"`
	Total     int                `json:"total"`
	LastApply int64              `json:"last_apply"`
	LastError string             `json:"last_error"`
	Managed   int                `json:"managed_rules"`
	Script    string             `json:"script,omitempty"`
	Weights   map[string]float64 `json:"weights"`
}

type Snapshot struct {
	Router   RouterInfo   `json:"router"`
	WANs     []WANState   `json:"wans"`
	Totals   Totals       `json:"totals"`
	Series   SeriesView   `json:"series"`
	Events   []Event      `json:"events"`
	Insights []Insight    `json:"insights"`
	Balance  BalanceState `json:"balance"`
	Config   PublicConfig `json:"config"`
	Score    int          `json:"score"`
	Now      int64        `json:"now"`
	Uptime   int64        `json:"uptime"`
	AuthOK   bool         `json:"auth_ok"`
}

type Totals struct {
	RxMbps float64 `json:"rx_mbps"`
	TxMbps float64 `json:"tx_mbps"`
	WANsUp int     `json:"wans_up"`
	WANs   int     `json:"wans"`
}

type SeriesView struct {
	T   []int64                         `json:"t"`
	WAN map[string]map[string][]float64 `json:"wan"`
}
