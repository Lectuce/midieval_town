package transport

import (
	"context"
	"database/sql"
	"encoding/json"
)

func EnqueueFollowupTx(ctx context.Context, tx *sql.Tx, world, meeting string, messages []FollowupMessage) error {
	raw, err := json.Marshal(messages)
	if err != nil {
		return err
	}
	// Only an unresolved real cargo dependency with existing capabilities can
	// produce an event. A successful repair and a technical failure do not.
	_, err = tx.ExecContext(ctx, `INSERT INTO transport_followups(world_id,meeting_id,messages_json)
 SELECT ?,?,? WHERE EXISTS(SELECT 1 FROM cargo_stocks WHERE world_id=? AND location_id=? AND item_id=? AND quantity_kg>0)
 AND EXISTS(SELECT 1 FROM transport_capabilities WHERE world_id=?)
 ON CONFLICT(world_id,meeting_id) DO NOTHING`, world, meeting, string(raw), world, CargoLocationCartSite, IronOreItemID, world)
	return err
}

// Claims interrupted by a restart cannot be replayed as consent. Keep running
// transport jobs: their authoritative arrival is handled by world time.
func RecoverFollowups(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT world_id,meeting_id FROM transport_followups WHERE processing=1`)
	if err != nil {
		return err
	}
	var ids [][2]string
	for rows.Next() {
		var id [2]string
		if err = rows.Scan(&id[0], &id[1]); err != nil {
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
		f, err := ReadFollowup(ctx, tx, id[0], id[1])
		if err != nil {
			return err
		}
		if err = restoreTravellingMerchantTx(ctx, tx, id[0], id[1]); err != nil {
			return err
		}
		f.Phase = "stopped"
		if err = saveFollowup(ctx, tx, *f); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func CancelFollowupTx(ctx context.Context, tx *sql.Tx, world, meeting string) error {
	f, err := ReadFollowup(ctx, tx, world, meeting)
	if err != nil || f == nil {
		return err
	}
	if f.Phase == "running" || f.Phase == "completed" {
		return nil
	} // An authorized job cannot be undone by closing a dialogue.
	if f.Phase == "stopped" {
		return nil
	}
	if err = restoreTravellingMerchantTx(ctx, tx, world, meeting); err != nil {
		return err
	}
	f.Phase = "stopped"
	return saveFollowup(ctx, tx, *f)
}
