package memory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"
)

type Embedder interface {
	EmbedMemory(string, context.Context) ([]float32, error)
	EmbedQuery(string, context.Context) ([]float32, error)
}

// VectorIndex implementations must filter by the full scope AND save namespace.
// Service independently rechecks every returned ID against SQLite.
type VectorIndex interface {
	Ensure(context.Context) error
	Upsert(context.Context, Entry, []float32) error
	Search(context.Context, Scope, []float32, int) ([]int64, error)
}

type Service struct {
	DB             *sql.DB
	Embedder       Embedder
	Index          VectorIndex
	IndexKey       string
	LastIndexError string
}

type Result struct {
	Entries []Entry `json:"memories"`
	Mode    string  `json:"mode"` // semantic or recent; never disguise fallback as search
}

func (s *Service) Recall(ctx context.Context, scope Scope, query string, limit int) (Result, error) {
	if !scope.valid() {
		return Result{}, fmt.Errorf("invalid memory scope")
	}
	if limit < 1 || limit > 30 {
		limit = 6
	}
	if query != "" && s.Index != nil && s.Embedder != nil {
		// One shared deadline bounds both external calls. Failure falls back to
		// SQLite without making an otherwise healthy chat fail.
		searchCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		vec, err := s.Embedder.EmbedQuery(query, searchCtx)
		var ids []int64
		if err == nil {
			ids, err = s.Index.Search(searchCtx, scope, vec, limit)
		}
		cancel()
		if err == nil {
			entries := make([]Entry, 0, limit)
			seen := map[int64]bool{}
			for _, id := range ids {
				if seen[id] || len(entries) >= limit {
					continue
				}
				seen[id] = true
				e, loadErr := scanEntry(s.DB.QueryRowContext(ctx, `SELECT `+columns+` FROM game_memories WHERE id=? AND world_id=? AND player_id=? AND owner_kind=? AND owner_id=?`, id, scope.WorldID, scope.PlayerID, scope.Kind, scope.OwnerID))
				if loadErr == sql.ErrNoRows {
					continue
				}
				if loadErr != nil {
					return Result{}, loadErr
				}
				entries = append(entries, e)
			}
			if len(entries) > 0 {
				return Result{Entries: entries, Mode: "semantic"}, nil
			}
		}
	}
	entries, err := Recent(ctx, s.DB, scope, 0, limit)
	return Result{Entries: entries, Mode: "recent"}, err
}

// IndexBatch does no network IO while holding SQLite rows or a transaction.
// Committed memories are an outbox: failed indexes retry with bounded backoff,
// successful upserts can safely repeat after a crash.
func (s *Service) IndexBatch(ctx context.Context) error {
	if s.Index == nil || s.Embedder == nil {
		return nil
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+columns+` FROM game_memories WHERE indexed_key<>? AND retry_at<=unixepoch() ORDER BY id LIMIT 8`, s.IndexKey)
	if err != nil {
		return err
	}
	var pending []Entry
	for rows.Next() {
		e, scanErr := scanEntry(rows)
		if scanErr != nil {
			rows.Close()
			return scanErr
		}
		pending = append(pending, e)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(pending) == 0 {
		return nil
	}
	ensureCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	err = s.Index.Ensure(ensureCtx)
	cancel()
	if err != nil {
		return err
	}
	s.LastIndexError = ""
	for _, e := range pending {
		itemCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		stage := "embed"
		vec, indexErr := s.Embedder.EmbedMemory(e.Text, itemCtx)
		if indexErr == nil {
			stage = "upsert"
			indexErr = s.Index.Upsert(itemCtx, e, vec)
		}
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if indexErr != nil {
			reason := classifyIndexError(stage, indexErr)
			s.LastIndexError = reason
			_, err = s.DB.ExecContext(ctx, `UPDATE game_memories SET attempts=MIN(attempts+1,8),retry_at=unixepoch()+MIN(300,5*(1<<MIN(attempts,6))) WHERE id=?`, e.ID)
			if err != nil {
				return err
			}
			// Do not log API errors containing provider payloads or personal text.
			log.Printf("memory indexing deferred id=%d reason=%s", e.ID, reason)
			continue
		}
		_, err = s.DB.ExecContext(ctx, `UPDATE game_memories SET indexed_key=?,attempts=0,retry_at=0 WHERE id=?`, s.IndexKey, e.ID)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) Run(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	var nextIndex time.Time
	var lastLog time.Time
	for {
		batchCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := Project(batchCtx, s.DB)
		cancel()
		if err != nil && ctx.Err() == nil && time.Since(lastLog) > time.Minute {
			log.Printf("memory source projection deferred: %v", err)
			lastLog = time.Now()
		}
		if time.Now().After(nextIndex) {
			if err := s.IndexBatch(ctx); err != nil && ctx.Err() == nil {
				nextIndex = time.Now().Add(30 * time.Second)
				log.Printf("memory vector index unavailable; using SQLite history")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

var embeddingStatusPattern = regexp.MustCompile(`status=(\d+)`)

func classifyIndexError(stage string, err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return stage + ":deadline_exceeded"
	}
	msg := err.Error()
	if m := embeddingStatusPattern.FindStringSubmatch(msg); len(m) == 2 {
		return stage + ":status=" + m[1]
	}
	switch {
	case strings.Contains(msg, "unexpected embedding dimension"):
		return stage + ":unexpected_dimension"
	case strings.Contains(msg, "returned an empty embedding"):
		return stage + ":empty_embedding"
	case strings.Contains(msg, "invalid memory vector"):
		return stage + ":invalid_vector"
	case strings.Contains(msg, "connection refused"):
		return stage + ":connection_refused"
	case strings.Contains(msg, "no such host"):
		return stage + ":dns_error"
	case strings.Contains(msg, "tls:"):
		return stage + ":tls_error"
	case stage == "embed":
		return "embed:request_error"
	default:
		return stage + ":qdrant_error"
	}
}
