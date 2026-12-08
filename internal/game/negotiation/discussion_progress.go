package negotiation

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"cybertown/internal/game/repair"
)

// Stable purposes prevent rephrasing a question from bypassing deduplication.
const (
	GoalDeadline      = "deadline"
	GoalPayment       = "payment"
	GoalRepairOptions = "repair_options"
	GoalRevisedTerms  = "revised_terms"
	GoalDirectTerms   = "direct_terms"
)

func discussionGoalOK(input DiscussionInput, d DiscussionDecision) bool {
	workerID := discussionWorkerID(input)
	if d.Action == "request_counteroffer" {
		return d.Goal == GoalRevisedTerms && d.Target == workerID
	}
	switch d.Goal {
	case GoalDeadline:
		return d.Target == "merchant" && d.Topic == "duration"
	case GoalPayment:
		return d.Target == "merchant" && d.Topic == "price"
	case GoalRepairOptions:
		return d.Target == workerID
	}
	if input.Policy != nil && len(input.Policy.GoalDescriptions) > 0 {
		if _, ok := input.Policy.GoalDescriptions[d.Goal]; ok {
			return discussionTargetOK(input, d.Target)
		}
	}
	return false
}

func validateDirectorReferences(input DiscussionInput, d DiscussionDecision) error {
	if d.ReplyToEventID != "" || input.SourceEventID == "" || d.SourceEventID != input.SourceEventID ||
		input.DisputeEventID == "" || input.InformationVersion == "" ||
		len(d.EvidenceEventIDs) == 0 || len(d.EvidenceEventIDs) > 8 {
		return ErrDiscussionInput
	}
	public := make(map[string]DiscussionLine)
	for _, line := range input.History {
		public[line.EventID] = line
	}
	// References must come from the delivered, public history of this session.
	if line, ok := public[input.DisputeEventID]; !ok || line.Action != "request_change" || line.SourceKind != "npc" {
		return ErrDiscussionInput
	}
	source, ok := public[input.SourceEventID]
	if !ok || source.SourceKind != "npc" || (source.Action != "request_change" && source.Action != "clarify") {
		return ErrDiscussionInput
	}
	seen := make(map[string]bool)
	for _, id := range d.EvidenceEventIDs {
		if _, ok := public[id]; !ok || seen[id] {
			return ErrDiscussionInput
		}
		seen[id] = true
	}
	if !seen[input.SourceEventID] {
		return ErrDiscussionInput
	}
	return nil
}

func publicConditions(history []DiscussionLine) map[string]DisclosedCondition {
	conditions := make(map[string]DisclosedCondition)
	for _, line := range history {
		for _, c := range line.Conditions {
			key := c.OwnerID + "/" + c.Field
			if old, ok := conditions[key]; !ok || c.Revision >= old.Revision {
				conditions[key] = c
			}
		}
	}
	return conditions
}

// No event sequence, prose, wall clock or private values: repeating a claim or
// publishing the same condition again does not create new information.
func discussionInformationVersion(p repair.RepairProposal, history []DiscussionLine) string {
	raw, _ := json.Marshal(struct {
		Proposal   repair.RepairProposal
		Conditions map[string]DisclosedCondition
	}{p, publicConditions(history)})
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func latestDispute(history []DiscussionLine) string {
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Action == "request_change" && history[i].SourceKind == "npc" {
			return history[i].EventID
		}
	}
	return ""
}

func previousDiscussionRequestsTx(ctx context.Context, tx *sql.Tx, n Negotiation) ([]DiscussionRequest, error) {
	rows, err := tx.QueryContext(ctx, `SELECT d.payload_json FROM negotiation_events e
		JOIN negotiation_discussion_data d ON d.world_id=e.world_id AND d.event_id=e.id
		WHERE e.world_id=? AND e.negotiation_id=? AND e.status='done'
		AND d.public=1 AND d.kind IN ('arrangement', 'speech') ORDER BY e.seq`, n.WorldID, n.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var requests []DiscussionRequest
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var payload discussionPayload
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			return nil, err
		}
		if payload.OfferedRequest != nil {
			requests = append(requests, *payload.OfferedRequest)
		} else if payload.Request != nil && payload.Decision == nil {
			requests = append(requests, *payload.Request)
		}
	}
	return requests, rows.Err()
}

// Only a new condition relevant to the request counts as clarification progress.
// Declining to disclose or merely rephrasing is a valid response, but ends this attempt.
func clarificationProgress(input DiscussionInput, conditions []DisclosedCondition) bool {
	if input.Request == nil {
		return false
	}
	known := publicConditions(input.History)
	for _, c := range conditions {
		relevant := false
		switch input.Request.Goal {
		case GoalDeadline:
			relevant = c.Field == "deadline"
		case GoalPayment:
			relevant = c.Field == "preferred_price_coins" || c.Field == "max_price_coins" || c.Field == "priority"
		case GoalRepairOptions, GoalRevisedTerms:
			relevant = strings.HasPrefix(c.Field, "method:")
		}
		old, exists := known[c.OwnerID+"/"+c.Field]
		if relevant && (!exists || old.Revision != c.Revision || string(old.Value) != string(c.Value)) {
			return true
		}
	}
	return false
}

func queueDirectorOrStopTx(ctx context.Context, tx *sql.Tx, n Negotiation, w DiscussionWork, source, topic string) error {
	if n.DirectorCalls >= MaxDirectorCalls || w.Input.RemainingCalls <= 0 {
		return endDiscussionTx(ctx, tx, n, "blocked", "这次商量的次数已用完，双方还没有谈妥。")
	}
	return queueDiscussionTx(ctx, tx, n, source, "", DiscussionDirector, topic)
}
