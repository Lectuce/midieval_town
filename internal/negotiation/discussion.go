package negotiation

import (
	"context"
	"cybertown/internal/agent/engine"
	"errors"
	"log"
	"time"

	gamenegotiation "cybertown/internal/game/negotiation"
)

func (s *Service) processDiscussion(ctx context.Context) error {
	if err := gamenegotiation.EnsureAllDiscussions(ctx, s.DB); err != nil {
		return err
	}

	work, err := gamenegotiation.ClaimDiscussion(ctx, s.DB)
	if err != nil {
		return err
	}

	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	started := time.Now()

	var decision gamenegotiation.DiscussionDecision
	if work.Input.Kind == gamenegotiation.DiscussionDirector {
		decision, err = s.Director.PlanDiscussion(callCtx, work)
	} else {
		decision, err = s.Agent.RespondToDiscussion(callCtx, work)
	}
	cancel()

	saveCtx, saveCancel := context.WithTimeout(
		context.WithoutCancel(ctx), 5*time.Second,
	)
	defer saveCancel()

	if err == nil {
		err = gamenegotiation.FinishDiscussion(
			saveCtx, s.DB, work, decision,
		)
	}

	if err != nil {
		log.Printf(
			"discussion failed session=%s event=%s actor=%s error=%v",
			work.Negotiation.ID, work.EventID, work.Input.ActorID, err,
		)

		reason := "本次发言处理失败，尚未取得有效决定。"
		var modelFailure *engine.Failure
		if errors.As(err, &modelFailure) {
			reason = "对话服务暂时无法提供有效决定，本次商量已停止；没有自动同意或更改报价。"
		}
		if errors.Is(err, gamenegotiation.ErrDiscussionState) {
			reason = "处理期间会面或报价状态已经变化，本次决定没有执行。"
		}

		return gamenegotiation.FailDiscussion(
			saveCtx, s.DB,
			work.Negotiation.WorldID,
			work.Negotiation.ID,
			work.EventID,
			reason,
		)
	}

	var status, nextActor, proposalID, endReason string
	if err := s.DB.QueryRowContext(saveCtx, `
		SELECT status, COALESCE(next_actor_id,''), current_proposal_id, COALESCE(end_reason,'')
		FROM negotiations WHERE world_id=? AND id=?
	`, work.Negotiation.WorldID, work.Negotiation.ID).Scan(&status, &nextActor, &proposalID, &endReason); err != nil {
		log.Printf("discussion committed; result log unavailable session=%s error=%v", work.Negotiation.ID, err)
		return nil
	}
	log.Printf(
		"discussion saved session=%s event=%s actor=%s action=%s topic=%s source=%s dispute=%s information=%s goal=%s reply_to=%s question=%q remaining_calls=%d remaining_director_calls=%d elapsed=%s status=%s next_actor=%s proposal=%s end_reason=%q",
		work.Negotiation.ID, work.EventID,
		work.Input.ActorID, decision.Action, decision.Topic,
		work.SourceID, work.Input.DisputeEventID, work.Input.InformationVersion,
		decision.Goal, decision.ReplyToEventID, decision.Question,
		work.Input.RemainingCalls, work.Input.RemainingDirectorCalls, time.Since(started),
		status, nextActor, proposalID, endReason,
	)
	return nil
}
