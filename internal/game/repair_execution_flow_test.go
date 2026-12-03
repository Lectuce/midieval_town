package game_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"cybertown/internal/game"
	"cybertown/internal/game/negotiation"
	"cybertown/internal/game/repair"
	"cybertown/internal/game/storage"
	"cybertown/internal/game/world"
)

// Exercise the real consent, execution and world-clock boundary without a model.
func agreedRepairDB(t *testing.T) (*sql.DB, string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "game.db")
	db, err := storage.OpenDatabase(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := negotiation.InitDiscussion(ctx, db); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
	INSERT INTO worlds VALUES ('w','1348-05-01T08:00:00Z',1);
	INSERT INTO scenes VALUES ('w','town','Town');
	INSERT INTO players VALUES ('w','player','Henry','town','active',0,0,0,1);
	INSERT INTO npcs VALUES ('w','merchant','Martin','merchant','p','b','town','idle',0,0,0,1);
	INSERT INTO npcs VALUES ('w','blacksmith','Roland','blacksmith','p','b','town','idle',0,0,0,1);
	INSERT INTO carts VALUES ('w','abandoned_cart','town',0,0,0,'damaged',100,1);
	INSERT INTO npc_inventory VALUES ('w','merchant','coin',20,1),('w','blacksmith','coin',0,1),('w','blacksmith','repair_material',3,1);
	INSERT INTO repair_needs VALUES ('w','abandoned_cart','merchant','运输铁矿',NULL,'none',5,10,'cost','initial',1);
	`)
	if err != nil {
		t.Fatal(err)
	}
	p, err := repair.CreateRepairProposal(ctx, db, "w", repair.CreateRepairProposalRequest{
		ID: "p", MethodID: repair.MethodReplaceParts, MethodRevision: 1, NeedRevision: 1, PriceCoins: 5, MaterialCount: 3, DurationMinutes: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err = repair.ConfirmRepairProposal(ctx, db, "w", p.ID, "blacksmith", p.Revision)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
	UPDATE npcs SET current_activity='attending_meeting';
	INSERT INTO negotiations (world_id,id,player_id,cart_id,request_id,initial_proposal_id,initial_proposal_revision,current_proposal_id,current_proposal_revision,status)
	VALUES ('w','n','player','abandoned_cart','r','p',2,'p',2,'discussing');
	INSERT INTO negotiation_participants VALUES ('w','n','merchant','accepted','arrived'),('w','n','blacksmith','accepted','arrived');
	INSERT INTO npc_move_jobs (world_id,id,negotiation_id,npc_id,route_id,route_json,scene_id,floor,speed,started_game_time,previous_activity,expected_npc_revision,status)
	VALUES ('w','jm','n','merchant','r','[{"x":0,"y":0}]','town',0,24,'1348-05-01T08:00:00Z','idle',1,'arrived'),
	('w','jb','n','blacksmith','r','[{"x":0,"y":0}]','town',0,24,'1348-05-01T08:00:00Z','idle',1,'arrived');
	`)
	if err != nil {
		t.Fatal(err)
	}
	if err := negotiation.EnsureDiscussionStarted(ctx, db, "w", "n"); err != nil {
		t.Fatal(err)
	}
	w, err := negotiation.ClaimDiscussion(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if err := negotiation.FinishDiscussion(ctx, db, w, negotiation.DiscussionDecision{Action: "accept_proposal", Speech: "行，就照这价钱修。"}); err != nil {
		t.Fatal(err)
	}
	return db, path
}

func advanceRepairClock(t *testing.T, db *sql.DB, elapsed time.Duration) {
	t.Helper()
	ctx := context.Background()
	w, err := world.GetWorld(ctx, db, "w")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := game.AdvanceWorldTime(ctx, db, "w", elapsed, w.Revision); err != nil {
		t.Fatal(err)
	}
}

