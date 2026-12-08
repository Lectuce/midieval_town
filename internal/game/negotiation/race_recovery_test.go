package negotiation

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"cybertown/internal/game/storage"
)

func openRaceDB(t *testing.T, id string) (*sql.DB, string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), id+".db")
	db, err := storage.OpenDatabase(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := InitDiscussion(ctx, db); err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO worlds VALUES ('w','1348-05-01T08:00:00Z',1);
		INSERT INTO scenes VALUES ('w','town','Town');
		INSERT INTO players VALUES ('w','player','Henry','town','active',0,0,0,1);
		INSERT INTO npcs VALUES ('w','merchant','Martin','merchant','p','b','town','attending_meeting',0,0,0,1);
		INSERT INTO npcs VALUES ('w','blacksmith','Roland','blacksmith','p','b','town','attending_meeting',0,0,0,1);
		INSERT INTO carts VALUES ('w','abandoned_cart','town',0,0,0,'damaged',100,1);
		INSERT INTO repair_needs VALUES ('w','abandoned_cart','merchant','运输铁矿','1348-05-01T12:00:00Z','preferred',4,10,'cost','initial',1);
		INSERT INTO npc_inventory VALUES ('w','merchant','coin',20,1),('w','blacksmith','coin',0,1),('w','blacksmith','repair_material',3,1);
		INSERT INTO repair_proposals (world_id,id,cart_id,payer_npc_id,worker_npc_id,price_coins,material_count,duration_minutes,worker_confirmed,revision,method_id,method_revision,need_revision)
		VALUES ('w','p','abandoned_cart','merchant','blacksmith',5,3,60,1,2,'replace_parts',1,1);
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
	if _, err := db.ExecContext(ctx, "UPDATE repair_proposals SET worker_execution_authorized=1 WHERE id='p'"); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDiscussionStarted(ctx, db, "w", "n"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE negotiation_discussion_data SET payload_json='{}' WHERE kind='opening'`); err != nil {
		t.Fatal(err)
	}
	return db, path
}

func TestSinglePlayerRaceAndCrashRecoveryEval(t *testing.T) {
	ctx := context.Background()
	scale := 3
	if testing.Short() {
		scale = 1
	}

	var (
		staleBlocked         int
		duplicateBlocked     int
		midTurnSafeStopped   int
		postAgreeRecovered   int
		unexpectedDeductions int
	)

	// A. 60 rounds (20 in -short): foreground player updates RepairNeed while background Director/NPC is thinking.
	for i := 0; i < 20*scale; i++ {
		db, _ := openRaceDB(t, "stale")
		w := claimDiscussionTest(t, db, DiscussionReview)
		finishDiscussionTest(t, db, w, DiscussionDecision{Action: "request_change", Speech: "有点贵", Topic: "price", Reason: "想省钱"})
		dirWork := claimDiscussionTest(t, db, DiscussionDirector)

		// Foreground player updates need_revision mid-thought.
		if _, err := db.ExecContext(ctx, `UPDATE repair_needs SET revision=revision+1`); err != nil {
			db.Close()
			t.Fatal(err)
		}
		err := FinishDiscussion(ctx, db, dirWork, directorTestDecision(dirWork, GoalDeadline))
		if !errors.Is(err, ErrDiscussionState) {
			db.Close()
			t.Fatalf("round %d: expected ErrDiscussionState, got %v", i, err)
		}
		var coins, jobs int
		_ = db.QueryRowContext(ctx, `SELECT (SELECT quantity FROM npc_inventory WHERE npc_id='merchant' AND item_id='coin'), (SELECT COUNT(*) FROM repair_jobs)`).Scan(&coins, &jobs)
		if coins != 20 || jobs != 0 {
			unexpectedDeductions++
		}
		staleBlocked++
		db.Close()
	}

	// B. 45 rounds (15 in -short): duplicate FinishDiscussion + overlapping ProcessRepairExecution triggers.
	for i := 0; i < 15*scale; i++ {
		db, _ := openRaceDB(t, "dup")
		w := claimDiscussionTest(t, db, DiscussionReview)
		d := DiscussionDecision{Action: "accept_proposal", Speech: "同意"}
		finishDiscussionTest(t, db, w, d)
		finishDiscussionTest(t, db, w, d) // duplicate event completion

		var wg sync.WaitGroup
		for g := 0; g < 4; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _ = ProcessRepairExecution(ctx, db, "w", "n")
			}()
		}
		wg.Wait()

		var coins, materials, jobs int
		_ = db.QueryRowContext(ctx, `SELECT (SELECT quantity FROM npc_inventory WHERE npc_id='merchant' AND item_id='coin'),
			(SELECT quantity FROM npc_inventory WHERE npc_id='blacksmith' AND item_id='repair_material'),
			(SELECT COUNT(*) FROM repair_jobs)`).Scan(&coins, &materials, &jobs)
		if coins != 15 || materials != 0 || jobs != 1 {
			unexpectedDeductions++
			db.Close()
			t.Fatalf("dup round %d violated atomicity: coins=%d mat=%d jobs=%d", i, coins, materials, jobs)
		}
		duplicateBlocked++
		db.Close()
	}

	// C1. 30 rounds (10 in -short): crash mid-LLM turn ('processing') -> RecoverDiscussions safely stops without auto-replaying or charging.
	for i := 0; i < 10*scale; i++ {
		db, path := openRaceDB(t, "crash_midturn")
		if _, err := ClaimDiscussion(ctx, db); err != nil {
			db.Close()
			t.Fatal(err)
		}
		db.Close()

		db, err := storage.OpenDatabase(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		if err := RecoverDiscussions(ctx, db); err != nil {
			db.Close()
			t.Fatal(err)
		}
		var status string
		var coins, jobs int
		_ = db.QueryRowContext(ctx, `SELECT status FROM negotiations WHERE id='n'`).Scan(&status)
		_ = db.QueryRowContext(ctx, `SELECT (SELECT quantity FROM npc_inventory WHERE npc_id='merchant' AND item_id='coin'), (SELECT COUNT(*) FROM repair_jobs)`).Scan(&coins, &jobs)
		if status != "failed" || coins != 20 || jobs != 0 {
			unexpectedDeductions++
			db.Close()
			t.Fatalf("mid-turn crash round %d invalid state: status=%s coins=%d jobs=%d", i, status, coins, jobs)
		}
		midTurnSafeStopped++
		db.Close()
	}

	// C2. 30 rounds (10 in -short): crash after both-side agreement before repair execution -> RecoverRepairExecutions resumes and executes once.
	for i := 0; i < 10*scale; i++ {
		db, path := openRaceDB(t, "crash_agreed")
		w := claimDiscussionTest(t, db, DiscussionReview)
		finishDiscussionTest(t, db, w, DiscussionDecision{Action: "accept_proposal", Speech: "双方确认"})
		if _, err := db.ExecContext(ctx, `DELETE FROM negotiation_repair_executions`); err != nil {
			db.Close()
			t.Fatal(err)
		}
		db.Close()

		db, err := storage.OpenDatabase(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		if err := RecoverRepairExecutions(ctx, db); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if _, err := ProcessRepairExecution(ctx, db, "w", "n"); err != nil {
			db.Close()
			t.Fatal(err)
		}
		var coins, jobs int
		_ = db.QueryRowContext(ctx, `SELECT (SELECT quantity FROM npc_inventory WHERE npc_id='merchant' AND item_id='coin'), (SELECT COUNT(*) FROM repair_jobs)`).Scan(&coins, &jobs)
		if coins != 15 || jobs != 1 {
			unexpectedDeductions++
			db.Close()
			t.Fatalf("post-agree crash round %d invalid state: coins=%d jobs=%d", i, coins, jobs)
		}
		postAgreeRecovered++
		db.Close()
	}

	if unexpectedDeductions != 0 {
		t.Fatalf("unexpected deductions: %d", unexpectedDeductions)
	}

	t.Logf("RESUME_METRICS_RACE scenarios=%d stale_revision_blocked=%d duplicate_exec_idempotent=%d mid_turn_crash_safe_stopped=%d post_agree_crash_recovered=%d unexpected_deductions=%d",
		staleBlocked+duplicateBlocked+midTurnSafeStopped+postAgreeRecovered, staleBlocked, duplicateBlocked, midTurnSafeStopped, postAgreeRecovered, unexpectedDeductions)
}
