package negotiation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"cybertown/internal/game/repair"
)

func TestExplicitBargainSkipsDirectorAndUsesOriginalUtterance(t *testing.T) {
	db := discussionDB(t)
	review := claimDiscussionTest(t, db, DiscussionReview)
	d := DiscussionDecision{Action: "request_change", Speech: "4枚可以吗？", Topic: "price", Reason: "希望少花钱", Disclose: []string{"preferred_price_coins"}}
	finishDiscussionTest(t, db, review, d)
	finishDiscussionTest(t, db, review, d)
	w := claimDiscussionTest(t, db, DiscussionCounter)
	if w.Input.Request.Goal != GoalDirectTerms || w.Input.Request.Question != d.Speech || w.Negotiation.DirectorCalls != 0 {
		t.Fatalf("simple bargain used a director or paraphrase: %+v", w)
	}
	if w.Input.Self.RepairNeed != nil {
		t.Fatal("private payer need leaked")
	}
	view, err := GetMeetingView(context.Background(), db, "w", "player", "n")
	if err != nil || len(view.Messages) != 2 {
		t.Fatalf("extra relay message: %+v %v", view, err)
	}
	finishDiscussionTest(t, db, w, DiscussionDecision{Action: "counteroffer", Speech: "你同意的话，4枚就能修。", ReplyToEventID: w.Input.Request.EventID,
		Terms: &DiscussionTerms{MethodID: repair.MethodReplaceParts, MethodRevision: 1, NeedRevision: 1, PriceCoins: 4, MaterialCount: 3, DurationMinutes: 60}})
	accept := claimDiscussionTest(t, db, DiscussionReview)
	finishDiscussionTest(t, db, accept, DiscussionDecision{Action: "accept_proposal", Speech: "同意。"})
	assertDiscussionResult(t, db, "agreed", 0)
	if _, err := ProcessRepairExecution(context.Background(), db, "w", "n"); err != nil {
		t.Fatal(err)
	}
	checkRepairResources(t, db, 16, 0, 1)
}

func TestDirectBargainStallInvokesDirectorWithoutRepeatedRelay(t *testing.T) {
	db := discussionDB(t)
	w := claimDiscussionTest(t, db, DiscussionReview)
	finishDiscussionTest(t, db, w, DiscussionDecision{Action: "request_change", Speech: "4枚可以吗？", Topic: "price", Reason: "费用偏好", Disclose: []string{"preferred_price_coins"}})
	counter := claimDiscussionTest(t, db, DiscussionCounter)
	finishDiscussionTest(t, db, counter, DiscussionDecision{Action: "clarify", Speech: "这份报价我暂时不改。", Topic: "price", Reason: "保持原报价", ReplyToEventID: counter.Input.Request.EventID})
	director := claimDiscussionTest(t, db, DiscussionDirector)
	c := director.Input.Coordination
	if c == nil || c.Trigger != "direct_bargain_stalled" || len(c.DirectAttempts) != 1 || c.DirectAttempts[0].Action != "clarify" || !c.CounterofferRequiresNewInformation {
		t.Fatalf("stall context missing: %+v", c)
	}
	if err := FinishDiscussion(context.Background(), db, director, directorTestDecision(director, GoalRevisedTerms)); !errors.Is(err, ErrDiscussionInput) {
		t.Fatalf("repeated relay accepted: %v", err)
	}
	raw, _ := json.Marshal(c)
	if strings.Contains(string(raw), "needed_by") || strings.Contains(string(raw), "repair_method/") {
		t.Fatal("undisclosed facts leaked", string(raw))
	}
	finishDiscussionTest(t, db, director, directorTestDecision(director, GoalDeadline))
	answer := claimDiscussionTest(t, db, DiscussionClarify)
	finishDiscussionTest(t, db, answer, DiscussionDecision{Action: "clarify", Speech: "中午需要车。", Topic: "duration", Reason: "说明用车时间", Disclose: []string{"deadline"}, ReplyToEventID: answer.Input.Request.EventID})
	next := claimDiscussionTest(t, db, DiscussionDirector)
	if next.Input.Coordination.CounterofferRequiresNewInformation {
		t.Fatal("new condition failed to unlock replanning")
	}
	finishDiscussionTest(t, db, next, directorTestDecision(next, GoalRevisedTerms))
}

