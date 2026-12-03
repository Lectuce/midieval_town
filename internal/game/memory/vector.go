package memory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"strings"

	"cybertown/internal/agent/config"
	"cybertown/internal/agent/embedding"
	"cybertown/internal/agent/memstore"
	"github.com/qdrant/go-client/qdrant"
)

// QdrantIndex reuses the existing client and embedder but uses a separate
// collection and mandatory ownership filters, unlike the CLI's global memory.
type QdrantIndex struct {
	Store     *memstore.VectorStore
	Namespace string
	Dimension uint64
}

func (q *QdrantIndex) Ensure(ctx context.Context) error {
	exists, err := q.Store.Client.CollectionExists(ctx, q.Store.Collecion)
	if err != nil || exists {
		return err
	}
	return q.Store.Client.CreateCollection(ctx, &qdrant.CreateCollection{
		CollectionName: q.Store.Collecion,
		VectorsConfig:  qdrant.NewVectorsConfig(&qdrant.VectorParams{Size: q.Dimension, Distance: qdrant.Distance_Cosine}),
	})
}

func (q *QdrantIndex) Upsert(ctx context.Context, e Entry, vector []float32) error {
	if !e.Scope.valid() || len(vector) != int(q.Dimension) {
		return fmt.Errorf("invalid memory vector")
	}
	h := sha256.Sum256([]byte(fmt.Sprintf("%s/%d", q.Namespace, e.ID)))
	id := fmt.Sprintf("%x-%x-%x-%x-%x", h[:4], h[4:6], h[6:8], h[8:10], h[10:16])
	_, err := q.Store.Client.Upsert(ctx, &qdrant.UpsertPoints{
		CollectionName: q.Store.Collecion, Wait: qdrant.PtrOf(true),
		Points: []*qdrant.PointStruct{{Id: qdrant.NewIDUUID(id), Vectors: qdrant.NewVectorsDense(vector),
			Payload: qdrant.NewValueMap(map[string]any{
				"store_id": q.Namespace, "memory_id": strconv.FormatInt(e.ID, 10),
				"world_id": e.WorldID, "player_id": e.PlayerID, "owner_kind": e.Kind, "owner_id": e.OwnerID,
			})}},
	})
	return err
}

func (q *QdrantIndex) filter(s Scope) *qdrant.Filter {
	return &qdrant.Filter{Must: []*qdrant.Condition{
		qdrant.NewMatchKeyword("store_id", q.Namespace),
		qdrant.NewMatchKeyword("world_id", s.WorldID), qdrant.NewMatchKeyword("player_id", s.PlayerID),
		qdrant.NewMatchKeyword("owner_kind", s.Kind), qdrant.NewMatchKeyword("owner_id", s.OwnerID),
	}}
}

func (q *QdrantIndex) Search(ctx context.Context, s Scope, vector []float32, limit int) ([]int64, error) {
	if !s.valid() || len(vector) != int(q.Dimension) || limit < 1 || limit > 30 {
		return nil, fmt.Errorf("invalid memory query")
	}
	points, err := q.Store.Client.Query(ctx, &qdrant.QueryPoints{
		CollectionName: q.Store.Collecion, Query: qdrant.NewQueryDense(vector), Filter: q.filter(s),
		Limit: qdrant.PtrOf(uint64(limit)), WithPayload: qdrant.NewWithPayload(true),
	})
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(points))
	for _, p := range points {
		id, err := strconv.ParseInt(p.Payload["memory_id"].GetStringValue(), 10, 64)
		if err == nil {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// NewFromEnv always enables persistent SQLite experiences. Semantic recall is
// opt-in; its unavailable network services never prevent game startup.
func NewFromEnv(ctx context.Context, db *sql.DB) (*Service, func(), error) {
	namespace, err := Init(ctx, db)
	if err != nil {
		return nil, nil, err
	}
	s := &Service{DB: db}
	closeFn := func() {}
	enabled := strings.TrimSpace(os.Getenv("GAME_MEMORY_VECTOR_ENABLED"))
	if enabled == "" || enabled == "false" || enabled == "0" {
		return s, closeFn, nil
	}
	if enabled != "true" && enabled != "1" {
		return nil, nil, fmt.Errorf("GAME_MEMORY_VECTOR_ENABLED must be true or false")
	}
	cfg := config.EmbeddingConfig
	if key := os.Getenv("EMBEDDING_API_KEY"); key != "" {
		cfg.APIKey = key
	}
	if cfg.Model == "" || cfg.BaseURL == "" || cfg.APIKey == "" {
		return nil, nil, fmt.Errorf("vector memory requires EMBEDDING_MODEL, EMBEDDING_BASE_URL and EMBEDDING_API_KEY (or existing API_KEY)")
	}
	host := os.Getenv("GAME_MEMORY_QDRANT_HOST")
	if host == "" {
		host = "127.0.0.1"
	}
	port := 6334
	if raw := os.Getenv("GAME_MEMORY_QDRANT_PORT"); raw != "" {
		port, err = strconv.Atoi(raw)
		if err != nil || port < 1 || port > 65535 {
			return nil, nil, fmt.Errorf("invalid GAME_MEMORY_QDRANT_PORT")
		}
	}
	base := os.Getenv("GAME_MEMORY_COLLECTION")
	if base == "" {
		base = "cybertown_memories_v1"
	}
	h := sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%d", cfg.BaseURL, cfg.Model, cfg.Dimension)))
	collection := fmt.Sprintf("%s_%x", base, h[:6])
	store, err := memstore.NewQdrantClient(host, port, collection)
	if err != nil {
		return nil, nil, err
	}
	s.Embedder, err = embedding.NewEmbedder(cfg, nil)
	if err != nil {
		store.Client.Close()
		return nil, nil, err
	}
	s.Index = &QdrantIndex{Store: store, Namespace: namespace, Dimension: cfg.Dimension}
	s.IndexKey = fmt.Sprintf("%s/%d/%s", host, port, collection)
	return s, func() { _ = store.Client.Close() }, nil
}
