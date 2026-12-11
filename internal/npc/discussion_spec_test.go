package npc

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"cybertown/internal/agent/engine"
	gamenegotiation "cybertown/internal/game/negotiation"
	"cybertown/internal/game/repair"
	"github.com/anthropics/anthropic-sdk-go"
)

type discussionToolModel struct {
	reply map[string]any
	seen  []anthropic.MessageNewParams
}

func TestDiscussionPromptReusesWorkerContextAcrossStages(t *testing.T) {
	in := gamenegotiation.DiscussionInput{
		ActorID: "blacksmith", Kind: gamenegotiation.DiscussionClarify,
		Self: &gamenegotiation.DiscussionSelf{Name: "罗兰"}, AvailableMethods: repair.RepairMethods(),
	}
	clarify, err := json.Marshal(compactDiscussionInput(in))
	if err != nil {
		t.Fatal(err)
	}
	in.Kind = gamenegotiation.DiscussionCounter
	in.Autonomous = true
	counter, err := json.Marshal(compactDiscussionInput(in))
	if err != nil {
		t.Fatal(err)
	}
	prefix, _, ok := strings.Cut(string(clarify), `,"autonomous":`)
	if !ok || !strings.Contains(prefix, `"available_methods":`) || !strings.Contains(prefix, `"self":`) || !strings.HasPrefix(string(counter), prefix+`,"autonomous":`) {
		t.Fatal("worker context should precede the mode and stage")
	}
	for _, method := range in.AvailableMethods {
		if !strings.Contains(prefix, `"method:`+method.ID+`"`) {
			t.Fatalf("worker is missing disclosure key for method %q", method.ID)
		}
	}
}

func (m *discussionToolModel) Generate(_ context.Context, p anthropic.MessageNewParams) (*anthropic.Message, error) {
	m.seen = append(m.seen, p)
	raw, _ := json.Marshal(m.reply)
	var msg anthropic.Message
	err := json.Unmarshal(raw, &msg)
	return &msg, err
}

func TestDiscussionStructuredSpecIsStaticPerRole(t *testing.T) {
	m1, _ := json.Marshal(discussionStructuredSpec(gamenegotiation.DiscussionInput{
		ActorID:        "merchant",
		Kind:           gamenegotiation.DiscussionReview,
		AllowedActions: []string{"accept_proposal", "request_change", "withdraw"},
	}))
	m2, _ := json.Marshal(discussionStructuredSpec(gamenegotiation.DiscussionInput{
		ActorID:        "merchant",
		Kind:           gamenegotiation.DiscussionClarify,
		Autonomous:     true,
		AllowedActions: []string{"clarify", "decline_disclosure", "ask_question", "withdraw"},
	}))
	if string(m1) != string(m2) {
		t.Fatalf("merchant tool spec changed across phases:\n%s\nvs\n%s", m1, m2)
	}

	b1, _ := json.Marshal(discussionStructuredSpec(gamenegotiation.DiscussionInput{
		ActorID:          "blacksmith",
		Kind:             gamenegotiation.DiscussionCounter,
		AllowedActions:   []string{"counteroffer", "clarify", "withdraw"},
		AvailableMethods: []repair.RepairMethod{{ID: "fast_patch", Revision: 1}},
	}))
	b2, _ := json.Marshal(discussionStructuredSpec(gamenegotiation.DiscussionInput{
		ActorID:          "blacksmith",
		Kind:             gamenegotiation.DiscussionClarify,
		Autonomous:       true,
		AllowedActions:   []string{"clarify", "decline_disclosure", "ask_question", "withdraw"},
		AvailableMethods: []repair.RepairMethod{{ID: "fast_patch", Revision: 2}, {ID: "reuse_parts", Revision: 1}},
	}))
	if string(b1) != string(b2) {
		t.Fatalf("blacksmith tool spec changed across phases/methods:\n%s\nvs\n%s", b1, b2)
	}
}

func TestRespondToDiscussionSplitToolsDecodeCleanly(t *testing.T) {
	m := &discussionToolModel{
		reply: map[string]any{
			"id": "d1", "type": "message", "role": "assistant", "stop_reason": "tool_use",
			"content": []map[string]any{{
				"type": "tool_use",
				"id":   "t1",
				"name": "ask_question",
				"input": map[string]any{
					"constraint_check": "缺乏对方最晚用车截止时间",
					"topic":            "duration",
					"goal":             "deadline",
					"question":         "马丁，你最晚什么时候必须用到货车？",
					"purpose":          "明确马丁的硬性用车期限以便匹配修法",
					"reason":           "对方尚未公开具体期限",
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
	}, map[string][]anthropic.ToolUnionParam{"negotiation_discussion": {}}, map[string]map[string]engine.ToolHandler{"negotiation_discussion": {}})
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Engine: e}
	dec, err := a.RespondToDiscussion(context.Background(), gamenegotiation.DiscussionWork{
		Negotiation: gamenegotiation.Negotiation{ID: "n1", WorldID: "w", PlayerID: "p"},
		EventID:     "ev-3",
		Input: gamenegotiation.DiscussionInput{
			Autonomous:     true,
			Kind:           gamenegotiation.DiscussionCounter,
			ActorID:        "blacksmith",
			Topic:          "duration",
			AllowedActions: []string{"counteroffer", "clarify", "ask_question", "withdraw"},
			Proposal:       repair.RepairProposal{ID: "prop-1", NeedRevision: 1},
		},
	})
	if err != nil {
		t.Fatalf("ask_question tool round failed: %v", err)
	}
	if dec.Action != "ask_question" || dec.Target != "merchant" || dec.Speech != dec.Question || dec.Goal != "deadline" {
		t.Fatalf("unexpected ask_question decision: %+v", dec)
	}
	rawParams, _ := json.Marshal(m.seen[0])
	idxCheck := strings.Index(string(rawParams), `"constraint_check"`)
	idxTopic := strings.Index(string(rawParams), `"topic"`)
	if idxCheck < 0 || idxTopic < 0 || idxCheck >= idxTopic {
		t.Fatalf("expected constraint_check before topic in schema: %s", rawParams)
	}
}
