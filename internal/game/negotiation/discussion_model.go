package negotiation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"cybertown/internal/game/repair"
)

var (
	ErrDiscussionState          = errors.New("会面、角色或报价状态已经变化")
	ErrDiscussionLegacyProposal = errors.New("旧报价缺少正式修法，需要重新出具")
	ErrDiscussionInput          = errors.New("协商输入不合法")
)

const (
	DiscussionReview   = "review"
	DiscussionClarify  = "clarify"
	DiscussionCounter  = "counter"
	DiscussionDirector = "director"

	MaxDiscussionReviews = 3
	MaxDiscussionCalls   = 8
	MaxDirectorCalls     = 2
)

type DiscussionTerms struct {
	MethodID        string `json:"method_id"`
	MethodRevision  int64  `json:"method_revision"`
	NeedRevision    int64  `json:"need_revision"`
	PriceCoins      int64  `json:"price_coins"`
	MaterialCount   int64  `json:"material_count"`
	DurationMinutes int64  `json:"duration_minutes"`
}

type DiscussionDecision struct {
	SourceEventID    string   `json:"source_event_id,omitempty"`
	EvidenceEventIDs []string `json:"evidence_event_ids,omitempty"`
	Goal             string   `json:"goal,omitempty"`
	ReplyToEventID   string   `json:"reply_to_event_id,omitempty"`
	Question         string   `json:"question,omitempty"`
	Purpose          string   `json:"purpose,omitempty"`
	Disclose         []string `json:"disclose,omitempty"`
	Action           string   `json:"action"`
	Speech           string   `json:"speech"`
	Topic            string   `json:"topic"`
	Reason           string   `json:"reason"`
	Target           string   `json:"target"`

	Terms *DiscussionTerms `json:"terms"`
}

type DiscussionSelf struct {
	RepairNeed *repair.RepairNeed `json:"repair_need,omitempty"`
	Name       string             `json:"name"`
	Persona    string             `json:"persona"`
	Background string             `json:"background"`

	Coins     int64 `json:"coins"`
	Materials int64 `json:"materials"`

	Revision         int64 `json:"-"`
	CoinsRevision    int64 `json:"-"`
	MaterialRevision int64 `json:"-"`
}

type DiscussionLine struct {
	EventID        string               `json:"event_id"`
	ReplyToEventID string               `json:"reply_to_event_id,omitempty"`
	SourceKind     string               `json:"source_kind"`
	Conditions     []DisclosedCondition `json:"conditions,omitempty"`
	Seq            int64                `json:"seq"`
	Actor          string               `json:"actor"`
	Speech         string               `json:"speech"`
	Action         string               `json:"action,omitempty"`
	Topic          string               `json:"topic,omitempty"`
	Reason         string               `json:"reason,omitempty"`
}

type ScenarioPolicy struct {
	SceneTitle       string            `json:"scene_title,omitempty"`
	Participants     map[string]string `json:"participants,omitempty"`
	WorkerID         string            `json:"worker_id,omitempty"`
	AllowedTopics    []string          `json:"allowed_topics,omitempty"`
	GoalDescriptions map[string]string `json:"goal_descriptions,omitempty"`
}

func DefaultRepairScenarioPolicy() ScenarioPolicy {
	return ScenarioPolicy{
		SceneTitle: "铁匠铺货车维修交涉",
		Participants: map[string]string{
			"merchant":   "马丁",
			"blacksmith": "罗兰",
		},
		WorkerID:      "blacksmith",
		AllowedTopics: []string{"price", "materials", "duration"},
		GoalDescriptions: map[string]string{
			"deadline":       "向付款方确认最晚用车或到货期限（topic=duration）",
			"payment":        "向付款方确认费用预算或付款偏好（topic=price）",
			"repair_options": "向维修方了解合法可行修法或工时材料取舍（topic=duration或materials）",
			"revised_terms":  "请求维修方根据已公开条件考虑另一份报价（仅在有新信息时使用）",
		},
	}
}

// CompactDiscussionHistory retains the recent sliding window plus any lines that
// anchor source/dispute events or carry disclosed conditions, preventing unbounded
// prompt growth over multi-round negotiations.
func CompactDiscussionHistory(history []DiscussionLine, sourceEventID, disputeEventID string, window int) []DiscussionLine {
	if window <= 0 {
		window = 4
	}
	if len(history) <= window {
		return history
	}
	cutoff := len(history) - window
	out := make([]DiscussionLine, 0, window+2)
	for i, line := range history {
		keep := i >= cutoff ||
			(line.EventID != "" && (line.EventID == sourceEventID || line.EventID == disputeEventID)) ||
			len(line.Conditions) > 0
		if keep {
			out = append(out, line)
		}
	}
	return out
}

