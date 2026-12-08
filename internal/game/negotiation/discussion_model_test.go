package negotiation

import (
	"testing"

	"cybertown/internal/game/repair"
)

func TestCounterofferMustUseLegalRepairMethod(t *testing.T) {
	input := DiscussionInput{
		Kind:    DiscussionCounter,
		ActorID: "blacksmith",
		Proposal: repair.RepairProposal{
			NeedRevision: 1,
		},
	}
	valid := DiscussionDecision{
		Action: "counteroffer",
		Speech: "少用一份新料，我得多花些工夫修整旧件。",
		Terms: &DiscussionTerms{
			MethodID: repair.MethodReuseParts, MethodRevision: 1,
			NeedRevision: 1, PriceCoins: 4,
			MaterialCount: 2, DurationMinutes: 120,
		},
	}
	if err := ValidateDiscussionDecision(input, valid); err != nil {
		t.Fatalf("legal counteroffer rejected: %v", err)
	}

	invalid := valid
	copyTerms := *valid.Terms
	invalid.Terms = &copyTerms
	invalid.Terms.DurationMinutes = 20
	if err := ValidateDiscussionDecision(input, invalid); err == nil {
		t.Fatal("invented repair duration was accepted")
	}
}

func TestScenarioPolicyAndCompactHistoryPreserveAnchors(t *testing.T) {
	history := []DiscussionLine{
		{EventID: "ev-1", Seq: 1, SourceKind: "npc", Actor: "merchant", Action: "request_change", Speech: "老分歧"},
		{EventID: "ev-2", Seq: 2, SourceKind: "npc", Actor: "blacksmith", Action: "clarify", Speech: "中间闲聊1"},
		{EventID: "ev-3", Seq: 3, SourceKind: "npc", Actor: "merchant", Action: "clarify", Speech: "公开条件", Conditions: []DisclosedCondition{{OwnerID: "merchant", Field: "deadline"}}},
		{EventID: "ev-4", Seq: 4, SourceKind: "npc", Actor: "blacksmith", Action: "clarify", Speech: "中间闲聊2"},
		{EventID: "ev-5", Seq: 5, SourceKind: "npc", Actor: "merchant", Action: "clarify", Speech: "近期发言1"},
		{EventID: "ev-6", Seq: 6, SourceKind: "npc", Actor: "blacksmith", Action: "clarify", Speech: "近期发言2"},
		{EventID: "ev-7", Seq: 7, SourceKind: "npc", Actor: "merchant", Action: "clarify", Speech: "近期发言3"},
		{EventID: "ev-8", Seq: 8, SourceKind: "npc", Actor: "blacksmith", Action: "clarify", Speech: "触发发言"},
	}
	compact := CompactDiscussionHistory(history, "ev-8", "ev-1", 4)
	if len(compact) != 6 {
		t.Fatalf("expected 4 recent lines + dispute ev-1 + condition ev-3, got %d", len(compact))
	}
	if compact[0].EventID != "ev-1" || compact[1].EventID != "ev-3" || compact[2].EventID != "ev-5" || compact[5].EventID != "ev-8" {
		t.Fatalf("unexpected compacted history order: %+v", compact)
	}

	customInput := DiscussionInput{
		Kind:               DiscussionDirector,
		SourceEventID:      "ev-8",
		DisputeEventID:     "ev-1",
		InformationVersion: "v1",
		History:            history,
		Policy: &ScenarioPolicy{
			SceneTitle:    "东门运矿协调",
			Participants:  map[string]string{"merchant": "马丁", "porter": "奥托"},
			WorkerID:      "porter",
			AllowedTopics: []string{"capacity", "price"},
		},
	}
	decision := DiscussionDecision{
		Action:           "ask_clarification",
		Topic:            "capacity",
		Reason:           "需要确认搬运工单趟运力",
		Target:           "porter",
		SourceEventID:    "ev-8",
		EvidenceEventIDs: []string{"ev-8"},
		Goal:             "repair_options",
		Question:         "奥托，你一趟最多能推多少铁矿？",
		Purpose:          "确定分批运矿次数",
	}
	if err := ValidateDiscussionDecision(customInput, decision); err != nil {
		t.Fatalf("custom ScenarioPolicy decision rejected: %v", err)
	}
	decision.Target = "blacksmith"
	if err := ValidateDiscussionDecision(customInput, decision); err == nil {
		t.Fatal("expected target outside custom policy participants to be rejected")
	}
}
