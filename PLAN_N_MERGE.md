# Plan N — guidance for the next plan

> **Superseded.** Now `docs/ROADMAP.md` part 8. Kept for history; not maintained.

Forward-looking notes from merging Plan N (the Workflow Engine). The factual
record — what it added, the files, the migration, the DDL, the env vars, the API
routes, how to run and verify it — lives in `docs/REFERENCE.md` ("Plan N").
Defects live in `docs/KNOWN_BUGS.md`. This file is only the things worth acting
on in a later plan.

Plan N is the first component that **waits**. A rule fires and forgets; a
schedule fires and forgets; a workflow dispatches a request and holds a
subscription open until the answer arrives or its timeout expires. Almost
everything below follows from that one difference, including the compromise the
plan did not anticipate.

## The conflict this plan hit, and how it was settled

The plan's Expected result says each step waits for "the corresponding result
event", and its own headline example is a Discord notify gating an Obsidian
write. **Neither of those modules publishes a result.** Only the AI module does
(`module.ai.completion_result`); Discord, Telegram, Obsidian and Notepad++
publish nothing back, which `docs/ROADMAP.md` part 1 has recorded as an open gap
since Plan H. Requiring a result topic would have made the engine usable with
one of five modules.

So `Step.ResultTopic` is **optional**: with one, the step waits and branches on
the answer; without one, publishing the request is the whole step. That is the
honest limit and it is stated in the type, not hidden — a step against a stopped
module and a step against a working one produce the same outcome when there is
nothing to wait for. Do not resolve this by making the field required. Resolve
it by giving those four modules result topics, which is part 1's item and stays
part 1's item, and which the engine then uses with a one-field change.

## Resolved — do not re-litigate

- **A step is an event on the topic the module already listens to.**
  `module.<id>.<action>_request`, composed rather than stored. No gRPC client,
  no module handle, no import of `core/internal/module`. If a later part wants a
  workflow to reach a module some other way, the answer is that the module
  should publish that capability on a topic — not that this package should learn
  to dial.

- **Correlation is by the request event's id, read from `event_id`.** Two runs
  waiting on one module's result topic would otherwise take each other's
  answers, and a workflow would branch on another workflow's outcome.
  `CorrelateAny` is the opt-out, spelled as a sentinel so the unsafe choice is
  something an operator typed. **Any module that grows a result topic must echo
  `event_id`** — that convention is now load-bearing rather than a nicety.

- **Branching is a list with per-step conditions, not a graph.** It cannot
  cycle, which is what makes `MaxSteps` × `MaxStepTimeout` a real bound on a run
  rather than a hope.

- **A skipped step is not an outcome**, and **a run that executed a failing step
  reads `failed` even if a later compensating step succeeded.** The compensation
  happened; the failure still did.

- **Interrupted runs are abandoned, not resumed** — the plan's step 5 decision.
  The engine cannot know whether the step it was waiting on happened, no module
  here is idempotent, and nothing carries a deduplication key. The way to
  reopen this is not to argue about it but to give a step a declared
  idempotency, at which point resume becomes reachable for the steps that claim
  it and stays refused for the rest.

- **The engine ignores its own events, and that one line is the whole loop
  guard.** A rule needs a chain-depth counter because a rule's output is meant
  to feed other rules; a workflow step's output is meant for a module.

- **A run executes on its own goroutine and `dispatch` never blocks**, so the
  plan's second constraint is structural rather than a promise. `workflowcheck`
  wedges a run inside a ten-minute step and then publishes 5000 events in
  milliseconds. Do not "improve" this by executing steps on the subscription
  goroutine.

- **Persistence is two interfaces composed (`Definitions` + `Runs`), not one
  widened.** This is the first part whose persistence is genuinely two concerns,
  which is why it is the first to compose rather than to list — the shape
  `store.go` argues for and `KNOWN_BUGS.md` KB-19 asks for.

- **The API shipped with the engine.** The rule engine shipped without one and
  had to be retrofitted (KB-1). Doing that twice would have been a decision.

## Act on these

- **A workflow bypasses the rule engine's spend controls completely, and this is
  the sharpest thing this part leaves open.** KB-2's rate limit and total
  ceiling are counters inside `rules.Engine`; nothing consults them when a
  workflow step publishes into `module.ai.completion_request`.
  `NEXUSCORE_WORKFLOWS_MAX_CONCURRENT_RUNS` bounds concurrency, not spend — 16
  runs of a 5-step workflow is 80 requests, repeatedly, for as long as the
  trigger keeps matching. The limit was always argued to belong "on whatever
  gains the ability to publish requests"; there are now two such components and
  it is on one. Lift the limiter out of `rules.Engine` into something both hold.
  It is a small change now and a much larger one after a third publisher exists.

- **`rules.ActionNotify` still has no user.** Part 3 said Part N should use it
  or delete it. Part N did neither: a workflow step routes to a module by name,
  which is what `notify` was the seam for, but it composes a topic instead. That
  was right for this part; it still leaves a documented action kind that does
  nothing. Delete it, or wire it to the workflow engine's dispatch.

- **A step's payload is the trigger's, unchanged, so the second step cannot use
  the first step's answer.** "Summarise this, then write *the summary*" is not
  expressible. This is the most likely next request from anyone who uses this,
  and it is deliberately not built — the moment a step can construct a payload
  there is an expression language to specify, validate and version. The smallest
  honest version is "the previous step's result payload becomes this step's
  payload", as one boolean per step. Not a template.

- **Nothing links a run to the events its steps produced.** The run stores
  `trigger_event_id` and each request event carries `"source":"workflows"`, but
  there is no `run_id` on the event, so "what did run X publish" is a
  timestamp-range guess. Same gap part 3 records for rules (`rule_id`), same
  shape: it cannot go on `eventbus.Event` without widening the shared type, so
  it is a payload-envelope decision. Settle it once, for both engines.

- **Two workflows matching one event both start, concurrently, with no defined
  order** — the ambiguity part 3 records for rules, inherited. Part 3 predicted
  Part N would need `Rule.Priority`; it did not, because a workflow's steps are
  ordered inside the workflow. But if ordering ever matters, decide it once and
  apply it to both engines.

- **`memstore` loses workflows *and* their runs**, so on memstore the step-5
  restart guarantee degrades to "within one process's life". Sharper than the
  rules version of the same bargain, and worth saying wherever workflows get a
  UI.

- **A run holds no record of which steps were skipped.** `Run.Step` is the last
  step executed, so a branching run that skipped 2 and 3 and executed 4 reads
  "step 4 of 5" and is indistinguishable from one that ran all four. Fine for a
  line, first question asked about a branch. A per-step outcome list is the
  answer; decide its retention at the same time.

- **Nothing has run a workflow against a real module process.** `workflowcheck`
  plays the module half in-process on the real bus, which proves the engine and
  the convention but not that a real module answers on the topic the step
  composed. `aicheck` already drives a real AI module over gRPC; joining them
  closes the gap between "the convention is implemented twice" and "the two
  implementations agree".

- **The concurrency limit refuses silently after the first log line.** A refused
  run is counted in `Stats().Refused` and logged once per hundred — no event, no
  row, nothing a dashboard notices. Same shape as the rule engine's refused
  actions, and it should get the same answer, whatever that turns out to be.
