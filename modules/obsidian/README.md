# NexusCore Obsidian module

An out-of-process NexusCore module that connects a folder on disk to Core's
event bus in both directions. It watches an Obsidian vault and publishes a
`module.obsidian.note_changed` event whenever anything in it changes; publish a
`module.obsidian.write_request` event and it writes the note.

It has its own `go.mod` and its own `main`, and talks to Core **only** through
the gRPC contract in `proto/module.proto`. It imports `nexuscore/proto` — never
`core/internal/*`; gRPC and `fsnotify` arrive with it.

Almost none of that is in this directory. The watcher, the server lifecycle,
the payload shapes, the path rules and the atomic write live in
`proto/modulekit/folderkit`, shared with the Notepad++ module — the two
were one module typed twice, ~1,500 lines carried in both. What is here is a
`folderkit.Spec`: the module id, the nouns, the settings key and the topic verb.

It knows nothing about Obsidian's internals. A vault *is* a folder of Markdown
files, which is the reason this module is a folder watcher and not an
integration: no API, no plugin, no format. That also makes it **cross-platform
by construction** — the same module runs under Windows Core and Linux Core,
which is what `fsnotify` buys and the only reason a third-party dependency is
here at all.

**It reads no secret.** A vault path is configuration, not a credential, so
this is the first NexusCore module that never calls `CoreService.GetSecret`.

## Event contract

Both topics are in this module's own `module.obsidian.` namespace, which is what
Core requires of anything a module publishes.

Paths in both directions are **relative to the vault root and always
forward-slash separated**, whatever the host OS, so a Windows Core and a Linux
Core watching the same vault put the same string on the bus — and a `path` from
a `note_changed` event can be fed straight back into a `write_request`.

### `module.obsidian.note_changed` — published by this module

```json
{ "path": "daily/2026-07-28.md", "op": "modified", "size": 1183, "hash": "9f86d0…" }
```

```json
{ "path": "archive/old.md", "op": "deleted" }
```

| Field | Meaning |
| --- | --- |
| `path` | Vault-relative path. Always present; this is what a consumer keys on |
| `op` | `created`, `modified`, `deleted` or `renamed` |
| `size` | Size in bytes. Omitted for a deletion and for a file that could not be read |
| `hash` | SHA-256 of the contents, hex. Omitted in the same cases, and above `maxHashBytes` (8 MiB) |

`hash` is worth reading: it tells a real edit from a save that changed nothing,
and it is the same fingerprint this module uses to recognise its own writes.

**A rename is reported against the path the file left**, as `renamed`. Its
arrival at the new path is a separate `created` event — the OS reports the two
halves independently and does not say they are the same file. A note replaced
by an atomic rename (which is what this module and several editors do) is also
reported as `created`, because that is what the filesystem says happened.

### `module.obsidian.write_request` — consumed by this module

```json
{ "path": "inbox/from-telegram.md", "content": "# Note\n\nbody\n" }
```

| Field | Required | Meaning |
| --- | --- | --- |
| `path` | yes | Where to write, relative to the vault root |
| `content` | yes | The note's new contents. May be empty — creating an empty note is a legitimate request |
| `append` | no | Add `content` to the end of the note instead of replacing it. Default false |

By default this is a **whole-file write**, not a patch: whatever is at `path` is
replaced. A folder named in the path that does not exist yet is created; nothing
is ever deleted.

With `"append": true` the module reads the note, adds `content` to the end and
writes the result — still through the same atomic replace, so a reader sees the
old contents or the new ones and never a half-written note. One newline is
inserted if the note did not end in one, so an addition cannot be joined onto the
last line. Appending to a note that does not exist creates it.

Append exists for the scenario engine writing a capture back into the note that
produced it (docs/ORDER_OF_WORK.md B5). The engine does not hold the note's text
— a copy in Core would go stale against Obsidian sitting open on the file — so
the module that owns the vault reads it one instant before writing.

