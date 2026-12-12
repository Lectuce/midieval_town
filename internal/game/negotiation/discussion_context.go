package negotiation

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"cybertown/internal/game/repair"
	"cybertown/internal/game/transport"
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
			case "deadline", "transport_deadline":
				if field == "transport_deadline" && (n.DeadlineKind != repair.DeadlineHard || n.NeededBy == nil) {
					return nil, ErrDiscussionInput
				}
				value = struct {
					Kind     string `json:"kind"`
					NeededBy any    `json:"needed_by"`
				}{n.DeadlineKind, n.NeededBy}
			case "preferred_price_coins":
				value = n.PreferredPriceCoins
			case "max_price_coins", "transport_max_price_coins":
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

// Aggregate only published merchant facts from the same authoritative need version.
func disclosedLimits(history []DiscussionLine, source string, revision int64, prefix string) transport.PublicLimits {
	var limits transport.PublicLimits
	for _, line := range history {
		if line.Actor != "merchant" || line.SourceKind != "npc" {
			continue
		}
		for _, c := range line.Conditions {
			if c.OwnerID != "merchant" || c.SourceID != source || c.Revision != revision || revision < 1 {
				continue
			}
			switch c.Field {
			case prefix + "max_price_coins":
				var price *int64
				if json.Unmarshal(c.Value, &price) == nil && price != nil && *price >= 0 {
					limits.MaxPrice = price
				}
			case prefix + "deadline":
				var d struct {
					Kind     string
					NeededBy *time.Time `json:"needed_by"`
				}
				if json.Unmarshal(c.Value, &d) == nil {
					limits.Deadline = nil
					if d.Kind == repair.DeadlineHard {
						limits.Deadline = d.NeededBy
					}
				}
			}
		}
	}
	return limits
}

type CounterOption struct {
	Method string  `json:"method_id"`
	Prices []int64 `json:"prices"`
}

// The catalog contains small, bounded integer price ranges. An empty list
// explicitly signals that no different offer fits the known constraints.
func (in DiscussionInput) CounterOptions() []CounterOption {
	options := []CounterOption{}
	if in.Kind != DiscussionCounter || in.ActorID != "blacksmith" || in.Self == nil {
		return options
	}
	p := in.Proposal
	limits := disclosedLimits(in.History, "repair_need/"+p.CartID+"/"+p.PayerNPCID, p.NeedRevision, "")
	now, err := time.Parse(time.RFC3339Nano, in.GameTime)
	for _, m := range in.AvailableMethods {
		if m.WorkerNPCID != in.ActorID || m.MaterialCount > in.Self.Materials {
			continue
		}
		if limits.Deadline != nil && err == nil && now.Add(time.Duration(m.DurationMinutes)*time.Minute).After(*limits.Deadline) {
			continue
		}
		maxPrice := m.MaxPriceCoins
		if limits.MaxPrice != nil && *limits.MaxPrice < maxPrice {
			maxPrice = *limits.MaxPrice
		}
		option := CounterOption{Method: m.ID}
		for price := m.MinPriceCoins; price <= maxPrice; price++ {
			if m.ID == p.MethodID && m.Revision == p.MethodRevision && price == p.PriceCoins && m.DurationMinutes == p.DurationMinutes && m.MaterialCount == p.MaterialCount {
				continue
			}
			option.Prices = append(option.Prices, price)
		}
		if len(option.Prices) != 0 {
			options = append(options, option)
		}
	}
	return options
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
