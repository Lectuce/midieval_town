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

func TestTransportPrefixAcrossIndependentMeetings(t *testing.T) {
	t.Setenv("MODEL", "messages-model")
	t.Setenv("ARK_TRANSPORT_DIRECTOR_PREFIX_MODEL", "native-director")
	t.Setenv("ARK_TRANSPORT_PAYER_PREFIX_MODEL", "native-payer")
	creates := map[string]int{}
	reads := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Model    string
			Input    []struct{ Role, Content string }
			Previous string `json:"previous_response_id"`
			Caching  struct{ Prefix bool }
		}
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil || len(b.Input) != 1 {
			t.Error("expected a single static or dynamic input", err)
			return
		}
		if b.Caching.Prefix {
			creates[b.Model]++
			if b.Input[0].Role != "system" || json.Valid([]byte(b.Input[0].Content)) || b.Previous != "" {
				t.Error("unexpected prefix contents")
			}
			fmt.Fprintf(w, `{"id":%q,"status":"completed","usage":{"input_tokens":400,"output_tokens":0}}`, b.Model+"-rules")
			return
		}
		reads[b.Model]++
		var state map[string]any
		if b.Previous != b.Model+"-rules" || b.Input[0].Role != "user" || json.Unmarshal([]byte(b.Input[0].Content), &state) != nil {
			t.Error("missing original prefix or current state")
		}
		text := `{"action":"contact","reason":"联系现有运力","candidate":"porter"}`
		switch b.Model {
		case "native-payer":
			if state["expected_arrival"] == nil || state["actor"] != "merchant" || state["options"] != nil {
				t.Error("incorrect payer view")
			}
			text = `{"action":"accept","speech":"我同意支付当前运费。"}`
		case "native-director":
			if state["options"] == nil || state["own_repair_need"] != nil {
				t.Error("incorrect director view")
			}
		default:
			t.Errorf("unexpected native model %q", b.Model)
		}
		fmt.Fprintf(w, `{"id":"business","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":%q}]}],"usage":{"input_tokens":800,"output_tokens":20,"input_tokens_details":{"cached_tokens":400}}}`, text)
	}))
	defer srv.Close()
	cache, err := engine.NewArkRepairPrefix(srv.URL+"/responses", "test")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		budget := 8
		r := &Recorder{Model: followupScripted{"followup_normal"}, Remaining: &budget, repairPrefix: cache}
		result := run(context.Background(), Case{ID: "followup_normal", Kind: "followup", Fixture: "followup_normal"}, r, t.TempDir())
		if result["error"] != nil || result["after"].(map[string]any)["cargo_warehouse"] != int64(100) {
			t.Fatalf("transport did not complete: %v", result["error"])
		}
	}
	for _, model := range []string{"native-director", "native-payer"} {
		if creates[model] != 1 || reads[model] != 2 {
			t.Fatalf("%s creates=%d reads=%d", model, creates[model], reads[model])
		}
	}
}

// Exercise Agent -> Engine -> native HTTP -> validator -> GameService, across
// independent fixtures whose engines share only the fixed-prefix store.
func TestArkPrefixThroughRepairAndRecorder(t *testing.T) {
	t.Setenv("ARK_REPAIR_PREFIX_MODEL", "")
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
