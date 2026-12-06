package storage

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

const schemaSQL = `
CREATE TABLE IF NOT EXISTS worlds (
	id TEXT PRIMARY KEY NOT NULL,
	game_time TEXT NOT NULL,
	revision INTEGER NOT NULL CHECK (revision >= 1)
);

CREATE TABLE IF NOT EXISTS scenes (
	world_id TEXT NOT NULL,
	id TEXT NOT NULL,
	name TEXT NOT NULL,

	PRIMARY KEY (world_id, id),
	FOREIGN KEY (world_id) REFERENCES worlds(id)
);

CREATE TABLE IF NOT EXISTS players (
	world_id TEXT NOT NULL,
	id TEXT NOT NULL,
	name TEXT NOT NULL,
	scene_id TEXT NOT NULL,
	status TEXT NOT NULL,
	position_x REAL NOT NULL,
	position_y REAL NOT NULL,
	floor INTEGER NOT NULL CHECK (floor BETWEEN 0 AND 3),
	revision INTEGER NOT NULL CHECK (revision >= 1),

	PRIMARY KEY (world_id, id),
	FOREIGN KEY (world_id, scene_id)
		REFERENCES scenes(world_id, id)
);

CREATE TABLE IF NOT EXISTS npcs (
	world_id TEXT NOT NULL,
	id TEXT NOT NULL,
	name TEXT NOT NULL,
	role TEXT NOT NULL,
	persona TEXT NOT NULL,
	background TEXT NOT NULL,
	scene_id TEXT NOT NULL,
	current_activity TEXT NOT NULL,
	position_x REAL NOT NULL,
	position_y REAL NOT NULL,
	floor INTEGER NOT NULL CHECK (floor BETWEEN 0 AND 3),
	revision INTEGER NOT NULL CHECK (revision >= 1),

	PRIMARY KEY (world_id, id),
	FOREIGN KEY (world_id, scene_id)
		REFERENCES scenes(world_id, id)
);

CREATE TABLE IF NOT EXISTS player_quests (
	world_id TEXT NOT NULL,
	player_id TEXT NOT NULL,
	quest_id TEXT NOT NULL,
	status TEXT NOT NULL
		CHECK (status IN ('active', 'completed')),
	revision INTEGER NOT NULL DEFAULT 1
		CHECK (revision >= 1),

	PRIMARY KEY (world_id, player_id, quest_id),

	FOREIGN KEY (world_id, player_id)
		REFERENCES players(world_id, id)
);

CREATE TABLE IF NOT EXISTS player_evidence (
    world_id TEXT NOT NULL,
    player_id TEXT NOT NULL,
    evidence_id TEXT NOT NULL,
    source_id TEXT NOT NULL,
    discovered_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,

    PRIMARY KEY (world_id, player_id, evidence_id),

    FOREIGN KEY (world_id, player_id)
        REFERENCES players(world_id, id)
);

CREATE TABLE IF NOT EXISTS player_inventory (
    world_id TEXT NOT NULL,
    player_id TEXT NOT NULL,
    item_id TEXT NOT NULL,
    quantity INTEGER NOT NULL
        CHECK (typeof(quantity) = 'integer' AND quantity >= 0),

    PRIMARY KEY (world_id, player_id, item_id),

    FOREIGN KEY (world_id, player_id)
        REFERENCES players(world_id, id)
);

CREATE TABLE IF NOT EXISTS player_item_claims (
    world_id TEXT NOT NULL,
    player_id TEXT NOT NULL,
    source_id TEXT NOT NULL,
    item_id TEXT NOT NULL,
    quantity INTEGER NOT NULL
        CHECK (typeof(quantity) = 'integer' AND quantity > 0),
    claimed_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,

    PRIMARY KEY (world_id, player_id, source_id, item_id),

    FOREIGN KEY (world_id, player_id)
        REFERENCES players(world_id, id)
);

CREATE TABLE IF NOT EXISTS carts (
	world_id TEXT NOT NULL,
	id TEXT NOT NULL,
	scene_id TEXT NOT NULL,
	position_x REAL NOT NULL,
	position_y REAL NOT NULL,
	floor INTEGER NOT NULL CHECK (floor BETWEEN 0 AND 3),

	repair_status TEXT NOT NULL
		CHECK (repair_status IN ('damaged', 'repairing', 'ready')),

	capacity_kg INTEGER NOT NULL
		CHECK (typeof(capacity_kg) = 'integer' AND capacity_kg > 0),

	revision INTEGER NOT NULL DEFAULT 1
		CHECK (revision >= 1),

	PRIMARY KEY (world_id, id),

	FOREIGN KEY (world_id, scene_id)
		REFERENCES scenes(world_id, id)
);

CREATE TABLE IF NOT EXISTS cargo_stocks (
	world_id TEXT NOT NULL,
	location_id TEXT NOT NULL,
	item_id TEXT NOT NULL,

	quantity_kg INTEGER NOT NULL
		CHECK (typeof(quantity_kg) = 'integer' AND quantity_kg >= 0),

	revision INTEGER NOT NULL DEFAULT 1
		CHECK (revision >= 1),

	PRIMARY KEY (world_id, location_id, item_id),

	FOREIGN KEY (world_id)
		REFERENCES worlds(id)
);

CREATE TABLE IF NOT EXISTS repair_jobs (
	world_id TEXT NOT NULL,
	id TEXT NOT NULL,
	cart_id TEXT NOT NULL,
	worker_npc_id TEXT NOT NULL,

	status TEXT NOT NULL
		CHECK (status IN ('running', 'completed', 'cancelled')),

	started_at TEXT NOT NULL,
	finish_at TEXT NOT NULL,

	revision INTEGER NOT NULL DEFAULT 1
		CHECK (revision >= 1),

	PRIMARY KEY (world_id, id),

	FOREIGN KEY (world_id, cart_id)
		REFERENCES carts(world_id, id),

	FOREIGN KEY (world_id, worker_npc_id)
		REFERENCES npcs(world_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_repair_jobs_running_cart
	ON repair_jobs(world_id, cart_id)
	WHERE status = 'running';

CREATE UNIQUE INDEX IF NOT EXISTS idx_repair_jobs_running_worker
	ON repair_jobs(world_id, worker_npc_id)
	WHERE status = 'running';

CREATE TABLE IF NOT EXISTS npc_inventory (
	world_id TEXT NOT NULL,
	npc_id TEXT NOT NULL,
	item_id TEXT NOT NULL,

	quantity INTEGER NOT NULL
		CHECK (typeof(quantity) = 'integer' AND quantity >= 0),

	revision INTEGER NOT NULL DEFAULT 1
		CHECK (revision >= 1),

	PRIMARY KEY (world_id, npc_id, item_id),

	FOREIGN KEY (world_id, npc_id)
		REFERENCES npcs(world_id, id)
);

CREATE TABLE IF NOT EXISTS repair_proposals (
	world_id TEXT NOT NULL,
	id TEXT NOT NULL,
	cart_id TEXT NOT NULL,

	payer_npc_id TEXT NOT NULL,
	worker_npc_id TEXT NOT NULL,
	method_id TEXT,
	method_revision INTEGER CHECK (method_revision IS NULL OR method_revision >= 1),
	need_revision INTEGER CHECK (need_revision IS NULL OR need_revision >= 1),

	price_coins INTEGER NOT NULL
		CHECK (typeof(price_coins) = 'integer' AND price_coins >= 0),

	material_count INTEGER NOT NULL
		CHECK (typeof(material_count) = 'integer' AND material_count > 0),

	duration_minutes INTEGER NOT NULL
		CHECK (
			typeof(duration_minutes) = 'integer'
			AND duration_minutes BETWEEN 1 AND 1440
		),

	payer_confirmed INTEGER NOT NULL DEFAULT 0
		CHECK (payer_confirmed IN (0, 1)),

	worker_confirmed INTEGER NOT NULL DEFAULT 0
		CHECK (worker_confirmed IN (0, 1)),

	status TEXT NOT NULL DEFAULT 'proposed'
		CHECK (
			status IN ('proposed', 'confirmed', 'executed', 'cancelled')
		),

	repair_job_id TEXT,

	revision INTEGER NOT NULL DEFAULT 1
		CHECK (revision >= 1),

	PRIMARY KEY (world_id, id),

	CHECK (payer_npc_id <> worker_npc_id),

	CHECK (
		(method_id IS NULL AND method_revision IS NULL AND need_revision IS NULL)
		OR (method_id IS NOT NULL AND length(trim(method_id)) > 0
			AND method_revision IS NOT NULL AND need_revision IS NOT NULL)
	),

	CHECK (
		status NOT IN ('confirmed', 'executed')
		OR (payer_confirmed = 1 AND worker_confirmed = 1)
	),

	CHECK (
		(status = 'executed' AND repair_job_id IS NOT NULL)
		OR (status <> 'executed' AND repair_job_id IS NULL)
	),

	FOREIGN KEY (world_id, cart_id)
		REFERENCES carts(world_id, id),

	FOREIGN KEY (world_id, payer_npc_id)
		REFERENCES npcs(world_id, id),

	FOREIGN KEY (world_id, worker_npc_id)
		REFERENCES npcs(world_id, id),

	FOREIGN KEY (world_id, repair_job_id)
		REFERENCES repair_jobs(world_id, id)
);


CREATE TABLE IF NOT EXISTS transport_jobs (
	world_id TEXT NOT NULL,
	id TEXT NOT NULL,
	cart_id TEXT NOT NULL,

	from_location_id TEXT NOT NULL,
	to_location_id TEXT NOT NULL,

	destination_scene_id TEXT NOT NULL,
	destination_x REAL NOT NULL,
	destination_y REAL NOT NULL,
	destination_floor INTEGER NOT NULL
		CHECK (destination_floor BETWEEN 0 AND 3),

	cargo_kg INTEGER NOT NULL
		CHECK (typeof(cargo_kg) = 'integer' AND cargo_kg > 0),

	status TEXT NOT NULL
		CHECK (status IN ('in_transit', 'arrived')),

	started_at TEXT NOT NULL,
	arrive_at TEXT NOT NULL,

	revision INTEGER NOT NULL DEFAULT 1
		CHECK (revision >= 1),

	PRIMARY KEY (world_id, id),

	FOREIGN KEY (world_id, cart_id)
		REFERENCES carts(world_id, id),

	FOREIGN KEY (world_id, destination_scene_id)
		REFERENCES scenes(world_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_transport_jobs_active_cart
	ON transport_jobs(world_id, cart_id)
	WHERE status = 'in_transit';


CREATE TABLE IF NOT EXISTS repair_proposal_deliveries (
    world_id TEXT NOT NULL,
    proposal_id TEXT NOT NULL,
    player_id TEXT NOT NULL,
    recipient_npc_id TEXT NOT NULL,
    source_turn_id TEXT NOT NULL,

    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    received_at TEXT,

    PRIMARY KEY (
        world_id, proposal_id, player_id, recipient_npc_id
    ),

    FOREIGN KEY (world_id, proposal_id)
        REFERENCES repair_proposals(world_id, id),

    FOREIGN KEY (world_id, player_id)
        REFERENCES players(world_id, id),

    FOREIGN KEY (world_id, recipient_npc_id)
        REFERENCES npcs(world_id, id)
);



CREATE TABLE IF NOT EXISTS repair_coordination_events (
    world_id TEXT NOT NULL,
    id TEXT NOT NULL,
    proposal_id TEXT NOT NULL,
    proposal_revision INTEGER NOT NULL,

    player_id TEXT NOT NULL,
    actor_npc_id TEXT NOT NULL,
    recipient_npc_id TEXT NOT NULL,
    source_turn_id TEXT NOT NULL,

    decision TEXT NOT NULL
        CHECK (decision IN ('reject', 'request_revision')),
    reason TEXT NOT NULL,

    status TEXT NOT NULL CHECK (
        status IN (
            'pending', 'processing', 'delivered',
            'waiting', 'blocked', 'failed',
            'stale', 'superseded'
        )
    ),

    attempts INTEGER NOT NULL DEFAULT 0,
    plan_action TEXT NOT NULL DEFAULT '',
    plan_reason TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),

    PRIMARY KEY (world_id, id),

    FOREIGN KEY (world_id, proposal_id)
        REFERENCES repair_proposals(world_id, id),

    FOREIGN KEY (world_id, player_id)
        REFERENCES players(world_id, id),

    FOREIGN KEY (world_id, actor_npc_id)
        REFERENCES npcs(world_id, id),

    FOREIGN KEY (world_id, recipient_npc_id)
        REFERENCES npcs(world_id, id)
);

	CREATE INDEX IF NOT EXISTS idx_repair_coordination_pending
		ON repair_coordination_events(status, created_at);


CREATE TABLE IF NOT EXISTS negotiations (
    world_id TEXT NOT NULL,
    id TEXT NOT NULL,
    player_id TEXT NOT NULL,
    cart_id TEXT NOT NULL,
    request_id TEXT NOT NULL,
    initial_proposal_id TEXT NOT NULL,
    initial_proposal_revision INTEGER NOT NULL CHECK (initial_proposal_revision >= 1),
    current_proposal_id TEXT NOT NULL,
    current_proposal_revision INTEGER NOT NULL CHECK (current_proposal_revision >= 1),
    status TEXT NOT NULL DEFAULT 'inviting' CHECK (status IN (
        'inviting', 'travelling', 'discussing',
        'agreed', 'blocked', 'cancelled', 'failed'
    )),
    next_actor_id TEXT,
    round_count INTEGER NOT NULL DEFAULT 0 CHECK (round_count >= 0),
    director_calls INTEGER NOT NULL DEFAULT 0 CHECK (director_calls >= 0),
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision >= 1),
    end_reason TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),

    PRIMARY KEY (world_id, id),
    UNIQUE (world_id, player_id, request_id),
    FOREIGN KEY (world_id, player_id) REFERENCES players(world_id, id),
    FOREIGN KEY (world_id, cart_id) REFERENCES carts(world_id, id),
    FOREIGN KEY (world_id, initial_proposal_id) REFERENCES repair_proposals(world_id, id),
    FOREIGN KEY (world_id, current_proposal_id) REFERENCES repair_proposals(world_id, id),
    FOREIGN KEY (world_id, next_actor_id) REFERENCES npcs(world_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_negotiations_active_cart
    ON negotiations(world_id, cart_id)
    WHERE status IN ('inviting', 'travelling', 'discussing');

CREATE TABLE IF NOT EXISTS negotiation_participants (
    world_id TEXT NOT NULL,
    negotiation_id TEXT NOT NULL,
    npc_id TEXT NOT NULL,
    invite_status TEXT NOT NULL DEFAULT 'pending'
        CHECK (invite_status IN ('pending', 'accepted', 'declined')),
    arrival_status TEXT NOT NULL DEFAULT 'not_started'
        CHECK (arrival_status IN ('not_started', 'travelling', 'arrived')),

    PRIMARY KEY (world_id, negotiation_id, npc_id),
    CHECK (arrival_status = 'not_started' OR invite_status = 'accepted'),
    FOREIGN KEY (world_id, negotiation_id) REFERENCES negotiations(world_id, id),
    FOREIGN KEY (world_id, npc_id) REFERENCES npcs(world_id, id)
);

CREATE TABLE IF NOT EXISTS negotiation_events (
    seq INTEGER PRIMARY KEY AUTOINCREMENT,
    world_id TEXT NOT NULL,
    id TEXT NOT NULL,
    negotiation_id TEXT NOT NULL,
    actor_kind TEXT NOT NULL CHECK (actor_kind IN ('player', 'npc', 'system', 'director')),
    actor_id TEXT NOT NULL,
    recipient_id TEXT,
    type TEXT NOT NULL CHECK (type IN (
        'invitation', 'invitation_response', 'arrival',
        'proposal', 'proposal_response', 'player_message',
        'director_request', 'director_plan', 'ended'
    )),
    proposal_id TEXT,
    proposal_revision INTEGER,
    source_event_id TEXT,
    negotiation_revision INTEGER NOT NULL CHECK (negotiation_revision >= 1),
    text TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'processing', 'done', 'failed', 'cancelled')),
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),

    UNIQUE (world_id, id),
    UNIQUE (world_id, negotiation_id, id),
    CHECK (
        (proposal_id IS NULL AND proposal_revision IS NULL)
        OR (proposal_id IS NOT NULL AND proposal_revision IS NOT NULL AND proposal_revision >= 1)
    ),
    FOREIGN KEY (world_id, negotiation_id) REFERENCES negotiations(world_id, id),
    FOREIGN KEY (world_id, negotiation_id, recipient_id)
        REFERENCES negotiation_participants(world_id, negotiation_id, npc_id),
    FOREIGN KEY (world_id, proposal_id) REFERENCES repair_proposals(world_id, id),
    FOREIGN KEY (world_id, negotiation_id, source_event_id)
        REFERENCES negotiation_events(world_id, negotiation_id, id)
);

CREATE INDEX IF NOT EXISTS idx_negotiation_events_queue
    ON negotiation_events(status, seq);

CREATE INDEX IF NOT EXISTS idx_negotiation_events_session
    ON negotiation_events(world_id, negotiation_id, seq);


CREATE TABLE IF NOT EXISTS npc_move_jobs (
    world_id TEXT NOT NULL,
    id TEXT NOT NULL,
    negotiation_id TEXT NOT NULL,
    npc_id TEXT NOT NULL,

    route_id TEXT NOT NULL,
    route_json TEXT NOT NULL,
    scene_id TEXT NOT NULL,
    floor INTEGER NOT NULL,

    speed REAL NOT NULL CHECK (speed > 0),
    started_game_time TEXT NOT NULL,

    previous_activity TEXT NOT NULL,
    expected_npc_revision INTEGER NOT NULL
        CHECK (expected_npc_revision >= 1),

    status TEXT NOT NULL CHECK (
        status IN ('running', 'arrived', 'cancelled', 'blocked')
    ),

    revision INTEGER NOT NULL DEFAULT 1
        CHECK (revision >= 1),

    PRIMARY KEY (world_id, id),

    UNIQUE (world_id, negotiation_id, npc_id),

    FOREIGN KEY (world_id, negotiation_id, npc_id)
        REFERENCES negotiation_participants(
            world_id, negotiation_id, npc_id
        )
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_npc_move_jobs_running
ON npc_move_jobs(world_id, npc_id)
WHERE status = 'running';




CREATE TABLE IF NOT EXISTS negotiation_event_receipts (
    world_id TEXT NOT NULL,
    negotiation_id TEXT NOT NULL,
    event_id TEXT NOT NULL,
    npc_id TEXT NOT NULL,

    PRIMARY KEY (world_id, event_id, npc_id),

    FOREIGN KEY (world_id, negotiation_id, event_id)
        REFERENCES negotiation_events(world_id, negotiation_id, id),

    FOREIGN KEY (world_id, negotiation_id, npc_id)
        REFERENCES negotiation_participants(
            world_id, negotiation_id, npc_id
        )
);

CREATE TABLE IF NOT EXISTS negotiation_repair_executions (
    world_id TEXT NOT NULL,
    negotiation_id TEXT NOT NULL,
    proposal_id TEXT NOT NULL,
    proposal_revision INTEGER NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','blocked','repairing','completed')),
    reason TEXT NOT NULL DEFAULT '',
    job_id TEXT NOT NULL DEFAULT '',
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts BETWEEN 0 AND 1),
    PRIMARY KEY (world_id, negotiation_id),
    FOREIGN KEY (world_id, negotiation_id) REFERENCES negotiations(world_id, id),
    FOREIGN KEY (world_id, proposal_id) REFERENCES repair_proposals(world_id, id)
);

CREATE TABLE IF NOT EXISTS repair_needs (
    world_id TEXT NOT NULL,
    cart_id TEXT NOT NULL,
    payer_npc_id TEXT NOT NULL,
    purpose TEXT NOT NULL CHECK (length(trim(purpose)) > 0),
    needed_by TEXT,
    deadline_kind TEXT NOT NULL CHECK (deadline_kind IN ('none', 'preferred', 'hard')),
    preferred_price_coins INTEGER NOT NULL CHECK (typeof(preferred_price_coins) = 'integer' AND preferred_price_coins >= 0),
    max_price_coins INTEGER NOT NULL CHECK (typeof(max_price_coins) = 'integer' AND max_price_coins >= preferred_price_coins),
    priority TEXT NOT NULL CHECK (priority IN ('cost', 'time', 'balanced')),
    source TEXT NOT NULL CHECK (length(trim(source)) > 0),
    revision INTEGER NOT NULL DEFAULT 1 CHECK (typeof(revision) = 'integer' AND revision >= 1),
    PRIMARY KEY (world_id, cart_id, payer_npc_id),
    CHECK ((deadline_kind = 'none' AND needed_by IS NULL) OR
        (deadline_kind IN ('preferred', 'hard') AND needed_by IS NOT NULL AND length(trim(needed_by)) > 0)),
    FOREIGN KEY (world_id, cart_id) REFERENCES carts(world_id, id),
    FOREIGN KEY (world_id, payer_npc_id) REFERENCES npcs(world_id, id)
);
`

