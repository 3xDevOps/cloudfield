# CLO-147 design: the agent names the session branch, under a workspace prefix

Status: design for review. Nothing is built. Line numbers are against `main` at 775b6aab3.

## 1. Lifecycle of a name

**At launch** the server reserves a *provisional* name, as `uniqueRunBranch` does today
(`internal/gitengine/checkout.go:273`, create-only `update-ref` at `:309`), but without the id:

`<prefix><name>`, where `<name>` is, first that exists:
1. the name the person typed at launch (dashboard, `cfd session --branch`, connector `branch`) — **final at once**;
2. the Linear issue key, lowercased, plus the prompt slug: `clo-146-overhaul-landing` (`internal/linear/issueurl.go:24`
   parses the key from `runs.linear_issue_url`; no Linear API call);
3. the prompt slug (`slugify`, `internal/gitengine/slug.go:21`), as today.

The session id is appended (`-<short id>`, `slug.go:46`) **only when that name is taken**.

**The agent names it.** A new coordination method `run.branch.name` (`cloudfield-internal branch <name>`, MCP tool
`aether_branch`) takes the part after the prefix. One line in the role card (`internal/coordhooks/guide.go:287`) tells
the agent: "after reading your first prompt, name your branch with `cloudfield-internal branch <short-name>`". That
card already reaches every agent and mode: Enhanced via ACP `systemPrompt.append` (`internal/acphost/session.go:513`),
Standard via `--append-system-prompt` / Codex `developer_instructions` / OpenCode and Copilot instruction files
(`internal/harness/harness.go:549,586,614,659,702,734`, merged in `internal/scheduler/coauthors.go:42`), and Background
through the same card with `RoleBackground` (`guide.go:25`). The call answers with the final name, or the reason it
was refused.

**Fallback when the agent does not call it**, applied by the server at the end of the session's first turn:
Linear key + title slug (`clo-146-overhaul-cloudfield-landing-page`), else the title slug (title from
`internal/scheduler/runmeta_title.go:32`), else the provisional name stays. A spare session (`internal/gitengine/spare.go:193`
`NameRunBranch`) uses the same chain at its claim.

**The rename itself** reuses the spare claim's proven steps (`spare.go:193-262`, `internal/scheduler/spare_claim.go:153-212`):
stop the diff watch; under the session's snapshot lock record the pending name in `runMeta` first (crash recovery,
as `Claim`); one `update-ref --stdin` transaction in the workspace repository: `create refs/heads/<new> <tip>`,
`delete refs/heads/<old> <tip>`, and the same for the ownership marker (section 4); `git branch -m` plus
`cloudfield.branch` in the checkout (server disk, or `Runtime.Exec` in the VM as at `spare_claim.go:208`); write
`runMeta.Branch` and `runs.branch`; restart the watch; publish `git.branch.renamed {from, to}`.

## 2. Where renaming stops, and why

Inside Cloudfield a rename is safe at any point: the repository ref moves at its exact tip in one transaction, commits
and the published tip go with it, and every Cloudfield reader re-reads the name (section 3). The risk is copies **outside**
the server that keep the old name. So the name becomes **final** — no further rename by anyone — at the first of:

| Event | Why it ends renaming | How the server knows |
|---|---|---|
| the agent named it once, or a person gave it at launch | a name someone chose is not changed behind them | `runs.branch_source` |
| the end of the first turn (fallback applied) | the ticket's "after the first prompt"; bounds the window | turn end in the scheduler |
| the branch was pushed to any remote | GitHub / a PR would keep the old name; `git push` would no longer match | checkout holds `refs/remotes/*/<branch>` or `branch.<branch>.remote` (read on server disk or via the guest helper) |
| a pull request is recorded for the session | the PR's head ref is the old name | `run_pull_requests` row (`internal/store/insights.go:235`) |
| a subsession was started from it | the child stores the parent's name as its base (`internal/children/agent.go:170`) | `run_children` row |
| a member pulled it (`cfd pull`, Pull branch) | their local branch has the old name | the pull handler (`internal/sshd/handlers.go:1210`) sets final |
| the session ended | no live checkout to rename | run status |

