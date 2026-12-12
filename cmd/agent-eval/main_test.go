package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"cybertown/internal/agent/engine"
	neg "cybertown/internal/game/negotiation"
	"cybertown/internal/game/storage"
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
	t.Setenv("ARK_SESSION_AFFINITY", "true")
	budget := 10
	r := &Recorder{Model: scripted{"quote"}, Remaining: &budget}
	result := run(context.Background(), Case{ID: "quote", Kind: "npc", Fixture: "normal", Actor: "blacksmith", Input: "请报价"}, r, t.TempDir())
	if result["error"] != nil {
		t.Fatal(result)
	}
	if len(r.Calls) != 3 || len(r.Tools) != 2 {
		t.Fatalf("trace incomplete: %+v", result)
	}
	for i, call := range r.Calls {
		hashes := call["prompt_sha256"].(map[string]string)
		if call["cache_affinity_sent"] != true || len(hashes["role_context"]) != 64 ||
			hashes["tools"] != r.Calls[0]["prompt_sha256"].(map[string]string)["tools"] {
			t.Fatal("missing or inconsistent cache diagnostics")
		}
		if i == 0 && call["cache_position"] != "first" || i > 0 && call["cache_position"] != "subsequent" {
			t.Fatalf("wrong cache position at call %d", i)
		}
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
	fixture string
}

func (f followupScripted) Generate(_ context.Context, p anthropic.MessageNewParams) (*anthropic.Message, error) {
	var payload struct {
		State struct {
			Phase string `json:"phase"`
			Offer struct {
				TotalFee int64 `json:"total_fee"`
			} `json:"offer"`
		} `json:"state"`
		Actor             string   `json:"actor"`
		AllowedCandidates []string `json:"allowed_candidates"`
		Options           []struct {
			NPC            string `json:"npc"`
			TotalFee       int64  `json:"total_fee"`
			TotalMinutes   int64  `json:"total_minutes"`
			WithinBudget   *bool  `json:"within_budget"`
			WithinDeadline *bool  `json:"within_deadline"`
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
		switch f.fixture {
		case "followup_deadline_stop":
			for _, o := range payload.Options {
				if o.WithinDeadline == nil || *o.WithinDeadline {
					return nil, fmt.Errorf("unexpected deadline check for %s", o.NPC)
				}
			}
			out = map[string]string{"action": "stop", "reason": "现有运力均无法在09点硬期限前完成。"}
		case "followup_budget_choice", "followup_urgent_choice":
			candidate := ""
			for _, o := range payload.Options {
				if (o.WithinBudget != nil && *o.WithinBudget) || (o.WithinDeadline != nil && *o.WithinDeadline) {
					candidate = o.NPC
					break
				}
			}
			out = map[string]string{"action": "contact", "candidate": candidate, "reason": "联系符合公开条件的运力。"}
		default:
			candidate := payload.Options[0].NPC
			for _, opt := range payload.Options {
				if opt.NPC == "porter" {
					candidate = opt.NPC
					break
				}
			}
			out = map[string]string{"action": "contact", "candidate": candidate, "reason": "依据公开运力与当前条件组织分批运矿。"}
		}
	} else if payload.State.Phase == "carrier" && f.fixture == "followup_reject" && payload.Actor == "porter" {
		out = map[string]string{"action": "decline", "speech": "我今天不接铁矿搬运。"}
	} else if payload.State.Phase == "payer" && f.fixture == "followup_payer_decline" && payload.Actor == "merchant" {
		if payload.State.Offer.TotalFee > 5 {
			out = map[string]string{"action": "decline", "speech": "6枚太贵了，超过我最多5枚的预算。"}
		}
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
		fixture   string
		wantPhase string
		wantCoins int64
		wantSite  int64
		wantWare  int64
	}{
		{"followup_normal", "completed", 14, 0, 100},
		{"followup_reject", "completed", 15, 0, 100},
		{"followup_changed", "completed", 11, 0, 100},
		{"followup_budget_choice", "completed", 15, 0, 100},
		{"followup_urgent_choice", "completed", 14, 0, 100},
		{"followup_deadline_stop", "stopped", 20, 100, 0},
		{"followup_payer_decline", "completed", 15, 0, 100},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			budget := 12
			r := &Recorder{Model: followupScripted{fixture: tc.fixture}, Remaining: &budget}
			result := run(context.Background(), Case{ID: tc.fixture, Kind: "followup", Fixture: tc.fixture}, r, t.TempDir())
			if result["error"] != nil {
				t.Fatalf("unexpected error: %+v", result)
			}
			after := result["after"].(map[string]any)
			if after["cargo_site"] != tc.wantSite || after["cargo_warehouse"] != tc.wantWare || after["cargo_total"] != int64(100) {
				t.Fatalf("cargo mismatch: %+v", after)
			}
			if after["merchant_coins"] != tc.wantCoins || after["cart"] != "damaged" || after["jobs"] != int64(0) {
				t.Fatalf("resource/cart mismatch: %+v", after)
			}
			view := result["view"].(neg.MeetingView)
			if view.Followup == nil || view.Followup.Phase != tc.wantPhase {
				t.Fatalf("unexpected followup view: %+v", view.Followup)
			}
		})
	}
}

