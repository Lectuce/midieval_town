package transport

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
)

type Capability struct {
	NPC      string `json:"npc"`
	Capacity int64  `json:"capacity_kg"`
	Minutes  int64  `json:"minutes_per_batch"`
	Fee      int64  `json:"fee_per_batch"`
}

// Published tariffs/capacity are world data, never invented by the model.
// Existing saves retain their current capability revisions and resources.
func InitCapabilities(ctx context.Context, db *sql.DB, world, path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var entries []Capability
	if err = json.Unmarshal(raw, &entries); err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, c := range entries {
		if c.NPC == "" || c.Capacity < 1 || c.Capacity > 1000 || c.Minutes < 1 || c.Minutes > 1440 || c.Fee < 0 || c.Fee > 1000 {
			return fmt.Errorf("invalid transport capability")
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO transport_capabilities(world_id,npc_id,capacity_kg,minutes_per_batch,fee_per_batch) VALUES(?,?,?,?,?) ON CONFLICT(world_id,npc_id) DO NOTHING`, world, c.NPC, c.Capacity, c.Minutes, c.Fee); err != nil {
			return err
		}
	}
	return tx.Commit()
}
