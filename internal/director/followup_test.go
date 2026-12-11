package director

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"cybertown/internal/agent/config"
	"cybertown/internal/agent/engine"
	gamenegotiation "cybertown/internal/game/negotiation"
	"cybertown/internal/game/repair"
	"cybertown/internal/game/transport"
	"github.com/anthropics/anthropic-sdk-go"
)

type followupRetryModel struct {
	calls int
}

func TestFollowupPromptPreservesWorkWithStablePrefix(t *testing.T) {
	for _, phase := range []string{"payer", "carrier", "director"} {
		work := transport.FollowupWork{
			Options: []transport.TransportOffer{{NPC: "porter"}}, GameTime: "08:00",
			State: transport.Followup{World: "w", Meeting: "m", Phase: phase, Revision: 1,
				Offer:    transport.TransportOffer{NPC: "porter", Fee: 3, Revision: 2},
				Messages: []transport.FollowupMessage{{Actor: "merchant", Text: "费用改过了。"}},
			}, Snapshot: "private",
		}
		switch phase {
		case "payer":
			work.Actor, work.Persona = "merchant", "马丁"
			work.OwnRepairNeed = json.RawMessage(`{"revision":3}`)
			work.Coins = 5
		case "carrier":
			work.Actor, work.Persona = "porter", "奥托"
		case "director":
			work.Actor = "town-director"
			work.AllowedCandidates = []string{"porter"}
		}
		raw, err := marshalFollowupInput(work)
		if err != nil {
			t.Fatal(err)
		}
		if phase != "director" {
			var input transport.FollowupWork
			if err := json.Unmarshal(raw, &input); err != nil {
				t.Fatal(err)
			}
			if input.Actor != work.Actor || input.Persona != work.Persona || input.Coins != work.Coins ||
				input.GameTime != work.GameTime || !reflect.DeepEqual(input.OwnRepairNeed, work.OwnRepairNeed) ||
				input.State.Offer != work.State.Offer || input.State.Phase != phase || !reflect.DeepEqual(input.State.Messages, work.State.Messages) {
				t.Fatalf("%s prompt lost decision context: %s", phase, raw)
			}
			if strings.Contains(string(raw), `"options":`) || strings.Contains(string(raw), `"director_calls":`) {
				t.Fatalf("%s received director context: %s", phase, raw)
			}
			continue
		}
		original, err := json.Marshal(work)
		if err != nil {
			t.Fatal(err)
		}
		var got, want map[string]json.RawMessage
		if json.Unmarshal(raw, &got) != nil || json.Unmarshal(original, &want) != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s prompt changed work fields: %s", phase, raw)
		}
		next := work
		next.State.Revision++
		next.GameTime = "08:10"
		nextRaw, err := marshalFollowupInput(next)
		if err != nil {
			t.Fatal(err)
		}
		prefix, _, ok := strings.Cut(string(raw), `,"state":`)
		if !ok || !strings.Contains(prefix, `"options":`) || !strings.HasPrefix(string(nextRaw), prefix+`,"state":`) {
			t.Fatalf("%s did not reuse role and options before state changes", phase)
		}
	}
}

func (m *followupRetryModel) Generate(_ context.Context, _ anthropic.MessageNewParams) (*anthropic.Message, error) {
	m.calls++
	text := `{"action":"contact","candidate":"奥托","reason":"首次误填中文名"}`
	if m.calls > 1 {
		text = `{"action":"contact","candidate":"porter","reason":"使用允许的英文候选ID"}`
	}
	raw, _ := json.Marshal(map[string]any{
		"id": "test", "type": "message", "role": "assistant", "stop_reason": "end_turn",
		"content": []map[string]string{{"type": "text", "text": text}},
	})
	var msg anthropic.Message
	err := json.Unmarshal(raw, &msg)
	return &msg, err
}

