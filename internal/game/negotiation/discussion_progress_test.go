package negotiation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"cybertown/internal/game/repair"
	"cybertown/internal/game/storage"
)

func discussionDB(t *testing.T) *sql.DB {
	t.Helper()
	ctx := context.Background()
	db, err := storage.OpenDatabase(ctx, filepath.Join(t.TempDir(), "game.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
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
	// Historical protocol fixtures preserve compatibility for saved meetings.
	if _, err := db.Exec(`UPDATE negotiation_discussion_data SET payload_json='{}' WHERE kind='opening'`); err != nil {
		t.Fatal(err)
	}
	return db
}

func claimDiscussionTest(t *testing.T, db *sql.DB, kind string) DiscussionWork {
	t.Helper()
	w, err := ClaimDiscussion(context.Background(), db)
	if err != nil || w.Input.Kind != kind {
		t.Fatalf("claim %s: kind=%s err=%v", kind, w.Input.Kind, err)
	}
	return w
}

func finishDiscussionTest(t *testing.T, db *sql.DB, w DiscussionWork, d DiscussionDecision) {
	t.Helper()
	if err := FinishDiscussion(context.Background(), db, w, d); err != nil {
		t.Fatalf("finish %s: %v", d.Action, err)
	}
}

func directorTestDecision(w DiscussionWork, goal string) DiscussionDecision {
	d := DiscussionDecision{Action: "ask_clarification", Target: "merchant", Topic: "duration", Goal: goal,
		Question: "你最晚什么时候需要用车？", Purpose: "确认是否有时间选择其他修法", Reason: "工钱有分歧，用车时间还没说明",
		SourceEventID: w.SourceID, EvidenceEventIDs: []string{w.SourceID}}
	if goal == GoalRevisedTerms {
		d.Action, d.Target, d.Topic = "request_counteroffer", "blacksmith", "price"
		d.Question, d.Purpose = "按马丁刚说的用车时间，能否换一种修法重新报价？", "检验有无可接受的新条款"
	}
	return d
}

func startDispute(t *testing.T, db *sql.DB) DiscussionWork {
	t.Helper()
	w := claimDiscussionTest(t, db, DiscussionReview)
	finishDiscussionTest(t, db, w, DiscussionDecision{Action: "request_change", Speech: "这工钱有些贵。", Topic: "price", Reason: "希望少花些工钱"})
	return claimDiscussionTest(t, db, DiscussionDirector)
}

func assertDiscussionResult(t *testing.T, db *sql.DB, want string, calls int) {
	t.Helper()
	var status string
	var directors int
	if err := db.QueryRow("SELECT status,director_calls FROM negotiations WHERE id='n'").Scan(&status, &directors); err != nil {
		t.Fatal(err)
	}
	if status != want || directors != calls {
		t.Fatalf("result %s directors=%d, want %s/%d", status, directors, want, calls)
	}
}

func TestDiscussionDirectAcceptanceSkipsDirector(t *testing.T) {
	db := discussionDB(t)
	w := claimDiscussionTest(t, db, DiscussionReview)
	d := DiscussionDecision{Action: "accept_proposal", Speech: "行，就照这价钱修。"}
	finishDiscussionTest(t, db, w, d)
	finishDiscussionTest(t, db, w, d) // delivery retry must not confirm twice
	assertDiscussionResult(t, db, "agreed", 0)
	var status string
	var revision, coins, jobs int
	if err := db.QueryRow("SELECT status,revision FROM repair_proposals WHERE id='p'").Scan(&status, &revision); err != nil {
		t.Fatal(err)
	}
	if status != "confirmed" || revision != 3 {
		t.Fatalf("invalid confirmation %s/%d", status, revision)
	}
	if err := db.QueryRow("SELECT quantity FROM npc_inventory WHERE npc_id='merchant' AND item_id='coin'").Scan(&coins); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM repair_jobs").Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if coins != 20 || jobs != 0 {
		t.Fatal("agreement silently started repair")
	}
}

func TestDiscussionClarificationCounterofferAgreement(t *testing.T) {
	db := discussionDB(t)
	director := startDispute(t, db)
	if director.Input.Self != nil || len(director.Input.AvailableMethods) != 0 {
		t.Fatal("private data in director input")
	}
	plan := directorTestDecision(director, GoalDeadline)
	finishDiscussionTest(t, db, director, plan)
	w := claimDiscussionTest(t, db, DiscussionClarify)
	if w.Input.Request == nil || w.Input.Request.Question != plan.Question || w.Input.Request.Purpose != plan.Purpose || w.Input.Request.SourceEventID != director.SourceID {
		t.Fatalf("concrete request lost: %+v", w.Input.Request)
	}
	answer := DiscussionDecision{Action: "clarify", Speech: "中午用得上就成。", Topic: "duration", Reason: "上午有时间", Disclose: []string{"deadline"}, ReplyToEventID: w.Input.Request.EventID}
	finishDiscussionTest(t, db, w, answer)
	director2 := claimDiscussionTest(t, db, DiscussionDirector)
	if director2.Input.InformationVersion == director.Input.InformationVersion || director2.Input.DisputeEventID != director.Input.DisputeEventID || len(director2.Input.PreviousRequests) != 1 {
		t.Fatal("new condition or original dispute lost")
	}
	finishDiscussionTest(t, db, director2, directorTestDecision(director2, GoalRevisedTerms))
	counter := claimDiscussionTest(t, db, DiscussionCounter)
	if counter.Input.Self.RepairNeed != nil {
		t.Fatal("payer need leaked to worker")
	}
	newOffer := DiscussionDecision{Action: "counteroffer", Speech: "整修旧件，四枚钱币，两个钟头。", ReplyToEventID: counter.Input.Request.EventID,
		Terms: &DiscussionTerms{MethodID: repair.MethodReuseParts, MethodRevision: 1, NeedRevision: 1, PriceCoins: 4, MaterialCount: 2, DurationMinutes: 120}}
	finishDiscussionTest(t, db, counter, newOffer)
	finishDiscussionTest(t, db, counter, newOffer)
	review := claimDiscussionTest(t, db, DiscussionReview)
	if review.Input.Proposal.ID == "p" || review.Input.Proposal.PayerConfirmed || !review.Input.Proposal.WorkerConfirmed {
		t.Fatal("new quote inherited consent")
	}
	var previous string
	if err := db.QueryRow("SELECT status FROM repair_proposals WHERE id='p'").Scan(&previous); err != nil || previous != "cancelled" {
		t.Fatalf("old quote: %s %v", previous, err)
	}
	finishDiscussionTest(t, db, review, DiscussionDecision{Action: "accept_proposal", Speech: "好，就这么修。"})
	assertDiscussionResult(t, db, "agreed", 2)
	var attempts int
	if err := db.QueryRow("SELECT SUM(attempts) FROM negotiation_events WHERE negotiation_id='n'").Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if attempts != 6 {
		t.Fatalf("unexpected calls: %d", attempts)
	}
}

func TestDirectorRejectsMissingOrPrivateEvidenceAndWrongReplies(t *testing.T) {
	db := discussionDB(t)
	w := startDispute(t, db)
	valid := directorTestDecision(w, GoalDeadline)
	for _, mutate := range []func(*DiscussionDecision){
		func(d *DiscussionDecision) { d.Question = "" },
		func(d *DiscussionDecision) { d.SourceEventID = "another-session" },
		func(d *DiscussionDecision) { d.EvidenceEventIDs = []string{w.SourceID, "private-plan"} },
		func(d *DiscussionDecision) { d.EvidenceEventIDs = []string{w.SourceID, w.SourceID} },
		func(d *DiscussionDecision) { d.Goal = GoalPayment },
		func(d *DiscussionDecision) { d.Target = "player" },
	} {
		bad := valid
		mutate(&bad)
		if err := FinishDiscussion(context.Background(), db, w, bad); !errors.Is(err, ErrDiscussionInput) {
			t.Fatalf("invalid plan accepted: %+v %v", bad, err)
		}
	}
	finishDiscussionTest(t, db, w, valid)
	answer := claimDiscussionTest(t, db, DiscussionClarify)
	if err := FinishDiscussion(context.Background(), db, answer, DiscussionDecision{Action: "clarify", Speech: "中午。", Topic: "duration", Reason: "用车时间", ReplyToEventID: "wrong-request"}); !errors.Is(err, ErrDiscussionInput) {
		t.Fatalf("wrong answer reference: %v", err)
	}
}

func TestDiscussionStopsWithoutNewRelevantConditions(t *testing.T) {
	db := discussionDB(t)
	w := startDispute(t, db)
	finishDiscussionTest(t, db, w, directorTestDecision(w, GoalDeadline))
	answer := claimDiscussionTest(t, db, DiscussionClarify)
	finishDiscussionTest(t, db, answer, DiscussionDecision{Action: "clarify", Speech: "总之工钱贵了。", Topic: "price", Reason: "还是太贵", Disclose: []string{"purpose"}, ReplyToEventID: answer.Input.Request.EventID})
	assertDiscussionResult(t, db, "blocked", 1)
	if _, err := ClaimDiscussion(context.Background(), db); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unexpected queued work: %v", err)
	}
}