Unknown fields are ignored in both directions, so fields may be added later
without breaking an existing publisher — the same additive-only rule the proto
contract states.

**A write is not acknowledged.** There is no result topic and no
`note_changed` for a note this module wrote itself (see below), so a publisher
that needs to know the write landed has to look — the file is on disk, or the
module logged why it is not.

**A request with no `content` field is refused, not treated as empty.** An empty
`content` is honoured; an absent one is an error. The two are not the same
request, and the distinction is here because `note_changed` and Notepad++'s
`file_changed` carry `{path, op, size, hash}`: a rule forwarding one of them
straight here used to unmarshal cleanly and overwrite a note with nothing, with
no error anywhere. `docs/SCENARIO_AUDIT.md` §2.1.

### `module.obsidian.read_request` — consumed by this module

```json
{ "path": "inbox/handoff.md" }
```

`note_changed` says a note changed and cannot say what is in it — by design, so
that saving a large note does not put its bytes on the bus and into the event
store for every subscriber. Anything that wants the contents asks for them here.

Unknown fields are ignored, so a `note_changed` **or** a `file_changed` payload
is a valid read request as it stands: it carries `path` plus fields this does not
need.

### `module.obsidian.read_result` — published by this module

```json
{ "path": "inbox/handoff.md", "content": "# Note\n", "event_id": "9f8…" }
{ "path": "gone.md", "event_id": "9f8…", "error": "open …: no such file" }
```

| Field | Always | Meaning |
| --- | --- | --- |
| `path` | yes | The note that was asked for, in cleaned vault-relative form |
| `content` | yes | The whole note. Empty when `error` is set |
| `event_id` | yes | The id of the `read_request` this answers — the correlation convention `proto/README.md` states |
| `error` | no | Why the note could not be read. Set means `content` is empty for a reason, not because the note is |

Every request is answered, including the ones that fail: a consumer has no other
way to tell "this note could not be read" from "this module is not running".

**The field names are `write_request`'s on purpose.** A `read_result` forwarded
unchanged *is* a valid `write_request`, so copying a file from one folder module
to another is two plain republishes with nothing in between that has to build a
payload — which is what keeps the rule engine free of a template language.
`scenario-test.sh` step 9 is the check that notices if either half is renamed.

A note larger than the fingerprint ceiling (8 MiB) is **refused rather than
truncated**: a truncated note forwarded to a `write_request` is a silent partial
overwrite of the user's data.

### What is refused, and why

A vault is user data, so a request that could name a file the publisher did not
mean is dropped before anything touches the disk, with the reason logged:

- an absolute path, a Windows drive letter (`C:/…`) or a UNC share (`//host/…`);
- any `..` component, at any depth;
- a backslash — it separates directories on Windows and is a legal filename
  character on Linux, so one payload would mean two different files;
- a NUL byte;
- a hidden component (`.obsidian/`, `.trash/`, `.git/`, `.anything`).

Hidden entries are excluded in **both** directions: not watched, not writable.
`.obsidian` is Obsidian's own machine state and it is rewritten constantly, so
watching it would put a stream of noise on the bus, and one rule in both
directions is easier to reason about than two half-rules.

## Configuration

The vault path is **not** a secret, so it arrives over the environment at spawn
time rather than over gRPC — the convention `proto/module.proto` states for
exactly this kind of setting, in the `NEXUSCORE_<MODULE_ID>_<SETTING>` form the
AI module established. Set it on Core; `grpcmodule` spawns the module with
Core's environment.

| Variable | Required | Meaning |
| --- | --- | --- |
| `NEXUSCORE_OBSIDIAN_VAULT_PATH` | yes | Path to the vault folder to watch |

There is no default, deliberately: guessing at `~/Documents/Obsidian` and
watching the wrong folder is worse than refusing to start. A missing path, a
path that does not exist, or a path that is not a directory is a clear `Start`
failure before anything else happens.

## Running it

Core spawns and supervises the module; it is configured, not wired in code:

