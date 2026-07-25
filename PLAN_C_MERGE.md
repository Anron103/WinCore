# Plan C — guidance for the next plan

Forward-looking notes from merging Plan C (web admin dashboard). The factual
record — what it added, file disposition, how to run/build/test, the CORS and
SSE details, verification performed — lives in `mention.md`. This file is only
the things worth acting on in a later plan.

- **The dashboard is built against the API contract, not against any module.**
  When Parts D–H add real modules (Discord/Telegram/…), the module rail and
  event stream need no changes — they already handle all four module statuses
  and arbitrary event topics/payloads. Don't special-case modules in the UI.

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
