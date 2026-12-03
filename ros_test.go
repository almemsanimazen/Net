package main

import (
	"encoding/json"
	"testing"
)

func TestParsePingArray(t *testing.T) {
	var raw any
	data := `[
	  {"avg-rtt":"2ms","host":"1.1.1.1","max-rtt":"2ms","min-rtt":"2ms","packet-loss":"0","received":"1","sent":"1","seq":"0","size":"56","time":"2ms","ttl":"64"},
	  {"avg-rtt":"3ms","host":"1.1.1.1","max-rtt":"4ms","min-rtt":"2ms","packet-loss":"0","received":"2","sent":"2","seq":"1","size":"56","time":"4ms","ttl":"64"},
	  {"avg-rtt":"3ms","host":"1.1.1.1","max-rtt":"4ms","min-rtt":"2ms","packet-loss":"33","received":"2","sent":"3","seq":"2","size":"56","status":"timeout"}
	]`
	if err := json.Unmarshal([]byte(data), &raw); err != nil {
		t.Fatal(err)
	}
	p := parsePingResponse(raw, 3)
	if p.Sent != 3 || p.Received != 2 || p.Loss != 33 {
		t.Fatalf("counters: %+v", p)
	}
	if p.Min != 2 || p.Max != 4 || p.Avg != 3 {
		t.Fatalf("rtt: %+v", p)
	}
	if p.Jitter != 2 {
		t.Fatalf("jitter: %+v", p)
	}
}

func TestParsePingObject(t *testing.T) {
	var raw any
	data := `{"avg-rtt":"551us","host":"192.168.88.10","max-rtt":"551us","min-rtt":"551us","packet-loss":"0","received":"1","sent":"1"}`
	if err := json.Unmarshal([]byte(data), &raw); err != nil {
		t.Fatal(err)
	}
	p := parsePingResponse(raw, 1)
	if p.Received != 1 || p.Avg <= 0 {
		t.Fatalf("object: %+v", p)
	}
}

func TestParsePingEmpty(t *testing.T) {
	p := parsePingResponse([]any{}, 3)
	if p.Loss != 100 {
		t.Fatalf("empty: %+v", p)
	}
}
