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
