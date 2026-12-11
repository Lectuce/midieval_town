package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
)

func jsonHash(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// Each Recorder covers one independent fixture session. Tool continuations
// append messages; retries/fallbacks keep the same event and message history.
func (r *Recorder) recordCacheRequest(row map[string]any, p anthropic.MessageNewParams) {
	messages := jsonHash(p.Messages)
	position := "subsequent"
	if r.lastMessagesHash == "" {
		position = "first"
	} else if r.lastEvent == r.EventID && r.lastMessagesHash == messages {
		position = "retry"
	}
	r.lastEvent, r.lastMessagesHash = r.EventID, messages
	row["cache_position"] = position
	row["cache_affinity_sent"] = p.Metadata.UserID.Valid()
	row["thinking_disabled"] = p.Thinking.OfDisabled != nil
	hashes := map[string]string{"tools": jsonHash(p.Tools), "messages": messages}
	if len(p.System) > 0 {
		hashes["static_system"] = jsonHash(p.System[0])
	}
	if len(p.System) > 1 {
		hashes["dynamic_system"] = jsonHash(p.System[1:])
	}
	if role := roleContextHash(r.Stage, p); role != "" {
		hashes["role_context"] = role
	}
	row["prompt_sha256"] = hashes
}

// Hash role data from the actual outbound payload so compaction and visibility
// filtering are reflected. Keep the profile separate from changes in funds/time.
func roleContextHash(stage string, p anthropic.MessageNewParams) string {
	if stage == "npc" && len(p.System) > 1 {
		// Both chat tiers finish the character profile immediately before the scene.
		profile, _, ok := strings.Cut(p.System[1].Text, "\n\t\t所在场景：")
		if ok {
			return jsonHash(profile)
		}
		return ""
	}
	if len(p.Messages) == 0 {
		return ""
	}
	blocks := p.Messages[len(p.Messages)-1].Content
	if len(blocks) != 1 || blocks[0].OfText == nil {
		return ""
	}
	var role struct {
		Actor   string                                      `json:"actor"`
		ActorID string                                      `json:"actor_id"`
		Persona string                                      `json:"persona"`
		Self    *struct{ Name, Persona, Background string } `json:"self"`
	}
	if json.Unmarshal([]byte(blocks[0].OfText.Text), &role) != nil || (role.ActorID == "" && role.Actor == "") {
		return ""
	}
	return jsonHash(role)
}
