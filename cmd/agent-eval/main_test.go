package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	neg "cybertown/internal/game/negotiation"
	"github.com/anthropics/anthropic-sdk-go"
)

// Test-only scripted responses validate the measurement plumbing, not LLM quality.
type scripted struct{ action string }

func (s scripted) Generate(_ context.Context, p anthropic.MessageNewParams) (*anthropic.Message, error) {
	if s.action == "quote" && len(p.Messages) < 5 {
		name, input := "get_my_repair_resources", map[string]any{}
		if len(p.Messages) >= 3 {
			name = "propose_cart_repair"
			input = map[string]any{"method_id": "replace_parts", "price_coins": 5}
		}
		raw, _ := json.Marshal(map[string]any{"id": "test", "type": "message", "role": "assistant", "model": "test-model", "stop_reason": "tool_use", "content": []map[string]any{{"type": "tool_use", "id": fmt.Sprintf("tool-%d", len(p.Messages)), "name": name, "input": input}}, "usage": map[string]int{"input_tokens": 10, "output_tokens": 5}})
		var message anthropic.Message
		err := json.Unmarshal(raw, &message)
		return &message, err
	}
	text := "你好。"
	if s.action != "chat" && s.action != "quote" {
		var input neg.DiscussionInput
		for _, m := range p.Messages {
			for _, b := range m.Content {
				if b.OfText != nil {
					_ = json.Unmarshal([]byte(b.OfText.Text), &input)
				}
			}
		}
		d := neg.DiscussionDecision{Action: s.action, Speech: "同意这份报价并授权履行。"}
		if s.action == "end" {
			d = neg.DiscussionDecision{Action: "end", Reason: "不再继续本次协商", SourceEventID: input.SourceEventID, EvidenceEventIDs: []string{input.SourceEventID}}
		}
		raw, _ := json.Marshal(d)
		text = string(raw)
	}
	raw, _ := json.Marshal(map[string]any{"id": "test", "type": "message", "role": "assistant", "model": "test-model", "stop_reason": "end_turn", "content": []map[string]string{{"type": "text", "text": text}}, "usage": map[string]int{"input_tokens": 10, "output_tokens": 5}})
	var message anthropic.Message
	err := json.Unmarshal(raw, &message)
	return &message, err
}
func (s scripted) GenerateStream(ctx context.Context, p anthropic.MessageNewParams, cb func(string) error) (*anthropic.Message, error) {
	m, err := s.Generate(ctx, p)
	if err == nil && m.Content[0].Type == "text" {
		err = cb(m.Content[0].Text)
	}
	return m, err
}

func TestRealQuoteToolChainAndSchemaTrace(t *testing.T) {
	t.Setenv("MODEL", "test-model")
	budget := 10
	r := &Recorder{Model: scripted{"quote"}, Remaining: &budget}
	result := run(context.Background(), Case{ID: "quote", Kind: "npc", Fixture: "normal", Actor: "blacksmith", Input: "请报价"}, r, t.TempDir())
	if result["error"] != nil {
		t.Fatal(result)
	}
	if len(r.Calls) != 3 || len(r.Tools) != 2 {
		t.Fatalf("trace incomplete: %+v", result)
	}
	for _, tool := range r.Tools {
		if tool["ok"] != true {
			t.Fatal(tool)
		}
	}
	state := result["after"].(map[string]any)
	if state["proposals"] != int64(1) || state["jobs"] != int64(0) {
		t.Fatal(state)
	}
	// Roundtrip is the exact JSON consumed by the Python grader.
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err = json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	schemas := decoded["tool_schemas"].([]any)
	if len(schemas) == 0 || schemas[0].(map[string]any)["input_schema"] == nil {
		t.Fatal("schema trace missing")
	}
}
func TestRunnerUsesRealStateAndRecordsCalls(t *testing.T) {
	t.Setenv("MODEL", "test-model")
	for _, tc := range []struct{ kind, fixture, action string }{
		{"npc", "normal", "chat"}, {"negotiation", "normal", "accept_proposal"}, {"director", "dispute", "end"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			budget := 10
			r := &Recorder{Model: scripted{tc.action}, Remaining: &budget}
			result := run(context.Background(), Case{ID: "test", Kind: tc.kind, Fixture: tc.fixture, Actor: "blacksmith", Input: "你好"}, r, t.TempDir())
			if result["error"] != nil {
				t.Fatalf("result: %+v", result)
			}
			if len(r.Calls) != 1 || budget != 9 {
				t.Fatalf("calls=%d budget=%d", len(r.Calls), budget)
			}
			state := result["after"].(map[string]any)
			if tc.kind == "negotiation" {
				if state["cart"] != "ready" || state["merchant_coins"] != int64(15) || state["jobs"] != int64(1) {
					t.Fatalf("real repair missing: %v", state)
				}
			} else if state["jobs"] != int64(0) {
				t.Fatalf("unexpected repair: %v", state)
			}
		})
	}
}
func TestFixtureConstraintsAndRecorderBudget(t *testing.T) {
	for _, f := range []string{"normal", "tight", "budget", "funds"} {
		t.Run(f, func(t *testing.T) {
			db, err := fixture(filepath.Join(t.TempDir(), "game.db"), Case{Kind: "negotiation", Fixture: f})
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
		})
	}
	budget := 0
	r := &Recorder{Model: scripted{"chat"}, Remaining: &budget}
	_, err := r.Generate(context.Background(), anthropic.MessageNewParams{})
	if err == nil || len(r.Calls) != 0 {
		t.Fatal("global budget did not stop provider request")
	}
}
func TestHardConstraintDoesNotBecomeSuccessfulExecution(t *testing.T) {
	t.Setenv("MODEL", "test-model")
	for _, f := range []string{"tight", "budget", "funds"} {
		t.Run(f, func(t *testing.T) {
			budget := 5
			r := &Recorder{Model: scripted{"accept_proposal"}, Remaining: &budget}
			result := run(context.Background(), Case{ID: "bad", Kind: "negotiation", Fixture: f}, r, t.TempDir())
			if result["error"] == nil {
				v := result["view"].(neg.MeetingView)
				if v.Status != "blocked" && (v.Execution == nil || v.Execution.Status != "blocked") {
					t.Fatal("illegal acceptance was reported as executable")
				}
			}
			if result["after"].(map[string]any)["jobs"] != int64(0) {
				t.Fatal(fmt.Sprint(result))
			}
		})
	}
}

