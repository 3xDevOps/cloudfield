# Security read of design.md (sign in an agent from inside the app)

Reviewer: fresh context, read-only. Repository /workspace at d53ebc636. Nothing was run
against a server or an account; every claim cites the code. "Unknown" means the code
does not answer it and I did not run it.

## Verdicts, most important first

| # | Item | Verdict |
| --- | --- | --- |
| 1 | S4 replace in place | CHANGE: same kind and same account, swap by renaming entries inside the existing directory under one lock shared with remove, never write row fields |
| 5 | S6 tables | CHANGE: the assistant gate must cover the terminal stream too, where `fromAssistant` is never set today; add `agent.login.list` and the replace param to the tests |
| 4 | S5 default login in the environment terminal | CHANGE (small): run it in a fresh tab as `<cmd>; exit`, as the CLI's deviceLogin does, not typed into `main`; paste field only for flows that ask for a pasted OAuth code |
| 3 | S3 cancel | OK with two rules: reuse the EndLoginSignIns path for one id; return what could not be removed instead of "nothing left" |
| 7 | S8 leak test | CHANGE: widen the sinks (list below) |
| 6 | S7 audit | CHANGE (small): the audit row has no agent/name/kind columns; target = login id, plus the async swap needs its own record |
| 2 | S1 `sign_in` in list | OK |
| 8 | A3 dashboard keeps the pasted value | OK, with one rule: the code never enters a zustand store |
| 9 | Other | residuals listed, one CHANGE on S4's id handling |

---

## 1. S4, replace in place

### Who can trigger it
`agent.login.add` reaches `agentLoginCaller` (checkMember on the caller,
`internal/sshd/agent_logins.go:66-78`) and `mayLaunch` (Launch permission,
`:417-428`). Rows are always the caller's own (`Store.ListAgentLogins(ctx, member, ...)`),
and `addedLogin` refuses `default` and anything not in that list (`:81-91`). So a
`replace` id resolved through `addedLogin(logins, p.Replace)` can name only the
caller's own added login. There is no member parameter, so an admin cannot replace
another member's login. Connectors are refused at dispatch (`control.go:322`,
`connector_scope.go:111-123`). The assistant cannot reach it (item 5). It is the
owner, on a device or the dashboard. OK, on condition that `replace` is resolved through
`addedLogin` and not looked up by id alone.

### What happens to sessions running on the login
Sessions mount the login with two subpath volume mounts of the login directory:
`credentials.json` and `anthropic/` (`scheduler/agent_logins_launch.go:110-114`). The
volume is a Docker `local` volume that bind-mounts the directory, named by the
directory's path (`runtime/docker.go:413-437`). A subscription login's credentials
mount is read-write, a Console login's `anthropic/` is read-write, and the other is
read-only. Which is which is chosen from the kind read at mount time (`:80`, `:112-113`).

How the swap is written decides what running sessions see:

- **Swap the whole directory (rename temp dir over `<id>/`)**: the local driver
  keeps one mount of the volume while any container uses it. A new session that starts
  while an old one still runs on the login reuses the stale mount of the old directory.
  `checkSubpathMounts` compares the container's inode with the host path's current one
  (`runtime/docker_subpath.go:19-46`), so the launch fails with
  `runtime: ... is inode X, not credentials.json in ... (inode Y)` until every older
  session on the login ends. It fails safe, but "Sign in again" breaks new
  launches. I have not run this; it follows from the volume naming. Not acceptable.
- **Write new content in place (truncate and write the same inode)**: every running
  session, the owner's and teammates', switches to the new tokens at once. A running
  session that refreshes the old account's token writes it back into the same inode,
  because Claude Code rewrites the mounted file in place (security.md:380-381). The
  login then silently holds account A again while `identity.json` says B.
  Not acceptable.
- **Rename each entry inside the existing directory** (`credentials.json`,
  `anthropic/`, `identity.json` from the temp dir into `<id>/`): the volume's bind of
  `<id>/` is unchanged. A new container resolves the subpath to the new inodes, which
  passes the inode check. A running or kept container keeps the old inodes, and their
  refreshes go to the orphaned file. This is the only one of the three that is safe. I
  have not run it, so it needs an integration test (see the rule).

### Billing and confidentiality
A replace that may change the account silently moves every future session on the login,
including teammates' sessions through a share, to another account or organisation:

- `Shared` is decided once, at add: `Shared: !identity.PerUse()`
  (`scheduler/agent_logins.go:464-469`, docs/teams.md:729-732). Example: a subscription
  login left on for shares is replaced by a Console sign-in, a per-use kind, and its
  switches are kept. Teammates' sessions then spend the owner's money without the opt-in
  the per-use rule requires.