```bash
go build -o bin/obsidian ./modules/obsidian

export NEXUSCORE_MODULES=echo,obsidian
export NEXUSCORE_MODULE_OBSIDIAN_COMMAND=./bin/obsidian
export NEXUSCORE_OBSIDIAN_VAULT_PATH="$HOME/Obsidian/MyVault"
go run ./core/cmd/nexuscore
```

Core passes the two addresses over the environment at spawn time —
`NEXUSCORE_MODULE_ADDR` (where this module serves `ModuleService`) and
`NEXUSCORE_CORE_ADDR` (where it reaches `CoreService`) — never over gRPC. To run
the module process yourself instead, set both variables and point Core at it
with `NEXUSCORE_MODULE_OBSIDIAN_ADDR` rather than `_COMMAND`.

## Writing safely

The module **never writes to a note's path directly.** Content goes to a temp
file in the same folder, which is then renamed over the target:

1. `.nexuscore-obsidian-*.tmp` is created alongside the target — same folder,
   because a rename is only atomic within one filesystem;
2. the content is written and flushed to the device;
3. the temp file takes the mode the existing note had (a temp file is created
   `0600`, and silently locking other users out of a shared vault would be a
   surprising thing for a write to do);
4. it is renamed over the target — one atomic operation on Linux and Windows
   alike.

Obsidian very likely has the vault open, and may have this very file open. A
direct write truncates first, so a reader in that instant sees a half-written
note and a crash in that instant loses it. A rename cannot be observed
half-done. The leading dot on the temp file is load-bearing too: this module
ignores hidden entries, so the temp file never produces an event of its own, and
Obsidian ignores dot-files, so a crash mid-write leaves something the vault does
not show as a note.

Writes are served one at a time, so two requests for the same path cannot
interleave into a half-and-half note.

## Not announcing our own writes

Without a guard the loop is immediate: a `write_request` writes a note, the
watcher sees the file change, the module publishes `note_changed`, and any rule
that answers a `note_changed` with a `write_request` runs forever.

The module uses **both** available defences, because each covers the other's
gap:

- **a short window** — the path is remembered for `selfWriteTTL` (5s), which is
  three orders of magnitude more than the gap between the rename and the event
  the OS delivers for it;
- **a content fingerprint** — a change whose SHA-256 is not what we wrote is
  somebody else's, however soon it arrives, and the entry is dropped so
  everything after it is published too.

The window alone would swallow a user's edit that raced our write; the
fingerprint alone would need an entry kept forever. The entry is recorded
*before* the rename, so it cannot lose the race against the event it exists to
suppress.

Consequence worth knowing: an external write of **byte-identical** content
within those 5 seconds is also suppressed. It is a change that changed nothing.

## Watching

- **The whole tree is watched.** `fsnotify` watches one directory at a time on
  both target platforms, so the vault is walked once at `Start` and folders are
  added as they appear.
- **A burst becomes one event.** Saving a note is not one filesystem event — an
  editor truncates, writes in chunks, and may create-and-rename, and Obsidian
  saves while you type. Changes to a path are coalesced until it has been quiet
  for `debounceInterval` (300ms), and no longer than `maxDebounce` (2s) in
  total, so a file being appended to continuously is still reported. Core's bus
  buffers 64 events per subscriber and drops the rest, which is what makes this
  more than tidiness.
- **`chmod` is not a change.** Metadata moved; the note did not.

## Lifecycle

- **Start** reads the vault path (first, because it needs no network), dials
  Core, establishes the watch, and subscribes to
  `module.obsidian.write_request` — then returns. The watch and the subscription
  are both opened synchronously so that failing at either is a `Start` error
  rather than a module that comes up and quietly does nothing. A missing or
  unusable vault is an ordinary failure: `Start` returns a clear error and does
  not retry, and Core's `Manager` isolates it from every other module.
- **Stop** cancels the module's context, closes the watcher, then waits for a
  change already being published and only then closes the connection back to
  Core — in that order, because a publish in flight needs Core reachable to
  finish. It returns only once no goroutine of this module's is left running.
