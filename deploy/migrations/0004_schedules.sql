-- 0004_schedules.sql — the schedules table backing scheduler.Store
-- (core/internal/scheduler), Plan J's time-based trigger. Run after
-- 0003_rules.sql; docker compose applies this only when it creates the
-- database for the first time (see the note at the foot of this file), so on any
-- database that already exists, run it by hand:
--
--   psql -d "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0004_schedules.sql
--
-- Note that Core does not run migrations itself — adding this table is an
-- operator step, like the three before it, and a Core started with
-- NEXUSCORE_SCHEDULER_ENABLED against a database without it will fail its
-- first schedule load rather than create the table behind your back.
--
-- Shape notes:
--   * name is UNIQUE, which none of the other configuration tables are. It has
--     to be: the name *is* the event topic ("scheduler.<name>.fired"), so two
--     schedules sharing one would be two triggers nothing downstream could
--     tell apart. The Go validator refuses a name that is not a usable topic
--     segment; this refuses a name that is not the only one.
--   * cron_expr, not "cron": the column holds the expression, and a column
--     called "cron" reads as the table rather than as the field in it.
--   * The expression is stored as TEXT and parsed in Go. Postgres has no cron
--     type to check it against, and the check that matters — that this exact
--     dialect accepts it — is the one the Scheduler itself performs, so a
--     second, weaker one here would only be able to disagree.
--   * There is no "next run" or "last run" column. The next firing time is
--     derived from the expression by the running Scheduler
--     (scheduler.Entries()); persisting it would create a second source of
--     truth that is wrong for as long as the Core is down.

CREATE TABLE IF NOT EXISTS schedules (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name       TEXT NOT NULL UNIQUE,
    cron_expr  TEXT NOT NULL,
    enabled    BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ListSchedules reads the whole table, ordered by created_at, and the
-- Scheduler filters on enabled itself (an admin surface has to see disabled
-- schedules to switch them back on). So the only index worth having is the
-- read path's ORDER BY — the UNIQUE constraint on name already provides the
-- other one anybody would want. A schedules table is configuration: a handful
-- of rows, not millions.
CREATE INDEX IF NOT EXISTS schedules_created_at_idx ON schedules (created_at);

-- On "docker compose applies this only when it creates the database for the
-- first time": the image runs /docker-entrypoint-initdb.d only when its data
-- directory is empty, and compose keeps the data in a named volume that
-- survives `docker compose down`. See the foot of 0002_module_records.sql, and
-- docs/KNOWN_BUGS.md KB-32 for the upgrade command.
