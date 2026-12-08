package memory

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cybertown/internal/game/negotiation"
	"cybertown/internal/game/storage"
)

func fixture(t *testing.T) (*sql.DB, string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "game.db")
	db, err := storage.OpenDatabase(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = negotiation.InitDiscussion(ctx, db); err != nil {
		t.Fatal(err)
	}
	_, err = Init(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
CREATE TABLE npc_dialogue_turns(id INTEGER PRIMARY KEY,world_id TEXT,player_id TEXT,npc_id TEXT,input TEXT,reply TEXT,messages_json TEXT);
INSERT INTO worlds VALUES ('w','1348-05-01T08:00:00Z',1);
INSERT INTO scenes VALUES ('w','town','Town');
INSERT INTO players VALUES ('w','player','Henry','town','active',0,0,0,1);
INSERT INTO npcs VALUES ('w','merchant','Martin','merchant','p','b','town','attending_meeting',0,0,0,1);
INSERT INTO npcs VALUES ('w','blacksmith','Roland','blacksmith','p','b','town','attending_meeting',0,0,0,1);
INSERT INTO carts VALUES ('w','abandoned_cart','town',0,0,0,'damaged',100,1);
INSERT INTO repair_proposals(world_id,id,cart_id,payer_npc_id,worker_npc_id,price_coins,material_count,duration_minutes)
VALUES ('w','p','abandoned_cart','merchant','blacksmith',5,3,60);
INSERT INTO negotiations(world_id,id,player_id,cart_id,request_id,initial_proposal_id,initial_proposal_revision,current_proposal_id,current_proposal_revision,status)
VALUES ('w','n','player','abandoned_cart','r','p',1,'p',1,'discussing');
INSERT INTO negotiation_participants VALUES('w','n','merchant','accepted','arrived'),('w','n','blacksmith','accepted','arrived');
INSERT INTO npc_dialogue_turns VALUES (1,'w','player','merchant','我把运单给你了','我还没收到','private-thinking-secret');
INSERT INTO player_evidence(world_id,player_id,evidence_id,source_id) VALUES('w','player','cart_found','abandoned_cart');
INSERT INTO player_quests(world_id,player_id,quest_id,status) VALUES('w','player','missing_cart','completed');
INSERT INTO negotiation_events(world_id,id,negotiation_id,actor_kind,actor_id,type,negotiation_revision,text,status)
VALUES ('w','public','n','npc','merchant','proposal_response',1,'希望中午以前能用车','done'),
 ('w','private','n','director','town-director','director_plan',1,'private-director-secret','done'),
 ('w','pending','n','player','player','player_message',1,'pending-secret','pending');
INSERT INTO negotiation_discussion_data(world_id,event_id,kind,topic,payload_json,public)
VALUES ('w','public','speech','duration','{"secret":"private-budget"}',1),
 ('w','private','director','','{}',0),('w','pending','player','','{}',1);
INSERT INTO negotiation_event_receipts VALUES('w','n','public','merchant');
`)
	if err != nil {
		t.Fatal(err)
	}
	return db, path
}

func TestProjectionPermissionsAndRestart(t *testing.T) {
	db, path := fixture(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := Project(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	player := Scope{"w", "player", "player", "player"}
	merchant := Scope{"w", "player", "npc", "merchant"}
	blacksmith := Scope{"w", "player", "npc", "blacksmith"}
	for _, tc := range []struct {
		s     Scope
		count int
	}{{player, 4}, {merchant, 2}, {blacksmith, 0}, {Scope{"another", "player", "npc", "merchant"}, 0}, {Scope{"w", "another", "npc", "merchant"}, 0}} {
		entries, err := Recent(ctx, db, tc.s, 0, 20)
		if err != nil || len(entries) != tc.count {
			t.Fatalf("scope %+v: %d %v", tc.s, len(entries), err)
		}
		for _, e := range entries {
			if strings.Contains(e.Text, "secret") || strings.Contains(e.Text, "private-budget") {
				t.Fatal("private context leaked")
			}
		}
	}
	// Late legal delivery must be picked up despite the event being old.
	if _, err := db.Exec(`INSERT INTO negotiation_event_receipts VALUES('w','n','public','blacksmith')`); err != nil {
		t.Fatal(err)
	}
	if err := Project(ctx, db); err != nil {
		t.Fatal(err)
	}
	entries, err := Recent(ctx, db, blacksmith, 0, 20)
	if err != nil || len(entries) != 1 {
		t.Fatalf("late receipt: %v %v", entries, err)
	}
	ns, _ := Init(ctx, db)
	db.Close()
	reopened, err := storage.OpenDatabase(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	ns2, err := Init(ctx, reopened)
	if err != nil || ns2 != ns {
		t.Fatal("save namespace changed on restart")
	}
	if err := Project(ctx, reopened); err != nil {
		t.Fatal(err)
	}
	entries, err = Recent(ctx, reopened, player, 0, 2)
	if err != nil || len(entries) != 2 {
		t.Fatal(err)
	}
	older, err := Recent(ctx, reopened, player, entries[1].ID, 20)
	if err != nil || len(older) != 2 {
		t.Fatal("journal pagination failed", err)
	}
}

type fakeEmbed struct{ fail bool }

func (e *fakeEmbed) EmbedMemory(_ string, _ context.Context) ([]float32, error) {
	if e.fail {
		return nil, errors.New("offline")
	}
	return []float32{1, 0}, nil
}
func (e *fakeEmbed) EmbedQuery(s string, c context.Context) ([]float32, error) {
	return e.EmbedMemory(s, c)
}

type fakeIndex struct {
	ids    []int64
	writes []int64
	scope  Scope
	fail   bool
}

func (f *fakeIndex) Ensure(context.Context) error { return nil }
func (f *fakeIndex) Upsert(_ context.Context, e Entry, _ []float32) error {
	f.writes = append(f.writes, e.ID)
	if f.fail {
		return errors.New("offline")
	}
	return nil
}
func (f *fakeIndex) Search(_ context.Context, s Scope, _ []float32, _ int) ([]int64, error) {
	f.scope = s
	return f.ids, nil
}

func TestVectorRecallRevalidatesOwnershipAndFallback(t *testing.T) {
	db, _ := fixture(t)
	ctx := context.Background()
	if err := Project(ctx, db); err != nil {
		t.Fatal(err)
	}
	scope := Scope{"w", "player", "npc", "merchant"}
	own, _ := Recent(ctx, db, scope, 0, 20)
	other, _ := Recent(ctx, db, Scope{"w", "player", "player", "player"}, 0, 20)
	index := &fakeIndex{ids: []int64{other[0].ID, own[1].ID, own[1].ID, 99999}}
	embed := &fakeEmbed{}
	s := &Service{DB: db, Embedder: embed, Index: index, IndexKey: "test"}
	r, err := s.Recall(ctx, scope, "很久以前的运单", 6)
	if err != nil || r.Mode != "semantic" || len(r.Entries) != 1 || r.Entries[0].ID != own[1].ID || index.scope != scope {
		t.Fatalf("bad recall %+v %v", r, err)
	}
	embed.fail = true
	r, err = s.Recall(ctx, scope, "运单", 6)
	if err != nil || r.Mode != "recent" || len(r.Entries) != 2 {
		t.Fatal("offline recall failed", err)
	}
	if !strings.Contains(Prompt(r.Entries), "说过不等于做过") {
		t.Fatal("missing attribution rules")
	}
	if _, err = s.Recall(ctx, Scope{"w", "player", "player", "someone-else"}, "", 6); err == nil {
		t.Fatal("accepted invalid player scope")
	}
}

func TestIndexRetriesAreDurableAndIdempotent(t *testing.T) {
	db, _ := fixture(t)
	ctx := context.Background()
	if err := Project(ctx, db); err != nil {
		t.Fatal(err)
	}
	idx := &fakeIndex{fail: true}
	s := &Service{DB: db, Embedder: &fakeEmbed{}, Index: idx, IndexKey: "test"}
	if err := s.IndexBatch(ctx); err != nil {
		t.Fatal(err)
	}
	first := len(idx.writes)
	if first == 0 {
		t.Fatal("nothing indexed")
	}
	if err := s.IndexBatch(ctx); err != nil {
		t.Fatal(err)
	}
	if len(idx.writes) != first {
		t.Fatal("retry backoff ignored")
	}
	idx.fail = false
	db.Exec(`UPDATE game_memories SET retry_at=0`)
	if err := s.IndexBatch(ctx); err != nil {
		t.Fatal(err)
	}
	if len(idx.writes) != first*2 {
		t.Fatal("failed items not recovered")
	}
	if err := s.IndexBatch(ctx); err != nil {
		t.Fatal(err)
	}
	if len(idx.writes) != first*2 {
		t.Fatal("successful items reindexed")
	}
	// A model/index configuration change intentionally rebuilds vectors.
	s.IndexKey = "new-model"
	if err := s.IndexBatch(ctx); err != nil {
		t.Fatal(err)
	}
	if len(idx.writes) != first*3 {
		t.Fatal("changed model did not reindex")
	}
}

func TestQdrantFilterContainsAllScopeBoundaries(t *testing.T) {
	q := &QdrantIndex{Namespace: "save-1"}
	f := q.filter(Scope{"w", "p", "npc", "merchant"})
	if len(f.Must) != 5 {
		t.Fatal("incomplete vector filter")
	}
	expected := map[string]string{"store_id": "save-1", "world_id": "w", "player_id": "p", "owner_kind": "npc", "owner_id": "merchant"}
	for _, c := range f.Must {
		field := c.GetField()
		if expected[field.Key] != field.Match.GetKeyword() {
			t.Fatalf("bad filter %v", field)
		}
		delete(expected, field.Key)
	}
	if len(expected) > 0 {
		t.Fatal("missing filter fields")
	}
}

func TestIndexBatchRecordsSanitizedDiagnosticReason(t *testing.T) {
	db, _ := fixture(t)
	ctx := context.Background()
	if err := Project(ctx, db); err != nil {
		t.Fatal(err)
	}
	idx := &fakeIndex{fail: true}
	s := &Service{DB: db, Embedder: &fakeEmbed{}, Index: idx, IndexKey: "test"}
	if err := s.IndexBatch(ctx); err != nil {
		t.Fatal(err)
	}
	if s.LastIndexError != "upsert:qdrant_error" {
		t.Fatalf("expected sanitized upsert diagnostic, got %q", s.LastIndexError)
	}
}

type countingEmbed struct {
	fail  bool
	calls int
}

func (c *countingEmbed) EmbedMemory(_ string, _ context.Context) ([]float32, error) {
	c.calls++
	if c.fail {
		return nil, errors.New("offline")
	}
	return []float32{1, 0}, nil
}

func (c *countingEmbed) EmbedQuery(s string, ctx context.Context) ([]float32, error) {
	return c.EmbedMemory(s, ctx)
}

func TestRecallReadCircuitBreakerAndHalfOpenRecovery(t *testing.T) {
	db, _ := fixture(t)
	ctx := context.Background()
	if err := Project(ctx, db); err != nil {
		t.Fatal(err)
	}
	scope := Scope{"w", "player", "npc", "merchant"}
	emb := &countingEmbed{fail: true}
	idx := &fakeIndex{ids: []int64{1, 2, 3, 4}}
	s := &Service{
		DB:                     db,
		Embedder:               emb,
		Index:                  idx,
		RecallFailureThreshold: 3,
		RecallCooldown:         60 * time.Millisecond,
	}

	// 3 consecutive failures open the read breaker.
	for i := 0; i < 3; i++ {
		res, err := s.Recall(ctx, scope, "货车", 6)
		if err != nil || res.Mode != "recent" {
			t.Fatalf("expected recent fallback on fail %d, got %+v %v", i, res, err)
		}
	}
	if emb.calls != 3 {
		t.Fatalf("expected 3 external calls before opening, got %d", emb.calls)
	}

	// While open, Recall short-circuits directly to SQLite without calling Embedder.
	for i := 0; i < 5; i++ {
		res, err := s.Recall(ctx, scope, "货车", 6)
		if err != nil || res.Mode != "recent" {
			t.Fatalf("expected short-circuit recent fallback, got %+v %v", res, err)
		}
	}
	if emb.calls != 3 {
		t.Fatalf("open breaker still called external embedder: calls=%d", emb.calls)
	}

	// After cooldown, 1 half-open probe fails -> breaker re-opens.
	time.Sleep(75 * time.Millisecond)
	if res, err := s.Recall(ctx, scope, "货车", 6); err != nil || res.Mode != "recent" {
		t.Fatalf("half-open failed probe unexpected result: %+v %v", res, err)
	}
	if emb.calls != 4 {
		t.Fatalf("expected 1 half-open probe, got calls=%d", emb.calls)
	}
	if _, err := s.Recall(ctx, scope, "货车", 6); err != nil || emb.calls != 4 {
		t.Fatalf("expected breaker to re-open after failed probe, calls=%d", emb.calls)
	}

	// After next cooldown with healthy service, probe succeeds and closes breaker.
	emb.fail = false
	time.Sleep(75 * time.Millisecond)
	res, err := s.Recall(ctx, scope, "货车", 6)
	if err != nil || res.Mode != "semantic" || emb.calls != 5 {
		t.Fatalf("expected half-open recovery to semantic, got res=%+v err=%v calls=%d", res, err, emb.calls)
	}
	res, err = s.Recall(ctx, scope, "货车", 6)
	if err != nil || res.Mode != "semantic" || emb.calls != 6 {
		t.Fatalf("expected closed breaker to stay semantic, got res=%+v err=%v calls=%d", res, err, emb.calls)
	}
}
