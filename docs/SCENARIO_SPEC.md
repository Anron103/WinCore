# SCENARIO_SPEC — the note as a program that is not a program

A **scenario** is a document that tells a running Core to connect one module's
output to another's input, with a small amount of matching and storage in
between. It is injected as data — a note, or JSON over HTTP — and never compiled
into the binary.

This is the crude plan in the request, judged and adjusted. Where it changed,
the change says why. Read [SCENARIO_AUDIT.md](SCENARIO_AUDIT.md) §2–3 first if
you want the reasoning; this file is the contract.

---

## 1. The shape of it

```
Notepad++ folder ──file_changed──▶ Core ──read_request──▶ Notepad++
                                    │  ◀──read_result────┘
                                    │
                             scenario engine ──write_request──▶ Obsidian
                                    │
                                    ├──◀ module.discord.message_received
                                    ├──▶ module.discord.send_request
                                    ├──◀ module.telegram.message_received
                                    ├──▶ module.telegram.send_request
                                    │
                                    └──▶ module_records (store / give)
```

One new Core package, `core/internal/scenario`. Two new event topics per folder
module. No proto change, no migration, no new table.

## 2. The five directives

A directive is `keyword "argument"`. Anywhere in the note, one per line, in any
order. Everything else in the note is prose and is ignored — a scenario note is
still a note.

| Directive | Means |
| --- | --- |
| `input "<text>"` | Trigger: an inbound message whose text contains `<text>` |
| `output "<text>"` | Reply sent when the preceding `input` matched |
| `require "<key>"` | Trigger *and* key name: a message containing `<key>` is captured under that key |
| `store "<name>"` | Dataset the capture goes into. Empty → the note's own name |
| `give "<name>: <selector>"` | Substitutes stored content. Legal **inside** any other directive's quotes |

### 2.1 `input` / `output`

```
input "foo"
output "bar"
```

Message `man go to foobir` → reply `bar`.

Adjusted from the crude plan, and why:

- **Matching is case-insensitive substring on the message text only.** Not on
  author, channel or attachments. `Contains`, not a regex — a regex in a note is
  a denial-of-service the note's author cannot see.
- **Pairing is positional.** An `output` binds to the nearest `input` above it.
  An `input` with no `output` is a compile error, not a silent no-op.
- **First match wins.** A message containing both `foo` and `baz` gets one reply
  — the earlier pair in the note. Replying twice to one message is never what
  anyone meant, and "all matches" makes note order silently significant in a
  worse way.
- **Bots never trigger a scenario.** `author_bot: true` is skipped before
  matching. Two Cores in one channel would otherwise talk to each other forever.
- **The reply goes back where the message came from** — same `channel_id` /
  `chat_id`, as a reply to the triggering message. Not configurable in v1.

### 2.2 `require` / `store`

```
require "tag"
store "quotes"
```

Message `they tagged as pawns` → a record:

```json
{ "key": "tag", "value": "they tagged as pawns", "source": "discord",
  "author_id": "…", "at": "2026-08-06T12:00:00Z" }
```

written as `module_records(module_id = "scenario", record_type =
"scenario.quotes", payload = <the object above>)`.

And the note is appended to, which is what the crude plan drew with `{ }`:

```
require "tag" store "quotes"
  { they tagged as pawns }
  { every tag counts }
```

Adjusted, and why:

- **`require` is one thing, not two.** In the crude plan it was both the trigger
  word and the primary key. Keep that — it is a good compression — but say it
  once: the argument of `require` is *the word that triggers* and *the key the
  value is filed under*. No second field.
- **The whole message is stored, not the text after the word.** "Everything
  after the keyword" makes the stored value depend on where in the sentence
  someone happened to type it. The message is the unit a human would quote.
- **`store ""` defaults to the note's file name** (stem, lowercased,
  non-alphanumerics → `-`). The crude plan wrote `store""` empty; this is what
  empty means.
- **The dataset name is validated** `^[a-z][a-z0-9-]{0,63}$`, the same shape a
  module id has and for a weaker version of the same reason — it is not
  interpolated into SQL (there is no SQL to interpolate into), but it *is* a
  namespace, and a name with a dot in it would read as a `record_type` prefix
  boundary.
- **The primary key is not unique.** Many messages match one `require`. `key` is
  what you select on; the row's `id` and `created_at` order them. A "primary
  key" that silently overwrote yesterday's capture would lose data.
- **A dataset is shared by every conversation the bot is in.** A capture records
  `key`, `value`, `source` (the module id) and `author` — **not** which channel
  or chat it came from. So a `give` in one Discord channel returns what was said
  in another, and a bot in two groups pools their memory. Replying is already
  per-conversation and needs no configuration: the answer is the inbound payload
  with its content replaced, so it goes back where the message came from. It is
  **memory** that is global, and it is stated here rather than discovered.
  `ORDER_OF_WORK.md` B8 is the fix, and it is deferred until B6 because it
  cannot be observed against a single simulated webhook.
- **The append to the note is one line per capture, indented, under the
  directive.** It is the module's own write path (`write_request`), so KB-9's
  ownership guard applies — see §6.

