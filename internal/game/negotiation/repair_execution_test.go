package negotiation

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"

	"cybertown/internal/game/repair"
	"cybertown/internal/game/storage"
)

func agreeRepair(t *testing.T, db *sql.DB) {
	t.Helper()
	w := claimDiscussionTest(t, db, DiscussionReview)
	finishDiscussionTest(t, db, w, DiscussionDecision{Action: "accept_proposal", Speech: "行，就照这价钱修。"})
}

func checkRepairResources(t *testing.T, db *sql.DB, coins, materials, jobs int) {
	t.Helper()
	var gotCoins, gotMaterials, gotJobs int
	if err := db.QueryRow(`SELECT (SELECT quantity FROM npc_inventory WHERE npc_id='merchant' AND item_id='coin'),
		(SELECT quantity FROM npc_inventory WHERE npc_id='blacksmith' AND item_id='repair_material'),(SELECT COUNT(*) FROM repair_jobs)`).Scan(&gotCoins, &gotMaterials, &gotJobs); err != nil {
		t.Fatal(err)
	}
	if gotCoins != coins || gotMaterials != materials || gotJobs != jobs {
		t.Fatalf("resources %d/%d/%d want %d/%d/%d", gotCoins, gotMaterials, gotJobs, coins, materials, jobs)
	}
}

func TestRepairExecutionAtomicAndConcurrentIdempotence(t *testing.T) {
	ctx := context.Background()
	db := discussionDB(t)
	agreeRepair(t, db)
	view, err := GetMeetingView(ctx, db, "w", "player", "n")
	if err != nil || view.Execution == nil || view.Execution.Status != "pending" {
		t.Fatalf("pending view %+v %v", view.Execution, err)
	}
	checkRepairResources(t, db, 20, 3, 0)
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := ProcessRepairExecution(ctx, db, "w", "n"); errs <- err }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	checkRepairResources(t, db, 15, 0, 1)
	view, err = GetMeetingView(ctx, db, "w", "player", "n")
	if err != nil || view.Execution.Status != "repairing" || view.Execution.Attempts != 1 || view.Execution.JobID != "repair-p" || view.Execution.FinishAt != "1348-05-01T09:00:00Z" {
		t.Fatalf("repairing view %+v %v", view.Execution, err)
	}
	var activity string
	if err := db.QueryRow("SELECT current_activity FROM npcs WHERE id='blacksmith'").Scan(&activity); err != nil {
		t.Fatal(err)
	}
	if activity != "repairing:repair-p" {
		t.Fatalf("worker not reserved: %s", activity)
	}
	var receipts int
	if err := db.QueryRow("SELECT COUNT(*) FROM negotiation_discussion_data WHERE kind='execution'").Scan(&receipts); err != nil {
		t.Fatal(err)
	}
	if receipts != 1 {
		t.Fatalf("duplicate receipt: %d", receipts)
	}
}

func TestRepairExecutionBlockedIsTerminalAndRollsBack(t *testing.T) {
	for _, tc := range []struct{ name, sql, want string }{
		{"funds", "UPDATE npc_inventory SET quantity=0 WHERE npc_id='merchant' AND item_id='coin'", "付款或材料"},
		{"materials", "UPDATE npc_inventory SET quantity=0 WHERE npc_id='blacksmith' AND item_id='repair_material'", "付款或材料"},
		{"busy", "UPDATE npcs SET current_activity='other_work',revision=revision+1 WHERE id='blacksmith'", "其他行动"},
		{"need", "UPDATE repair_needs SET revision=revision+1", "版本"},
		{"deadline", "UPDATE repair_needs SET needed_by='1348-05-01T08:30:00Z',deadline_kind='hard'", "期限"},
		{"authorization", "UPDATE repair_proposals SET worker_execution_authorized=0", "执行授权"},
		{"late_write_error", `CREATE TRIGGER fail_job BEFORE INSERT ON repair_jobs BEGIN SELECT RAISE(ABORT,'test failure after materials and payment'); END;`, "未通过检查"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db := discussionDB(t)
			agreeRepair(t, db)
			if _, err := db.Exec(tc.sql); err != nil {
				t.Fatal(err)
			}
			if _, err := ProcessRepairExecution(ctx, db, "w", "n"); err != nil {
				t.Fatal(err)
			}
			view, err := GetMeetingView(ctx, db, "w", "player", "n")
			if err != nil || view.Execution.Status != "blocked" || !strings.Contains(view.Execution.Message, tc.want) {
				t.Fatalf("blocked view %+v %v", view.Execution, err)
			}
			if err := RecoverRepairExecutions(ctx, db); err != nil {
				t.Fatal(err)
			}
			changed, err := ProcessRepairExecution(ctx, db, "w", "n")
			if err != nil || changed {
				t.Fatalf("blocked execution retried: %t %v", changed, err)
			}
			coins, materials := 20, 3
			if tc.name == "funds" {
				coins = 0
			}
			if tc.name == "materials" {
				materials = 0
			}
			checkRepairResources(t, db, coins, materials, 0)
			var cart string
			if err := db.QueryRow("SELECT repair_status FROM carts").Scan(&cart); err != nil || cart != "damaged" {
				t.Fatalf("partial cart change: %s %v", cart, err)
			}
		})
	}
}

