# Release D: checkout edits, environment and terminals on cards

Parts D-05 and D-08. "Core" is the shared section beside this file: the card
pipeline, the lists a method joins, the release switch, push, and the card
`body` block (kind `text | diff | command | table`). Code facts are from main
at `2fdecb1e1` unless a branch is named.

Every method below joins core's lists the same way, from `init` in D's own
files, and so each part's **Files** list names only what differs:

- `tiers` (`internal/assistant/tools/tools.go:44`) as `tierConfirmed`.
- `restricted` (`internal/grant/decide.go:96`), so no grant, rule or
  auto-approval passes it. None joins `RuleMethods` (`decide.go:92`) or
  `capabilities` (`decide.go:105`); `TestEveryActionHasAGrantCapability`
  (`internal/assistant/tools/grant_test.go:17`) accepts a `restricted` entry.
- `actSummaries` (`internal/assistant/tools/act.go:18`): one summarizer per
  method that writes core's card payload from the typed parameters.
- `Ops` (`internal/ops/ops.go:405`) through `.offer(TierConfirmed)`
  (`ops.go:310`), with no connector `Scope`.

---

### D-05 Edit, commit and push a checkout on a card

**Rule.** A person can have the Assistant edit, rename or remove a text
file in a session's checkout, commit chosen files and push the session's
branch. Each is one card. An edit card shows the whole change as a diff
against the file's content when the card was made, and the run is refused
if the file changed since. Refused from the Assistant: binary uploads, any
edit to a workspace base (only a session checkout), a diff over 32 KiB or
600 lines, and a push to the repository's base branch.

**Today.**
- `files.write`, `files.upload`, `files.rename`, `files.remove` are
  registered unguarded (`internal/sshd/files.go:41-44`) and authorize inside
  `changeFiles` (`files.go:379-436`): `Steer` on the run when `run_id` is
  set, else `Push` on the workspace and `ref` = the workspace's base branch
  (`files.go:408-425`). A checkout in a VM is held awake for the change
  (`files.go:426-439`).
- `files.write` refuses NUL bytes (`files.go:261-263`). It needs the
  `revision` from `files.read`, the SHA-256 of the whole file, for an
  existing file; an empty revision creates a file
  (`internal/protocol/files.go:68-85`). Writes carry the member's git
  identity and signing key (`files.go:338-358`). Files are capped at
  `gitengine.MaxFileBytes`, 64 MiB (`internal/gitengine/files.go:43`).
- `files.rename`, `files.remove` and `files.upload` require `run_id`
  (`files.go:283-285`, `:299-301`, `:319-321`). `files.upload` takes bytes
  as base64 with `overwrite` (`protocol/files.go:89-96`).
- `run.git.commit` and `run.git.push` are guarded by `Push` on the run
  (`internal/sshd/runrepo.go:38-39`) and rechecked by `runRepoAuthority`
  (`runrepo.go:84-124`). Both take `expected {branch, head}`
  (`protocol/runrepo.go:63-66`, `:137-143`, `:211-216`). A commit message is
  at most `MaxRunGitMessageBytes`, 16 KiB, without NUL
  (`internal/runrepo/git.go:225`); a commit names at most
  `MaxRunGitPaths`, 256 paths (`protocol/runrepo.go:22`). A push names
  `target {remote, repository, head_branch}` (`protocol/runrepo.go:205-209`).
- `run.pr.create` is a confirmed method (`tools.go:97`) with grant
  capability `CapActPRCreate` (`decide.go:118`); its card is the summary
  line `summarizePRCreate` writes (`act.go:202-224`): session, branch,
  head short SHA, target and title.
- `run.git.log` returns `MergeBase..Head` with subjects
  (`protocol/runrepo.go:179-195`). `go-difflib` is already a direct
  dependency (`go.mod:31`, used in `internal/acphost/project.go`).

**Decisions.**
- **One tool, `action` enum**: `write | rename | remove | commit | push`.
  One tool costs the tool-list budget once.
- **No `files.upload`.** A card cannot show bytes whole, and the Assistant
  writes text only. Text goes through `write`.
- **Session checkout only.** `run_id` is required from the Assistant. A
  base edit is a signed commit on the branch every new session starts from
  (`files.go:415-421`); that change reaches the team through a session and a
  pull request instead.
- **Size limit (ruling 2):** the unified diff the card shows is at most
  32 KiB and 600 lines, and the file after the edit at most 1 MiB. Larger is
  refused with the limit named; the person makes that edit in the Files tab.
- **Edits as replacements.** The Assistant sends `edits` (exact old text,
  new text, each old text found exactly once) or `content` for a new file.
  The server applies them to the content it reads, so the model never
  resends a whole file and the diff is the server's.

