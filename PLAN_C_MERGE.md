# Plan C — guidance for the next plan

Forward-looking notes from merging Plan C (web admin dashboard). The factual
record — what it added, file disposition, how to run/build/test, the CORS and
SSE details, verification performed — lives in `mention.md`. This file is only
the things worth acting on in a later plan.

Plan C is independent of the module/gRPC lineage; that one's notes are in
`PLAN_BD_MERGE.md`.

- **The dashboard is built against the API contract, not against any module.**
  Plan D confirmed this: the Discord module needed no dashboard change at all —
  it appears in the module rail and its events in the stream, unmodified. Keep
  it that way for Parts E–H; don't special-case modules in the UI.

- **The module rail is ready for a status the Core doesn't yet report.** It
  already handles all four statuses, but `failed` was effectively unreachable
  until Plan D's review made Core survive a module that fails to start. If a
  later plan adds health polling and a fifth "unhealthy" status
  (`PLAN_BD_MERGE.md` argues it should), the rail is where it surfaces — check
  `ModuleRail` renders an unknown status legibly rather than blank.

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
