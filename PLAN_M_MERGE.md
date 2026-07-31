# Plan M — guidance for the next plan

> **Superseded.** Now `docs/ROADMAP.md` part 7. Kept for history; not maintained.

Forward-looking notes from merging Plan M (the Sync Manager). The factual
record — what it added, the files, the migration, the DDL, the env vars, how to
run and verify it — lives in `docs/REFERENCE.md` ("Plan M"). Defects live in
`docs/KNOWN_BUGS.md`. This file is only the things worth acting on in a later
plan.

Plan M is the first part in this repo that could not be verified alone, which
the plan said in advance rather than this discovering. It needed two real
Postgres-backed Cores, and it got them: `synccheck`'s two-node half starts two
Core processes against two databases and watches what crosses. Three of the
decisions below were **changed by that harness failing**, not by review. That
is the argument for the harness, and it is why nothing here should be trusted
back to a reading of the code.

## Resolved — do not re-litigate

- **The module-match decision is made by the subscriber, by choosing
  publication names.** A publisher offers `nexuscore_sync_global`,
  `nexuscore_sync_all`, and one `nexuscore_sync_module_<id>` per module it
  runs, and knows nothing about who reads them. A subscriber names global plus
  one per module *it* runs. That is the whole reason this works with no
  handshake, no node identity and no negotiation — the two nodes never have to
  agree on anything except the naming convention, and the convention is in one
  constant.

- **A subscriber must never name a publication the publisher does not have, and
  the check that it does not is not defensive.** `CREATE SUBSCRIPTION` naming a
  missing publication succeeds with only a **WARNING**, and then the apply
  worker dies on its first `START_REPLICATION` with `publication ... does not
  exist` and retries forever. One module the peer happens not to run would stop
  that peer's *entire* stream, including the modules it does run. This is why
  `Applier.PeerPublications` exists and why the subscriber reads the peer's
  catalog before subscribing. The warning at creation time reads like the
  system tolerating it; it does not.

- **`server+aggregate` now has behaviour, and it is exactly one thing:** it
  subscribes to `nexuscore_sync_all` instead of global-plus-its-own-modules, so
  it receives rows for modules it does not run. Part 6 asked for the difference
  to be real or for the role to be deleted. It is real, it is the first
  assertion in `synccheck`, and it is a unit test as well.

- **`local-only` is enforced by absence, not by a filter.** No publication
  selects it — not even the aggregate one, which is written as
  `sync_scope IN ('module-match', 'global')` rather than
  `sync_scope <> 'local-only'`. That was a deliberate change: under the
  negation, a scope this build does not know about is *not* local-only, so it
  matches, and an aggregate node ships a value nothing can interpret. Enumerate,
  so the unknown case fails closed. `synccheck` asserts no publication so much
  as mentions `local-only`.

- **A peer address is a PostgreSQL connection string.** Part L left the shape
  unvalidated saying it was the transport question M would answer; the
  transport is logical replication, so the endpoint that must be reachable is
  the peer's *database*. One list, one meaning. `host:port` — the form Part L's
  own examples used — is refused at boot, naming the variable, because
  otherwise it fails much later inside PostgreSQL as a message about a database
  name.

- **Core still dials no peer, and Part L's `clustercheck` no-dial check was
  therefore *not* inverted.** Part 6 said to invert it when dialling became
  correct. Dialling did not become correct: the replication connection is made
  by the local PostgreSQL server to the peer's, and the one connection Core
  opens is a single catalog read at startup, on the same connection string.
  With sync off — the default — Core opens nothing at all, which is what
  `clustercheck` still asserts and what `synccheck`'s `sync-off` check asserts
  from the other side. A negative check kept because it is still true is not
  folklore.

- **Sync is forward-only: `copy_data = false`, always.** A subscription
  replicates from the moment it exists and never back-fills. With no conflict
  resolution — which this part deliberately does not have — a copy into a table
  already holding the same primary keys ends as a duplicate-key error that
  stops the apply worker permanently. Widening a node's scope does not retrieve
  what it missed; that is an operator's explicit act.

- **A subscription is replaced only when its publication list actually
  changes.** Comparison is by set, because PostgreSQL returns the list in its
  own order and comparing sequences would re-create a correct subscription on
  every restart — which, with `copy_data = false`, silently loses everything
  that happened in the gap. `synccheck` restarts a node and requires
  `action=unchanged`.

- **The row filter columns are in the replica identity, via a unique index
  rather than `REPLICA IDENTITY FULL`.** A publication row filter naming a
  column PostgreSQL cannot see in an UPDATE is refused *at write time* —
  `cannot update table ... Column used in the publication WHERE expression is
  not part of the replica identity` — so without this, every UPDATE on
  `module_records` would start failing the moment a publication existed, on a
  node that may not even be the one syncing. `FULL` also fixes it and costs
  full-row WAL plus a sequential scan on apply.

- **`NEXUSCORE_SYNC_ENABLED` defaults to off, for the scheduler's reason rather
  than the rule engine's.** What needs consent is not a capability — a
  replicated row causes nothing to happen — it is that switching it on issues
  DDL against the operator's database, and against a schema that needs
  migration 0006 first. Every way it cannot work is a boot failure naming what
  is wrong: client-only role, memstore, `wal_level != logical`, missing
  `sync_scope` column, `host:port` peer.