Commits and publication to the workspace repository do **not** end it. The rule is the same in every permission mode;
an Isolated session cannot reach GitHub at all (`docs/security.md:427`), so for it the push and PR rows never fire.

## 3. Every reader of the name, and how it follows

Readers that re-read the store or `runMeta` each time need no change; the rename updates both.

- **Copies a rename must update:** `runs.branch` (`internal/store/runs.go:464` `UpdateRun` writes it from a snapshot,
  so the rename must not race a stale `UpdateRun`: it uses a targeted `SetRunBranch` like `SetRunTitle` at `runs.go:648`,
  and `UpdateRun` stops writing `branch`); `runMeta.Branch` (`checkout.go:45`); the watch registry `runInfo.branch`
  (`internal/gitengine/diffwatch.go:261`, read by `watchedBranchTips` `transport.go:350` and `publishBranch`
  `engine.go:709`); the watch's ref directory (`diffwatch.go:186`); git config `cloudfield.branch` (`checkout.go:239`,
  guest `internal/guest/helper/git_linux.go:333`); the per-run store's staging ref `refs/heads/<Branch>`
  (`spare.go:30`, `vm_objects.go:275`); extra repositories' rows `run_repos.branch` (`internal/store/run_repos.go:32`).
- **Re-read live, no change:** publish (`checkout.go:785`, `vm_watch.go:618`, `publish_bound.go`); reopen/resume
  (`reopen.go:232`, `scheduler/sandbox_start.go:412`); subsession fetch (`children/agent.go:430`); `cfd pull`
  (`sshd/handlers.go:1210`, `cmd/aether/pull.go:84`); memory brief (`internal/memory/brief.go:121`, from
  `store/memory.go:928`); conversation brief for restart (`scheduler/conversation_brief.go:55`); finished-session mail
  (`coord/mailbox.go:1365`); connector and MCP reads (`internal/ops/read.go:445,727,772`); CLI (`cmd/aether/runs.go:76,134,316`);
  wire view (`internal/protocol/wire.go:369`, `:214`).
- **Read the checkout, no change:** status / changes / diff / commit / push target (`internal/runrepo/git.go:46`,
  `internal/protocol/runrepo.go:461`, `internal/sshd/runrepo.go:230`). Changes and diff use the base, not the name.
- **PR discovery:** by push target then by PR number (`internal/runrepo/github.go:159`, `internal/watch/pr_source.go:504`);
  never by the session name. A PR ends renaming (section 2).
- **Stale by design, documented:** `run_publish_refusals.branch` (`store/publish_refusals.go:22`) keeps the name at
  refusal time; members' `cfd daemon` mirrors keep an old remote-tracking ref until `git fetch --prune`.
- **Must change:** `internal/syncd/git.go:20` fetches only the `aether/run-*`/`cloudfield/run-*` globs; it fetches the
  named branch from each `git.branch`/`git.branch.renamed` event and the session list instead (globs stay for old names).
- **Dashboard** (`web/src`): run details `components/shell/run-details.tsx:161`, branches + copy `routes/run/branches.tsx:44`,
  list `components/run-list.tsx:197`, palette, git flow, Changes `routes/diff/repo-changes.tsx:100`, files
  `routes/files/index.tsx:75`, export, Pull branch `lib/commands.ts:621`, events `components/event-words.tsx:350`.
  All read `run.branch`; the run record refreshes on the new event. New: a launch field and the prefix setting.

## 4. Validation and authorization

The name part (after the prefix): lowercase `[a-z0-9]` words joined by `-`, optional `/` between words, 1–48 characters,
then `git check-ref-format` on the full ref (`checkout.go:127`). Uppercase is folded, not refused. Refused, with the
reason in the answer: the workspace's base branch, its mirrored base (`aether.mirror.base`), `main`, `master`, `HEAD`,
anything under `refs/`, and **any name a ref already holds** — another session's branch, a member's branch, or a
directory/file conflict (`x` vs `x/y`). Taken is decided by the create-only ref write itself, so two sessions racing for
one name cannot both win; the loser gets `-<short id>` (agent call) or the next fallback.

