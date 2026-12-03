package storage

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestOpenDatabaseAddsRepairProposalBindingsOnce(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")

	legacy, err := sql.Open("sqlite", filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.ExecContext(ctx, `
		CREATE TABLE repair_proposals (
			world_id TEXT NOT NULL,
			id TEXT NOT NULL,
			cart_id TEXT NOT NULL,
			payer_npc_id TEXT NOT NULL,
			worker_npc_id TEXT NOT NULL,
			price_coins INTEGER NOT NULL,
			material_count INTEGER NOT NULL,
			duration_minutes INTEGER NOT NULL,
			payer_confirmed INTEGER NOT NULL DEFAULT 0,
			worker_confirmed INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'proposed',
			repair_job_id TEXT,
			revision INTEGER NOT NULL DEFAULT 1,
			PRIMARY KEY (world_id, id)
		);
		INSERT INTO repair_proposals (
			world_id, id, cart_id, payer_npc_id, worker_npc_id,
			price_coins, material_count, duration_minutes
		) VALUES (
			'town-1', 'legacy', 'abandoned_cart', 'merchant', 'blacksmith',
			0, 3, 120
		);
	`)
	if err != nil {
		legacy.Close()
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	for attempt := 0; attempt < 2; attempt++ {
		db, err := OpenDatabase(ctx, path)
		if err != nil {
			t.Fatalf("open attempt %d: %v", attempt+1, err)
		}
		var methodID sql.NullString
		var methodRevision, needRevision sql.NullInt64
		var payerAuthorization, workerAuthorization bool
		err = db.QueryRowContext(ctx, `
			SELECT method_id, method_revision, need_revision,payer_execution_authorized,worker_execution_authorized
			FROM repair_proposals WHERE id = 'legacy'
		`).Scan(&methodID, &methodRevision, &needRevision, &payerAuthorization, &workerAuthorization)
		db.Close()
		if err != nil {
			t.Fatal(err)
		}
		if methodID.Valid || methodRevision.Valid || needRevision.Valid {
			t.Fatal("legacy proposal was silently assigned new bindings")
		}
		if payerAuthorization || workerAuthorization {
			t.Fatal("legacy quote silently authorized execution")
		}
	}
}
