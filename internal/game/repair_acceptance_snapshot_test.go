package game_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"cybertown/internal/game/negotiation"
)

func TestRepairPresentationSnapshots(t *testing.T) {
	ctx := context.Background()
	db, _ := agreedRepairDB(t)
	var snapshots []map[string]any
	capture := func(label string) {
		view, err := negotiation.GetMeetingView(ctx, db, "w", "player", "n")
		if err != nil {
			t.Fatal(err)
		}
		snapshots = append(snapshots, map[string]any{"label": label, "negotiation": view})
	}
	capture("pending")
	if _, err := negotiation.ProcessRepairExecution(ctx, db, "w", "n"); err != nil {
		t.Fatal(err)
	}
	capture("repairing")
	advanceRepairClock(t, db, time.Hour)
	if _, err := negotiation.ProcessRepairExecution(ctx, db, "w", "n"); err != nil {
		t.Fatal(err)
	}
	capture("completed")
	db, _ = agreedRepairDB(t)
	if _, err := db.Exec("UPDATE npc_inventory SET quantity=0 WHERE npc_id='merchant' AND item_id='coin'"); err != nil {
		t.Fatal(err)
	}
	if _, err := negotiation.ProcessRepairExecution(ctx, db, "w", "n"); err != nil {
		t.Fatal(err)
	}
	capture("blocked")
	if dir := os.Getenv("CYBERTOWN_ACCEPTANCE_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		raw, err := json.MarshalIndent(snapshots, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "execution.json"), raw, 0644); err != nil {
			t.Fatal(err)
		}
	}
}