func TestRepairExecutionRecoveryAndAlreadyExecutedQuote(t *testing.T) {
	ctx := context.Background()
	db := discussionDB(t)
	agreeRepair(t, db)
	// Simulate a pre-receipt agreed row, then restart the actual database connection.
	if _, err := db.Exec("DELETE FROM negotiation_repair_executions"); err != nil {
		t.Fatal(err)
	}
	var seq int
	var name, path string
	if err := db.QueryRow("PRAGMA database_list").Scan(&seq, &name, &path); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := storage.OpenDatabase(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := RecoverRepairExecutions(ctx, db); err != nil {
		t.Fatal(err)
	}
	// Another authorized entry has already started this exact quote; recover its job.
	if _, err := repair.StartCartRepair(ctx, db, "w", "p", 3); err != nil {
		t.Fatal(err)
	}
	if _, err := ProcessRepairExecution(ctx, db, "w", "n"); err != nil {
		t.Fatal(err)
	}
	checkRepairResources(t, db, 15, 0, 1)
	if err := RecoverRepairExecutions(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := ProcessRepairExecution(ctx, db, "w", "n"); err != nil {
		t.Fatal(err)
	}
	checkRepairResources(t, db, 15, 0, 1)
}

func TestRecoveryDoesNotAuthorizeHistoricalAgreement(t *testing.T) {
	ctx := context.Background()
	db := discussionDB(t)
	agreeRepair(t, db)
	// An upgraded historical agreement has confirmation, but no execution consent.
	if _, err := db.Exec(`DELETE FROM negotiation_repair_executions;
		UPDATE repair_proposals SET payer_execution_authorized=0,worker_execution_authorized=0;`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := RecoverRepairExecutions(ctx, db); err != nil {
			t.Fatal(err)
		}
		if _, err := ProcessRepairExecution(ctx, db, "w", "n"); err != nil {
			t.Fatal(err)
		}
	}
	view, err := GetMeetingView(ctx, db, "w", "player", "n")
	if err != nil {
		t.Fatal(err)
	}
	if view.Status != "agreed" || view.Execution.Status != "blocked" || view.Execution.Attempts != 1 ||
		view.Proposal.PayerExecutionAuthorized || view.Proposal.WorkerExecutionAuthorized {
		t.Fatalf("historical consent changed: %+v", view)
	}
	checkRepairResources(t, db, 20, 3, 0)
}

func TestRecoveryOfCancelledJobDoesNotReportRepairing(t *testing.T) {
	ctx := context.Background()
	db := discussionDB(t)
	agreeRepair(t, db)
	if _, err := repair.StartCartRepair(ctx, db, "w", "p", 3); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE repair_jobs SET status='cancelled',revision=revision+1;
		UPDATE carts SET repair_status='damaged',revision=revision+1;
		UPDATE npcs SET current_activity='idle',revision=revision+1 WHERE id='blacksmith';`); err != nil {
		t.Fatal(err)
	}
	if _, err := ProcessRepairExecution(ctx, db, "w", "n"); err != nil {
		t.Fatal(err)
	}
	view, err := GetMeetingView(ctx, db, "w", "player", "n")
	if err != nil {
		t.Fatal(err)
	}
	if view.Execution.Status != "blocked" || view.Execution.JobID != "repair-p" || !strings.Contains(view.Execution.Message, "已发生的付款和耗材") {
		t.Fatalf("cancelled job misreported: %+v", view.Execution)
	}
	var falseReceipts int
	if err := db.QueryRow(`SELECT COUNT(*) FROM negotiation_events WHERE text LIKE '%已开始修车%'`).Scan(&falseReceipts); err != nil {
		t.Fatal(err)
	}
	if falseReceipts != 0 {
		t.Fatal("reported a cancelled repair as starting")
	}
	pending, err := ListPendingRepairExecutions(ctx, db)
	if err != nil || len(pending) != 0 {
		t.Fatalf("cancelled execution still queued: %v %v", pending, err)
	}
	checkRepairResources(t, db, 15, 0, 1)
}