type captureParamsModel struct {
	seen []anthropic.MessageNewParams
}

func (m *captureParamsModel) Generate(_ context.Context, p anthropic.MessageNewParams) (*anthropic.Message, error) {
	m.seen = append(m.seen, p)
	var out any = map[string]string{"action": "stop", "reason": "ok"}
	text, _ := json.Marshal(out)
	raw, _ := json.Marshal(map[string]any{"id": "test", "type": "message", "role": "assistant", "model": "test-model", "stop_reason": "end_turn", "content": []map[string]string{{"type": "text", "text": string(text)}}, "usage": map[string]int{"input_tokens": 10, "output_tokens": 5}})
	var message anthropic.Message
	err := json.Unmarshal(raw, &message)
	return &message, err
}

func TestDirectorMaxTokensOverrideAppliesOnlyToDirector(t *testing.T) {
	t.Setenv("MODEL", "test-model")
	ctx := context.Background()
	db, err := storage.OpenDatabase(ctx, filepath.Join(t.TempDir(), "game.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	runWithTask := func(task string) int64 {
		budget := 2
		cap := &captureParamsModel{}
		r := &Recorder{Model: cap, Remaining: &budget}
		eng, err := makeEngine(db, r, task)
		if err != nil {
			t.Fatalf("makeEngine(%s) error: %v", task, err)
		}
		_, err = eng.RunTurn(ctx, engine.TurnRequest{
			StaticSystemPrompt: "RULES",
			Input:              "{}",
			ToolSet:            task,
		})
		if err != nil || len(cap.seen) != 1 {
			t.Fatalf("RunTurn(%s) err=%v seen=%d", task, err, len(cap.seen))
		}
		return cap.seen[0].MaxTokens
	}

	t.Setenv("DIRECTOR_MAX_TOKENS", "")
	if got := runWithTask("director"); got != 1024 {
		t.Fatalf("expected default director max_tokens=1024, got %d", got)
	}

	t.Setenv("DIRECTOR_MAX_TOKENS", "2048")
	t.Setenv("DISCUSSION_MAX_TOKENS", "")
	if got := runWithTask("director"); got != 2048 {
		t.Fatalf("expected overridden director max_tokens=2048, got %d", got)
	}
	if got := runWithTask("negotiation_discussion"); got != 1024 {
		t.Fatalf("expected negotiation_discussion max_tokens to stay 1024, got %d", got)
	}

	t.Setenv("DIRECTOR_MAX_TOKENS", "")
	t.Setenv("DISCUSSION_MAX_TOKENS", "2048")
	if got := runWithTask("negotiation_discussion"); got != 2048 {
		t.Fatalf("expected overridden negotiation_discussion max_tokens=2048, got %d", got)
	}
	if got := runWithTask("director"); got != 1024 {
		t.Fatalf("expected director max_tokens to stay 1024, got %d", got)
	}

	t.Setenv("DIRECTOR_MAX_TOKENS", "bad")
	if _, err := makeEngine(db, &Recorder{}, "director"); err == nil {
		t.Fatal("expected invalid DIRECTOR_MAX_TOKENS to fail")
	}
	t.Setenv("DIRECTOR_MAX_TOKENS", "")
	t.Setenv("DISCUSSION_MAX_TOKENS", "bad")
	if _, err := makeEngine(db, &Recorder{}, "negotiation_discussion"); err == nil {
		t.Fatal("expected invalid DISCUSSION_MAX_TOKENS to fail")
	}
}