func TestDecodeFollowupRejectsDisplayNamesAndRelaySpeech(t *testing.T) {
	options := []transport.TransportOffer{{NPC: "porter", Name: "奥托"}, {NPC: "innkeeper", Name: "玛莎"}}
	for _, bad := range []string{
		`{"action":"contact","candidate":"奥托","reason":"选择奥托"}`,
		`{"action":"contact","candidate":"porter_奥托","reason":"选择奥托"}`,
		`{"action":"contact","candidate":"porter","speech":"奥托你好，请帮忙运矿","reason":"选择奥托"}`,
		`{"action":"stop","candidate":"porter","reason":"停止"}`,
	} {
		if _, err := decodeFollowup(bad, "director", options); err == nil {
			t.Fatalf("expected invalid director output to be rejected: %s", bad)
		}
	}
	d, err := decodeFollowup(`{"action":"contact","candidate":"porter","reason":"费用与耗时满足条件"}`, "director", options)
	if err != nil || d.Candidate != "porter" || d.Speech != "" {
		t.Fatalf("unexpected valid decode result: %+v err=%v", d, err)
	}
}

func TestRespondToFollowupRetriesInvalidCandidateInValidateText(t *testing.T) {
	t.Setenv("MODEL", "test-model")
	m := &followupRetryModel{}
	e, err := engine.New(m, engine.Config{Model: "test-model", FallbackModel: "backup-model", MaxTokens: 256, MaxRounds: 1, MaxModelRetries: 1},
		map[string][]anthropic.ToolUnionParam{"director": {}},
		map[string]map[string]engine.ToolHandler{"director": {}})
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{Engine: e}
	d, err := s.RespondToFollowup(context.Background(), transport.FollowupWork{
		State:             transport.Followup{World: "w", Meeting: "n", Phase: "director", Revision: 1},
		Actor:             "town-director",
		Options:           []transport.TransportOffer{{NPC: "porter", Name: "奥托"}},
		AllowedCandidates: []string{"porter"},
	})
	if err != nil {
		t.Fatalf("expected retry after ValidateText rejection to succeed: %v", err)
	}
	if d.Candidate != "porter" || m.calls != 2 {
		t.Fatalf("expected candidate=porter after 2 calls, got %+v calls=%d", d, m.calls)
	}
}

type capturedToolModel struct {
	reply map[string]any
	seen  []anthropic.MessageNewParams
}

type truncatedCarrierModel struct{ capturedToolModel }

func (m *truncatedCarrierModel) Generate(ctx context.Context, p anthropic.MessageNewParams) (*anthropic.Message, error) {
	if p.Model == "carrier-model" {
		m.seen = append(m.seen, p)
		return &anthropic.Message{StopReason: anthropic.StopReasonMaxTokens}, nil
	}
	return m.capturedToolModel.Generate(ctx, p)
}

