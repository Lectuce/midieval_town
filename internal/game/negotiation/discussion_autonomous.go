package negotiation

import (
	"context"
	"database/sql"
	"encoding/json"
)

func validateNPCQuestion(in DiscussionInput, d DiscussionDecision) error {
	if in.Kind == DiscussionDirector || d.Action != "ask_question" || d.Terms != nil || len(d.Disclose) > 0 || d.SourceEventID != "" || len(d.EvidenceEventIDs) > 0 || !discussionTextOK(d.Question) || d.Speech != d.Question || !discussionTextOK(d.Purpose) || !discussionTextOK(d.Reason) {
		return invalidDiscussion("invalid_npc_question")
	}
	valid := in.ActorID == "blacksmith" && d.Target == "merchant" && ((d.Goal == GoalDeadline && d.Topic == "duration") || (d.Goal == GoalPayment && d.Topic == "price"))
	valid = valid || in.ActorID == "merchant" && d.Target == "blacksmith" && d.Goal == GoalRepairOptions && discussionTopicOK(in, d.Topic)
	if !valid {
		return invalidDiscussion("npc_question_target_or_goal")
	}
	if in.Request != nil {
		if d.ReplyToEventID != in.Request.EventID || in.Request.Target != in.ActorID {
			return invalidDiscussion("reply_request_mismatch")
		}
	} else if d.ReplyToEventID != "" {
		return invalidDiscussion("unexpected_reply_event")
	}
	return nil
}

func applyNPCQuestionTx(ctx context.Context, tx *sql.Tx, n Negotiation, w DiscussionWork, d DiscussionDecision, id string) error {
	var repeated bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM negotiation_events e JOIN negotiation_discussion_data m ON m.world_id=e.world_id AND m.event_id=e.id WHERE e.world_id=? AND e.negotiation_id=? AND json_extract(m.payload_json,'$.offered_request.goal')=? AND json_extract(m.payload_json,'$.offered_request.information_version')=? AND e.actor_id=?)`, n.WorldID, n.ID, d.Goal, w.Input.InformationVersion, w.Input.ActorID).Scan(&repeated)
	if err != nil {
		return err
	}
	if repeated {
		return endDiscussionTx(ctx, tx, n, "blocked", "同样的问题已经问过，双方没有找到新的协商空间。")
	}
	r := &DiscussionRequest{RequestedBy: w.Input.ActorID, Kind: DiscussionClarify, Goal: d.Goal, Target: d.Target, EventID: id, SourceEventID: id, Question: d.Question, Purpose: d.Purpose, InformationVersion: w.Input.InformationVersion, DisputeEventID: w.Input.DisputeEventID}
	if err := insertDiscussionEventTx(ctx, tx, n, id, w.Input.ActorID, d.Target, "proposal_response", w.EventID, d.Question, "done", "speech", d.Topic, true, discussionPayload{Decision: &d, Request: w.Input.Request, OfferedRequest: r}); err != nil {
		return err
	}
	return queueDiscussionTx(ctx, tx, n, id, d.Target, DiscussionClarify, d.Topic)
}

func queueNPCResponseTx(ctx context.Context, tx *sql.Tx, n Negotiation, w DiscussionWork, source, target, kind, topic, speech string) error {
	if kind == DiscussionCounter {
		r := &DiscussionRequest{RequestedBy: w.Input.ActorID, Kind: kind, Goal: GoalDirectTerms, Target: target, EventID: source, SourceEventID: source, Question: speech, Purpose: "根据对方实际发言自主回应；可询问缺失条件、正式报价或退出。", InformationVersion: w.Input.InformationVersion, DisputeEventID: w.Input.DisputeEventID}
		// Attach routing metadata to the existing public NPC utterance, not a
		// duplicate system message or a director paraphrase.
		raw, err := json.Marshal(r)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE negotiation_discussion_data SET payload_json=json_set(payload_json,'$.offered_request',json(?)) WHERE world_id=? AND event_id=?`, raw, n.WorldID, source); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE negotiation_events SET recipient_id=? WHERE world_id=? AND id=?`, target, n.WorldID, source); err != nil {
			return err
		}
	}
	return queueDiscussionTx(ctx, tx, n, source, target, kind, topic)
}
