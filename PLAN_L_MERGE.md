# Plan L — guidance for the next plan

> **Superseded.** Now `docs/ROADMAP.md` part 6. Kept for history; not maintained.

Forward-looking notes from merging Plan L (the cluster manager scaffolding).
The factual record — what it added, the files, the role and peer shapes, the
env vars, how to run and verify it — lives in `docs/REFERENCE.md` ("Plan L").
Defects live in `docs/KNOWN_BUGS.md`. This file is only the things worth acting
on in a later plan.

Plan L blocks Part M (the Sync Manager), and Part M is the plan every line of
this file is addressed to. Plan L depends on nothing, and deliberately does
nothing: no node behaves differently for having a role. That is the whole point
of merging it separately — the membership vocabulary exists, with tests, before
the first thing that has to agree with it across a network.

## Resolved — do not re-litigate

- **Three roles, and "unknown" is not a fourth.** `client-only`, `server`,
  `server+aggregate` are a closed set for the reason `tasks.Status` is: a node
  that could invent a role makes "which machine holds the shared state"
  answerable only by someone who knows every node's private vocabulary. A peer
  whose role has not been learned carries the **zero value**, which `Valid()`
  rejects — that is "nobody has asked", not a role. Adding `RoleUnknown` would
  make the not-yet-known case indistinguishable from a configured one, which is
  exactly the confusion the zero value avoids.

- **A role changes by restart, and there is no mechanism to change one at
  runtime — not now and not later.** This is the project's decision that
  multi-node behaviour is config-driven rather than negotiated, and the
  consequences are the reason it is worth keeping: no renegotiation to race
  with, no split brain, no state machine that can disagree with the operator.
  `Manager` is immutable after `New` and has no mutator at all; `clustercheck`
  asserts that on the method set, so a later "small" convenience cannot arrive
  without this argument being had first.

- **The default is `client-only`, the least privileged of the three.** A wrong
  default that silently believes it is a server is one whose absence other nodes
  notice much later, as data nobody kept. A machine that should serve says so.

- **Case and surrounding whitespace are tolerated; synonyms are not.**
  `NEXUSCORE_ROLE=" Server "` is typing, not meaning. `aggregate` and `primary`
  are refused, because a second name for a role is a second vocabulary and the
  closed set exists to prevent exactly that.

- **An unrecognized role is a boot failure naming the variable and listing the
  three values — it never falls back to the default.** The failure this prevents
  is quieter than a bad time zone: a typo that demotes a server to a client
  produces a Core that works perfectly and keeps nothing. The role is resolved
  to a typed `cluster.Role` inside `config.Load`, the same place and for the
  same reason `NEXUSCORE_SCHEDULER_TIMEZONE` is resolved to a `*time.Location`.

- **`NEXUSCORE_PEERS` splits like `NEXUSCORE_CORS_ORIGINS` but refuses a
  repeated address, like `NEXUSCORE_MODULES` does.** That pair is not
  inconsistent. Trimming and dropping blanks makes `"a, b,"` and `"a,b"` the
  same list; a duplicate is always a typo or a bad paste, and both silent
  options are wrong — deduplicating hides the mistake, keeping both has Part M
  open two connections to one node and count it twice.

- **A peer address is not validated for shape, and that is deliberate.**
  Whether a peer address is `host:port` for gRPC, a URL, or something else is
  the transport question Part M answers; validating it now would presume that
  answer and reject a form the eventual design wants. What is validated is what
  is knowable today: non-empty, unique.

- **`Node.ID` exists beside `Node.Addr` even though they are equal in every
  record this part can produce.** Identity comes out of a handshake and there is
  no handshake yet, so the address is the only identity there is. The field is
  separate because the moment a peer answers for itself the two stop being the
  same string — a node that moves address is the same node, and a list keyed by
  address cannot say so.

- **`Node.LastSeen` is on the struct before anything can set it.** The shape of
  a peer record is what Part M gets written against; a field that appears
  together with the networking is a field nothing written earlier can mean.

