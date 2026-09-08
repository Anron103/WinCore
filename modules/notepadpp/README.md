# NexusCore Notepad++ module

An out-of-process NexusCore module that connects a folder of files edited in
Notepad++ to Core's event bus in both directions. It watches the folder and
publishes a `module.notepadpp.file_changed` event whenever anything in it
changes; publish a `module.notepadpp.write_request` event and it writes the file.

It has its own `go.mod` and its own `main`, and talks to Core **only** through
the gRPC contract in `proto/module.proto`. It imports `nexuscore/proto` — never
`core/internal/*`; gRPC and `fsnotify` arrive with it.

Almost none of that is in this directory. The watcher, the server lifecycle,
the payload shapes, the path rules and the atomic write live in
`proto/modulekit/folderkit`, shared with the Obsidian module — the two
were one module typed twice, ~1,500 lines carried in both. What is here is a
`folderkit.Spec`: the module id, the nouns, the settings key and the topic verb.

**Windows is the target.** Notepad++ only runs natively on Windows, so unlike
the Obsidian module this one has no Linux counterpart and none is expected:
build and test it for `GOOS=windows`. Nothing in the code is Windows-specific at
this tier, so it compiles and its unit tests run on any host — which is what
keeps it inside the ordinary test suite rather than beside it. `./autotest.sh`
claims only the `GOOS=windows` cross-compile for it.

**It reads no secret.** A folder path is configuration, not a credential, so
like the Obsidian module it never calls `CoreService.GetSecret`.

## What this module is, and is not

At this tier it is **a plain file watcher pointed at whatever folder is being
edited** — deliberately, not by omission. Notepad++ has no inbound network
control API: its plugin system is DLLs communicating over Win32
`SendMessage`/`WM_NOTIFY`, not something reachable over a socket. Driving it
from outside without a plugin is possible via those same Win32 messages (this is
how AutoHotkey does it), but that is a separate, later effort.

So this module sees **what Notepad++ writes to disk**, not what it has open:

| Visible here | Not visible here |
| --- | --- |
| A file saved, created, renamed or deleted in the watched folder | Which files are open in tabs |
| A change made by any other program in that folder | Unsaved edits in an open tab |
| The file's contents after a save | The cursor position or selection |

### Out of scope, on purpose

A real Notepad++ plugin DLL for live-buffer awareness (open tabs, unsaved edits,
cursor position) is a separate, later task. If it happens it can still be
written in Go, via `go build -buildmode=c-shared`, forwarding Scintilla
notifications to Core over gRPC or a named pipe — but it is not this module, and
nothing here should grow toward it by accident.

## Event contract

Both topics are in this module's own `module.notepadpp.` namespace, which is
what Core requires of anything a module publishes.

Paths in both directions are **relative to the watched folder and always
forward-slash separated**. Windows is this module's target and a backslash would
read naturally there — using forward slashes anyway is what keeps one spelling
on the bus for every module, so a consumer written against `module.obsidian.*`
works here unchanged, and a `path` from a `file_changed` event can be fed
straight back into a `write_request`.

### `module.notepadpp.file_changed` — published by this module

```json
{ "path": "src/main.c", "op": "modified", "size": 1183, "hash": "9f86d0…" }
```

```json
{ "path": "old/scratch.txt", "op": "deleted" }
```

| Field | Meaning |
| --- | --- |
| `path` | Folder-relative path. Always present; this is what a consumer keys on |
| `op` | `created`, `modified`, `deleted` or `renamed` |
| `size` | Size in bytes. Omitted for a deletion and for a file that could not be read |
| `hash` | SHA-256 of the contents, hex. Omitted in the same cases, and above `maxHashBytes` (8 MiB) |

`hash` is worth reading: it tells a real edit from a save that changed nothing,
and it is the same fingerprint this module uses to recognise its own writes.

**A rename is reported against the path the file left**, as `renamed`. Its
arrival at the new path is a separate `created` event — the OS reports the two
halves independently and does not say they are the same file. A file replaced by
an atomic rename (which is what this module does, and what Notepad++ does when
"simple backup" is enabled) is also reported as `created`, because that is what
the filesystem says happened.

### `module.notepadpp.write_request` — consumed by this module

```json
{ "path": "notes/from-telegram.txt", "content": "line one\nline two\n" }
```

