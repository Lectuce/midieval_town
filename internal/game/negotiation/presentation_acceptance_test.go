package negotiation

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cybertown/internal/game/repair"
	"cybertown/internal/game/transport"
)

// Optional UI snapshots are produced by real domain operations in a temporary
// database. Model decisions are scripted: this is not a live-model evaluation.
func TestPresentationAcceptanceSnapshots(t *testing.T) {
	ctx := context.Background()
	db := discussionDB(t)
	var snapshots []map[string]any
	capture := func(label string) {
		view, err := GetMeetingView(ctx, db, "w", "player", "n")
		if err != nil {
			t.Fatal(err)
		}
		snapshots = append(snapshots, map[string]any{"label": label, "negotiation": view})
	}
	capture("discussing")
	w := startDispute(t, db)
	finishDiscussionTest(t, db, w, directorTestDecision(w, GoalDeadline))
	capture("question")
	w = claimDiscussionTest(t, db, DiscussionClarify)
	finishDiscussionTest(t, db, w, DiscussionDecision{Action: "clarify", Speech: "中午之前能用车就行。", Topic: "duration", Reason: "上午有时间", Disclose: []string{"deadline"}, ReplyToEventID: w.Input.Request.EventID})
	capture("answer")
	w = claimDiscussionTest(t, db, DiscussionDirector)
	finishDiscussionTest(t, db, w, directorTestDecision(w, GoalRevisedTerms))
	w = claimDiscussionTest(t, db, DiscussionCounter)
	finishDiscussionTest(t, db, w, DiscussionDecision{Action: "counteroffer", Speech: "整修旧件，四枚钱币，两个钟头。", ReplyToEventID: w.Input.Request.EventID,
		Terms: &DiscussionTerms{MethodID: repair.MethodReuseParts, MethodRevision: 1, NeedRevision: 1, PriceCoins: 4, MaterialCount: 2, DurationMinutes: 120}})
	capture("counteroffer")
	w = claimDiscussionTest(t, db, DiscussionReview)
	finishDiscussionTest(t, db, w, DiscussionDecision{Action: "accept_proposal", Speech: "好，就这么修。"})
	capture("pending")
	if _, err := ProcessRepairExecution(ctx, db, "w", "n"); err != nil {
		t.Fatal(err)
	}
	capture("repairing")

	fdb := autonomousDB(t)
	fw := claimDiscussionTest(t, fdb, DiscussionReview)
	finishDiscussionTest(t, fdb, fw, DiscussionDecision{Action: "withdraw", Speech: "暂时不修车，我先把矿运回来。"})
	for _, step := range []struct{ phase, action, candidate string }{
		{"director", "contact", "porter"},
		{"carrier", "accept", ""},
		{"payer", "accept", ""},
	} {
		w2, err := transport.ClaimFollowup(ctx, fdb)
		if err != nil {
			t.Fatal(err)
		}
		if w2.State.Phase != step.phase {
			t.Fatalf("phase=%s want=%s", w2.State.Phase, step.phase)
		}
		if err := transport.FinishFollowup(ctx, fdb, w2, transport.FollowupDecision{Action: step.action, Candidate: step.candidate, Speech: "按当前公示条件办理。"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	fview, err := GetMeetingView(ctx, fdb, "w", "player", "n")
	if err != nil {
		t.Fatal(err)
	}
	snapshots = append(snapshots, map[string]any{"label": "followup", "negotiation": fview})

	raw, err := json.MarshalIndent(snapshots, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "max_price_coins") || strings.Contains(string(raw), "evidence_event_ids") || strings.Contains(string(raw), "information_version") {
		t.Fatal("private model input/plan leaked into public snapshots")
	}
	if dir := os.Getenv("CYBERTOWN_ACCEPTANCE_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "negotiation.json"), raw, 0644); err != nil {
			t.Fatal(err)
		}
	}
}
