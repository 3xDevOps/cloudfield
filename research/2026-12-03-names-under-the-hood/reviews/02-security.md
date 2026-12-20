# Review 02: security lens

Reviewer: fresh context, security engineer's lens. Plan read:
`docs/plans/2026-12-03-names-under-the-hood.md` (first page in full, then
every detail section). Code read at `main` (`204dfacdd`). Line numbers
below are the plan's unless a file is named.

## Findings

### 1. Renaming the MCP server silently drops members' deny rules, and page one only mentions allow rules

- **Severity:** blocks approval. Decision 8 needs one more sentence before
  the owner picks it. A mitigation is optional.
- **Plan lines:** 313-318 (decision 8: "Saved allow rules for
  `mcp__aether__aether_*` ask again under any rename"), 105, 2741-2742,
  2778-2780 ("the failure is a repeated approval prompt, not a break, except
  a deny rule that stops denying").
- **Scenario:** A member wants agents unable to start paid sub-sessions or
  message other sessions, so they put
  `"deny": ["mcp__aether__aether_subsession_start", "mcp__aether__aether_send"]`
  in `~/.claude/settings.json` and push it into their server home. After R2
  a new session gets ACP server name `cloudfield` and the bare tool
  `subsession_start`, so the call is `mcp__cloudfield__subsession_start` and
  the deny rule no longer matches. Two cases:
  - Terminal and headless Claude sessions run with
    `--dangerously-skip-permissions` (`internal/harness/harness.go:459,462`).
    There a deny rule is the only gate, so the tool now runs without asking.
  - An ACP session sends the call as a permission request. If the run has
    Always allow on, `autoAnswer` approves any request with no check on the
    tool name (`internal/scheduler/auto_allow.go:25-73`).

  Either way the member's restriction turns into a grant, and nothing tells
  them. opencode's `<server>_<tool>` permission keys and Codex
  `mcp.aether.*` rules lose their match the same way. Only the R2 release
  note and the detail section mention this. Page one tells the owner the
  cost is a re-asked approval.
- **Evidence:** `harness.go:459,462` (skip-permissions in the resume and
  headless argv); `auto_allow.go` answers by run, not by tool; plan line
  2742 already states "stops denying, silently".
- **Smallest change:**
  1. Decision 8, page one: "Saved deny rules on `mcp__aether__aether_*`
     stop applying, silently. With skip-permissions or Always allow, the
     tool then runs."
  2. Optional, R2 PR 4: when a new container's home settings hold a deny
     entry starting `mcp__aether__`, add the matching `mcp__cloudfield__<x>`
     deny entries (the scheduler already reads these files for hooks).
     Otherwise post a timeline note naming the rules that lapsed.

### 2. Docs naming `.cloudfield-profile-ignore` reach CLIs that ignore it, and those CLIs upload the files it lists

- **Severity:** must fix before building.
- **Plan lines:** 64, 228-230, 1311-1327. The claim at 1321-1322: "that is
  why the text waits for R3, when every stable laptop CLI reads it".
- **Scenario:** A laptop CLI does not track the newest stable. It installs
  its server's tag (`cmd/aether/update.go:86-91`, "installing %s to match
  the server"). A `config` push also refuses a server older than the CLI
  (`cmd/aether/config.go:544`). So a member of a server still on `v0.10.0`
  runs a `v0.10.0` CLI, which knows only `.aether-profile-ignore`
  (`internal/cli/profile/ignore.go:11`).

  R3's docs PR changes `docs/environment-home.md` on `main`. That member
  reads it on GitHub and writes `~/.claude/.cloudfield-profile-ignore`
  listing a notes file that holds a token. `cloudfield config push` on the
  old CLI never reads the new name and uploads the file. The secret scanner
  is the only remaining guard, and the plan's own docs show it catches only
  some patterns (`docs/environment-home.md:281-282`).

  The R3 timing protects nothing here. The emitter is documentation served
  from `main`, not the person's server. The plan says the same about the
  CLI at line 163.
- **Evidence:** `cmd/aether/update.go:86-91`; `cmd/aether/config.go:544`;
  `internal/cli/profile/ignore.go:11`; plan line 1321.
- **Smallest change:** Make the row "alias and stop". Docs keep
  `.aether-profile-ignore` as the name that works on every version and add
  "`.cloudfield-profile-ignore` is also read from R1". Drop the R3 text PR
  (2 PRs become 1). The table's Advice and Release columns change to match.

### 3. Renaming omp's managed extension file re-enables it for members who disabled `extension-module:aether`

- **Severity:** must fix before building.
- **Plan lines:** 83, 1618-1630. PR 1 says "an old-name disable counts as a
  disable of the new name".
- **Scenario:** omp honours a member's opt-out only through its own
  directory loader. The managed launch passes the directory, not the file,
  for exactly this reason: "OMP's explicit-file path bypasses
  disabledExtensions, whereas its directory loader filters
  extension-module:aether normally" (`internal/harness/native.go:77-81`).
  omp builds the module id from the file name `aether.ts`.

  R1 PR 2 writes `cloudfield.ts`, so omp loads `extension-module:cloudfield`.
  The member's `disabledExtensions: [extension-module:aether]` no longer
  matches, and the wake extension loads again in every new session.

  The plan's PR 1 would have to reproduce omp's config resolution on the
  server: user settings, `config.yml`, the project's `.omp/` files inside
  the checkout, the active profile and runtime flags. The server's existing
  reader of these files says it cannot do that reliably: "disabled by
  inspected settings; runtime overrides unverified"
  (`internal/coordcli/hook_install.go:204,282,417-418`).

  The Copilot plugin name `aether-inbox` (`native.go:97`) has the same
  question for any Copilot disable list. Whether Copilot has one is not
  known.
- **Evidence:** `internal/harness/native.go:77-86`;
  `internal/coordcli/hook_install.go:204,282,417-418`.
- **Smallest change:** Keep the managed omp file name `aether.ts` and its
  module id `extension-module:aether` as class c ("a different module id
  undoes members' opt-outs"). A person sees it only in an extension load
  error. Rename the Gemini and opencode names as planned. Drop the omp part
  of PR 1's disable emulation.

### 4. The releases section has the old Android app fetch the new-id APK as its update

- **Severity:** must fix before building.
- **Plan lines:** 1765-1766 ("The Android app (no manifest) takes
  `cloudfield-android.apk` for tags at or above R1") and 1839, against
  3148-3153 and 3200-3202 (the old app updates from `aether-android.apk`;
  "Rejected: publishing the new id under `aether-android.apk` with no
  banner; each old app's Update would install a second app").
- **Scenario:** A builder follows releases PR 2 and changes `updateTargets`
  (`android/app/src/main/kotlin/io/aether/android/UpdateTarget.kt:62`) to
  return `<tag>/cloudfield-android.apk` for tags at or above R1. That code
  is shared by both flavors, so the `io.aether.android` app's **Update**
  downloads the `ai.cloudfield.android` package.

  Android checks the signing certificate only when one package updates over
  itself. A different package gets no continuity check, and the comment at
  `UpdateTarget.kt:51-52` depends on that check. The person gets a second,
  signed-out app with no explanation. This is the outcome the Android
  section rejects.
- **Evidence:** `UpdateTarget.kt:51-62`; plan lines 1766 and 3200-3202
  contradict each other.
- **Smallest change:** Line 1766 should read: "The `ai.cloudfield.android`
  app fetches `cloudfield-android.apk`; the `io.aether.android` app keeps
  fetching `aether-android.apk` and links to the new app only from its move
  banner." Rename releases PR 2 to match.

## Checked and sound

- **Data and config moves, file modes:** `renameat2(RENAME_EXCHANGE)` and
  `mv` on one filesystem keep inode, owner and mode. The env file with API
  keys, host keys, `sign/` and `homes/` keep theirs. The old-name links sit
  in root-owned `/var/lib`, `/etc` and `/usr/local/bin`, so a non-root user
  cannot replace them.

  The client's device-key check uses `f.Stat()` on the opened file, so it
  works through a linked directory (`internal/edge/client/store.go:252-264`).
  memberhome's `Lstat` checks run inside an `os.Root` opened below the data
  directory, so they never see the top-level link.

  One note for builders: today's unit has `StateDirectoryMode=0700`
  (`internal/serversetup/unit.go:82-83`), and the new unit text at plan
  lines 662-666 must keep it. SQLite creates the database as 0644, and
  only the directory mode keeps it private.
- **The two `filepath.Rel` checks** (`internal/gitengine/files.go:311`,
  `safe_git.go:459`): comparing resolved paths is safe. A container cannot
  replace its bind-mount source with a symlink.
- **SSH host keys:** the pin is the CLI's own link verification
  (`RunSSH` -> `verified`, `internal/cli/runssh.go:93-100`).
  `TrustRunHostKey` writes only a key that check accepted, under
  `StrictHostKeyChecking yes`. Writing `cloudfield,aether` never makes ssh
  trust an unverified key. A pre-R1 CLI on the R2 layout fails loudly
  ("Host key verification failed"), as the plan says.
- **Host suffix and desktop allow-list:** the allow-list is an anchored
  regex (`desktop/main.js:520`). Adding `(?:aether|cloudfield)` keeps the
  label shape. `RunHostID` keeps its label regex.
- **SSH user and git URL:** the server never authorizes by the direct SSH
  user name. Members are found by key (`internal/sshd/server.go:395-418`),
  and relayed connections use account, join and claim user names
  (`internal/sshd/edge.go:131-160`). Accepting `cloudfield@` opens nothing.
- **`cloudfield://` scheme:** shells registered it from `v0.8.7`. The plan
  adds parsers and switches emitters only, so no new scheme registration
  ships.
- **MCP aliases and scopes:** connector scope is enforced per registered
  op (`internal/ops/ops.go:409-433`). A receiving middleware that renames
  old to new before dispatch cannot reach an op the surface did not
  register. Stripping `aether_` causes no name clash between ops and bridge
  tools (checked with `git grep` over `internal/ops`, `internal/mcpbridge`).
- **Release files and the signed manifest:** names come from the signed
  manifest, and each download is checked against its SHA-256. Channel
  pointers are signed (`internal/selfupdate/pointer.go`). Leaving
  `aether-release.json` alone is right.
- **Edge image under two paths:** `verify_promotion` binds the workflow
  identity (anchored regex, `scripts/edge-update.sh:24`), channel, tag and
  digest (`:239-248`). It does not bind the repository path. Reading
  `image:` from the root-owned Compose file (E4) therefore admits no
  unsigned image; a mirror must carry the attestations too.
- **Edge headers and signing context:**
  - `Aether-Edge-Browser`: the plan's forgeability claim is correct. The
    relay strips only `HeaderClientAddr` and `HeaderBrowser` by exact name
    (`internal/edge/relay/http.go:50`).
  - `GET /v1/edge` without `Aether-Edge-Version`: harmless. It returns
    public edge info and its key (`internal/edge/proto/api.go:293-301`).
  - Signing contexts, cookies, HMAC inputs and `aether-refusal/1` stay. No
    copy-sweep line I found is inside a signed or HMAC'd byte string. The
    edge strings in E12 are error and log text.
- **Session variables:** making the `CLOUDFIELD_` twin equal the server's
  value in `createContainer` (`internal/scheduler/environment.go:459-473`)
  keeps today's rule that a workspace variable or image `ENV` cannot stand
  in. Adding the three untwinned names closes the gap for scripts. No Go
  reader in a session uses them for authorization.
- **omp broker token `aether-session`:** a placeholder, not a secret. The
  socket is the identity (`internal/scheduler/omp_broker.go:71-73`).
  Renaming it is safe.
- **`/etc/sudoers.d/aether` to `cloudfield`:** written per container by
  `UserScript` (`internal/runtime/session.go:57-61`) through a dot-named
  temp file that sudo ignores. There is no window with a broken file. A
  saved image may carry both files with the same grant. A run without sudo
  gets `no-new-privileges` (`internal/runtime/docker.go:350`), so a leftover
  file grants nothing.
- **Committer `cloudfield@localhost` and `<id>@cloudfield.local`:** neither
  can receive mail, so neither can be verified on GitHub. The signing-key
  retitle deletes `aether_signing.pub` only once `key::` is in use.
- **Windows `cloudfield.exe` forwarding to its sibling `aether.exe`:** both
  live in a per-user folder. Anyone who can plant `aether.exe` there can
  already replace `cloudfield.exe`.

## Could not check

- **Docker Hub namespaces:** this partly answers the plan's "Not known"
  (lines 413-415, 1705). On 2026-12-03, `hub.docker.com/v2/users/cloudfield/`
  answered 200 with 0 public repositories; the owner is not known.
  `aether` is held by an unrelated publisher with public repositories since
  2015.

  So `cloudfield/member-*` and today's `aether/member-*` both point at a
  namespace someone holds. Only `LocalOnlyImage`
  (`internal/runtime/docker_image.go:19-25`) stops a pull, together with
  the schema step for older binaries. I did not trace every pull path
  beyond `docker.go:189` and `vmimage/source.go:25`.
- How systemd's `StateDirectory=` treats `/var/lib/aether` as a symlink
  (chmod and chown through it). The plan already lists this.
- Whether Copilot CLI has a disable list keyed on plugin name, and how
  ChatGPT, Claude and Codex key their own approvals.
- Whether any app already registers `cloudfield://` on Android or desktop
  outside this project.
