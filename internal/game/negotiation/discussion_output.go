package negotiation

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// Model output is not the persisted/executable decision. Correlation is bound
// to the claimed work by the server, never selected by the model.
type npcDiscussionOutput struct {
	Question string           `json:"question"`
	Purpose  string           `json:"purpose"`
	Goal     string           `json:"goal"`
	Action   string           `json:"action"`
	Speech   string           `json:"speech"`
	Topic    string           `json:"topic"`
	Reason   string           `json:"reason"`
	Disclose []string         `json:"disclose"`
	Terms    *DiscussionTerms `json:"terms"`

	// Legacy output compatibility. Target is still required to be empty;
	// ReplyToEventID is ignored and cannot redirect the response.
	Target         string `json:"target"`
	ReplyToEventID string `json:"reply_to_event_id"`
}

type directorDiscussionOutput struct {
	Action           string   `json:"action"`
	Topic            string   `json:"topic"`
	Reason           string   `json:"reason"`
	Target           string   `json:"target"`
	SourceEventID    string   `json:"source_event_id"`
	EvidenceEventIDs []string `json:"evidence_event_ids"`
	Goal             string   `json:"goal"`
	Question         string   `json:"question"`
	Purpose          string   `json:"purpose"`

	// Old prompts included these fields. Speech is unused presentation text:
	// only Question can be delivered. Terms must still be nil, never discarded.
	Speech string           `json:"speech"`
	Terms  *DiscussionTerms `json:"terms"`
}

type discussionValidationError struct{ code string }

func (e discussionValidationError) Error() string {
	return fmt.Sprintf("%s: %s", ErrDiscussionInput, e.code)
}
func (e discussionValidationError) Unwrap() error          { return ErrDiscussionInput }
func (e discussionValidationError) ValidationCode() string { return e.code }

func invalidDiscussion(code string) error { return discussionValidationError{code: code} }

func decodeDiscussionOutput(text string, out any) error {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		// Do not include arbitrary model text in diagnostic codes/logs.
		return invalidDiscussion("invalid_json_or_fields")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return invalidDiscussion("trailing_json_content")
	}
	return nil
}

// DecodeDiscussionModelOutput is shared by production agents and evaluation.
// FinishDiscussion still validates the resulting decision and current world
// state independently; this adapter grants no new actions or permissions.
func DecodeDiscussionModelOutput(input DiscussionInput, text string) (DiscussionDecision, error) {
	var d DiscussionDecision
	if input.Kind == DiscussionDirector {
		var out directorDiscussionOutput
		if err := decodeDiscussionOutput(text, &out); err != nil {
			return d, err
		}
		d = DiscussionDecision{
			Action: out.Action, Topic: out.Topic, Reason: out.Reason, Target: out.Target,
			SourceEventID: out.SourceEventID, EvidenceEventIDs: out.EvidenceEventIDs,
			Goal: out.Goal, Question: out.Question, Purpose: out.Purpose, Terms: out.Terms,
		}
	} else {
		var out npcDiscussionOutput
		if err := decodeDiscussionOutput(text, &out); err != nil {
			return d, err
		}
		d = DiscussionDecision{
			Action: out.Action, Speech: out.Speech, Topic: out.Topic, Reason: out.Reason,
			Disclose: out.Disclose, Terms: out.Terms, Target: out.Target,
			Question: out.Question, Purpose: out.Purpose, Goal: out.Goal,
		}
		if input.Request != nil {
			if input.Request.EventID == "" {
				return d, invalidDiscussion("request_event_missing")
			}
			d.ReplyToEventID = input.Request.EventID
		}
	}
	d.Speech = strings.TrimSpace(d.Speech)
	d.Reason = strings.TrimSpace(d.Reason)
	return d, ValidateDiscussionDecision(input, d)
}
