package world

import (
	"context"
	"database/sql"
	"fmt"
)

// Add one explicitly introduced character to existing saves; never reset NPCs,
// inventory, player progress, or time from the initial-world configuration.
func InitAdditionalNPC(ctx context.Context, db *sql.DB, config TownConfig, id string) error {
	for _, n := range config.NPCs {
		if n.ID != id {
			continue
		}
		_, err := db.ExecContext(ctx, `INSERT INTO npcs(world_id,id,name,role,persona,background,scene_id,current_activity,position_x,position_y,floor,revision) VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(world_id,id) DO NOTHING`, n.WorldID, n.ID, n.Name, n.Role, n.Persona, n.Background, n.SceneID, n.CurrentActivity, n.Position.X, n.Position.Y, n.Floor, n.Revision)
		return err
	}
	return fmt.Errorf("additional NPC missing from config: %s", id)
}