- Kind change: the mount modes of a session admitted between the swap steps come from
  the old kind (`agent_logins_launch.go:80-82,112-113`). A Console-to-subscription swap
  leaves the new credentials read-only, so refreshes fail. Launches check
  `shape.Kind == recorded.Kind` (`:61-67`, `:335-337`), so a launch between the renames
  of `credentials.json` and `identity.json` is refused with "no longer holds the ...
  sign-in it was added with; its owner removes it and adds it again", which is also
  wrong advice after this feature.
- Organisation change: a teammate who launched on the owner's account `work` (org X)
  sends their repository to org Y on the next launch, with nothing to tell them.

**Rule to adopt**

1. The new sign-in must be of the same kind as the recorded identity
   (`Logins.Identity`). If it is not, refuse: `this sign-in is a <kind> login and <name>
   was added as a <old kind> login; add it as a new login`. Same kind implies the same
   `PerUse()` (`memberhome/logins.go:70`), so the per-use-unshared rule cannot be
   bypassed.
2. When the recorded identity has an email and an organisation, require
   `identity.SameAccount(recorded)` (`logins.go:74-76`). If it fails, refuse: `this
   sign-in is <email> in <org>, not the account <name> holds; add it as a new login`.
   When the recorded identity lacks either field (logins added before identity was
   recorded), accept, and turn **Use for shares** off with `RevokeLogin` exactly as
   `agent.login.share off` does (`sshd/agent_logins.go:454-460`). Show the new email
   and organisation in the result so the owner turns it back on knowingly. Unknown:
   whether a Console sign-in records `oauthAccount` (`logins.go:478-480` reads it from
   `.claude.json`). If it does not, every Console replace takes this branch.
3. The same-account check guards against mistakes, not against an attacker:
   `identity.json` comes from files the sign-in container wrote (privacy.md table), and
   a binary planted in `~/.local/bin` can forge it (security.md:563-566). Say so in
   security.md.
4. The sign-in keeps its own fresh `lgn-` id for the directory, container name, creation
   key, transcript key and volume. `replaces` is a separate field read only at the swap.
   A sign-in record whose `id` were the replaced id would make `endLoginSignIn` on cancel
   or failure run `RemoveLoginVolume` and `Logins.Remove` on the live login
   (`agent_logins.go:344-351`). Test: cancel and failure of a replace leave the old
   directory byte-identical.
5. The swap renames the three entries into the existing directory (above). It writes no
   row field: name, place, Automatic and Shared stay what the row holds *at swap time*,
   so a rename or toggle made during the sign-in is kept. The only exception is rule 2's
   Shared off.
