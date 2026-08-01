# Plan I — guidance for the next plan

> **Superseded.** Now `docs/ROADMAP.md` part 3. Kept for history; not maintained.

Forward-looking notes from merging Plan I (the rule engine). The factual
record — what it added, the files, the rule shape, the env vars, how to run and
verify it — lives in `mention.md` / `docs/REFERENCE.md`. Defects live in
`docs/KNOWN_BUGS.md`. This file is only the things worth acting on in a later
plan.

Plan I blocks Part N (the workflow engine), and Part N is the plan most of this
file is addressed to.

## Resolved — do not re-litigate

- **The engine sits on top of the bus, and the bus was not changed to
  accommodate it.** One function was exported (`eventbus.Matches`, previously
  the private `matches`) so that rules match topics with the *same* matcher
  delivery uses instead of a second copy that can drift. `Bus`, `Event`,
  `Subscribe` and `Publish` are untouched. Keep it that way: if a later plan
  wants another topic condition, it belongs in `rules.Rule.Match`, not in the
  bus. There is one topic matcher in the Core and there should never be a
  second.

- **Not blocking `Publish` is structural, not a promise.** The engine is an
  ordinary subscriber draining its own channel on its own goroutine, so
  `Publish` drops for it exactly as it does for a slow SSE client, and the
  engine may safely do slow work inline. `rulescheck` holds the engine inside
  an action that never returns and then publishes 6096 events in ~4 ms. Do not
  "improve" this by having the engine evaluate inside `Publish`; that trades
  the whole design for a latency figure nobody asked for.

- **Rule persistence is its own interface, and that was the right call.**
  `rules.Store` (Create/List/Update/Delete) is separate from `store.Store`,
  satisfied by `memstore.Store` and `pgstore.Store` as a second interface on
  the same type. `store.Store` was not widened a third time. `KNOWN_BUGS.md`
  **KB-19** asks for exactly this shape; Plan I is the worked example to copy
  when splitting it.

- **The reload mechanism is settled: explicit `Reload()`, with an optional
  poll.** The plan left the choice open. `Engine.Reload(ctx)` re-reads and swaps
  the rule set atomically and is what a rules API should call after every
  write; `Config.ReloadInterval` (`NEXUSCORE_RULES_RELOAD_INTERVAL`) additionally
  polls, for deployments where rules are written straight into Postgres with
  nothing in-process to call it. Do not replace the explicit call with a poll —
  a poll alone gives every rule change a staleness window nobody can shorten.

- **Chaining is allowed and bounded at 3 hops.** A rule-produced event may
  match further rules; the engine tracks depth per published event id and
  ignores anything at the limit. It exists because the easiest rule to write
  (`*` → republish) is an infinite loop, and because chaining is the feature
  Part N is built on. The depth lives in the engine, not on `eventbus.Event` —
  putting a rules concern in the type every module and the HTTP API share would
  be a wire-visible change for a problem that is entirely internal.

- **A rule action carries the payload through unchanged.** The publish action
  changes the topic and the source, never the body, because the point is to put
  an existing payload in front of a different consumer and that consumer
  expects the shape its own topic documents. Any later action that *transforms*
  a payload is a new action kind, not a change to this one.

## Act on these

- **The engine has no CRUD surface, and that is now the single highest-value
  change in the repo.** `KNOWN_BUGS.md` **KB-1** went from "nothing can trigger
  a module" to "a rule can, and nothing can write a rule". The only way to get
  a rule in front of a running Core is `INSERT` into the `rules` table, which
  also means `memstore` deployments can never have one. `GET/POST/PUT/DELETE
  /api/v1/rules` behind the admin token, calling `Engine.Reload()` after each
  write, closes it — the engine already exposes `Reload` for precisely this and
  nothing calls it. Three things to get right when you do it:
  - `main.go` currently constructs the engine and never keeps the handle
    (`defer engine.Close()` only). The API needs it, so it has to be passed to
    `api.New` — an additive parameter alongside the store and the manager.
  - Validation already exists (`Rule.Validate`, enforced by both stores). A
    `400` should be that error, not a second copy of the rules.
  - Rules are the first admin resource where the *body* is interesting. Keep it
    the JSON shape of `rules.Rule`, which already has tags.

