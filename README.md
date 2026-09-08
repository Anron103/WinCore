## In one sentence

**DistributedTasksCore (DTC) is a modular, event-driven Go automation platform where isolated integrations publish and consume events through a central Core, while rules, schedules, workflows, scenarios, durable storage, and synchronization turn those events into extensible automation.**

### How to install and run
[Installation](#installation) ·
[Configuration](#first-configuration) ·

## Navigation

| | |
|---|---|
| **[Overview](#DistributedTasksCore-or-DTC)** | What NexusCore is and why it exists |
| **[Architecture](#architecture)** | Core, modules, gRPC and process model |
| **[Event Bus](#the-event-bus)** | Topics, subscriptions and delivery |
| **[Automation](#automation-layers)** | Rules, scheduler, workflows and tasks |
| **[Storage](#storage)** | Memory, PostgreSQL and synchronization |
| **[Security](#security-model)** | Authentication, webhooks and secrets |
| **[Installation](#installation)** | Build and first-run setup |
| **[Configuration](#configuration-model)** | Environment and configuration files |
| **[Operations](#observability)** | Health, modules, logs and troubleshooting |
| **[Testing](#verification-and-quality-model)** | Automated and manual verification |
| **[Roadmap](#roadmap)** | Current and planned work |
| **[Documentation](#documentation-map)** | Complete documentation index |


# DistributedTasksCore or DTC

Thirteen documents. **One question each** — technically if you cannot say which question a
document answers in one line, it does not belong here.

| Read | To answer |
| --- | --- |
| **[ORDER_OF_WORK.md](docs/ORDER_OF_WORK.md)** | What do I do next, and which steps need me present? |
| [SETUP.md](docs/SETUP.md) | How do I get it running and connect a module? |
| [OPERATIONS.md](docs/OPERATIONS.md) | It is running — how do I restart, upgrade, roll back or inspect it? |
| [FIXING.md](docs/FIXING.md) | How do I fix something without leaving it half-fixed? |
| [KNOWN_BUGS.md](docs/KNOWN_BUGS.md) | What is broken now? |
| [FIXED_BUGS.md](docs/FIXED_BUGS.md) | Has something that was fixed come back? |
| [TESTING.md](docs/TESTING.md) | What does the automated suite run, and what does it miss? |
| [MANUAL_TESTS.md](docs/MANUAL_TESTS.md) | How do I check the nine things no script can reach? |
| [ARCHITECTURE.md](docs/ARCHITECTURE.md) | Why are the bus, secrets and webhooks shaped like this? |
| [SCENARIO_SPEC.md](docs/SCENARIO_SPEC.md) | What exactly does a scenario note mean? |
| [SCENARIO_AUDIT.md](docs/SCENARIO_AUDIT.md) | Why is the scenario language shaped like that? |
| [ROADMAP.md](docs/ROADMAP.md) | What should be built next? |
| this file | Which document do I want? |

Per-module detail — payload shapes, what a `write_request` refuses, each
module's own limits — is in `modules/<name>/README.md`. Each check harness
explains what it asserts in its own package doc, `core/cmd/<name>check/main.go`.

Project is intentionally split between a central Core and isolated module processes. Core owns the event bus, orchestration, storage, authentication, secrets, scheduling, workflows, and module lifecycle. Modules own their integrations and communicate with Core through a stable gRPC contract.

As the result is a system where a Discord message, Telegram message, Obsidian file change, Notepad++ file change, webhook, scheduled event, or other module event can become input to automation without the integration itself needing to know which component will consume it.

And it works in scenarios that are like set of instructions for each core, so several Core's with different instructions can be in same network but work as a system or as unique entities
---

## Why DTC exists
It's like an annoying all in one program but with possibilities to work on several machines in sync

Goal is to make a universal system for synced tasks that cant be in sync initially with each other  

```text
                     ┌─────────────────────┐
                     │      Web / API      │
                     │  webhooks + admin   │
                     └──────────┬──────────┘
                                │
                                ▼
┌──────────┐              ┌─────────────┐              ┌──────────┐
│ Discord  │──events─────▶│             │◀────events──│ Telegram │
└──────────┘              │             │              └──────────┘
                          │   DTC       │
┌──────────┐              │             │              ┌──────────┐
│ Obsidian │──events─────▶│ Event Bus   │◀────events──│ AI       │
└──────────┘              │             │              └──────────┘
                          │             │
┌──────────┐              │ Rules       │              ┌──────────┐
│Notepad++ │──events─────▶│ Scheduler   │◀────events──│ Workflows│
└──────────┘              │ Tasks       │              └──────────┘
                          │             │
                          │ Store       │
                          └──────┬──────┘
                                 │
                         ┌───────▼────────┐
                         │   PostgreSQL   │
                         │ durable state  │
                         │ optional sync  │
                         └────────────────┘
```

A module does not need to know who consumes its events.

A rule does not need to know how module is implemented.

A workflow does not open a direct connection to a module.

That separation is the central architectural idea.

---

## What the system does

At its simplest, DTC makes a pipe for modules:

Examples:

```text
Discord message
      │
      ▼
module.discord.message_received
      │
      ▼
    Rule
      │
      ▼
module.telegram.send_request
      │
      ▼
Telegram
```

Or:

```text
Webhook
   │
   ▼
webhook.<source>
   │
   ▼
Rule
   │
   ▼
module.notepadpp.write_request
   │
   ▼
Watched folder
```

Or a time-based automation:

```text
07:00 cron
   │
   ▼
scheduler.morning.fired
   │
   ▼
Rule
   │
   ▼
module.ai.completion_request
   │
   ▼
AI provider
```

More complex behaviour can be expressed as a workflow:

```text
Trigger
  │
  ▼
Step 1 ──success──▶ Step 2 ──success──▶ Step 3
  │                    │                    │
 failure              failure              failure
  ▼                    ▼                    ▼
stop                  stop                  stop
```

The event bus remains the common transport mechanism.

---

# Architecture

```text
DTC
│
├── Core process
│   ├── HTTP API
│   ├── Event Bus
│   ├── Rules
│   ├── Scheduler
│   ├── Workflows
│   ├── Store
│   └── Secrets
│
├── module discord
├── module telegram
├── module ai
├── module obsidian
└── module notepadpp
```

## Core

Core is the central process and owns the system-wide capabilities:

- event bus;
- HTTP API;
- authentication;
- webhook ingestion;
- module registration and lifecycle;
- module identity and namespace enforcement;
- rules;
- scheduler;
- workflows;
- tasks;
- storage abstraction;
- secrets management;
- cluster configuration;
- synchronization management;
- dashboard serving/administration.

The Core also owns the trust boundary between modules.

Modules are not allowed to import Core's internal packages. They communicate with Core through the public gRPC contract in `proto/module.proto`.

This makes the process boundary real rather than merely organizational: a module that crashes, blocks, leaks resources, or otherwise fails is isolated from the Core process and the other modules.

---

## Modules

Modules are integration processes.

The current module set is:

| Module | Purpose | Events / actions |
|---|---|---|
| `discord` | Discord integration | receives messages; can handle send requests |
| `telegram` | Telegram integration | receives messages; can handle send requests |
| `obsidian` | Obsidian vault watcher/writer | watches Markdown files; handles write requests |
| `notepadpp` | Notepad++-oriented folder integration | watches files; handles write requests |
| `ai` | OpenAI-compatible AI provider | handles completion requests |
| `echo` | Development/testing module | republishes events under `echo.*` |

The module boundary is deliberately generic.

A module can be:

- an external-service connector;
- a local filesystem integration;
- an AI provider;
- a future native application integration;
- a custom service written against the gRPC contract.

The Core does not need a new orchestration architecture every time another integration is added.

---

## One executable, isolated processes

The project has moved toward a single `DTC` executable as the distribution surface.

The important distinction is:

> **One executable does not mean one process.**

The Core can launch modules from the same executable while retaining the process isolation that defines the architecture.

The module processes still communicate through gRPC and do not become part of Core's internal dependency graph.

The one-binary direction simplifies distribution and deployment while preserving the isolation boundary. The project documentation records this as a completed architectural change: the binary can serve the dashboard, execute modules through `DTC module <id>`, and use the configuration file alongside environment-variable overrides.

---

# The event bus

The event bus is the center of the platform.

Every event has a topic, source, identifier, timestamp, and payload.

Modules publish events into their own namespace:

```text
module.<module-id>.<event>
```

For example:

```text
module.discord.message_received
module.telegram.message_received
module.obsidian.note_changed
module.notepadpp.file_changed
```

Modules can subscribe to other topics because consuming events is intentionally not namespace-restricted.

Publishing is restricted.

A module cannot impersonate another module or publish arbitrary `webhook.*` events.

This creates a useful asymmetry:

```text
                publish
Module ──────────────────────▶ own namespace

                subscribe
Module ◀────────────────────── any matching namespace
```

The module's identity is assigned by Core rather than trusted from the wire. The identity determines its event namespace, secret namespace, and instance-specific configuration.

---

## Why `Publish` does not block

The event bus uses buffered subscriptions.

When an event is published:

1. Core finds matching subscriptions.
2. The event is handed to each subscriber's buffer.
3. The publisher returns immediately.

If a subscriber's buffer is full, the event is dropped **for that subscriber only**.

The bus does not wait for the slow subscriber.

This is a deliberate availability trade-off.

A blocking bus would allow one slow module to stall a webhook handler, which could turn one integration failure into a Core-wide outage.

The cost is event loss under sustained subscriber backpressure. That loss is therefore observable through bus statistics and subscription drop counters rather than being silently hidden.

Topic matching is intentionally small:

- `*` — everything;
- `prefix.*` — a prefix and everything below it;
- otherwise — exact match.

There is one matcher, `eventbus.Matches`, shared by the bus and rule engine.

---

# Automation layers

DTC has several automation mechanisms because they solve different problems.

## 1. Rules

Rules are the basic event-to-action mechanism.

A rule can:

- match an event topic;
- optionally inspect payload conditions;
- publish a resulting event/action.

The rule engine runs inside Core and subscribes to the event bus like any other consumer.

That gives it a special role: modules are restricted to their own namespace, while Core's orchestration layer can route one module's output into another module's input.

Example:

```text
webhook.notepadpp
        │
        ▼
      Rule
        │
        ▼
module.notepadpp.write_request
```

Rules are intentionally disabled by default because they create a powerful new capability: arbitrary event-to-event routing.

When enabled, the engine also applies rate/spend protection.

The default action limit is 60 actions per minute and can be inspected through the rules budget API.

Rules stored in `memstore` do not survive a restart. Durable rule configuration requires PostgreSQL.

---

## 2. Scheduler

The scheduler introduces events that originate from time rather than another event.

A schedule contains:

- a name;
- a cron expression;
- a timezone.

When it fires:

```text
scheduler.<name>.fired
```

is published to the bus.

The scheduler does not perform business actions itself.

For example:

```text
Cron:
07:00 every day

        ▼

scheduler.morning.fired

        ▼

Rule

        ▼

module.ai.completion_request
```

This keeps scheduling separate from orchestration.

The scheduler is disabled by default and currently relies on persistent storage for stored schedules. It does not perform catch-up: if Core is down when a scheduled firing occurs, that firing is missed.

---

## 3. Workflows

Rules are intentionally simple:

```text
condition → action
```

Workflows exist when automation needs state and sequencing:

```text
trigger
   │
   ▼
step 1
   │
   ▼
step 2
   │
   ▼
step 3
```

A workflow:

- starts from an event trigger;
- executes steps in order;
- evaluates the outcome of each step;
- can stop when a step fails;
- waits for asynchronous results;
- has a timeout for every wait;
- persists its progress.

Workflow runs execute independently from the event-bus subscription goroutine. A long-running workflow therefore cannot hold the bus dispatcher hostage.

A workflow reaches a module through the same event mechanism as the rest of Core:

```text
module.<id>.<action>_request
```

The workflow engine does not open a second direct gRPC control path to modules.

That is intentional: the event bus remains the single orchestration path.

---

## 4. Tasks

Events describe points in time.

A task describes the interval between them.

For example:

```text
completion_requested
        │
        │   task = running
        │
        ▼
completion_finished
```

Tasks can move through:

```text
pending → running → done
                 └→ failed
```

They are operational metadata owned by Core rather than another form of module record.

The task system is deliberately opt-in per module.

---

# Scenarios: automation without code

DTC also provides a plain-text automation surface.

A scenario is a note saved into a watched location.

The scenario engine watches that file, parses it, and turns its contents into live behaviour.

The important property is the deployment model:

```text
edit scenario
     │
     ▼
save file
     │
     ▼
scenario compiler
     │
     ▼
live behaviour
```

No code change is required.

No application restart is required.

No redeployment is required.

No rule needs to be created manually for the scenario itself.

This provides a non-technical extension surface on top of the same event-driven architecture.

The precise scenario syntax and semantics are documented separately in:

- [`SCENARIO_SPEC.md`](docs/SCENARIO_SPEC.md)
- [`SCENARIO_AUDIT.md`](docs/SCENARIO_AUDIT.md)

---

# Storage

DTC exposes storage through an abstraction rather than making the rest of Core depend directly on PostgreSQL.

## In-memory store

`memstore` is the simplest way to run Core.

It is useful for:

- development;
- tests;
- experiments;
- short-lived single-process deployments.

Its fundamental property is that data does not survive a restart.

The event history is bounded, and older history is evicted once the configured limit is reached.

Consequently:

> If information must survive a restart, use PostgreSQL.

---

## PostgreSQL store

`pgstore` provides durable storage.

PostgreSQL is required for features whose configuration/state must persist across restarts, including the practical use of:

- durable rules;
- schedules;
- workflow configuration/runs;
- module records;
- multi-node synchronization.

Database migrations are deliberately explicit rather than being silently executed by `pgstore`.

The migrations live under:

```text
deploy/migrations/
```

This keeps schema changes reviewable and operationally explicit.

---

# Multi-node operation

DTC can be configured for more than one node.

A node has one of three roles:

| Role | Purpose |
|---|---|
| `client-only` | Local machine running modules for its user |
| `server` | Always-on Core intended to be reached by other nodes |
| `server+aggregate` | Server that also holds the merged view of replicated data |

The default is:

```text
client-only
```

Membership is configuration-driven.

Changing the role or peer list requires a restart. Nodes do not dynamically negotiate roles.

---

## PostgreSQL logical replication

Synchronization uses PostgreSQL logical replication rather than having Core copy rows itself.

The basic model is:

```text
Core A                    PostgreSQL A
  │                            │
  │ module records             │
  └───────────────────────────▶│
                               │ logical replication
                               ▼
                         PostgreSQL B
                               │
                               ▼
                           Core B
```

Core configures and observes the required replication state, while PostgreSQL performs the replication connection and data movement.

The system uses publications such as:

```text
DTC_sync_global
DTC_sync_all
DTC_sync_module_<id>
```

Synchronization is deliberately:

- explicit;
- role-aware;
- forward-only;
- publication-filtered;
- without multi-master conflict resolution.

`local-only` rows are not published at all. They therefore cannot leave the node that created them.

Secrets are explicitly outside synchronization.

Before enabling synchronization, every participating node needs:

- PostgreSQL;
- `DTC_DATABASE_URL`;
- a non-`client-only` role;
- migration `0006_module_records_sync.sql`;
- PostgreSQL `wal_level = logical`.

---

# Security model

Security is treated as part of the architecture rather than as an external deployment concern.

## API authentication

Administrative HTTP routes require:

```http
Authorization: Bearer <DTC_ADMIN_TOKEN>
```

The token comparison is constant-time.

The health endpoint is intentionally unauthenticated:

```text
GET /healthz
```

This allows basic liveness checks without exposing the administrative API.

---

## Webhook authentication

Webhooks are verified using:

```text
HMAC-SHA256(raw request body, DTC_WEBHOOK_SECRET)
```

The supplied signature is compared using a timing-safe comparison.

The request header is:

```http
X-DTC-Signature: <signature>
```

Webhook bodies are size-limited.

The current implementation also places the webhook route behind the administrator bearer-token middleware. This is documented as an open security/design decision because it means an external webhook producer currently needs both webhook authentication and an administrative credential.

See [`KNOWN_BUGS.md`](docs/KNOWN_BUGS.md) for the current status of this decision.

---

## Credential storage

Credentials are never intended to be ordinary configuration values.

Core uses:

1. an operating-system keyring where available;
2. otherwise an encrypted file backend.

The file backend uses AES-256-GCM and a 32-byte encryption key.

Secrets are scoped by module instance:

```text
discord.bot_token
telegram.bot_token
ai.api_key
```

The module receives only credentials belonging to its own namespace.

Secret values are not returned through the HTTP API; the secrets endpoint exposes names rather than credential contents.

**Important:** the file encryption key is not recoverable by DTC. Losing it makes the encrypted credentials unreadable.

---

# Module identity and multiple instances

A module ID is more than a display name.

It determines:

```text
module.<id>.*       event namespace
<id>.*              secret namespace
DTC_*...      instance configuration
```

This makes it possible to run multiple instances of the same module using one executable.

For example:

```text
tg-alerts
tg-support
```

can both run the Telegram module implementation while remaining separate logical module instances:

```text
module.tg-alerts.message_received
module.tg-support.message_received
```

Each instance receives its own credentials.

This is an important part of the architecture: module identity belongs to configuration, not to a hard-coded module constant.

---

# Web API and dashboard

Core exposes an HTTP administration API.

The most important operational endpoints include:

```text
GET  /healthz
GET  /api/v1/config
GET  /api/v1/modules
GET  /api/v1/events
GET  /api/v1/secrets
GET  /api/v1/rules
POST /api/v1/rules
PUT  /api/v1/rules/{id}
DELETE /api/v1/rules/{id}
POST /api/v1/webhooks/{source}
```

The API provides the control and observability surface.

The dashboard is a separate web application built with Vite/React and communicates with Core through HTTP/SSE. The architecture is deliberately module-agnostic: the dashboard knows about Core, not the implementation details of Discord, Telegram, AI, or filesystem watchers.

The current roadmap also moves the dashboard toward being served directly by the `DTC` executable, eliminating the need for a separate development-server origin in the deployed architecture.

---

# Installation

## Requirements

For source development:

- Go 1.22+;
- `curl`;
- `openssl`;
- Node.js 18+ / npm for dashboard development;
- Docker **or** an existing PostgreSQL installation when durable storage is required.

The repository is a Go workspace, so commands should be run from the repository root.

---

## Quick verification

Before configuring a deployment, run the project's automated gate:

```bash
./autotest.sh
```

The suite is intentionally the first check to run.

If it fails before configuration, treat that as a project/build problem rather than a deployment configuration problem.

---

## Build

The current distribution model is the `DTC` executable.

Build it from the repository root according to the current command layout:

```bash
go build -o DTC ./core/cmd/DTC
```

On Windows:

```powershell
go build -o DTC.exe .\core\cmd\DTC
```

The executable can run Core and invoke modules through the module subcommand mechanism.

For example:

```bash
./DTC
```

and:

```bash
./DTC module <module-id>
```

The module process remains isolated even though it uses the same executable.

---

# First configuration

Two values are mandatory:

```text
DTC_ADMIN_TOKEN
DTC_WEBHOOK_SECRET
```

Generate real values rather than using examples:

```bash
export DTC_ADMIN_TOKEN="$(openssl rand -hex 32)"
export DTC_WEBHOOK_SECRET="$(openssl rand -hex 32)"
export DTC_LISTEN_ADDR="127.0.0.1:8080"
```

For a local installation, binding to:

```text
127.0.0.1:8080
```

is preferable to:

```text
:8080
```

unless remote access is explicitly intended.

A wildcard listen address exposes the administrative surface to every reachable interface.

---

## Optional PostgreSQL

Start the development PostgreSQL environment:

```bash
docker compose -f deploy/docker-compose.dev.yml up -d
```

Then configure the database:

```bash
./DTC setup \
  -database-url "postgres://DTC:DTC-dev@127.0.0.1:5432/DTC?sslmode=disable"
```

The setup command can inspect the environment with:

```bash
./DTC setup -check
```

The setup process can generate credentials, apply the project's setup schema, and create the local configuration while preserving values that already exist.

For production operation, review the database migration and operations documentation rather than assuming a development PostgreSQL instance is sufficient.

---

# Configuration model

DTC configuration follows this precedence:

```text
environment variable
        >
configuration file
        >
built-in default
```

This preserves environment-based deployments while allowing the executable to be configured from a local settings file.

The configuration file is intended to hold non-secret settings.

Secrets remain outside the ordinary configuration model.

Common settings include:

```text
DTC_ADMIN_TOKEN
DTC_WEBHOOK_SECRET
DTC_LISTEN_ADDR
DTC_CORS_ORIGINS
DTC_DATABASE_URL

DTC_MODULES

DTC_RULES_ENABLED
DTC_RULES_RELOAD_INTERVAL

DTC_SCHEDULER_ENABLED
DTC_SCHEDULER_RELOAD_INTERVAL
DTC_SCHEDULER_TIMEZONE

DTC_WORKFLOWS_ENABLED
DTC_WORKFLOWS_RELOAD_INTERVAL
DTC_WORKFLOWS_MAX_CONCURRENT_RUNS

DTC_ROLE
DTC_PEERS
DTC_SYNC_ENABLED
```

Module-specific non-secret configuration follows:

```text
DTC_<MODULE_ID>_<SETTING>
```

Module launch configuration follows:

```text
DTC_MODULE_<NAME>_COMMAND
DTC_MODULE_<NAME>_ADDR
```

`_COMMAND` means Core launches the module.

`_ADDR` means Core connects to a module that is already running.

---

# Connecting integrations

## Discord

The Discord module receives messages and exposes a request topic for outbound messages.

The bot requires the appropriate Discord configuration, including the Message Content privileged intent when message contents are required.

Credentials are stored through Core:

```text
discord.bot_token
```

Incoming messages appear as:

```text
module.discord.message_received
```

---

## Telegram

Telegram uses the bot token stored in Core:

```text
telegram.bot_token
```

Incoming messages appear as:

```text
module.telegram.message_received
```

The module uses Telegram polling rather than requiring an inbound public HTTP endpoint.

For group messages, Telegram's privacy configuration must permit the bot to receive the required messages.

---

## Obsidian

The Obsidian integration treats an Obsidian vault as what it fundamentally is at this tier:

> a directory containing Markdown files.

The module watches the configured folder.

Configuration:

```text
DTC_OBSIDIAN_VAULT_PATH
```

Events include:

```text
module.obsidian.note_changed
```

There is no credential involved in the basic filesystem integration.

The module deliberately refuses invalid or missing vault paths rather than guessing.

---

## Notepad++

At the current integration tier, DTC does not communicate directly with the Notepad++ editor.

Instead, it watches the configured directory.

This means it can observe files saved by Notepad++ without requiring a Notepad++ plugin.

Configuration:

```text
DTC_NOTEPADPP_FOLDER_PATH
```

Events include:

```text
module.notepadpp.file_changed
```

The current target platform for the Notepad++ integration is Windows.

Do not configure the Obsidian and Notepad++ watchers against the same directory. Their independent watchers can create an event/write loop.

---

## AI

The AI module uses an OpenAI-compatible completion API.

It can therefore be configured against a compatible remote provider or local service.

Typical configuration:

```text
DTC_AI_BASE_URL
DTC_AI_MODEL
```

The credential is stored in Core:

```text
ai.api_key
```

The request topic is:

```text
module.ai.completion_request
```

Because AI requests can incur external cost, automation that feeds unbounded filesystem or event sources into the AI module must use the rule engine's rate and budget controls.

---

# A complete automation example

Suppose the goal is:

> Receive a webhook and write its content into a local file.

The flow is:

```text
External service
      │
      │ HMAC-signed HTTP request
      ▼
POST /api/v1/webhooks/notepadpp
      │
      ▼
webhook.notepadpp
      │
      ▼
Rule engine
      │
      ▼
module.notepadpp.write_request
      │
      ▼
Notepad++ folder
```

The rule expresses the routing:

```json
{
  "name": "webhook -> notepadpp",
  "topic": "webhook.notepadpp",
  "action": {
    "kind": "publish",
    "topic": "module.notepadpp.write_request"
  }
}
```

The important architectural point is that neither side needs to know about the other:

- the webhook only creates an event;
- the rule performs routing;
- the Notepad++ module only understands its request topic.

The same pattern works for other modules.

---

# Observability

A running Core can be inspected with four basic requests:

```bash
TOKEN=$DTC_ADMIN_TOKEN
U=http://localhost:8080

curl -s $U/healthz

curl -s \
  -H "Authorization: Bearer $TOKEN" \
  $U/api/v1/config

curl -s \
  -H "Authorization: Bearer $TOKEN" \
  $U/api/v1/modules

curl -s \
  -H "Authorization: Bearer $TOKEN" \
  "$U/api/v1/events?limit=20"
```

These answer four different questions.

### `/healthz`

Is the HTTP server alive?

It does **not** mean that the modules are healthy.

### `/api/v1/config`

How is this Core configured?

Useful values include:

- database type;
- secrets backend;
- listen address;
- CORS configuration.

### `/api/v1/modules`

What does Core believe about its module lifecycle state?

A module marked `running` means it successfully started from Core's perspective.

It does not necessarily prove that the external service connection or watcher is still functioning.

### `/api/v1/events`

What has actually happened?

This is the most useful evidence when diagnosing whether a module is producing events.

The operational rule is:

> **Check what Core thinks, then check what the system actually did.**

---

# Lifecycle and failure isolation

Core startup follows a deliberate order:

```text
configuration
    ↓
cluster membership
    ↓
store
    ↓
event bus
    ↓
secrets probe
    ↓
module registration
    ↓
signal handling
    ↓
HTTP listener
    ↓
module startup
```

A malformed Core configuration is fatal.

A module failing to start is not.

For example:

```text
Core
 │
 ├── Discord      running
 ├── Telegram     running
 ├── Obsidian     failed
 └── AI           running
```

Core can continue serving while the Obsidian module reports its own startup failure.

This is one of the reasons modules are separate processes.

---

# Restart and operational model

For normal operation, prefer graceful shutdown.

On Linux:

```bash
kill -TERM <core-pid>
```

On Windows, use the Core console's normal shutdown path.

When a deployment is in a confused state, the documented cold-restart procedure is:

1. stop Core gracefully;
2. inspect and clear orphaned module processes if necessary;
3. verify that required ports are free;
4. start Core while retaining its logs;
5. inspect module state;
6. drive a real integration event;
7. verify that event in the event store.

A module's reported state and its actual behaviour are intentionally treated as separate operational questions.

---

# Updating a module

The process boundary makes module replacement straightforward.

Conceptually:

```text
build new module
      ↓
stop old module
      ↓
verify it stopped
      ↓
replace executable
      ↓
start module
      ↓
verify event flow
```

The module should be verified as stopped before being started again. Starting an already-running module is a known operational edge case.

After changes to the wire contract:

```text
proto/module.proto
```

the contract remains additive-only:

- adding fields is allowed;
- adding RPCs is allowed;
- renumbering fields is not;
- removing existing fields is not.

All affected module stubs must be regenerated and all modules rebuilt.

After dependency or architecture changes:

```bash
go work sync
go mod tidy
./autotest.sh
```

---

# Verification and quality model

DTC treats testing and documentation as part of the system rather than as an afterthought.

The central project gate is:

```bash
./autotest.sh
```

The verification system covers multiple levels:

```text
unit tests
    │
    ├── package behaviour
    │
    ▼
module check harnesses
    │
    ├── real module lifecycle
    ├── gRPC contract
    └── event flow
    │
    ▼
system checks
    │
    ├── HTTP API
    ├── scenarios
    ├── multi-instance behaviour
    ├── PostgreSQL synchronization
    └── shipping configuration
```

The important principle is that individual unit tests are not considered sufficient evidence for system behaviour.

Where possible, the project uses real Core processes, real module processes, real PostgreSQL instances, and the same configuration shape used for deployment.

---

# Executable defect register

DTC also treats its defect register as executable documentation.

The live defect register is separate from the historical fixed-defect register:

```text
KNOWN_BUGS.md
FIXED_BUGS.md
```

`core/cmd/defectcheck` exercises the documented properties.

That creates an unusual but useful invariant:

```text
documentation
      │
      ▼
defect register
      │
      ▼
executable assertion
      │
      ▼
actual implementation
```

A fixed defect whose regression check fails means the implementation has regressed.

An open defect whose expected-failure check stops failing means the defect may have been fixed while the register still claims it exists.

The goal is to prevent the documentation from silently becoming historical fiction.

---

# Current limitations

DTC is functional, but it is not presented as finished infrastructure.

Important current limitations include:

- the event bus intentionally drops events when a subscriber buffer is full;
- module subscription recovery after a dropped subscription remains an operational concern;
- automatic module restart is not yet the complete lifecycle policy;
- PostgreSQL migrations remain an explicit deployment operation;
- webhook authentication still has an unresolved bearer-token/security-policy decision;
- folder watchers can still be configured into cross-module loops;
- workflow payload transformation is intentionally limited;
- workflow runs do not yet expose a complete per-step execution history;
- some workflow paths have not yet been exercised against every real module process;
- task records do not yet have a complete automatic reaping policy;
- task transitions do not currently publish events;
- multi-node synchronization is forward-only and has no conflict-resolution layer;
- widening synchronization scope does not backfill previously filtered rows;
- the dashboard's settings UI is not yet the complete configuration surface;
- some platform-specific lifecycle behaviour, particularly Windows process cleanup, still requires additional real-host verification.

These are not hidden.

The repository keeps the current defect and operational state in dedicated documentation rather than pretending every planned capability is complete.

---

# Roadmap

The project has moved from building the foundational feature set toward stabilization and operational completeness.

The current high-value roadmap includes:

1. extract shared module lifecycle/folder-watcher functionality;
2. implement supervised module restart;
3. settle the webhook authentication policy;
4. eliminate cross-folder watcher ownership loops;
5. expose AI token/cost usage so automation budgets can be expressed in actual spend;
6. improve schedules and tasks administration APIs;
7. strengthen workflow observability and real-module verification;
8. complete the single-binary/dashboard configuration experience;
9. continue hardening multi-node synchronization and operational tooling.

The roadmap is deliberately separate from the defect register.

Use:

- `KNOWN_BUGS.md` for what is broken;
- `FIXED_BUGS.md` for what must stay fixed;
- `ROADMAP.md` for what should be built next.

---

# Repository structure

The repository is organized around the architectural boundaries rather than around individual integrations.

```text
.
├── core/
│   ├── cmd/
│   │   ├── DTC/
│   │   └── *check/
│   └── internal/
│       ├── api/
│       ├── auth/
│       ├── cluster/
│       ├── eventbus/
│       ├── instance/
│       ├── module/
│       ├── rules/
│       ├── scheduler/
│       ├── secrets/
│       ├── store/
│       ├── sync/
│       ├── tasks/
│       └── workflows/
│
├── modules/
│   ├── discord/
│   ├── telegram/
│   ├── ai/
│   ├── obsidian/
│   ├── notepadpp/
│   └── echo/
│
├── proto/
│   └── module.proto
│
├── deploy/
│   ├── migrations/
│   └── docker-compose.dev.yml
│
├── web/
│   └── ...
│
├── docs/
│   ├── ARCHITECTURE.md
│   ├── SETUP.md
│   ├── OPERATIONS.md
│   ├── TESTING.md
│   ├── MANUAL_TESTS.md
│   ├── FIXING.md
│   ├── KNOWN_BUGS.md
│   ├── FIXED_BUGS.md
│   ├── SCENARIO_SPEC.md
│   ├── SCENARIO_AUDIT.md
│   └── ROADMAP.md
│
├── autotest.sh
├── go.work
└── README.md
```

The exact source tree may evolve, but the architectural rule is stable:

> Core owns system-wide behaviour; modules own integrations; `proto` owns the inter-process contract; deployment owns infrastructure; documentation explains one question at a time.

---

# Documentation map

The README is the starting point, not the entire manual.

| Document | Purpose |
|---|---|
| [`SETUP.md`](docs/SETUP.md) | Install and configure DTC |
| [`OPERATIONS.md`](docs/OPERATIONS.md) | Run, inspect, restart, upgrade and operate the system |
| [`ARCHITECTURE.md`](docs/ARCHITECTURE.md) | Understand the architectural decisions and why the system is shaped this way |
| [`TESTING.md`](docs/TESTING.md) | Understand the automated verification suite |
| [`MANUAL_TESTS.md`](docs/MANUAL_TESTS.md) | Verify behaviour that automation cannot reach |
| [`KNOWN_BUGS.md`](docs/KNOWN_BUGS.md) | Current defects and known limitations |
| [`FIXED_BUGS.md`](docs/FIXED_BUGS.md) | Closed defects and regression guarantees |
| [`FIXING.md`](docs/FIXING.md) | Procedure for fixing defects completely |
| [`SCENARIO_SPEC.md`](docs/SCENARIO_SPEC.md) | Scenario language contract |
| [`SCENARIO_AUDIT.md`](docs/SCENARIO_AUDIT.md) | Reasoning behind the scenario design |
| [`ROADMAP.md`](docs/ROADMAP.md) | Planned work and architectural direction |

Per-module details remain with the module itself:

```text
modules/<name>/README.md
```

The objective is to avoid duplicating implementation-specific documentation in the repository front page.

---

# Design principles

Several principles recur throughout the project.

### 1. One event path

Modules communicate through the Core event bus rather than creating an uncontrolled mesh of direct integrations.

### 2. Process isolation

A module is allowed to fail without taking Core and unrelated integrations down with it.

### 3. Identity is configuration

A module instance gets its identity from Core. Namespaces, credentials, and configuration derive from that identity.

### 4. Slow consumers do not stop publishers

The event bus does not turn backpressure in one subscriber into a Core-wide blocking failure.

### 5. Core owns orchestration

Rules, schedules, and workflows belong in Core because they need to cross module boundaries.

### 6. Secrets never become ordinary configuration

Credentials are stored through the secrets subsystem and scoped to module identities.

### 7. Durable state is explicit

`memstore` is useful for simple and ephemeral deployments. PostgreSQL is used when state must survive or synchronize.

### 8. Configuration is validated at the boundary

Invalid roles, duplicate modules, invalid synchronization configuration, missing credentials, and other configuration errors should fail early and explain what is wrong.

### 9. Documentation must remain executable where possible

If a claim can become stale, the preferred solution is to make the claim part of a verification check.

### 10. Do not hide unfinished behaviour

Known limitations belong in the defect/operations documentation rather than being disguised as completed features.

---

# Status

DTC has progressed beyond a collection of integration experiments into a functioning event-driven automation platform with:

- a central event bus;
- isolated gRPC modules;
- HTTP administration;
- web observability;
- event-to-event rules;
- scheduled events;
- asynchronous workflows;
- task tracking;
- filesystem-based integrations;
- AI integration;
- scenario-driven automation;
- durable PostgreSQL storage;
- PostgreSQL logical-replication-based synchronization;
- module identity and multi-instance support;
- credential isolation;
- encrypted secret storage;
- executable defect tracking;
- automated system verification;
- a single-executable distribution direction.

The remaining work is primarily stabilization, operational hardening, observability, security-policy decisions, and completing the few orchestration and administration surfaces that are intentionally still incomplete.

---

# Development philosophy

DTC is designed to scale by adding modules and capabilities **around stable contracts**, not by continually increasing the amount of code that every component knows about.

A new integration should ideally look like:

```text
new module
    │
    ├── implement gRPC contract
    ├── define its event namespace
    ├── define its credentials/configuration
    ├── publish outbound events
    └── consume inbound request events
```

while Core remains unchanged.

That is the architectural payoff of the platform.

The system is therefore not primarily a Discord bot, Telegram bot, Obsidian synchronizer, or AI wrapper.

It is the automation layer that allows those systems to participate in the same event-driven environment.

---

## License

See [`LICENSE`](LICENSE).

## To Do for me or anybody

Before changing architecture or adding a module:

1. read [`ARCHITECTURE.md`](docs/ARCHITECTURE.md);
2. read [`ROADMAP.md`](docs/ROADMAP.md);
3. check [`KNOWN_BUGS.md`](docs/KNOWN_BUGS.md);
4. run the existing verification suite;
5. preserve the module/gRPC boundary;
6. update documentation when behaviour changes;
7. add executable verification for claims that would otherwise become stale.

The preferred development loop is:

```bash
# make the change

go work sync
go mod tidy

# verify the whole workspace
./autotest.sh
```