6. One lock orders the swap with `agent.login.remove`, and with launches building mounts.
   Today remove runs under sshd's `authorizationMu` (`sshd/agent_logins.go:217`), and
   settle runs in a scheduler goroutine under `loginLocks` (`agent_logins.go:425-427`),
   which remove does not take. Race: the replace sign-in finishes, the swap checks that
   the row exists, then remove deletes the directory and the row (LoginInUse is empty,
   since the sign-in container mounts the temp directory, not the login's). The swap then
   recreates `<id>/` or renames into nothing. Under the shared lock the swap re-reads the
   row and the directory. When either is gone it fails with `login <name> was removed
   while you signed in; nothing was added`, and the temp directory is removed.
7. Integration test with real Docker: session A runs on the login; replace; session B
   launches and passes the inode check on the new file; A is still running and still has
   its old inode.

### Races
- Replace while a session starts: covered by rules 1, 5 and 6. With the same kind, mount
  modes do not change.
- Replace vs remove: rule 6.
- Replace vs rename, order, automatic, share: rule 5 (no row writes).
- Two devices: `BeginLoginSignIn` allows one sign-in per member
  (`agent_logins.go:115-119`), so a second add or replace is refused. Both devices
  reattach to the same PTY (`:160-162`), which is one person. The `replace` call must
  join the localgw not-replayed list beside `agent.login.add`
  (`localgw/backend.go:498-503`), and so must `agent.login.cancel`.
- Kept and reopened containers keep the old inodes, which may be signed out. That is
  not a security issue, but "Sign in again" will not fix a reopened session. Say so.

## 2. S1, `sign_in` in `agent.login.list`
Who can call `agent.login.list` today:
- Member over SSH (CLI, `cloudfield gui` through localgw, edge SSH splice) and the
  server-hosted dashboard (`servergw.go:92` `Local(member)`): yes, the member's own.
- Connector (MCP, remote MCP over the edge, `connector/connector.go:286`), Slack
  (`server/svc_slack.go:39`) and a connector's waiting launch (`launch_wait.go:532`):
  all `ConnectorLocal`. The method is not in `connectorMethodScopes`, so dispatch refuses
  it (`control.go:322`, `connector_scope.go:117-121`).
- Assistant: not in the tool tier map (`assistant/tools/tools.go:43-110`), so no tool
  can send it. There is no server gate (`local.go:65-67` only marks the call).
- Session and subsession: the coordination socket's closed switch answers `method not
  found` (`coord/socket.go:584-593`). No other route reaches `dispatch`, which is called
  only from `control.go:286` and `local.go:71`.

`sign_in` carries the caller's own running sign-in, found with `signInOf`, which treats
another member's as unknown (`agent_logins.go:138-144`). Its `login_id` is not a
capability: the terminal admits it only for the same authenticated member
(`sshd/terminal.go:233-240` passes the connection's member to `StartLoginSignIn`, which
calls `signInOf`). No new exposure. Build it with `signInOf`, not by scanning
`loginSignIns`.

## 3. S3, `agent.login.cancel`
Authorization: resolve with `signInOf(member, id)`, which already returns the same
`no sign-in of a login <id>` for another member's id and for an unknown one. Check the
agent as `LoginSignInResult` does (`:509-511`).

Leaves nothing:
- Never opened: nothing exists yet. The directory is made in `startSignInContainer`
  (`:212`), and only the reservation and timer exist (`:120-132`). Cancel must set
  `started` so a later attach is refused (`:158-165`), stop the timer and call
  `endLoginSignIn`. This is exactly the `!started` branch of `EndLoginSignIns`
  (`:398-405`). Reuse it for one id.
- Opening (inside `startSignInContainer`): set `cancelled` and remove by creation key,
  as `EndLoginSignIns` does (`:400,406`). `signInGoes` is checked after the directory,
  after the plan and after `Start` (`:220,243,265`), and a cancel after the last check
  removes the container under `ExecTTY` or the running session. Both paths reach
  `cleanUpSignIn`, then `endLoginSignIn`, which removes the container, reservation,
  transcript, volume and directory (`:290-313,344-351`).
- Running: removing the container ends the exec, so `endingAttachment` runs
  `finishLoginSignIn` (`:176,317-329`).
- What can stay: if container removal fails after its retries, `created` is cleared and
  the directory and transcript stay until the next start (`:302-307`). If the transcript
  cannot be removed, it stays with only a log warning (`:309-311`). If the volume or
  directory cannot be removed, they stay with a warning (`:349-351`). Rule: cancel waits
  on `sign.done`, bounded, and returns that error verbatim. It never says "nothing left"
  when something was.
- Unknown: whether `claude auth login` exits on Ctrl-C. S3 makes that moot for Cancel.

## 4. S5, default login in the member's environment terminal
What is written: ptyhost records output events only (`"o"`, `ptyhost/transcript.go:387,415`).
Input is not recorded. But in the PTY, whatever the foreground program echoes is
output. The tab's transcript is `<data>/transcripts/terminal-<member>-<tab>.cast` (plus
`.screen`, archives) (`ptyhost.go:889-892`), and no code removes it
(`scheduler/terminal.go` has no transcript removal; `RemoveSessionTranscript` is called
only for sign-in and assistant keys).

Echo, unknown: whether `claude auth login`'s paste prompt echoes the pasted code (it is
a TUI in raw mode, so it depends on its own input widget). `codex login --device-auth`
prints its one-time code as output by design, and the user enters it in the browser, so
the code is in the transcript. This is already accepted for the assistant's sign-in
(privacy.md:491-495).

Who reads that transcript: only the member. `serveTerminal` keys the tab by the
authenticated member (`sshd/terminal.go:219`). `terminal.history` takes a run id
resolved through the store (`terminal.go:24,33-38`, `guard.go:22-37`), so it cannot name
`terminal-<member>-main`. `<data>/transcripts` is mounted into no container (only
`server/server.go:403` and `disk/disk.go:84` name it). Teammates with a share: no.
Admins: only through the data directory and backups, the same as the logins themselves.

Harm from a one-time OAuth code: none after redemption. A Claude code is bound to the
CLI's PKCE verifier, and a device code is spent and expires. Accept the transcript as
the CLI has it.

The real path is the shell, not the transcript. The design types the command into the
member's terminal (like `typeInTerminal`, which uses tab `main`,
`cmd/aether/agent.go:418-445`), and A3's paste field types code plus `\r`
(`sign-in.tsx:182-191`). If the sign-in has already exited or not yet started reading,
the pasted line goes to the login shell. The shell runs it and saves it in
`~/.bash_history` in the member's home, which every Default session of the member mounts.
A one-time code there is harmless. But A7 gives a Sign in button to every agent with a
`login_command`, including `opencode auth login`, `pi`, `omp` and `agy`. Some of those
offer API-key entry, and a member who pastes a long-lived key into the field would leave
it in shell history. Unknown which of them mask or echo the key.

Rule:
- Run the default-login command in a fresh tab as `<login_command>; exit`, as the CLI's
  `deviceLogin` does (`cmd/aether/agent_login.go:119,176-178`), so no shell outlives the
  command to read a late paste, and the dashboard can see it end.
- Show the paste field only where the flow asks for a pasted OAuth code (today
  `claude`, which is the current behaviour at `sign-in.tsx:226`). Never label it for
  keys.

Residual, as today: a session of the member can plant `~/.bashrc` or `~/.local/bin/<agent>`
in the home that the environment terminal uses (security.md:555-566). The default login's
file is in that home anyway, so the in-app flow adds no reach.

## 5. S6, every surface that reaches a method or a terminal

| Surface | Reaches | `agent.login.add/result/cancel` today | `/ws/terminal?agent_login=` today | Test must assert |
| --- | --- | --- | --- | --- |
| SSH control and terminal subsystem (CLI; localgw `cloudfield gui`; edge relay, an SSH splice, `edge/relay/relay.go:1-5`) | `dispatch` (`control.go:286`), `serveTerminal` | allowed: the member | allowed: the member | allowed (positive control) |
| servergw dashboard (`servergw.go:92`, `Local(member)`) and `/api/v1/{method}` with no allow-list (`webgate/api.go:50-53`) on both gateways | same, in-process | allowed | allowed | allowed; the JSON content type stops cross-site posts (`api.go` comment), and `websocket.Accept(..., nil)` is same-origin by default (`webgate/socket.go:64`) |
| Connector: MCP (`connector/connector.go:286`), remote MCP via the edge's MCP-only HTTP (`relay/http.go:118-131`), Slack (`svc_slack.go:39`), waiting launch of a connector (`launch_wait.go:532`) | `ConnectorLocal` | refused: unlisted method (`connector_scope.go:117-121`) | refused: `Local.open` refuses every stream (`local.go:168-170`) | each of `agent.login.list/add/result/cancel` (and add with `replace`) refused `CodeDenied` for a ConnectorLocal holding all three scopes; `ConnectorLocal.Terminal{AgentLogin}` refused |
| Assistant (`server/server.go:584`, `AssistantLocal`) | `Call` only through the tier map (`tools.go:43-110,317,336`) | not reachable by its tools; **no server gate** | **its Local can open a terminal stream, and the server could not tell**: `assistantCallKey` is set only in `Call` (`local.go:65-67`), never in `open`, so a `fromAssistant` check in `serveTerminal` would always pass | handler-level refusal for the assistant on the three methods; `AssistantLocal.Terminal{AgentLogin}` refused, which needs `Local.open` to carry the marker or refuse assistant streams |
| Session coordination socket (agent and subsessions), incl. `dev.terminal.*`, `dev.browser.*`, `child.*`, memory | closed switch (`coord/socket.go:584-593`); dev methods run in the session's own container (`:615-649`) | `method not found` | no route: no terminal subsystem on the socket | `agent.login.*` answer `method not found` (extend `coord/socket_test.go:111-126`) |
| Environment terminal container | gets the CLI binary, no run socket (`scheduler/coordination.go:283-304`, test `terminal_test.go:65-88`) | only as any process, without a device key | no | none needed |

Can a session reach the member's environment terminal? Through the server, no: the
socket has no terminal method, `dev.terminal.*` targets the session's own container,
and the environment and sign-in streams are opened only by `serveTerminal` for the
authenticated member. Through the shared home, yes, but only by planting files
(item 4 residual), not by driving the terminal.

Wording: `memberOnly` (`sshd/assistant.go:246-251`) says "only you can change the
assistant's approval rules". Reusing it here shows a wrong error, so it needs a login
message.

## 6. S7, audit
Written by `auditCall` at dispatch (`audit.go:119-213`) and `recordAudit` (`:222-233`).
Read by `audit.list` (`:242-326`): the member's own entries, workspace admins' entries in
their workspaces, and all entries for server admins (`:265-295`). Login entries have no
workspace, so only the member and server admins see them. CLI: `cmd/aether/audit.go`.

Fields: `store.AuditEntry` holds At, Member, Via, ConnectorID, Client, Method,
WorkspaceID, Target (clipped to 128), Code and Security (`:207-208`). There are no agent,
name or kind columns, and `auditCall` never stores params. The proposal carries no
secret. Name: 1-32 `[a-z0-9-]`, and already "reaches everyone who sees a session on it"
(privacy.md:672-674), so it is not sensitive. Kind tells server admins whether the member
pays per use, which is minor.

Rule:
- Target = login id.
- `agent.login.*` params use `login_id`, which the `ids` struct does not read
  (`:146-155`). Add it, or Target is empty.
- The add and replace outcome happens after the call returns (settle and swap), so it
  needs its own `recordAudit` call, like `RecordConnectorEvent` (`:217-220`), with
  Security true.
- Name and kind only if a store column is added. Never email, organisation, output or
  input.

## 7. S8, where a pasted code could land
Sinks the test must search after a finished sign-in and after a cancelled one, with a
fake `claude` that echoes the sentinel (the worst case):
- `<data>/transcripts/login-signin-<member>-<id>.cast`, `.cast.next`, `.screen`
  (checkpoint), `.retention`, `.retention.next`, and archives `*.~N.cast` and `*.*.cast`.
  These are the exact set `RemoveSessionTranscript` deletes (`ptyhost.go:570-577`).
  Also check that `h.snapshots` and `h.sessions` drop the key (`:579-586`), by a
  snapshot or attach that answers not found.
- `<data>/logins/<member>/claude/<id>/`, including `.claude.json` scratch, `backups/`
  and `identity.json`. For a replace, both the temp id and the replaced id.
- The member's home. The sign-in container mounts it (`agent_logins.go:146-151`,
  `plan.Home`), so whatever Claude Code writes under `~/.claude` (debug logs, history)
  lands there. Unknown what `claude auth login` writes, so search it.
- The store files, including any write-ahead log, and the audit rows.
- The server log at debug level. Gateway, ptyhost and sshd log no params or frames
  today (the only `slog.Debug` calls are edge and tailnet auth, `sshd/edge.go:273`,
  `whois.go:158`).
- Every RPC error and terminal ack (`TerminalResponse.Error`) and the websocket close
  reasons. Those are fixed strings today (`webgate/terminal.go:33-34,83-84`,
  `attach.go:74,94`), and `sign.err` is kept 10 minutes (`agent_logins.go:375`).
- The `cloudfield gui` log, when the test runs through localgw.
- In the e2e test: the browser's localStorage, sessionStorage and IndexedDB
  (`aether-terminal-history`, `routes/terminal/history-cache.ts:90`).
- Expected to hold it, so the test does not assert absence there: the environment
  terminal tab transcript for S5.

## 8. A3, dashboard retention of the pasted value
- The code is `useState` in `SignInTerminal`, cleared after send (`sign-in.tsx:61,187`),
  with `autoComplete="off"` (`:230`).
- zustand persistence is an allow-list (`store/index.ts:105-146,276`). Nothing of a
  sign-in is in it, and `useLoginSignIn` is a plain in-memory store
  (`store/login-sign-in.ts:14`).
- The launch draft (`components/launch/draft.ts:53-58`) will hold the chosen login,
  which is not a secret.
- The snapshot cache keeps server info, runs, workspaces and members only
  (`lib/snapshot-cache.ts:9-20`).
- No client error reporting exists.
- The copy button copies the link (PKCE challenge and state, not a secret) and the codex
  device code, by design.
- Raw output stays in a ref in memory (`sign-in.tsx:58,104`).
- The vendor allow-list is exact host or subdomain on https (`lib/sign-in-prompt.ts:16-22`).

Rule: the new `SignInDialog` store holds `{agent, mode, login}` only. The pasted code
stays component state, and the store is not added to `persistedUi`.

## 9. Other attacker paths
- A compromised session of the same member can sign out the login: it can write the
  credentials, and `claude auth logout` revokes the token (security.md:463-468). That
  makes the app show **Sign in again** on every surface. The owner's click runs
  `claude` from the home the session planted (security.md:563-566), which captures the
  new tokens and can forge the identity, which defeats rule 1.2. This is documented and
  not new to the design, but the design makes the nudge prominent. Keep the sign-in a
  deliberate click (A6 does), and keep the known risk in security.md next to the new
  button.
- A malicious teammate with a share cannot call any `agent.login.*` method on the
  owner's logins (every method is the caller's own rows). With S4 as proposed, they
  would be moved silently to a new account or organisation, or onto per-use billing.
  Fixed by rules 1 and 2.
- Connector: refused at dispatch and for streams. Tests per item 5.
- Host links (`d53ebc636`) do not enter `dispatch`, which has only the two callers
  above. I did not review hostlink further.
