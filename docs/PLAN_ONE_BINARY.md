# PLAN — one executable, configured from a web page

**Status: agreed, not built.** The session that wrote this fixed §9.3 and step
15 and deliberately stopped there. This is the shape the next session should
build, and the reasoning behind each choice, so it does not get re-litigated.

**The two sentences it has to satisfy**, in the words they were asked in:

> one executable for core with hooks to execute modules from CLI or from web

> all configuration done on a web page — everything except the secrets-at-rest
> key

---

## 1. Where it stands today

| Thing | Today | Wanted |
| --- | --- | --- |
| Binaries on disk | `nexuscore.exe` + one `.exe` per module, 5 files, ~86 MB | one `.exe` |
| Dashboard | a Vite dev server on another port, proxying to Core | served by Core on its own port |
| Configuration | ~40 `NEXUSCORE_*` environment variables, read once at boot | a page, with the env still winning |
| Starting a module | `NEXUSCORE_MODULE_<X>_COMMAND` names a binary Core spawns | a name Core already knows, startable from CLI or the page |

Three separate problems that look like one. They are worth doing in this order,
because each is useful on its own and the last is the only one that touches the
security boundary.

## 2. Step one — Core serves the dashboard

`go:embed web/dist` and one `http.FileServer` fallback on the existing mux,
after the `/api/` routes. `web/dist` is already built and already in the tree.

- **Smallest real progress, and independently shippable.** It deletes a whole
  section of MANUAL_TESTS §5 — the port trap, the proxy, the `connecting…`
  badge that was KB-54 — because there is no second origin any more.
- The widened CORS that ROADMAP part 3 left alone can then be narrowed, since
  same-origin is the normal case rather than the deployment case.
- **Check it needs:** the existing §5 checklist, run against Core instead of
  the mock, plus one assertion that `GET /` returns the dashboard and
  `GET /api/v1/modules` still returns JSON. A file server mounted at `/` that
  shadows an API route is the one way this goes wrong.

## 3. Step two — modules as subcommands of the same binary

`nexuscore module <name>` runs what `modules/<name>` runs today. `main()` looks
at `os.Args[1]`; everything else is unchanged, because a module already talks to
Core over gRPC and does not care that the process it is in was started by a
different argv.

- The module launcher already spawns a **command line**. It gains a default:
  a module with no `NEXUSCORE_MODULE_<X>_COMMAND` runs `os.Executable()` with
  `module <name>` appended. The variable stays and still wins, so an
  out-of-tree module is exactly as supported as it is now.
- **This is what makes "from CLI or from web" one mechanism rather than two.**
  The web page's start button is already `POST /api/v1/modules/{name}/start`,
  which already exists and already works; the CLI is the same subcommand the
  launcher uses. Neither is a new path.
- **Do not** fold the modules into Core's process. The job object that reaps
  them (KB-7) and the folder-claim marker (KB-9) both assume a process per
  module, and §3 of MANUAL_TESTS is the check that they hold. One binary, still
  several processes.
- **Check it needs:** `scenario-test.sh` unchanged but built as one binary —
  if the whole suite passes with `NEXUSCORE_MODULE_*_COMMAND` unset, the
  default resolved correctly.

## 4. Step three — configuration from the page

A `config.json` beside the binary, read at boot, **under** the environment:

```
environment variable  >  config.json  >  built-in default
```

That order is the whole design. Every existing deployment, every check harness
and all nine MANUAL_TESTS sections set environment variables, and they must go
on winning or this change breaks all of them at once. `scenario-test.sh`
unsets every `NEXUSCORE_*` before it starts precisely so it is hermetic; with
the file below the environment, it stays hermetic.

- `GET /api/v1/config` exists and is read-only. Add `PUT`, admin-token scoped,
  which writes `config.json` and reports **what needs a restart** rather than
  pretending to apply it. Most of Core's configuration is read once at boot and
  a page that implies otherwise is worse than one that says "restart to apply".
- **The secrets key stays out**, and so does anything that would let the page
  read a value back: `GET` returns key names and non-secret values only, which
  is the shape `GET /api/v1/secrets` already has. A UI that can show you the key
  that decrypts your bot tokens has undone the reason the tokens are encrypted.
- `NEXUSCORE_ADMIN_TOKEN` is the awkward one: it authenticates the very route
  that would change it. Let the page set it, and make Core refuse to start with
  an empty one — never let a `PUT` that clears it lock the operator out of the
  API that would put it back.
- **Check it needs:** one that writes a setting through `PUT`, restarts Core,
  and asserts the setting survived **and** that an environment variable naming
  the same setting still overrides it. The second half is the one that would
  otherwise rot.

## 5. What this does not solve, stated now

- **PostgreSQL is still a separate thing to install.** One binary that needs a
  database is still two things to run. `NEXUSCORE_DATABASE_URL` unset already
  means memstore, which is a fine default for a single-node install and loses
  everything on restart. If "one executable" is meant to include the database,
  that is an embedded-store decision (SQLite) and it belongs in its own plan —
  it touches `pgstore`, the migrations and the whole of Plan M's sync.
- **The dashboard has no settings page yet.** Step three is the API half; the
  page is the other half and is the larger of the two.