**Files.**
- `internal/sshd/daily_checkout.go` (new): the five actions; builds the
  card (reads the file, applies edits, diffs, pins), runs at Confirm.
- `internal/sshd/daily_checkout_test.go` (new).
- `internal/runrepo/daily_range.go` (new): commits in `<remote>/<branch>..head`
  for the push card, at most 50, newest first.
- `internal/protocol/daily_checkout.go` (new): the types below.
- `internal/assistant/tools/daily_checkout.go` (new): `init` rows into the
  four lists above; summarizer `summarizeCheckoutChange`.
- `internal/ops/daily_checkout.go` (new): `init` appends the op to `Ops`.
- `web/src/lib/assistant-tools/daily.ts` (new, shared by D): the tool row.
- `docs/assistant.md` (touched): what the Assistant can change in a
  checkout and what it cannot.

**Data shapes.**

```go
// Tool aether_checkout_change; method daily.checkout.change.
type DailyCheckoutParams struct {
	Action      string              `json:"action"` // write|rename|remove|commit|push
	RunID       string              `json:"run_id"`
	Repo        string              `json:"repo,omitempty"`
	Path        string              `json:"path,omitempty"`    // write, remove, rename (from)
	To          string              `json:"to,omitempty"`      // rename
	Content     *string             `json:"content,omitempty"` // write: new file only
	Edits       []DailyEdit         `json:"edits,omitempty"`   // write: existing file
	Paths       []string            `json:"paths,omitempty"`   // commit
	Message     string              `json:"message,omitempty"` // commit
	Target      RunGitPushTarget    `json:"target,omitempty"`  // push
}
type DailyEdit struct{ Old, New string }

// Pinned by the server on the card; never from the Assistant.
type DailyCheckoutPin struct {
	WorkspaceID string         `json:"workspace_id"`
	Revision    string         `json:"revision,omitempty"` // SHA-256 of whole file, "" = must not exist
	After       string         `json:"after_sha256,omitempty"`
	Expected    RunGitExpected `json:"expected,omitempty"` // commit, push
	Commits     []string       `json:"commits,omitempty"`  // push: SHAs shown
}
```