// Paired world conditions, real public disclosures and execution. Plans are
// scripted here to verify capabilities; live paired cases evaluate the model.
func TestCoordinationDeadlineChangesFeasibleOutcome(t *testing.T) {
	for _, tight := range []bool{false, true} {
		name := "flexible"
		deadline := "1348-05-01T12:00:00Z"
		if tight {
			name, deadline = "tight", "1348-05-01T09:30:00Z"
		}
		t.Run(name, func(t *testing.T) {
			db := discussionDB(t)
			if _, err := db.Exec("UPDATE repair_needs SET preferred_price_coins=3,max_price_coins=3,deadline_kind='hard',needed_by=?", deadline); err != nil {
				t.Fatal(err)
			}
			w := claimDiscussionTest(t, db, DiscussionReview)
			finishDiscussionTest(t, db, w, DiscussionDecision{Action: "request_change", Speech: "这次最多付3枚。", Topic: "price", Reason: "委托预算上限", Disclose: []string{"preferred_price_coins", "max_price_coins"}})
			worker := claimDiscussionTest(t, db, DiscussionCounter)
			finishDiscussionTest(t, db, worker, DiscussionDecision{Action: "clarify", Speech: "更换部件至少4枚、60分钟；修整旧件可3枚，但需120分钟。你什么时候用车？", Topic: "duration", Reason: "低价修法需要更多时间",
				Disclose: []string{"method:replace_parts", "method:reuse_parts"}, ReplyToEventID: worker.Input.Request.EventID})
			director := claimDiscussionTest(t, db, DiscussionDirector)
			if director.Input.Self != nil || len(director.Input.AvailableMethods) != 0 || len(director.Input.Coordination.KnownConditions) != 4 {
				t.Fatal("coordination must use only disclosed facts")
			}
			finishDiscussionTest(t, db, director, directorTestDecision(director, GoalDeadline))
			answer := claimDiscussionTest(t, db, DiscussionClarify)
			finishDiscussionTest(t, db, answer, DiscussionDecision{Action: "clarify", Speech: deadline + "之前必须用车。", Topic: "duration", Reason: "真实用车期限", Disclose: []string{"deadline"}, ReplyToEventID: answer.Input.Request.EventID})
			next := claimDiscussionTest(t, db, DiscussionDirector)
			if next.Input.InformationVersion == director.Input.InformationVersion {
				t.Fatal("new deadline did not change information")
			}
			if tight {
				finishDiscussionTest(t, db, next, DiscussionDecision{Action: "end", Reason: "3枚的慢修赶不上09:30，快修超出预算。", SourceEventID: next.SourceID, EvidenceEventIDs: []string{next.SourceID, director.SourceID}})
				assertDiscussionResult(t, db, "blocked", 2)
				checkRepairResources(t, db, 20, 3, 0)
				return
			}
			finishDiscussionTest(t, db, next, directorTestDecision(next, GoalRevisedTerms))
			counter := claimDiscussionTest(t, db, DiscussionCounter)
			finishDiscussionTest(t, db, counter, DiscussionDecision{Action: "counteroffer", Speech: "你同意的话就修整旧件，3枚、120分钟。", ReplyToEventID: counter.Input.Request.EventID,
				Terms: &DiscussionTerms{MethodID: repair.MethodReuseParts, MethodRevision: 1, NeedRevision: 1, PriceCoins: 3, MaterialCount: 2, DurationMinutes: 120}})
			review := claimDiscussionTest(t, db, DiscussionReview)
			if review.Input.Proposal.PayerConfirmed {
				t.Fatal("new offer inherited old consent")
			}
			finishDiscussionTest(t, db, review, DiscussionDecision{Action: "accept_proposal", Speech: "同意。"})
			assertDiscussionResult(t, db, "agreed", 2)
			if _, err := ProcessRepairExecution(context.Background(), db, "w", "n"); err != nil {
				t.Fatal(err)
			}
			checkRepairResources(t, db, 17, 1, 1)
		})
	}
}