| Field | Required | Meaning |
| --- | --- | --- |
| `path` | yes | Where to write, relative to the watched folder |
| `content` | yes | The file's new contents. May be empty — creating an empty file is a legitimate request |
| `append` | no | Add `content` to the end of the file instead of replacing it. Default false |

By default this is a **whole-file write**, not a patch: whatever is at `path` is
replaced. A folder named in the path that does not exist yet is created; nothing
is ever deleted.

With `"append": true` the module reads the file, adds `content` to the end and
writes the result — still through the same atomic replace, so a reader sees the
old contents or the new ones and never a half-written file. One newline is
inserted if the file did not end in one, so an addition cannot be joined onto the
last line. Appending to a file that does not exist creates it.

Append exists for the scenario engine writing a capture back into the note that
produced it (docs/ORDER_OF_WORK.md B5). The engine does not hold the note's text
— a copy in Core would go stale against the editor sitting open on the file — so
the module that owns the folder reads it one instant before writing.

Unknown fields are ignored in both directions, so fields may be added later
without breaking an existing publisher — the same additive-only rule the proto
contract states.

**A write is not acknowledged.** There is no result topic and no `file_changed`
for a file this module wrote itself (see below), so a publisher that needs to
know the write landed has to look — the file is on disk, or the module logged
why it is not.

**A request with no `content` field is refused, not treated as empty.** An empty
`content` is honoured; an absent one is an error. The two are not the same
request, and the distinction is here because `file_changed` carries
`{path, op, size, hash}`: a rule forwarding one straight here used to unmarshal
cleanly and overwrite a file with nothing, with no error anywhere.
`docs/SCENARIO_AUDIT.md` §2.1.

### `module.notepadpp.read_request` — consumed by this module

```json
{ "path": "notes/handoff.txt" }
```

`file_changed` says a file changed and cannot say what is in it — by design, so
that saving a large file does not put its bytes on the bus and into the event
store for every subscriber. Anything that wants the contents asks for them here.

Unknown fields are ignored, so a `file_changed` **or** a `note_changed` payload
is a valid read request as it stands: it carries `path` plus fields this does not
need.

### `module.notepadpp.read_result` — published by this module

```json
{ "path": "notes/handoff.txt", "content": "hello\n", "event_id": "9f8…" }
{ "path": "gone.txt", "event_id": "9f8…", "error": "open …: no such file" }
```

| Field | Always | Meaning |
| --- | --- | --- |
| `path` | yes | The file that was asked for, in cleaned folder-relative form |
| `content` | yes | The whole file. Empty when `error` is set |
| `event_id` | yes | The id of the `read_request` this answers — the correlation convention `proto/README.md` states |
| `error` | no | Why the file could not be read. Set means `content` is empty for a reason, not because the file is |

Every request is answered, including the ones that fail: a consumer has no other
way to tell "this file could not be read" from "this module is not running".

**The field names are `write_request`'s on purpose.** A `read_result` forwarded
unchanged *is* a valid `write_request`, so copying a file from this folder into
the Obsidian vault is two plain republishes with nothing in between that has to
build a payload — which is what keeps the rule engine free of a template
language. `scenario-test.sh` step 9 is the check that notices if either half is
renamed.

A file larger than the fingerprint ceiling (8 MiB) is **refused rather than
truncated**: a truncated file forwarded to a `write_request` is a silent partial
overwrite of the user's data.

### What is refused, and why

The watched folder is user data, so a request that could name a file the
publisher did not mean is dropped before anything touches the disk, with the
reason logged:

- an absolute path, a Windows drive letter (`C:/…`) or a UNC share (`//host/…`);
- any `..` component, at any depth;
- a backslash — it separates directories on Windows and is a legal filename
  character on Linux, so one payload would mean two different files;
- a NUL byte;
- a hidden component (`.git/`, `.vscode/`, `.anything`).

Hidden entries are excluded in **both** directions: not watched, not writable.
They are machine state rather than files somebody is editing, and a dot-prefixed
name is the one rule that catches all of them — including this module's own temp
files — without it having to know which tools are in use.

## Configuration

The folder path is **not** a secret, so it arrives over the environment at spawn
time rather than over gRPC — the convention `proto/module.proto` states for
exactly this kind of setting, in the `NEXUSCORE_<MODULE_ID>_<SETTING>` form the
AI and Obsidian modules established. Set it on Core; `grpcmodule` spawns the
module with Core's environment.

| Variable | Required | Meaning |
| --- | --- | --- |
| `NEXUSCORE_NOTEPADPP_FOLDER_PATH` | yes | Path to the folder of files to watch |

