-- 0007_workflows.sql — the workflows and workflow_runs tables backing
-- workflows.Store (core/internal/workflows), Plan N's multi-step orchestrator.
-- Run after 0006_module_records_sync.sql; docker compose applies this only when
-- it creates the database for the first time (see the note at the foot of this
-- file), so on any database that already exists, run it by hand:
--
--   psql -d "$NEXUSCORE_DATABASE_URL" -f deploy/migrations/0007_workflows.sql
--
-- Core does not run migrations itself, as with the six before it. A Core
-- started with NEXUSCORE_WORKFLOWS_ENABLED against a database without these
-- tables fails its first workflow load rather than creating them behind your
-- back — the same deal 0004_schedules.sql offers, and the reason the switch
-- defaults to off.
--
-- Shape notes:
--   * steps is JSONB, and this is the one real schema decision here. The
--     alternative is a workflow_steps table with a position column, which is
--     the textbook answer and is wrong for this data: nothing ever queries a
--     step on its own, a step has no identity outside its workflow, and the
--     ordering that gives it meaning would become a column anybody can write
--     out of sequence. The whole list is read together, validated together in
--     Go (workflows.Workflow.Validate), and replaced together. JSONB rather
--     than TEXT so that a malformed value is refused by the database as well as
--     by Go, and so a query can look inside one — "which workflows touch the
--     discord module" is a jsonb containment away and needs no join.
--   * There is no CHECK on the contents of steps. The validator is
--     workflows.Workflow.Validate and it enforces things SQL cannot express
--     (topic segments, timeout ceilings, the first step's condition), so a
--     partial second copy here could only disagree with it. What the column
--     type does buy is the guarantee that a hand-written INSERT cannot put
--     something in here that the Go side cannot parse at all.
--   * trigger_field/trigger_value mirror rules.match_field/match_value, and
--     for the same reason 0003 named them that way: "field" and "value" both
--     read as keywords in a query, and a column you have to quote is a column
--     someone will forget to quote. The Go fields are TriggerField and
--     TriggerEquals.
--   * workflow_runs.status is TEXT with a CHECK rather than a Postgres ENUM,
--     matching 0005_tasks.sql: the three values are a closed set in Go
--     (workflows.RunStatus) and Go is what validates them, while the CHECK
--     stops a hand-written INSERT storing a status the Go side cannot read
--     back. Adding a fourth later is an ALTER TABLE, not the ALTER TYPE dance.
--   * workflow_runs.workflow_id is NOT a foreign key, and that is deliberate
--     rather than an oversight. Deleting a workflow must not delete the record
--     of what it did — a run is history, and history does not become untrue
--     when its configuration is removed. ON DELETE SET NULL would keep the row
--     and lose the one field that says which workflow it was.
--   * step and step_count are stored, so "stopped on step 3 of 5" needs no join
--     against a workflow that may since have been edited to have seven steps.
--     step is 1-based, matching workflows.Run.Step and every message about a
--     run; 0 means it had not begun a step.
--   * error is nullable and stored NULL when empty, so "failed with no message"
--     and "not failed" are not the same row — 0005's rule. The Go side
--     normalizes the other direction (Run.Normalize clears the message on any
--     non-failed status), so a run can never carry the last failure's reason
--     while reading "running".

CREATE TABLE IF NOT EXISTS workflows (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name          TEXT NOT NULL DEFAULT '',
    trigger_topic TEXT NOT NULL,
    trigger_field TEXT NOT NULL DEFAULT '',
    trigger_value TEXT NOT NULL DEFAULT '',
    steps         JSONB NOT NULL,
    enabled       BOOLEAN NOT NULL DEFAULT TRUE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ListWorkflows reads the whole table ordered by created_at, and the engine
-- filters on enabled itself (an admin surface has to see disabled workflows to
-- switch them back on). So the read path's ORDER BY is the only index worth
-- having, exactly as for schedules: a workflows table is configuration — a
-- handful of rows, not millions.
CREATE INDEX IF NOT EXISTS workflows_created_at_idx ON workflows (created_at);

CREATE TABLE IF NOT EXISTS workflow_runs (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workflow_id      UUID NOT NULL,
    trigger_event_id TEXT NOT NULL DEFAULT '',
    status           TEXT NOT NULL CHECK (status IN ('running', 'done', 'failed')),
    step             INTEGER NOT NULL DEFAULT 0 CHECK (step >= 0),
    step_count       INTEGER NOT NULL DEFAULT 0 CHECK (step_count >= 0),
    error            TEXT,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ListRuns orders by updated_at DESC and narrows on workflow_id and status, so
-- those are the two indexes worth having — 0005_tasks.sql's pair, for the same
-- read shape. updated_at rather than created_at because a run changes after it
-- is written (that is what distinguishes it from an event), and "what has been
-- happening" is answered by when a row last moved.
CREATE INDEX IF NOT EXISTS workflow_runs_updated_at_idx ON workflow_runs (updated_at DESC);
CREATE INDEX IF NOT EXISTS workflow_runs_workflow_status_idx ON workflow_runs (workflow_id, status);

-- The startup query AbandonRunningRuns issues is "every run still marked
-- running", with no workflow_id — the index above cannot serve it, because
-- workflow_id leads. This partial index is small by construction (it holds only
-- the in-flight rows, which on a healthy Core is a handful and after a crash is
-- however many were interrupted) and it is what makes the boot-time sweep cheap
-- on a table holding a year of history.
CREATE INDEX IF NOT EXISTS workflow_runs_running_idx ON workflow_runs (id) WHERE status = 'running';

-- On "docker compose applies this only when it creates the database for the
-- first time": the image runs /docker-entrypoint-initdb.d only when its data
-- directory is empty, and compose keeps the data in a named volume that
-- survives `docker compose down`. See the foot of 0002_module_records.sql, and
-- docs/KNOWN_BUGS.md KB-32 for the upgrade command.