### 2.3 `give`

```
output "here is what we have: give"quotes: tag""
```

`give "<dataset>: <selector>"` is substituted at **reply time**, not at compile
time, so it reads what is in the database now.

| Selector | Returns |
| --- | --- |
| `tag` | Every value filed under key `tag`, newest first, up to the cap |
| `#3` | The 3rd record in the dataset, newest first |
| *(empty)* | The whole dataset, newest first, up to the cap |

Adjusted, and why:

- **It reads only datasets a `store` created.** Reader is hard-wired to
  `module_id = "scenario"` and the `scenario.` record_type prefix. This is not a
  filter that could have a bug — there is no syntax in the language that reaches
  outside it, so secrets, tasks, events and other modules' records are not
  "denied", they are unnameable. That is your "no access for secured data",
  enforced by construction.
- **Output is capped** at 16 records and 1500 characters, truncated with a
  trailing `…(n more)`. Discord rejects messages over 2000 characters; a `give`
  on a busy dataset is otherwise a reply that always fails.
- **A `give` inside a `give` is a compile error.** One level, no recursion.
- **An unknown dataset resolves to empty, not to an error.** A reply that says
  nothing is better than a bot that says `ERROR: dataset not found` in a channel.
  It is logged.

## 3. The note, whole

```markdown
# bot rules

Anything not a directive is just prose. This paragraph is ignored.

input "foo"
output "bar"

input "status"
output "last quote: give"quotes: #1""

require "tag"
store "quotes"
  { they tagged as pawns }
```

That file, saved in the Notepad++ folder as `bot rules.txt`, becomes an Obsidian
note `bot rules.md` **and** a live scenario. Both halves of the request, one
save.

## 4. Wire format — BUILT

The note is the human form. This is what the API speaks —
`POST /api/v1/scenarios`, `Content-Type: application/json`:

```json
{ "name": "bot-rules", "text": "input \"foo\"\noutput \"bar\"" }
```

**The body carries the note's text, not a compiled document.** That is the one
decision worth stating: if this route accepted replies and captures as JSON
arrays there would be two ways to produce a scenario and only one of them would
go through the parser. The two would drift, and the drift would show up as a bot
behaving differently depending on how its rules got in. One parser, one meaning,
and "identical to one saved as a note" is true by construction.

The **response**, and what `GET /api/v1/scenarios` returns, is the compiled form:

```json
{
  "name": "bot-rules",
  "source": "api:bot-rules",
  "replies":  [ { "input": "foo", "output": "bar" } ],
  "captures": [ { "require": "tag", "store": "quotes" } ]
}
```

- `source` says which door it came in by: `api:<name>` for a posted one,
  `<module id>:<path>` for a note. Both are listed together, and a posted
  scenario does not silently replace a note-compiled one with the same name.
- Posting text with **no directives** unloads it — the same as emptying a note.
  That answers 200, not 201: nothing is loaded afterwards.
- `DELETE /api/v1/scenarios/{name}` removes every scenario with that name and
  says how many. Two can share one, because the engine keys on source. Deleting
  a note-compiled scenario is not permanent: the note is still on disk and comes
  back on the next save or the next boot census.
- `GET /api/v1/scenarios/stats` reports replies, captures and refusals, so "why
  did my bot stop replying" has an answer that is not "read the log".

Neither door is privileged over the other, and both go through `scenario.Parse`.

## 5. Topics

**Built 2026-08-06** on both folder modules (events, not RPCs — no proto change):

```
module.<id>.read_request   {"path": "bot rules.txt"}
module.<id>.read_result    {"path": "…", "content": "…", "event_id": "…", "error": ""}
```

`event_id` echoes the request event's id, which is the correlation convention
`workflows.DefaultCorrelationField` already states. `error` non-empty means the
read failed; `content` is then empty. Same size cap as the hash path
(`maxHashBytes`) — a file over it is refused, not truncated.

**The engine publishes the `read_request` itself**, on every `file_changed`
whose `op` is not `deleted`. §1's diagram always said so — the arrow out of Core
is Core's — but for a while the ask was left to an operator-written rule, and
that gap is where B6 lived: a rule matching `op == created` misses a Notepad++
save that reports `modified`, misses the boot census entirely, and cannot be
created early enough to catch one anyway, because rules load from PostgreSQL
before modules start. None of those three failures produces an error. The engine
is the thing that wants the bytes, is in-process, and is subscribed before any
module starts, so it asks.

It reads `file_changed` and **not** `note_changed`: the vault is the far end of
the B1 transfer, and compiling the copy that lands there would run the same note
twice under two sources — one message captured twice, appended to two files.

A module asked to announce a census (`NEXUSCORE_<ID>_ANNOUNCE_EXISTING`) waits
for its own `read_request` subscription to be live before publishing it, using
KB-11's readiness header. Without that wait the engine's reply is published into
the window before Core has registered the subscription, and every read of a note
already on disk reaches nobody — which looks exactly like the census not firing.

**Built 2026-08-07** on both folder modules, for the capture append (B5):

