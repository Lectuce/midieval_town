package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
)

// ArkRepairPrefix is shared by the repair workers using one endpoint and credential.
// Entries contain only IDs for invariant rules, never a business response ID.
type ArkRepairPrefix struct {
	endpoint string
	apiKey   string
	client   *http.Client
	mu       sync.Mutex
	entries  map[[32]byte]*prefixEntry
}

type prefixEntry struct {
	ready   chan struct{}
	id      string
	expires time.Time
	err     error
}

func NewArkRepairPrefix(endpoint, apiKey string) (*ArkRepairPrefix, error) {
	if endpoint == "" {
		return nil, nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !strings.HasSuffix(u.Path, "/responses") ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"))) {
		return nil, errors.New("ARK_REPAIR_RESPONSES_URL must be a full HTTPS /responses endpoint")
	}
	if apiKey == "" {
		return nil, errors.New("Ark Responses requires an API key")
	}
	return &ArkRepairPrefix{endpoint: endpoint, apiKey: apiKey, entries: make(map[[32]byte]*prefixEntry),
		client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

type arkInput struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}
type arkCaching struct {
	Type   string `json:"type"`
	Prefix bool   `json:"prefix,omitempty"`
}
type arkThinking struct {
	Type string `json:"type"`
}
type arkRequest struct {
	Store      bool         `json:"store"`
	Model      string       `json:"model"`
	Input      []arkInput   `json:"input"`
	Caching    arkCaching   `json:"caching"`
	PreviousID string       `json:"previous_response_id,omitempty"`
	Thinking   *arkThinking `json:"thinking,omitempty"`
	MaxOutput  int64        `json:"max_output_tokens,omitempty"`
	ExpireAt   int64        `json:"expire_at,omitempty"`
}

var errPrefixExpired = errors.New("Ark prefix expired or not found")
var errPrefixBudget = errors.New("repair prefix request budget exhausted")

func (e *Engine) generateWithRepairPrefix(ctx context.Context, req TurnRequest, p anthropic.MessageNewParams, budget *turnBudget) (*anthropic.Message, error) {
	cache := e.config.RepairPrefix
	create := arkRequest{Model: string(p.Model), Store: true, Caching: arkCaching{Type: "enabled", Prefix: true},
		Input: []arkInput{{Role: "system", Content: req.StaticSystemPrompt}}}
	if p.Thinking.OfDisabled != nil {
		create.Thinking = &arkThinking{Type: "disabled"}
	}
	// Include effective tool definitions and role even if the current plain-JSON
	// route has identical static rules for both participants.
	raw, err := json.Marshal([]any{req.Scope.AgentID, create, p.Tools, req.StructuredOutput})
	if err != nil {
		return nil, err
	}
	key := sha256.Sum256(raw)
	request := arkRequest{Model: create.Model, Store: true, Caching: arkCaching{Type: "enabled"}, Thinking: create.Thinking, MaxOutput: p.MaxTokens}
	if req.SystemPrompt != "" {
		request.Input = append(request.Input, arkInput{"system", req.SystemPrompt})
	}
	request.Input = append(request.Input, arkInput{"user", req.Input})
	first := true // generate already reserved one model call for this attempt.
	send := func(operation string, body arkRequest) (*anthropic.Message, error) {
		if !first {
			if budget.calls >= e.config.MaxModelCalls {
				return nil, errPrefixBudget
			}
			budget.calls++
		}
		first = false
		do := func() (*anthropic.Message, error) { return cache.post(ctx, body) }
		if observe := e.config.ObserveRepairRequest; observe != nil {
			return observe(operation, p, do)
		}
		return do()
	}
	for i := 0; i < 2; i++ {
		entry, err := cache.get(ctx, key, func(expires time.Time) (string, error) {
			create.ExpireAt = expires.Unix()
			m, err := send("create", create)
			if err != nil {
				return "", err
			}
			return m.ID, nil
		})
		if err != nil {
			return nil, err
		}
		request.PreviousID = entry.id
		m, err := send("reuse", request)
		if !errors.Is(err, errPrefixExpired) {
			return m, err
		}
		cache.mu.Lock()
		if cache.entries[key] == entry {
			delete(cache.entries, key)
		}
		cache.mu.Unlock()
	}
	return nil, errPrefixExpired
}

func (c *ArkRepairPrefix) get(ctx context.Context, key [32]byte, create func(time.Time) (string, error)) (*prefixEntry, error) {
	c.mu.Lock()
	entry := c.entries[key]
	if entry != nil && time.Now().Before(entry.expires) {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-entry.ready:
			return entry, entry.err
		}
	}
	entry = &prefixEntry{ready: make(chan struct{}), expires: time.Now().Add(time.Hour)}
	c.entries[key] = entry
	c.mu.Unlock()

	id, err := create(entry.expires)
	c.mu.Lock()
	entry.id, entry.err = id, err
	if err != nil && c.entries[key] == entry {
		delete(c.entries, key)
	}
	close(entry.ready)
	c.mu.Unlock()
	return entry, err
}

