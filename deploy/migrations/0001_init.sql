-- 0001_init.sql — pgstore's schema. Run automatically by
-- docker compose (via Postgres's own init-script mechanism, since this
-- file lives in the compose-mounted migrations directory) or by hand:
--
--   psql "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0001_init.sql

CREATE TABLE IF NOT EXISTS events (
    id         TEXT PRIMARY KEY,
    topic      TEXT NOT NULL,
    source     TEXT NOT NULL,
    payload    JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Every ListEvents call orders by created_at DESC; every webhook/module
-- write is a lookup-free INSERT, so the one index that matters is on the
-- read path's ORDER BY.
CREATE INDEX IF NOT EXISTS events_created_at_idx ON events (created_at DESC);

-- topic is queried by prefix once the Rule Engine (consolidated
-- architecture doc §4) exists — added now since it costs nothing on an
-- empty table and avoids a second migration for something already known
-- to be needed.
CREATE INDEX IF NOT EXISTS events_topic_idx ON events (topic);
