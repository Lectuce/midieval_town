package transport

import (
	"context"
	"crypto/sha256"
	"cybertown/internal/game/model"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"
)

type TransportOffer struct {
	NPC          string `json:"npc"`
	Name         string `json:"name"`
	Capacity     int64  `json:"capacity_kg"`
	Minutes      int64  `json:"minutes_per_batch"`
	Fee          int64  `json:"fee_per_batch"`
	Revision     int64  `json:"revision"`
	Quantity     int64  `json:"quantity_kg"`
	Batches      int64  `json:"batches"`
	TotalFee     int64  `json:"total_fee"`
	TotalMinutes int64  `json:"total_minutes"`
	Activity     string `json:"activity"`
	NPCRevision  int64  `json:"npc_revision"`
}

// PublicLimits contains only constraints the payer disclosed for this purpose.
type PublicLimits struct {
	MaxPrice *int64     `json:"max_price_coins,omitempty"`
	Deadline *time.Time `json:"hard_deadline,omitempty"`
}

type FollowupMessage struct {
	TransportLimits *PublicLimits `json:"transport_limits,omitempty"`
	Actor           string        `json:"actor"`
	Text            string        `json:"text"`
}
type Followup struct {
	World         string            `json:"-"`
	Meeting       string            `json:"-"`
	Phase         string            `json:"phase"`
	Revision      int64             `json:"revision"`
	DirectorCalls int               `json:"director_calls"`
	Calls         int               `json:"calls"`
	Candidate     string            `json:"candidate"`
	Rejected      []string          `json:"rejected"`
	Offer         TransportOffer    `json:"offer"`
	Messages      []FollowupMessage `json:"messages"`
	Delivered     int64             `json:"delivered_kg"`
	ArriveAt      string            `json:"arrive_at"`
}
type FollowupWork struct {
	State             Followup         `json:"state"`
	Options           []TransportOffer `json:"options"`
	AllowedCandidates []string         `json:"allowed_candidates,omitempty"`
	Actor             string           `json:"actor"`
	Persona           string           `json:"persona,omitempty"`
	OwnRepairNeed     json.RawMessage  `json:"own_repair_need,omitempty"`
	Coins             int64            `json:"own_coins,omitempty"`
	GameTime          string           `json:"game_time"`
	Snapshot          string           `json:"-"`
}
type FollowupDecision struct {
	Action    string `json:"action"`
	Candidate string `json:"candidate,omitempty"`
	Speech    string `json:"speech,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

func ReadFollowup(ctx context.Context, tx *sql.Tx, world, meeting string) (*Followup, error) {
	f := &Followup{World: world, Meeting: meeting}
	var rejected, offer, messages string
	err := tx.QueryRowContext(ctx, `SELECT phase,revision,director_calls,calls,candidate,rejected_json,offer_json,messages_json,arrive_at,delivered_kg FROM transport_followups WHERE world_id=? AND meeting_id=?`, world, meeting).Scan(&f.Phase, &f.Revision, &f.DirectorCalls, &f.Calls, &f.Candidate, &rejected, &offer, &messages, &f.ArriveAt, &f.Delivered)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, x := range []struct {
		s string
		v any
	}{{rejected, &f.Rejected}, {offer, &f.Offer}, {messages, &f.Messages}} {
		if err = json.Unmarshal([]byte(x.s), x.v); err != nil {
			return nil, err
		}
	}
	return f, nil
}
func followupInput(ctx context.Context, tx *sql.Tx, f Followup) (FollowupWork, error) {
	w := FollowupWork{State: f, Actor: "town-director", Options: []TransportOffer{}}
	if err := tx.QueryRowContext(ctx, `SELECT game_time FROM worlds WHERE id=?`, f.World).Scan(&w.GameTime); err != nil {
		return w, err
	}
	var quantity int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(quantity_kg),0) FROM cargo_stocks WHERE world_id=? AND location_id=? AND item_id=?`, f.World, CargoLocationCartSite, IronOreItemID).Scan(&quantity); err != nil {
		return w, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT c.npc_id,n.name,c.capacity_kg,c.minutes_per_batch,c.fee_per_batch,c.revision,n.current_activity,n.revision FROM transport_capabilities c JOIN npcs n ON n.world_id=c.world_id AND n.id=c.npc_id WHERE c.world_id=? AND n.current_activity IN ('idle','serving_guests') ORDER BY c.npc_id`, f.World)
	if err != nil {
		return w, err
	}
	for rows.Next() {
		var o TransportOffer
		if err = rows.Scan(&o.NPC, &o.Name, &o.Capacity, &o.Minutes, &o.Fee, &o.Revision, &o.Activity, &o.NPCRevision); err != nil {
			rows.Close()
			return w, err
		}
		rejected := false
		for _, id := range f.Rejected {
			if id == o.NPC {
				rejected = true
			}
		}
		if rejected || quantity <= 0 {
			continue
		}
		o.Quantity = quantity
		o.Batches = (quantity + o.Capacity - 1) / o.Capacity
		o.TotalFee = o.Batches * o.Fee
		o.TotalMinutes = o.Batches * o.Minutes
		w.Options = append(w.Options, o)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return w, err
	}
	if f.Phase == "director" {
		w.AllowedCandidates = make([]string, 0, len(w.Options))
		for _, o := range w.Options {
			w.AllowedCandidates = append(w.AllowedCandidates, o.NPC)
		}
	}
	if f.Phase == "carrier" {
		w.Actor = f.Candidate
	}
	if f.Phase == "payer" {
		w.Actor = "merchant"
	}
	if w.Actor != "town-director" {
		if err = tx.QueryRowContext(ctx, `SELECT persona FROM npcs WHERE world_id=? AND id=?`, f.World, w.Actor).Scan(&w.Persona); err != nil {
			return w, err
		}
		if err = tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(quantity),0) FROM npc_inventory WHERE world_id=? AND npc_id=? AND item_id='coin'`, f.World, w.Actor).Scan(&w.Coins); err != nil {
			return w, err
		}
	}
	if w.Actor == "merchant" {
		var need string
		if err := tx.QueryRowContext(ctx, `SELECT json_object('purpose',purpose,'needed_by',needed_by,'deadline_kind',deadline_kind,'preferred_price_coins',preferred_price_coins,'max_price_coins',max_price_coins,'priority',priority,'revision',revision) FROM repair_needs WHERE world_id=? AND cart_id=? AND payer_npc_id='merchant'`, f.World, AbandonedCartID).Scan(&need); err != nil {
			return w, err
		}
		w.OwnRepairNeed = json.RawMessage(need)
	}
	raw, _ := json.Marshal(w)
	w.Snapshot = fmt.Sprintf("%x", sha256.Sum256(raw))
	return w, nil
}
func ClaimFollowup(ctx context.Context, db *sql.DB) (FollowupWork, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return FollowupWork{}, err
	}
	defer tx.Rollback()
	var world, meeting string
	err = tx.QueryRowContext(ctx, `SELECT world_id,meeting_id FROM transport_followups WHERE phase IN ('director','carrier','payer') AND processing=0 ORDER BY rowid LIMIT 1`).Scan(&world, &meeting)
	if err != nil {
		return FollowupWork{}, err
	}
	f, err := ReadFollowup(ctx, tx, world, meeting)
	if err != nil {
		return FollowupWork{}, err
	}
	if f.Calls >= 8 || f.Phase == "director" && f.DirectorCalls >= 3 {
		f.Phase = "stopped"
		if err = saveFollowup(ctx, tx, *f); err != nil {
			return FollowupWork{}, err
		}
		if err = tx.Commit(); err != nil {
			return FollowupWork{}, err
		}
		return FollowupWork{}, sql.ErrNoRows
	}
	w, err := followupInput(ctx, tx, *f)
	if err != nil {
		return w, err
	}
	if f.Phase != "director" && !offerAvailable(w.Options, f.Offer) {
		resetFollowup(f)
		if err = saveFollowup(ctx, tx, *f); err != nil {
			return w, err
		}
		if err = tx.Commit(); err != nil {
			return w, err
		}
		return FollowupWork{}, sql.ErrNoRows
	}
	_, err = tx.ExecContext(ctx, `UPDATE transport_followups SET processing=1 WHERE world_id=? AND meeting_id=?`, world, meeting)
	if err != nil {
		return w, err
	}
	return w, tx.Commit()
}
func saveFollowup(ctx context.Context, tx *sql.Tx, f Followup) error {
	rejected, _ := json.Marshal(f.Rejected)
	offer, _ := json.Marshal(f.Offer)
	messages, _ := json.Marshal(f.Messages)
	_, err := tx.ExecContext(ctx, `UPDATE transport_followups SET phase=?,processing=0,revision=revision+1,director_calls=?,calls=?,candidate=?,rejected_json=?,offer_json=?,messages_json=?,arrive_at=?,delivered_kg=? WHERE world_id=? AND meeting_id=?`, f.Phase, f.DirectorCalls, f.Calls, f.Candidate, string(rejected), string(offer), string(messages), f.ArriveAt, f.Delivered, f.World, f.Meeting)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE negotiations SET revision=revision+1 WHERE world_id=? AND id=?`, f.World, f.Meeting)
	return err
}
func FinishFollowup(ctx context.Context, db *sql.DB, w FollowupWork, d FollowupDecision, callErr error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	f, err := ReadFollowup(ctx, tx, w.State.World, w.State.Meeting)
	if err != nil {
		return err
	}
	if f == nil {
		return sql.ErrNoRows
	}
	if f.Revision != w.State.Revision {
		return nil
	}
	current, err := followupInput(ctx, tx, *f)
	if err != nil {
		return err
	}
	f.Calls++
	if f.Phase == "director" {
		f.DirectorCalls++
	}
	if callErr != nil {
		f.Phase = "stopped"
	} else if current.Snapshot != w.Snapshot {
		resetFollowup(f)
	} else {
		switch f.Phase {
		case "director":
			if d.Action == "stop" {
				reason := d.Reason
				if reason == "" {
					reason = d.Speech
				}
				if reason == "" || len([]rune(reason)) > 256 {
					return fmt.Errorf("invalid followup stop reason")
				}
				f.Phase = "stopped"
				break
			}
			if d.Action != "contact" {
				return fmt.Errorf("invalid director action")
			}
			found := false
			for _, o := range w.Options {
				if o.NPC == d.Candidate {
					f.Offer = o
					found = true
				}
			}
			if !found {
				return fmt.Errorf("unknown or unavailable carrier")
			}
			note := d.Reason
			if note == "" {
				note = d.Speech
			}
			if note == "" || len([]rune(note)) > 256 {
				return fmt.Errorf("invalid followup reason")
			}
			f.Candidate = d.Candidate
			hasRoutes, err := hasTransportRoutesTx(ctx, tx, f.World)
			if err != nil {
				return err
			}
			if hasRoutes {
				var mPos model.Position
				var mActivity string
				var mRev int64
				if err = tx.QueryRowContext(ctx, `SELECT position_x,position_y,current_activity,revision FROM npcs WHERE world_id=? AND id='merchant'`, f.World).Scan(&mPos.X, &mPos.Y, &mActivity, &mRev); err != nil {
					return err
				}
				route, speed, err := buildMeetRouteTx(ctx, tx, f.World, d.Candidate, mPos)
				if err != nil {
					return err
				}
				startedAt, err := time.Parse(time.RFC3339Nano, w.GameTime)
				if err != nil {
					return err
				}
				r, err := tx.ExecContext(ctx, `UPDATE npcs SET current_activity='walking_to_followup',revision=revision+1 WHERE world_id=? AND id='merchant' AND revision=?`, f.World, mRev)
				if err != nil {
					return err
				}
				n, _ := r.RowsAffected()
				if n != 1 {
					return fmt.Errorf("merchant state changed")
				}
				if err = saveFollowupMoveJobTx(ctx, tx, followupMoveJob{
					World:               f.World,
					Meeting:             f.Meeting,
					Role:                "meet",
					NPC:                 "merchant",
					Candidate:           d.Candidate,
					Points:              route,
					Speed:               speed,
					StartedAt:           startedAt,
					PreviousActivity:    mActivity,
					Origin:              mPos,
					ExpectedNPCRevision: mRev + 1,
				}); err != nil {
					return err
				}
				f.Phase = "travelling"
			} else {
				f.Phase = "carrier"
			}
		case "carrier":
			if d.Speech == "" || len([]rune(d.Speech)) > 256 {
				return fmt.Errorf("invalid followup speech")
			}
			f.Messages = append(f.Messages, FollowupMessage{Actor: w.Actor, Text: d.Speech})
			if d.Candidate != "" {
				return fmt.Errorf("NPC cannot select another carrier")
			}
			if d.Action == "decline" {
				f.Rejected = append(f.Rejected, f.Candidate)
				f.Phase = "director"
				break
			}
			if d.Action != "accept" {
				return fmt.Errorf("invalid carrier decision")
			}
			f.Phase = "payer"
		case "payer":
			if d.Speech == "" || len([]rune(d.Speech)) > 256 {
				return fmt.Errorf("invalid followup speech")
			}
			f.Messages = append(f.Messages, FollowupMessage{Actor: w.Actor, Text: d.Speech})
			if d.Candidate != "" {
				return fmt.Errorf("NPC cannot select another carrier")
			}
			if d.Action == "decline" {
				f.Rejected = append(f.Rejected, f.Candidate)
				f.Phase = "director"
				break
			}
			if d.Action != "accept" {
				return fmt.Errorf("invalid payer decision")
			}
			if !offerAvailable(w.Options, f.Offer) {
				resetFollowup(f)
				break
			}
			if err = startFollowupTransport(ctx, tx, f, w.GameTime); err != nil {
				return err
			}
		default:
			return fmt.Errorf("invalid followup phase")
		}
	}
	if err = saveFollowup(ctx, tx, *f); err != nil {
		return err
	}
	return tx.Commit()
}
func startFollowupTransport(ctx context.Context, tx *sql.Tx, f *Followup, gameTime string) error {
	o := f.Offer
	start, err := time.Parse(time.RFC3339Nano, gameTime)
	if err != nil {
		return err
	}
	arrival := start.Add(time.Duration(o.TotalMinutes) * time.Minute)
	if arrival.Year() > 9999 {
		return fmt.Errorf("arrival out of range")
	}
	r, err := tx.ExecContext(ctx, `UPDATE npc_inventory SET quantity=quantity-?,revision=revision+1 WHERE world_id=? AND npc_id='merchant' AND item_id='coin' AND quantity>=?`, o.TotalFee, f.World, o.TotalFee)
	if err != nil {
		return err
	}
	n, _ := r.RowsAffected()
	if n != 1 {
		return fmt.Errorf("insufficient payer funds")
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO npc_inventory(world_id,npc_id,item_id,quantity,revision) VALUES (?,?,'coin',?,1) ON CONFLICT(world_id,npc_id,item_id) DO UPDATE SET quantity=quantity+excluded.quantity,revision=revision+1`, f.World, o.NPC, o.TotalFee)
	if err != nil {
		return err
	}
	r, err = tx.ExecContext(ctx, `UPDATE cargo_stocks SET quantity_kg=quantity_kg-?,revision=revision+1 WHERE world_id=? AND location_id=? AND item_id=? AND quantity_kg>=?`, o.Quantity, f.World, CargoLocationCartSite, IronOreItemID, o.Quantity)
	if err != nil {
		return err
	}
	n, _ = r.RowsAffected()
	if n != 1 {
		return fmt.Errorf("cargo changed")
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cargo_stocks(world_id,location_id,item_id,quantity_kg,revision) VALUES (?,?,?, ?,1)`, f.World, "followup:"+f.Meeting, IronOreItemID, o.Quantity)
	if err != nil {
		return err
	}
	var candOrigin model.Position
	hasRoutes, err := hasTransportRoutesTx(ctx, tx, f.World)
	if err != nil {
		return err
	}
	if hasRoutes {
		if err = tx.QueryRowContext(ctx, `SELECT position_x,position_y FROM npcs WHERE world_id=? AND id=?`, f.World, o.NPC).Scan(&candOrigin.X, &candOrigin.Y); err != nil {
			return err
		}
	}
	r, err = tx.ExecContext(ctx, `UPDATE npcs SET current_activity=?,revision=revision+1 WHERE world_id=? AND id=? AND revision=? AND current_activity=?`, "transport:"+f.Meeting, f.World, o.NPC, o.NPCRevision, o.Activity)
	if err != nil {
		return err
	}
	n, _ = r.RowsAffected()
	if n != 1 {
		return fmt.Errorf("carrier occupied")
	}
	if hasRoutes {
		if err = saveFollowupMoveJobTx(ctx, tx, followupMoveJob{
			World:               f.World,
			Meeting:             f.Meeting,
			Role:                "shuttle",
			NPC:                 o.NPC,
			Candidate:           o.NPC,
			Points:              []model.Position{},
			Speed:               24,
			StartedAt:           start,
			PreviousActivity:    o.Activity,
			Origin:              candOrigin,
			ExpectedNPCRevision: o.NPCRevision + 1,
		}); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE worlds SET revision=revision+1 WHERE id=?`, f.World); err != nil {
		return err
	}
	f.Phase = "running"
	f.ArriveAt = arrival.UTC().Format(time.RFC3339Nano)
	return nil
}

