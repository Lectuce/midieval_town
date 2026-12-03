package npc

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"cybertown/internal/agent/engine"
	"cybertown/internal/game/storage"
	"github.com/anthropics/anthropic-sdk-go"
)

func TestFailedChatReservationSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "game.db")
	db, err := storage.OpenDatabase(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	e, err := engine.New(&recordingModel{}, engine.Config{Model: "test", MaxTokens: 10, MaxRounds: 1}, map[string][]anthropic.ToolUnionParam{}, map[string]map[string]engine.ToolHandler{})
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewDialogueService(ctx, db, &Agent{Engine: e})
	if err != nil {
		t.Fatal(err)
	}
	req := ChatRequest{WorldID: "w", PlayerID: "p", NPCID: "merchant", RequestID: "one", Message: "请报价"}
	if err = s.reserveRequest(ctx, req); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = storage.OpenDatabase(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err = NewDialogueService(ctx, db, &Agent{Engine: e})
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(s.reserveRequest(ctx, req), ErrRequestIncomplete) {
		t.Fatal("crashed turn replayed")
	}
	req.Message = "另一件事"
	if !errors.Is(s.reserveRequest(ctx, req), ErrRequestConflict) {
		t.Fatal("changed request payload accepted")
	}
	req.RequestID = "two"
	if err = s.reserveRequest(ctx, req); err != nil {
		t.Fatal("new request blocked", err)
	}
}
