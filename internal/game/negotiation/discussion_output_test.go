package negotiation

import (
	"encoding/json"
	"errors"
	"os"
	"testing"
)

func recordedDiscussion(t *testing.T, name string) (DiscussionInput, string) {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var sample struct {
		Input  DiscussionInput
		Output string
	}
	if err := json.Unmarshal(raw, &sample); err != nil {
		t.Fatal(err)
	}
	return sample.Input, sample.Output
}

func TestRecordedMiniOutputsPreserveDecisionAndBindMetadata(t *testing.T) {
	for _, name := range []string{"mini_review", "mini_director"} {
		t.Run(name, func(t *testing.T) {
			input, text := recordedDiscussion(t, name)
			raw, err := DecodeDiscussionDecision(text)
			if err != nil {
				t.Fatal(err)
			}
			if ValidateDiscussionDecision(input, raw) == nil {
				t.Fatal("sample no longer reproduces original failure")
			}
			d, err := DecodeDiscussionModelOutput(input, text)
			if err != nil {
				t.Fatal(err)
			}
			if d.Action != raw.Action || d.Question != raw.Question || d.Reason != raw.Reason || d.Topic != raw.Topic || d.Target != raw.Target {
				t.Fatalf("model's decision was changed: %+v", d)
			}
			if input.Kind == DiscussionDirector {
				if d.Speech != "" || d.Question == "" {
					t.Fatalf("wrong delivered text: %+v", d)
				}
			} else if d.ReplyToEventID != "" || d.Speech != raw.Speech {
				t.Fatalf("initial review was associated with a request: %+v", d)
			}
		})
	}
}

func TestNPCReplyCorrelationComesOnlyFromClaimedRequest(t *testing.T) {
	input := DiscussionInput{Kind: DiscussionClarify, ActorID: "merchant",
		Request: &DiscussionRequest{EventID: "trusted-request", Target: "merchant"}}
	for _, extra := range []string{"", `,"reply_to_event_id":"foreign-session-event"`} {
		d, err := DecodeDiscussionModelOutput(input, `{"action":"clarify","speech":"想商量工钱。","topic":"price","reason":"讨论费用"`+extra+`}`)
		if err != nil || d.ReplyToEventID != "trusted-request" {
			t.Fatal(d, err)
		}
		// Direct callers of the authoritative validator still cannot forge a link.
		d.ReplyToEventID = "foreign-session-event"
		if !errors.Is(ValidateDiscussionDecision(input, d), ErrDiscussionInput) {
			t.Fatal("forged correlation accepted")
		}
	}
	input.Request.Target = "blacksmith"
	if _, err := DecodeDiscussionModelOutput(input, `{"action":"withdraw","speech":"不谈了。"}`); !errors.Is(err, ErrDiscussionInput) {
		t.Fatal("request for another actor accepted", err)
	}
	input.Request.Target, input.Request.EventID = "merchant", ""
	if _, err := DecodeDiscussionModelOutput(input, `{"action":"withdraw","speech":"不谈了。"}`); err == nil {
		t.Fatal("request without event identity accepted")
	}
}

func TestOutputAdapterDoesNotRelaxBusinessValidation(t *testing.T) {
	input, text := recordedDiscussion(t, "mini_director")
	for _, tc := range []struct {
		name, code string
		change     func(map[string]any)
	}{
		{"missing question", "invalid_question_or_purpose", func(d map[string]any) { delete(d, "question") }},
		{"invented evidence", "invalid_director_references", func(d map[string]any) { d["evidence_event_ids"] = []string{"private-event"} }},
		{"wrong source", "invalid_director_references", func(d map[string]any) { d["source_event_id"] = "foreign-event" }},
		{"director terms", "director_terms_forbidden", func(d map[string]any) { d["terms"] = map[string]int{"price_coins": 1} }},
		{"director accepts", "action_not_allowed", func(d map[string]any) { d["action"] = "accept_proposal" }},
		{"unknown field", "invalid_json_or_fields", func(d map[string]any) { d["authorize_payment"] = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out map[string]any
			if err := json.Unmarshal([]byte(text), &out); err != nil {
				t.Fatal(err)
			}
			tc.change(out)
			raw, _ := json.Marshal(out)
			_, err := DecodeDiscussionModelOutput(input, string(raw))
			var diagnostic interface{ ValidationCode() string }
			if !errors.Is(err, ErrDiscussionInput) || !errors.As(err, &diagnostic) || diagnostic.ValidationCode() != tc.code {
				t.Fatalf("expected %s, got %v", tc.code, err)
			}
		})
	}
	input, _ = recordedDiscussion(t, "mini_review")
	for _, text := range []string{
		`{"action":"accept_proposal","speech":"同意","terms":{"price_coins":1}}`,
		`{"action":"withdraw","speech":"退出","target":"blacksmith"}`,
		`{"action":"withdraw","speech":"退出","question":"替导演询问"}`,
		`{"action":"withdraw","speech":"退出","disclose":["other_npc_secret"]}`,
		`{"action":"withdraw","speech":"退出"} {}`,
	} {
		if _, err := DecodeDiscussionModelOutput(input, text); !errors.Is(err, ErrDiscussionInput) {
			t.Fatal("illegal output accepted", text, err)
		}
	}
	input.Kind, input.ActorID = DiscussionCounter, "blacksmith"
	_, err := DecodeDiscussionModelOutput(input, `{"action":"counteroffer","speech":"马上修好","terms":{"method_id":"replace_parts","method_revision":1,"need_revision":1,"price_coins":5,"material_count":3,"duration_minutes":1}}`)
	if !errors.Is(err, ErrDiscussionInput) {
		t.Fatal("invented repair duration accepted", err)
	}
}