func offerAvailable(options []TransportOffer, offer TransportOffer) bool {
	for _, o := range options {
		if o == offer {
			return true
		}
	}
	return false
}
func resetFollowup(f *Followup) {
	f.Phase = "director"
	f.Candidate = ""
	f.Offer = TransportOffer{}
}
func AdvanceFollowupTransportTx(ctx context.Context, tx *sql.Tx, world string, now time.Time) error {
	if err := AdvanceFollowupMovementTx(ctx, tx, world, now); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT meeting_id FROM transport_followups WHERE world_id=? AND phase='running'`, world)
	if err != nil {
		return err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range ids {
		f, err := ReadFollowup(ctx, tx, world, id)
		if err != nil {
			return err
		}
		arrival, err := time.Parse(time.RFC3339Nano, f.ArriveAt)
		if err != nil {
			return err
		}
		start := arrival.Add(-time.Duration(f.Offer.TotalMinutes) * time.Minute)
		batchDur := time.Duration(f.Offer.Minutes) * time.Minute
		batches := int64(now.Sub(start) / batchDur)
		delivered := min(f.Offer.Quantity, max(int64(0), batches)*f.Offer.Capacity)
		delta := delivered - f.Delivered
		shuttleJob, err := readFollowupMoveJobTx(ctx, tx, world, id, "shuttle")
		if err != nil {
			return err
		}
		if delta > 0 {
			r, err := tx.ExecContext(ctx, `UPDATE cargo_stocks SET quantity_kg=quantity_kg-?,revision=revision+1 WHERE world_id=? AND location_id=? AND item_id=? AND quantity_kg>=?`, delta, world, "followup:"+id, IronOreItemID, delta)
			if err != nil {
				return err
			}
			n, _ := r.RowsAffected()
			if n != 1 {
				return fmt.Errorf("reserved cargo missing")
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO cargo_stocks(world_id,location_id,item_id,quantity_kg,revision) VALUES (?,?,?,?,1) ON CONFLICT(world_id,location_id,item_id) DO UPDATE SET quantity_kg=quantity_kg+excluded.quantity_kg,revision=revision+1`, world, CargoLocationMerchant, IronOreItemID, delta)
			if err != nil {
				return err
			}
			f.Delivered = delivered
		}
		if delivered == f.Offer.Quantity {
			if shuttleJob != nil {
				_, err = tx.ExecContext(ctx, `UPDATE npcs SET current_activity=?,position_x=?,position_y=?,revision=revision+1 WHERE world_id=? AND id=? AND current_activity=?`, f.Offer.Activity, shuttleJob.Origin.X, shuttleJob.Origin.Y, world, f.Candidate, "transport:"+id)
				if err != nil {
					return err
				}
				if err = deleteFollowupMoveJobsTx(ctx, tx, world, id, "shuttle"); err != nil {
					return err
				}
			} else {
				_, err = tx.ExecContext(ctx, `UPDATE npcs SET current_activity=?,revision=revision+1 WHERE world_id=? AND id=? AND current_activity=?`, f.Offer.Activity, world, f.Candidate, "transport:"+id)
				if err != nil {
					return err
				}
			}
			f.Phase = "completed"
			if err = saveFollowup(ctx, tx, *f); err != nil {
				return err
			}
			continue
		}
		if delta > 0 {
			if err = saveFollowup(ctx, tx, *f); err != nil {
				return err
			}
		}
		if shuttleJob != nil && now.After(start) {
			if err = advanceShuttlePositionTx(ctx, tx, world, id, f.Candidate, shuttleJob.Origin, start, now, batchDur, int(max(int64(0), batches))); err != nil {
				return err
			}
		}
	}
	return nil
}

