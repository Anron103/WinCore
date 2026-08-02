-- 0005_tasks.sql — the tasks table backing tasks.Store
-- (core/internal/tasks), Plan K's record of async work in progress. Run after
-- 0004_schedules.sql; docker compose applies this only when it creates the
-- database for the first time (see the note at the foot of this file), so on any
-- database that already exists, run it by hand:
--
--   psql -d "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0005_tasks.sql
--
-- Core does not run migrations itself, as with the four before it. Unlike
-- 0004, though, a Core started against a database missing this table still
-- boots and serves: there is no NEXUSCORE_TASKS_ENABLED to fail at startup,
-- because nothing loads tasks at boot. The failure surfaces on the first
-- CoreService.ReportTaskStatus a module makes, as an Internal error naming the
-- missing relation, and only for that module. That is a deliberate difference
-- and it is the reason task reporting needs no operator switch.
--
-- Shape notes:
--   * status is a TEXT with a CHECK rather than a Postgres ENUM. The four
--     values are a closed set in Go (tasks.Status) and Go is what validates
--     them; a CHECK constraint is the same guarantee at the same strength, and
--     adding a fifth value later is an ALTER TABLE rather than the ALTER TYPE
--     dance an enum requires. What the constraint buys is that a hand-written
--     INSERT cannot put a status in here that the Go side cannot read back.
--   * error is nullable and stored NULL when empty, so "failed with no message"
--     and "not failed" are not the same row. The Go side normalizes the other
--     direction — Task.Normalize clears the message on any non-failed status —
--     so a task can never carry last attempt's reason while reading "running".
--   * There is no payload, no result and no progress column. A task is
--     operational metadata; module data is module_records (0002), and mixing
--     them would make this a second, weaker record store. That boundary is the
--     plan's constraint, and it is cheaper to hold in the schema than in review.
--   * module_id is not a foreign key to anything. There is no modules table —
--     the module set is configuration (NEXUSCORE_MODULES), not data — so the
--     column is the same unenforced-by-the-database identifier module_records
--     already uses.

CREATE TABLE IF NOT EXISTS tasks (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    module_id  TEXT NOT NULL,
    kind       TEXT NOT NULL DEFAULT '',
    status     TEXT NOT NULL CHECK (status IN ('pending', 'running', 'done', 'failed')),
    error      TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ListTasks orders by updated_at DESC and narrows on module_id and status, so
-- those are the two indexes worth having. updated_at rather than created_at
-- because a task changes after it is written — that is what distinguishes it
-- from an event — and "what has been happening" is answered by when a row last
-- moved, not by when it appeared.
CREATE INDEX IF NOT EXISTS tasks_updated_at_idx ON tasks (updated_at DESC);
CREATE INDEX IF NOT EXISTS tasks_module_status_idx ON tasks (module_id, status);

-- On "docker compose applies this only when it creates the database for the
-- first time": the image runs /docker-entrypoint-initdb.d only when its data
-- directory is empty, and compose keeps the data in a named volume that
-- survives `docker compose down`. See the foot of 0002_module_records.sql, and
-- docs/KNOWN_BUGS.md KB-32 for the upgrade command.
