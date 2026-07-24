-- 0002_module_records.sql — the module_records table backing
-- store.SaveRecord / store.ListRecords (and CoreService.SaveRecord /
-- ListRecords over gRPC). Run after 0001_init.sql; docker compose picks up
-- every file in this directory automatically, or by hand:
--
--   psql "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0002_module_records.sql
--
-- This is the application-level "typed dataset" from the consolidated
-- architecture doc §7: one flexible table, "typed" by (module_id, record_type)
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
