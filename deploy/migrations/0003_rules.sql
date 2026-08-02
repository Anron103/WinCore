-- 0003_rules.sql — the rules table backing rules.Store (core/internal/rules),
-- the Rule Engine from the docs/ARCHITECTURE.md §4. Run after
-- 0002_module_records.sql; docker compose applies this only when it creates the
-- database for the first time (see the note at the foot of this file), so on any
-- database that already exists, run it by hand:
--
--   psql -d "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0003_rules.sql
--
-- Note that Core does not run migrations itself — adding this table is an
-- operator step, like the two before it, and a Core started with
-- NEXUSCORE_RULES_ENABLED against a database without it will fail its first
-- rule load rather than create the table behind your back.
--
-- Shape notes:
--   * match_field / match_value hold the optional payload condition. They are
--     not called "field" and "equals": both read as SQL keywords at a glance,
--     and a column you have to quote is a column someone will forget to quote.
--   * The condition is stored as two plain columns rather than as JSONB. A
--     rule has exactly one optional field test today; storing it as a document
--     would buy flexibility the Go type does not have and cost the ability to
--     see, in a SELECT, what a rule actually tests.
--   * action_kind is TEXT, not an enum. Adding an action kind should be an
--     additive Go change, not a migration — same reason module_records is
--     typed by (module_id, record_type) rather than by table.

CREATE TABLE IF NOT EXISTS rules (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name          TEXT NOT NULL DEFAULT '',
    topic         TEXT NOT NULL,
    match_field   TEXT NOT NULL DEFAULT '',
    match_value   TEXT NOT NULL DEFAULT '',
    action_kind   TEXT NOT NULL,
    action_topic  TEXT NOT NULL DEFAULT '',
    action_module TEXT NOT NULL DEFAULT '',
    enabled       BOOLEAN NOT NULL DEFAULT TRUE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ListRules reads the whole table, ordered by created_at, and the engine
-- filters on enabled itself (an admin surface has to see disabled rules to
-- re-enable them). So the only index worth having is the read path's ORDER BY.
-- A rules table is configuration: tens of rows, not millions.
CREATE INDEX IF NOT EXISTS rules_created_at_idx ON rules (created_at);

-- On "docker compose applies this only when it creates the database for the
-- first time": the image runs /docker-entrypoint-initdb.d only when its data
-- directory is empty, and compose keeps the data in a named volume that
-- survives `docker compose down`. See the foot of 0002_module_records.sql, and
-- docs/KNOWN_BUGS.md KB-32 for the upgrade command.
