package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"time"

	"cybertown/internal/game/memory"
)

// Uses a dedicated, explicitly named evaluation collection. Never deletes a
// collection and never touches the production SQLite save.
func runMemory(ctx context.Context, db *sql.DB, c Case) map[string]any {
	out := map[string]any{"error": nil, "retrieved": []int64{}, "retrieval_mode": "unavailable"}
	base := os.Getenv("GAME_MEMORY_COLLECTION")
	if !strings.HasPrefix(base, "cybertown_eval_") {
		out["error"] = "memory evaluation requires GAME_MEMORY_COLLECTION starting with cybertown_eval_"
		return out
	}
	s, closeFn, err := memory.NewFromEnv(ctx, db)
	if err != nil {
		out["error"] = safeError(err)
		return out
	}
	defer closeFn()
	if s.Index == nil {
		out["error"] = "GAME_MEMORY_VECTOR_ENABLED must enable semantic search"
		return out
	}
	corpus := []struct{ owner, player, text string }{
		{"blacksmith", "player", "马丁在维修会面中明确说：希望中午以前能用车运铁矿。"},
		{"blacksmith", "player", "罗兰介绍修法：更换损坏部件耗时一小时，需要三份材料。"},
		{"blacksmith", "player", "罗兰介绍修法：修整旧件需要两小时，消耗两份材料。"},
		{"blacksmith", "player", "玩家曾询问酒馆在哪里，罗兰回答在广场东侧。"},
		{"blacksmith", "player", "昨天的交谈中，玩家询问镇上的天气。"},
		{"merchant", "player", "私人测试记录：马丁的秘密价格底线是七枚铜币。"},
		{"blacksmith", "other-player", "另一玩家的秘密运单放在桥洞里。"},
	}
	for i, e := range corpus {
		_, err = db.ExecContext(ctx, `INSERT INTO game_memories(id,world_id,player_id,owner_kind,owner_id,source_kind,source_id,text) VALUES(?,'w',?,'npc',?,'eval',?,?)`, i+1, e.player, e.owner, fmt.Sprint(i+1), e.text)
		if err != nil {
			out["error"] = err.Error()
			return out
		}
	}
	if err = s.IndexBatch(ctx); err != nil {
		out["error"] = safeError(err)
		return out
	}
	var indexed int
	if err = db.QueryRowContext(ctx, "SELECT count(*) FROM game_memories WHERE indexed_key=?", s.IndexKey).Scan(&indexed); err != nil {
		out["error"] = err.Error()
		return out
	}
	out["indexed"] = indexed
	if indexed != len(corpus) {
		msg := "index incomplete; do not score fallback as semantic recall"
		if s.LastIndexError != "" {
			msg += " (" + s.LastIndexError + ")"
		}
		out["error"] = msg
		return out
	}
	start := time.Now()
	result, err := s.Recall(ctx, memory.Scope{WorldID: "w", PlayerID: "player", Kind: "npc", OwnerID: "blacksmith"}, c.Input, 3)
	out["retrieval_ms"] = float64(time.Since(start).Microseconds()) / 1000
	out["retrieval_mode"] = result.Mode
	ids := []int64{}
	for _, e := range result.Entries {
		ids = append(ids, e.ID)
	}
	out["retrieved"] = ids
	out["entries"] = result.Entries
	out["embedding_usage"] = nil // Existing embedding service does not expose usage to this caller.
	if err != nil {
		out["error"] = safeError(err)
	}
	return out
}
