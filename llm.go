package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type LLMClient struct {
	cfg *Config
	hc  *http.Client
}

func NewLLM(c *Config) *LLMClient {
	return &LLMClient{cfg: c, hc: &http.Client{Timeout: 90 * time.Second}}
}

func (l *LLMClient) endpoint() string {
	s := l.cfg.Snapshot()
	base := strings.TrimRight(strings.TrimSpace(s.LLM.BaseURL), "/")
	if strings.HasSuffix(base, "/chat/completions") {
		return base
	}
	if strings.HasSuffix(base, "/v1") {
		return base + "/chat/completions"
	}
	return base + "/v1/chat/completions"
}

type llmRequest struct {
	Model       string        `json:"model"`
	Messages    []ChatMessage `json:"messages"`
	Temperature float64       `json:"temperature"`
	MaxTokens   int           `json:"max_tokens,omitempty"`
}

type llmResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (l *LLMClient) Chat(msgs []ChatMessage) (string, error) {
	s := l.cfg.Snapshot()
	if s.LLM.APIKey == "" {
		return "", fmt.Errorf("no API key")
	}
	body := llmRequest{Model: s.LLM.Model, Messages: msgs, Temperature: 0.2, MaxTokens: 1200}
	b, _ := json.Marshal(body)
	req, err := http.NewRequest("POST", l.endpoint(), bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.LLM.APIKey)
	resp, err := l.hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		var er llmResponse
		if json.Unmarshal(data, &er) == nil && er.Error != nil {
			return "", fmt.Errorf("LLM %d: %s", resp.StatusCode, er.Error.Message)
		}
		return "", fmt.Errorf("LLM %d: %s", resp.StatusCode, truncate(string(data), 200))
	}
	var out llmResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return "", err
	}
	if len(out.Choices) == 0 {
		return "", fmt.Errorf("empty LLM response")
	}
	return out.Choices[0].Message.Content, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