Card payload (core's shape): `title`, `lines[]`, `body` with
- write: `kind: diff`, unified diff, 3 lines of context, path in the header;
- rename: `kind: text`, `from → to`;
- remove: `kind: table`, rows `path | size | uncommitted changes (yes/no)`,
  at most 200 rows;
- commit: `kind: text` message whole, then `kind: table` rows
  `path | change (added/modified/deleted/renamed) | size`;
- push: `kind: table` rows `short SHA | subject | author`, newest first.

Audience column (plan C.4, for W-17): `write` and `rename` content `own`;
`commit.message` **`outward`** (it reaches the forge on push); `push`
`outward`. Read level of the result (W-17 row): `server` (typed results
only; no file text is returned).

**Server checks.** At card time and again at Confirm (ruling 3), in
`daily_checkout.go`, before the existing handler runs with its own checks:
1. Switch on and caller is the Assistant socket; else not offered (core).
   `TestDailyCheckoutOffSwitchNotOffered` (`internal/assistant/tools`).
2. `run_id` present; no `workspace_id`-only form. Refusal "The Assistant
   edits a session's checkout, not a workspace base".
   `TestDailyCheckoutRefusesWorkspaceBase` (`internal/sshd`).
3. Member has `Steer` (write, rename, remove) or `Push` (commit, push) on
   the run now, through the existing `changeFiles` / `runRepoAuthority`.
   `TestDailyCheckoutRechecksPermissionAtConfirm` (`internal/sshd`): role
   lowered between card and Confirm, run refused, names the role.
4. write: each `old` occurs exactly once in the current content; the file
   is text (no NUL) and at most 1 MiB after the edit; the diff is at most
   32 KiB and 600 lines. `TestDailyCheckoutEditLimits` (`internal/sshd`),
   one case per limit, each error names the limit.
5. write: at Confirm the file's SHA-256 equals the pinned `revision`
   (or the file still does not exist), and the content written hashes to
   `after_sha256`. The write passes the pinned revision to `FilesWrite`, so
   a change between read and write is refused by the engine too.
   `TestDailyCheckoutFileChangedBeforeConfirm` (`internal/sshd`).
6. remove: a directory over 200 files is refused; at Confirm the file list
   and sizes equal the card's. `TestDailyCheckoutRemoveListPinned`.
7. Paths pass `gitengine.ValidatePath` and the Release 1 secret screen
   (`internal/assistant/tools/screen*.go` on `origin/cloudfield/assistant-reads`),
   so `.env`-shaped paths are refused. `TestDailyCheckoutSecretPathRefused`.
8. commit: message at most 4 KiB, no NUL, shown whole; paths at most 50;
   `expected` = branch and head read at card time; at Confirm the engine
   refuses a moved head (`repoActual`). `TestDailyCommitHeadMovedRefused`.
9. push: `target.head_branch` is not the repository's base branch
   (`call.repo.BaseBranch`). `TestDailyPushBaseBranchRefused`.
10. push: at Confirm `head` equals the pinned head and the commit range
    equals the card's list; over 50 commits is refused at card time.
    `TestDailyPushRangeChangedRefused`.
11. `files.upload` is never offered and a `daily.checkout.change` with any
    other action is refused. `TestDailyCheckoutUploadNotOffered`.

**The card.**
- Titles: "Edit `<path>`", "Create `<path>`", "Rename `<from>`",
  "Remove `<path>`", "Commit to `<branch>`", "Push `<branch>`".
- Line 1: session name and owner ("Session *fix-login* (yours)").
- Line 2 for commit and push: "Head `<short sha>`". For push also
  "To `<remote>` (`<repository>`), branch `<head_branch>`".
- Body as above; diffs in the shared diff view, added/removed lines marked
  by sign and colour.
- Buttons: **Confirm**, **Decline** (core).
- Refused at Confirm: the card turns to "Not run: `<path>` changed after
  this card was made." or "Not run: the branch head moved from `<a>` to `<b>`."
  with **Ask again**, which asks the Assistant for a new card.
- Expired (core's expiry): "Expired. Nothing was changed."
- 390 wide: diff lines wrap with a gutter of one sign character; file
  tables drop the size column into a second line per row; the body scrolls
  inside the card with Confirm kept visible at the bottom.

**Tests.** Written first: checks 2, 3, 5, 9, 10, 11 above. Also
`TestDailyCheckoutCardShowsWholeDiff` (`internal/assistant/tools`): the
payload body equals the server diff byte for byte; `daily.test.ts`
(`web/src/lib/assistant-tools`): diff and table bodies render whole at 390;
one end-to-end spec `web/e2e/daily-checkout.spec.ts`: Assistant proposes an
edit, person confirms, file changed; second card refused after a hand edit.

**Size.** About 700 lines with tests and docs (plan said 350; the diff
pin, remove list and push range are the difference). **Needs:** S1, core,
Release 1 secret screen. **Can be built beside:** D-01..D-04, D-06, D-07,
D-08.

**Wording.**
- Tool description: "Change a session's checkout: edit, rename or remove a
  text file, commit chosen files, push the session's branch. Each call is a
  card the person confirms."
- "Edit `<path>`" / "Create `<path>`" / "Rename `<from>`" / "Remove `<path>`"
  / "Commit to `<branch>`" / "Push `<branch>`"
- "Head `<short sha>`"
- "To `<remote>` (`<repository>`), branch `<branch>`"
- "Uncommitted changes" (table column)
- *(data)* "Not run: `<path>` changed after this card was made."
- *(data)* "Not run: the branch head moved from `<a>` to `<b>`."
- *(limit)* "The change is `<n>` KiB; a card shows at most 32 KiB. Make this
  edit in the Files tab."
- *(limit)* "The change is `<n>` lines; a card shows at most 600 lines."
- *(limit)* "The file would be `<n>` MiB; the Assistant edits files up to 1 MiB."
- *(limit)* "`<dir>` holds `<n>` files; the Assistant removes at most 200 at once."
- *(limit)* "The push has `<n>` commits; a card lists at most 50."
- "The Assistant edits a session's checkout, not a workspace base."
- "The Assistant does not push to `<base>`. Open a pull request instead."
- "The Assistant writes text files only; upload this file yourself."
- "Ask again"
- *(data)* "Expired. Nothing was changed."

---

### D-08 Environment and terminal on cards

Cut: three pull requests, because the whole is about 1,800 lines.

| Part | Adds | Lines | Needs |
|---|---|---|---|
| D-08a | The member's own environment: stop, reset, recipe, agent config, agents | 750 | S1, core |
| D-08b | The Assistant principal, and a session's development terminal | 600 | S1, core |
| D-08c | A session's browser and captures | 450 | D-08b |

#### Shared decisions

**One card per call, never a lease card.** Ruling 1 says nothing passes
without a tap, so every keystroke the Assistant sends is on a card a person
confirmed. One card carries a short **batch of steps** shown whole, at most 20 steps and
8 KiB of typed text (`MaxDevInputBytes`, `internal/protocol/development.go:50`).
The Assistant holds a surface lease only while a confirmed batch runs and
gives it up when the batch ends, at most 2 minutes. A person on a phone
confirms one card for "type these 6 things and wait for the prompt", not
six.

**What the Assistant reads back.** Terminal and browser text is *outside*
(plan C.4 table). Every result below that carries command, terminal or page
text sets the context level to `outside` through W-17's per-method table;
D adds the rows, W-17 owns the mechanism. Bounds:
- `terminal.exec` (if shipped, see open decision): exit code, then the last
  16 KiB of stdout and of stderr each, with each stream's full size and
  `truncated`. The runtime refuses a command whose two streams pass 1 MiB
  (`internal/runtime/runtime.go:605-611`); the Assistant sees that error.
- Development terminal batch: the screen after the last step, at most
  `MaxDevOutputBytes`, 8 KiB (`development.go:49`).
- Browser batch: page URL and title, and the snapshot bounds of today
  (`MaxDevSnapshotNodes` 128, `MaxDevSnapshotChars` 8 KiB, `development.go:53-54`).

**Command card (rule 1).** Kind `command` body shows, whole: the exact
command (argv joined with shell quoting, or the shell line), the directory,
the user, and where it runs; then one fixed line on sign-ins (below). The
card never shortens the command; over 4 KiB is refused.

---

#### D-08a The member's own environment on cards

**Rule.** A person can have the Assistant stop or reset their environment,
draft its recipe, edit a skill, hook or MCP file in an agent's config
folder, push or roll back that config, and install, remove or define an
agent. The server refuses any path the credential filter hides, the
`allow_secret` field, and config imports.

**Today.**
- `terminal.stop`, `terminal.exec`, `env.reset` are registered unguarded
  and act on the caller's own environment (`internal/sshd/terminal.go:26-29`,
  `:344-379`). `terminal.exec` runs `$SHELL -lc <command>` in the member's
  environment container, working directory the member's home, under a
  10-minute limit (`internal/scheduler/terminal_exec.go:15-65`,
  `protocol.TerminalExecTimeout`, `internal/protocol/protocol.go:122`).
  Reset destroys the container, unsaved changes and the saved image
  (`internal/scheduler/environment_save.go:118`; `docs/environments.md:246-254`).
- `env.draft` is guarded by `Launch` (`terminal.go:30`), drafts a recipe and
  writes `.aether/environment.sh` in the home, replacing one only with
  `overwrite` (`terminal.go:381-396`, `protocol/terminal.go:125-138`).
- `config.write` (`internal/sshd/config.go:312-327`) goes through
  `HomeConfigBackend.Write` (`config.go:190-204`) to `ConfigWrite`, which
  refuses a credential basename or a default-ignored path with
  `ErrConfigDenied` (`internal/memberhome/config.go:495-525`), a binary or
  too-large file, and needs the file's revision. `config.import` takes
  base64 files and modes (`config.go:329-380`, `protocol/config.go:84-96`).
- `profile.push` refuses a credential basename (`internal/profile/profile.go:488`)
  and scans content for secrets unless the path is in `allow_secret`
  (`internal/sshd/profile.go:60-86`, `internal/profile/scan.go:110-123`).
- `agent.install` runs a shipped agent's install command
  (`internal/sshd/agent.go:283-306`); `agent.remove` deletes a shipped
  agent's links or a member definition (`agent.go:310-344`);
  `agent.register` stores a member definition with executable, argv lists,
  profile root, credential paths and deny names (`agent.go:35-75`).
- The home's credential locations: `homeCredentialPaths`
  (`internal/memberhome/home.go:62`) and every shipped agent's deny names
  (`shippedDenyNames`, `home.go:52`), joined in `homeLocked` (`home.go:65`).

**Decisions.**
- One tool `aether_environment`, `action` enum:
  `stop | reset | draft_recipe | config_write | profile_push |
  profile_rollback | agent_install | agent_remove | agent_register`
  (`exec` added only if the open decision says so).
- **`config.import` is not opened.** It takes bytes and file modes a card
  cannot show whole; `config_write` covers a text file at a time.
- **`profile.push` from the Assistant takes inline `files` only** (path,
  mode, text content), at most 10 files and 64 KiB in all, each shown whole;
  `paths` and `blobs` are refused.
- **The Assistant's credential filter is the home's, not one agent's.**
  Every config, profile and agent path from the Assistant is checked with
  `homeLocked` on the home-relative path, in addition to today's checks.

**Files.**
- `internal/sshd/daily_environment.go` (new): the actions, card payloads,
  the filter, Confirm-time rechecks.
- `internal/sshd/daily_environment_test.go` (new).
- `internal/memberhome/daily_locked.go` (new): exported `HomeLocked(rel)`
  over `homeLocked`.
- `internal/protocol/daily_environment.go` (new).
- `internal/assistant/tools/daily_environment.go`, `internal/ops/daily_environment.go`
  (new): `init` rows.
- `web/src/lib/assistant-tools/daily.ts`: the tool row.
- `docs/assistant.md`, `docs/environments.md` (touched): what the
  Assistant may change in the environment and what stays yours.

**Data shapes.**

```go
// Tool aether_environment; method daily.environment.
type DailyEnvironmentParams struct {
	Action     string                 `json:"action"`
	Harness    string                 `json:"harness,omitempty"`     // config_write, profile_*
	Path       string                 `json:"path,omitempty"`        // config_write
	Edits      []DailyEdit            `json:"edits,omitempty"`       // config_write, existing file
	Content    *string                `json:"content,omitempty"`     // config_write, new file
	Files      []ProfileFile          `json:"files,omitempty"`       // profile_push
	SnapshotID string                 `json:"snapshot_id,omitempty"` // profile_rollback
	Agent      string                 `json:"agent,omitempty"`       // agent_install, agent_remove
	Enhanced   bool                   `json:"enhanced,omitempty"`    // agent_install
	Definition *AgentDefinition       `json:"definition,omitempty"`  // agent_register
	Overwrite  bool                   `json:"overwrite,omitempty"`   // draft_recipe
	Command    string                 `json:"command,omitempty"`     // exec, if shipped
}
```

Pins: config revision and after-hash (as D-05); the drafted recipe's
SHA-256; the profile head snapshot ID; for `agent_install` the exact install
command `profile.InstallCommand(enhanced)` shown on the card.

**Server checks.** All at card time and again at Confirm.
1. A config or profile path for which `HomeLocked(path.Join(localRoot, rel))`
   holds, or today's `DeniedBasename`/default-ignored check holds, is refused
   and no card is made. `TestDailyConfigCredentialPathRefused`
   (`internal/sshd`), one case per entry of `homeCredentialPaths` and one per
   shipped deny name. **Written first.**
2. `allow_secret`, `paths` and `blobs` on `profile_push` are refused from the
   Assistant (ruling 7 field rule). `TestDailyProfilePushAllowSecretRefused`.
   **Written first.**
3. `agent_register`: a `profile_root` or `credential_paths` entry that is
   inside, or contains, a shipped agent's config root or credential path or
   any `homeCredentialPaths` entry is refused.
   `TestDailyAgentRegisterOverlapRefused`. **Written first.**
4. `config.import` and `home.*` are never offered.
   `TestDailyEnvironmentPersonOnlyNotOffered` (`internal/assistant/tools`).
5. `config_write`: limits and pins as D-05 checks 4 and 5 (32 KiB diff,
   1 MiB file, revision). `TestDailyConfigWriteChangedBeforeConfirm`.
6. `draft_recipe`: at Confirm the server drafts again; a different recipe
   is refused. `TestDailyRecipeChangedRefused`.
7. `profile_rollback`: at Confirm the head is still the card's head.
   `TestDailyProfileRollbackHeadMovedRefused`.
8. `reset` and `stop` recheck the member and that the environment is the
   caller's own. `TestDailyEnvironmentResetRechecksMember`.
9. Command card limit: over 4 KiB refused; NUL refused.
   `TestDailyCommandCardLimit`.

**The card.**
- Titles: "Stop your environment", "Reset your environment",
  "Draft your environment recipe", "Edit `<agent>` config `<path>`",
  "Push `<agent>` config", "Roll back `<agent>` config",
  "Install `<agent>`", "Remove `<agent>`", "Define agent `<name>`".
- Reset adds: "Deletes the sandbox, unsaved changes and your saved image."
- Install shows the install command as a `command` body with
  "Runs in: your environment, as you, in `~`" and the sign-in line.
- Config edit: `diff` body. Profile push: one `diff` per file against the
  head snapshot. Rollback: `table` of files that change, `path | change | size`.
- Define agent: `table` of every definition field, whole.
- Buttons, refusal, expiry and 390 as D-05.

**Tests.** Checks 1 to 3 written first. `TestDailyEnvironmentCardWhole`
(`internal/assistant/tools`): payload holds every input field whole.
`daily.test.ts`: command body never truncates. No end-to-end spec: the
environment terminal needs a real container; the integration suite covers
`env.reset` already.

**Size.** About 750 lines with tests and docs; `terminal.exec` adds about
120. **Needs:** S1, core. **Can be built beside:** D-05, D-08b.

**Open decision: does `terminal.exec` ship in D?** A command that reads a
sign-in file cannot be told apart from one that does not, and the
environment terminal is where every sign-in lives. What the card can do is
say so: "Runs in: your environment, as you, in `~`. Your agents' sign-ins
live here; this command can read them." **My pick: not in D.** `agent_install`
covers the common need with a fixed command; `terminal.exec` follows after
W-17 has run in the field, as its own part with this card. If you take it
into D, it is one more action with the command card above, output bounds
above, and `TestDailyExecCardStatesWhereItRuns`.

**Wording.**
- Tool description: "Change your own environment: stop or reset it, draft
  its recipe, edit an agent's config files, push or roll back that config,
  install, remove or define an agent. Each call is a card."
- The titles above.
- *(data)* "Deletes the sandbox, unsaved changes and your saved image."
- "Runs in: your environment, as you, in `~`"
- *(data, if exec ships)* "Your agents' sign-ins live here; this command can read them."
- *(data)* "`<path>` is where a sign-in is kept. The Assistant cannot change it; edit it in the Environment terminal."
- "The Assistant cannot mark a file as allowed to hold a secret. Push it yourself with `cloudfield profile push --allow-secret`."
- "The Assistant imports no config folders. Import it yourself, or ask for one file at a time."
- "`<field>` overlaps where `<agent>` keeps its config or sign-in. Choose another folder."
- *(data)* "Not run: the drafted recipe changed after this card was made."
- *(data)* "Not run: `<agent>` config changed after this card was made."
- *(limit)* "A command on a card is at most 4 KiB."
- *(limit)* "A config push from the Assistant is at most 10 files and 64 KiB."

---

#### D-08b The Assistant principal and a session's development terminal

**Rule.** A person can have the Assistant start a terminal in a session,
type a short batch of steps into it, resize it and stop it, each on one
card. The Assistant never takes a terminal a person or the session's agent
is driving, and it lets go the moment a person takes over.

**Today.**
- Development methods are guarded by `Steer` on the run
  (`internal/sshd/development.go:78-108`) and always call the development
  service as `control.Principal{Kind: PrincipalMember}` (`development.go:110-145`).
- Principal kinds are `member` and `run_agent`; the principal comes from
  authentication, never from request JSON (`internal/control/surface.go:12-30`).
  `validatePrincipal` accepts only those two (`surface.go:75-87`).
- `AcquireSurface` refuses a forced takeover by a run agent
  (`surface.go:169-171`); without force an occupied surface returns
  `ErrOccupied` (`surface.go:212-214`); a person's forced takeover displaces
  any holder (`surface.go:212-216`). Every terminal input is admitted
  against the lease's session and generation (`AdmitSurface`, `surface.go:271-291`;
  `internal/scheduler/dev_terminal.go:900-901`). A disconnected lease expires
  after the reconnect window (`surface.go:138-144`, `:314-326`). On restore
  a member lease comes back disconnected (`internal/control/surface_restore.go:70-85`).