func OpenDatabase(ctx context.Context, path string) (*sql.DB, error) {
	err := os.MkdirAll(filepath.Dir(path), 0755)
	if err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}

	dsn := filepath.ToSlash(path) +
		"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("connect database: %w", err)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("begin schema transaction: %w", err)
	}

	if _, err := tx.ExecContext(ctx, schemaSQL+followupSchema); err != nil {
		tx.Rollback()
		db.Close()
		return nil, fmt.Errorf("create game tables: %w", err)
	}

	if err := migrateRepairProposalBindings(ctx, tx); err != nil {
		tx.Rollback()
		db.Close()
		return nil, fmt.Errorf("migrate repair proposal bindings: %w", err)
	}

	if err := tx.Commit(); err != nil {
		db.Close()
		return nil, fmt.Errorf("commit game tables: %w", err)
	}

	return db, nil
}

func migrateRepairProposalBindings(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `PRAGMA table_info(repair_proposals)`)
	if err != nil {
		return err
	}

	columns := make(map[string]bool)
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, columnType string
		var defaultValue any
		if err := rows.Scan(
			&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey,
		); err != nil {
			rows.Close()
			return err
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	statements := []struct {
		name string
		sql  string
	}{
		{"method_id", `ALTER TABLE repair_proposals ADD COLUMN method_id TEXT`},
		{"method_revision", `ALTER TABLE repair_proposals ADD COLUMN method_revision INTEGER CHECK (method_revision IS NULL OR method_revision >= 1)`},
		{"need_revision", `ALTER TABLE repair_proposals ADD COLUMN need_revision INTEGER CHECK (need_revision IS NULL OR need_revision >= 1)`},
		{"payer_execution_authorized", `ALTER TABLE repair_proposals ADD COLUMN payer_execution_authorized INTEGER NOT NULL DEFAULT 0 CHECK (payer_execution_authorized IN (0,1))`},
		{"worker_execution_authorized", `ALTER TABLE repair_proposals ADD COLUMN worker_execution_authorized INTEGER NOT NULL DEFAULT 0 CHECK (worker_execution_authorized IN (0,1))`},
	}

	for _, statement := range statements {
		if columns[statement.name] {
			continue
		}
		if _, err := tx.ExecContext(ctx, statement.sql); err != nil {
			return err
		}
	}
	return nil
}
