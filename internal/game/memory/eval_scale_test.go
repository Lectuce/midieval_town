package memory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cybertown/internal/game/negotiation"
	"cybertown/internal/game/storage"
)

type scaleEmbedder struct {
	delay time.Duration
	fail  func() error
}

func (e *scaleEmbedder) EmbedMemory(_ string, ctx context.Context) ([]float32, error) {
	if e.delay > 0 {
		select {
		case <-time.After(e.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if e.fail != nil {
		if err := e.fail(); err != nil {
			return nil, err
		}
	}
	return []float32{0.1, 0.2, 0.3}, nil
}

func (e *scaleEmbedder) EmbedQuery(text string, ctx context.Context) ([]float32, error) {
	return e.EmbedMemory(text, ctx)
}

type scaleVectorIndex struct {
	mu           sync.RWMutex
	delay        time.Duration
	injectLeakID int64
	validIDs     []int64
	searchFail   func(context.Context) error
	upsertFail   func(id int64) error
}

func (v *scaleVectorIndex) Ensure(context.Context) error { return nil }

func (v *scaleVectorIndex) Upsert(ctx context.Context, e Entry, _ []float32) error {
	if v.upsertFail != nil {
		if err := v.upsertFail(e.ID); err != nil {
			return err
		}
	}
	v.mu.Lock()
	v.validIDs = append(v.validIDs, e.ID)
	v.mu.Unlock()
	return nil
}

func (v *scaleVectorIndex) Search(ctx context.Context, _ Scope, _ []float32, limit int) ([]int64, error) {
	if v.delay > 0 {
		select {
		case <-time.After(v.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if v.searchFail != nil {
		if err := v.searchFail(ctx); err != nil {
			return nil, err
		}
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	out := make([]int64, 0, limit)
	// Always inject one cross-owner ID first to verify SQLite ownership recheck filters it out.
	if v.injectLeakID > 0 {
		out = append(out, v.injectLeakID)
	}
	for i := len(v.validIDs) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, v.validIDs[i])
	}
	return out, nil
}

func percentileMs(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[int(float64(len(sorted)-1)*p)]
}

func seedScaleMemoryDB(t *testing.T, totalRows int) *sql.DB {
	t.Helper()
	ctx := context.Background()
	db, err := storage.OpenDatabase(ctx, filepath.Join(t.TempDir(), "memory_scale.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = negotiation.InitDiscussion(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err = Init(ctx, db); err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `
		CREATE TABLE npc_dialogue_turns(id INTEGER PRIMARY KEY, world_id TEXT, player_id TEXT, npc_id TEXT, input TEXT, reply TEXT, messages_json TEXT);
		INSERT INTO worlds VALUES ('w', '1348-05-01T08:00:00Z', 1);
		INSERT INTO scenes VALUES ('w', 'town', 'Town');
		INSERT INTO players VALUES ('w', 'player', 'Henry', 'town', 'active', 0, 0, 0, 1);
		INSERT INTO players VALUES ('w', 'other-player', 'Guest', 'town', 'active', 0, 0, 0, 1);
		INSERT INTO npcs VALUES ('w', 'merchant', 'Martin', 'merchant', 'p', 'b', 'town', 'idle', 0, 0, 0, 1);
		INSERT INTO npcs VALUES ('w', 'blacksmith', 'Roland', 'blacksmith', 'p', 'b', 'town', 'idle', 0, 0, 0, 1);
		INSERT INTO npcs VALUES ('w', 'guard', 'Guard', 'guard', 'p', 'b', 'town', 'idle', 0, 0, 0, 1);
	`)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO npc_dialogue_turns(id, world_id, player_id, npc_id, input, reply, messages_json) VALUES (?, 'w', ?, ?, ?, ?, '[]')`)
	if err != nil {
		t.Fatal(err)
	}
	npcs := []string{"merchant", "blacksmith", "guard"}
	for i := 1; i <= totalRows; i++ {
		pl := "player"
		if i%10 == 0 {
			pl = "other-player"
		}
		npcID := npcs[i%len(npcs)]
		if _, err := stmt.ExecContext(ctx, i, pl, npcID, fmt.Sprintf("第%d轮询问货车和维修", i), fmt.Sprintf("第%d轮回应：按约定处理", i)); err != nil {
			t.Fatal(err)
		}
	}
	stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestMemoryScaleDegradationAndOutboxEval(t *testing.T) {
	ctx := context.Background()
	corpusSize := 1200
	queryScale := 3
	if testing.Short() {
		corpusSize = 600
		queryScale = 1
	}
	db := seedScaleMemoryDB(t, corpusSize)

	// 1. Project all 600 dialogue turns in production batches (64/batch per source).
	projStart := time.Now()
	batches := 0
	for {
		var before int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM game_memories`).Scan(&before); err != nil {
			t.Fatal(err)
		}
		if err := Project(ctx, db); err != nil {
			t.Fatal(err)
		}
		batches++
		var after int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM game_memories`).Scan(&after); err != nil {
			t.Fatal(err)
		}
		if after == before {
			break
		}
	}
	projElapsedMs := float64(time.Since(projStart).Microseconds()) / 1000.0

	var totalMemories int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM game_memories`).Scan(&totalMemories); err != nil {
		t.Fatal(err)
	}

	// Find one unauthorized entry ID (belonging to other-player) to inject as a simulated vector leak.
	var leakID int64
	if err := db.QueryRowContext(ctx, `SELECT id FROM game_memories WHERE player_id='other-player' LIMIT 1`).Scan(&leakID); err != nil {
		t.Fatal(err)
	}

	// Collect valid merchant IDs for player.
	rows, err := db.QueryContext(ctx, `SELECT id FROM game_memories WHERE world_id='w' AND player_id='player' AND owner_kind='npc' AND owner_id='merchant'`)
	if err != nil {
		t.Fatal(err)
	}
	var merchantIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		merchantIDs = append(merchantIDs, id)
	}
	rows.Close()

	// 2. Measure Outbox IndexBatch under 30% transient failure + backoff recovery on first 64 entries.
	rng := rand.New(rand.NewSource(20261208))
	var injectUpsertFail atomic.Bool
	injectUpsertFail.Store(true)
	var deferredCount atomic.Int64
	idx := &scaleVectorIndex{
		injectLeakID: leakID,
		validIDs:     merchantIDs,
		upsertFail: func(id int64) error {
			if injectUpsertFail.Load() && rng.Float64() < 0.30 {
				deferredCount.Add(1)
				return errors.New("connection refused")
			}
			return nil
		},
	}
	svc := &Service{DB: db, Embedder: &scaleEmbedder{}, Index: idx, IndexKey: "eval-key-v1"}
	for pass := 0; pass < 8; pass++ {
		if err := svc.IndexBatch(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var indexedPass1, deferredPass1 int
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM game_memories WHERE indexed_key='eval-key-v1'`).Scan(&indexedPass1)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM game_memories WHERE attempts>0 AND retry_at>0`).Scan(&deferredPass1)

	// Simulate backoff window elapsing and Qdrant recovering.
	injectUpsertFail.Store(false)
	if _, err := db.ExecContext(ctx, `UPDATE game_memories SET retry_at=0 WHERE attempts>0`); err != nil {
		t.Fatal(err)
	}
	for pass := 0; pass < 4; pass++ {
		if err := svc.IndexBatch(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var recoveredCount int
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM game_memories WHERE indexed_key='eval-key-v1'`).Scan(&recoveredCount)

	// 3. Measure 300 pure SQLite Recent fallback queries across 2400+ rows (100 in -short).
	recentCount := 100 * queryScale
	merchantScope := Scope{WorldID: "w", PlayerID: "player", Kind: "npc", OwnerID: "merchant"}
	sqliteSamplesMs := make([]float64, 0, recentCount)
	var sqliteTotal time.Duration
	for i := 0; i < recentCount; i++ {
		t0 := time.Now()
		entries, err := Recent(ctx, db, merchantScope, 0, 6)
		elapsed := time.Since(t0)
		sqliteTotal += elapsed
		dt := float64(elapsed.Microseconds()) / 1000.0
		if err != nil || len(entries) != 6 {
			t.Fatalf("recent query %d failed: len=%d err=%v", i, len(entries), err)
		}
		sqliteSamplesMs = append(sqliteSamplesMs, dt)
	}

	// 4. Measure 300 Recall queries with 20% injected vector failures (45 connection errors + 15 real 3s timeout cutoffs).
	healthyTarget := 80 * queryScale
	connErrTarget := 15 * queryScale
	timeoutTarget := 5 * queryScale
	var modeErr atomic.Int32 // 0=ok, 1=conn_err, 2=timeout_hang
	idx.searchFail = func(searchCtx context.Context) error {
		switch modeErr.Load() {
		case 1:
			return errors.New("qdrant unavailable")
		case 2:
			select {
			case <-time.After(3500 * time.Millisecond):
				return nil
			case <-searchCtx.Done():
				return searchCtx.Err()
			}
		default:
			return nil
		}
	}

	var (
		semanticCount int
		fallbackCount int
		leakBlocked   int
		healthyMs     []float64
		connErrMs     []float64
		timeoutMs     []float64
	)

	// Healthy semantic recalls (with unauthorized leak ID injected by VectorIndex -> filtered by SQLite recheck).
	modeErr.Store(0)
	for i := 0; i < healthyTarget; i++ {
		t0 := time.Now()
		res, err := svc.Recall(ctx, merchantScope, fmt.Sprintf("货车维修报价 %d", i), 6)
		dt := float64(time.Since(t0).Microseconds()) / 1000.0
		if err != nil || res.Mode != "semantic" {
			t.Fatalf("healthy recall %d failed: mode=%s err=%v", i, res.Mode, err)
		}
		for _, e := range res.Entries {
			if e.PlayerID != "player" || e.OwnerID != "merchant" {
				t.Fatalf("cross-scope leak escaped SQLite recheck: %+v", e)
			}
		}
		leakBlocked++
		semanticCount++
		healthyMs = append(healthyMs, dt)
	}

	// Immediate vector/embedding connection errors -> fallback to SQLite "recent".
	modeErr.Store(1)
	var connErrTotal time.Duration
	for i := 0; i < connErrTarget; i++ {
		t0 := time.Now()
		res, err := svc.Recall(ctx, merchantScope, "备用降级查询", 6)
		elapsed := time.Since(t0)
		connErrTotal += elapsed
		dt := float64(elapsed.Microseconds()) / 1000.0
		if err != nil || res.Mode != "recent" || len(res.Entries) != 6 {
			t.Fatalf("conn-error fallback %d failed: mode=%s len=%d err=%v", i, res.Mode, len(res.Entries), err)
		}
		fallbackCount++
		connErrMs = append(connErrMs, dt)
	}

	// Real 3s timeout cutoffs run concurrently (wall clock ~3s) -> fallback to SQLite "recent".
	svc.resetRecallBreaker()
	modeErr.Store(2)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for i := 0; i < timeoutTarget; i++ {
		wg.Add(1)
		go func(q int) {
			defer wg.Done()
			t0 := time.Now()
			res, err := svc.Recall(ctx, merchantScope, fmt.Sprintf("超时查询 %d", q), 6)
			dt := float64(time.Since(t0).Microseconds()) / 1000.0
			if err != nil || res.Mode != "recent" || len(res.Entries) != 6 {
				t.Errorf("timeout fallback %d failed: mode=%s len=%d err=%v", q, res.Mode, len(res.Entries), err)
				return
			}
			mu.Lock()
			fallbackCount++
			timeoutMs = append(timeoutMs, dt)
			mu.Unlock()
		}(i)
	}
	wg.Wait()

	sort.Float64s(sqliteSamplesMs)
	sort.Float64s(healthyMs)
	sort.Float64s(connErrMs)
	sort.Float64s(timeoutMs)

	sqliteAvgMs := float64(sqliteTotal.Microseconds()) / 1000.0 / float64(recentCount)
	connErrAvgMs := float64(connErrTotal.Microseconds()) / 1000.0 / float64(connErrTarget)
	t.Logf("RESUME_METRICS_MEMORY corpus_turns=%d projected=%d project_batches=%d project_ms=%.2f sqlite_recent_avg_ms=%.3f sqlite_recent_p95_ms=%.2f semantic_recheck_p50_ms=%.2f semantic_recheck_p95_ms=%.2f conn_fallback_avg_ms=%.3f timeout_cutoff_p50_ms=%.2f queries=%d semantic_ok=%d fallback_ok=%d leak_filtered=%d/%d outbox_deferred=%d outbox_recovered=%d",
		corpusSize, totalMemories, batches, projElapsedMs,
		sqliteAvgMs, percentileMs(sqliteSamplesMs, 0.95),
		percentileMs(healthyMs, 0.50), percentileMs(healthyMs, 0.95),
		connErrAvgMs, percentileMs(timeoutMs, 0.50),
		semanticCount+fallbackCount, semanticCount, fallbackCount, leakBlocked, healthyTarget, deferredPass1, recoveredCount)
}