func advanceShuttlePositionTx(ctx context.Context, tx *sql.Tx, world, meeting, candidate string, origin model.Position, start, now time.Time, batchDur time.Duration, batchIndex int) error {
	approach, _, err := loadTransportRouteTx(ctx, tx, world, "approach_"+candidate+"_to_cart")
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	shuttle, _, err := loadTransportRouteTx(ctx, tx, world, "shuttle_cart_to_warehouse")
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if len(approach) > 0 && math.Hypot(origin.X-approach[0].X, origin.Y-approach[0].Y) > 1 {
		approach = append([]model.Position{origin}, approach...)
	}
	batchElapsed := now.Sub(start) - time.Duration(batchIndex)*batchDur
	progress := float64(batchElapsed) / float64(batchDur)
	pos, err := shuttlePosition(approach, shuttle, batchIndex, progress)
	if err != nil {
		return err
	}
	var curX, curY float64
	if err = tx.QueryRowContext(ctx, `SELECT position_x,position_y FROM npcs WHERE world_id=? AND id=?`, world, candidate).Scan(&curX, &curY); err != nil {
		return err
	}
	if math.Abs(pos.X-curX) > 0.01 || math.Abs(pos.Y-curY) > 0.01 {
		_, err = tx.ExecContext(ctx, `UPDATE npcs SET position_x=?,position_y=?,revision=revision+1 WHERE world_id=? AND id=? AND current_activity=?`, pos.X, pos.Y, world, candidate, "transport:"+meeting)
		return err
	}
	return nil
}