There is no default, deliberately: guessing at a folder and watching the wrong
one is worse than refusing to start. A missing path, a path that does not exist,
or a path that is not a directory is a clear `Start` failure before anything else
happens.

## Running it

Core spawns and supervises the module; it is configured, not wired in code:

```powershell
go build -o bin/notepadpp.exe ./modules/notepadpp

$env:NEXUSCORE_MODULES = "echo,notepadpp"
$env:NEXUSCORE_MODULE_NOTEPADPP_COMMAND = ".\bin\notepadpp.exe"
$env:NEXUSCORE_NOTEPADPP_FOLDER_PATH = "C:\Users\you\Documents\notes"
go run ./core/cmd/nexuscore
```

Core passes the two addresses over the environment at spawn time —
`NEXUSCORE_MODULE_ADDR` (where this module serves `ModuleService`) and
`NEXUSCORE_CORE_ADDR` (where it reaches `CoreService`) — never over gRPC. To run
the module process yourself instead, set both variables and point Core at it
with `NEXUSCORE_MODULE_NOTEPADPP_ADDR` rather than `_COMMAND`.

Two operational notes that are not this module's doing but will cost you an
hour: check `GET /api/v1/modules` before every `start`, because starting an
already-running module wedges it until Core restarts (`RUNBOOK.md` §4.1); and
changing `NEXUSCORE_NOTEPADPP_FOLDER_PATH` needs a Core restart, because it is
read at spawn time.

## Writing safely

The module **never writes to a file's path directly.** Content goes to a temp
file in the same folder, which is then renamed over the target:

1. `.nexuscore-notepadpp-*.tmp` is created alongside the target — same folder,
   because a rename is only atomic within one filesystem, and on Windows only
   within one volume;
2. the content is written and flushed to the device;
3. the temp file takes the mode the existing file had (a temp file is created
   `0600`; Windows honours only the write bit of that, but the same code has to
   be correct when the folder is on a share read from elsewhere);
4. it is renamed over the target — `MoveFileEx` with `MOVEFILE_REPLACE_EXISTING`
   on Windows, one atomic operation there and on Linux alike.

Notepad++ may have this very file open. A direct write truncates first, so a
reader in that instant sees a half-written file and a crash in that instant
loses it. A rename cannot be observed half-done. The leading dot on the temp
file is load-bearing too: this module ignores hidden entries, so the temp file
never produces an event of its own.

Writes are served one at a time, so two requests for the same path cannot
interleave into a half-and-half file.

## Not announcing our own writes

Without a guard the loop is immediate: a `write_request` writes a file, the
watcher sees it change, the module publishes `file_changed`, and any rule that
answers a `file_changed` with a `write_request` runs forever.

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

- **The whole tree is watched.** `fsnotify` calls `ReadDirectoryChangesW`
  without `bWatchSubtree`, so it watches one directory at a time; the folder is
  walked once at `Start` and subfolders are added as they appear.
- **A burst becomes one event.** Saving a file is not one filesystem event — an
  editor truncates, writes in chunks, and may create-and-rename; Notepad++ with
  simple backup enabled renames the old file aside before writing the new one.
  Changes to a path are coalesced until it has been quiet for
  `debounceInterval` (300ms), and no longer than `maxDebounce` (2s) in total, so
  a file being appended to continuously is still reported. Core's bus buffers 64
  events per subscriber and drops the rest, which is what makes this more than
  tidiness.
- **`chmod` is not a change.** Metadata moved; the file did not.

## Lifecycle

- **Start** reads the folder path (first, because it needs no network), dials
  Core, establishes the watch, and subscribes to
  `module.notepadpp.write_request` — then returns. The watch and the
  subscription are both opened synchronously so that failing at either is a
  `Start` error rather than a module that comes up and quietly does nothing. A
  missing or unusable folder is an ordinary failure: `Start` returns a clear
  error and does not retry, and Core's `Manager` isolates it from every other
  module.
- **Stop** cancels the module's context, closes the watcher, then waits for a
  change already being published and only then closes the connection back to
  Core — in that order, because a publish in flight needs Core reachable to
  finish. It returns only once no goroutine of this module's is left running.
- **HealthCheck** reports whether the module can *currently* do its job: the
  watch loop is running **and** the watched folder is still there. The second
  half is checked live, with one `stat`, rather than remembered — a folder on a
  removable drive or a mapped network drive can go away underneath a running
  module, and that is exactly what a health probe is for.