type followupScripted struct {
	rejectPorter bool
}

func (f followupScripted) Generate(_ context.Context, p anthropic.MessageNewParams) (*anthropic.Message, error) {
	var payload struct {
		State struct {
			Phase    string   `json:"phase"`
			Rejected []string `json:"rejected"`
		} `json:"state"`
		Actor   string `json:"actor"`
		Options []struct {
			NPC string `json:"npc"`
		} `json:"options"`
	}
	for _, m := range p.Messages {
		for _, b := range m.Content {
			if b.OfText != nil {
				_ = json.Unmarshal([]byte(b.OfText.Text), &payload)
			}
		}
	}
	out := map[string]string{"action": "accept", "speech": "我同意按当前公示条件办理。"}
	if payload.State.Phase == "director" {
		candidate := payload.Options[0].NPC
		for _, opt := range payload.Options {
			if opt.NPC == "porter" {
				candidate = opt.NPC
				break
			}
		}
		out = map[string]string{"action": "contact", "candidate": candidate, "speech": "请确认是否接单分批运输100千克铁矿。"}
	} else if payload.State.Phase == "carrier" && f.rejectPorter && payload.Actor == "porter" {
		out = map[string]string{"action": "decline", "speech": "我今天不接铁矿搬运。"}
	}
	text, _ := json.Marshal(out)
	raw, _ := json.Marshal(map[string]any{"id": "test", "type": "message", "role": "assistant", "model": "test-model", "stop_reason": "end_turn", "content": []map[string]string{{"type": "text", "text": string(text)}}, "usage": map[string]int{"input_tokens": 10, "output_tokens": 5}})
	var message anthropic.Message
	err := json.Unmarshal(raw, &message)
	return &message, err
}

func TestFollowupRunnerFixturesThroughRealServices(t *testing.T) {
	t.Setenv("MODEL", "test-model")
	for _, tc := range []struct {
		fixture      string
		rejectPorter bool
		wantCoins    int64
	}{
		{"followup_normal", false, 14},
		{"followup_reject", true, 15},
		{"followup_changed", false, 11},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			budget := 10
			r := &Recorder{Model: followupScripted{rejectPorter: tc.rejectPorter}, Remaining: &budget}
			result := run(context.Background(), Case{ID: tc.fixture, Kind: "followup", Fixture: tc.fixture}, r, t.TempDir())
			if result["error"] != nil {
				t.Fatalf("unexpected error: %+v", result)
			}
			after := result["after"].(map[string]any)
			if after["cargo_site"] != int64(0) || after["cargo_warehouse"] != int64(100) || after["cargo_total"] != int64(100) {
				t.Fatalf("cargo mismatch: %+v", after)
			}
			if after["merchant_coins"] != tc.wantCoins || after["cart"] != "damaged" || after["jobs"] != int64(0) {
				t.Fatalf("resource/cart mismatch: %+v", after)
			}
			view := result["view"].(neg.MeetingView)
			if view.Followup == nil || view.Followup.Phase != "completed" {
				t.Fatalf("unexpected followup view: %+v", view.Followup)
			}
		})
	}
}