func TestCarrierTruncationFallsBackWithSameOffer(t *testing.T) {
	t.Setenv("MODEL", "discussion")
	t.Setenv("NPC_DISCUSSION_MODEL", "discussion")
	t.Setenv("NPC_DISCUSSION_FALLBACK_MODEL", "")
	t.Setenv("FALLBACK_MODEL", "")
	t.Setenv("TRANSPORT_CARRIER_MODEL", "carrier-model")
	cfg, err := config.GameEngineConfig([]string{"negotiation_discussion"}, 1024, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	m := &truncatedCarrierModel{capturedToolModel{reply: map[string]any{
		"type": "message", "role": "assistant", "stop_reason": "end_turn",
		"content": []map[string]string{{"type": "text", "text": `{"action":"decline","speech":"我今天不接这单。"}`}},
	}}}
	e, err := engine.New(m, cfg, map[string][]anthropic.ToolUnionParam{"negotiation_discussion": {}},
		map[string]map[string]engine.ToolHandler{"negotiation_discussion": {}})
	if err != nil {
		t.Fatal(err)
	}
	s := Service{NPCEngine: e}
	work := transport.FollowupWork{Actor: "porter", State: transport.Followup{Phase: "carrier", Offer: transport.TransportOffer{Revision: 2, Fee: 3}}}
	d, err := s.RespondToFollowup(context.Background(), work)
	if err != nil || d.Action != "decline" || len(m.seen) != 2 {
		t.Fatalf("decision=%+v calls=%d err=%v", d, len(m.seen), err)
	}
	first, second := m.seen[0], m.seen[1]
	if first.Model != "carrier-model" || second.Model != "discussion" || !reflect.DeepEqual(first.Messages, second.Messages) {
		t.Fatal("carrier fallback must receive the original offer on the discussion model")
	}
}

func TestFollowupCarrierRouteLeavesPayerOnDiscussionModel(t *testing.T) {
	t.Setenv("MODEL", "baseline")
	t.Setenv("NPC_DISCUSSION_MODEL", "discussion")
	t.Setenv("TRANSPORT_CARRIER_MODEL", "carrier-model")
	cfg, err := config.GameEngineConfig([]string{"negotiation_discussion"}, 256, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	m := &capturedToolModel{reply: map[string]any{
		"id": "m", "type": "message", "role": "assistant", "stop_reason": "end_turn",
		"content": []map[string]string{{"type": "text", "text": `{"action":"accept","speech":"我同意当前报价。"}`}},
	}}
	e, err := engine.New(m, cfg, map[string][]anthropic.ToolUnionParam{"negotiation_discussion": {}},
		map[string]map[string]engine.ToolHandler{"negotiation_discussion": {}})
	if err != nil {
		t.Fatal(err)
	}
	s := Service{NPCEngine: e}
	for _, step := range []struct{ phase, model string }{{"carrier", "carrier-model"}, {"payer", "discussion"}} {
		_, err := s.RespondToFollowup(context.Background(), transport.FollowupWork{State: transport.Followup{Phase: step.phase}})
		if err != nil {
			t.Fatal(err)
		}
		if p := m.seen[len(m.seen)-1]; string(p.Model) != step.model {
			t.Fatalf("%s used %s, want %s", step.phase, p.Model, step.model)
		}
	}
}

func (m *capturedToolModel) Generate(_ context.Context, p anthropic.MessageNewParams) (*anthropic.Message, error) {
	m.seen = append(m.seen, p)
	raw, _ := json.Marshal(m.reply)
	var msg anthropic.Message
	err := json.Unmarshal(raw, &msg)
	return &msg, err
}

func TestFollowupAndDirectorSplitToolsAreStaticAndValid(t *testing.T) {
	s1, _ := json.Marshal(followupStructuredSpec("director"))
	s2, _ := json.Marshal(followupStructuredSpec("director"))
	if string(s1) != string(s2) {
		t.Fatalf("expected deterministic static followup spec")
	}

	m := &capturedToolModel{
		reply: map[string]any{
			"id": "m1", "type": "message", "role": "assistant", "stop_reason": "tool_use",
			"content": []map[string]any{{
				"type": "tool_use",
				"id":   "t1",
				"name": "followup_stop",
				"input": map[string]any{
					"constraint_check": "porter 90分钟超过09:00截止时间",
					"reason":           "所有可用运力均超过截止时间，停止。",
				},
			}},
		},
	}
	e, err := engine.New(m, engine.Config{
		Model:               "claude-test",
		MaxTokens:           256,
		MaxRounds:           1,
		MaxModelRetries:     0,
		DefaultCapabilities: engine.ProviderCapabilities{SupportsForcedToolChoice: true},
	}, map[string][]anthropic.ToolUnionParam{"director": {}}, map[string]map[string]engine.ToolHandler{"director": {}})
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{Engine: e}
	d, err := svc.RespondToFollowup(context.Background(), transport.FollowupWork{
		State:   transport.Followup{World: "w", Meeting: "m", Phase: "director", Revision: 1},
		Actor:   "town-director",
		Options: []transport.TransportOffer{{NPC: "porter", Name: "奥托"}},
	})
	if err != nil {
		t.Fatalf("followup_stop tool call failed: %v", err)
	}
	if d.Action != "stop" || d.Candidate != "" {
		t.Fatalf("expected stop with empty candidate, got %+v", d)
	}
	reqBytes, _ := json.Marshal(m.seen[0])
	if !strings.Contains(string(reqBytes), `"constraint_check"`) {
		t.Fatalf("expected constraint_check in schema: %s", reqBytes)
	}
	inputText := m.seen[0].Messages[0].Content[0].OfText.Text
	idxActor := strings.Index(inputText, `"actor"`)
	idxState := strings.Index(inputText, `"state"`)
	if idxActor < 0 || idxState < 0 || idxActor >= idxState {
		t.Fatalf("expected actor before state in followup model input: %s", inputText)
	}

	// Director discussion split tools check: request_counteroffer fixes target & goal.
	dirModel := &capturedToolModel{
		reply: map[string]any{
			"id": "m2", "type": "message", "role": "assistant", "stop_reason": "tool_use",
			"content": []map[string]any{{
				"type": "tool_use",
				"id":   "t2",
				"name": "request_counteroffer",
				"input": map[string]any{
					"constraint_check":   "有新信息，可请罗兰重新报价",
					"source_event_id":    "ev-2",
					"evidence_event_ids": []string{"ev-1", "ev-2"},
					"topic":              "price",
					"question":           "罗兰，马丁已公开预算上限，能否给一个更优惠的报价？",
					"purpose":            "基于新预算条件请求重新报价",
					"reason":             "马丁披露预算信息，可探索更便宜方案。",
				},
			}},
		},
	}
	dirEngine, err := engine.New(dirModel, engine.Config{
		Model:               "claude-test",
		MaxTokens:           256,
		MaxRounds:           1,
		MaxModelRetries:     0,
		DefaultCapabilities: engine.ProviderCapabilities{SupportsForcedToolChoice: true},
	}, map[string][]anthropic.ToolUnionParam{"director": {}}, map[string]map[string]engine.ToolHandler{"director": {}})
	if err != nil {
		t.Fatal(err)
	}
	dirSvc := &Service{Engine: dirEngine}
	policy := gamenegotiation.DefaultRepairScenarioPolicy()
	work := gamenegotiation.DiscussionWork{
		Negotiation: gamenegotiation.Negotiation{ID: "neg-1", WorldID: "w", PlayerID: "p"},
		EventID:     "ev-3",
		Input: gamenegotiation.DiscussionInput{
			Kind:               gamenegotiation.DiscussionDirector,
			ActorID:            "town-director",
			Topic:              "price",
			SourceEventID:      "ev-2",
			DisputeEventID:     "ev-1",
			InformationVersion: "v2",
			Policy:             &policy,
			Proposal:           repair.RepairProposal{ID: "prop-1", NeedRevision: 1},
			History: []gamenegotiation.DiscussionLine{
				{EventID: "ev-1", SourceKind: "npc", Actor: "merchant", Action: "request_change", Speech: "太贵了"},
				{EventID: "ev-2", SourceKind: "npc", Actor: "merchant", Action: "clarify", Speech: "最多20币"},
			},
			AllowedActions: []string{"ask_clarification", "request_counteroffer", "end"},
		},
	}
	dec, err := dirSvc.PlanDiscussion(context.Background(), work)
	if err != nil {
		t.Fatalf("PlanDiscussion failed: %v", err)
	}
	if dec.Action != "request_counteroffer" || dec.Target != "blacksmith" || dec.Goal != "revised_terms" || !reflect.DeepEqual(dec.EvidenceEventIDs, []string{"ev-1", "ev-2"}) {
		t.Fatalf("unexpected director decision: %+v", dec)
	}
}