func CompactPreviousRequests(reqs []DiscussionRequest, max int) []DiscussionRequest {
	if max <= 0 {
		max = 4
	}
	if len(reqs) <= max {
		return reqs
	}
	return reqs[len(reqs)-max:]
}

type DiscussionInput struct {
	Autonomous         bool                    `json:"autonomous"`
	Policy             *ScenarioPolicy         `json:"policy,omitempty"`
	SourceEventID      string                  `json:"source_event_id"`
	DisputeEventID     string                  `json:"dispute_event_id"`
	InformationVersion string                  `json:"information_version"`
	PreviousRequests   []DiscussionRequest     `json:"previous_requests,omitempty"`
	Coordination       *DiscussionCoordination `json:"coordination,omitempty"`
	Request            *DiscussionRequest      `json:"request,omitempty"`
	GameTime           string                  `json:"game_time"`
	Kind               string                  `json:"kind"`
	ActorID            string                  `json:"actor_id"`
	Topic              string                  `json:"topic"`

	Proposal         repair.RepairProposal `json:"proposal"`
	Self             *DiscussionSelf       `json:"self,omitempty"`
	History          []DiscussionLine      `json:"history"`
	AvailableMethods []repair.RepairMethod `json:"available_methods,omitempty"`

	AllowedActions         []string `json:"allowed_actions"`
	RemainingReviews       int      `json:"remaining_reviews"`
	RemainingCalls         int      `json:"remaining_calls"`
	RemainingDirectorCalls int      `json:"remaining_director_calls"`
}

type DiscussionWork struct {
	Negotiation Negotiation
	EventID     string
	SourceID    string
	Input       DiscussionInput
}

// 存在数据库中的结构化结果。
// Private 的内容不会从会面接口返回给玩家。
type discussionPayload struct {
	DialogueVersion    int                  `json:"dialogue_version,omitempty"`
	InformationVersion string               `json:"information_version,omitempty"`
	DisputeEventID     string               `json:"dispute_event_id,omitempty"`
	Request            *DiscussionRequest   `json:"request,omitempty"`
	OfferedRequest     *DiscussionRequest   `json:"offered_request,omitempty"`
	Conditions         []DisclosedCondition `json:"conditions,omitempty"`
	Decision           *DiscussionDecision  `json:"decision,omitempty"`
}

