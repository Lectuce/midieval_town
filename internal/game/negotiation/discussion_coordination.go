package negotiation

import (
	"context"
	"database/sql"
	"sort"
)

// All of this context is derived from delivered public events. Neither the
// payer's private need nor the worker's undisclosed catalog is inspected here.
type CoordinationQuestion struct {
	Goal    string   `json:"goal"`
	Target  string   `json:"target"`
	Missing []string `json:"missing"`
}

type CoordinationAttempt struct {
	RequestEventID  string `json:"request_event_id"`
	ResponseEventID string `json:"response_event_id,omitempty"`
	Action          string `json:"action,omitempty"`
}

type DiscussionCoordination struct {
	Trigger                            string                 `json:"trigger"`
	KnownConditions                    []DisclosedCondition   `json:"known_conditions"`
	OpenQuestions                      []CoordinationQuestion `json:"open_questions"`
	DirectAttempts                     []CoordinationAttempt  `json:"direct_attempts"`
	CounterofferRequiresNewInformation bool                   `json:"counteroffer_requires_new_information"`
}

func buildDiscussionCoordination(input DiscussionInput) *DiscussionCoordination {
	c := &DiscussionCoordination{Trigger: "unresolved_dispute",
		KnownConditions: []DisclosedCondition{}, OpenQuestions: []CoordinationQuestion{}, DirectAttempts: []CoordinationAttempt{}}
	known := publicConditions(input.History)
	keys := make([]string, 0, len(known))
	for key := range known {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		c.KnownConditions = append(c.KnownConditions, known[key])
	}
	for _, q := range []CoordinationQuestion{
		{Goal: GoalDeadline, Target: "merchant", Missing: []string{"deadline"}},
		{Goal: GoalPayment, Target: "merchant", Missing: []string{"preferred_price_coins", "max_price_coins", "priority"}},
	} {
		missing := []string{}
		for _, field := range q.Missing {
			if _, ok := known[q.Target+"/"+field]; !ok {
				missing = append(missing, field)
			}
		}
		if len(missing) > 0 {
			q.Missing = missing
			c.OpenQuestions = append(c.OpenQuestions, q)
		}
	}
	// This means alternatives have not been disclosed, not that none exist.
	alternativeKnown := false
	for _, cond := range c.KnownConditions {
		if cond.OwnerID == "blacksmith" && len(cond.Field) > len("method:") && cond.Field[:len("method:")] == "method:" && cond.Field != "method:"+input.Proposal.MethodID {
			alternativeKnown = true
		}
	}
	if !alternativeKnown {
		c.OpenQuestions = append(c.OpenQuestions, CoordinationQuestion{Goal: GoalRepairOptions, Target: "blacksmith", Missing: []string{"alternative_repair_options"}})
	}
	for _, r := range input.PreviousRequests {
		if r.Goal == GoalDirectTerms {
			a := CoordinationAttempt{RequestEventID: r.EventID}
			for _, line := range input.History {
				if line.ReplyToEventID == r.EventID && line.SourceKind == "npc" && line.Actor == r.Target {
					a.ResponseEventID, a.Action = line.EventID, line.Action
					c.Trigger = "direct_bargain_stalled"
				}
			}
			c.DirectAttempts = append(c.DirectAttempts, a)
		}
		if (r.Goal == GoalDirectTerms || r.Goal == GoalRevisedTerms) && r.InformationVersion == input.InformationVersion {
			c.CounterofferRequiresNewInformation = true
		}
	}
	for _, line := range input.History {
		if line.EventID == input.SourceEventID && line.Action == "clarify" && len(line.Conditions) > 0 {
			c.Trigger = "new_public_conditions"
		}
	}
	return c
}

func validateCoordinationProgress(input DiscussionInput, d DiscussionDecision) error {
	if d.Action == "request_counteroffer" && buildDiscussionCoordination(input).CounterofferRequiresNewInformation {
		return invalidDiscussion("counteroffer_without_new_conditions")
	}
	return nil
}

// An explicit price preference already names both the issue and the responder.
// Route the actual NPC utterance once per proposal; do not generate a paraphrase
// with the director or infer the worker's willingness from their legal range.
func directBargainRequestTx(ctx context.Context, tx *sql.Tx, n Negotiation, w DiscussionWork, d DiscussionDecision,
	conditions []DisclosedCondition, responseID, informationVersion string) (*DiscussionRequest, error) {
	if w.Input.ActorID != "merchant" || d.Action != "request_change" || d.Topic != "price" {
		return nil, nil
	}
	explicit := false
	for _, c := range conditions {
		if c.OwnerID == "merchant" && c.Field == "preferred_price_coins" {
			explicit = true
		}
	}
	if !explicit {
		return nil, nil
	}
	var tried bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM negotiation_events e JOIN negotiation_discussion_data d ON d.world_id=e.world_id AND d.event_id=e.id
		WHERE e.world_id=? AND e.negotiation_id=? AND e.proposal_id=?
		AND json_extract(d.payload_json, '$.offered_request.goal')=?)`, n.WorldID, n.ID, w.Input.Proposal.ID, GoalDirectTerms).Scan(&tried)
	if err != nil || tried {
		return nil, err
	}
	return &DiscussionRequest{Kind: DiscussionCounter, Goal: GoalDirectTerms, Target: "blacksmith",
		EventID: responseID, SourceEventID: responseID, DisputeEventID: responseID,
		InformationVersion: informationVersion, Question: d.Speech,
		Purpose: "直接回应马丁提出的价格偏好；自主决定新报价、说明限制或退出，不代表已经同意。"}, nil
}
