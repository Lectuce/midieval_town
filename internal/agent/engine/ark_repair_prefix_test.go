package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
)

func TestRepairPrefixIdentityAndColdConcurrency(t *testing.T) {
	var creates atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b arkRequest
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			t.Error(err)
			return
		}
		if b.Caching.Prefix {
			if len(b.Input) != 1 || b.Input[0].Role != "system" || b.Input[0].Content != "fixed rules" && b.Input[0].Content != "v2" {
				t.Errorf("private data in prefix: %+v", b.Input)
			}
			fmt.Fprintf(w, `{"id":"prefix-%d","status":"completed","usage":{"input_tokens":300,"output_tokens":0}}`, creates.Add(1))
			return
		}
		if len(b.Input) != 2 || b.Input[0].Role != "system" || b.Input[1].Role != "user" || b.PreviousID == "" || b.MaxOutput != 100 {
			t.Errorf("invalid dynamic request: %+v", b)
		}
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"reasoning"},{"role":"assistant","type":"message","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":370,"input_tokens_details":{"cached_tokens":0},"output_tokens":1}}`)
	}))
	defer srv.Close()
	cache, err := NewArkRepairPrefix(srv.URL+"/responses", "test")
	if err != nil {
		t.Fatal(err)
	}
	run := func(model, role, rules, tools, private string, disabled bool) {
		e := policyEngine(t, &policyModel{}, func(c *Config) {
			c.AttemptTimeout = time.Second * 3
			c.TurnTimeout = time.Second * 4
			c.Model = model
			c.RepairPrefix = cache
			c.DefaultCapabilities.DisableThinking = disabled
		})
		result, err := e.RunTurn(context.Background(), TurnRequest{Scope: Scope{AgentID: role}, CacheRepairRules: true, StaticSystemPrompt: rules, SystemPrompt: private, Input: private, ToolSet: "npc", StructuredOutput: &StructuredOutputSpec{ToolName: tools}})
		if err != nil || result.Text != "ok" {
			t.Errorf("native decision: %v %+v", err, result)
		}
		if err == nil && result.Messages[len(result.Messages)-1].Content[0].OfText.Text != "ok" {
			t.Error("missing SDK turn history")
		}
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			run("model-v1", "merchant", "fixed rules", "tool", "private-"+fmt.Sprint(i), false)
		}(i)
	}
	wg.Wait()
	if creates.Load() != 1 {
		t.Fatalf("concurrent cold writes=%d", creates.Load())
	}
	run("model-v1", "blacksmith", "fixed rules", "tool", "new", false)
	run("model-v2", "merchant", "fixed rules", "tool", "new", false)
	run("model-v1", "merchant", "v2", "tool", "new", false)
	run("model-v1", "merchant", "fixed rules", "new-tool", "new", false)
	run("model-v1", "merchant", "fixed rules", "tool", "new", true)
	if creates.Load() != 6 {
		t.Fatalf("cache identity collision, writes=%d", creates.Load())
	}
}

func TestRepairPrefixRejectsShortWritesAndPreservesUnknownUsage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b arkRequest
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b.Caching.Prefix {
			fmt.Fprint(w, `{"status":"completed","id":"short","usage":{"input_tokens":255,"output_tokens":0}}`)
		} else {
			fmt.Fprint(w, `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"usage":{"input_tokens":500,"output_tokens":1024},"output":[]}`)
		}
	}))
	defer srv.Close()
	cache, err := NewArkRepairPrefix(srv.URL+"/responses", "test")
	if err != nil {
		t.Fatal(err)
	}
	_, err = cache.post(context.Background(), arkRequest{Caching: arkCaching{Prefix: true}})
	if err == nil {
		t.Fatal("accepted a subthreshold prefix")
	}
	m, err := cache.post(context.Background(), arkRequest{PreviousID: "existing"})
	if err != nil || m.StopReason != anthropic.StopReasonMaxTokens || m.Usage.JSON.InputTokens.Valid() {
		t.Fatalf("truncation or missing cache usage lost: %v %v", m, err)
	}
}

func TestArkUnsuccessfulResponsePreservesReportedUsage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"status":"failed","usage":{"input_tokens":800,"output_tokens":5,"input_tokens_details":{"cached_tokens":400}}}`)
	}))
	defer srv.Close()
	cache, err := NewArkRepairPrefix(srv.URL+"/responses", "test")
	if err != nil {
		t.Fatal(err)
	}
	m, err := cache.post(context.Background(), arkRequest{PreviousID: "existing"})
	if err == nil || m == nil || !m.Usage.JSON.InputTokens.Valid() || m.Usage.CacheReadInputTokens != 400 || m.StopReason != "" {
		t.Fatalf("unexpected usage or completion: %v %v", m, err)
	}
}

func TestArkPrefixLengthStopsPartialDecisionAndUsesFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b arkRequest
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			t.Error(err)
			return
		}
		if b.Caching.Prefix {
			fmt.Fprint(w, `{"id":"rules","status":"completed","usage":{"input_tokens":400,"output_tokens":0}}`)
			return
		}
		fmt.Fprint(w, `{"status":"incomplete","incomplete_details":{"reason":"length"},"usage":{"input_tokens":800,"output_tokens":1024,"input_tokens_details":{"cached_tokens":400}}}`)
	}))
	defer srv.Close()
	cache, err := NewArkRepairPrefix(srv.URL+"/responses", "test")
	if err != nil {
		t.Fatal(err)
	}
	model := &policyModel{fn: func(context.Context, anthropic.MessageNewParams, func(string) error) (*anthropic.Message, error) {
		return good(t), nil
	}}
	e := policyEngine(t, model, func(c *Config) {
		c.RepairPrefix = cache
		c.AttemptTimeout = time.Second
		c.TurnTimeout = 3 * time.Second
		c.Routes = map[string]ModelRoute{"transport_payer": {Model: "native", Fallback: "backup", UseArkPrefix: true}}
	})
	req := TurnRequest{ToolSet: "npc", ModelRoute: "transport_payer", StaticSystemPrompt: "fixed", Input: "current offer", StructuredOutput: &StructuredOutputSpec{ToolName: "reply"}}
	got, err := e.RunTurn(context.Background(), req)
	if err != nil || len(model.calls) != 1 || model.calls[0] != "backup" || got.Text != "你好。" {
		t.Fatalf("fallback calls=%v result=%+v err=%v", model.calls, got, err)
	}
}
