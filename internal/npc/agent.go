package npc

import (
	"context"
	"cybertown/internal/agent/engine"
	"cybertown/internal/game/actor"
	"cybertown/internal/game/memory"
	"fmt"
	"log"

	"github.com/anthropics/anthropic-sdk-go"
)

type Agent struct {
	Engine *engine.Engine
	Memory *memory.Service
}

func (a *Agent) memoryPrompt(ctx context.Context, worldID, playerID, npcID, query string) string {
	if a.Memory == nil {
		return ""
	}
	result, err := a.Memory.Recall(ctx, memory.Scope{WorldID: worldID, PlayerID: playerID, Kind: "npc", OwnerID: npcID}, query, 6)
	if err != nil {
		log.Printf("NPC memory lookup unavailable npc=%s", npcID)
		return ""
	}
	return memory.Prompt(result.Entries)
}

// AllowedToolsForNPC returns the subset of NPC tools authorized for the character.
func AllowedToolsForNPC(npcID string) []string {
	switch npcID {
	case "merchant":
		return []string{
			"get_agent_id",
			"get_known_facts",
			"get_my_quest_status",
			"get_my_repair_resources",
			"get_received_repair_proposals",
			"accept_repair_proposal",
			"respond_to_repair_proposal",
		}
	case "blacksmith":
		return []string{
			"get_agent_id",
			"get_known_facts",
			"get_my_repair_resources",
			"propose_cart_repair",
		}
	default:
		return []string{
			"get_agent_id",
			"get_known_facts",
		}
	}
}

func (a *Agent) ReplyWithMemories(
	ctx context.Context,
	character actor.NPC,
	player actor.Player,
	facts []actor.KnownFact,
	history []anthropic.MessageParam,
	req ChatRequest,
	preloadedMemories *string,
	onText func(string) error,
) (engine.TurnResult, error) {
	if a == nil || a.Engine == nil {
		return engine.TurnResult{}, fmt.Errorf("NPC engine is required")
	}

	// 当前约定：一个玩家与一个 NPC 对应一个持续的会话。
	conversationID := fmt.Sprintf(
		"%q/%q/%q",
		character.WorldID,
		player.ID,
		character.ID,
	)

	tier := ClassifyChatTier(req.Message, history)
	var staticPrompt, dynamicPrompt string
	var allowedTools []string
	var memories string
	var modelRoute string

	if tier == ChatTierLight {
		modelRoute = "npc_light"
		staticPrompt = BuildLightStaticSystemPrompt()
		dynamicPrompt = BuildLightDynamicSystemPrompt(character, player)
		allowedTools = []string{"get_agent_id", "get_known_facts"}
		if preloadedMemories != nil {
			memories = *preloadedMemories
		} else {
			// Light greetings use empty query to fetch recent SQLite memories without remote vector RTT.
			memories = a.memoryPrompt(ctx, character.WorldID, player.ID, character.ID, "")
		}
	} else {
		staticPrompt = BuildStaticSystemPrompt()
		dynamicPrompt = BuildDynamicSystemPrompt(character, player, facts)
		allowedTools = AllowedToolsForNPC(character.ID)
		if preloadedMemories != nil {
			memories = *preloadedMemories
		} else {
			memories = a.memoryPrompt(ctx, character.WorldID, player.ID, character.ID, req.Message)
		}
	}

	return a.Engine.RunTurn(ctx, engine.TurnRequest{
		Scope: engine.Scope{
			WorldID:   character.WorldID,
			AgentKind: "npc",
			AgentID:   character.ID,
			PlayerID:  player.ID,
			SessionID: conversationID,
			TurnID:    req.RequestID,
		},
		StaticSystemPrompt: staticPrompt,
		SystemPrompt:       dynamicPrompt + memories,
		Messages:           history,
		Input:              req.Message,
		ToolSet:            "npc",
		ModelRoute:         modelRoute,
		AllowedTools:       allowedTools,
		OnText:             onText,
	})
}

func (a *Agent) Reply(
	ctx context.Context,
	character actor.NPC,
	player actor.Player,
	facts []actor.KnownFact,
	history []anthropic.MessageParam,
	req ChatRequest,
	onText func(string) error,
) (engine.TurnResult, error) {
	return a.ReplyWithMemories(ctx, character, player, facts, history, req, nil, onText)
}
