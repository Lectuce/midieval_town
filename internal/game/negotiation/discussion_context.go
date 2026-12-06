package negotiation

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"cybertown/internal/game/repair"
)

// Request identity is bound by GameService, never chosen by the model.
type DiscussionRequest struct {
	RequestedBy        string `json:"requested_by,omitempty"`
	Kind               string `json:"kind"`
	Goal               string `json:"goal"`
	InformationVersion string `json:"information_version"`
	DisputeEventID     string `json:"dispute_event_id"`
	EventID            string `json:"event_id"`
	SourceEventID      string `json:"source_event_id"`
	Target             string `json:"target"`
	Question           string `json:"question"`
	Purpose            string `json:"purpose"`
}

// Only selected, authoritative values are published. Free-form speech remains a claim.
type DisclosedCondition struct {
	OwnerID  string          `json:"owner_id"`
	Field    string          `json:"field"`
	Value    json.RawMessage `json:"value"`
	SourceID string          `json:"source_id"`
	Revision int64           `json:"revision"`
}

func resolveDisclosures(input DiscussionInput, fields []string) ([]DisclosedCondition, error) {
	if len(fields) > 8 {
		return nil, ErrDiscussionInput
	}
	result := make([]DisclosedCondition, 0, len(fields))
	seen := map[string]bool{}
	for _, field := range fields {
		if seen[field] {
			return nil, ErrDiscussionInput
		}
		seen[field] = true
		c := DisclosedCondition{OwnerID: input.ActorID, Field: field}
		var value any
		switch input.ActorID {
		case "merchant":
			if input.Self == nil || input.Self.RepairNeed == nil {
				return nil, ErrDiscussionInput
			}
			n := input.Self.RepairNeed
			c.SourceID = "repair_need/" + n.CartID + "/" + n.PayerNPCID
			c.Revision = n.Revision
			switch field {
			case "purpose":
				value = n.Purpose
			case "deadline":
				value = struct {
					Kind     string `json:"kind"`
					NeededBy any    `json:"needed_by"`
				}{n.DeadlineKind, n.NeededBy}
			case "preferred_price_coins":
				value = n.PreferredPriceCoins
			case "max_price_coins":
				value = n.MaxPriceCoins
			case "priority":
				value = n.Priority
			default:
				return nil, ErrDiscussionInput
			}
		case "blacksmith":
			if !strings.HasPrefix(field, "method:") {
				return nil, ErrDiscussionInput
			}
			id := strings.TrimPrefix(field, "method:")
			var selected *repair.RepairMethod
			for i := range input.AvailableMethods {
				if input.AvailableMethods[i].ID == id {
					selected = &input.AvailableMethods[i]
					break
				}
			}
			if selected == nil {
				return nil, ErrDiscussionInput
			}
			c.SourceID, c.Revision = "repair_method/"+id, selected.Revision
			// A disclosed method is an option, not a quotation or inventory reservation.
			value = *selected
		default:
			return nil, ErrDiscussionInput
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		c.Value = raw
		result = append(result, c)
	}
	return result, nil
}

func loadDiscussionRequestTx(ctx context.Context, tx *sql.Tx, n Negotiation, source, actor string) (*DiscussionRequest, error) {
	var raw, recipient string
	err := tx.QueryRowContext(ctx, `
		SELECT d.payload_json, COALESCE(e.recipient_id, '')
		FROM negotiation_events e JOIN negotiation_discussion_data d
		ON d.world_id=e.world_id AND d.event_id=e.id
		WHERE e.world_id=? AND e.negotiation_id=? AND e.id=?
		  AND e.status='done' AND d.public=1
	`, n.WorldID, n.ID, source).Scan(&raw, &recipient)
	if err != nil {
		return nil, err
	}
	var payload discussionPayload
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return nil, err
	}
	if payload.OfferedRequest != nil {
		payload.Request = payload.OfferedRequest
	}
	if payload.Request != nil {
		if payload.Request.EventID != source || payload.Request.Target != actor || recipient != actor {
			return nil, ErrDiscussionState
		}
	}
	return payload.Request, nil
}