- **Spend controls are overdue, not hypothetical (KB-2).** One row pointing
  `module.notepadpp.file_changed` at `module.ai.completion_request` is a working
  unbounded spend path, and a folder restore is thousands of events. The
  chain-depth bound does not help — those are distinct depth-0 events. The
  limit belongs on whatever gains the ability to publish requests, which is now
  a real component with a real name: a per-source rate limit and a spend
  ceiling on the rule engine, with a documented behaviour when it trips.
  **Do it in the same plan as the CRUD surface**, because that is the plan that
  makes the path reachable by anyone who is not editing SQL.

- **`NEXUSCORE_RULES_ENABLED` defaults to off, and should stay off until KB-2
  is done.** It is a speed bump, not a control — it says "an operator turned
  this on deliberately", nothing more. Once there is a rate limit and a spend
  ceiling, revisit whether the default should flip; before that, leaving it off
  is the only thing standing between a fresh install and an unbounded trigger
  path.

- **The two-watchers loop (KB-9) is now writable.** A rule answering
  `module.obsidian.note_changed` with a `module.notepadpp.write_request` and a
  rule doing the reverse is an unbounded write loop across two modules, and the
  engine's chain bound cannot stop it: the chain leaves the engine on every pass
  (engine → module → filesystem → module → engine), so each `note_changed`
  arrives as a fresh depth-0 event. This was a hypothetical in Plan H's notes.
  It is a thing someone can now do with two `INSERT`s. Settle folder ownership,
  or refuse overlapping roots at startup, before the rules API ships.

- **Decide what "who is allowed to ask" means before Part N.** KB-1 argued that
  an orchestration component is the only fix that answers that question rather
  than dodging it. Plan I answers half: a rule says *what* may be published, and
  an operator says which rules exist. It has no notion of an author, a tenant,
  a budget or a time window. Part N will want at least the last of those — the
  plan's own Scope named a time window as an example condition and the Expected
  result's "at minimum" list did not include it, so it was deliberately left
  out. Adding it is one field on `Rule`, one clause in `Match`, one column, and
  one line in each store; do it there rather than inventing a second condition
  mechanism.

- **Two rules matching one event both fire, in store order, and nothing says
  which won.** That is fine for routing and wrong for a workflow: Part N will
  need ordering, and probably a "stop after first match" mode. Both are
  additive (`Rule.Priority`, an engine-level flag) and neither should be
  retrofitted as a special case of the action.

- **There is no way to see what the engine did without reading logs.**
  `Engine.Stats()` returns two counters and nothing exposes them. Every
  rule-published event is in the store with `"source":"rules"`, which is the
  honest audit trail today, but "which rule fired" is only in a Debug log line.
  A `rule_id` on the follow-on event would make the trail complete — note it
  cannot go on `eventbus.Event` without widening the shared type, so it is a
  payload-envelope decision, and this package deliberately does not wrap
  payloads. Worth settling with the CRUD surface, when rules have ids anyone
  has seen.

- **The engine falls behind silently, like everything else on this bus
  (KB-8).** It does its `Store` write and its notify callback inline on the
  evaluation goroutine, so a slow store means dropped events — dropped by the
  bus, with no counter and no log line, exactly as documented for every other
  subscriber. That is deliberate (the alternative is blocking `Publish`) and it
  is one more reason KB-8's "make the drop observable" matters: the rule engine
  is the first subscriber whose dropped event means an action did not happen.

- **The `notify` action has no user.** It calls a `NotifyFunc` the Core does not
  configure, so today it logs a warning and does nothing. It exists because the
  plan named "which module name to notify" as an action, and it is the seam for
  routing to a module by *name* rather than by topic — which is what a workflow
  step is. Part N should either use it or delete it; leaving a documented action
  kind that does nothing is worse than either.

- **`memstore` loses rules, and rules are configuration, not history.** That is
  the memstore bargain and it should not be special-cased, but it does mean the
  rule engine is a Postgres feature in practice. Say so wherever rules get a UI.

- **Nothing has run a rule against a real Core in this repo's CI.**
  `rulescheck` proves the engine against the real bus and store in one process;
  `TESTING.md` §14 is the manual procedure for a real Core, and it needs
  Postgres. The missing link is the same one KB-1 describes: with an API, the
  whole path becomes testable in `smoke-test.sh` with no database at all
  (create a rule, POST a webhook, assert two events). Add that step in the same
  plan.
