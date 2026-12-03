# Re-check of the revised export plan

Reviewer: fresh context, did not write the design. Checked
`docs/plans/2026-12-03-export.md` (working tree) against the three reviews
and the code at `6f177c29b`. Nothing edited but this file.

## 1. Disposition of the earlier findings

Fixed, and the fix holds against the code: S1 (allow list on import), S3
(only notes the caller typed; `internal/memory/memory.go:268-272` does let
an admin pin a teammate's note for themselves), S4 (`--only`), S5/F12/F13/F15
(`env apply` removed), S7/F7 (reach check, matches
`internal/sshd/preference.go:66-78`), S8 (empty path: `secretscan.Scan("", …)`
is already how `internal/memory/memory.go:100` and
`internal/preference/preference.go:107` call it), S11/F11, F1, F2, F5, F6,
F8, F9, F10 (in the text, see C1), F20, F21, F23 (see R3), F24 (help line),
F25, F26, F27, F29, F30, F31, F32, F33, F34, claims 1, 3-7, 9-11, 13-15,
19-22. Rejections that hold: S10 (the preview shows the parsed value), F18
(launch choices hold this server's member ids, E1:150), the note cap, the
top-level command.

Not fixed, or fixed with a wrong detail:

- **R1 (should fix) S6 has no mechanism.** Section 4 routes preferences
  through `preference.Service.Add`, which always stores `Enabled: true`
  (`internal/preference/preference.go:190`); there is no way to add one
  turned off. `Update` takes `Enabled *bool`
  (`internal/protocol/preference.go:78`), so Add-then-Update works but
  leaves the preference on between the two writes. Fix: say `Add` gains an
  `enabled` argument, in the import PR row.
- **R2 (should fix) S9 fixed with the wrong number.** `internal/webgate/api.go:20,35-49`
  bounds the request body, and the file travels inside JSON params: as
  bytes (as `home.download` returns them, `internal/sshd/home.go:96-100`) it
  is base64, 4/3 larger; as a string, every `"` of the JSON file is escaped.
  Scenario: a 3.5 MiB file imports by CLI and the dashboard refuses it with
  `request body too large`. Fix: list the method at the file limit times the
  encoding factor plus `MaxRequestBody`, as `maxEditorWriteRequestBody`
  does (`api.go:30`).
- **R3 (note) F23's quoted message is not the real one.** Plan:116-117
  says the CLI prints "an admin updates it with cloudfield server update",
  "as `config push` does". `cmd/aether/config.go:544` prints `… with aether
  server update`. Fix: cite `:544` and say the new message names
  `cloudfield server update` (`cmd/aether/serverupdate.go:27`); the stale
  name in `:544` is a Found-on-the-way item.
- **R4 (note) S8 citation is wrong.** `internal/secretscan/gitleaks.toml`
  does not exist. The global path allow list is gitleaks' own
  `config/gitleaks.toml:24-49` in module `github.com/zricethezav/gitleaks/v8@v8.30.1`
  (checked in the module cache); the path is passed at
  `internal/secretscan/secretscan.go:42-46`. Fix the citation at plan:154.
- **R5 (note) S12 half fixed, and the new wording is wrong.** Plan:133
  says agent memory export "would be the first part of the product that
  does" read it. **Files** reaches the whole home and locks only credential
  names (`docs/security.md:975-983`), so `~/.claude/projects/*/memory/` is
  readable there today. Decision 2 repeats it ("ends the promise that the
  product never touches agent memory"); the promise is team memory's and
  the assistant's only (`docs/memory.md:132-134`, `docs/assistant.md:663-664`).
  S12's second bullet is unanswered: with `--agent-memory` the file still
  lists "notes other members wrote" under `never_included`, though agent
  memory can quote briefs with teammates' names (`docs/memory.md:41-50`).
  Fix: "the first export of it"; drop that `never_included` entry when the
  section is present.
- **R6 (note) The S2 rejection reason is half wrong.** "A member can put
  the same files in their home today with `config push` or **Files**":
  `config push` refuses `projects/` as a runtime path
  (`internal/profile/scan.go:22`, applied at
  `internal/memberhome/config.go:619-621`). Only **Files** (or the
  terminal) does it. The rejection still holds on Files alone; fix the
  sentence. S2's "skills limited to markdown" and "full text per file" are
  not answered: section 4 lists each file, Recommendation 4 promises "a
  preview that shows every text". Say which.
- **R7 (note) Claims 8 and 16 softened, not fixed.** Plan:35-38 still says
  agent memory files are "the kind of thing" the second reading means;
  their content was not read (E2:345-346). Plan:391 still orders VS Code's
  trust prompt "before its dev container configuration runs", which the
  claims check found the page does not say. Fix: drop both assertions.
- **R8 (note) F3 fixed in the console, not in the mock.** The export dialog
  shows "Environment recipe 1 script, 1.2 KB" (`mock/index.html:231`)
  while the first page says no member has one and the console says `none`.
- **R9 (note) F24's second half and F29's `docs/install.md` are unanswered**:
  whether `--out` overwrites; section 7 relies on a server move, but the
  docs list at plan:413-418 omits `docs/install.md`.

## 2. Contradictions introduced by the revision

- **C1 (should fix) The two console examples describe one file two ways.**
  Export (plan:85-93) writes `cloudfield-export-2026-12-03.json`, `sha256
  9f2c...e1`, with `environment recipe none`, 12 preferences and 31 notes.
  Import (plan:97-110) reads the same name and the same digest, finds a
  1204-byte recipe, and lists 4 preferences and 2 notes, while the Review
  table says "Every item is a line". Counting inside the import example is
  right: 2 preferences + 1 note + 1 recipe = "Import 4 items", and the three
  result lines match. Fix: give the import a different file (another
  server's export with a recipe) and either matching counts or an explicit
  `… 41 more lines` line.
- **C2 (should fix) Decision 1's cost for B does not add up.** Build plan:
  step 1 is three PRs of 1-2 days, step 2 one of 1-2 days: 4 PRs, 4 to 8
  days, not "4 to 7". A adds step 3 (1 + 1-2): 6 PRs, 6 to 10 days, which
  matches. Fix: "about 4 to 8 days".
- **C3 (note) Decision 4's "half the cost of step 1".** Dropping import
  removes one of step 1's three PRs and one dashboard dialog, about a
  third. The older-server message also sits only in the import PR row
  (plan:404) though `export` needs it first. Fix: "about a third"; move the
  message to the export row.
- **C4 (note) Section 1 vs the JSON example.** Section 1 (plan:127) exports
  preferences with "created and changed times"; the JSON (plan:233) has
  none, and `preference.Service.Add` cannot set them. Section 3 says
  multi-line text is an array of lines, but `text` of notes and
  preferences is a string; notes may hold newlines
  (`internal/memory/memory_test.go:278`). Fix: drop the times from the
  table or add them to the JSON; say `text` is a string because both are
  short, or make it `lines`.
- **C5 (note) Section 4 promises a field `memory.Service.Add` cannot set.**
  "The source reference names the file's digest" (plan:290-291):
  `MemoryAddParams` has no source reference
  (`internal/protocol/memory.go:101-109`) and `add` never sets
  `store.Memory.SourceRef` (`internal/memory/memory.go:108-111`). Fix: name
  the change, or drop the sentence.
- **C6 (note) Step order vs the export output.** The recipe PR (step 3,
  first) prints "cloudfield env draft writes one", a command that ships in
  the next PR. Fix: swap the two step-3 PRs or word the line per step.
- **C7 (note) Member-scope notes lose their owner.** A note typed with
  `--me` is a member note only its owner may change (`docs/memory.md:100-103`).
  The format has `pinned_for_me` but no scope, and import adds every note
  unpinned with no scope stated, so it comes back as a workspace note any
  collaborator may replace or remove. Fix: export `scope` and import it.

Review table vs body: consistent; reviewer counts (12/1, 34/2, 22) match
the reports.

## 3. First page

Lines 1-80 are enough to decide: reading, scope with cost, the environment,
import, who, order. Each row names a real alternative with a cost, except
row 4 (C3) and row 1's B range (C2). Row 2 interacts with row 1: under B
agent memory is a default export, which row 2's recommended "opt-in"
contradicts; plan:410 resolves it, the table does not. Fix: row 2 says
"under A".

## 4. New numbers, paths and lines

Verified correct: `docs/security.md:554-555` (shared home) and `:562-565`
(`~/.local/bin`); `docs/environments.md:35-37`, `:739-741`;
`internal/protocol/memory.go:40-43` (1024 + 20 × 512 + title ≈ 11.5 KB);
400 KB for 200 × 500 characters; `cmd/aether/config.go:199-202` (deny
lists printed); `docs/security.md:981-983`; `internal/sshd/preference.go:66-78`,
`:83-87`; `internal/memberhome/config.go:597-626` (deny list, ignore list,
scan with path; no allow list); `internal/webgate/api.go:20,35-49`;
`docs/memory.md:132-134`; `docs/assistant.md:660-664`;
`docs/plans/2026-11-27-multi-machine.md:688-696`; 849 files / 8.3 MiB,
2 files / 14 KB, 225 KB, 14.6 GB, 835 files / 8.7 MB (E1:11,139; E2:36-37,
334, 345-346, 435). Wrong: R3, R4. Minor: plan:132 takes 849 from E1 and
"832 plugins" from E2, whose plugin counts differ (E1:139 says 834).

## 5. Privacy

No real person's name, member or run id, host, address, token, real note
or preference text in the plan, README.md, E1-E4, reviews/, mock/ or
scripts/. `note-7vdys4dfm4` (plan:109) and its text are the public example
at `docs/memory.md:59`; "Alice" (`mock/index.html:49`) is in public docs;
`13.148…` (`mock/icons.js:27`) is SVG path data; `gho_` (E4:94) is a word.
The live server's shared filesystem line that the claims review flagged
(old E2:291) is gone. What remains is the session owner's own home,
permitted by the brief: per-class sizes (E2:294-305), which config
dotfiles exist (E2:337-339), and the withheld tools' rounded sizes and
install routes (E2:222-223, 238-239, 251, 363-364). No hit requires
removal; the last group is a judgement call already raised by claims.md.