type arkResponse struct {
	Model      string     `json:"model"`
	Caching    arkCaching `json:"caching"`
	ID         string     `json:"id"`
	Status     string     `json:"status"`
	Incomplete struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Output []struct {
		Type    string `json:"type"`
		Role    string `json:"role"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"output"`
	Usage *struct {
		Input   *int64 `json:"input_tokens"`
		Output  *int64 `json:"output_tokens"`
		Details struct {
			Cached *int64 `json:"cached_tokens"`
		} `json:"input_tokens_details"`
	} `json:"usage"`
}

func (c *ArkRepairPrefix) post(ctx context.Context, body arkRequest) (*anthropic.Message, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		var problem struct {
			Error struct{ Code, Param, Message string }
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&problem)
		diagnostic := strings.ToLower(problem.Error.Code + " " + problem.Error.Param + " " + problem.Error.Message)
		if body.PreviousID != "" && (resp.StatusCode == 410 || ((resp.StatusCode == 400 || resp.StatusCode == 404) &&
			(strings.Contains(diagnostic, "previous_response") || strings.Contains(diagnostic, "response id") || strings.Contains(diagnostic, "responsenotfound") || strings.Contains(diagnostic, "response_not_found") || strings.Contains(diagnostic, "cache expired")))) {
			return nil, errPrefixExpired
		}
		if body.Caching.Prefix {
			// Creation carries only static rules. Keep the provider's diagnostic
			// without writing the bearer token, prompt or raw response body.
			detail := problem.Error.Code + " " + problem.Error.Param + " " + problem.Error.Message
			detail = strings.ReplaceAll(detail, c.apiKey, "[redacted]")
			for _, input := range body.Input {
				if input.Content != "" {
					detail = strings.ReplaceAll(detail, input.Content, "[prompt]")
				}
			}
			log.Printf("Ark repair prefix create=true HTTP status=%d diagnostic=%.400q", resp.StatusCode, strings.TrimSpace(detail))
		} else {
			log.Printf("Ark repair prefix create=false HTTP status=%d", resp.StatusCode)
		}
		return nil, &anthropic.Error{StatusCode: resp.StatusCode, Request: req, Response: resp}
	}
	var out arkResponse
	if err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode Ark response: %w", err)
	}
	m := &anthropic.Message{ID: out.ID, Role: "assistant", Model: anthropic.Model(body.Model), StopReason: anthropic.StopReasonEndTurn}
	if out.Model != "" {
		m.Model = anthropic.Model(out.Model)
	}
	u := out.Usage
	if u != nil && u.Input != nil && u.Output != nil && (body.Caching.Prefix || u.Details.Cached != nil) {
		var read int64
		if u.Details.Cached != nil {
			read = *u.Details.Cached
		}
		if read < 0 || *u.Input < read || *u.Output < 0 {
			return nil, errors.New("invalid Ark usage")
		}
		normalized, _ := json.Marshal(map[string]int64{"input_tokens": *u.Input - read, "cache_read_input_tokens": read, "output_tokens": *u.Output})
		if err = json.Unmarshal(normalized, &m.Usage); err != nil {
			return nil, err
		}
	}
	if out.Caching.Type != "" && out.Caching.Type != "enabled" {
		log.Printf("Ark prefix caching mismatch type=%.64q", out.Caching.Type)
		return m, errors.New("Ark Responses did not enable requested caching")
	}
	if out.Status != "completed" {
		// Record usage returned by the provider even when no business decision can be accepted.
		log.Printf("Ark prefix incomplete status=%.64q reason=%.64q", out.Status, out.Incomplete.Reason)
		if out.Status != "incomplete" {
			m.StopReason = ""
			return m, errors.New("Ark response did not complete")
		}
		switch out.Incomplete.Reason {
		case "length", "max_output_tokens", "max_tokens":
			m.StopReason = anthropic.StopReasonMaxTokens
		default:
			m.StopReason = ""
			return m, errors.New("Ark response did not complete")
		}
	}
	if body.Caching.Prefix {
		if out.ID == "" || out.Status != "completed" || u == nil || u.Input == nil || *u.Input < 256 || u.Output == nil || *u.Output != 0 {
			return m, errors.New("Ark prefix creation requires a completed write, an ID, >=256 input tokens and zero output tokens")
		}
		log.Printf("Ark repair prefix created model=%s input_tokens=%d", body.Model, *u.Input)
		return m, nil
	}
	for _, item := range out.Output {
		if item.Type == "reasoning" {
			continue
		}
		if item.Type != "message" || item.Role != "assistant" {
			return m, invalidOutput{}
		}
		for _, part := range item.Content {
			if part.Type != "output_text" {
				return m, invalidOutput{}
			}
			// SDK union accessors (including ToParam for turn history) use the original JSON.
			raw, _ := json.Marshal(map[string]string{"type": "text", "text": part.Text})
			var block anthropic.ContentBlockUnion
			if err := json.Unmarshal(raw, &block); err != nil {
				return m, err
			}
			m.Content = append(m.Content, block)
		}
	}
	log.Printf("Ark repair prefix reuse model=%s usage_known=%t cached_tokens=%d", body.Model, m.Usage.JSON.InputTokens.Valid(), m.Usage.CacheReadInputTokens)
	return m, nil
}
