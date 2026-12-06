package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	neg "cybertown/internal/game/negotiation"
	"cybertown/internal/game/repair"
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
			if input.Kind != neg.DiscussionCounter || input.Request.Goal != neg.GoalDirectTerms {
				t.Fatal("explicit bargain should bypass director")
			}
			return `{"action":"clarify","speech":"我暂时坚持原报价。","topic":"price","reason":"希望了解是否有其他余地"}`
		case 3:
			var plan map[string]any
			_ = json.Unmarshal([]byte(sampleOutput(t, "mini_director")), &plan)
			plan["source_event_id"] = input.SourceEventID
			plan["evidence_event_ids"] = []string{input.SourceEventID}
			raw, _ := json.Marshal(plan)
			return string(raw)
		case 4:
			if input.Kind != neg.DiscussionClarify || input.Request == nil || input.Request.Question == "" {
				t.Fatalf("director question was not delivered: %+v", input)
			}
			return `{"action":"clarify","speech":"最多可以付10枚，不过希望控制在4枚。","topic":"price","reason":"说明付款偏好与上限","disclose":["max_price_coins"]}`
		case 5:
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
	if len(trace) != 5 || len(r.Calls) != 5 {
		t.Fatalf("incomplete chain: %+v", result)
	}
	for i, row := range trace {
		if row["committed"] != true || r.Calls[i]["decision_valid"] != true {
			t.Fatalf("step %d failed: %+v", i, row)
		}
	}
	reply := trace[3]["decision"].(neg.DiscussionDecision)
	request := trace[3]["input"].(neg.DiscussionInput).Request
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

func TestPairedCoordinationFixturesThroughRealAgents(t *testing.T) {
	t.Setenv("MODEL", "test-model")
	for _, fixtureName := range []string{"coordination_flexible", "coordination_tight"} {
		t.Run(fixtureName, func(t *testing.T) {
			model := discussionModelFunc(func(p anthropic.MessageNewParams) string {
				var input neg.DiscussionInput
				for _, m := range p.Messages {
					for _, b := range m.Content {
						if b.OfText != nil {
							_ = json.Unmarshal([]byte(b.OfText.Text), &input)
						}
					}
				}
				d := neg.DiscussionDecision{}
				switch input.Kind {
				case neg.DiscussionDirector:
					if input.Self != nil || len(input.AvailableMethods) != 0 {
						t.Fatal("private context leaked")
					}
					d = neg.DiscussionDecision{Action: "ask_clarification", Target: "merchant", Topic: "duration", Goal: neg.GoalDeadline, Question: "最晚什么时候需要用车？", Purpose: "确定慢修能否满足用车时间", Reason: "低价修法需要120分钟，期限还未公开", SourceEventID: input.SourceEventID, EvidenceEventIDs: []string{input.SourceEventID}}
					for _, c := range input.Coordination.KnownConditions {
						if c.Field != "deadline" {
							continue
						}
						var deadline struct {
							NeededBy string `json:"needed_by"`
						}
						if err := json.Unmarshal(c.Value, &deadline); err != nil {
							t.Fatal(err)
						}
						if deadline.NeededBy == "1348-05-01T09:30:00Z" {
							d = neg.DiscussionDecision{Action: "end", Reason: "慢修赶不上期限，快修超出预算。", SourceEventID: input.SourceEventID, EvidenceEventIDs: []string{input.SourceEventID}}
						} else {
							d.Action, d.Target, d.Topic, d.Goal = "request_counteroffer", "blacksmith", "price", neg.GoalRevisedTerms
							d.Question, d.Purpose, d.Reason = "根据中午期限和3枚预算，是否愿意用修整旧件方案报价？", "验证双方能否接受慢修的费用与时间", "新公开期限允许120分钟的修法"
						}
					}
				case neg.DiscussionClarify:
					d = neg.DiscussionDecision{Action: "clarify", Speech: "按我的用车期限办。", Topic: "duration", Reason: "说明用车时间", Disclose: []string{"deadline"}}
				case neg.DiscussionCounter:
					d = neg.DiscussionDecision{Action: "counteroffer", Speech: "你同意的话，3枚、120分钟修整旧件。", Terms: &neg.DiscussionTerms{MethodID: repair.MethodReuseParts, MethodRevision: 1, NeedRevision: 1, PriceCoins: 3, MaterialCount: 2, DurationMinutes: 120}}
				case neg.DiscussionReview:
					d = neg.DiscussionDecision{Action: "accept_proposal", Speech: "同意这个方案。"}
				default:
					t.Fatalf("unexpected kind: %s", input.Kind)
				}
				raw, _ := json.Marshal(d)
				return string(raw)
			})
			budget := 10
			r := &Recorder{Remaining: &budget, Model: model}
			result := run(context.Background(), Case{ID: fixtureName, Kind: "negotiation", Fixture: fixtureName}, r, t.TempDir())
			if result["error"] != nil {
				t.Fatal(result)
			}
			v := result["view"].(neg.MeetingView)
			if v.DirectorCalls != 2 || result["fixture_setup"] == nil {
				t.Fatal("missing causal evidence", result)
			}
			if fixtureName == "coordination_flexible" {
				if v.Execution == nil || v.Execution.Status != "completed" || len(r.Calls) != 5 {
					t.Fatal("repair chain incomplete", result)
				}
			} else if v.Status != neg.NegotiationStatusBlocked || len(r.Calls) != 3 || !reflect.DeepEqual(result["before"], result["after"]) {
				t.Fatal("incompatible constraints did not stop safely", result)
			}
		})
	}
}