- **Peer addresses are redacted in the startup log.** They were not, and
  `synccheck` caught it: Part L logs the peer list, which was right when a peer
  address was a host and a port, and became a way to write a database password
  into every collected log the moment a peer address became a connection
  string. Anything logging a peer from here on wants `sync.RedactPeerAddr`, or
  better, `sync.SubscriptionName`, which is derived and carries nothing.

- **Tasks are not replicated and never will be**, and secrets are permanently
  out of scope. Part 5 already argued the first: a task is a statement about
  work in *this* node's process, and a replicated `running` task from a node
  that is down is worse than no record. That is now written down beside the
  code that would have to do it.

## Act on these

- **A module cannot choose its own `sync_scope`, so `local-only` is currently
  reachable only by writing SQL.** `store.Record` carries the field and both
  stores round-trip it, but `CoreService.SaveRecord` has no scope on the
  request, so every module-written row is `module-match`. This is the obvious
  next increment and it is additive-only — one optional field on
  `SaveRecordRequest`, the shape Plan K demonstrated. Until it exists, the
  feature's most important value is the one nothing can use. Decide at the same
  time whether an *absent* field means "module-match" (agreeing with the
  column's DEFAULT) or "whatever the module said last time"; the first is the
  only one that survives a module being restarted by a different operator.

- **Nothing reconciles two nodes that write the same primary key**, and with
  ids being `gen_random_uuid()` nothing will collide by accident — which means
  the failure mode is not corruption but the *absence* of a failure mode
  anybody has thought about. Before any plan lets two nodes write the same
  logical row, decide whether that is single-primary-per-record (a node owns
  its module's rows, which is what the current design implies) or something
  else. The constraint says no multi-master; what it does not say is what
  happens when someone does it anyway.

- **A subscriber only receives a module's rows if the publisher publishes that
  module, and a publisher only publishes modules it runs.** So a node holding
  rows for a module it does not run — an aggregate node, most obviously —
  cannot pass them on to a plain server that does run it. `Manager.Missing`
  reports the gap and the startup log warns about it, which is the honest
  minimum; closing it means either publishing per-module for every module *seen
  in the table* rather than every module configured, or deciding that an
  aggregate node is a sink and never a source. The second is simpler and is
  probably right, but it is currently true by accident rather than by decision.
  `TestFiltersAgreeWithReplicates` documents the gap as the exact place where
  the Go rule and the SQL filters are allowed to disagree.

- **Nothing reports replication health.** `pg_stat_subscription` knows whether a
  subscription is streaming, how far behind it is, and whether its worker keeps
  dying; Core reads none of it after startup. The failure this leaves open is
  the one this whole design is otherwise careful about: a node that looks
  configured and is not replicating. `GET /api/v1/config` should report the
  role, the peers and each subscription's state — part 6 already asked for the
  first two and it is now about six lines, with `Manager.Role()`,
  `Manager.Peers()` and one query behind it.

- **An orphaned replication slot pins the publisher's WAL forever, and nothing
  here notices.** Dropping a subscription drops its slot on the peer, which
  needs the peer to be reachable; a node decommissioned while its publisher was
  down leaves a slot that grows the publisher's disk until it fills.
  `DropSubscription`'s error explains the manual recovery, which is better than
  nothing and is not a monitor. If a later plan adds any operational surface at
  all, this belongs on it — it is the one failure in this part that takes a
  server down rather than making data late.

- **A node still does not know its own identity, and this part did not need
  it.** Part 6 said to pick a source before writing the handshake. There is no
  handshake — subscription names are derived from a hash of the peer's
  connection string, which is stable, order-independent and needs no identity —
  so the decision is genuinely deferred rather than dodged. It comes back the
  moment a row needs to record *which node wrote it*, which is the first thing
  any conflict story, any audit trail, and any "why is this here" question
  needs. `NEXUSCORE_NODE_ID` remains the right answer for the stated reason: it
  survives a rebuild, and a hostname collides on two containers from one image,
  which is this project's own deployment.

- **Replication is between databases, so a node with a peer it cannot reach
  fails only that peer — but a node whose *own* PostgreSQL is misconfigured
  fails at boot.** That asymmetry is deliberate and it is worth keeping in mind
  when adding anything: local misconfiguration is the operator's mistake and
  should stop the process; a remote node being down is Tuesday, and PostgreSQL
  already retries it. Do not "improve" the second into the first.

- **`autotest.sh` step 15 skips its two-node half by default, and a skipped
  check protects nothing.** It needs two databases with `wal_level = logical`;
  bringing up two is four lines of compose and nobody has written them.
  `deploy/docker-compose.dev.yml` defines one Postgres. A second service — and
  the two `NEXUSCORE_SYNC_TEST_DB_*` values pointing at them — would move the
  only real proof of this part from "possible" to "on by default", which is the
  difference between the pgstore tests running and the pgstore tests existing.
