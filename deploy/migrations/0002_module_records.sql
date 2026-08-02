-- 0002_module_records.sql — the module_records table backing
-- store.SaveRecord / store.ListRecords (and CoreService.SaveRecord /
-- ListRecords over gRPC). Run after 0001_init.sql; docker compose applies this
-- only when it creates the database for the first time (see the note at the
-- foot of this file), so on any database that already exists, run it by hand:
--
--   psql -d "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0002_module_records.sql
--
-- This is the application-level "typed dataset" from docs/ARCHITECTURE.md §7:
-- one flexible table, "typed" by (module_id, record_type)
-- rather than a physical table per module, so a new module never needs a new
-- migration. gen_random_uuid() is built into PostgreSQL 13+.

CREATE TABLE IF NOT EXISTS module_records (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    module_id    TEXT  NOT NULL,
    record_type  TEXT  NOT NULL,
    payload      JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ListRecords filters by module_id (and optionally record_type) and orders by
-- created_at DESC — the two indexes that matter for the read path.
CREATE INDEX IF NOT EXISTS module_records_module_type_idx ON module_records (module_id, record_type);
CREATE INDEX IF NOT EXISTS module_records_created_at_idx ON module_records (created_at DESC);

-- Note: the Sync Manager (§7) will later add sync_scope / updated_at columns
-- for module-scoped replication. They're intentionally omitted here — nothing
-- in this part reads them, and they arrive with the part that actually syncs.

-- Why "only when it creates the database for the first time": the compose file
-- mounts this directory at /docker-entrypoint-initdb.d, and the official
-- postgres image runs that directory **only when its data directory is empty**.
-- deploy/docker-compose.dev.yml keeps the data in a named volume
-- (nexuscore-postgres-data) that survives `docker compose down`, so the second
-- and every later `up` skips this directory entirely. A developer who ran
-- compose before a migration existed does not get it by pulling and restarting;
-- they get a Core whose newest table is missing. docs/KNOWN_BUGS.md KB-32.