func TestInformationVersionIgnoresParaphraseAndRepeatedClaims(t *testing.T) {
	p := repair.RepairProposal{ID: "p", Revision: 2, NeedRevision: 1, MethodRevision: 1}
	c := DisclosedCondition{OwnerID: "merchant", Field: "deadline", SourceID: "repair_need/cart/merchant", Revision: 1, Value: json.RawMessage(`{"kind":"none","needed_by":null}`)}
	history := []DiscussionLine{{EventID: "a", SourceKind: "npc", Conditions: []DisclosedCondition{c}}}
	before := discussionInformationVersion(p, history)
	history = append(history, DiscussionLine{EventID: "b", Seq: 100, Speech: "换一种说法", Conditions: []DisclosedCondition{c}}, DiscussionLine{EventID: "claim", SourceKind: "player", Speech: "他可以等明天"})
	if before != discussionInformationVersion(p, history) {
		t.Fatal("prose reset information version")
	}
	c.Revision = 2
	history = append(history, DiscussionLine{Conditions: []DisclosedCondition{c}})
	if before == discussionInformationVersion(p, history) {
		t.Fatal("new authoritative version ignored")
	}
}

func TestDiscussionRejectsChangedNeedDuringModelCall(t *testing.T) {
	db := discussionDB(t)
	w := startDispute(t, db)
	if _, err := db.Exec("UPDATE repair_needs SET revision=revision+1"); err != nil {
		t.Fatal(err)
	}
	if err := FinishDiscussion(context.Background(), db, w, directorTestDecision(w, GoalDeadline)); !errors.Is(err, ErrDiscussionState) {
		t.Fatalf("stale plan applied: %v", err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM negotiation_discussion_data WHERE kind='arrangement'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("stale question delivered")
	}
}

func TestDirectorPlanDedupUsesInformationAndPurpose(t *testing.T) {
	for _, sameVersion := range []bool{true, false} {
		t.Run(fmt.Sprintf("same_information_%t", sameVersion), func(t *testing.T) {
			db := discussionDB(t)
			w := startDispute(t, db)
			plan := directorTestDecision(w, GoalDeadline)
			oldPlan := plan
			oldPlan.Question = "你要哪时动身用车？" // same purpose, different wording
			version := w.Input.InformationVersion
			if !sameVersion {
				version = "older-information-snapshot"
			}
			tx, err := db.BeginTx(context.Background(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if err := insertDiscussionEventTx(context.Background(), tx, w.Negotiation, "earlier-plan", "town-director", "", "director_plan", w.SourceID, "", "done", "plan", "duration", false,
				discussionPayload{Decision: &oldPlan, InformationVersion: version, DisputeEventID: w.Input.DisputeEventID}); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			finishDiscussionTest(t, db, w, plan)
			if sameVersion {
				assertDiscussionResult(t, db, "blocked", 1)
			} else {
				claimDiscussionTest(t, db, DiscussionClarify)
			}
		})
	}
}

func TestDirectorCanEndAfterTightDeadlineInsteadOfForcingCounteroffer(t *testing.T) {
	db := discussionDB(t)
	if _, err := db.Exec("UPDATE repair_needs SET needed_by='1348-05-01T09:00:00Z',deadline_kind='hard'"); err != nil {
		t.Fatal(err)
	}
	w := startDispute(t, db)
	finishDiscussionTest(t, db, w, directorTestDecision(w, GoalDeadline))
	answer := claimDiscussionTest(t, db, DiscussionClarify)
	finishDiscussionTest(t, db, answer, DiscussionDecision{Action: "clarify", Speech: "九点必须用车。", Topic: "duration", Reason: "不能再晚", Disclose: []string{"deadline"}, ReplyToEventID: answer.Input.Request.EventID})
	next := claimDiscussionTest(t, db, DiscussionDirector)
	finishDiscussionTest(t, db, next, DiscussionDecision{Action: "end", Reason: "双方未找到可接受的余地", SourceEventID: next.SourceID, EvidenceEventIDs: []string{next.SourceID}})
	assertDiscussionResult(t, db, "blocked", 2)
	var proposals int
	if err := db.QueryRow("SELECT COUNT(*) FROM repair_proposals").Scan(&proposals); err != nil {
		t.Fatal(err)
	}
	if proposals != 1 {
		t.Fatal("forced a counteroffer")
	}
}

func TestDiscussionBudgetStopsBeforeAnotherModelCall(t *testing.T) {
	for _, budget := range []string{"director", "total"} {
		t.Run(budget, func(t *testing.T) {
			db := discussionDB(t)
			review := claimDiscussionTest(t, db, DiscussionReview)
			finishDiscussionTest(t, db, review, DiscussionDecision{Action: "request_change", Speech: "贵了。", Topic: "price", Reason: "希望少花钱"})
			var err error
			if budget == "director" {
				_, err = db.Exec("UPDATE negotiations SET director_calls=?", MaxDirectorCalls)
			} else {
				_, err = db.Exec("UPDATE negotiation_events SET attempts=? WHERE id=?", MaxDiscussionCalls, review.EventID)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ClaimDiscussion(context.Background(), db); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("budget did not stop claim: %v", err)
			}
			var status string
			if err := db.QueryRow("SELECT status FROM negotiations WHERE id='n'").Scan(&status); err != nil {
				t.Fatal(err)
			}
			if status != "blocked" {
				t.Fatalf("budget status=%s", status)
			}
		})
	}
}
