package handler

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"cybertown/internal/game/memory"
	"cybertown/internal/game/storage"
	"github.com/gin-gonic/gin"
)

func TestPlayerJournalDoesNotAcceptNPCOrPlayerScope(t *testing.T) {
	ctx := context.Background()
	db, err := storage.OpenDatabase(ctx, filepath.Join(t.TempDir(), "game.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = memory.Init(ctx, db); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO game_memories(world_id,player_id,owner_kind,owner_id,source_kind,source_id,text) VALUES
 ('town-1','player-1','player','player-1','dialogue','1','玩家自己的经历'),
 ('town-1','player-1','npc','merchant','dialogue','1','不能读取的私事'),
 ('town-1','player-2','player','player-2','dialogue','1','另一个玩家的事');`)
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.GET("/api/player/memories", PlayerMemoriesHandler(&memory.Service{DB: db}))
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/player/memories?owner_kind=npc&owner_id=merchant&player_id=player-2", nil)
	r.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "玩家自己的经历") || strings.Contains(w.Body.String(), "不能读取") || strings.Contains(w.Body.String(), "另一个玩家") {
		t.Fatal(w.Code, w.Body.String())
	}
	var data struct {
		Memories []memory.Entry `json:"memories"`
		Mode     string         `json:"mode"`
	}
	if err = json.Unmarshal(w.Body.Bytes(), &data); err != nil || len(data.Memories) != 1 || data.Mode != "recent" {
		t.Fatal("wrong journal response", err)
	}
	for _, path := range []string{"?before=-1", "?q=" + strings.Repeat("a", 257)} {
		w = httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/api/player/memories"+path, nil))
		if w.Code != 400 {
			t.Fatal("invalid query accepted")
		}
	}
}
