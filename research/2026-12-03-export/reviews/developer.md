# Review: export plan, as a new developer who uses it and as its builder

Reviewer: fresh context, did not write the design. Reviewed
`docs/plans/2026-12-03-export.md` at the working tree of 2026-12-03 against
the code at `6f177c29b`. Every claim below names a file and line.

Severity: **blocking** (the owner cannot decide correctly, or a user loses
data or gets the wrong thing), **should fix**, **note**.

## 1. First page (lines 1-75)

**F1 blocking: the decision-1 fork is muddled and not fairly offered.**
Line 33-36 names the second reading ("only memories, those about your account
and the server's environment; agents' own memory files are mostly that").
Line 72-74 then says "approving steps 1 and 2 alone serves the memories only
reading". Step 2 makes agent memory opt-in (`--agent-memory`), so the best
form of the second reading (agent memory by default, no environment work) is
not on the table. Row 1's "agent memory by default" does not say it drops
decision 2, and row 2's "leave the environment out" does not say it is that
reading. Two decisions are one, and both are split across rows.
Fix: one row "Scope" with two options and their cost: A) preferences + own
notes + environment recipe (6 PRs); B) preferences + own notes + agent memory
by default, no environment (4 PRs). Then decision 1 is only "which memories".

**F2 should fix: cost is not on the first page.** Six PRs and the 1 to 2 day
estimates are at line 352-359. Fix: put "6 pull requests, about 7 days" in
row 7.

**F3 should fix: the example promises an environment that no member has.**
Line 82 prints `environment recipe 1 script, 1204 bytes`. No member has
`~/.aether/environment.sh` today; it exists only after step 3 and only if the
member writes one or runs `env draft`. See F5.

**F4 note: rows 3, 5 and 7 are not decisions the owner needs.** Row 3 bundles
format, size limit, digest and signing; row 5 bundles "who" and "not the give
me my data answer"; row 7's alternative "everything at once" is a straw man.
Fix: keep 3 as "one JSON file vs archive", move the rest to the body.

## 2. Walking through export then import on a new server

**F5 blocking: the default export silently misses "my environment".** I run
`cloudfield export` the day step 3 ships. I never wrote a recipe. The file
holds no environment and the output (line 79-88) has no line for that case.
The owner asked for "the custom environment that will be set up on the
server"; every existing member's export lacks it. Fix: when the recipe is
missing, print `environment recipe none: your saved environment is not in this
file; write ~/.aether/environment.sh or run cloudfield env draft`, and say on
page 1 that the environment travels only for members who keep a recipe.

**F6 should fix: workspace names that differ lose everything.** Line 243:
notes and workspace preferences with no same-named workspace are skipped;
`--into <workspace>` puts all notes in one. With notes in `api` and `web` and
the new server's workspaces named `api-server` and `web`, I either lose the
`api` notes or pour both into one workspace; workspace preferences have no
remap at all. Fix: replace `--into` with repeatable `--workspace old=new`,
applied to notes and preferences.

**F7 should fix: the matching rule refuses a viewer's preferences.** Line
243 matches workspaces "among those the importer may push to" for notes and
preferences alike. `preference.add` needs only reach
(`internal/sshd/preference.go:65-79`); notes need push
(`docs/memory.md:120-123`, E1 line 65). A viewer's preference for a workspace
they view is skipped for no reason. Fix: preferences match by reach.

**F8 should fix: pinned notes come back unpinned with no way to re-pin.**
Line 254-256: never pinned, "the plan prints which notes were pinned". The
new ids are not printed, so I hunt them with `memory ls`. My sessions' briefs
on the new server miss them meanwhile. Fix: after import, print one
`cloudfield memory pin --me <new-id>` line per note that was pinned.

**F9 should fix: the preview does not say who will read imported notes.** My
notes become team notes in the target workspace, readable by everyone who
reaches it (`docs/memory.md:14`). On a server with a different team, that is
a disclosure to new people. Fix: the plan line reads `api: would add 18 as
your notes, readable by everyone in api`.

