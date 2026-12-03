package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"cybertown/internal/agent/engine"
	"cybertown/internal/npc"
)

func TestFailureResponseIsSafeAndRequiresStateRefreshAfterTools(t *testing.T) {
	err := fmt.Errorf("reply: %w", &engine.Failure{Code: "unavailable", Partial: true, Effects: true, Cause: errors.New("private-api-token")})
	p := dialogueFailurePayload(err, "r")
	raw, _ := json.Marshal(p)
	if !isModelFailure(err) || p["refresh_required"] != true || strings.Contains(string(raw), "private-api-token") || !strings.Contains(string(raw), "游戏工具") {
		t.Fatal(string(raw))
	}
	p = dialogueFailurePayload(npc.ErrRequestIncomplete, "r")
	if p["code"] != "request_incomplete" || p["refresh_required"] != true {
		t.Fatal(p)
	}
}
