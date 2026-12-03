package repair

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	constError "cybertown/internal/game/const_error"
	"cybertown/internal/game/storage"
)

func TestProposalCreationDoesNotLeakPayerBudget(t *testing.T) {
	ctx := context.Background()
	db, err := storage.OpenDatabase(ctx, filepath.Join(t.TempDir(), "game.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.ExecContext(ctx, `
		INSERT INTO worlds VALUES ('town-1', '1348-05-01T08:00:00Z', 1);
		INSERT INTO scenes VALUES ('town-1', 'town', 'Town');
		INSERT INTO players VALUES ('town-1', 'player-1', 'Henry', 'town', 'active', 0, 0, 0, 1);
		INSERT INTO npcs VALUES ('town-1', 'merchant', 'Martin', 'merchant', 'p', 'b', 'town', 'idle', 0, 0, 0, 1);
		INSERT INTO npcs VALUES ('town-1', 'blacksmith', 'Roland', 'blacksmith', 'p', 'b', 'town', 'idle', 0, 0, 0, 1);
		INSERT INTO carts VALUES ('town-1', 'abandoned_cart', 'town', 0, 0, 0, 'damaged', 100, 1);
		INSERT INTO npc_inventory VALUES ('town-1', 'merchant', 'coin', 20, 1);
		INSERT INTO npc_inventory VALUES ('town-1', 'blacksmith', 'coin', 0, 1);
		INSERT INTO npc_inventory VALUES ('town-1', 'blacksmith', 'repair_material', 3, 1);
	`)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Date(1348, 5, 1, 12, 0, 0, 0, time.UTC)
	need, err := InitRepairNeed(ctx, db, RepairNeed{WorldID: "town-1", CartID: "abandoned_cart", PayerNPCID: "merchant", Purpose: "recover transport", NeededBy: &deadline, DeadlineKind: DeadlinePreferred, PreferredPriceCoins: 4, MaxPriceCoins: 5, Priority: PriorityCost, Source: "test", Revision: 1})
	if err != nil {
		t.Fatal(err)
	}

	p, err := CreateRepairProposal(ctx, db, "town-1", CreateRepairProposalRequest{
		ID: "expensive", MethodID: MethodReplaceParts, MethodRevision: 1,
		NeedRevision: need.Revision, PriceCoins: 8, MaterialCount: 3, DurationMinutes: 60,
	})
	if err != nil {
		t.Fatalf("legal worker offer was rejected: %v", err)
	}
	p, err = ConfirmRepairProposal(ctx, db, "town-1", p.ID, "blacksmith", p.Revision)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO repair_proposal_deliveries
		(world_id, proposal_id, player_id, recipient_npc_id, source_turn_id, received_at)
		VALUES ('town-1', ?, 'player-1', 'merchant', 'test', CURRENT_TIMESTAMP)`, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = ConfirmRepairProposal(ctx, db, "town-1", p.ID, "merchant", p.Revision)
	if !errors.Is(err, constError.ErrRepairNeedRejected) {
		t.Fatalf("payer accepted offer above hard budget: %v", err)
	}
}

func TestBoundProposalExecutesUsingMethod(t *testing.T) {
	ctx := context.Background()
	db, err := storage.OpenDatabase(ctx, filepath.Join(t.TempDir(), "game.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.ExecContext(ctx, `
		INSERT INTO worlds VALUES ('town-1', '1348-05-01T08:00:00Z', 1);
		INSERT INTO scenes VALUES ('town-1', 'town', 'Town');
		INSERT INTO players VALUES ('town-1', 'player-1', 'Henry', 'town', 'active', 0, 0, 0, 1);
		INSERT INTO npcs VALUES ('town-1', 'merchant', 'Martin', 'merchant', 'p', 'b', 'town', 'idle', 0, 0, 0, 1);
		INSERT INTO npcs VALUES ('town-1', 'blacksmith', 'Roland', 'blacksmith', 'p', 'b', 'town', 'idle', 0, 0, 0, 1);
		INSERT INTO carts VALUES ('town-1', 'abandoned_cart', 'town', 0, 0, 0, 'damaged', 100, 1);
		INSERT INTO npc_inventory VALUES ('town-1', 'merchant', 'coin', 20, 1);
		INSERT INTO npc_inventory VALUES ('town-1', 'blacksmith', 'coin', 0, 1);
		INSERT INTO npc_inventory VALUES ('town-1', 'blacksmith', 'repair_material', 3, 1);
	`)
	if err != nil {
		t.Fatal(err)
	}
	need, err := InitRepairNeed(ctx, db, RepairNeed{WorldID: "town-1", CartID: "abandoned_cart", PayerNPCID: "merchant", Purpose: "recover transport", DeadlineKind: DeadlineNone, PreferredPriceCoins: 5, MaxPriceCoins: 10, Priority: PriorityBalanced, Source: "test", Revision: 1})
	if err != nil {
		t.Fatal(err)
	}
	p, err := CreateRepairProposal(ctx, db, "town-1", CreateRepairProposalRequest{ID: "legal", MethodID: MethodReplaceParts, MethodRevision: 1, NeedRevision: need.Revision, PriceCoins: 5, MaterialCount: 3, DurationMinutes: 60})
	if err != nil {
		t.Fatal(err)
	}
	p, err = ConfirmRepairProposal(ctx, db, "town-1", p.ID, "blacksmith", p.Revision)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO repair_proposal_deliveries
		(world_id, proposal_id, player_id, recipient_npc_id, source_turn_id, received_at)
		VALUES ('town-1', ?, 'player-1', 'merchant', 'test', CURRENT_TIMESTAMP)`, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	p, err = ConfirmRepairProposal(ctx, db, "town-1", p.ID, "merchant", p.Revision)
	if err != nil {
		t.Fatal(err)
	}
	job, err := StartCartRepair(ctx, db, "town-1", p.ID, p.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if !job.FinishAt.Equal(time.Date(1348, 5, 1, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected method finish time: %v", job.FinishAt)
	}
	var merchantCoins, workerMaterials int64
	if err := db.QueryRowContext(ctx, `SELECT quantity FROM npc_inventory WHERE npc_id='merchant' AND item_id='coin'`).Scan(&merchantCoins); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT quantity FROM npc_inventory WHERE npc_id='blacksmith' AND item_id='repair_material'`).Scan(&workerMaterials); err != nil {
		t.Fatal(err)
	}
	if merchantCoins != 15 || workerMaterials != 0 {
		t.Fatalf("resources not applied: coins=%d materials=%d", merchantCoins, workerMaterials)
	}
}