```
module.<id>.write_request  {"path": "bot rules.txt", "content": "…", "append": true}
```

`append` adds `content` to the end of the file instead of replacing it. Absent
is false, so every existing producer keeps replacing — including the B1 transfer
rule, which copies a whole file and must.

It exists because the engine does not keep the note's text and must not: a copy
held in Core goes stale the moment somebody types in the editor sitting open on
that file, and replaying it would erase their edit. The module that owns the
folder reads what is actually there one instant before it writes
(`folderkit.ContentFor`), which is also what the self-write guard is
fingerprinted on.

Existing, unchanged: `file_changed`, `note_changed`, `message_received`,
`send_request`.

## 6. What the engine must not do

- **Not build a payload for anything but its own five directives.** No field
  mapping, no interpolation of arbitrary event fields. If a sixth directive is
  ever wanted, it is a new keyword with fixed semantics — never an escape into
  expressions. This is the boundary that keeps `rules` and `workflows` allowed to
  stay dumb.
- **Not write into a folder it also watches without the self-write guard.** The
  capture append writes into the note that produced the scenario. **Built, and
  the mechanism is not the one this section originally stated:** there is no
  save → compile → append → save loop, because a capture fires on an inbound
  *message* and never on a file change, so an unsuppressed append causes one
  extra recompile per capture rather than a runaway. What the guard buys is that
  the recompile does not happen at all — and on a Core with the B1 transfer
  rules, that the note is not re-copied to the vault on every captured message.
  Held by `scenario-test.sh` step 15, which counts `file_changed` across the
  append and asserts it did not move.
- **Not let a captured message become a directive.** The captured text is typed
  by a stranger in a chat channel. A newline in it would append a second line to
  the note, and `output "…"` on that line would compile next time — a chat
  message editing somebody else's scenario. Every run of whitespace is collapsed
  to one space, so the text always sits behind the leading `{`, which no
  directive can start with.
- **Not point two folder modules at one folder** (KB-9). Two watchers on the
  note the engine appends to would each announce the other's writes, and only
  one of them holds the write guard for a given write.
- **Not run by default.** `NEXUSCORE_SCENARIO_ENABLED`, default false, matching
  `RULES` / `SCHEDULER` / `WORKFLOWS` / `SYNC`.
- **Not exceed its own budget.** One action counter, the shape
  `rules.Engine.allow` already has: replies per minute and a process-lifetime
  ceiling. A folder restore replaying a thousand notes must not become a thousand
  Discord messages.
- **Not block the bus.** Ordinary subscriber, drop-rather-than-block, matching
  every other consumer.

## 7. Limits, stated rather than discovered

| Limit | Value | Because |
| --- | --- | --- |
| Directives per scenario | 64 | The matcher runs per inbound message |
| Scenarios loaded | 64 | Same reason, multiplied |
| `input` / `require` argument | 1–200 chars | Empty matches everything |
| `give` result | 16 records / 1500 chars | Discord's 2000-char message limit |
| Read size | `maxHashBytes` | Already the folder modules' ceiling |
| Replies | per-minute + lifetime cap | `rules.DefaultMaxActionsPerMinute`'s argument |

## 8. The checks

**Step 9 of `scenario-test.sh` — built, and it was watched failing first:**

> Write `hello world` into the Notepad++ folder. Assert the **bytes** arrive in
> the Obsidian vault.

Before the read topics existed it failed with the vault empty — the rule
published `module.notepadpp.read_request` and nothing consumed it. It is
deliberately wired with **pass-through** rules and no payload building, so it
also fails if `read_result` or `write_request` is ever renamed:

```
module.notepadpp.read_result  →  module.obsidian.write_request
```

The first half of that pair used to be a rule too
(`file_changed` where `op == created` → `read_request`). The engine issues it
now, so the rule is gone from the harness and from MANUAL_TESTS §9.3 — and the
transfer gained the ops it used to miss: a file you edit is copied, not only one
you create.

**Step 12 creates nothing at all, and that is the check.** It used to create the
`op == existing` rule and then stop and start the module, so that the rule
existed before the census it had to catch. A harness that arranges the one
ordering that works proves the feature under conditions nobody has in front of
them; the ordering is gone from the product, so it is gone from the harness.

Two unit checks hold the same contract from inside each module, and both were
verified by reintroducing the bug: a forwarded `file_changed` is refused as a
write request, and a marshalled `read_result` is accepted as one.

Still to write, as the engine lands — `scenario-test.sh` steps 10–12:

10. a note with `input`/`output` compiles, and a simulated `message_received`
    containing the input produces a `send_request` with the output;
11. a `require`/`store` capture lands in `module_records` under
    `scenario.<name>` and nowhere else;
12. a `give` naming `secrets`, `tasks`, `events` or another module's records
    resolves to empty — the negative case, which is the one that matters.

---

**Deliberately not in v1:** conditionals, arithmetic, regex, per-channel scoping,
edit/delete of captures, scenario-to-scenario references, scheduling. Each is a
keyword with fixed semantics when someone has a real need for it — not an
expression language. Add when a second real note wants the same thing twice.