- **The peer list is static and has no reload.** Changing peers is a restart,
  for the same reason changing a role is. The rule engine and the scheduler poll
  their stores because rules and schedules are *data*; membership is
  configuration, and an operator who edits it is already at the machine.

- **`Manager.Peers()` returns a copy.** An admin surface that sorts or annotates
  the list must not reorder the Manager's own out from under everything else
  reading it. `Node` holds no reference types, so copying the slice copies the
  peers.

## Act on these

- **Nothing distinguishes `server` from `server+aggregate`, and Part M must
  either give that difference behaviour or delete the third role.** Today the
  two values differ only in spelling — the aggregate node is defined as "the one
  that holds the merged view", and nothing merges anything. A role that names a
  capability the system does not have is documentation pretending to be
  configuration, and it will be quoted back as though it were load-bearing.
  Whatever M builds, the first assertion in its harness should be that a
  `server+aggregate` node does something a `server` node does not.

- **No node knows its own identity or its own address, and Part M needs both.**
  `Manager` holds a role and a list of peers; it does not hold "who am I". A
  peer that dials in has to be told who it reached, and an aggregate node
  reconciling two copies has to record which node each came from. There are
  three usual sources — configured (`NEXUSCORE_NODE_ID`), derived from the
  hostname, or generated once and persisted — and they are not equivalent: the
  first survives a rebuild, the second collides on two clones of the same
  image, the third needs a store that exists before the first sync. Pick before
  writing the handshake, because the id ends up in every synced record.

- **A node cannot tell that a peer address is its own, and the ordinary
  deployment makes that likely.** The obvious operational move is one
  `NEXUSCORE_PEERS` value pasted into all three nodes' configuration, which
  gives every node itself as a peer. Nothing here can detect it — the local
  listen address is `cfg.ListenAddr`, which is frequently `:8080` and matches no
  peer string — so it costs nothing today and becomes a node syncing with
  itself the moment M dials. The cheap fix at that point is the handshake: a
  node that recognises its own id hangs up. Doing it by string comparison on
  addresses will not work, and should not be attempted.

- **`GET /api/v1/config` should report the role and the peers, and it is now
  about four lines.** The endpoint already reports `listen_addr`,
  `cors_origins`, `database` and `secrets_backend` — how this Core is
  configured, never a secret — and a node's role is the single most useful thing
  on that list once there is more than one node. `Manager.Role()` and
  `Manager.Peers()` are read-only and exist for exactly this; the plan left the
  wiring out because it was not required, not because it is unwanted. It lands
  naturally in the same plan as the schedules and tasks admin surface (parts 4
  and 5), which is already one `Server` field and one `main.go` line each.

- **The role gates nothing, so today it is a label.** A `client-only` Core
  serves every route a `server` does. That is correct for this part — there is
  no sync surface to refuse — but it means the first thing Part M adds is also
  the first thing that can be misconfigured into being useless: if the sync
  endpoint does not check the local role before answering, a client-only node
  will happily serve as a server and the configuration becomes advisory. Check
  the role at the point of service, not at startup, so the answer cannot drift
  from the value being logged.

- **Decide what a node's role means for `module_records` before writing the
  first replication, and write the tasks exclusion down beside it.** Part 5
  already argues that a task must **not** be replicated — it is a statement
  about work happening in *this* node's process, and a replicated `running`
  task from a node that is down is worse than no record. The role vocabulary
  now gives that a place to live: `server+aggregate` holds merged
  `module_records` and events (`docs/ARCHITECTURE.md` §7, which also puts
  secrets permanently out of scope), and no role holds another node's tasks.
  One sentence in M's plan; an argument if it is left until M's review.

- **`clustercheck` proves a negative, and negatives rot quietly.** The
  no-networking constraint is checked by giving a Core a peer address the
  harness owns and asserting nothing connects within two seconds of a fully
  started Core. That is a real check today and it is the *only* thing standing
  between "we chose not to dial" and "we forgot we said we would not". When M
  makes dialling correct, do not delete the check — invert it: the same harness,
  asserting the connection now happens and carries the handshake. A negative
  check deleted rather than replaced is how a constraint becomes folklore.
