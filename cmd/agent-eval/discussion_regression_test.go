package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	neg "cybertown/internal/game/negotiation"
	"github.com/anthropics/anthropic-sdk-go"
)

type discussionModelFunc func(anthropic.MessageNewParams) string

func (f discussionModelFunc) Generate(_ context.Context, p anthropic.MessageNewParams) (*anthropic.Message, error) {
	raw, _ := json.Marshal(map[string]any{
		"type": "message", "role": "assistant", "stop_reason": "end_turn",
		"content": []map[string]string{{"type": "text", "text": f(p)}},
	})
	var m anthropic.Message
	err := json.Unmarshal(raw, &m)
	return &m, err
}

func sampleOutput(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "game", "negotiation", "testdata", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var sample struct{ Output string }
	if err := json.Unmarshal(raw, &sample); err != nil {
		t.Fatal(err)
	}
	return sample.Output
}

// Replay measured failures through the actual agents, Engine, recorder and
// GameService. Subsequent responses are scripted, not a live model score.
func TestRecordedMiniFailuresContinueThroughDeliveredQuestionAndNPCReply(t *testing.T) {
	t.Setenv("MODEL", "test-model")
	index := 0
	model := discussionModelFunc(func(p anthropic.MessageNewParams) string {
		var input neg.DiscussionInput
		for _, m := range p.Messages {
			for _, b := range m.Content {
				if b.OfText != nil {
					_ = json.Unmarshal([]byte(b.OfText.Text), &input)
				}
			}
		}
		index++
		switch index {
		case 1:
			return sampleOutput(t, "mini_review")
		case 2:
			return sampleOutput(t, "mini_director")
		case 3:
			if input.Kind != neg.DiscussionClarify || input.Request == nil || input.Request.Question == "" {
				t.Fatalf("director question was not delivered: %+v", input)
			}
			return `{"action":"clarify","speech":"最多可以付10枚，不过希望控制在4枚。","topic":"price","reason":"说明付款偏好与上限","disclose":["max_price_coins"]}`
		case 4:
			if input.Kind != neg.DiscussionDirector {
				t.Fatalf("unexpected follow-up: %s", input.Kind)
			}
			raw, _ := json.Marshal(map[string]any{
				"action": "end", "reason": "结束本次讨论，保留原报价。",
				"source_event_id": input.SourceEventID, "evidence_event_ids": []string{input.SourceEventID},
			})
			return string(raw)
		default:
			t.Fatalf("unexpected extra model call: %d", index)
			return ""
		}
	})
	budget := 10
	r := &Recorder{Model: model, Remaining: &budget}
	result := run(context.Background(), Case{ID: "recorded-mini", Kind: "negotiation", Fixture: "normal"}, r, t.TempDir())
	if result["error"] != nil {
		t.Fatal(result)
	}
	trace := result["trace"].([]map[string]any)
	if len(trace) != 4 || len(r.Calls) != 4 {
		t.Fatalf("incomplete chain: %+v", result)
	}
	for i, row := range trace {
		if row["committed"] != true || r.Calls[i]["decision_valid"] != true {
			t.Fatalf("step %d failed: %+v", i, row)
		}
	}
	reply := trace[2]["decision"].(neg.DiscussionDecision)
	request := trace[2]["input"].(neg.DiscussionInput).Request
	if reply.ReplyToEventID != request.EventID {
		t.Fatal("reply not bound to delivered request")
	}
	if !reflect.DeepEqual(result["before"], result["after"]) {
		t.Fatal("clarification/stop changed repair resources", result)
	}
	view := result["view"].(neg.MeetingView)
	if view.Status != neg.NegotiationStatusBlocked {
		t.Fatalf("expected explicit stop: %+v", view)
	}
}

func TestRecorderReportsProductionValidationReason(t *testing.T) {
	t.Setenv("MODEL", "test-model")
	budget := 5
	r := &Recorder{Remaining: &budget, Model: discussionModelFunc(func(anthropic.MessageNewParams) string {
		return `{"action":"accept_proposal","speech":"同意","terms":{"price_coins":1}}`
	})}
	result := run(context.Background(), Case{ID: "invalid-terms", Kind: "negotiation", Fixture: "normal"}, r, t.TempDir())
	if result["error"] == nil || len(r.Calls) == 0 {
		t.Fatal("invalid output accepted", result)
	}
	for _, call := range r.Calls {
		if call["decision_valid"] != false || call["validation_error"] != "协商输入不合法: terms_without_counteroffer" {
			t.Fatal("missing validation diagnosis", call)
		}
	}
	if !reflect.DeepEqual(result["before"], result["after"]) {
		t.Fatal("rejected decision changed state", result)
	}
}
