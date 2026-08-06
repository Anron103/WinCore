# DOC_CLEANUP_PLAN — resumable, four parts

**Temporary. Delete this file when part 4 is done.**

The docs are 11,806 lines across 11 files (excluding `history/`). The problems
are real and measured, not stylistic:

| Problem | Evidence |
| --- | --- |
| One file is two documents | `TESTING.md` 1,633 lines: 1–532 the automated suite, 533–1633 a manual admin walkthrough with its own "1. Prerequisites / 2. Build / 3. Configuration" |
| That second half duplicates another file | It repeats `SETUP.md` and is superseded by `smoke-test.sh` (26 assertions) and `scenario-test.sh` (16) |
| One file repeats its own structure seven times | `ROADMAP.md` 1,432 lines: "Resolved — do not re-litigate" and "Act on these" appear once per merged plan |
| A file contradicts itself | `FIXING.md` line 68 says the suite is 20 steps, line 433 says 19 |
| Facts are stale across files | `MANUAL_TESTS.md` says 19 steps; `README.md` says "Latest merge: Plan N", four plans of work later |
| The headline capability is undocumented | `SETUP.md` has **zero** mentions of running two instances of one module — the thing KB-45 made possible |
| Architecture does not describe the change | `ARCHITECTURE.md` §9 "Module identity and scoping" explains the binding but not where a module *learns* its id, which is exactly the gap KB-45 closed |

## Why this is split

Each part below is independently complete: the tree builds, the suite passes,
and every internal link resolves at the end of each one. Stopping between parts
leaves the docs better than they were, never half-migrated. Do them in order —
part 2 assumes part 1's link rewrites already happened.

**Exit criteria for every part**, without exception:

```bash
cd <repo root>
./autotest.sh                       # 20 steps, all green
python3 - <<'EOF'                   # every internal link and anchor resolves
# (the link checker in part 4; run it after every part)
EOF
```

---

## Part 1 — Corrections and the mechanical move  ✅ **DONE**

- [x] Fix `FIXING.md`'s self-contradiction: 19 → 20 steps at line 433, and the
      §1.9 checklist item.
- [x] Fix `MANUAL_TESTS.md`'s "19 steps and passes all 19" → 20.
- [x] Replace `README.md`'s "Latest merge: Plan N" preamble — four plans of
      stabilisation happened after it, and it is the first thing anyone reads.
- [x] Move `REFERENCE.md` (2,717 lines, entirely backward-looking) to
      `history/REFERENCE.md`, beside `mention.md` which it was built from.
- [x] Rewrite every inbound link to it — check `docs/*.md`, `modules/*/README.md`
      and Go comments.
- [x] Update `history/README.md`'s table to list it.

**Done when** `docs/` holds only maintained documents and no file states a
number that contradicts another file.

---

## Part 2 — SETUP.md gains the multi-instance section  ✅ **DONE**

The capability KB-45 added, which nothing tells you how to use.

- [x] Ordered steps for two bots from one template: name the instances in
      `NEXUSCORE_MODULES`, point each at the same binary, store one secret per
      instance under `<id>.`
- [x] State plainly which configuration is per-instance and which is not.
      Chat and AI modules take everything per-instance from secrets and work
      today; **Obsidian and Notepad++ read a single
      `NEXUSCORE_OBSIDIAN_VAULT_PATH` / `NEXUSCORE_NOTEPADPP_FOLDER_PATH`, so a
      second instance of those two is not yet useful.** Say so rather than let
      someone find out.
- [x] `NEXUSCORE_NODE_ID`, `NEXUSCORE_INSTANCE_LOCK` and what a refusal looks
      like, with the exact message.
- [x] Cross-reference `scenario-test.sh` as the way to prove it works.

**Done when** someone can run two Telegram bots by following SETUP alone.

---

## Part 3 — TESTING.md becomes the automated suite only  ✅ **DONE** (1,633 → 568)

Largest single edit. Read before cutting: some of the walkthrough covers ground
no script does, and that must land in `MANUAL_TESTS.md` rather than be lost.

- [x] Read 533–1633 and list what it covers that `smoke-test.sh`,
      `scenario-test.sh` and `MANUAL_TESTS.md` do **not**. Answer: only §14,
      §15, §16 and §18 — the four "drive it by hand over HTTP" walkthroughs.
      §11's failure-injection table turned out to be fully covered by
      `failure_test.go` + `modules_test.go`, and **§11.10 was actively wrong**:
      it taught that a failing module delays the HTTP listener, which stopped
      being true at KB-14. Verified before cutting, not assumed.
