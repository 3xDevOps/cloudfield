# Git names: migration design

Group: git. Code read at `204dfacdd` (main). Older behaviour read with
`git show <tag>:<path>` at `v0.8.7-beta.14`, `v0.8.7`, `v0.9.0` and
`v0.10.0`. Experiments ran in scratch repositories under `/tmp/nuh/git/`
with git 2.43.0; nothing touched a server.

Proposed new names, used below: remote `cloudfield`, SSH user `cloudfield`,
logical edge host `<server id>.edge.cloudfield.invalid`, committer
`Cloudfield <cloudfield@localhost>`, fallback author
`<member-id>@cloudfield.local`, subject prefix `cloudfield: `, signing key
title `cloudfield <member-id>`, checkout keys `cloudfield.base`,
`cloudfield.branch`, `cloudfield.workspace`.

## Summary

| Name | Class | Advice | Risk | PRs | Step |
| --- | --- | --- | --- | --- | --- |
| Client remote `aether` (with `refs/remotes/aether/*`, `remote.aether.pushurl`, the gateway's `"remote"`, the daemon default) | a | rename | medium | 3 | 2 |
| SSH user `aether@` in remote URLs and `config.json` | a | rename | low | 0 (in the remote PRs) | 2 |
| `<server id>.edge.aether.invalid` and `core.sshCommand` naming the `aether` file | a | rename | medium | 0 (in the remote PRs) | 2 |
| Committer `Cloudfield <aether@localhost>` | a | rename | low | 1 | 1 |
| Fallback `<member-id>@aether.local` | a | rename | low | 2 | 2 |
| Subject prefix `aether: ` | a | rename | low | 1 | 1 |
| Signing key title, key comment, `~/.ssh/aether_signing.pub` | a | rename | low | 1 | 1 |
| Hook and sshd stderr prefix `aether:` | a | rename | low | 1 | 1 |
| Checkout keys `aether.base`, `aether.branch`, `aether.workspace` | a | rename | low | 1 | 1 |
| Branches `aether/run-*` | a | leave | none | 0 | never |
| `refs/aether/*` in snapshot stores | b | leave | none | 0 | never |
| `refs/aether/*` in workspace repositories, `transfer.hideRefs` | b | leave | none | 0 | never |
| `aether.mirror.*` keys | b | leave | none | 0 | never |
| `aether-prepared` | b | leave | none | 0 | never |
| `aether-evidence-prune` | b | leave | none | 0 | never |
| Temp names around git | b | leave | none | 0 | never |
| Mirror deploy key comment | b | leave | none | 0 | never |
| `/run/aether/co-authors` | see group sessions | | | | |
| `<data-dir>/repos`, `checkouts` | see group server-host | | | | |
| CLI and dashboard copy naming the `aether` command | leftover-text (12 lines) | fix copy | none | 0 | 1 |

Counts: class a 10 (9 rename, 1 leave), class b 7, class c 0, leftover-text
1 family (12 lines), handed to other groups 2.

No name here is class c. The collectors guessed c for the edge host
(git.json) and for the SSH user (client-user.json). Both can change: the
server ignores the user, and only our CLI reads the host. Both are stored
in clones, which makes them migrations, not fixed identities.

## Facts every migration below relies on

- **The server never sees the client's remote name.** The name lives in
  the clone's `.git/config`. The sshd reads only the git command and the
  workspace id (`internal/sshd/session.go:147-170`).
- **The server ignores the SSH user on a direct link.** A known key
  authenticates by its member (`internal/sshd/server.go:418`). The user is
  read only when it has the `invite:` form (`internal/sshd/invite.go:36-47`)
  and on a fresh server, where `bootstrapKeyMember` logs it
  (`server.go:454-475`). The same is true at `v0.8.7-beta.14`, `v0.9.0`
  and `v0.10.0` (`git grep 'User()' <tag> -- internal/sshd`). Through the
  edge the client sends the account user
  (`edgeproto.AccountUser`, `internal/cli/edge.go:125`), not `aether`.
- **What `git remote rename aether cloudfield` moves** (run in
  `/tmp/nuh/git/rename-exp.sh` and `rename-exp2.sh`, git 2.43.0):
  `remote.<name>.url`, every `pushurl`, `tagOpt`, `mirror`,
  `skipDefaultUpdate`, the default fetch refspec, other fetch refspecs whose
  destination is under `refs/remotes/aether/`, `branch.*.remote`,
  `branch.*.pushRemote`, `remote.pushDefault`, every
  `refs/remotes/aether/*` ref including the `HEAD` symref, and their
  reflogs. A linked worktree is no obstacle.
- **What it leaves:** `alias.*` values such as `push aether`,
  `core.sshCommand`, a fetch refspec that writes outside
  `refs/remotes/aether/` (git warns "Not updating non-default fetch
  refspec"), anything in global config, and everything outside
  `.git/config`: shell aliases, scripts, CI jobs, IDE settings. Whether an
  IDE keeps a per-project remote choice by name was not checked.
- **It fails** with exit 3, "remote cloudfield already exists", when that
  name is taken. It succeeds and silently overwrites when only stale
  `refs/remotes/cloudfield/*` refs exist.
- **What an older CLI does on a renamed clone.** The behaviour is the same
  at `v0.8.7-beta.14` through `v0.10.0` and on main, because every call
  site hard-codes `"aether"`:
  - `push` and the dashboard's push and compare refuse: "`<repo>` has no
    aether remote yet; add it first with the Add remote button or `aether
    link --repo`" (`internal/localops/push.go:197-199`).
  - `pull` still works. It fetches by URL into `refs/remotes/aether/<branch>`
    (`pull.go:248-249`) and makes the local branch with `--no-track`, because
    `remoteExists(repo, "aether")` is false (`pull.go:84`). That puts the
    old namespace back beside the new one.
  - `link --repo` runs `git remote add aether <url>` (`link.go:179`). That
    succeeds and leaves two remotes with the same URL (experiment).
  - A config that names its clone only in the old `repo` field, with no
    `repos` entry, loses the clone. `LinkedRepos` finds its workspace
    through the `aether` remote (`link.go:90-103`). With no such remote,
    the clone is dropped, and the next config write by `KeepLegacyRepo`
    forgets it.
- **The sync daemon restarts on its own** within 30 seconds after its binary
  is replaced (`internal/syncd/syncd.go:180-234`, `updatePoll`). A daemon
  unit written by any release omits `--remote` and `--user` when they equal
  `aether` (`internal/localops/daemon.go:46-51`). `daemon.install` from the
  dashboard always uses those defaults (`daemon.go:86`). An installed unit
  therefore follows whatever default the binary it runs has.
- **The gateway may run old code.** `cloudfield gui` started from a
  terminal keeps running its old code after `cloudfield update` until it is
  restarted (`cmd/aether/gui.go:95-150`). The desktop app's sidecar is
  restarted by the app (`gui.go:107`).
- **CLI downgrades.** The CLI downgrades only when a person names
  `--version` (`internal/selfupdate/channel.go:128-163`). A second, older
  CLI can share the clone in other ways: a gateway process still running
  from before the update, or another install that reaches the same
  checkout.

## 1. The client remote `aether` and the names it carries

Members: the remote's name, `remote.aether.url`, `remote.aether.fetch`,
`remote.aether.pushurl` (only a person sets it; `push.go:130-163` and
`cmd/aether/workspace_import.go:134-140` read it), and `branch.<b>.remote =
aether` (git writes it on `push -u`, `push.go:83`, and on
`branch --track`, `pull.go:94`). Also:

- `refs/remotes/aether/*`, its shorthand `aether/<branch>`, and the
  `ref` field of a pull (`pull.go:40,228,248`; `compare.go:80-85,166,199`).
- The literal `"remote":"aether"` in the gateway's `link.repo` and
  `repo.push` answers (`internal/localgw/local.go:497,645`).
- The daemon's `--remote` default (`cmd/aether/daemon.go:59`,
  `internal/syncd/syncd.go:142-143`) and its line `aether daemon: syncing
  ... (remote "aether")` (`daemon.go:109`).
- Printed lines: `git remote aether -> <url>` (`cmd/aether/link.go:283`,
  `cmd/aether/edge.go:88`), "the aether remote in ..."
  (`localgw/local.go:723`), "the clone's aether remote was not updated"
  (`localgw/edge.go:460`, `cmd/aether/edge.go:85`), and
  `remote.aether.pushurl` in the import refusal
  (`workspace_import.go:140`).
- Dashboard copy: `web/src/routes/diff/review-commands.tsx:55-56`,
  `web/src/routes/onboarding/repo-step.tsx:157,317`,
  `web/src/components/workspace-create.tsx:112`,
  `web/src/components/workspace-repository.tsx:60`. `repo-step.tsx:174`
  already uses the answer's `remote`.
- Docs that tell a person to type it: `docs/quickstart.md:558,581`,
  `docs/networking.md:65,207`, `docs/edge.md:448-450`,
  `docs/install.md:1511-1515`, `docs/teams.md:325`, `docs/testing.md:977`,
  `docs/local-gateway.md:2324,2330,2334,2565,2590,2626,2634`,
  `docs/dashboard-frontend.md:8654`.

A person meets it in `git remote -v`, `git branch -r` and `git branch -vv`.
It is in every link and import output, in the dashboard's copyable
commands, and in the docs (observed:
`evidence/installed/client-git-remote-v.txt`,
`client-for-each-ref-after-pull.txt`).

Item 24 of the rename plan kept the remote, because "a second remote name
would split every linked clone". The design below does not add a second
remote. It renames the one remote in place, and every reader accepts
either name first.

### Migration

1. **Accept both (pull request 1, release step 1).**
   - One resolver in `internal/localops`, `ServerRemote(repo, cfg)`,
     replaces every hard-coded `"aether"` listed above. From the remotes
     named `cloudfield` and `aether`, it returns the one whose push URL
     names this link's git host (`cfg.GitHost()`). When both do, it returns
     `cloudfield`. When neither exists, it returns "".
   - A `cloudfield` remote that points elsewhere is not ours: a
     contributor's clone of this project may name its upstream
     `cloudfield`. Such a remote is ignored.
   - `pull` and `compare` fetch into `refs/remotes/<resolved>/`. With no
     remote, `pull` keeps using `aether`.
   - The gateway answers the resolved name in `"remote"`, and the
     dashboard copy uses that field.
   - The daemon's `--remote` and `--user` defaults become empty. An empty
     `--remote` resolves when the daemon starts. An explicit `--remote
     aether` or `--remote cloudfield` that names a missing remote falls back
     to the other name and logs that once. `InstallDaemonUnit` omits
     `--remote` when it is `aether` or `cloudfield`.
   - `checkRemoteWorkspace` (`local.go:713-726`) and `MovedGitURL`
     (`internal/cli/config.go:176-185`) compare URLs without the user part
     (section 2). `ServerIDFromEdgeHost` accepts both domains, and
     `aetherEdgeSSH` accepts both file names (section 3).
   - This release still **writes** `aether`.
2. **Switch (pull request 2, release step 2).** Ships only after pull
   request 1 is in a stable release.
   - `GitRemote` adds `cloudfield` to a clone that has neither remote.
   - The CLI and gateway rename an existing remote in a clone they are
     about to change anyway: `link --repo`, `edge link` (`MoveRemote`),
     `workspace import`, the dashboard's Add remote, `pull`, push, and
     compare/fast-forward. That choice is
     [owner decision 1](#owner-decisions). The rename pass runs these steps
     in order; each is safe to repeat:
     1. If the clone is named only in `config.json`'s old `repo` field, run
        `KeepLegacyRepo` and save, so an older CLI still finds it in
        `repos`.
     2. If a sync daemon unit is installed and its binary is not this
        binary, skip the rename and print why. That daemon would otherwise
        fetch a missing remote.
     3. If both names exist: when their URLs match, use `cloudfield` and
        print `git -C <repo> remote remove aether`. When they differ,
        refuse, naming both URLs. Nothing is deleted.
     4. Run `git -C <repo> remote rename aether cloudfield`.
     5. Run `git -C <repo> remote set-url cloudfield <url with the new user
        and host>` (sections 2 and 3).
     6. Rewrite `core.sshCommand` only when it is a value an earlier binary
        wrote (`gitSSHCommand`, `link.go:227-256`).
     7. Print one block: what moved, what git left (the output of `git -C
        <repo> config --get-regexp '^alias\.' 'aether'`, if any), and the
        undo command.
3. **When the old name stops being written:** at pull request 2.
   **When it stops being read:** never. Clones nobody touches keep
   `aether`, and reading both costs one `git remote` call that the code
   already makes.

### A server with live sessions

Nothing happens on the server. The remote is client-side only, and the
server's git transport takes any remote name. A session started before the
update is unaffected. Its branches are fetched under
`refs/remotes/<name>/<branch>`, whichever name the clone has. Other members
are unaffected until their own CLI touches their own clone.

### Downgrade and rollback

- **Server rollback** (the update trial or `--allow-downgrade`): no effect.
- **CLI downgrade** to `v0.10.0` or older on a renamed clone. Push and
  compare refuse with the `has no aether remote yet` sentence. The daemon
  logs `git fetch: fatal: 'aether' does not appear to be a git repository`
  each cycle. `pull` still works and recreates `refs/remotes/aether/`.
  Running the old `aether link --repo` adds a second remote, which the new
  CLI handles in step 3 above. The fix by hand is one line: `git -C <repo>
  remote rename cloudfield aether`. On an edge-linked clone, also run
  section 3's command.
- **A CLI release between pull requests 1 and 2** reads both names and
  keeps working on a renamed clone.

### Half finished

Our pass is ordered so a repeat finishes it. If it stops after step 4, the
URL still has the old user and host. The next touch runs step 5. Both
readers accept both until then.

Inside `git remote rename` itself, git rewrites config and renames refs.
Whether a power cut can leave the config moved and some refs not moved was
not tested. Such a state is harmless: the stale `refs/remotes/aether/*`
sit unused, and the next fetch fills `refs/remotes/cloudfield/*`. A person
can check with `git -C <repo> config --get-regexp
'^(remote\.|branch\..*\.(remote|pushremote))'` and `git -C <repo>
for-each-ref refs/remotes`. They can then drop the stale refs with `git -C
<repo> for-each-ref --format='delete %(refname)' refs/remotes/aether/ | git
-C <repo> update-ref --stdin`.

### By hand

- Nothing for a person who uses only Cloudfield's commands.
- A person whose alias, script or CI job types `aether` changes it to
  `cloudfield`, or renames the remote back with `git -C <repo> remote
  rename cloudfield aether`. The renamed-back clone keeps working, because
  the resolver finds the remote by URL. It is not renamed again, because
  pull request 2 records in `config.json` that the pass ran once for that
  clone (owner decision 1).

### Hard-coded setups

- **Breaks:** shell and git aliases (`git push aether`, `alias.pa=push
  aether`), scripts and CI that fetch `aether` or read
  `refs/remotes/aether/*`, a fetch refspec of a person's own outside
  `refs/remotes/aether/`, IDE remote choices kept by name (not verified),
  and daemon units a person wrote with `--remote aether` (covered by the
  fallback in step 1).
- **Covered by git:** branch upstreams and push remotes, `pushurl` entries
  (verified).
- **No alias exists.** Git has no remote alias, and a second remote with
  the same URL doubles every fetch, as item 24 said.

### Tests

- Unit tests to update: `internal/localops/link_test.go`, `push_test.go`,
  `pull_test.go`, `compare_test.go`, `daemon_unit_test.go`;
  `internal/syncd/syncd_test.go` and `integration_test.go` (real git);
  `internal/localgw/local_test.go`, `repo_test.go`;
  `cmd/aether/link_test.go`, `links_test.go`, `link_edge_test.go`.
- New cases:
  - A clone linked by the old code, touched by the new: rename,
    upstreams, `pushurl`, alias reported.
  - Both remotes present, same URL and different URLs.
  - A `cloudfield` remote pointing elsewhere.
  - A legacy `repo`-only config.
  - A daemon unit with no `--remote` on a renamed clone.
- New cross-version test (pull request 3). There is no client upgrade test
  today: `AETHER_UPGRADE_FROM` names a server binary only
  (`internal/server/upgrade_release_integration_test.go:24`). Add a
  variable beside it that names a published CLI binary. Link a clone with
  it, touch the clone with this build, then run the published CLI again.
  Assert its exact refusal, that its `pull` works, and that `git remote
  rename cloudfield aether` restores it.
- Dashboard: the end-to-end specs that run the onboarding push
  (`web/e2e/onboarding-configuration.spec.ts`,
  `onboarding-second-member.spec.ts`) assert the printed remote.
- The server restart suite (`AETHER_RESTART_FULL=1`) needs nothing new; the
  server is not involved.

### Cost, risk, timing

- **Cost:** 3 pull requests. (1) `feat(localops)`: accept a checkout remote
  named `cloudfield` or `aether`. (2) `feat(localops)`: name the checkout
  remote `cloudfield` and rename the old one on next use, with the
  dashboard copy and the docs. (3) `test(localops)`: run a published CLI
  against a clone this build renamed.
- **Risk: medium.** It changes state in a person's repository and breaks
  their own aliases, loudly.
- **Moves with:** section 2 (user) and section 3 (edge host), in the same
  two pull requests. The client group's change of the `aether` command
  copy in the same lines is separate.
- **Release step:** 2. Pull request 1 must be in a stable release before
  pull request 2, so the CLI most likely to meet a renamed clone is at
  least pull request 1.
- **Release note:** "The git remote Cloudfield adds to your clone is now
  named `cloudfield`; an existing `aether` remote is renamed the next time
  Cloudfield pulls or pushes in that clone, and git aliases that name
  `aether` need the new name."

## 2. SSH user `aether@` in remote URLs

Members:

- The URL user in `ssh://aether@<host>/<ws>.git`, built by `cli.GitURL`
  with the empty-user default (`internal/cli/channel.go:334-338`).
- `"user":"aether"` saved in `config.json` at link
  (`internal/cli/link.go:149`, default `config.go:187-192`).
- The daemon's `--user` (`cmd/aether/daemon.go:57`,
  `internal/syncd/syncd.go:139-140`).
- The user of the one host-key read through the edge
  (`internal/cli/edge.go:252`).
- `"user":"aether"` in the gateway's answers
  (`docs/local-gateway.md:2318,2324`).

A person meets it in `git remote -v` and in the `link` output. Through the
edge the user on the wire is the account, so `edge.go:252` is never shown.

### Migration

1. **Accept both (with section 1, pull request 1).**
   - `checkRemoteWorkspace` (`localgw/local.go:722`) compares the clone's
     URL with `GitURL(cfg.User, ...)` byte for byte today. It becomes a
     comparison of host, port and path that ignores the user.
   - `MovedGitURL` (`config.go:180`) matches the old URL by a prefix that
     includes `prev.User`. It accepts either user.
2. **Switch (pull request 2).**
   - `Link` saves `User: "cloudfield"`, and the `GitURL`, `user()`,
     `syncd` and `edge.go:252` defaults become `cloudfield`.
   - The rename pass in section 1 rewrites the URL user of a renamed clone.
     It sets `user` to `cloudfield` for the link in `config.json` in the
     same pass and rewrites every clone of that link (`LinkedRepos`). A
     CLI before pull request 1 compares its config's user with the URL
     byte for byte, so the two must change together.
   - The server needs no change at any version (facts above).
3. **Old name:** not written after pull request 2. Still read wherever a
   comparison happens, for good.
4. **Live server:** nothing.
5. **Downgrade:** a CLI before pull request 1 on a clone whose URL user
   differs from its config's `user` refuses push with "the aether remote in
   <repo> points at <url>, not workspace <name>". The pass keeps the two
   equal, so this happens only when a person edits one of them. Fix:
   `cloudfield link --repo <repo>` from any version.
6. **Half finished:** `config.json` changed, URL not yet. The new CLI
   ignores the user and finishes on the next touch.
7. **Hard-coded setups:** a hand-written `~/.ssh/config` block with `User
   aether` keeps working; the server ignores the user.
8. **Tests:** `internal/localgw/local_test.go` for the comparison;
   `internal/cli` tests for `MovedGitURL` with mixed users. The section 1
   cross-version test asserts that an old CLI pushes after the pass.
9. **Cost:** none of its own; it is in section 1's pull requests 1 and 2.
   **Risk: low.**
10. **Release step:** 2, with section 1.
11. **Release note:** "Remote URLs Cloudfield writes now read
    `ssh://cloudfield@...`; old `ssh://aether@...` URLs keep working."

## 3. `<server id>.edge.aether.invalid` and `core.sshCommand`

Members:

- `edgeDomain = "edge.aether.invalid"` (`internal/cli/edge.go:22`, used at
  `:32,:35-37`), the host in an edge-linked clone's URL
  (`config.go:165-170`).
- `core.sshCommand = <quoted path to the aether file> edge-ssh`, written
  by `gitSSHCommand` (`internal/localops/link.go:227-256`). The path comes
  from `selfPath`, which prefers the PATH entry named `aether`
  (`internal/cli/edgessh.go:95-104`).
- `aetherEdgeSSH`, which recognises only `aether` or `aether.exe` as a
  value an earlier binary wrote (`link.go:260-270`).

A person meets both in `git remote -v`, in `git config core.sshCommand`,
and in `docs/edge.md:448-451`. That doc says the command is
`cloudfield edge-ssh`; the code writes the binary's path.

Readers:

- The host is read by `ServerIDFromEdgeHost` in `GitSSHEnv`
  (`edgessh.go:119-132`) and in `edge-ssh` (`cmd/aether/edgessh.go:50-56`).
  Both are client code only. `.invalid` never resolves, so no DNS and no
  server is involved.
- The host-key pin uses the server id, not the host label (`edge.go:125`).
  Nothing is written to `known_hosts` (`edge.go:40-44`).

### Migration

1. **Accept both (pull request 1).** `ServerIDFromEdgeHost` accepts
   `edge.cloudfield.invalid` and `edge.aether.invalid`. `aetherEdgeSSH`
   also accepts a value naming `cloudfield` or `cloudfield.exe`.
2. **Switch (pull request 2).**
   - `edgeDomain` becomes `edge.cloudfield.invalid` for new URLs.
   - `selfPath` prefers a PATH entry named `cloudfield` when it is the same
     file as the running binary, and falls back to `aether`.
   - On Windows, `cloudfield` is `cloudfield.cmd`, which is not the same
     file, so the value keeps naming `aether.exe` there (rename plan,
     "Binaries on a server or client").
   - The rename pass (section 1, step 5) rewrites the host.
3. **Old name:** never stops being read. Clones that nobody touches keep
   the old host, and the CLI must route them.
4. **Live server:** nothing.
5. **Downgrade:** this is the sharp edge of the section.
   - A CLI before pull request 1 does not recognise
     `*.edge.cloudfield.invalid`. Its `edge-ssh` hands the URL to the system
     ssh, and git prints `ssh: Could not resolve hostname <server
     id>.edge.cloudfield.invalid`.
   - The same happens to a person's own git if `core.sshCommand` is unset.
   - Fix by hand: `git -C <repo> remote set-url aether ssh://aether@<server
     id>.edge.aether.invalid/<workspace id>.git` after renaming the remote
     back. Alternatively, run the old CLI's `aether link --repo <repo>`,
     which adds an `aether` remote with the old host.
   - A `core.sshCommand` naming the `cloudfield` link still works under an
     old CLI, because it is a link to the same file. The old CLI treats it
     as the person's own value and prints that it left it unchanged.
6. **Half finished:** the host is rewritten in the same `set-url` as the
   user. Before that runs, both hosts are read.
7. **Hard-coded setups:** `~/.ssh/config` blocks or scripts matching
   `*.edge.aether.invalid` (not verified to exist; the docs never suggest
   one) stop matching renamed clones.
8. **Tests:** `cmd/aether/link_edge_test.go`,
   `internal/localops/edge_test.go`, `internal/syncd/edge_test.go`, with
   both domains and both file names. The section 1 cross-version test
   covers an edge-linked clone.
9. **Cost:** none of its own (pull requests 1 and 2 of section 1).
   **Risk: medium**, because a downgrade below pull request 1 cannot reach
   an edge-linked clone the pass rewrote until a person runs the line
   above.
10. **Release step:** 2.
11. **Release note:** "Edge-linked clones now use the host
    `<server id>.edge.cloudfield.invalid` and the `cloudfield` command in
    `core.sshCommand`; the old host keeps working."

## 4. Committer `Cloudfield <aether@localhost>`

Writers, all five sites:

- `internal/gitengine/checkout.go:379`: `CommitAll`, used for
  end-of-session, stop and recovery commits.
- `internal/gitengine/files.go:775,778,780`: a dashboard file save. It is
  also the author when the run has no owner.
- `internal/gitengine/vm_commit.go:91,97`: VM sessions.
- `internal/gitengine/evidence.go:547,549`: evidence commits, which stay
  under hidden `refs/aether/evidence/`.

No reader exists in product code. `git grep aether@localhost` outside
tests finds only these writers.

A person meets it in `git log --format='%cn <%ce>'` and on GitHub's commit
page of any published session branch.

### Migration

1. **The change.** One constant replaces the five sites with
   `cloudfield@localhost` ([owner decision 4](#owner-decisions)). There is
   no reader, so nothing has to accept both.
2. **Old commits.** Commits already made keep `aether@localhost` forever.
   History is immutable, and rewriting a published branch would change
   every hash a pull request points at.
3. **Live server.** After the update, every new server-made commit carries
   the new address. That includes the end-of-session commit of a session
   started before the update, so one branch can show both addresses. The
   agent's own commits are not affected: the agent commits as the member
   (section 5).
4. **Rollback.** A rollback writes `aether@localhost` again from that
   moment. Commits made during the trial keep the new address. No state
   depends on it.
5. **Half finished:** not possible; a commit carries one address.
6. **By hand:** nothing.
7. **Hard-coded setups:** a `.mailmap`, a GitHub ruleset or a bot rule
   matching `aether@localhost` must add the new address. No alias exists in
   git.
8. **GitHub verification.** Whether GitHub shows these commits as
   Verified depends on the committer email being verified on the signer's
   account (`docs/teams.md:586-588`). Neither address can be verified by
   anyone, so the status does not change. This was not checked on GitHub.
9. **Tests:** update `internal/server/github_integration_test.go:442` and
   `internal/gitengine/integration_test.go:275`. In
   `TestIntegrationUpgradeFromReleaseMidTurn`, assert that the session
   started on the release ends with a commit by `cloudfield@localhost`.
   The restart acceptance suite (`AETHER_RESTART_FULL=1`), which includes
   a rollback, needs no new assertion.
10. **Cost:** 1 pull request, `fix(gitengine)`: commit as `Cloudfield
    <cloudfield@localhost>`. **Risk: low.**
11. **Release step:** 1. **Release note:** "Commits Cloudfield makes now
    use the committer address `cloudfield@localhost`; earlier commits keep
    `aether@localhost`."

## 5. Fallback author `<member-id>@aether.local`

Members:

- `fallbackGitEmailDomain` (`internal/domain/domain.go:763-775`) and the
  `Co-authored-by` trailers built from it (`domain.go:788`,
  `internal/scheduler/coauthors.go:149-169`).
- Written into a session container's `GIT_AUTHOR_EMAIL` and
  `GIT_COMMITTER_EMAIL` at launch (`internal/scheduler/scheduler.go:1270-1273`).
- Persisted per run as `gitAuthorEmail` (`internal/scheduler/launch.go:551`,
  `state.go:525,643`, `recovery.go:2147`).
- Written to `~/.gitconfig` in the member home by
  `memberhome.ConfigureGit` (`internal/memberhome/signing.go:153-154`).

A person meets it:

- In `cloudfield member git` ("git email  `<id>@aether.local`
  (fallback)", `cmd/aether/membergit_test.go:25`).
- In `git log` of agent commits by a member with no email set.
- In `docs/quickstart.md:200` and `docs/teams.md:586`.

Hazard found in the code. A running session keeps its launch address. The
container env is fixed at creation, and the sidecar carries the address
across restarts. `coAuthorTrailers` skips a member only when the trailer
address equals one the commit is already credited to (`coauthors.go:149-169`,
`:375-382`). After a plain switch, the owner of a pre-update session would
be credited a second time, as `<id>@cloudfield.local`, on that session's
commits. A rollback to a release without the fix does the same in reverse
for sessions launched during the trial.

### Migration

1. **Accept both (pull request 1, step 1).** `coAuthorTrailers` treats
   `<id>@aether.local` and `<id>@cloudfield.local` as the same address when
   it dedupes. Nothing else changes.
2. **Switch (pull request 2, step 2).** Ships after pull request 1 is in a
   stable release, so the update trial's rollback target already has the
   equivalence.
   - The constant becomes `@cloudfield.local`.
   - `~/.gitconfig` in homes is rewritten only where it is written today:
     `github connect` and the signing migration. Homes are shared with
     containers made by older servers, but those containers take the
     address from their env, not from `~/.gitconfig`.
3. **Old commits.** They keep `@aether.local`. A member with no email will
   show two addresses in `git shortlog -sne`. Neither matches a GitHub
   account (`docs/teams.md:586`), so attribution on GitHub does not change.
   A repository that cares adds a `.mailmap` line: `<id>@cloudfield.local
   <id>@aether.local`.
4. **Live server.** Sessions started before the update keep `@aether.local`
   for the agent's commits until relaunched. Server-made commits use the
   owner's identity at commit time, so they take the new address. The
   equivalence in step 1 stops the double credit.
5. **Rollback.** A rollback to pull request 1 or later keeps the
   equivalence. A rollback to an older release is not reachable from the
   switch, because step 2 waits for step 1 in a stable release.
6. **Half finished:** not possible; the address is derived on read.
7. **By hand:** set an email (`cloudfield member git --email ...`).
   Otherwise nothing.
8. **Hard-coded setups:** a `.mailmap` or a repository rule that matches
   `@aether.local`. No alias exists.
9. **Tests:** `cmd/aether/membergit_test.go`, `internal/domain` tests, and
   `internal/scheduler` co-author tests with a run whose `gitAuthorEmail`
   is the old address. In `TestIntegrationUpgradeFromReleaseMidTurn`, assert
   no duplicate trailer for an owner without an email.
10. **Cost:** 2 pull requests. (1) `fix(scheduler)`: count both fallback
    domains as one co-author. (2) `feat(domain)`: give members with no git
    email `<id>@cloudfield.local`. **Risk: low.**
11. **Release step:** 2. **Release note:** "Members with no git email now
    commit as `<id>@cloudfield.local`; earlier commits keep
    `<id>@aether.local`."
12. **Owner decision 3.**

## 6. Commit subject prefix `aether: `

Writers:

- `internal/scheduler/supervise.go:186-189` (session end),
  `internal/scheduler/evidence.go:215-218` (a stopped VM),
  `internal/scheduler/steer.go:1041-1044` (a paused run).
- The evidence commit subject `aether evidence <packet> for session <run>`
  (`internal/gitengine/evidence.go:552`). It is hidden under
  `refs/aether/evidence/` and never pushed, so it changes only to keep the
  constant single.

No product reader: no code checks the prefix. Tests that check it:

- `internal/scheduler/capture_boot_test.go:289`
- `internal/server/chaos_reboot_integration_test.go:135,275`

A person meets it in `git log --oneline` on a finished session's branch, on
GitHub, and in the squash title of a pull request opened from a one-commit
branch. It is documented in `docs/coordination.md:1605`.

### Migration

1. **The change.** All writers use `cloudfield: `
   ([owner decision 2](#owner-decisions)). `wip: ` stays.
2. **Old commits** keep `aether: `.
3. **Live server.** A session started before the update but finished after
   it gets `cloudfield: `.
4. **Rollback** writes `aether: ` again. No state depends on it.
5. **Half finished:** not possible. **By hand:** nothing.
6. **Hard-coded setups:** commit-message linters or changelog scripts that
   match `aether:`. Neither prefix is a Conventional Commits type.
7. **Tests:** the two tests above, and an assertion in
   `TestIntegrationUpgradeFromReleaseMidTurn` on the finished session's
   subject.
8. **Cost:** 1 pull request, `fix(scheduler)`: start Cloudfield's commit
   subjects with `cloudfield:`. **Risk: low.**
9. **Release step:** 1. **Release note:** "Commits Cloudfield makes when a
   session finishes now start with `cloudfield:`."

## 7. Signing key title, key comment and `~/.ssh/aether_signing.pub`

Members:

- The title passed to `gh ssh-key add ... --title "aether <member-id>"`
  (`internal/scheduler/github.go:208-211`).
- The public key comment `aether <member-id>` (`internal/signing/signing.go:300`).
  The comment also appears in `user.signingkey = key::<line>` in
  `~/.gitconfig`.
- `~/.ssh/aether_signing.pub` (`internal/memberhome/signing.go:23-24`).
- Docs: `docs/security.md:625,651,668` and
  `docs/environment-home.md:28,198`.

A person meets the title in GitHub's Settings, under SSH and GPG keys. They
meet the file in `ls ~/.ssh` in a session terminal, and the comment in
`git config user.signingkey`.

Readers:

- The `.pub` is read only by the `gh ssh-key add` that the same server
  release runs.
- A `.gitconfig` that still names `~/.ssh/aether_signing` signs through the
  `.pub` beside it (`signing.go:232-235`). After the signing migration,
  `ConfigureGit` writes `key::` literals, so only a home where that write
  failed (logged as a warning, `signing.go:239-241`) still names the path.
- Nothing matches the comment. `signingFingerprint` uses the key, not the
  comment.

### Migration

1. **New registrations** get the title `cloudfield <member-id>` and the
   comment `cloudfield <member-id>`. Keys already on GitHub keep their
   title.
   - GitHub's API for SSH signing keys offers create, list, get and
     delete. No update endpoint is known to me; check
     docs.github.com, "SSH signing keys". Renaming one means deleting and
     re-adding it.
   - What GitHub then shows for commits signed by the deleted key was not
     checked, so the server does not do it.
2. **The `.pub` file.** The server writes `~/.ssh/cloudfield_signing.pub`
   and uploads that file. It deletes `aether_signing.pub` only when the
   home's `user.signingkey` starts with `key::`. Otherwise it keeps writing
   both.
3. **Live server.** Running containers see the home change. Their
   `~/.gitconfig` holds a `key::` literal, so signing does not read the
   file.
4. **Rollback.** The old server's `github connect` writes
   `aether_signing.pub` again before it uploads, so it works. A home may
   then hold both files.
5. **Half finished:** new file written, old one not yet removed. Both
   exist; the next `Ensure` removes the old one.
6. **By hand:** optional. A person can retitle a key in GitHub settings by
   deleting and re-adding it, at their own risk to how old commits show.
7. **Hard-coded setups:** an `allowed_signers` file or audit script
   matching the comment or title.
8. **Tests:** `internal/signing` and `internal/memberhome` tests (file
   names, deletion rule), and `internal/scheduler` GitHub connect tests
   (title).
9. **Cost:** 1 pull request, `fix(signing)`: title and name commit-signing
   keys after Cloudfield. **Risk: low.**
10. **Release step:** 1. **Release note:** "Commit-signing keys Cloudfield
    registers on GitHub are now titled `cloudfield <member-id>`; keys
    already registered keep their title."

## 8. `aether:` in the update hook and in git transfer errors

Members:

- The three `echo "aether: rejected ..."` lines of the update hook
  (`internal/gitengine/engine.go:304-325`). The hook is installed in each
  workspace repository and rewritten by byte comparison whenever the
  workspace is touched (`engine.go:353-379`).
- The sshd stderr prefixes on refused git transfers
  (`internal/sshd/session.go:175,189,205,273`).
- Docs: `docs/teams.md:400,436`.

A person meets them as `remote: aether: rejected non-fast-forward push to
refs/heads/cloudfield/run-...` on a refused push, or `aether: workspace
"<id>": ...` on a refused fetch. No code parses either text
(`git grep 'aether: rejected'` finds only the writers). One test checks
the sshd text: `internal/sshd/workspace_streams_test.go:222`.

### Migration

1. **The change.** The text says `cloudfield:`. The hook file name is
   git's.
2. **Live server.** Each repository gets the new hook at its next fetch or
   push. The write is atomic (`engine.go:359-379`), so a push running
   during the update sees the old hook or the new one, never half of one.
3. **Rollback.** The old server rewrites the old text on the next touch.
   Both texts protect `aether/run-*` and `cloudfield/run-*` from `v0.8.7`
   on (release-history.json, refs record). Rolling back below `v0.8.7`
   protects fewer branches whatever this change does.
4. **Half finished:** some repositories have the new text and some the
   old. Both enforce the same rules.
5. **By hand:** nothing. **Hard-coded setups:** a script grepping push
   output for `aether: rejected`.
6. **Tests:** `internal/sshd/workspace_streams_test.go`, and
   `internal/gitengine` hook tests that compare the text.
7. **Cost:** 1 pull request, `fix(gitengine)`: start the server's git
   refusals with `cloudfield:`. **Risk: low.**
8. **Moves with:** the CLI's own `aether:` error prefix
   (`cmd/aether/main.go:27`, group client), so one push shows one prefix.
9. **Release step:** 1. **Release note:** "Git pushes and fetches the
   server refuses now say `cloudfield:` before the reason."

## 9. Checkout keys `aether.base`, `aether.branch`, `aether.workspace`

Writers:

- `internal/gitengine/checkout.go:22-26,198-206` (container sessions).
- `internal/guest/helper/git_linux.go:316-320` (VM sessions, compiled into
  the VM image).
- Documented in `docs/vm-guest.md:808` and `docs/local-gateway.md:2008`.

Readers: none. The server never reads them back (`checkout.go:17-21`), and
`git grep` finds no reader in Go, web or scripts.

A person or agent meets them with `git config --list` in a session's
`/workspace` (observed: `evidence/installed/checkout-git-config-keys.txt`,
`this-session.txt`). installed-system.json classes them a; git.json said b.
They are a: an agent listing config in a transcript shows them.

### Migration

1. **The change.** New checkouts get `cloudfield.base`, `cloudfield.branch`
   and `cloudfield.workspace` only. Existing checkouts keep theirs: the
   checkout belongs to the agent, and nothing reads the keys.
2. **Old name stops being written:** at this pull request. Writing both
   would keep `aether` in every new session, which is what the owner asked
   to end.
3. **Live server.** Sessions started before the update keep `aether.*`.
4. **VM sessions.** A VM image built before the change writes `aether.*`
   from its helper until it is rebuilt. Nothing reads them, so the mix is
   harmless.
5. **Rollback.** New checkouts get `aether.*` again.
6. **Half finished:** not possible. **By hand:** nothing.
7. **Hard-coded setups:** an agent skill or script reading `git config
   aether.base` for the diff base. Such a script gets nothing in new
   sessions. Its fix is `git config cloudfield.base`, or the run's base
   from `cloudfield` itself.
8. **Tests:** `internal/gitengine` checkout tests and
   `internal/guest/helper` tests. In `TestIntegrationUpgradeFromReleaseMidTurn`,
   assert that the old session's checkout keeps `aether.base` and a new one
   has `cloudfield.base`.
9. **Cost:** 1 pull request, `fix(gitengine)`: record a session's base in
   `cloudfield.*` git config keys. **Risk: low.**
10. **Release step:** 1. **Release note:** "New sessions record their base,
    branch and workspace in the git config keys `cloudfield.base`,
    `cloudfield.branch` and `cloudfield.workspace`."

## 10. Branches `aether/run-*`: leave

New sessions already get `cloudfield/run-`. Every reader accepts both:
`internal/gitengine/slug.go:59-66`, `engine.go:318`,
`internal/syncd/git.go:18-24`. `aether/run-` is still written in one case:
a workspace whose repository has a branch named `cloudfield`
(`internal/gitengine/checkout.go:236-270`). Git cannot hold
`refs/heads/cloudfield` beside `refs/heads/cloudfield/run-*`.

Why leave it:

- **Existing branches cannot be renamed.** They are a session's artifact,
  stored in the database (`runs.branch`), and they are the head of open
  pull requests on GitHub.
- **The fallback would need a third prefix.** Every released daemon fetches
  only the two existing prefixes (`syncd/git.go:20`). A server rolled back
  to `v0.10.0` would not protect a third prefix from force-pushes, because
  its hook matches two (`engine.go:318`). Every reader would have to learn
  a third name for a case that needs a branch literally named `cloudfield`.

Rejected alternative: a third prefix for that case, say `cloudfield-run/`.
It costs 2 pull requests (accept, then write) and a stable release between
them. Installed daemons and pulls miss those branches until they update.

Copy that names the legacy prefix stays true: `docs/README.md:27`,
`docs/teams.md:333`, `docs/quickstart.md:486`, `docs/install.md:1514`.

Owner decision 5.

## Class b and names handed on

Each line below says why the name stays and what a person would have to do
to see it.

- **`refs/aether/*` in snapshot stores**
  (`<data-dir>/checkouts/<run>.diffsnap`; `snapshot_retention.go:17-21`,
  `snapshot.go`, `patch.go`, `upstream_base.go`).
  - Why it stays: these refs are the retention roots. A server rolled back
    to a release that knows only `refs/aether/` lists nothing under a new
    name (`snapshot_retention.go:189,361`), and its `git gc` would drop the
    history.
  - To see it: run `git for-each-ref` in that directory on the server
    host.
- **`refs/aether/*` in workspace repositories and `transfer.hideRefs =
  refs/aether`** (`evidence.go:21`, `mirror.go:133,498-508`, `spare.go:15`,
  `snapshot_retention.go:170`, `engine.go:341-349`).
  - Why it stays: the refs are hidden from every client. A new namespace
    would be exposed by any older server that touches the repository, since
    it adds a hide only for the exact string `refs/aether`. Evidence and
    mirror generations are long-lived. The rejection message that names
    these refs is section 8.
  - To see it: run `git for-each-ref` in `<data-dir>/repos/<ws>.git`, as
    `docs/failure-handling.md:1905`, `docs/vm-guest.md:884` and
    `docs/enhanced-sessions.md:219` describe for admins.
- **`aether.mirror.base`, `.generation`, `.active-generation`**
  (`mirror.go:130-132`; read by the hook at `engine.go:313`).
  - Why it stays: the generation is a high-water mark that must never go
    backwards. A rollback reading only the old key would lose it.
  - To see it: run `git config --list` in a mirrored workspace's bare
    repository on the server.
- **`aether-prepared`** (`internal/gitengine/vm.go:42,226`;
  `internal/guest/helper/git_linux.go:40,294,326`).
  - Why it stays: VM images and prepared disks already built compare the
    exact HEAD text. The branch is renamed to the run branch on first boot,
    before anyone works in the VM.
  - To see it: inspect a prepared checkout disk on the host before its
    first boot.
- **`aether-evidence-prune`** (`evidence.go:23-25,265,300,389`).
  - Why it stays: it is a marker that lives about 30 seconds. A server
    rolled back across a rename would miss a pending prune.
  - To see it: list `<data-dir>/repos/<ws>.git/` right after evidence is
    removed.
- **Temp names:**
  - `.git/index.aether` (`internal/guest/helper/git_files_linux.go:161`)
  - `.aether-file-<random>` and the diff watch's `.aether-` skip
    (`files.go:666`, `diffwatch.go:318`)
  - `aether-file-index-`, `aether-file-diff-` (`files.go:750,851`)
  - `aether-patch-` (`patch.go:146`)
  - `aether-evidence-` (`evidence.go:162`)
  - `aether-signing-` (`checkout.go:406`)
  - `aether-gitconfig-` (`memberhome/signing.go:131`)
  - `.gitconfig.aether-tmp*` (`memberhome/signing.go:27`)
  - `/tmp/aether-runrepo-*` (`internal/runrepo/git.go:280,286,475,482`)

  Why they stay: each lives for one operation, and the diff watch must keep
  skipping `.aether-` leftovers of a crash anyway. To see one: `ls` the
  server's temp directory, or `git status` in a session, after a crash in
  the middle of a file save.
- **Mirror deploy key comment `aether mirror deploy key`**
  (`internal/mirror/keys.go:77`).
  - Why it stays: it sits inside the private key file only. The public key
    shown to the admin has no comment (`keys.go:75`).
  - To see it: open `<data-dir>/mirrors/<ws>/private_key.<generation>` on
    the server.
- **`/run/aether/co-authors`:** see group sessions. It is the in-container
  coordination mount that the plan keeps.
- **`<data-dir>/repos/<ws>.git`, `checkouts/<run>`, `.json`, `.diffsnap`:**
  see group server-host. Only the parent `/var/lib/aether` carries the
  name.

## Leftover text (12 lines)

These lines print the `aether` command name. Other groups' copy sweep fixes
them. Where a line also names the remote, the remote part changes in
section 1's pull request 2.

- `web/src/routes/onboarding/repo-step.tsx:317`
- `web/src/components/workspace-create.tsx:110`, `:112`
- `web/src/components/workspace-repository.tsx:77`
- `internal/domain/domain.go:612`
- `internal/localops/push.go:198`
- `cmd/aether/link.go:75`, `:76`, `:77`, `:236`
- `internal/localops/link.go:242`, `:243`

## Owner decisions

1. **Who renames an existing clone's remote.** The options:
   - **A.** The CLI or the dashboard gateway renames it the next time it
     pulls, pushes, compares or links in that clone, and prints what moved,
     what git left and the undo line.
   - **B.** It renames only on `cloudfield link --repo <path>` or the
     dashboard's Add remote, and pull and push print the rename command.
   - **C.** New links only; existing clones keep `aether`.
   - **D.** Keep `aether` everywhere, as item 24 built it.

   Pick: **A.** B and C leave `aether` in every clone whose owner never
   acts, which is most of them. A changes a person's repository without
   asking. That is defensible here because Cloudfield created that remote,
   git carries the upstreams, and a broken alias fails loudly with git's
   own words.

   An undo has to stick. A person who renames back with `git remote rename
   cloudfield aether` must not be renamed again. Pull request 2 therefore
   records, per clone in `config.json`, that the pass ran once. It never
   renames a clone that has that mark. This is the one stored field this
   design adds.
2. **Commit subject prefix.** `cloudfield: <task>` (pick), or no prefix
   (`<task>` on success, `wip: <task>` on failure). The pick keeps the
   success/failure contrast documented in `docs/coordination.md:1605`.
3. **Fallback author domain.** Rename to `<id>@cloudfield.local` (pick).
   Members with no email then show two addresses in history. The
   alternative is to keep `@aether.local`, which a person sees in
   `cloudfield member git`.
4. **Committer address.** `cloudfield@localhost` (pick), or an address at
   `cloudfield.ai`. An address at a real domain could be added to a GitHub
   account by whoever controls its mail, and every server-made commit
   would then be credited to that account.
5. **Legacy `aether/run-*`.** Leave (pick), or a third prefix for
   workspaces that have a `cloudfield` branch (2 pull requests; installed
   daemons miss those branches).

## Not known

- Whether a power cut inside `git remote rename` can leave config and refs
  out of step. The state above is safe either way.
- How IDEs (VS Code, JetBrains) keep a chosen remote, and whether they
  follow a rename.
- Whether GitHub's API can retitle an SSH signing key, and what GitHub
  shows for commits signed by a key that was deleted and re-added.
- Whether GitHub shows server-made commits as Verified today. That depends
  on the committer address and was not checked on GitHub.
- How often a member's clone has a remote named `cloudfield` for other
  reasons, such as contributors to this project. The design handles it by
  URL.

## Found on the way

- `docs/edge.md:449-450` says `cloudfield link` sets `core.sshCommand` to
  `cloudfield edge-ssh`. The code writes the quoted path of the `aether`
  file (`edgessh.go:95-104`, `link.go:251`).
- `checkRemoteWorkspace` (`localgw/local.go:722`) compares remote URLs byte
  for byte, user included. A hand-edited user in a remote URL is refused
  as "points at ..., not workspace ...". Section 2 changes this.
- An older CLI on a clone whose remote is not named `aether` drops a
  legacy `repo`-only link (`localops/link.go:90-103`). Section 1, step 1 of
  the pass guards it.
