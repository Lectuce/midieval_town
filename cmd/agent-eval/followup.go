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
	w, err := neg.ClaimDiscussion(ctx, db)
	if err != nil {
		return err
	}
	return neg.FinishDiscussion(ctx, db, w, neg.DiscussionDecision{Action: "withdraw", Speech: "暂时不修车，我仍然需要把现场铁矿运回仓库，可以另谈运输。"})
}

func runFollowup(ctx context.Context, db *sql.DB, c Case, r *Recorder, s *director.Service, result map[string]any) {
	result["fixture_setup"] = "designed fixture: repair already withdrawn with cargo goal public; followup choices and consents use production agents; no live claim about preceding repair negotiation"
	trace := []map[string]any{}
	var err error
	changed := false
	for step := 0; step < 12; step++ {
		view, e := neg.GetMeetingView(ctx, db, "w", "player", "n")
		if e != nil {
			err = e
			break
		}
		if view.Followup == nil {
			err = fmt.Errorf("missing followup")
			break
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
		callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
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