func TestAgreementExecutionCompletesByGameClockAndSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	db, path := agreedRepairDB(t)
	// Crash after agreement but before the background execution pass.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := storage.OpenDatabase(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := negotiation.RecoverRepairExecutions(ctx, db); err != nil {
		t.Fatal(err)
	}
	pending, err := negotiation.ListPendingRepairExecutions(ctx, db)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending=%v error=%v", pending, err)
	}
	if _, err := negotiation.ProcessRepairExecution(ctx, db, "w", "n"); err != nil {
		t.Fatal(err)
	}
	advanceRepairClock(t, db, 59*time.Minute)
	view, err := negotiation.GetMeetingView(ctx, db, "w", "player", "n")
	if err != nil || view.Execution.Status != "repairing" || view.Execution.CartStatus != "repairing" {
		t.Fatalf("premature completion: %+v %v", view.Execution, err)
	}
	advanceRepairClock(t, db, time.Minute)
	// Read immediately after settlement, before the next background poll.
	view, err = negotiation.GetMeetingView(ctx, db, "w", "player", "n")
	if err != nil || view.Execution.Status != "completed" || view.Execution.CartStatus != "ready" {
		t.Fatalf("completed view: %+v %v", view.Execution, err)
	}
	if _, err := negotiation.ProcessRepairExecution(ctx, db, "w", "n"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = storage.OpenDatabase(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := negotiation.RecoverRepairExecutions(ctx, db); err != nil {
		t.Fatal(err)
	}
	if changed, err := negotiation.ProcessRepairExecution(ctx, db, "w", "n"); err != nil || changed {
		t.Fatalf("completion replayed: %t %v", changed, err)
	}
	advanceRepairClock(t, db, time.Hour)
	var coins, paid, materials, jobs, receipts, directorCalls int
	var activity string
	if err := db.QueryRow(`SELECT
		(SELECT quantity FROM npc_inventory WHERE npc_id='merchant' AND item_id='coin'),
		(SELECT quantity FROM npc_inventory WHERE npc_id='blacksmith' AND item_id='coin'),
		(SELECT quantity FROM npc_inventory WHERE npc_id='blacksmith' AND item_id='repair_material'),
		(SELECT COUNT(*) FROM repair_jobs),
		(SELECT COUNT(*) FROM negotiation_discussion_data WHERE kind='execution'),
		(SELECT director_calls FROM negotiations WHERE id='n'),
		(SELECT current_activity FROM npcs WHERE id='blacksmith')`).Scan(&coins, &paid, &materials, &jobs, &receipts, &directorCalls, &activity); err != nil {
		t.Fatal(err)
	}
	if coins != 15 || paid != 5 || materials != 0 || jobs != 1 || receipts != 2 || directorCalls != 0 || activity != "idle" {
		t.Fatalf("incorrect settlement: coins=%d paid=%d materials=%d jobs=%d receipts=%d directors=%d activity=%s", coins, paid, materials, jobs, receipts, directorCalls, activity)
	}
}

func TestRepairSettlementRollsBackClockAndActivityOnFailure(t *testing.T) {
	ctx := context.Background()
	db, _ := agreedRepairDB(t)
	if _, err := negotiation.ProcessRepairExecution(ctx, db, "w", "n"); err != nil {
		t.Fatal(err)
	}
	w, err := world.GetWorld(ctx, db, "w")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER stop_settlement BEFORE UPDATE OF repair_status ON carts
		WHEN NEW.repair_status='ready' BEGIN SELECT RAISE(ABORT,'forced settlement failure'); END;`); err != nil {
		t.Fatal(err)
	}
	if _, err := game.AdvanceWorldTime(ctx, db, "w", time.Hour, w.Revision); err == nil {
		t.Fatal("expected settlement failure")
	}
	after, err := world.GetWorld(ctx, db, "w")
	if err != nil || after.Revision != w.Revision || !after.GameTime.Equal(w.GameTime) {
		t.Fatalf("clock not rolled back: %+v %v", after, err)
	}
	var status, activity string
	if err := db.QueryRow(`SELECT status,(SELECT current_activity FROM npcs WHERE id='blacksmith') FROM repair_jobs`).Scan(&status, &activity); err != nil {
		t.Fatal(err)
	}
	if status != "running" || activity != "repairing:repair-p" {
		t.Fatalf("partial settlement: %s %s", status, activity)
	}
	if _, err := db.Exec("DROP TRIGGER stop_settlement"); err != nil {
		t.Fatal(err)
	}
	// A newer activity must never be cleared by completion of this old job.
	if _, err := db.Exec("UPDATE npcs SET current_activity='other_work',revision=revision+1 WHERE id='blacksmith'"); err != nil {
		t.Fatal(err)
	}
	advanceRepairClock(t, db, time.Hour)
	if err := db.QueryRow("SELECT current_activity FROM npcs WHERE id='blacksmith'").Scan(&activity); err != nil {
		t.Fatal(err)
	}
	if activity != "other_work" {
		t.Fatal("settlement overwrote newer activity")
	}
}