**F10 should fix: "a preview of every text" is contradicted by the mock.**
Line 55 and line 259-260 rest the safety argument on showing every text
before saving (imported preferences become the assistant's instructions). The
console at line 91-98 shows counts only. Fix: say the CLI prints every text
it would add (or under `--dry-run`, with the prompt pointing to it), and show
two such lines in the mock.

**F11 should fix: an existing recipe on the target is unspecified.** Line 95
"would write ~/.aether/environment.sh"; line 262 gives files
identical/refuse/`--overwrite`, line 264 only "written, never run". If the
new server's home already has one, I do not know whether it is replaced.
Fix: the recipe follows the files rule, stated in section 4.

**F12 should fix: `env apply --reset` can destroy a saved environment.**
`env reset` "destroys ... saved image" (`cmd/aether/env.go:57-60`). Line
161-162: `--reset` resets, then replays, then saves. A recipe that fails (a
rotated third-party apt key, E2 C row 4 "how it fails") leaves me on the
standard image with my old saved image gone. The plan also does not say
whether a non-zero exit saves. Fix: drop `--reset`; never save on non-zero
exit.

**F13 should fix: `env apply` over `terminal.exec` is worse than what exists.**
`terminal.exec` buffers output until the end and, past 10 minutes, returns no
output at all, only `the command passed the 10m0s time limit`
(`internal/scheduler/terminal_exec.go:55-59`). A recipe that downloads 140 MB
on a slow link shows nothing for minutes, then fails blind. Today I can open
`cloudfield terminal`, run `bash ~/.aether/environment.sh` with live output
and no limit, then `cloudfield env save` (`cmd/aether/env.go:42-53`). Fix:
drop `env apply`; document those three commands. This also removes a PR.

**F14 note: what `env draft` gives when tools are undetectable.** For the
measured home the draft reinstalls the apt tool and the npm package and
leaves a 278 MB tree as a comment (E2 lines 396-415). The plan says so
(line 168-170). Good; the docs page should show such a draft so a person
knows the comment means "write this yourself".

**F15 note: "in person" is not enforceable for `env apply`.** It is a CLI
composite of `terminal.exec` and `env.save`; whatever can call those can do
what it does. The control is reading the script, as line 185-186 says; drop
"in person" from line 182.

## 3. Is it compact

**F16 should fix: the environment grew a subsystem.** Recipe convention,
`env apply`, `env draft`, a new image label, and a recipe section in the
file. The smallest version that still answers the owner's sentence:

1. `cloudfield export`/`import`: preferences, own notes, and the recipe file
   if `~/.aether/environment.sh` exists (one more home file read).
2. Dashboard buttons.
3. `cloudfield env draft` with the base label, so a member without a recipe
   gets one; docs: replay with `cloudfield terminal` then `env save` (F13).

Three or four PRs instead of six.

**F17 should fix: speculative pieces.**
- 500-note cap (line 256-257): members have no count limit (E1 line 65), so a
  member with 501 notes cannot import their own export, and the plan does not
  say whether the file is refused whole or truncated. Drop it, or apply the
  same cap at export.
- "reads its own version and the one before" (line 226-227): version 1 has
  no previous. Drop until version 2.
- `--overwrite` exists only for opt-in agent files (step 2). Ship it there.
- `--into`: see F6.
- Duplicate-key refusal (line 225): Go's `encoding/json` keeps the last
  duplicate silently; this needs a token-level reader. Say so in the PR row,
  or drop it (a duplicate key in a file this tool wrote cannot happen).

**F18 should fix: git identity and launch choices dropped without a reason.**
E1 line 151 and 165 list git identity (`members.git_name`, `git_email`, set
with `cloudfield member git`, `cmd/aether/membergit.go:12`) as "Yes" to
carry, and launch choices as "Partly". The plan's table (line 120-123) only
names `.gitconfig` as "never, keys and code" and launch choices as "not
memories". Git identity is two strings with no secret, and a person moving
servers will miss it. Fix: add git identity to the default; give launch
choices a row with the real reason (they hold member ids of this server).

**F19 note: agents' notes left out.** Most notes are written by agents; the
reason "unreviewed by anyone" (line 115) is fair. Keep, but say on page 1 that
"your notes" means notes you typed or pinned, not your sessions' notes.

## 4. The format

**F20 should fix: "readable and diffable" is false for the recipe and files.**
In JSON a shell script or a markdown file is one line with `\n` and `\"`
escapes: unreadable in a pager, and any edit shows the whole line changed in
`diff`. For the default sections (preferences up to 500 characters, notes up
to 1024 bytes) JSON reads fine. A `.tar.gz` would read well per file but has
paths, links and expansion to bound on import, cannot be produced as a
single download without an archive writer in the dashboard, and still is not
diffable without unpacking. A directory cannot be downloaded from the
dashboard as one thing. Judgement: keep one JSON file; store multi-line text
as `"lines": [...]` (diffable line by line, readable in a pager), or drop the
"readable/diffable" claim (line 1-5, 194-195).

**F21 note: "sorted keys" contradicts the example.** Line 194 says sorted
keys; the example at line 198-210 starts with `format`, `version`,
`exported_at`. Go writes struct fields in declaration order. Say "fixed key
order".

## 5. CLI and dashboard conventions

**F22 note: output matches existing conventions.** `would add/skip` follows
`config push --dry-run` (`cmd/aether/config.go:460-464`); the `[y/N]` prompt
and `--yes` without a terminal follow `env reset` (`cmd/aether/env.go:55-62`);
errors get `aether:` from `cmd/aether/main.go:27`. The plan shows no error
line; add one real refusal (an unknown version) to the mock.

**F23 should fix: compatibility with an older server is unstated.** A new CLI
calling `export` on an older server gets `CodeMethodNotFound`. The repository
already handles that case (`cmd/aether/config.go:543`, `cmd/aether/mcp.go:57`).
Fix: say what the CLI prints, and put it in PR 1.

**F24 note: `cloudfield export` at top level.** No existing noun fits
(`account` is agent accounts, `cmd/aether/account.go:16`; `memory` is team
memory only, and preferences have no CLI today). Top level is acceptable,
but the generic name invites the "give me my data" reading the plan rejects
(line 291). Fix: the command's `short` says "your preferences, notes and
environment recipe; not a full copy of your data". Also say whether `--out`
refuses an existing file.

**F25 should fix: Settings → Memory is the wrong-looking home.** That page
is scoped "Your account" and holds preferences only
(`web/src/routes/settings/memory.tsx:187`); team notes live on the Memory
page and the recipe belongs to Environment. A person will read
**Export…** there as "export my preferences". Fix: a section titled
"Export and import" on that page whose text names all three sections, or its
own Settings row in group You.

## 6. Build plan

**F26 should fix: PR 1 is over 400 lines and holds the reader it does not
use.** It carries a new reach-filtered store query, the RPC method and
protocol types, the format, a strict reader (only import needs it), the
audit entry, the CLI with its output, and docs. For scale:
`cmd/aether/config.go` is 676 lines; `cmd/aether/memory.go` 440. Fix: move
the reader to PR 2.

**F27 should fix: the privacy test ships one PR after the method.** PR 2
holds "a test per table that must not serve either method", but PR 1 ships
`export`. That test guards "only you can read your preferences". Fix: the
export half of the test goes in PR 1.

**F28 should fix: the dashboard PR is optimistic.** Two dialogs (one with a
plan of up to 200 preferences and 500 notes, F10), a file picker, a download,
an end-to-end spec, screenshots and a design-review loop, in one day and 400
lines, on a page that is 279 lines today with specs of 39 and 73 lines
(`web/e2e/memory.spec.ts`, `web/e2e/preferences.spec.ts`).

**F29 should fix: docs to update are not named.** `docs/memory.md`;
`docs/assistant.md` "Preferences" ("not synced to other servers", line
660-661, and "never imports your agent's own memory files", line 663-664);
`docs/privacy.md`; `docs/environments.md`; `docs/environment-home.md`;
`docs/teams.md` (removal: export first); `docs/install.md` (server move);
`docs/local-gateway.md` method table (line 1646-1647 lists
`preference.*`). Fix: one docs column per PR row.

**F30 note: a preference marked "imported" needs a label.** No CHECK on
`member_preferences.source` (`internal/store/migrate.go:2260`), so the
value is cheap, but `web/src/routes/settings/memory-row.tsx:31` reads
"Added in Settings" for anything else; the dashboard PR must add the label.

## 7. Wording

- **F31 should fix**: line 21 "is, literally, the assistant's preferences".
  E1 line 7 says "reads most literally". The owner did not use the Settings
  label. Say "most literally reads as".
- **F32 should fix**: line 149 and 53 give "1.2 KB" for "a setup script the
  member owns". E2 C row 4 gives 1.2 KB for the *detected* recipe, which
  misses one of three tools; row 6 (member-written) has no size. Line 30-31
  ("recovers one of three") and line 148 ("loses two of three") disagree
  with E2 lines 396-415 (apt and npm recovered, one tool lost). Use E2's
  numbers.
- **F33 note**: line 85 "0 findings in what is included" is true by
  construction, since a hit leaves the item out. Print "N left out by the
  scan" instead.
- **F34 note**: line 163-164 "should replay in under a minute" is a guess;
  write "not measured".
