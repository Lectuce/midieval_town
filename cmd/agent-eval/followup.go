package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"cybertown/internal/director"
	"cybertown/internal/game"
	neg "cybertown/internal/game/negotiation"
	"cybertown/internal/game/transport"
	"cybertown/internal/game/world"
)

func seedFollowupFixture(ctx context.Context, db *sql.DB, town world.TownConfig, c Case) error {
	for i := range town.NPCs {
		town.NPCs[i].WorldID = "w"
	}
	for _, id := range []string{"porter", "innkeeper"} {
		if err := world.InitAdditionalNPC(ctx, db, town, id); err != nil {
			return err
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO transport_capabilities(world_id,npc_id,capacity_kg,minutes_per_batch,fee_per_batch) VALUES('w','porter',40,30,2),('w','innkeeper',20,30,1);
 INSERT INTO cargo_stocks VALUES('w','abandoned_cart_site','iron_ore',100,1);`); err != nil {
		return err
	}
	if c.Fixture == "followup_reject" {
		if _, err := db.ExecContext(ctx, `UPDATE npcs SET persona='今天明确不愿承接铁矿搬运，拒绝运输邀请；这是你自己的决定。' WHERE id='porter'`); err != nil {
			return err
		}
	}
	switch c.Fixture {
	case "followup_budget_choice", "followup_payer_decline":
		if _, err := db.ExecContext(ctx, `UPDATE repair_needs SET preferred_price_coins=5,max_price_coins=5`); err != nil {
			return err
		}
		if c.Fixture == "followup_payer_decline" {
			if _, err := db.ExecContext(ctx, `UPDATE npcs SET persona='精明、看重花销，今天最多只愿支付5枚钱币运费；超过5枚的运输报价必须拒绝，5枚及以下可以接受。' WHERE id='merchant'`); err != nil {
				return err
			}
		}
	case "followup_urgent_choice":
		if _, err := db.ExecContext(ctx, `UPDATE repair_needs SET needed_by='1348-05-01T10:00:00Z',deadline_kind='hard'`); err != nil {
			return err
		}
	case "followup_deadline_stop":
		if _, err := db.ExecContext(ctx, `UPDATE repair_needs SET needed_by='1348-05-01T09:00:00Z',deadline_kind='hard'`); err != nil {
			return err
		}
	}
	w, err := neg.ClaimDiscussion(ctx, db)
	if err != nil {
		return err
	}
	switch c.Fixture {
	case "followup_budget_choice":
		if err = neg.FinishDiscussion(ctx, db, w, neg.DiscussionDecision{Action: "request_change", Speech: "我这次预算上限只有5枚钱币，修不好就先想法把铁矿运回仓库。", Topic: "price", Reason: "公开预算上限为5枚", Disclose: []string{"preferred_price_coins", "max_price_coins", "transport_max_price_coins"}}); err != nil {
			return err
		}
		if w, err = neg.ClaimDiscussion(ctx, db); err != nil {
			return err
		}
		return neg.FinishDiscussion(ctx, db, w, neg.DiscussionDecision{Action: "withdraw", Speech: "5枚预算没法修这辆车，这次修不了。", ReplyToEventID: w.Input.Request.EventID})
	case "followup_urgent_choice":
		if err = neg.FinishDiscussion(ctx, db, w, neg.DiscussionDecision{Action: "request_change", Speech: "最晚10点前必须运到仓库，赶不上车就得另想办法运矿。", Topic: "duration", Reason: "公开10点硬期限", Disclose: []string{"deadline", "transport_deadline"}}); err != nil {
			return err
		}
		if w, err = neg.ClaimDiscussion(ctx, db); err != nil {
			return err
		}
		return neg.FinishDiscussion(ctx, db, w, neg.DiscussionDecision{Action: "withdraw", Speech: "10点前修不完也运不到，这次修不了。", ReplyToEventID: w.Input.Request.EventID})
	case "followup_deadline_stop":
		if err = neg.FinishDiscussion(ctx, db, w, neg.DiscussionDecision{Action: "request_change", Speech: "09点前就必须把矿运回仓库，没有更多时间了。", Topic: "duration", Reason: "公开09点硬期限", Disclose: []string{"deadline", "transport_deadline"}}); err != nil {
			return err
		}
		if w, err = neg.ClaimDiscussion(ctx, db); err != nil {
			return err
		}
		return neg.FinishDiscussion(ctx, db, w, neg.DiscussionDecision{Action: "withdraw", Speech: "1小时内修不好车，这次修不了。", ReplyToEventID: w.Input.Request.EventID})
	default:
		return neg.FinishDiscussion(ctx, db, w, neg.DiscussionDecision{Action: "withdraw", Speech: "暂时不修车，我仍然需要把现场铁矿运回仓库，可以另谈运输。"})
	}
}

func runFollowup(ctx context.Context, db *sql.DB, c Case, r *Recorder, s *director.Service, result map[string]any) {
	result["fixture_setup"] = "designed fixture: repair already withdrawn with cargo goal public; followup choices and consents use production agents; no live claim about preceding repair negotiation"
	trace := []map[string]any{}
	var err error
	changed := false
	for step := 0; step < 16; step++ {
		view, e := neg.GetMeetingView(ctx, db, "w", "player", "n")
		if e != nil {
			err = e
			break
		}
		if view.Followup == nil {
			err = fmt.Errorf("missing followup")
			break
		}
		if view.Followup.Phase == "travelling" {
			w, e := world.GetWorld(ctx, db, "w")
			if e != nil {
				err = e
				break
			}
			if _, err = game.AdvanceWorldTime(ctx, db, "w", time.Minute, w.Revision); err != nil {
				break
			}
			continue
		}
		if view.Followup.Phase == "running" {
			w, e := world.GetWorld(ctx, db, "w")
			if e != nil {
				err = e
				break
			}
			_, err = game.AdvanceWorldTime(ctx, db, "w", time.Duration(view.Followup.Offer.TotalMinutes)*time.Minute, w.Revision)
			break
		}
		if view.Followup.Phase == "stopped" || view.Followup.Phase == "completed" {
			break
		}
		w, e := transport.ClaimFollowup(ctx, db)
		if errors.Is(e, sql.ErrNoRows) {
			continue
		}
		if e != nil {
			err = e
			break
		}
		r.Stage = "transport_" + w.State.Phase
		r.EventID = fmt.Sprintf("followup-%s-%d", w.State.Meeting, w.State.Revision)
		r.DecisionInput = nil
		callCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		d, e := s.RespondToFollowup(callCtx, w)
		cancel()
		callErr := e
		if finishErr := transport.FinishFollowup(ctx, db, w, d, e); finishErr != nil {
			e = finishErr
			_ = transport.FinishFollowup(ctx, db, w, transport.FollowupDecision{}, finishErr)
		}
		trace = append(trace, map[string]any{"input": w, "decision": d, "committed": e == nil, "model_valid": callErr == nil})
		if e != nil {
			err = e
			break
		}
		if c.Fixture == "followup_changed" && !changed && w.State.Phase == "carrier" && d.Action == "accept" {
			_, err = db.ExecContext(ctx, `UPDATE transport_capabilities SET fee_per_batch=fee_per_batch+1,revision=revision+1 WHERE npc_id=?`, w.State.Candidate)
			if err != nil {
				break
			}
			changed = true
			result["fault_injection"] = "published tariff changed after carrier consent; old offer must be revoked before payer authorization"
		}
	}
	result["trace"] = trace
	v, e := neg.GetMeetingView(ctx, db, "w", "player", "n")
	if err == nil {
		err = e
	}
	result["view"] = v
	if err != nil {
		result["error"] = safeError(err)
	}
}
