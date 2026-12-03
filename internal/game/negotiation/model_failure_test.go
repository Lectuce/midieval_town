package negotiation

import (
	"context"
	"testing"
)

func TestModelFailureEndsMeetingWithoutInventingAgreement(t *testing.T) {
	ctx := context.Background()
	db := discussionDB(t)
	work := claimDiscussionTest(t, db, DiscussionReview)
	if err := FailDiscussion(ctx, db, "w", "n", work.EventID, "暂未取得有效决定"); err != nil {
		t.Fatal(err)
	}
	// Retrying failure persistence must not introduce another event or agreement.
	if err := FailDiscussion(ctx, db, "w", "n", work.EventID, "暂未取得有效决定"); err != nil {
		t.Fatal(err)
	}
	var status string
	var confirmed, jobs, coins int
	if err := db.QueryRow(`SELECT status FROM negotiations WHERE id='n'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	db.QueryRow(`SELECT payer_confirmed FROM repair_proposals WHERE id='p'`).Scan(&confirmed)
	db.QueryRow(`SELECT COUNT(*) FROM repair_jobs`).Scan(&jobs)
	db.QueryRow(`SELECT quantity FROM npc_inventory WHERE npc_id='merchant' AND item_id='coin'`).Scan(&coins)
	if status != "failed" || confirmed != 0 || jobs != 0 || coins != 20 {
		t.Fatal(status, confirmed, jobs, coins)
	}
}