- The scheduler checks the principal kind again
  (`internal/scheduler/development.go:282-296`, `dev_terminal.go:963-975`)
  and labels a terminal's starter (`dev_terminal.go:346-349`).
- `dev.terminal.start` takes argv (empty starts the account shell), cols,
  rows (`protocol/development.go:203-209`); input is
  `text | paste | key | mouse` (`development.go:421-429`).

**Type (rule 2).**

```go
// internal/control/daily_assistant.go
const PrincipalAssistant PrincipalKind = "assistant"
// Principal{Kind: PrincipalAssistant, MemberID: <whose Assistant>}, RunID empty.
var ErrAssistantTakeover = errors.New("control: the Assistant cannot take over a surface")
const AssistantLeaseMax = 2 * time.Minute
```

Where it is checked:
- `validatePrincipal` (`surface.go:75-87`): one added case, MemberID set and
  RunID empty.
- `AcquireSurface` (`surface.go:169`): `force` with `PrincipalAssistant`
  returns `ErrAssistantTakeover`, as for a run agent. Without force it takes
  only a free surface (today's `ErrOccupied`).
- Expiry (`expireSurfaceLocked`, `surface.go:138-144`): an Assistant lease
  carries a deadline at acquire + `AssistantLeaseMax` and expires there
  whether connected or not.
- Restore (`surface_restore.go:70-85`): an Assistant lease is never
  restored; a restart ends it.
- Scheduler (`development.go:286-296`, `dev_terminal.go:963-975`): the new
  kind authorizes as `p.MemberID`, like a member; `StartedBy` reads
  `assistant`.
- sshd: the D handler builds the principal from the Assistant socket's
  authenticated member, never from parameters. A dashboard call can never
  carry it.

The lease is taken when a person confirms a batch and released when the
batch ends. It also ends on the batch's **Stop** button, Assistant **Off**,
Assistant **Pause**, and a person's **Take over**; each cancels the batch's
context, and the D runner calls `ReleaseSurface` in a `defer`.

**Files.**
- `internal/control/daily_assistant.go` (new): kind, error, deadline helper.
- `internal/control/surface.go`, `surface_restore.go` (touched, about 15
  lines): the four checks above.
- `internal/scheduler/development.go`, `dev_terminal.go` (touched, about
  10 lines): the kind's cases.
- `internal/sshd/daily_drive.go` (new): batch runner for terminals; card
  payload; Confirm rechecks.
- `internal/protocol/daily_drive.go` (new).
- `internal/assistant/tools/daily_drive.go`, `internal/ops/daily_drive.go`
  (new): `init` rows.
- Tests in `internal/control/daily_assistant_test.go`,
  `internal/sshd/daily_drive_test.go` (new).
- `docs/coordination.md` (touched, development terminals section): the
  Assistant as a third kind of driver.

**Data shapes.**

```go
// Tool aether_session_drive; method daily.session.drive.
type DailyDriveParams struct {
	Action   string       `json:"action"` // terminal_start|terminal_steps|terminal_stop
	                                       // (D-08c) browser_open|browser_steps|browser_close|captures_keep|captures_delete
	RunID    string       `json:"run_id"`
	Terminal string       `json:"terminal_id,omitempty"`
	Command  []string     `json:"command,omitempty"` // terminal_start
	Cols     uint         `json:"cols,omitempty"`
	Rows     uint         `json:"rows,omitempty"`
	Steps    []DailyStep  `json:"steps,omitempty"`   // at most 20
}
type DailyStep struct {
	Kind      string   `json:"kind"` // text|paste|key|resize|wait_text (D-08c adds browser kinds)
	Text      string   `json:"text,omitempty"`
	Key       string   `json:"key,omitempty"`
	Modifiers []string `json:"modifiers,omitempty"`
	Cols      uint     `json:"cols,omitempty"`
	Rows      uint     `json:"rows,omitempty"`
	TimeoutMS int      `json:"timeout_ms,omitempty"` // wait_text, at most MaxDevWaitMS
}
```

Card body: `kind: table`, one row per step, numbered, `step | exactly what
is sent`. Text is shown with control characters visible (`⏎`, `⇥`, `^C`).
While the batch runs, each row is marked as it is sent, so the conversation
shows every keystroke in order; the result row says where it stopped.

**Server checks.**
1. Principal kind is set by the server from the Assistant socket.
   `TestDailyDrivePrincipalFromSocket` (`internal/sshd`). **Written first.**
2. The Assistant never takes a surface another holder has, person or agent.
   `TestAssistantPrincipalNeverTakesHeldSurface` (`internal/control`).
   **Written first.**
3. `force` with the Assistant kind is refused.
   `TestAssistantPrincipalCannotForce` (`internal/control`). **Written first.**
4. A person's takeover mid-batch displaces the Assistant; the next step is
   refused with `ErrStale` and the card says who took over.
   `TestAssistantLeaseYieldsToPersonTakeover` (`internal/sshd`). **Written first.**
5. The lease ends at `AssistantLeaseMax`. `TestAssistantLeaseEndsOnTime`
   (`internal/control`). **Written first.**
6. The lease ends on the card's Stop, Assistant Off and Assistant Pause:
   `TestAssistantLeaseEndsOnStop`, `TestAssistantLeaseEndsOnOff`,
   `TestAssistantLeaseEndsOnPause` (`internal/sshd`). **Written first.**
7. A restart does not restore an Assistant lease.
   `TestAssistantLeaseNotRestored` (`internal/control`).
8. `Steer` on the run, the member, and the session's login are rechecked at
   Confirm and before each step (today's `authorize` in `developmentAuthority`).
   `TestDailyDriveRechecksSteerPerStep` (`internal/sshd`).
9. At most 20 steps and 8 KiB of text in all; a command over 4 KiB refused.
   `TestDailyDriveBatchLimits`.
10. Every step's text is in the card payload byte for byte; the runner sends
    only what the card holds. `TestDailyDriveSendsOnlyCardSteps`.
    **Written first.**

**The card.**
- Titles: "Start a terminal in *`<session>`*", "Type into `<terminal>`
  in *`<session>`*", "Stop `<terminal>` in *`<session>`*".
- Start: `command` body, "Runs in: session *`<session>`*, as `<account>`,
  in the session's checkout", then "This session's agent sign-in is in
  this sandbox."
- Steps: the numbered table. Line: "Takes the terminal only if nobody is
  driving it, for at most 2 minutes."
- Running: rows tick as sent; **Stop** on the card.
- Ended: "Done: 6 of 6 steps." / "Stopped at step 3: Pat took over." /
  "Stopped at step 3: you pressed Stop." / "Stopped: the Assistant was
  turned off." / "Stopped: the Assistant was paused." / "Stopped at step 4:
  2 minutes passed."
- Refused at card time: "Someone is driving `<terminal>`. The Assistant
  waits until it is free."
- 390 wide: step table becomes a list, one step per line, numbers kept;
  Stop stays pinned at the card's bottom while running.

**Tests.** Checks 1 to 6 and 10 written first, then the rest.
`daily.test.ts`: step table renders control characters visibly and every
step whole at 390. End-to-end `web/e2e/daily-drive.spec.ts`: confirm a
batch, see rows tick; second run where the person clicks **Take over**
mid-batch, card shows who took over.

**Size.** About 600 lines with tests and docs. **Needs:** S1, core.
**Can be built beside:** D-05, D-08a.

**Wording.**
- Tool description: "Drive a session's development terminal or browser: start,
  send a short batch of steps, stop. Each call is a card; nothing runs
  until the person confirms."
- The titles above.
- "Runs in: session *`<session>`*, as `<account>`, in the session's checkout"
- *(data)* "This session's agent sign-in is in this sandbox."
- *(limit, promise)* "Takes the terminal only if nobody is driving it, for at most 2 minutes."
- "Done: `<n>` of `<n>` steps."
- "Stopped at step `<n>`: `<name>` took over."
- "Stopped at step `<n>`: you pressed Stop."
- "Stopped: the Assistant was turned off."
- "Stopped: the Assistant was paused."
- "Stopped at step `<n>`: 2 minutes passed."
- "Someone is driving `<terminal>`. The Assistant waits until it is free."
- *(limit)* "A card holds at most 20 steps and 8 KiB of typed text."
- "The Assistant is driving" (the terminal toolbar label, beside today's
  "The agent is driving"; **Take over** unchanged)
- "Stop" (card button)

---

#### D-08c A session's browser and captures

**Rule.** A person can have the Assistant open a session's preview
browser, run a batch of browser steps, close it, and keep or delete
captures, each on one card, under the D-08b principal and lease rules.

**Today.** Browser mutations carry `DevControlFence` and are admitted
against the `browser` surface lease (`internal/protocol/development.go:517-659`;
`engineering/dashboard-frontend.md:7052-7056`). `dev.browser.wait` carries
no fence (`development.go:660-666`). `dev.artifact.retain` takes capture IDs
and free-text `verification_notes` (`development.go:768-773`).

**Decisions.** `browser_steps` step kinds: `navigate` (url, back, forward,
reload), `click`, `fill`, `select_option`, `key`, `scroll`, `viewport`,
`wait` (text, visible, hidden, url, load), `reset`. A step names its node by
the `node_id` from the latest snapshot and the card shows the node's role
and name from that snapshot beside it; a node not in the snapshot at Confirm
refuses the run. `fill` text is shown whole. URLs must be the session's own
preview origin or an `http(s)` URL shown whole. `captures_keep` notes are
audience `team` (C.4).

**Files.** `internal/sshd/daily_drive_browser.go` (new) and its test;
rows added in D-08b's `init` files; `docs/coordination.md` (touched).

**Server checks.**
1. Each step's node is in the snapshot pinned on the card.
   `TestDailyBrowserNodeChangedRefused` (`internal/sshd`). **Written first.**
2. D-08b checks 2 to 8 hold for the `browser` surface:
   `TestAssistantBrowserLeaseRules` (table test over the six end cases).
   **Written first.**
3. `captures_delete` lists every capture with time and kind; at Confirm the
   list is unchanged. `TestDailyCaptureDeleteListPinned`.
4. `verification_notes` at most 2 KiB, shown whole. `TestDailyCaptureNotesLimit`.

**The card.** Titles "Open the browser in *`<session>`*", "Use the browser
in *`<session>`*", "Close the browser in *`<session>`*", "Keep `<n>`
captures", "Delete `<n>` captures". Steps table as D-08b with the node's
role and name ("click: button *Sign in*"). Running, ended and 390 as D-08b.

**Tests.** As listed; end-to-end added to `daily-drive.spec.ts`: a
two-step browser batch against the mock preview.

**Size.** About 450 lines. **Needs:** D-08b. **Can be built beside:** D-08a.

**Wording.**
- The titles above.
- "click: `<role>` *`<name>`*" / "fill: `<role>` *`<name>`* with `<text>`"
- *(data)* "Not run: the page changed; `<role>` *`<name>`* is no longer there."
- *(data)* "Deletes these captures. They cannot be brought back."
- *(limit)* "Notes on kept captures are at most 2 KiB."
- "The Assistant is driving" (browser toolbar, as D-08b)
