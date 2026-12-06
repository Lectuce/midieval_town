package negotiation

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"cybertown/internal/game/transport"
)

func autonomousDB(t *testing.T) *sql.DB {
	t.Helper()
	db := discussionDB(t)
	_, err := db.Exec(`UPDATE negotiation_discussion_data SET payload_json='{"dialogue_version":1}' WHERE kind='opening';
 INSERT INTO npcs VALUES('w','porter','Otto','porter','own carrier persona','b','town','idle',0,0,0,1),('w','innkeeper','Martha','innkeeper','own innkeeper persona','b','town','serving_guests',0,0,0,1);
 INSERT INTO transport_capabilities(world_id,npc_id,capacity_kg,minutes_per_batch,fee_per_batch) VALUES('w','porter',40,30,2),('w','innkeeper',20,30,1);
 INSERT INTO cargo_stocks VALUES('w','abandoned_cart_site','iron_ore',100,1);`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}
func TestAutonomousQuestionCounterAndAcceptanceWithoutDirector(t *testing.T) {
	db := autonomousDB(t)
	w := claimDiscussionTest(t, db, DiscussionReview)
	if !w.Input.Autonomous {
		t.Fatal("new meeting must be autonomous")
	}
	finishDiscussionTest(t, db, w, DiscussionDecision{Action: "request_change", Speech: "想便宜些，有其他办法吗？", Topic: "price", Reason: "希望省钱"})
	w = claimDiscussionTest(t, db, DiscussionCounter)
	if w.Input.Request.RequestedBy != "merchant" {
		t.Fatal("not a direct NPC request")
	}
	d, err := DecodeDiscussionModelOutput(w.Input, `{"action":"ask_question","target":"merchant","goal":"deadline","topic":"duration","question":"你最晚何时用车？","speech":"你最晚何时用车？","purpose":"判断慢修是否来得及","reason":"不同修法需要不同时间"}`)
	if err != nil {
		t.Fatal(err)
	}
	finishDiscussionTest(t, db, w, d)
	w = claimDiscussionTest(t, db, DiscussionClarify)
	if w.Input.Request.RequestedBy != "blacksmith" {
		t.Fatal("question was not delivered from blacksmith")
	}
	finishDiscussionTest(t, db, w, DiscussionDecision{Action: "clarify", Speech: "中午前要用。", Topic: "duration", Reason: "说明期限", Disclose: []string{"deadline"}, ReplyToEventID: w.Input.Request.EventID})
	w = claimDiscussionTest(t, db, DiscussionCounter)
	finishDiscussionTest(t, db, w, DiscussionDecision{Action: "counteroffer", Speech: "3枚，120分钟修旧件，你同意吗？", ReplyToEventID: w.Input.Request.EventID, Terms: &DiscussionTerms{MethodID: "reuse_parts", MethodRevision: 1, NeedRevision: 1, PriceCoins: 3, MaterialCount: 2, DurationMinutes: 120}})
	w = claimDiscussionTest(t, db, DiscussionReview)
	finishDiscussionTest(t, db, w, DiscussionDecision{Action: "accept_proposal", Speech: "同意。"})
	assertDiscussionResult(t, db, "agreed", 0)
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM transport_followups`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("successful repair created followup: %d %v", count, err)
	}
}

func beginFollowup(t *testing.T) *sql.DB {
	t.Helper()
	db := autonomousDB(t)
	w := claimDiscussionTest(t, db, DiscussionReview)
	finishDiscussionTest(t, db, w, DiscussionDecision{Action: "withdraw", Speech: "暂时不修车，我还得想办法把矿运回来。"})
	return db
}
func followupStep(t *testing.T, db *sql.DB, phase, action, candidate string) transport.FollowupWork {
	t.Helper()
	ctx := context.Background()
	w, err := transport.ClaimFollowup(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if w.State.Phase != phase {
		t.Fatalf("phase=%s want=%s", w.State.Phase, phase)
	}
	if phase != "payer" && len(w.OwnRepairNeed) > 0 {
		t.Fatal("private payer need leaked")
	}
	if phase == "director" && (w.Persona != "" || w.Coins != 0) {
		t.Fatal("director saw private state")
	}
	d := transport.FollowupDecision{Action: action, Candidate: candidate, Speech: "依照已提供的真实条件作出决定。"}
	if err = transport.FinishFollowup(ctx, db, w, d, nil); err != nil {
		t.Fatal(err)
	}
	if err = transport.FinishFollowup(ctx, db, w, d, nil); err != nil {
		t.Fatal("idempotent finish", err)
	}
	return w
}
func TestFollowupRequiresBothConsentsAndDeliversActualBatches(t *testing.T) {
	db := beginFollowup(t)
	ctx := context.Background()
	followupStep(t, db, "director", "contact", "porter")
	followupStep(t, db, "carrier", "accept", "")
	var coins int
	_ = db.QueryRow(`SELECT quantity FROM npc_inventory WHERE npc_id='merchant' AND item_id='coin'`).Scan(&coins)
	if coins != 20 {
		t.Fatal("carrier consent charged merchant")
	}
	followupStep(t, db, "payer", "accept", "")
	_ = db.QueryRow(`SELECT quantity FROM npc_inventory WHERE npc_id='merchant' AND item_id='coin'`).Scan(&coins)
	if coins != 14 {
		t.Fatalf("fee charged incorrectly: %d", coins)
	}
	for _, tt := range []struct {
		at        string
		delivered int64
		phase     string
	}{{"1348-05-01T08:29:00Z", 0, "running"}, {"1348-05-01T08:30:00Z", 40, "running"}, {"1348-05-01T09:00:00Z", 80, "running"}, {"1348-05-01T09:30:00Z", 100, "completed"}, {"1348-05-01T10:00:00Z", 100, "completed"}} {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		now, _ := time.Parse(time.RFC3339, tt.at)
		if err = transport.AdvanceFollowupTransportTx(ctx, tx, "w", now); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		f, err := transport.ReadFollowup(ctx, tx, "w", "n")
		if err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		if f.Delivered != tt.delivered || f.Phase != tt.phase {
			tx.Rollback()
			t.Fatalf("wrong batch settlement: %+v", f)
		}
		var total int64
		if err = tx.QueryRow(`SELECT SUM(quantity_kg) FROM cargo_stocks`).Scan(&total); err != nil || total != 100 {
			tx.Rollback()
			t.Fatal("cargo not conserved", total, err)
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	var cart, activity string
	_ = db.QueryRow(`SELECT repair_status FROM carts`).Scan(&cart)
	_ = db.QueryRow(`SELECT current_activity FROM npcs WHERE id='porter'`).Scan(&activity)
	if cart != "damaged" || activity != "idle" {
		t.Fatal("transport must not silently repair cart or keep provider reserved")
	}
}
func TestFollowupRefusalSelectsAnotherRole(t *testing.T) {
	db := beginFollowup(t)
	followupStep(t, db, "director", "contact", "porter")
	followupStep(t, db, "carrier", "decline", "")
	w := followupStep(t, db, "director", "contact", "innkeeper")
	if len(w.Options) != 1 || w.Options[0].NPC != "innkeeper" {
		t.Fatal("refused carrier offered again")
	}
	followupStep(t, db, "carrier", "accept", "")
	followupStep(t, db, "payer", "accept", "")
}
func TestFollowupChangedConditionsInvalidateConsent(t *testing.T) {
	for _, when := range []string{"before_claim", "during_call"} {
		t.Run(when, func(t *testing.T) {
			db := beginFollowup(t)
			ctx := context.Background()
			followupStep(t, db, "director", "contact", "porter")
			followupStep(t, db, "carrier", "accept", "")
			var w transport.FollowupWork
			var err error
			if when == "during_call" {
				w, err = transport.ClaimFollowup(ctx, db)
				if err != nil {
					t.Fatal(err)
				}
			}
			if _, err = db.Exec(`UPDATE transport_capabilities SET fee_per_batch=fee_per_batch+1,revision=revision+1 WHERE npc_id='porter'`); err != nil {
				t.Fatal(err)
			}
			if when == "during_call" {
				err = transport.FinishFollowup(ctx, db, w, transport.FollowupDecision{Action: "accept", Speech: "接受原报价。"}, nil)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				_, err = transport.ClaimFollowup(ctx, db)
				if !errors.Is(err, sql.ErrNoRows) {
					t.Fatal("expected replan without model", err)
				}
			}
			w, err = transport.ClaimFollowup(ctx, db)
			if err != nil || w.State.Phase != "director" || w.State.Candidate != "" {
				t.Fatal("consent not invalidated", w, err)
			}
			var coins int
			_ = db.QueryRow(`SELECT quantity FROM npc_inventory WHERE npc_id='merchant' AND item_id='coin'`).Scan(&coins)
			if coins != 20 {
				t.Fatal("stale acceptance charged payer")
			}
		})
	}
}
func TestFollowupCancelRestartAndNoFunds(t *testing.T) {
	for _, mode := range []string{"cancel", "restart", "funds", "invented"} {
		t.Run(mode, func(t *testing.T) {
			db := beginFollowup(t)
			ctx := context.Background()
			if mode == "funds" {
				followupStep(t, db, "director", "contact", "porter")
				followupStep(t, db, "carrier", "accept", "")
				if _, err := db.Exec(`UPDATE npc_inventory SET quantity=0 WHERE npc_id='merchant' AND item_id='coin'`); err != nil {
					t.Fatal(err)
				}
			}
			w, err := transport.ClaimFollowup(ctx, db)
			if err != nil {
				t.Fatal(err)
			}
			d := transport.FollowupDecision{Action: "contact", Candidate: "porter", Speech: "联系运力。"}
			switch mode {
			case "cancel":
				err = CancelDiscussion(ctx, db, "w", "player", "n")
			case "restart":
				err = transport.RecoverFollowups(ctx, db)
			case "funds":
				d.Action = "accept"
				d.Candidate = ""
			case "invented":
				d.Candidate = "invented_carrier"
			}
			if err != nil {
				t.Fatal(err)
			}
			err = transport.FinishFollowup(ctx, db, w, d, nil)
			if (mode == "funds" || mode == "invented") && err == nil {
				t.Fatal("invalid action accepted")
			}
			var cargo int
			if err = db.QueryRow(`SELECT quantity_kg FROM cargo_stocks WHERE location_id='abandoned_cart_site'`).Scan(&cargo); err != nil || cargo != 100 {
				t.Fatal("invalid/cancelled action moved cargo", cargo, err)
			}
		})
	}
}

func TestAutonomousClarifyRequiresDisclosureAndAllowsDeclineDisclosure(t *testing.T) {
	db := autonomousDB(t)
	w := claimDiscussionTest(t, db, DiscussionReview)
	finishDiscussionTest(t, db, w, DiscussionDecision{Action: "request_change", Speech: "想便宜些。", Topic: "price", Reason: "想省钱"})
	w = claimDiscussionTest(t, db, DiscussionCounter)
	d, err := DecodeDiscussionModelOutput(w.Input, `{"action":"ask_question","target":"merchant","goal":"deadline","topic":"duration","question":"你最晚什么时候要用车？","speech":"你最晚什么时候要用车？","purpose":"判断慢修可行性","reason":"不同修法耗时不同"}`)
	if err != nil {
		t.Fatal(err)
	}
	finishDiscussionTest(t, db, w, d)

	w = claimDiscussionTest(t, db, DiscussionClarify)
	// Answering a deadline question with action="clarify" without disclosing deadline must be rejected in code.
	if _, err := DecodeDiscussionModelOutput(w.Input, `{"action":"clarify","speech":"中午12点要用。","topic":"duration","reason":"说明期限","disclose":[]}`); err == nil {
		t.Fatal("expected clarify without relevant disclosure to be rejected")
	}
	// NPC can still autonomously choose decline_disclosure without disclosing private need.
	decl, err := DecodeDiscussionModelOutput(w.Input, `{"action":"decline_disclosure","speech":"具体用车时间我不方便透露。","topic":"duration","reason":"暂不公开期限","disclose":[]}`)
	if err != nil {
		t.Fatalf("decline_disclosure rejected: %v", err)
	}
	finishDiscussionTest(t, db, w, decl)
	w = claimDiscussionTest(t, db, DiscussionCounter)
	if w.Input.ActorID != "blacksmith" {
		t.Fatalf("expected blacksmith turn after decline_disclosure, got %s", w.Input.ActorID)
	}
}

func TestFollowupPayerDeclineReopensDirectorSelection(t *testing.T) {
	db := beginFollowup(t)
	followupStep(t, db, "director", "contact", "porter")
	followupStep(t, db, "carrier", "accept", "")
	followupStep(t, db, "payer", "decline", "")

	w := followupStep(t, db, "director", "contact", "innkeeper")
	if len(w.Options) != 1 || w.Options[0].NPC != "innkeeper" {
		t.Fatalf("declined carrier still offered after payer refusal: %+v", w.Options)
	}
	followupStep(t, db, "carrier", "accept", "")
	followupStep(t, db, "payer", "accept", "")
	var coins int
	_ = db.QueryRow(`SELECT quantity FROM npc_inventory WHERE npc_id='merchant' AND item_id='coin'`).Scan(&coins)
	if coins != 15 {
		t.Fatalf("expected 5 coins charged for innkeeper, remaining=%d", coins)
	}
}