**Ownership marker.** The update hook today protects session branches by prefix (`engine.go:417-440`: client pushes may
create or fast-forward `refs/heads/{aether,cloudfield}/run-*`, never rewrite; `receive.denyDeletes` blocks deletes,
`transport.go:154`). With free names a prefix no longer identifies them, so each session branch gets a hidden marker
`refs/aether/owned/heads/<branch>` written in the same ref transaction that creates, renames or claims the branch.
`refs/aether/*` is already refused to client pushes and hidden from fetches (`engine.go:425`, `transfer.hideRefs`).
The hook treats a ref as a session branch when its marker exists **or** it matches the two old globs.

**Rule, before:** a session writes no ref in the workspace repository; the server moves only `refs/heads/<its recorded
branch>` to its checkout's HEAD; members' pushes may create and fast-forward session branches, never rewrite or delete them.
**After:** the same, plus, at the session's own request and only while its name is not final, the server moves the
session's own branch to a name no ref holds, in one create-only-plus-delete-at-its-tip transaction; it never moves,
overwrites or deletes any other ref, and the prefix setting only changes the text of new names, not which refs are protected.

## 5. The prefix setting

`workspaces.branch_prefix` (new column; NULL means the default `cloudfield/`). Edited by a workspace admin through
`workspace.settings` (`internal/sshd/settings.go:20`, `permissions.WorkspaceAdmin`), `cfd workspace settings
--branch-prefix` (`cmd/aether/workspace_settings.go:19`) and the workspace settings dialog
(`web/src/routes/admin-dialogs/workspace-settings-dialog.tsx`). Valid: empty, or 1–32 characters ending in `/` or `-`
that pass `check-ref-format`. **Empty** means top-level names (`clo-147-branch-names`); safe, because protection and
collisions never depend on the prefix. Read when a name is made: sessions already named keep theirs; a running session
not yet final takes the new prefix when it names or falls back. A prefix that cannot exist (a branch `cloudfield`
blocks `cloudfield/`) is refused when set and falls back to `aether/` for old repositories as today (`checkout.go:297`).

## 6. Pull requests, in order

1. **refactor(gitengine): name session branches by an ownership marker, not a prefix** — marker in every
   create/claim transaction, hook checks marker-or-glob, syncd fetches named branches. No visible change.
2. **feat(server): let a session name its branch** — `run.branch.name`, rename transaction + crash recovery,
   `branch_source`/final rules, `SetRunBranch`, `git.branch.renamed`, role-card line, `cloudfield-internal branch`,
   MCP tool, first-turn fallback (Linear, title), no id unless taken. Migration: `runs.branch_source`.
3. **feat: give the branch name at launch** — dashboard launch field, `cfd session --branch`, connector `branch`.
4. **feat: set the session branch prefix per workspace** — column, `workspace.settings`, CLI flag, dialog, docs.

Docs in each: `docs/README.md`, `docs/teams.md:391`, `docs/enhanced-sessions.md:359`, `docs/quickstart.md:392`,
`docs/install.md:2370`, `docs/coordination.md:1432`, `docs/local-gateway.md:3601`. Proof on a private instance last
(PR 4 carries the screenshots; PR 2 a terminal transcript).

**Overlap with #2606** (draft, sandbox lifecycle): it touches `internal/gitengine/checkout.go` (only `commitAll`, ~`:371`),
`repos.go`, `publish_bound.go`, `scheduler/spare.go`, `scheduler/launch.go`, `cmd/aether/runs.go` and adds migration
**v160**. My PRs touch `checkout.go` near `:256-320`, `spare.go`, `engine.go`; no hunk collision seen, but the
migration number collides: mine takes the next free number when it is built, re-checked right before merging.

## Open points, with my recommendation

1. **Session id in the name:** drop it; append `-<short id>` only when the name is taken. Agree with the proposal.
2. **Prefix scope:** per workspace (branches live in the team's repository). The ticket says "in Settings"; workspace
   settings live in the workspace's settings dialog, not the personal Settings page — I would put it there, with a row
   on Settings → Server pointing to it only if the owner wants it on that page.
3. **Empty prefix:** allow it (section 5).
4. **Who may rename later:** only the agent, once, inside the window. A person's rename from the dashboard is not in
   this ticket; I would leave it out.
