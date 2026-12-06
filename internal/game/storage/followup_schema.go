package storage

const followupSchema = `
CREATE TABLE IF NOT EXISTS transport_capabilities (
 world_id TEXT NOT NULL, npc_id TEXT NOT NULL, capacity_kg INTEGER NOT NULL CHECK(capacity_kg>0),
 minutes_per_batch INTEGER NOT NULL CHECK(minutes_per_batch>0), fee_per_batch INTEGER NOT NULL CHECK(fee_per_batch>=0),
 revision INTEGER NOT NULL DEFAULT 1, PRIMARY KEY(world_id,npc_id),
 FOREIGN KEY(world_id,npc_id) REFERENCES npcs(world_id,id));
CREATE TABLE IF NOT EXISTS transport_followups (
 world_id TEXT NOT NULL, meeting_id TEXT NOT NULL, phase TEXT NOT NULL DEFAULT 'director',
 processing INTEGER NOT NULL DEFAULT 0, revision INTEGER NOT NULL DEFAULT 1,
 director_calls INTEGER NOT NULL DEFAULT 0, calls INTEGER NOT NULL DEFAULT 0,
 candidate TEXT NOT NULL DEFAULT '', rejected_json TEXT NOT NULL DEFAULT '[]',
 offer_json TEXT NOT NULL DEFAULT '{}', messages_json TEXT NOT NULL DEFAULT '[]',
 arrive_at TEXT NOT NULL DEFAULT '', delivered_kg INTEGER NOT NULL DEFAULT 0 CHECK(delivered_kg>=0),
 PRIMARY KEY(world_id,meeting_id), FOREIGN KEY(world_id,meeting_id) REFERENCES negotiations(world_id,id));
CREATE TABLE IF NOT EXISTS transport_routes (
 world_id TEXT NOT NULL, route_id TEXT NOT NULL, speed REAL NOT NULL CHECK(speed>0),
 points_json TEXT NOT NULL, PRIMARY KEY(world_id,route_id));
CREATE TABLE IF NOT EXISTS followup_move_jobs (
 world_id TEXT NOT NULL, meeting_id TEXT NOT NULL, role TEXT NOT NULL,
 npc_id TEXT NOT NULL, candidate TEXT NOT NULL, route_json TEXT NOT NULL,
 speed REAL NOT NULL CHECK(speed>0), started_game_time TEXT NOT NULL,
 previous_activity TEXT NOT NULL DEFAULT '',
 origin_x REAL NOT NULL DEFAULT 0, origin_y REAL NOT NULL DEFAULT 0,
 expected_npc_revision INTEGER NOT NULL DEFAULT 1,
 PRIMARY KEY(world_id,meeting_id,role),
 FOREIGN KEY(world_id,meeting_id) REFERENCES negotiations(world_id,id));
`
