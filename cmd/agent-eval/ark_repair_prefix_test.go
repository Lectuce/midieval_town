package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"cybertown/internal/agent/engine"
	"github.com/anthropics/anthropic-sdk-go"
)

// Exercise Agent -> Engine -> native HTTP -> validator -> GameService, across
// independent fixtures whose engines share only the fixed-prefix store.
func TestArkPrefixThroughRepairAndRecorder(t *testing.T) {
	t.Setenv("MODEL", "doubao-test-version")
	t.Setenv("STRUCTURED_TOOL_CHOICE", "false")
	t.Setenv("NPC_DISCUSSION_DISABLE_THINKING", "false")
	t.Setenv("NPC_DISCUSSION_MODEL", "")
	var writes, reads int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("wrong endpoint or authentication")
		}
		var b struct {
			Model    string
			Input    []struct{ Role, Content string }
			Previous string `json:"previous_response_id"`
			Thinking json.RawMessage
			Caching  struct {
				Type   string
				Prefix bool
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			t.Error(err)
			return
		}
		if b.Model != "doubao-test-version" || b.Caching.Type != "enabled" || len(b.Thinking) != 0 {
			t.Error("model, thinking or caching changed")
		}
		if b.Caching.Prefix {
			writes++
			if b.Previous != "" || len(b.Input) != 1 || b.Input[0].Role != "system" || !strings.Contains(b.Input[0].Content, "动作字段约束") {
				t.Error("unexpected prefix contents")
			}
			fmt.Fprintf(w, `{"id":"rules-%d","status":"completed","usage":{"input_tokens":950,"output_tokens":0}}`, writes)
			return
		}
		reads++
		if len(b.Input) != 1 || !strings.Contains(b.Input[0].Content, `"actor_id":"merchant"`) || b.Previous != fmt.Sprintf("rules-%d", writes) {
			t.Error("did not use original prefix with current private input")
		}
		if reads == 2 {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":{"code":"response_not_found","param":"previous_response_id"}}`)
			return
		}
		fmt.Fprint(w, `{"id":"business-id-must-not-be-reused","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"{\"action\":\"accept_proposal\",\"speech\":\"我同意当前报价。\"}"}]}],"usage":{"input_tokens":1550,"output_tokens":30,"input_tokens_details":{"cached_tokens":950}}}`)
	}))
	defer srv.Close()
	cache, err := engine.NewArkRepairPrefix(srv.URL+"/responses", "test")
	if err != nil {
		t.Fatal(err)
	}
	budget := 8
	for i := 0; i < 3; i++ {
		r := &Recorder{Model: scripted{"unexpected"}, repairPrefix: cache, Remaining: &budget}
		result := run(context.Background(), Case{ID: "normal", Kind: "negotiation", Fixture: "normal"}, r, t.TempDir())
		if result["error"] != nil || result["after"].(map[string]any)["jobs"] != int64(1) {
			t.Fatalf("fixture %d: %v", i, result["error"])
		}
		last := r.Calls[len(r.Calls)-1]
		u := last["usage"].(anthropic.Usage)
		if last["ark_prefix_operation"] != "reuse" || last["decision_valid"] != true || u.InputTokens != 600 || u.CacheReadInputTokens != 950 {
			t.Fatalf("incorrect reuse or usage: %v", last)
		}
		for _, c := range r.Calls {
			if c["ark_prefix_operation"] == "create" && c["decision_valid"] != nil {
				t.Fatal("creation was graded as a decision")
			}
		}
	}
	if writes != 2 || reads != 4 || budget != 2 {
		t.Fatalf("writes=%d reads=%d remaining=%d", writes, reads, budget)
	}
}
