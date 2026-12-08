package npc

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"cybertown/internal/agent/engine"
	"cybertown/internal/game/actor"
	"cybertown/internal/game/memory"
	"cybertown/internal/game/negotiation"
	"cybertown/internal/game/storage"
	"github.com/anthropics/anthropic-sdk-go"
)

type recordingModel struct {
	last     anthropic.MessageNewParams
	response string
}

func (m *recordingModel) Generate(_ context.Context, p anthropic.MessageNewParams) (*anthropic.Message, error) {
	m.last = p
	raw, _ := json.Marshal(map[string]any{"id": "test", "type": "message", "role": "assistant", "stop_reason": "end_turn", "content": []map[string]string{{"type": "text", "text": m.response}}})
	var msg anthropic.Message
	err := json.Unmarshal(raw, &msg)
	return &msg, err
}

func TestLongTermMemoryReachesChatAndAutonomousDiscussion(t *testing.T) {
	ctx := context.Background()
	db, err := storage.OpenDatabase(ctx, filepath.Join(t.TempDir(), "game.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = memory.Init(ctx, db); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO game_memories(world_id,player_id,owner_kind,owner_id,source_kind,source_id,text) VALUES
 ('w','player','npc','merchant','dialogue','old','玩家曾说喜欢蓝色披风'),
 ('w','player','npc','blacksmith','dialogue','secret','罗兰的私人约定');`)
	if err != nil {
		t.Fatal(err)
	}
	m := &recordingModel{response: "我记得，你说过喜欢蓝色披风。"}
	e, err := engine.New(m, engine.Config{Model: "test", MaxTokens: 200, MaxRounds: 1},
		map[string][]anthropic.ToolUnionParam{"npc": {}, "negotiation_discussion": {}, "negotiation_invitation": {}}, map[string]map[string]engine.ToolHandler{"npc": {}, "negotiation_discussion": {}, "negotiation_invitation": {}})
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Engine: e, Memory: &memory.Service{DB: db}}
	_, err = a.Reply(ctx, actor.NPC{WorldID: "w", ID: "merchant"}, actor.Player{ID: "player"}, nil, nil, ChatRequest{RequestID: "new", Message: "还记得我喜欢什么吗"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	assertPrompt := func() {
		t.Helper()
		raw, _ := json.Marshal(m.last.System)
		text := string(raw)
		if !strings.Contains(text, "蓝色披风") || strings.Contains(text, "罗兰的私人约定") || !strings.Contains(text, "说过不等于做过") {
			t.Fatal("wrong model memory context", text)
		}
	}
	assertPrompt()
	m.response = `{"action":"accept_invitation","speech":"好，我来商量。"}`
	_, err = a.RespondToNegotiation(ctx, actor.NPC{WorldID: "w", ID: "merchant"}, negotiation.NegotiationInvitation{
		NPCID: "merchant", EventID: "invite", Text: "请来商量维修。",
		Negotiation: negotiation.Negotiation{WorldID: "w", PlayerID: "player", ID: "n"},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertPrompt()
	m.response = `{"action":"withdraw","speech":"这次先算了。","topic":"","reason":"","target":"","terms":null}`
	_, err = a.RespondToDiscussion(ctx, negotiation.DiscussionWork{
		EventID: "work", Negotiation: negotiation.Negotiation{WorldID: "w", PlayerID: "player", ID: "n"},
		Input: negotiation.DiscussionInput{Kind: negotiation.DiscussionReview, ActorID: "merchant", AllowedActions: []string{"withdraw"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertPrompt()
}

func TestAllowedToolsForNPCRoles(t *testing.T) {
	contains := func(list []string, target string) bool {
		for _, item := range list {
			if item == target {
				return true
			}
		}
		return false
	}
	blacksmith := AllowedToolsForNPC("blacksmith")
	if contains(blacksmith, "get_my_quest_status") || contains(blacksmith, "accept_repair_proposal") {
		t.Fatalf("blacksmith exposed unauthorized quest/payer tools: %v", blacksmith)
	}
	if !contains(blacksmith, "propose_cart_repair") || !contains(blacksmith, "get_my_repair_resources") {
		t.Fatalf("blacksmith missing repair tools: %v", blacksmith)
	}
	merchant := AllowedToolsForNPC("merchant")
	if !contains(merchant, "get_my_quest_status") || !contains(merchant, "accept_repair_proposal") || contains(merchant, "propose_cart_repair") {
		t.Fatalf("merchant tool scope invalid: %v", merchant)
	}
	guard := AllowedToolsForNPC("guard")
	if len(guard) != 2 || !contains(guard, "get_agent_id") || !contains(guard, "get_known_facts") {
		t.Fatalf("unexpected guard tools: %v", guard)
	}
}

func TestPromptStaticPrefixSharedAcrossCharactersAndActivities(t *testing.T) {
	ctx := context.Background()
	m := &recordingModel{response: "你好。"}
	e, err := engine.New(m, engine.Config{Model: "test", MaxTokens: 200, MaxRounds: 1},
		map[string][]anthropic.ToolUnionParam{"npc": {}, "negotiation_discussion": {}},
		map[string]map[string]engine.ToolHandler{"npc": {}, "negotiation_discussion": {}})
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Engine: e}

	if _, err := a.Reply(ctx, actor.NPC{WorldID: "w", ID: "merchant", Name: "马丁", CurrentActivity: "idle"}, actor.Player{ID: "player", Name: "亨利"}, nil, nil, ChatRequest{RequestID: "r1", Message: "你好"}, nil); err != nil {
		t.Fatal(err)
	}
	prefixMerchant := m.last.System[0].Text
	if _, err := a.Reply(ctx, actor.NPC{WorldID: "w", ID: "blacksmith", Name: "罗兰", CurrentActivity: "attending_meeting"}, actor.Player{ID: "player", Name: "亨利"}, nil, nil, ChatRequest{RequestID: "r2", Message: "你好"}, nil); err != nil {
		t.Fatal(err)
	}
	prefixBlacksmith := m.last.System[0].Text
	if len(m.last.System) != 2 || prefixMerchant == "" || prefixMerchant != prefixBlacksmith {
		t.Fatalf("static prefix diverged across characters/activities: len=%d", len(m.last.System))
	}

	m.response = `{"action":"withdraw","speech":"这次先算了。","topic":"","reason":"","target":"","terms":null}`
	longPersona := "马丁是个精明务实的商人。\n第二段闲聊人设不应该完整塞入协商JSON里，避免拖慢模型推理速度并增加无关输出。"
	work := negotiation.DiscussionWork{
		EventID: "ev1", Negotiation: negotiation.Negotiation{WorldID: "w", PlayerID: "player", ID: "n"},
		Input: negotiation.DiscussionInput{
			Kind:           negotiation.DiscussionReview,
			ActorID:        "merchant",
			AllowedActions: []string{"withdraw"},
			Self:           &negotiation.DiscussionSelf{Name: "马丁", Persona: longPersona},
			SourceEventID:  "src-ev-1",
		},
	}
	if _, err := a.RespondToDiscussion(ctx, work); err != nil {
		t.Fatal(err)
	}
	if len(m.last.System) != 1 || work.Input.Self.Persona != longPersona {
		t.Fatalf("expected 1 system block and unmutated caller input, got len=%d", len(m.last.System))
	}
	rawMsg, _ := json.Marshal(m.last.Messages)
	if strings.Contains(string(rawMsg), "第二段闲聊人设") {
		t.Fatalf("long multi-paragraph persona was not compacted in discussion input: %s", string(rawMsg))
	}
	actorIdx := strings.Index(string(rawMsg), "actor_id")
	sourceIdx := strings.Index(string(rawMsg), "source_event_id")
	if actorIdx < 0 || sourceIdx < 0 || actorIdx > sourceIdx {
		t.Fatalf("expected stable actor_id before dynamic source_event_id, got: %s", string(rawMsg))
	}
}
