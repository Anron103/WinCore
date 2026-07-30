# Plan C — guidance for the next plan

> **Superseded.** Now `docs/ROADMAP.md` part 2. Kept for history; not maintained.

Forward-looking notes from merging Plan C (web admin dashboard). The factual
record — what it added, file disposition, how to run/build/test, the CORS and
SSE details, verification performed — lives in `mention.md`. This file is only
the things worth acting on in a later plan.

Plan C is independent of the module/gRPC lineage; that one's notes are in
`PLAN_BDEFGH_MERGE.md`.

- **The dashboard is built against the API contract, not against any module.**
  Plans D, E, F, G and H all confirmed this: none of the Discord, Telegram, AI,
  Obsidian or Notepad++ modules needed a dashboard change at all — each appears
  in the module rail and its events in the stream, unmodified. Part H is done
  and cost the dashboard nothing; keep it that way for whatever comes next, and
  don't special-case modules in the UI.

- **The module rail is ready for a status the Core doesn't yet report.** It
  already handles all four statuses, but `failed` was effectively unreachable
  until Plan D's review made Core survive a module that fails to start. If a
  later plan adds health polling and a fifth "unhealthy" status
  (`PLAN_BDEFGH_MERGE.md` argues it should, now that five modules answer it and
  three of them — AI, Obsidian and Notepad++ — visibly flip while still
  running), the rail is where it surfaces — check `ModuleRail` renders an
  unknown status legibly rather than blank.

- **The event stream is where a request/result pair would be read.** Plan F's AI
  module publishes `module.ai.completion_result` events whose payload is JSON
  carrying a possibly long `completion` string. The stream view's best-effort
  base64 decode renders them, but nothing pretty-prints or wraps them. If the
  dashboard ever grows a per-topic renderer, that pair is the first useful case.

- **Keep the HTTP/SSE contract stable and additive.** `web/src/api/client.js` is
  the single place the shapes live. Adding fields is safe; renaming or removing a
  field breaks the dashboard silently. If a route's shape must change, change it
  there in the same commit.

- **Leave the widened CORS alone.** If a later deployment serves the static build
  from the Core's own origin, the Plan C CORS widening (Authorization +
  PUT/DELETE) becomes moot for that deployment but harms nothing — keep it so a
  separately-hosted dashboard still works.

- **Carry the keyring-list caveat forward.** The secrets list only shows keys
  written through the API; out-of-band keyring entries won't appear. It's
  documented in `web/README.md` — keep that note wherever secrets UI evolves so
  it isn't mistaken for a bug.