## Known limits

- **Unsaved edits are invisible.** Notepad++ can hold a modified buffer for
  hours; nothing reaches this module until the file is written. That is the
  tier, not a defect — see *What this module is, and is not*.
- **A write request published in the instant after `Start` may reach nobody.**
  `CoreService.SubscribeEvents` returns a stream to the module as soon as the
  RPC is sent, so Core's handler may not have taken out the bus subscription yet
  when `Start` returns. The contract has no readiness signal to wait for. It is
  microseconds wide and not specific to this module — every module that
  subscribes has it. `notepadppcheck` republishes to work around it, as any
  publisher would have to; `PLAN_BDEFGH_MERGE.md` records the Core-side fix.
- **The subscription is not re-established if it breaks.** If Core restarts or
  the `SubscribeEvents` stream drops, the write half goes quiet while the watch
  half keeps publishing, and `HealthCheck` still reports healthy — health covers
  the watch, not the subscription. Restart the module
  (`POST /api/v1/modules/notepadpp/start`) to recover. Same shape as `AUDIT.md`
  B-2.
- **Nothing polls `HealthCheck`.** The module answers it truthfully; no part of
  Core asks. `AUDIT.md` B-1.
- **Notepad++'s own backup files are ordinary files.** With "simple backup"
  enabled it keeps a `<name>.<ext>.bak` next to the file, which is in the watched
  folder and is therefore reported like anything else. A consumer that does not
  want them should ignore the extension; this module does not special-case it,
  because it does not special-case Notepad++ at all.
- **A folder moved into the watched folder wholesale is watched from then on,
  but the files already inside it produce no events** — nothing scanned them,
  and the OS reports the folder's arrival, not its contents. Change one of them
  and it is reported normally.
- **A rename is two events**, and nothing correlates them (see above).
- **Content is text.** `content` is a JSON string, so a binary file cannot be
  written through `write_request`. Changes to binary files already in the folder
  *are* published — `file_changed` carries a path, not a payload.
- **Very large files carry no `hash`.** Above 8 MiB the fingerprint is skipped
  rather than read, and the self-write guard falls back to its time window
  alone.
- **A folder on a network share may miss changes.** Filesystem notification is
  an OS facility; over SMB it is unreliable. `HealthCheck` reports the folder as
  reachable in that case, because it is — the module cannot tell the difference
  between a quiet folder and one whose changes it is not being told about.
- **An overflowed watch loses changes.** If the OS's notification queue
  overflows, the missed changes are gone; the error is logged, and the affected
  file is reported again the next time it changes.
- **A locked file on Windows can fail the rename.** If another program holds the
  target open without `FILE_SHARE_DELETE`, the replace fails and is logged. It
  cannot corrupt the file — a failed rename leaves the old one exactly as it
  was.
- **Two Cores watching the same folder will each announce the other's writes.**
  The self-write guard is per-process. Nothing in the design says which Core
  owns a folder; see `PLAN_BDEFGH_MERGE.md`.

## Tests

```bash
go test ./proto/modulekit/folderkit/...                  # offline unit tests
go build -o bin/notepadpp ./modules/notepadpp
go run ./core/cmd/notepadppcheck -notepadpp bin/notepadpp # cross-process, offline
```

`notepadppcheck` runs the module through `grpcmodule` and a real
`module.Manager` against a temporary folder it creates itself, so the whole loop
is proven without any outside service at all — like `obsidiancheck` and unlike
the Discord, Telegram and AI checks, it has no live half to opt into, because
the "outside service" here is the filesystem. It asserts that `HealthCheck` is
unhealthy before `Start`; that a missing and an unusable
`NEXUSCORE_NOTEPADPP_FOLDER_PATH` are each clean `Start` failures Core survives;
that an external change becomes a `file_changed` event on Core's real bus **and**
in the store, including in a folder created after `Start`; that a
`write_request` writes the file atomically and publishes nothing back; that a
later external edit of that same file *is* published; that a request naming a
path outside the folder writes nothing; that `HealthCheck` goes unhealthy when
the folder disappears; and that `Stop` leaves no process behind. It also counts
the reads against Core's secrets store and requires zero. It is wired into
`./autotest.sh` (step 10).

**Not covered by any of that: Notepad++ itself.** Ten minutes with a real
install is worth spending — see `PLAN_BDEFGH_MERGE.md`.