func InitDiscussion(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS negotiation_discussion_data (
			world_id TEXT NOT NULL,
			event_id TEXT NOT NULL,
			kind TEXT NOT NULL,
			topic TEXT NOT NULL DEFAULT '',
			payload_json TEXT NOT NULL DEFAULT '{}',
			public INTEGER NOT NULL DEFAULT 0 CHECK (public IN (0, 1)),

			PRIMARY KEY (world_id, event_id),
			FOREIGN KEY (world_id, event_id)
				REFERENCES negotiation_events(world_id, id)
		);
	`)
	return err
}

func AllowedDiscussionActions(kind, actorID string) []string {
	switch kind {
	case DiscussionReview:
		if actorID == "merchant" {
			return []string{"accept_proposal", "request_change", "withdraw"}
		}
	case DiscussionClarify:
		if actorID == "merchant" || actorID == "blacksmith" {
			return []string{"clarify", "withdraw"}
		}
	case DiscussionCounter:
		if actorID == "blacksmith" {
			return []string{"counteroffer", "clarify", "withdraw"}
		}
	case DiscussionDirector:
		return []string{"ask_clarification", "request_counteroffer", "end"}
	}
	return nil
}

func DecodeDiscussionDecision(text string) (DiscussionDecision, error) {
	var d DiscussionDecision
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&d); err != nil {
		return d, err
	}

	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return d, fmt.Errorf("unexpected content after JSON")
	}

	d.Speech = strings.TrimSpace(d.Speech)
	d.Reason = strings.TrimSpace(d.Reason)
	return d, nil
}

func discussionTextOK(text string) bool {
	return strings.TrimSpace(text) != "" &&
		utf8.ValidString(text) &&
		utf8.RuneCountInString(text) <= 256
}

func discussionTopicOK(input DiscussionInput, topic string) bool {
	if input.Policy != nil && len(input.Policy.AllowedTopics) > 0 {
		for _, allowed := range input.Policy.AllowedTopics {
			if topic == allowed {
				return true
			}
		}
		return false
	}
	return topic == "price" || topic == "materials" || topic == "duration"
}

func discussionTargetOK(input DiscussionInput, target string) bool {
	if input.Policy != nil && len(input.Policy.Participants) > 0 {
		_, ok := input.Policy.Participants[target]
		return ok
	}
	return target == "merchant" || target == "blacksmith"
}

func discussionWorkerID(input DiscussionInput) string {
	if input.Policy != nil && input.Policy.WorkerID != "" {
		return input.Policy.WorkerID
	}
	return "blacksmith"
}

func ValidateDiscussionDecision(
	input DiscussionInput,
	d DiscussionDecision,
) error {
	if input.Autonomous && d.Action == "ask_question" {
		return validateNPCQuestion(input, d)
	}
	allowed := input.Autonomous && input.Kind == DiscussionClarify && d.Action == "decline_disclosure"
	for _, action := range AllowedDiscussionActions(input.Kind, input.ActorID) {
		if d.Action == action {
			allowed = true
			break
		}
	}
	if !allowed {
		return invalidDiscussion("action_not_allowed")
	}

	if input.Kind == DiscussionDirector {
		if err := validateDirectorReferences(input, d); err != nil {
			return invalidDiscussion("invalid_director_references")
		}
		if len(d.Disclose) != 0 {
			return invalidDiscussion("director_disclosure_forbidden")
		}
		if d.Action != "end" && (!discussionTextOK(d.Question) || !discussionTextOK(d.Purpose)) {
			return invalidDiscussion("invalid_question_or_purpose")
		}
		if !discussionTextOK(d.Reason) {
			return invalidDiscussion("invalid_director_reason")
		}
		if d.Speech != "" {
			return invalidDiscussion("director_speech_forbidden")
		}
		if d.Terms != nil {
			return invalidDiscussion("director_terms_forbidden")
		}
		if d.Action == "end" {
			if d.Target != "" || d.Topic != "" || d.Question != "" || d.Purpose != "" || d.Goal != "" {
				return invalidDiscussion("end_has_interaction_fields")
			}
			return nil
		}
		if !discussionTopicOK(input, d.Topic) {
			return invalidDiscussion("invalid_topic")
		}
		if !discussionTargetOK(input, d.Target) {
			return invalidDiscussion("invalid_director_target")
		}
		if d.Action == "request_counteroffer" && d.Target != discussionWorkerID(input) {
			return invalidDiscussion("counteroffer_target_must_be_worker")
		}
		if !discussionGoalOK(input, d) {
			return invalidDiscussion("invalid_director_goal")
		}
		if err := validateCoordinationProgress(input, d); err != nil {
			return err
		}
		return nil
	}

	if !discussionTextOK(d.Speech) || d.Target != "" {
		return invalidDiscussion("invalid_npc_speech_or_target")
	}
	if d.Question != "" || d.Purpose != "" || d.Goal != "" || d.SourceEventID != "" || len(d.EvidenceEventIDs) != 0 {
		return invalidDiscussion("npc_director_fields_forbidden")
	}
	if input.Request != nil {
		if input.Request.EventID == "" || d.ReplyToEventID != input.Request.EventID || input.Request.Target != input.ActorID {
			return invalidDiscussion("reply_request_mismatch")
		}
	} else if d.ReplyToEventID != "" {
		return invalidDiscussion("unexpected_reply_event")
	}
	conditions, err := resolveDisclosures(input, d.Disclose)
	if err != nil {
		return invalidDiscussion("invalid_disclosure")
	}

	switch d.Action {
	case "request_change", "clarify", "decline_disclosure":
		if !discussionTopicOK(input, d.Topic) || !discussionTextOK(d.Reason) {
			return invalidDiscussion("invalid_npc_topic_or_reason")
		}
		if d.Action == "decline_disclosure" && len(d.Disclose) != 0 {
			return invalidDiscussion("decline_disclosure_cannot_disclose")
		}
		if input.Autonomous && input.Kind == DiscussionClarify && input.Request != nil && d.Action == "clarify" && !clarificationProgress(input, conditions) {
			return invalidDiscussion("clarify_requires_relevant_disclosure")
		}
	case "counteroffer":
		if d.Terms == nil ||
			d.Terms.NeedRevision != input.Proposal.NeedRevision ||
			repair.ValidateRepairMethodTerms(
				d.Terms.MethodID,
				d.Terms.MethodRevision,
				d.Terms.PriceCoins,
				d.Terms.MaterialCount,
				d.Terms.DurationMinutes,
			) != nil {
			return invalidDiscussion("invalid_repair_terms_or_revision")
		}
	case "accept_proposal", "withdraw":
		if d.Topic != "" || d.Reason != "" {
			return invalidDiscussion("unexpected_topic_or_reason")
		}
	}

	if d.Action != "counteroffer" && d.Terms != nil {
		return invalidDiscussion("terms_without_counteroffer")
	}
	return nil
}