- **HealthCheck** reports whether the module can *currently* do its job: the
  watch loop is running **and** the vault folder is still there. The second half
  is checked live, with one `stat`, rather than remembered — a vault on a
  removable drive or a network share can go away underneath a running module,
  and that is exactly what a health probe is for. (The Discord, Telegram and AI
  modules cache the equivalent, because for them it is a network round trip.)

## Known limits

- **A write request published in the instant after `Start` may reach nobody.**
  `CoreService.SubscribeEvents` returns a stream to the module as soon as the
  RPC is sent, so Core's handler may not have taken out the bus subscription yet
  when `Start` returns. The contract has no readiness signal to wait for. It is
  microseconds wide and not specific to this module — every module that
  subscribes has it. `obsidiancheck` republishes to work around it, as any
  publisher would have to; `PLAN_BDEFGH_MERGE.md` records the Core-side fix.
- **The subscription is not re-established if it breaks.** If Core restarts or
  the `SubscribeEvents` stream drops, the write half goes quiet while the watch
  half keeps publishing, and `HealthCheck` still reports healthy — health covers
  the watch, not the subscription. Restart the module
  (`POST /api/v1/modules/obsidian/start`) to recover. Same shape as `AUDIT.md`
  B-2.
- **Nothing polls `HealthCheck`.** The module answers it truthfully; no part of
  Core asks. `AUDIT.md` B-1.
- **A folder moved into the vault wholesale is watched from then on, but the
  notes already inside it produce no events** — nothing scanned them, and the OS
  reports the folder's arrival, not its contents. Change one of them and it is
  reported normally.
- **A rename is two events**, and nothing correlates them (see above).
- **Content is text.** `content` is a JSON string, so a binary attachment cannot
  be written through `write_request`. Changes to attachments already in the
  vault *are* published — `note_changed` carries a path, not a payload.
- **Very large files carry no `hash`.** Above 8 MiB the fingerprint is skipped
  rather than read, and the self-write guard falls back to its time window
  alone.
- **A vault on a network share may miss changes.** Filesystem notification is an
  OS facility; over SMB or NFS it is unreliable or absent. `HealthCheck` reports
  the folder as reachable in that case, because it is — the module cannot tell
  the difference between a quiet vault and one whose changes it is not being
  told about.
- **An overflowed watch loses changes.** If the OS's notification queue
  overflows, the missed changes are gone; the error is logged, and the affected
  file is reported again the next time it changes.
- **A locked file on Windows can fail the rename.** If another program holds the
  target open without `FILE_SHARE_DELETE`, the replace fails and is logged. It
  cannot corrupt the note — a failed rename leaves the old one exactly as it
  was.

## Tests

```bash
go test ./proto/modulekit/folderkit/...               # offline unit tests
go build -o bin/obsidian ./modules/obsidian
go run ./core/cmd/obsidiancheck -obsidian bin/obsidian # cross-process, offline
```

`obsidiancheck` runs the module through `grpcmodule` and a real `module.Manager`
against a temporary vault it creates itself, so the whole loop is proven without
any outside service at all — unlike the Discord, Telegram and AI checks, it has
no live half to opt into, because the "outside service" here is the filesystem.
It asserts that `HealthCheck` is unhealthy before `Start`; that a missing and an
unusable `NEXUSCORE_OBSIDIAN_VAULT_PATH` are each clean `Start` failures Core
survives; that an external change becomes a `note_changed` event on Core's real
bus **and** in the store, including in a folder created after `Start`; that a
`write_request` writes the note atomically and publishes nothing back; that a
later external edit of that same note *is* published; that a request naming a
path outside the vault writes nothing; that `HealthCheck` goes unhealthy when
the vault disappears; and that `Stop` leaves no process behind. It also counts
the reads against Core's secrets store and requires zero, so "this module needs
no credential" stays a fact rather than a claim. It is wired into
`./autotest.sh` (step 9).