- [x] **`SETUP.md` cites five of these sections by number** and every one points
      into the half being cut. Rewrite each to its new home in the same change,
      or they become dangling references — the KB-30 failure exactly:

      | SETUP.md line | Cites | Covers |
      | --- | --- | --- |
      | 60, 234 | `TESTING.md` §15 | Scheduler, driven by hand (needs Postgres) |
      | 198 | `TESTING.md` §14 | Rule engine, driven by hand (needs Postgres) |
      | 220 | `TESTING.md` §16 | Task manager, reading tasks by hand (needs Postgres) |
      | 279 | `TESTING.md` §18 | (verify what §18 is before cutting) |

      All four need Postgres, so `MANUAL_TESTS.md` §1 is their natural home.
- [x] Move that list into `MANUAL_TESTS.md` as a new section.
- [x] Cut the rest. Keep 1–532, updated to 20 steps.
- [x] Add step 20 (`scenario-test.sh`) — currently undocumented.
- [x] For each step: what it proves, what a failure means, what it skips and why.

**Done when** TESTING.md answers "what does the suite cover and how do I read a
failure" and nothing else. Target ~450 lines.

---

## Part 4 — ROADMAP.md becomes one worklist  ✅ **DONE** — but not as planned

> **Corrected before starting.** The plan first said ROADMAP duplicates
> `KNOWN_BUGS.md`'s worklist and should mostly be deleted. **Measured, and it is
> not true.** Its 882 lines of "Act on these" cite only five KB numbers, and
> three of those five are already closed:
>
> ```
> KB numbers cited: KB-1 KB-2 KB-3 KB-8 KB-9
> already closed:   KB-1 KB-2 KB-3
> still live:       KB-8 KB-9
> ```
>
> So the bulk of ROADMAP is **forward-looking design work with no register entry
> at all** — not a duplicate of anything. Deleting it on the assumption it was
> redundant would have destroyed the only copy. Check before cutting; a small
> diff in the wrong place is a second bug, not laziness.

The real defects are narrower than "it is too long":

- [x] Drop the "Act on these" items for **KB-1, KB-2, KB-3** — closed, and a
      roadmap telling you to fix a fixed defect is worse than a long roadmap.
- [x] Collapse the seven repeated "Resolved — do not re-litigate" headings into
      one settled-decisions section, deduplicated.
- [x] Collapse the seven "Act on these" into one list ordered by what unblocks
      what. **Keep the design content** — only the structure repeats, not the
      substance.
- [x] Where an item *does* have a KB entry, link rather than restate.
      `KNOWN_BUGS.md` wins on any disagreement: it is executable.
- [ ] Delete this file — **only once you have confirmed the four parts above
      are right**, not merely finished.

**Corrected a second time, during the work.** The plan then said "collapse seven
repeated headings". Measured: they are not repeated at the same level. Each sits
under its own `# Part N` H1, so the nesting is already correct and consistent —
what was wrong was that the `##` text alone (`Act on these`) carried no part
name, making an outline view useless. Renaming them to `Act on these — Part N`
fixed navigation in 14 lines. **ROADMAP is 1,448 lines because there are eight
plans and eighty real items, not because it is badly structured.** Two wrong
assumptions about this one file; both caught by measuring instead of asserting.

What was actually done:

- Headings now name their part.
- A verified **"Items below that are already done"** table at the top: four
  items closed, two moved rather than closed (the four-untested-packages item is
  now one package; the second-Core item is half answered by KB-46).
- A pointer to `KNOWN_BUGS.md` as the executable worklist, with the rule that it
  wins on any disagreement.
- The eighty items themselves are untouched. They are design reasoning with no
  register entry, and I could not verify most of them without building the
  thing each one describes.

**Done when** someone picking up work is not sent at something already finished.
Length was never the defect.

---

## Done outside the numbered parts

- `ARCHITECTURE.md` §9 gained "Where a module learns its id" and a new §9a,
  "One Core per configuration" — the two assumptions KB-45 and KB-46 exposed.
  §11 no longer claims Plan L is waiting on a Sync Manager that shipped.
- The `| Document | Holds |` nav table was duplicated in five files and **all
  five had drifted** — none listed `FIXING.md`, `FIXED_BUGS.md` or
  `MANUAL_TESTS.md`. Replaced with a one-line pointer to `README.md`, which is
  now the only index.
- `SETUP.md`: `./autotest.sh # 12 steps` → 20; a reference to a `§13a` that
  never existed; a warning about a stray `telegram` binary that is no longer
  there.

## Order matters

1 → 2 → 3 → 4. Part 1 is mechanical and unblocks the link checker. Part 2 is
the highest user value and independent. Parts 3 and 4 are the large reads and
should not be started with less than a full session left.

## Rules that apply throughout

- **Do not delete a fact that is not recorded elsewhere.** Every cut is either
  a duplicate, superseded by a script, or moved to `history/`.
- **Verify, do not assume.** Every number a document states — step counts,
  assertion counts, line references, file paths, environment variable names —
  gets checked against the tree in part 4.
- `history/` is not maintained and is out of scope except as a destination.
