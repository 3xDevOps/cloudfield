# Release 1 "Reads": build design

Status: merged as #2741 on 2026-12-15 (`f7ec37897`; 161 files, 13,495 insertions), with `assistant-access` off by default there. The switch-on pull request #2783 turns it on; it is a draft and not merged. The text describes what was built, checked against `f7ec37897` and the branch of #2783. Parts, line counts and review counts are the plan, not a record. Each `file:line` citation is at `origin/main` `9d08a81a1`, where today's code was read before the build, and has moved. A line starting "Changed in the build:" marks where the build departed from the design. It extends sections A, B, P0, E.4, F and I of the overhaul plan (`02-assistant-overhaul.md`) and the close list in `appendix/06-access-parity.md` §5.

## Decided for this release

- GitHub reads run on the server, with the caller's own GitHub sign-in.
- The server log comes from an in-memory ring, redacted on write, for a super admin only.
- Release notes come from the GitHub release body, cached per tag.
- **The release PR merges with `assistant-access` off and keeps the option.** Switching on is a separate follow-up PR, #2783, that changes the default. It is a draft and is merged only on the owner's yes, after the proof. The option stays as an admin off switch; whether to remove it is decided after the last release.
- A screenshot of what a terminal or the preview browser shows now is a read. Anything that navigates, clicks or types is not, and no such action is reachable in this release.
- Config file contents and environment values wait for a later release. No new CLI commands in this release.
- Linear: only the four Linear reads that exist today are offered to the Assistant. No new Linear method or screen. Tracker work is vendor-neutral and belongs to the connections release.
- **Terminal text, CI log tails and pictures stay in Release 1**, with the residual of §1.5. The member's own session agents already send the same terminal content to the model provider the member chose. Condition: the guide says plainly what is screened and what is not (R1-c), and `assistant-access` is off by default in #2741.

## 0. Shape of the release

- **One pull request, built on one integration branch.** What the plan called PRs 1.02-1.16 are now **parts** R1-a to R1-p, plus one follow-up PR that switches the reads on. A part is an ordinary commit, or a short range of commits, on the branch.
- **Review.** Each part is reviewed when it lands: round 1 covers its commit range, round 2 covers the fixes. When every part is in, the whole release gets one more pass, followed by a security pass for the parts that touch authority. CI runs once, on the release PR. While building, each part runs its own focused tests locally (`go test -run …`).
- **Before the branch.** One separate PR lands first: *the Assistant asks before pausing or resuming a teammate's session.*
- **Release PR title** (61 characters): `feat(assistant): let the assistant read what a member can see`

### 0.1 Parts in order

| Part | Was | What a person can now do | Lines (estimate) | Review |
|---|---|---|---|---|
| R1-a | 1.02 | The guide and instructions say the Assistant runs in its own sandbox | ~60 | 1 Opus |
| R1-b | 1.03 | Local checks run a scripted Assistant that calls real tools | ~400 | 1 Opus |
| R1-c | new | The `assistant-access` option, the secret screen, the outside-read rule and the connector rules | ~650 | 2 + security |
| R1-d | 1.04 | Read a session's files, evidence packets and git status | ~280 | 2 + security |
| R1-e | 1.05 | Read a session's dev terminals and preview browser as text | ~260 | 1 Opus |
| R1-f | 1.06 | The Assistant looks at an existing capture as a picture | ~350 | 2 + security |
| R1-g | 1.07 | Read server version, disk, load, capacity, hosts, cost, audit | ~280 | 1 Opus |
| R1-h | 1.08 | Read a release's notes and the update state | ~230 | 1 Opus |
| R1-i | 1.09 | A super admin's Assistant reads the server's own log, redacted | ~320 | 2 + security |
| R1-j | 1.10a | Read a PR's size, files and checks, also for a PR no session made | ~400 | 2 + security |
| R1-k | 1.10b | Read a failing check's log, its annotations and the merge queue | ~380 | 2 + security |
| R1-l | 1.11 | See who owns and controls sessions, plus team state | ~310 | 1 Opus |
| R1-m | 1.12 | Mark a result reviewed on a card; read a long request | ~230 | 2 + security |
| R1-n | 1.13 | Read the member's own settings and accounts | ~250 | 1 Opus |
| R1-o | 1.14 | Read Linear issues | ~180 | 1 Opus |
| R1-p | 1.15 + proof | The tool-list byte test and the proof | ~450 | 1 Opus |
| follow-up | 1.16 | Not in the release PR: #2783, a draft that turns `assistant-access` on by default | ~20 | owner's yes after the proof |
| **Total** | | | **~5,050** | |

"2 + security" means a second reviewer from another model family and a security pass, as CLAUDE.md requires for authorization or credential changes. The release PR's diff is far over 400 lines, so the whole-release round always has two reviewers.

### 0.2 Release PR description layout

1. First line: the goal in one sentence.
2. `## What it looks like`: the conversation with a tool row, the card for **Mark reviewed**, and the CLI transcript of the proof. Dark mode, desktop and phone, test data only.
3. `## Parts`: one table row per part in branch order: handle, title, commit range (`abc123..def456`), lines, review verdict (round 1 and round 2 finding counts, security yes/no), focused tests run.
4. `## Proof`: the steps of §5 with their transcript and screenshots, and the measured tool list (bytes and count, on and off).
5. `## Reviews`: the CLAUDE.md table, with one row per part round, one for the whole-release round and one for the security pass. Answers go under the table.
6. `## Found on the way`: issues opened, not fixed here.
7. The AI-assistance line from AI_POLICY.md.

### 0.3 Two builders on one branch

**What can be written at the same time.**

| Builder A (sessions and pictures) | Builder B (server and GitHub) |
|---|---|
| R1-a, R1-b (first, alone) | waits |
| R1-c (first, alone; the others build on it) | waits |
| R1-d, then R1-e, then R1-f | R1-g, then R1-h, then R1-i |
| R1-l, R1-m | R1-j, then R1-k |
| R1-n | R1-o |
| R1-p (both) | |

**What keeps the two sets of parts apart.**
- Each part puts its ops in **its own new file** under `internal/ops/`, with its own slice: `files.go`/`filesOps`, `screens.go`/`screensOps`, `capture.go`/`captureOps`, `server_state.go`/`serverStateOps`, `pullrequest.go`/`pullRequestOps`, `team.go`/`teamOps`, `settings.go`/`settingsOps`, `linear.go`/`linearOps`.
- New server methods also go in new files: `internal/sshd/server_log.go`, `internal/sshd/pr_read.go`, `internal/sshd/capture_image.go`, and matching `internal/protocol/*.go` files.
- So the two builders never edit the same file body.

**The shared lines, and how each stays small.**

| Shared place | What each part adds |
|---|---|
| `internal/ops/ops.go:405` (`var Ops = slices.Concat(...)`) | R1-c rewrites it with one slice name per line. Each later part adds one line, in alphabetical order. |
| `accessTiers` map that R1-c adds in `internal/assistant/tools/access.go` | One line per method, in a block appended after the previous part's block. |
| `fields` map beside `accessTiers` (§1.5) | One line per method, listing the result fields it returns. A field whose name holds a secret word but whose value is no secret goes in `plainFields`, and a field that holds a digest in `digestFields`, each with its reason. |
| Canned replies of `TestEveryStringOfANewReadIsScreened` (§1.5) | One per new method. |
| `assistantReads` in `internal/sshd/audit.go:94-99` | One line per new read method. |
| `docs/assistant.md` "What it reads" table that R1-c adds | One row per part. |
| `coordtransport.ConfirmedMethods` and `MarkedMethods` (`internal/coordtransport/client.go`) | R1-c adds `assistant.remember` to `MarkedMethods` (P3); R1-m adds `run.review` to `ConfirmedMethods`. |
| grant `restricted` (`internal/grant/decide.go:96-100`) | Only R1-m touches it. |

Before handing in a part, the builder rebases onto the branch tip. If two parts added neighbouring lines to a map or the Concat list, git shows a conflict, and the fix is always to keep both lines.

---

## 1. What every part shares

### 1.1 One line for the separate PR

*The Assistant asks before pausing or resuming a teammate's session.* That was a separate PR, #2726, merged before the branch was cut. It is not behind the switch, because it only narrows what the Assistant does alone.

### 1.2 The off switch (built in R1-c, switched on by the follow-up PR)

**Name.** Server option `assistant-access`. It is a bool, default `false` in #2741 and `true` in #2783. Set it with the `serve` flag `--assistant-access`, or in the options file with `sudo cfd-server config set assistant-access false` followed by `sudo systemctl restart cloudfield-server`. No environment variable sets it.

**Pattern it follows.** The option `edge-reviewer`:
- declared in `serveFlags` (`cmd/aether-server/main.go:404`),
- copied into `server.Config` (`main.go:541`; field `internal/server/server.go:138-140`),
- passed to the SSH server (`server.go:658`),
- read by handlers (`internal/sshd/connector.go:408`, `internal/sshd/reviewer.go:35`).

**Where it is read.**
1. **Flag to Assistant service.** `serveFlags` reads `o.assistantAccess`. It flows to `server.Config.AssistantAccess`, then to `assistant.Config.Access` (the config is built at `internal/server/server.go:640`).
2. **Server side (this is the gate).** `toolServer` (`internal/assistant/assistant.go:562-565`) sets `tools.Server{Access: cfg.Access}`.
   - `dispatch` (`internal/assistant/tools/tools.go:238-244`) looks a method up in `tiers` first. It consults `accessTiers` only when `s.Access` is true.
   - When the switch is off, a new method gets the same `method not found … allowed methods …` error as today. `allowedMethods()` lists only what is reachable.
3. **Bridge side (this only hides tools from the list).**
   - While the option is on, `openSession` adds `CLOUDFIELD_ASSISTANT_ACCESS=1` to the bridge's environment, and `CLOUDFIELD_ASSISTANT_IMAGES=1` too for an agent whose profile says it passes pictures (R1-f). Today that list is empty: `Env: []acp.EnvVariable{}` (`assistant.go:617-619`). The server sets these for the adapter it starts; an admin does not.
   - The bridge (`internal/mcpbridge/assistant.go`) reads `CLOUDFIELD_ASSISTANT_ACCESS` with `os.Getenv`.
   - It passes the value to `ops.RegisterAssistant(srv, call, access)`.
   - A new `Op` field, `access`, is set by a builder method `.behindAccess()` beside `.offer` (`ops.go:310-313`). `RegisterAssistant` drops ops that carry it unless access is on.
   - An adapter that outlives a server restart keeps its old list. The server-side check still refuses the calls, so that is safe.
   - The bridge list is presentation only. The agent has a shell in its sandbox and can call the tool socket without the bridge, so every gate and screen in this design sits on the server side of the socket.
4. **Approved cards (A14).** `runParked` (`internal/assistant/card.go:618-638`) calls `srv.Call` directly, outside `dispatch`. R1-c makes it call `Reachable` (`internal/assistant/tools/access.go`), the lookup `dispatch` uses, with the current `Access`; a method that is no longer reachable fails the card with the `method not found` text and runs nothing. The same check runs for cards `Resume` picks up after a restart (`card.go:665-676`).

**Covered by the switch.** Every new method in `accessTiers`, called through the bridge, the raw socket or an approved card. Every existing op that R1 newly offers to the Assistant (`aether_read_request`, `aether_mark_reviewed`) is hidden from the bridge list.

**What the switch cannot hide (A13).** The R1-l names come from `member.list` and from owner, controller and launcher ids already on `run.list` rows (`internal/protocol/wire.go:18, 62, 128-130`). Both methods are in `tiers` today (`tools.go:46, 89`), so a raw socket call reads them with the switch on or off, as it does now. The switch governs only whether the tools present them. `aether_read_request` also calls `attention.request`, which is in `accessTiers`. Nothing new is reachable while the switch is off.

**Not covered by the switch.**
- The new control methods (`capture.image`, `server.log.tail`, `pr.details`, `pr.check_log`, `pr.queue`) are member methods. They are live from the part that adds them, under their own role checks. No connector reaches them: they are not in `connectorMethodScopes` (`internal/sshd/connector_scope.go:113-123`).
- They grant nothing a member lacks: `server.log.tail` is super-admin-only, and the PR reads follow the rules in R1-j.
- See open point OP-3.

**How it is switched on.** Not in the release PR. The follow-up PR #2783 changes the option's default to on and its `docs/install.md` row gives the two commands above that turn it off. It stays a draft until the owner says yes after the proof. The option, `accessTiers`, `Op.access` and the bridge variable all stay, so a server admin can turn the reads off again.
- **Docs.** R1-c adds the row to the server options table in `docs/install.md` (around `:984-1023`).

**Tests (R1-c).**
- `TestNewReadsAreNotFoundWhileAccessIsOff`, through the raw socket, not the bridge.
- `TestBridgeListsTodaysToolsWhileAccessIsOff`
- `TestAccessMethodsAreTiered`, which extends `TestOpsMethodsAreTiered` (`internal/assistant/tools/ops_test.go:19-52`) to cover both maps.
- `TestApprovedCardOfAnAccessMethodFailsWhileAccessIsOff`: a parked `run.review` card, the switch turned off, a restart; the card fails and `run.review` is never called.

### 1.3 Principles and the rules that apply them

Every part states how it meets these five principles. Each requirement below names its owning part and its test.

**P1. Never wider than the member, checked at read time.** A read gives the Assistant nothing the member could not see in the dashboard or CLI with their own role. The check runs on every call, not once per conversation, so a revoked role, a sign-out or an account switch stops the next read.
- The Assistant calls through `AssistantLocal` into the same `dispatch` as the member (`internal/sshd/local.go:34-37, 67-83`). `registerGuarded` runs `permissions.Check` with the member's live role (`internal/sshd/guard.go:92-146`).
- A read that streams or makes several outside calls re-checks authority between steps, using the method's existing `authorize` callback: R1-f (capture bytes), R1-j and R1-k (GitHub).
- GitHub reads resolve the credential on every call; no token is cached across calls (R1-j).

**P2. No secret values.** Tokens, keys, sign-in files, environment values and `.env`-like file contents never reach the Assistant. One screen (§1.5) runs at one place, the server side of the tool socket, on every string of every new read's reply, so a raw socket call gets exactly what the op gets and no field is left to a per-field choice. Where §1.5 says the screen is not reliable, the read is cut (see "Deferred") or the residual is stated in the guide.

**P3. Read text is data (A2).** No call that passes without a card may be driven by text a read brought in.
- Requirement (R1-c): from the first passed `accessTiers` read in a conversation until that conversation ends, auto-approval (`internal/assistant/confirm.go:227-248`), approval rules (`grant.RuleMethods`, `internal/grant/decide.go:92`) and grant passes (`confirm.go:252-260`) do not apply to that conversation: every confirmed call shows its card.
- The reversible tier (`run.pause`, `run.resume`, `assistant.remember`, `watch.create`, `watch.update`; `tools.go:80-81, 103, 109-110`) is raised to a card in such a conversation, as `dispatch` already raises a relay (`tools.go:265-267`). `run.pause` is in `coordtransport.ConfirmedMethods`. R1-c adds `assistant.remember` to `coordtransport.MarkedMethods`, which are confirmed only in a marked conversation, and the call outlasts the card only from a bridge with `CLOUDFIELD_ASSISTANT_ACCESS` set.
- The mark lasts for the conversation, not the turn, because the agent keeps the text in its context across turns. It is kept in memory per conversation generation. A read refused whole returns no text and does not set it.
- Changed in the build: #2741 counted every conversation that began before a server restart as marked while the option was on. The switch-on pull request #2783 stores the mark with the conversation instead, so it outlasts a restart that turns the option off and a conversation that read nothing keeps its grants, approval rules, auto-approval and connector prompts across a restart. The mark is committed to disk before the read runs, only a conversation's first read writes it, a read whose mark cannot be stored returns nothing, and a mark that cannot be read counts as set. **New conversation** starts one without it.
- The socket reports each passed `accessTiers` read to the service through a hook beside `Follow`; the agent cannot clear the mark.
- In a marked conversation, `dispatch` does not try the keyed `template.launch` replay (`replayTemplateLaunch`, `internal/assistant/tools/tools.go:410-412, 475-496`), which runs before the card and follows the run it returns: the call goes straight to its card.
- Tests: `TestOutsideReadStopsAutoApprovalForTheConversation`, `TestOutsideReadRaisesReversibleCallsToACard`, `TestReadThenRestartStaysMarked` and `TestNoReadThenRestartKeepsAutoApproval` (#2783), `TestANewConversationIsUnmarked`, `TestMarkedConversationSkipsTheLaunchReplay` (no `replay_only` call reaches the server, no launch receipt is reserved, no watch is made before the card is approved).
- The text-level defense stays as well: read text goes under `untrusted` with `untrustedRule` (rule 4 below).

**P4. No connector reach (A1, A12).**
- Directly: each new op's `Scope` is empty, and `RegisterConnector` registers only ops whose `o.Scope != ""` (`internal/ops/ops.go:411`). The server refuses any method missing from `connectorMethodScopes` to every connector call (`connector_scope.go:113-123`); no new method is added there.
- Through `assistant.ask`: a connector's prompt runs an Assistant turn whose reply goes back to the connector (`internal/sshd/assistant_ask.go:158-163, 254-255`), and `grantGate` (`internal/assistant/connector.go:290-310`) checks only reversible calls. The turn runs in the member's own conversation (`internal/assistant/assistant.go:585-586`, resume), and the reply filter withholds only saved preferences (`connector.go:190-224`). So the rule holds for three things, not only the turn's own calls. Requirements (R1-c):
  1. **The turn's calls.** An `accessTiers` call on the socket is served only while a turn runs whose origin door is the member's own (not a connector). Otherwise it is refused with `<method> is not available to connector turns` (connector origin) or `<method> needs a turn the member started` (no turn running: `member.turn()`, `assistant.go:1072-1078`, returns an empty origin), before any card is raised.
  2. **The conversation's content.** While `assistant-access` is on, a connector prompt is refused on a conversation that carries the outside-read mark of P3, with `assistant.ask: this conversation has read session content; start a new conversation in Cloudfield to ask from <connector>`. It is checked when `assistant.ask` queues the prompt and again when the queue sends it (`dispatch`, `internal/assistant/queue.go:235-259`), so a prompt queued before a read is refused too. The member's new conversation clears the mark.
  3. **The socket's lifetime.** From the moment a connector-origin prompt is sent to an adapter process until that process is stopped, every `accessTiers` call on the member's tool socket is refused, whatever the current turn's origin. `endEntry` clears the turn's origin before `endTurn` stops the adapter (`queue.go:273-296, 339-363`), and a failed stop leaves the process to the next start; the refusal holds through both.
- No connector scope covers the new reads in Release 1. `aether_read_request` and `aether_mark_reviewed` keep their existing connector scopes (`internal/ops/read.go:100`, `internal/ops/write.go:132`); the connector surface is unchanged.
- Tests: `TestNewOpsHaveNoConnectorScope` covers the nine new tools only (B2); `TestConnectorTurnCannotCallAccessReads`; `TestConnectorTurnRaisesNoMarkReviewedCard`; `TestReadWithNoTurnRunningIsRefused`; `TestConnectorPromptIsRefusedOnAMarkedConversation`; `TestConnectorPromptQueuedBeforeAReadIsRefusedWhenSent`; `TestConnectorTurnsShellCannotReadAfterTheTurnEnds` (a call between `endEntry` and `endTurn`, and one after a failed stop).

**P5. Off means off, and a read never changes state.** With `assistant-access` off, no `accessTiers` method is reachable by the bridge, the raw socket or an approved card (§1.2). A read wakes no released sandbox, starts no browser, invalidates no one's handles and reschedules nothing beyond the upkeep the dashboard's own call to the same method runs. Every read whose handler could do one of these is cut or narrowed in its part; R1-e and R1-f each carry a test on a released sandbox.
- The one upkeep a reached method runs: `dev.terminal.list` reattaches to a running terminal keeper and restores the control lease an earlier server process recorded (`internal/scheduler/dev_terminal.go:293-301`; `dev_terminal_keeper.go:202-208`), for every caller with Steer, as the session page's list does. Requirement (R1-e): the op calls `dev.terminal.list` at most once per tool call and never in a loop; test `TestScreensOpListsTerminalsOncePerCall`.

**Rules.**
1. **Read tier.** Each tool is `TierRead`. Each method is `tierRead` in `accessTiers`, and `grant.Acts` is false for it. `TestEveryActionHasAGrantCapability` (`internal/assistant/tools/grant_test.go:17-23`) enforces both. The one write is `run.review`, which R1-m puts on a card and on `restricted`.
2. **Grouped tools.** One op per area, with an `action` enum (`Op.enum`, `ops.go:322-329`). The ops layer refuses any method an op did not declare (`ops.go:424-428`).
3. **Gate order on the socket.** `dispatch` checks, in order: `tiers`/`accessTiers` with `Access`; the turn and socket refusals (P4 1 and 3); the params, decoded as the method's handler decodes them, which refuses a field that params type lacks (R1-e `format` and `contains`, R1-g `refresh`, any param of `launch.waiting.list` in R1-l) and a credential file named in them (§1.5); the outside-read mark (P3); then the call; then the screen (§1.5) on the whole reply, errors included.
4. **Untrusted text.** Text that agents, pages, GitHub or Linear users wrote goes under the result's `untrusted` key, clipped with `clip`/`maxText` (600 runes, `internal/ops/read.go:25`; `ops.go:557-565`). Each such tool's description ends with `untrustedRule` (`ops.go:567-569`).
5. **Not audited, with one exception.** Reads are not audited. Every new read method goes into `assistantReads` (`internal/sshd/audit.go:92-99`). Without that, a method missing from the connector read scopes counts as a write and is audited on every Assistant call (`audit.go:155-158`). `server.log.tail` is the exception: R1-i audits it for every caller that reaches the method, refused or not. A call the tool socket refuses before it has no entry.

### 1.4 Tool-list budget and the test

**Today.** The Assistant has 40 tools (`toolsBeforeAccess` in `internal/ops/assistant_list_test.go`). The budget sums `len(name) + len(description) + len(compact JSON of inputSchema)` per tool, the formula of `TestConnectorToolList` (`internal/ops/connector_test.go:285`).

**Release 1 adds 11 tools:**
- 9 new tools: `aether_session_files`, `aether_session_evidence`, `aether_session_screens`, `aether_view_capture`, `aether_server_state`, `aether_pull_request`, `aether_team_state`, `aether_my_settings`, `aether_linear`.
- 2 newly offered tools: `aether_read_request`, `aether_mark_reviewed`.

**Budget.** At most 51 tools, at most **29,000 bytes**, at most 2,500 bytes per tool.
- Changed in the build: the design allowed 52 tools and 27,000 bytes; the test holds 51 and 29,000, the 40 tools plus the 11 above.
- A later release raises the budget only in its own diff, with the new measurement in its description.

**Test (R1-p).** `TestAssistantToolListStaysInBudget` in a new file `internal/ops/assistant_list_test.go`:
- It registers the ops with access on and off, using an in-memory MCP session.
- With access on, it asserts the three limits and `t.Logf`s the measurement.
- With access off, it asserts exactly today's 40 names.

### 1.5 The secret screen (built in R1-c, one place for every new read)

**Choice.** One screen runs on the whole reply of every new read, instead of a screen picked per field. Picking per field missed filenames, paths, check names, titles, objectives, task text and release notes, each a field nobody listed. The only per-method choice left is which fields a method returns.

**Where.** `dispatch` passes the params of every `accessTiers` call through `secretscreen.Request` and its reply, or its error, through `secretscreen.Reply` before it leaves the socket, so the bridge, a raw socket call and an approved card get the same bytes. New package `internal/secretscreen`, shared with R1-i. `Request` decodes the params as the method's handler does, refuses a field that params type lacks, and refuses a call that names a credential file to read. `Reply` runs these steps in order:

1. **Refuse whole.** A reply holding a `-----BEGIN` line in any string or key, listed or not, answers `credential file: not read`; a line starting `-----BEGIN ` counts without its closing dashes.
2. **Files rule** (`files.tree`, `files.find`, `files.read`, `run.git.status`, the changed files of `run.evidence.get`, the file list of `pr.details` and the annotation paths of `pr.check_log`; it decides whole files). A path is a credential file when any part of it, at any depth and in any case, is on the list under "What it reads" in `docs/assistant.md`: login files, private keys and key stores, package-manager and cloud-CLI credentials, infrastructure state, shell history, dotenv files, app secrets, databases and agent sign-in files. Such entries are dropped from lists; `files.read` of one answers `credential file: not read`, and so does a read the server returns cut short (`truncated`). `.env.example` is refused with `.env.*`.
3. **Fields.** A `fields` map beside `accessTiers` lists, per method, the result fields (JSON paths) the Assistant receives; every other field is dropped. A method without an entry returns nothing and fails `TestEveryAccessMethodHasAFieldList`. No byte field is listed, except `capture.image` `data`, the picture. A field a method marks as an environment reads `[secret]` whole, names and values.
4. **Name rule.** A string, unless it is a number, `true`, `false` or `null`, reads `[secret]` when its field name, or the `name`, `key`, `variable` or `var` field beside it, has a word such as password, passwd, pwd, pass, passphrase, secret, token, key, auth, credential, cookie, session or private, or a joined form such as `apiKey`. The fields in `plainFields` are exempt, each with its reason, and the text rule still runs on them:

   | Method | Field | Why |
   |---|---|---|
   | `files.tree` | `entries[].kind`, `entries[].size` | file or dir, and a byte count, beside an entry whose name may hold a secret word |
   | `server.disk` | `sessions` | each session's run id, bytes, limit and kept flag |
   | `workspace.mirror.status` | `auth` | the mirror's mode: public, deploy-key or github |
   | `linear.status` | `url_key` | the Linear workspace's URL slug |
   | `linear.teams`, `linear.issues`, `linear.issue` | `teams[].key`, `issues[].team.key`, `team.key` | a team's short key, such as CLO |

5. **Text rule.** Every remaining string value and every object key passes it, whatever field it is in:
   - known shapes become `[secret]`: `ghp_…`, `github_pat_…`, `sk-…`, `sk_live_…`, `xoxb-…`, `glpat-…`, `npm_…`, `AKIA…`, `AIza…`, a JWT, `Bearer …`, a PEM block, a run of 48 or more base64 or hex characters, the value of an `Authorization:` header, the password in `-u user:…` or `user:…@host`, and the value of `--password …`, `<password>…</password>`, `DB_PASSWORD=…` or `X-Api-Key: …`, or of any flag, element or `NAME=` or `NAME:` whose name has one of the words above;
   - a 40-character git commit hash stays; a 64-character SHA-256 digest does not. The fields in `digestFields` keep a value of exactly 40 or 64 hex digits (in #2783):

     | Method | Field | Digest |
     |---|---|---|
     | `files.read` | `revision` | the file's SHA-256, which `files.write` takes back |
     | `run.git.status`, `pr.details`, `pr.queue` | `head` | the checkout's or pull request's head commit |
     | `server.update_status` | `latest_commit` | the commit the newest release was built from |
     | `workspace.mirror.status` | `observed_commit`, `accepted_commit` | the commits the mirror saw and moved its base to |

   - every link in a string, a whole field or inside free text keeps its host and path; its user name, password, query and fragment are dropped, a path part longer than 24 characters or holding anything but letters, `.`, `-`, `_` and `~` reads `*` (`/reset/3f9ac2…` reads `/reset/*`), and a link whose host is not a plain name or address reads `[secret]` whole. Cost: ids in paths show as `*`.

   The screen blanks too much rather than let a secret through, so terminal and log text may have whole lines or parts replaced by `[secret]` or `*`.

**What it does not catch (stated in the guide, R1-c).** A secret in an unlisted file or in a form the text rule does not know: in terminal text, console text, CI log output and tails, server-log `error` values, or anything a person or an agent wrote. Pictures are not screened. Release 1 keeps these reads (see "Decided for this release").

**Tests (R1-c).**
- `TestFilesRuleMatchesAtAnyDepth`: `build/.netrc`, `a/.git-credentials`, `x/.ssh/id_ed25519`, `y/.config/gh/hosts.yml`, `oauth_creds.json`, `certs/server.key` are credential files; `x/.ssh/id_ed25519.pub` is not.
- `TestFileWithAPEMBlockIsRefusedWhole`, `TestTruncatedReadIsRefused`.
- `TestTextRuleReplacesKnownShapes`, which also covers links.
- `TestEveryAccessMethodHasAFieldList`, `TestUnlistedFieldsAreDropped`.
- `TestEveryStringOfANewReadIsScreened`: for every method in `accessTiers`, a canned reply with a GitHub token in every string value and key of its listed fields, sent through `dispatch`; no token survives. Each part adds its methods' canned replies, so a filename, a check name, a run title, a waiting launch's task, a memory brief, an evidence objective, release notes and a Linear title are each covered by the part that reaches them.
- `TestRawSocketCallIsScreened`: `files.read` on `.env` and `run.git.status` on a checkout whose remote URL carries userinfo, through the socket with no bridge.

---

## 2. The parts

Each part below lists: its title, its goal, and its review. Then the methods it reaches, the tool, what stays unreadable, files, tests and docs. "Reg." is the method's registration line, which names the permission the handler checks.

### R1-a `docs(assistant): say the assistant runs in its own sandbox`

**Goal.** The instructions and the guide describe where the Assistant runs as it does today.

**Review.** One Opus reviewer.

**Change.**
- `internal/assistant/instructions.md:3-5, 16-17` say "from inside that member's environment container … it is where you run".
- The guide's "Where it runs" section already says it runs in a sandbox of its own (`docs/assistant.md:24-40`).
- `docs/assistant.md:341-342` ("in its own shell in your environment, then offers to save the environment"), `:705-706` and `:721` say "your environment".
- R1-a rewrites these lines to name the Assistant's own sandbox, and states that saving the environment saves the member's environment, not the sandbox.

**Methods.** None.

**Tests.** None. Docs only.

**Lines.** ~60.

### R1-b `test(assistant): drive a scripted assistant in local checks`

**Goal.** A private instance can run an Assistant whose agent is a script, so a proof exercises the bridge, the socket, cards and server handlers with no real agent or account.

**Review.** One Opus reviewer.

**Today.**
- The Assistant's agent comes only from the shipped registry: `claude` or `codex` (`internal/scheduler/assistant_host.go:26-48`; `internal/scheduler/assistant_container.go:158`).
- The tool socket is served only while an agent session is open (`internal/assistant/assistant.go:529-541`).
- The verify skill's only stand-in is `claude`, and it answers `auth login` and `--version` only (`.agents/skills/verify-cloudfield/SKILL.md:235`).
- The mock agent `acpmock` answers chat by exact text and starts no MCP servers. Its tests pass `"mcpServers":[]` (`internal/acphost/acpmock/acpmock_test.go:67`).
- The dashboard suite plays the Assistant's side in the browser instead (`web/e2e/assistant-script.ts:1-7`).
- The verify skill says publishing a PR "needs GitHub and is not reachable" (`SKILL.md:242`).

**Add.**
1. **Server switch for tests only.** `AETHER_FAKE_ASSISTANT`, an environment variable of the server process like `AETHER_FAKE_AGENT` (`internal/scheduler/scheduler.go:237-239`).
   - When set, `AssistantAdapter` returns the argv `acp-mock --assistant` for agent `claude`.
   - It skips the adapter install and the sign-in checks (`AssistantLoginFound`, `AssistantSignInRecorded`, the Host interface at `assistant.go:103-116`).
   - The binary sits at `<data>/assistant/<member>/install/claude/node_modules/.bin/acp-mock`. The install directory is mounted read-only at `/opt/aether-assistant`, and the container's `PATH` holds `/opt/aether-assistant/<agent>/node_modules/.bin` for each agent (`internal/scheduler/assistant_container.go:237-241`), not the install root (B11). The verify harness copies the mock there.
2. **`acpmock` assistant mode.**
   - It starts each stdio MCP server given (the bridge), using go-sdk's command transport, on `session/new`, `session/resume` and `session/load` alike. Each turn ends with a new adapter that resumes or loads the conversation and passes the MCP servers again (`internal/assistant/queue.go:349-360`; `internal/acphost/session.go:546-555`), so starting them only on `session/new` would lose the bridge after the first turn (B12).
   - A prompt line `call <tool> <json>` calls the tool through the bridge. A line `raw <method> <json>` calls the tool socket directly, as an agent with a shell can; the proof uses it to show the server-side gates and screens.
   - The reply lists, for each content block: its type; the text, clipped to 2 KiB; and for an image, its MIME type, byte count and sha256 of the decoded data.
   - A confirmed tool blocks while the card is open, so the proof decides the card in the dashboard.
3. **Verify skill.**
   - `control-cloudfield launch --scripted-assistant` sets the variable and copies the binary.
   - A new feature file, `features/assistant-reads.md`, lists the prompts.

**Tests.**
- `TestScriptedAssistantCallsAToolThroughTheBridge` (acpmock).
- `TestScriptedAssistantKeepsTheBridgeAfterResume` (acpmock): a second turn on `session/resume` and one on `session/load` still call a tool.
- `TestFakeAssistantNeedsTheTestVariable` (scheduler): with the variable unset, the shipped registry is used.

**Release 1 proof use.** Every step of §5 goes through this agent.

**Lines.** ~400.

### R1-c `feat(assistant): add an off switch for the assistant's new reads`

**Goal.** The server option of §1.2 exists and defaults to off. The secret screen (§1.5), the outside-read rule (P3) and the connector rules (P4) exist before any read does.

**Review.** Two reviewers and a security pass: it decides which methods the Assistant reaches and which calls pass without a card.

**Files.**
- `cmd/aether-server/main.go`
- `internal/server/server.go`
- `internal/assistant/assistant.go` (adapter marked by a connector prompt), `internal/assistant/queue.go` (connector prompt refused on a marked conversation when sent), `internal/assistant/confirm.go` (outside-read mark), `internal/assistant/connector.go` (connector-turn refusal in `grantGate`), `internal/assistant/card.go` (approved-card lookup)
- `internal/sshd/assistant_ask.go` (connector prompt refused on a marked conversation when queued)
- `internal/assistant/tools/tools.go` and `internal/assistant/tools/access.go` (`accessTiers`, `fields`, `plainFields`, `digestFields`, `Access` field, `Reachable`, read hook, turn and socket refusals, no replay in a marked conversation)
- `internal/assistant/outside_read.go` and `internal/store/assistant.go` (the stored mark)
- `internal/coordtransport/client.go` (`assistant.remember` in `MarkedMethods`)
- New `internal/secretscreen` (fields, files rule, name rule, text rule); `internal/memberhome/home.go` (exports `ShippedDenyNames`, every shipped harness's credential basenames)
- `internal/mcpbridge/mcpbridge.go` and `internal/mcpbridge/assistant.go`
- `internal/ops/ops.go` (`access` field, `.behindAccess()`, `RegisterAssistant(srv, call, access)`, a multi-line `Ops` concat)
- `docs/install.md` (server options; #2783 adds the two commands that turn the option off)
- `docs/assistant.md`: new section "What it reads"; one sentence saying the server option holds it; one sentence that a conversation that read outside text shows every card and cannot be asked from a connector; and, required, a plain statement of what is screened and what is not. As built: "Cloudfield removes common secret shapes from text the Assistant reads through the new reads, refuses the credential files it lists below, and returns no environment variables. A secret in an unlisted file or an unusual form can still pass." The reviewer checks it is there.

**Tests.** As listed in §1.2, §1.3 (P3, P4) and §1.5.

**Lines.** ~550.

### R1-d `feat(assistant): read a session's files, evidence and git state`

**Goal.** The Assistant opens, lists and finds files in a checkout or a workspace base, and reads evidence packets and git status.

**Review.** Two reviewers and a security pass: it is the first read of file contents.

**Methods reached** (all `View` unless noted):

| Method | Reg. (permission) | Handler |
|---|---|---|
| `files.tree` | `internal/sshd/files.go:35` View, `filesTarget` | `files.go:64` |
| `files.read` | `files.go:36` View | `files.go:105` |
| `files.find` | `files.go:38` View | `files.go:140` |
| `run.git.status` | `internal/sshd/runrepo.go:36` View | `runrepo.go:213` |
| `run.evidence.get` | `internal/sshd/collaboration.go:69` View, `evidencePacketTarget` | `collaboration.go:500` |
| `run.evidence.list` | already in `tiers` (`tools.go:73`) | — |

`run.evidence.list` and `run.evidence.get` require `workspace_id` (`collaboration.go:480, 509`). The op reads it from `run.get` for the given `run_id` (B15).

Not reached here:
- `files.diff`: given a directory path, it diffs every file below it (`internal/gitengine/files.go:906-907`), including credential files. See "Deferred".
- `run.evidence.patch` and `run.evidence.transcript`: a whole-tree diff (`internal/gitengine/evidence.go:249-250`) and a raw agent transcript (`collaboration.go:564-568`). See "Deferred".
- `files.search`: the query runs over unscreened content before any screen can, so the 1,000-match cap filled before filtering (`internal/gitengine/files_search.go:369-378, 532-541`), the `truncated` flag and the match offsets answer questions about a secret even when its line is screened, and single lines of a key file lose the delimiters the text rule needs. See "Deferred".
- `run.patch` (`internal/sshd/gateway.go:18`): `aether_session_changes` already reads the same diff through `run.git.diff`.
- `files.download`: not applicable, per appendix §2.4.

**Tools.**

```text
aether_session_files   tier read
  in:  { action: tree|read|find|status, workspace_id, run_id?, repo?,
         path?, offset? }
  out: tree:   { entries:[{name,kind,size}] ≤200, next_offset? }
       read:   { path, size, binary, revision, next_offset?,
                 untrusted:{ content } }                 // ≤24 KiB per page; no content when binary
       find:   { paths ≤500, next_offset?, truncated }
       status: { branch, head, detached, unborn, files ≤200, truncated, upstream?, error? }
               // run.git.status has no ahead/behind (internal/protocol/runrepo.go:90-107)

aether_session_evidence   tier read
  in:  { action: list|get, run_id, packet_id?, before? }
  out: get: packet facts (changed files, sources, captures metadata, expires_at,
            availability); untrusted:{ verification_notes, unresolved_facts }
```

**Caps and paging.** The server-side limits are:
- `files.read` up to 64 MiB (`internal/gitengine/files.go:43`).
- `files.find` up to 50,000 paths (`internal/gitengine/files_search.go:26-28`); the list also stops at 8 MiB of names, and either limit sets `truncated`.

The op pages below those limits as shown above.

**What stays unreadable, and how.**
- **Leaving the checkout.** `gitengine.ValidatePath` refuses absolute paths, `..`, `.`, `.git` and control characters (`internal/gitengine/files.go:63-85`). Checkout reads go through an `os.Root` (`files.go:289`). Symlinks are left out of trees (`files_search.go:137-138`).
- **Another workspace's files.**
  - `registerGuarded` checks `View` on the run or workspace target (`internal/sshd/files.go:47-62`).
  - `resolveRepo` refuses a run the member cannot reach and a repo the run does not have (`internal/sshd/repos.go:12-33`).
- **Credential files and values.** The files rule and the text rule of §1.5, on the socket, at any depth of the checkout. The handler does not filter (`files.go:105-123`) and the agent can call the socket without the op, so the op is not the gate. `.env.example` is refused too, a stated cost.
- **Names.** Every entry name, path and git status path passes the text rule, so a token in a filename reads `[secret]`.
- **Remote URLs.** The `fields` line of `run.git.status` lists branch, head, detached, unborn, the changes, truncated, the upstream's remote and branch, and error; `remotes` (URLs can carry a token in userinfo, `internal/runrepo/git.go:100-129`) and `output` are dropped. A failed command answers `run.git.status: git exited <code>`.
- **Evidence.** The `fields` line of `run.evidence.get` lists the facts above; every string in it, the objective included, passes the text rule.
- **Member home.** `home.*` stays person-only (plan B.2). No `home.*` method is added.

**Files.**
- New: `internal/ops/files.go`, `internal/ops/files_test.go`.
- One line each in `ops.go`, `accessTiers`, `fields` and `assistantReads`.
- `docs/assistant.md`, row in "What it reads".

**Tests.**
- `TestReadingACredentialFileIsRefusedOnTheSocket` (`.env`, `oauth_creds.json`, `.ssh/id_ed25519`, `.git-credentials`, `build/.netrc`, `certs/server.key`, and `notes.txt` holding a PEM private key)
- `TestTreeAndFindLeaveOutCredentialFilesAtAnyDepth`
- `TestATokenInAFilenameIsScreenedInTreeFindAndStatus`
- `TestFilesSearchIsNotReachable`, through the raw socket
- `TestGitStatusCarriesNoRemoteURL`
- `TestFileReadPagesAtTheCap`
- `TestAPathOutsideTheCheckoutIsRefusedByTheServer`
- `TestEvidenceNeedsNoWorkspaceFromTheCaller`

**Lines.** ~280.

### R1-e `feat(assistant): read a session's terminals and browser`

**Goal.** The Assistant reads a session's dev terminals and preview browser as text.

**Review.** One Opus reviewer.

**Methods.** All go through `registerDevelopment`, which is `registerGuarded(method, permissions.Steer, runTarget, …)` (`internal/sshd/development.go:78-79`). The registrations are in `development.go:30-60`: `dev.terminal.list :30`, `output :32`, `screen :33`, `wait :37`, `dev.browser.status :39`, `pages :41`, `console :49`, `network :50`, `dev.control.status :53`, `dev.port.list :60`.
- The Assistant acts as `PrincipalMember`, with Steer re-checked on every call (`development.go:110-138`).
- None of these takes a control fence: the only `DevControlFence` users are the mutating calls (`internal/protocol/development.go:421-429, 650-655, 717-728`).
- None of these wakes a released sandbox: the wake list is `internal/scheduler/development.go:351-356`, and the comment there names status, pages, console and network as polls that do not wake.

**Not reached (B3, B5, B6).** `dev.browser.snapshot` and `dev.browser.inspect`.
- Both are on the wake list (`development.go:354`), so they would start a released sandbox.
- A snapshot first disposes every node handle of the page (`images/browser/session.mjs:135-139, 204`), which invalidates the handles a person's open Browser tab holds.
- `inspect` takes viewport coordinates, not a node id (`internal/browser/validate.go:115-118`).

See "Deferred".

**Rendered text only (P2).** The text rule screens text; it cannot screen bytes, single cells or a test the server runs on unscreened text. So:
- `dev.terminal.output` with `format: raw` (base64 bytes, `internal/protocol/development.go:227-228`; `internal/scheduler/dev_terminal_io.go:117-121`) is refused on the socket before the call, as `invalid params: json: unknown field "format"`: the screen decodes the params into a type without that field.
- `dev.terminal.wait` with `contains` is refused the same way, as `unknown field "contains"`: the server matches it against the unscreened screen (`internal/ptyhost/observation.go:288-289`), so `matched` would answer whether a secret holds a substring. `wait` keeps its cursor and revision forms.
- The `fields` line of `dev.terminal.screen` lists the whole visible `text`, cursor and revisions; per-row `lines`, their `cells` and the palette (`dev_terminal_io.go:53-62`) are dropped.

**Targets.** Terminal reads need the terminal's current `incarnation` (`internal/scheduler/dev_terminal.go:840`), and page reads need `session_id`, `page_id` and `page_revision` (`internal/browser/validate.go:13-17`). The op reads them from `dev.terminal.list` or `dev.browser.pages` in the same call. A target that changed in between returns the real `stale_target` or `session replaced` error.

**Tool.**

```text
aether_session_screens   tier read
  in:  { action: terminals|output|screen|wait|browser|pages|console|network|
                 control|ports, run_id, terminal_id?, page_id?,
         after?, limit?, timeout_ms? (wait ≤30000) }
  out: ids, sizes, cursors; untrusted:{ text | entries }
```

**Caps.**
- The server caps output at 8 KiB, log pages at 100 entries and waits at 30 s (`internal/protocol/development.go:47-58`). Results are capped at 48 KiB (`:48`, `:97-106`).
- The op sets a default limit of 50 entries, reads terminal output 600 bytes at a time and clips each text to `maxText` (600 characters) and a terminal or process name to 80. A screen keeps its last 600 characters, ending on the cursor's row, where the newest output is, or on a full-screen program's last row. A call straight to the socket gets what the server returns, screened: up to 8 KiB of output, one page of a screen of up to 256 cells, and up to 100 console or network entries.
- Page URLs, titles, network URLs and console text go under `untrusted`, after the screen (§1.5); a URL path part longer than 24 characters or holding anything but letters, `.`, `-`, `_` and `~` reads `*`.

**Unreadable.** This needs the member's Steer on that session. Another workspace's sessions fail `checkSteer`. No input, navigation, snapshot or lease method is added.

**Files.** New `internal/ops/screens.go` and tests; one line in each shared place; docs row.

**Tests.**
- `TestScreensNeedSteer`, through `AssistantLocal`.
- `TestTerminalTextIsUntrustedClippedAndScreened`
- `TestRawOutputAndWaitContainsAreRefusedOnTheSocket`
- `TestScreenReplyCarriesNoCells`
- `TestBrowserURLPathTokenIsScreened`: a page at `/reset/<token>` and a failed request to it read `/reset/*`.
- `TestNoBrowserActionOrSnapshotIsReachable`
- `TestScreenReadsWakeNoReleasedSandbox`: every action on a session whose sandbox was released leaves it released.
- `TestScreensOpListsTerminalsOncePerCall` (P5)

**Lines.** ~260.

### R1-f `feat(assistant): show the assistant a session's captures`

**Goal.** The Assistant receives a capture's picture as MCP image content, checked against its metadata, with a text fallback.

**Review.** Two reviewers and a security pass.

**Where the bytes live today.**
- Live captures are files `<coordDir>/captures/<id>.png`, plus `<id>.json` metadata of at most 16 KiB (`internal/scheduler/development_artifact.go:28-47, 55-86`).
- A session holds at most 64 captures and 128 MiB (`:23-24`). Each image is PNG only, at most 8 MiB (`:119`; `internal/browser/types.go:9`).
- Retained captures live in evidence packets. A packet expires: `OpenArtifact` returns `ErrExpired` after `ExpiresAt` (`internal/evidence/captures.go:299-324`). The packet keeps the capture metadata (`internal/store/collaboration.go:234-262`).

**How bytes are served today.**
- `openDevelopmentArtifact` (`internal/sshd/development_stream.go:204-240`) handles three cases:
  - a live capture, with Steer, through `Development.OpenArtifact`;
  - a retained one, with `checkRunView` (`:232`), from the packet;
  - a room image.
- It is reached by the SSH subsystem `aether-dev-artifact` (`development_stream.go:141-202`) and by `GET /api/v1/dev/{run}/artifacts/{artifact}` (`internal/webgate/gateway.go:112`).
- The `dev.artifact.list` and `dev.artifact.get` methods (`internal/sshd/development.go:56-57`) return metadata only.

**No digest is stored.** `DevelopmentArtifact` has no hash field (`internal/store/development_artifact.go:5-28`). What the code checks today:
- the image size equals `Bytes` (`development_artifact.go:82`; `development_stream.go:162`);
- the identity (`development_artifact.go:75`);
- on retain, the PNG dimensions (`internal/evidence/captures.go:285-291`).

**End to end, after R1-f.**
1. **Server method.** New member method `capture.image {run_id, artifact_id, evidence_packet_id?}`, registered with `registerMethod`. It calls `openDevelopmentArtifact` so the existing authority applies unchanged: Steer for a live capture, View for a retained one.
   - **Authority during the read (A15).** `openDevelopmentArtifact` returns an `authorize` callback that the caller must run: the stream checks identity (`internal/sshd/development_stream.go:162-166`), authorizes after open (`:167-171`) and before and after every chunk (`:178-195`). R1-f moves that loop into one helper, `readDevelopmentArtifact`, used by both the stream and `capture.image`, so neither can skip a check.
   - It reads at most `Bytes`, and refuses when the count differs.
   - It runs `png.DecodeConfig` and refuses when the dimensions differ from the metadata.
   - It computes sha256 over the bytes.
   - It refuses a picture over the image bound, but still returns the metadata, with `refusal` set.
   - Result: `{artifact, sha256, refusal, data (base64)}`. The sha256 is written in groups of eight hex digits.
2. **Tool socket and bridge (B7).** Requests are capped at 64 KiB (`tools.go:31`); responses are not capped on the socket. The bridge reads a reply line of up to 96 MiB (`internal/protocol/protocol.go:31-33`; `internal/coordtransport/client.go:267`), except for a method named `dev.*`, whose reply it cuts at 64 KiB (`client.go:262-266`). The method is therefore named `capture.image`, outside `dev.*`. Its reply is bounded by the image bound: at most `bound × 4/3 + 4 KiB`. `TestCaptureImageReplyFitsTheBridge` sends a capture at the bound through the real bridge client.
3. **Op.** `aether_view_capture` cannot use `opOf`, which returns text content only (`internal/ops/ops.go:283-286`). R1-f adds `imageOpOf`, an `add` func that returns `CallToolResult{Content: [TextContent{summary + JSON}, ImageContent{Data, MIMEType: "image/png"}]}`. go-sdk v1.7.0 has `mcp.ImageContent{Data, MIMEType}` (`go.mod:27`; module `mcp/content.go:57-62`). Nothing in `internal/` uses it today.
4. **Agent.** The agent CLI is the MCP client of the bridge: the server passes the bridge in ACP `session/new` (`internal/assistant/assistant.go:617-619`). So whether the model sees the picture depends on the agent CLI (pinned: `claude-agent-acp` 0.86.0 with Claude CLI 2.1.287, `codex-acp` 2.13.0 with Codex 0.172.0; `internal/harness/acp.go:52-53`), not on ACP.
5. **Conversation log (B9).** Typed content blocks are projected to type, MIME and URI only (`internal/acphost/project.go:702-707`). A tool call's `rawOutput` is kept too, up to 16 KiB (`project.go:529-533`; `maxRawBytes`, `internal/acphost/items.go:47`), and an adapter can put the image's base64 there. Requirement (R1-f): before `capRaw`, the projection replaces the `data` of every image block inside `rawOutput` with its byte count. The log then holds no image bytes.

**First task of the part: prove the agent receives the image.** The code cannot establish this.
- Run each pinned adapter in the Assistant image, pointed at a **recording fake model endpoint** (no account). Use a scripted prompt that calls `aether_view_capture show`.
- Inspect the recorded model request for an image block inside the tool result, with the same sha256.
- Record the result per agent in a table in the part's description.
- The **image bound** is 3,670,016 bytes (3.5 MiB) and 8,000 pixels on a side (`protocol.MaxCaptureImageBytes`, `protocol.MaxCaptureImageEdge`). A bigger capture is refused, with metadata.

**Codex versus Claude Code.** The harness profile carries a per-agent fact, `Capabilities.Pictures`, true only for Claude Code. `openSession` passes `CLOUDFIELD_ASSISTANT_IMAGES=1` to the bridge for agents that pass.

**Fallback.** When images are off for the agent, or the capture is over the bound, `show` returns text only:
- the metadata and, unless the picture is over the bound, the sha256;
- for an over-bound picture, `the picture is over 3670016 bytes or 8000 pixels on a side; ask the member to open it`;
- the dashboard link to the capture: the run link built from `server.info`'s `dashboard_url` (`internal/ops/ops.go:535-555`). With no dashboard address, `links.run` is empty (`ops.go:550-555`, B10); the reply then says `open session <id> in the dashboard` instead of a link;
- the line `this agent cannot see pictures; ask the member to open it`.

The model never claims to have seen it; `TestImageForAnAgentWithoutPicturesIsATextFallback` covers the reply.

**Expired and missing captures (B8).**
- For an expired packet, the retained-capture `authorize` fails before anything opens (`internal/sshd/development_stream.go:267-269`), so `capture.image` returns only the real `expired` error. The op then reads the capture's metadata and `expires_at` from `run.evidence.get` (R1-d), which reads the packet record, and returns both with no image.
- A live capture whose sandbox is gone answers `not found`, and the tool's hint names the retained packets the session has (`aether_session_evidence list`).

**Taking a capture is not reached (B4, P5).** `dev.terminal.screenshot` renders the terminal in the browser companion and creates that companion when none runs (`internal/scheduler/development_artifact.go:333`, `browserClient(…, true)`; `internal/browser/manager.go:296-311`). `dev.browser.screenshot` is on the wake list (`internal/scheduler/development.go:354`). Both change state, so Release 1 shows only captures that already exist. See "Deferred".

**Tool.**

```text
aether_view_capture   tier read
  in:  { action: list|show, run_id, artifact_id?, evidence_packet_id? }
  out: list: captures ≤100 (dev.artifact.list, MaxDevArtifactPage) with
             untrusted:{ url } per capture
       show: text { capture, sha256?, shown: true|false, why_not?, open? } + image
```

**Unreadable.** Captures of a session where the member lacks Steer (live) or View (retained). Room images, which this part does not open: the op and the method refuse `room:` ids. Any host path, because `Path` is metadata only (`internal/protocol/development.go:734-737`). A picture is not screened for secrets (§1.5, residual).

**Files.**
- New: `internal/sshd/capture_image.go`, `internal/protocol/capture_image.go`, `internal/ops/capture.go` (with `imageOpOf`), tests.
- `internal/sshd/development_stream.go` (`readDevelopmentArtifact`).
- `internal/acphost/project.go` (image data out of `rawOutput`).
- `internal/assistant/assistant.go` (images variable).
- `internal/mcpbridge/assistant.go`.
- Shared lines; docs row and limits.

**Tests.**
- `TestCaptureImageMatchesItsMetadataOrIsRefused`
- `TestCaptureImageStopsWhenSteerIsRevokedMidRead`, and the same for View on a retained capture
- `TestCaptureImageReplyFitsTheBridge`
- `TestExpiredCaptureReturnsMetadataAndNoImage`
- `TestImageForAnAgentWithoutPicturesIsATextFallback`, with and without a dashboard address
- `TestCaptureOverTheBoundIsRefusedWithItsMetadata`
- `TestRetainedCaptureNeedsViewLiveCaptureNeedsSteer`
- `TestImageBytesNeverReachTheItemLog`: typed content and `rawOutput` both
- `TestCaptureReadWakesNoReleasedSandbox`

**Lines.** ~350.

### R1-g `feat(assistant): read the server's version, disk, load and capacity`

**Goal.** The Assistant answers "is the server full or slow, and which version is it" from the server's own reads.

**Review.** One Opus reviewer.

**Methods.**

| Method | Reg. | Who | Note |
|---|---|---|---|
| `server.update_status` | `internal/sshd/serverupdate.go:22`, handler `:55` | any member (`:52-54`) | `refresh: true` runs a check and moves the schedule (`internal/serverupdate/check.go:418-430`): refused on the socket (B1) |
| `server.disk` | `internal/sshd/gateway.go:19`, handler `:100` | any member | errors never echo the data-dir path (`:109-112`) |
| `server.capacity` | `internal/sshd/capacity.go:14`, handler `:17` | any member; non-super-admins get errors and run ids blanked (`:24-42`) | |
| `system.stats` | `internal/sshd/system.go:16`, handler `:25` | any member; others' containers folded into a count (`:69-89`) | |
| `run.held` | `internal/sshd/held.go:13`, handler `:21` | `reachableRun` (`:26`) | |
| `host.list` | `internal/sshd/hosts.go:14` | any member | |
| `server.edge` | `internal/sshd/server_edge.go:18` | any member | |
| `server.sysbox.status` | `internal/sshd/sysbox.go:12` | admin (`requireAdmin`, `:24-27`); others get the real denial (B16) | |
| `cost.report` | `internal/sshd/cost.go:17` View, workspace | | |
| `budget.get` | `cost.go:18` View, workspace | | |
| `audit.list` | `internal/sshd/audit.go:23` | own entries; admin all (appendix §2.18) | |

**Tool.**

```text
aether_server_state   tier read
  in:  { action: version|disk|capacity|load|held|hosts|edge|sysbox|cost|budget|audit
                 (|log from R1-i), run_id?, workspace_id?, since?, limit? }
  out: load: { latest sample, last hour min/avg/max of load1, cpu, memory
               available, pressure; top 10 containers }   // system.stats keeps an
               hour of 5 s samples (internal/sysstats/sampler.go:16-17): never raw
       containers' titles under untrusted; audit ≤50 rows; others as the method
```

**Unreadable.** Nothing beyond each handler's own redaction. The op adds no path or error text that the handler hides.

**No state change (P5).** The op never sets `refresh`, and the socket refuses `server.update_status` with `refresh` before the call, as `server.update_status: invalid params: json: unknown field "refresh"`, because the screen decodes its params into a type without that field.

**Files.** New `internal/ops/server_state.go` and tests; shared lines; docs row.

**Tests.**
- `TestLoadIsSummarizedNotRaw`
- `TestCapacityStaysRedactedForAMember`
- `TestUpdateStatusRefreshIsRefusedOnTheSocket`
- `TestSysboxStatusBelowAdminIsTheRealDenial`

**Lines.** ~280.

### R1-h `feat(server): read a release's notes and the update state`

**Goal.** `server.update_status` can return the notes of the newest release and the verified facts of its manifest.

**Review.** One Opus reviewer.

**Today.**
- Status carries `notes_url` only (`internal/protocol/serverupdate.go:215-248`).
- The manifest names a GitHub release page (`internal/selfupdate/cmd/release-manifest/main.go:156`; `internal/selfupdate/manifest.go:53-77`).
- The manifest is signed, with per-asset sha256 and image digests (`manifest.go:79-83`, `:71-73`). Its `Commit` and `PublishedAt` are not kept in the check state (`internal/serverupdate/check.go:43`, `:292`).

**Add.**
- `ServerUpdateStatusParams.Notes bool`. Default off, so the dashboard's frequent status calls are unchanged.
- When it is set, the server fetches the release body for `LatestVersion` (else the running version) from GitHub's REST release-by-tag endpoint for `selfupdate.Repo` (`internal/selfupdate/selfupdate.go:28`). The request is unauthenticated.
- It never dials for a dev build or when `AETHER_NO_UPDATE_CHECK` is set (`internal/selfupdate/check.go:24, 303-306`).
- The service caches the body of the last tag asked for. A failure is retried at most hourly.
- Result: `notes {tag, text ≤16 KiB, fetched_at, cut, error}`.
- Status also returns the verified `latest_commit` and `latest_published_at`, from the manifest the check already verified.
- The op puts the notes text under `untrusted`: it is not signed.

**Unreadable.** Nothing new. The release and its notes are public.

**Files.**
- `internal/serverupdate/check.go` and a new `notes.go`.
- `internal/protocol/serverupdate.go`.
- `internal/ops/server_state.go` (the `version` action passes `notes: true`).
- Docs: `docs/assistant.md` row; `docs/install.md` "Update the server" gets one sentence.

**Fake (B18).** The `internal/selfupdate/releasetest` fake serves only release pages and downloads (`releasetest.go:200-209`). R1-h adds the REST release-by-tag JSON (`/repos/<owner>/<name>/releases/tags/<tag>`, with a `body`) to it. The notes fetcher takes its base from the update check's base URL (`Checker.BaseURL()`): GitHub's API for a github.com base, and for any other base that host's own `/repos/<owner>/<name>/releases/tags/<tag>`, as the fake serves it.

**Tests.**
- `TestNotesAreFetchedOncePerTag`, with the extended `releasetest` fake.
- `TestNoNotesFetchForADevBuild`
- `TestNotesAreClippedAndUntrusted`

**Lines.** ~230.

### R1-i `feat(server): read the server's log as a server admin`

**Goal.** A super admin, and their Assistant, reads the newest lines of the running server's log, redacted.

**Review.** Two reviewers and a security pass, because this is a new read authorization.

**Today.**
- No method exists (appendix §3).
- The server logs with `log/slog`'s default handler. No `SetDefault` is called outside the ACP keeper (`internal/acpkeeper/serve_linux.go:118`), so lines go to stderr and, under systemd, the journal (`docs/failure-handling.md:1224`).

Error strings can carry host paths, as `server.disk` notes (`internal/sshd/gateway.go:109-112`), and command output.

**Add.**
1. **A ring buffer.** At `serve` start, the default slog handler is wrapped so that each record also lands, **already redacted**, in an in-memory ring of at most 20,000 records or 4 MiB, whichever comes first. Nothing unredacted is held for readers.
   - The ring covers only the current process. The result says `since <start>`, and older lines stay in the journal.
2. **Redaction rules, applied on write.**
   - **Allow-list of keys (A7).** Only string values under these keys are kept: `run`, `member`, `workspace`, `vm`, `container`, `host`, `device`, `method`, `tier`, `outcome`, `action`, `card`, `state`, `status`, `agent`, `error`. Every other string value becomes `[redacted]`. Numbers, booleans, durations and times are kept. Adding a key needs a reviewer.
   - **Kept values are still screened.** In the message and each kept value, an absolute path becomes `<path>` and an IP address `<address>`; the text rule of §1.5 (`internal/secretscreen`) runs on it, and the whole reply passes the screen again on the socket.
   - **Length.** Every string value is clipped to 300 runes.
   - **Message.** The record's message is a constant in the code and is kept, then screened as a value.
   - **Residual.** An `error` string can quote command output. The text rule catches known shapes only (§1.5).
3. **Method.** `server.log.tail {limit ≤500 (default 200), level?, grep? ≤200 bytes substring, since_ms?}` returns `{lines:[{t, level, msg, attrs}], started_at, dropped_before}`, capped at 32 KiB.
   - It is registered with `registerMethod`, and the handler calls `requireSuperAdmin` (`internal/sshd/admin.go:38`), as `server.update` does (`internal/sshd/serverupdate.go:75`).
   - It is audited for every caller that reaches the method (`internal/sshd/audit.go`).
4. **Op.** The `log` action of `aether_server_state`. Every line goes under `untrusted`: log messages quote agent and GitHub text.

**Who may call it, and why only a super admin.** The log interleaves every member's runs, workspaces, devices and client addresses across all workspaces. A member below super admin is already shown capacity without errors or run ids (`internal/sshd/capacity.go:24-42`). A non-super-admin gets `server.log.tail: permission denied: this requires the super_admin role`.

**Files.**
- New: `internal/serverlog` (the ring and redaction), `internal/sshd/server_log.go`, `internal/protocol/server_log.go`, tests.
- `cmd/aether-server/main.go` (install the handler).
- `internal/sshd/audit.go`.
- Docs: `docs/assistant.md` row; `docs/failure-handling.md` near `:1224`, one sentence.

**Tests.**
- `TestLogTailIsRefusedBelowSuperAdmin`
- `TestLogRedactsPathsAddressesAndTokens`
- `TestLogRedactsEveryKeyNotOnTheAllowList`, with a `script` attribute holding a password
- `TestLogRingNeverHoldsAnUnredactedValue`
- `TestLogTailIsAudited`
- `TestLogTailStopsAfterDemotion`: a super admin demoted between two calls gets the denial on the second.

**Lines.** ~320.

### R1-j `feat(server): read a pull request's size and files`

**Goal.** The Assistant reads a PR's additions, deletions, files and head checks, for a session's PR or for any PR in a workspace's own repository.

**Review.** Two reviewers and a security pass, because of the credential choice.

**Today.**
- `run.pr.status` and `run.pr.feedback` (`internal/sshd/runrepo.go:41, 43`, View) run `gh api` inside the session's environment with the session account (`internal/runrepo/github.go:139-141`; authority at `runrepo.go:100-143`).
- When the environment is gone, the server reads GitHub itself "with the login of the run's home" (`runrepo.go:491-498`), through `GitHubService` (`internal/sshd/github.go:71-78`).
- `RunPullRequest` has no size or files (appendix §3).

**Design.** All new GitHub reads go **server-side** through `internal/github`, over HTTP to GitHub's API host (`internal/github/github.go:337-338`). They work with or without a sandbox and keep one code path. They reuse the rate-limit handling of `internal/watch/pr_source.go:292-298`, but **not** its token cache (`pr_source.go:178-181`) or its saved snapshots (`:218-229`): a token cached for `prTokenTTL` is still valid at GitHub after a sign-out or account switch (A10).

**Credential on every call (P1).** Each read calls `Credentials` (`internal/github/github.go:67-91`), which reads the member's current sign-in file and verifies it against `/user`, and takes `read_as` from that call. A sign-out or account switch therefore applies to the next read.

**Which GitHub sign-in reads.**

| Target | Credential | Allowed when |
|---|---|---|
| `run_id` (the session's recorded PR, `store.RunPullRequests`, `runrepo.go:433`) | **the caller's own** GitHub sign-in, whoever launched the session; `account` says `session` when the caller launched it and `you` otherwise. The login check of `runRepoAuthority` is about the harness account (`fallback.ResolveRunLogin`, `internal/fallback/fallback.go:542-554`), not GitHub, so it does not decide whose GitHub sign-in a viewer may use. | `runRepoAuthority(ctx, member, run, repo, false)` passes (`runrepo.go:95-147`): View on the run and on the repo's workspace, the session account unchanged, and `fallback.ResolveRunLogin` (A8). Its `authorize` callback is passed into the GitHub read and re-run between requests, as `runPRFeedback` does (`runrepo.go:497-498`). Only a PR the run recorded for that repo's workspace is read: the filter of `recordedPRStatus` (`runrepo.go:437-440`, A9). |
| `repository` + `number` | **the caller's own** GitHub sign-in | `repository` equals the owner/name in the `Origin` (`internal/domain/domain.go:502-505`) of a workspace the caller reaches with View, checked on every call; anything else answers `not found: only a workspace's own repository` |

A session's recorded PR can be on an upstream repository other than the workspace's `Origin`. It is read only as far as the caller's own GitHub sign-in reaches it.

- **No GitHub sign-in.** The real error is returned, as `<method> reads with your GitHub sign-in: <error>; connect GitHub in Settings → GitHub or with cloudfield github connect`.
- **Account shown.** Every result carries `read_as: <login>` and `account: session|you`.
- **Cost.** Each read costs one extra GitHub API request to verify the sign-in, and a read with `files` one more to check that the pull request did not move while it was read; if it did, the read fails with `github: pull request <owner/name>#<number> changed while it was read; read it again`.

**Method.** `pr.details {run_id? | repository+number, repo?, files?: bool, files_page?}` returns:
- `{repository, number, state, head, additions, deletions, changed_files}`;
- `checks`: the head commit's check runs, up to 100, with `checks_total`, as `{id, name, status, conclusion, app}` (the snapshot read keeps `ID` and `AppID`, `internal/github/snapshot.go:95-106, 295-302`). This gives the check-run ids R1-k needs for a PR named by number, where `run.pr.feedback` has none (`internal/protocol/runrepo.go:313-318`; `internal/ops/read.go:904-929`; B17);
- with `files`, up to 100 `{path, status, additions, deletions}` per page and `next_files_page`, from REST pulls and pull files; a path the files rule matches (§1.5) is dropped;
- `read_as`, `account`, and `untrusted:{title}`; the title is cut at 600 characters, each check name, check app and file path at 200.

Every string here, paths and check names included, passes the screen (§1.5).

**Op.** `aether_pull_request`, action `details`.

**Unreadable.** Any repository that is not some reachable workspace's `Origin`, except a session's recorded PR as above. Any credential: `GitHubService` "deliberately excludes credential access from RPC handlers" (`internal/sshd/github.go:71`). Tokens never enter results.

**Files.**
- New: `internal/github/pulls.go`, `internal/sshd/pr_read.go`, `internal/protocol/pr_read.go`, `internal/ops/pullrequest.go`, tests.
- `internal/sshd/github.go` (interface).
- Docs row.

**Tests.**
- `TestPRByNumberOnlyForAWorkspacesOwnRepository`
- `TestPRByNumberReadsWithTheCallersSignIn`
- `TestSessionPRReadsWithTheSessionsAccount`: the launcher's call reads as the launcher, with `account` `session`
- `TestSessionPRReadsWithTheViewersOwnSignIn`: a viewer, including one who owns the session's borrowed harness account, reads as themselves, and a signed-out viewer gets the real error
- `TestSessionPRNeedsTheRunRepoAuthority`: a changed session account and a missing login are refused
- `TestSessionPRReadsOnlyARecordedPROfThatWorkspace`
- `TestSignOutStopsTheNextPRRead` and `TestAccountSwitchChangesReadAs`
- `TestRevokedViewStopsAPagedFilesRead`
- `TestDetailsListHeadCheckIDs`
- `TestNoGitHubSignInIsTheRealError`
- `TestFilesPageAtAHundred`

These use the HTTP fake of `internal/github/snapshot_test.go:20-35`.

**Lines.** ~400.

### R1-k `feat(server): read a failing check's log and merge queue state`

**Goal.** The Assistant reads a failing check's log tail and annotations, and where a PR stands in the merge queue.

**Review.** Two reviewers and a security pass.

**Methods.** Same target, authority and credential rules as R1-j, re-checked on every call and between requests.

1. **`pr.check_log {target, check_run_id, tail_bytes? (default 16 KiB, max 64 KiB)}`.**
   - The check-run id comes from `pr.details` `checks` (R1-j), for a session's PR and a PR named by number alike.
   - **The id must belong to the PR (A11).** In the same call, the server reads the PR's head commit and its check runs with the target's credential, and refuses an id that is not among them with `not found: check run <id> is not on <repo>#<n>'s head`.
   - The server reads the check run's `output` (title and summary, clipped to 4 KiB) and up to 50 annotations (`path`, `start_line`, `message` clipped to `maxFeedback` 300, `internal/ops/read.go:27`).
   - For a GitHub Actions check, it reads the job log through the jobs-logs endpoint (the job id is the check-run id of a GitHub Actions check run). That endpoint answers with a redirect. `internal/github`'s client does not follow redirects (`github.go:58-61`), so the method follows **one** redirect itself: to an https URL, **without** the Authorization header.
   - It reads at most the first 8 MiB of a log and keeps the whole lines in the last `tail_bytes`; `log_cut` says the log was longer, and the tail then ends at the last whole line before 8 MiB.
   - A key block whose BEGIN line falls before the tail is left out up to its END line. When the tail holds no such END line, `no_log` says `log not read: the end of this log begins inside a key or certificate block, so none of it is returned` (the wording in #2783) and no log text is returned.
   - When GitHub finds no job log for an Actions check, `no_log` says `log not read: ` and GitHub's answer, such as `github: API request: HTTP 410 Gone`.
   - **No parsing in the server.** The model reads the annotations and the tail to find the failing test.
   - A check that is not from GitHub Actions returns output, annotations and `details_url`, and says `log not on GitHub Actions`.
   - **No log cache.** Every call fetches the log with the credential `Credentials` returned in that call.
2. **`pr.queue {target}`.**
   - Returns the PR's existing `MergeQueue` facts (queued, can merge, computing, last removal and its reason) through `MergeQueueState` (`internal/github/mergequeue.go:20-60`). While GitHub is still computing, the summary reads `queued true, GitHub is still working out whether it can merge` (the wording in #2783).
   - Also returns the repository's queue entries for the base branch (position, number, state, enqueued_at; up to 50) through a new GraphQL read. Titles go under `untrusted`.
   - A rate limit answers with GitHub's retry time, as `pr_source.go:292-298` does.

**Op.** `aether_pull_request`, actions `check_log` and `queue`. `log_tail`, `summary` and `annotations` go under `untrusted`, after the screen (§1.5). GitHub masks the secrets a workflow registers; a value printed some other way is a stated residual.

**Files.** `internal/github/checklog.go`, `internal/github/mergequeue.go`; `internal/sshd/pr_read.go`; ops, tests, docs row.

**Tests.**
- `TestCheckLogRefusesACheckNotOnThePRHead`
- `TestCheckLogFollowsOneRedirectWithoutTheToken`
- `TestCheckLogKeepsOnlyTheTail`
- `TestCheckLogTailIsScreened`
- `TestCheckLogFetchesWithEachCallsToken`: two calls, the second with a new token of the same login that the fake refuses for logs; the second gets the real error
- `TestQueueOfAViewersSessionPRReadsWithTheViewersSignIn`
- `TestNonActionsCheckHasNoLog`
- `TestQueueRateLimitNamesTheRetryTime`
- `TestQueueEntryTitlesAreUntrusted`

**Lines.** ~380.

### R1-l `feat(assistant): read who owns and steers sessions, and team state`

**Goal.** Session rows name the owner, controller and launcher, and the Assistant reads presence, question history, side questions, rooms, waiting launches and schedules.

**Review.** One Opus reviewer.

**Rows.**
- `runRow` (`internal/ops/read.go:169-182`) gains `owner_id`, `controller_id`, `launched_by_id` from the wire (`internal/protocol/wire.go:18, 62, 128-130`) on both surfaces. These are output fields with no new method.
- On the Assistant surface, behind access, names come from `member.list`, which is already in `tiers` (`tools.go:89`).

**Methods.**

| Method | Reg. |
|---|---|
| `presence.roster` | `internal/sshd/approval.go:16`, handler `:65` |
| `question.history` | `internal/sshd/question_history.go:19` View, handler `:28` |
| `run.side.list` | `internal/sshd/side_question.go:28` View, handler `:160` |
| `run.room.status` | `internal/sshd/collaboration.go:58` View, handler `:261` |
| `launch.waiting.list` | `internal/sshd/launch_wait.go:21`, handler `:170`; the list is the caller's own launches for every role (`:184`); a super admin reads another member's only by id (`:197-199`, B16) |
| `schedule.list` | `internal/sshd/template.go:27` View, handler `:186` |

**Tool.** `aether_team_state`, actions `roster|questions|side|room|waiting|schedules`. Question text, side answers and room text go under `untrusted`. Pages hold at most 30 rows.

**Unreadable.** Others' waiting launches. The list holds only the caller's, and the socket refuses `launch.waiting.list` with any params before the call, as `launch.waiting.list: invalid params: this method takes no params`: by id the handler answers a super admin with any member's launch (`internal/sshd/launch_wait.go:176-181, 199-202`), and `tools.Prepare` refuses only parameters named `member_id` (`internal/assistant/tools/tools.go:1169-1176`).

**Screen.** Waiting launches carry the launch's task text and schedules their parameters; with question text, side answers and room text, every string passes the screen (§1.5).

**Off.** Owner, controller and launcher ids are on `run.list` rows today, and `member.list` is in `tiers` (§1.2, A13). With the switch off the rows print no names; nothing new is reachable.

**Tests.**
- `TestRowsNameOwnerControllerAndLauncher`
- `TestTeamTextIsUntrustedAndScreened`, including a GitHub token in a waiting launch's task
- `TestWaitingLaunchByIDIsRefusedOnTheSocket`, as a super admin
- `TestRowsPrintNoNamesWhileAccessIsOff`

**Lines.** ~310.

### R1-m `feat(assistant): mark results reviewed and read requests`

**Goal.** The Assistant can mark a reported success reviewed **on a card**, and can read a long permission request in parts.

**Review.** Two reviewers and a security pass: it adds a write on a card.

**`run.review`.**
- Registered with Kill (`internal/sshd/guard.go:139`); handler `internal/sshd/handlers.go:853`.
- `aether_mark_reviewed` (`internal/ops/write.go:132-135`) gains `.offer(TierConfirmed).behindAccess()`.
- `accessTiers` gets `run.review: tierConfirmed`.
- `coordtransport.ConfirmedMethods` gets it (required by `TestOpsMethodsAreTiered`, `internal/assistant/tools/ops_test.go:20-23`).
- Grant `restricted` gets it (`internal/grant/decide.go:96-100`), so no rule, auto-approval or grant passes it. It is not added to `RuleMethods` (`decide.go:92`).
- The card summary is server-written and names the session, its title, the outcome and when the success was reported, for example: `Mark session <id> ("<title>") complete, which closes it; success reported 15 Dec 08:37:26 UTC`. The other outcomes read `Put off the review of session <id> ("<title>")` and `Mark session <id> ("<title>") not finished`. On another member's session it names whose it is, as `Mark session <id> ("<title>"), owned by <name>, complete, which closes it`. The card is built again when the member approves it, and nothing runs when its owner or reported success changed meanwhile.
- **Only a reported success (A12).** The op checks `review == ready` (`internal/ops/write.go:925-934`). Requirement: the handler also sets `reportedOnly` when `fromAssistant(ctx)` (`internal/scheduler/review.go:76-90`), so the scheduler, at the moment it acts, refuses `complete` on a live run with no reported success awaiting review, as `run.review complete: session <id> has no reported success awaiting review; the Assistant marks only a reported success reviewed`. A card approved before a relaunch closes nothing.
- **No connector card.** A connector turn cannot raise this card (P4), so no connector, with write or control, decides it.

**`aether_read_request`.** `internal/ops/read.go:100-102` gains `.offer(TierRead).behindAccess()`. It calls `attention.list`, already in `tiers` (`tools.go:67`), and `attention.request`, which is in `accessTiers` and whose reply passes the text rule whole. Deciding a long request stays in the dashboard: the refusal at `internal/ops/write.go:1109-1113` is unchanged.

**Tests.**
- `TestMarkReviewedIsACardAndRestricted`
- `TestMarkReviewedCardNamesTheOwner`
- `TestAssistantReviewCompletesOnlyAReportedSuccess`: a card approved before a relaunch, run after it, closes nothing; the same through a raw socket call.
- `TestReadRequestIsARead`

**Lines.** ~230.

### R1-n `feat(assistant): read the member's settings and accounts`

**Goal.** The Assistant answers questions about the member's own access, notifications, sign-ins and devices.

**Review.** One Opus reviewer.

**Methods.**

| Method | Reg. |
|---|---|
| `workspace.access.list` | `internal/sshd/workspace_access.go:22` (owner or super admin, appendix) |
| `grant.get` | `internal/sshd/grant.go:19` |
| `ceiling.get` | `grant.go:22` |
| `notify.prefs.get` | `internal/sshd/watch.go:53` |
| `slack.status` | `internal/sshd/slack.go:49` |
| `connector.list` | `internal/sshd/connector.go:29` |
| `agent.login.list` | `internal/sshd/agent_logins.go:24` |
| `member.device.list` | `internal/sshd/identity.go:22` |
| `memory.brief` | `internal/sshd/memory.go:46` View |
| `workspace.mirror.status` | `internal/sshd/mirror.go:19` View |

Changed in the build: `push.status` and `config.roots`, `config.tree` and `config.stat`, in the design's list, are not in `accessTiers`.

`grant.get` and `ceiling.get` are already in `assistantReads` (`internal/sshd/audit.go:97-98`).

**Tool.** `aether_my_settings`, one action per row: `access`, `grant`, `ceiling`, `notifications`, `slack`, `connectors`, `logins`, `devices`, `brief`, `mirror`.

**Unreadable, and how.**
- **Environment.** `workspace.environment.get` is not reached (A3). It returns plain variable values and the setup script (`internal/sshd/environment.go:39-48`), and an op that keeps only names is not a gate: the agent can call the socket without it. See "Deferred".
- **Config file contents.** Every `config.*` method is not reached and answers `method not found`. Credential files are hidden by name (`internal/memberhome/config.go:305, 346`), but agent config files can hold tokens inside, such as MCP server `env` blocks, and no filter reads values. `config.read` waits for Release 7, with a value scrubber.
- **Member home.** `home.*` stays person-only (plan B.2). That includes `home.tree` and `home.locks`, which appendix §2.12 would open.

Each method gets a `fields` line listing the result fields it returns, and every string in them passes the screen (§1.5); `memory.brief` text and run titles included.

**Tests.**
- `TestEnvironmentAndConfigAreNotReachable`, through the raw socket
- `TestHomeMethodsAreNotReachable`

**Lines.** ~250.

### R1-o `feat(assistant): read linear issues`

**Goal.** The Assistant reads the member's Linear teams and issues with the member's own key, which never reaches it.

**Review.** One Opus reviewer.

**Methods.**
- `linear.status`, `linear.teams`, `linear.issues`, `linear.issue`: `internal/sshd/linear.go:37, 67, 75, 83`, View, the member's own key.
- The key stays server-side (`internal/linear/api/keys.go:21-42`, per appendix §2.16).

**Tool.** `aether_linear`, actions `status|teams|issues|issue`. `issues` takes `team` and `query` and lists the member's open assigned issues, at most 50; `issue` takes an `identifier`. Each issue is what the client fetches: identifier, title, url, state, team, assignee, updated time (`internal/linear/api/client.go:133-134, 150`). No description: no Linear query fetches one, and this release adds no Linear method (B19). Titles go under `untrusted`.

**Unreadable.** `linear.connect` stays person-only. No key, header or URL with a token appears in a result. Without a key the read answers `Linear is not connected: save a personal API key in Settings → Connections → Linear`.

**Tests.**
- `TestLinearKeyNeverInAResult`
- `TestLinearWithoutAKeyNamesTheSetting`

**Lines.** ~180.

### R1-p `test(assistant): add the tool-list byte test and the proof for reads`

**Goal.** A byte test on the tool list and a proof on a private instance.

**Review.** One Opus reviewer.

**1. The byte test.** As specified in §1.4.

**2. The proof.** As run in §5.

Changed in the build: the eval scenarios for the reads are not in #2741; they merged separately as #2785 (`internal/assistant/eval/testdata/scenarios.json`). The `fake-github` HTTPS proxy, the verify harness options `launch --fake-github` and `--assistant-access`, and `audit` on the `cfv.ts` allow-list are not in the code.

**Lines.** ~450.

### Follow-up PR #2783 `feat(assistant): turn the assistant's reads on by default`

**Not part of the release PR.** A draft, not merged; it merges only on the owner's yes after the §5 proof. The whole-release review and the security pass happen on the release PR, with the option off. It changes the default of `assistant-access` to on and updates the option's row in `docs/install.md` with the two commands that turn it off. Changed in the build: it carries more than the design's one line:
- the stored conversation read mark of P3, committed before the read runs;
- `digestFields` of §1.5;
- three rewordings: a check log whose kept end begins inside a key or certificate block, a merge queue read while GitHub is still computing, and the dashboard's row for a team state read, now `team status`.

**Lines.** 20 files, 563 insertions and 72 deletions against `f7ec37897`.

---

## 3. Dependencies

| Part | Needs |
|---|---|
| R1-b | — |
| R1-c | — (first code part) |
| R1-d, R1-e, R1-g, R1-h, R1-i, R1-l, R1-n, R1-o | R1-c |
| R1-f | R1-c, R1-d (`run.evidence.get` for expired captures), R1-b (its first task) |
| R1-j | R1-c |
| R1-k | R1-j (target rules, `pr_read.go`) |
| R1-m | R1-c |
| R1-p | all of R1-d to R1-o (byte test), R1-b |
| follow-up PR | the release PR merged, the proof, the owner's yes |

---

## 4. What may not be read: summary

| Never readable | Enforced by |
|---|---|
| Credential files in a checkout, at any depth, and files holding a PEM block | Files rule on the socket (§1.5, R1-c, R1-d) |
| Known token shapes in any string of a new read: names, paths, titles, check names, task text, notes, URLs | One screen on the whole reply, every string and key (§1.5, R1-c) |
| Bytes, terminal cells, substring tests on unscreened text | Fields list; `format: raw` and `contains` refused (R1-e); `files.search` not reached (R1-d) |
| Directory diffs, evidence patches and transcripts | Not reached (R1-d, "Deferred") |
| Remote URLs with userinfo | `run.git.status` narrowed on the socket (§1.5) |
| Environment values and setup scripts | `workspace.environment.get` not reached (R1-n) |
| Tokens in agent config files | `config.*` not reached (R1-n) |
| Member home | `home.*` not in `tiers` (plan B.2) |
| Paths outside a checkout | `ValidatePath` and `os.Root` (`internal/gitengine/files.go:63-85, 289`) |
| Another workspace's files or sessions | `registerGuarded` View or Steer; `resolveRepo`; `openDevelopmentArtifact` with its `authorize` run per chunk (cited per part) |
| GitHub repositories that are not a workspace's own; another member's GitHub sign-in | `Origin` match; a session PR only through `runRepoAuthority` and the recorded-PR filter, read with the caller's own sign-in (R1-j) |
| A check run not on the PR's head | Head check in the same call (R1-k) |
| Reads with a signed-out or switched GitHub account | `Credentials` on every call, no token or log cache (R1-j, R1-k) |
| GitHub and Linear tokens | Services exclude credential access from handlers (`internal/sshd/github.go:71`); job-log redirect followed without the token (R1-k) |
| Server log for non-super-admins; log values under keys not on the allow-list | `requireSuperAdmin` on every call; allow-list redaction on write (R1-i) |
| Any new read from an inbound connector, directly, through `assistant.ask`, through the conversation it resumes, or through a shell its turn left | Empty Scope (`internal/ops/ops.go:411`); unlisted method refused (`internal/sshd/connector_scope.go:113-123`); the three connector rules (P4, R1-c) |
| Any new read, card replay or name with the switch off | `accessTiers` lookup in `dispatch` and in `runParked` (§1.2) |
| A call without a card driven by read text | Outside-read mark, no launch replay in a marked conversation (P3, R1-c) |
| A read that changes state | Waking, snapshot, screenshot and refresh calls not reached or refused (P5) |

---

## 5. Release 1 proof on a private instance

**As run.** The proof is on a private, throwaway instance with made-up members `alice` (`super_admin`) and `bob` (`collaborator` of workspace `project`), at commit `b9c41f14d` for steps 1-5 and `53ba7f617` for the re-shot card pictures. The pictures are in #2741. Stand-ins:
- The Assistant is scripted (R1-b): no model chose the calls. The bridge, the tool socket, the approval cards and the server handlers are the real ones. Sessions run the `mock` agent in `busybox:1.36` containers.
- The option was turned on by passing the `serve` flag `--assistant-access` through a copy of the verification helper; the option-off run used the unmodified helper. The server reads `assistant-access` only as that flag or from the options file.

1. **Option off.** Alice's Assistant calls `aether_session_files` and `aether_server_state`: the bridge does not list them (`unknown tool`). `files.tree` and `server.disk` on the socket answer `method not found`, and the `allowed methods` list holds none of the access methods.
2. **Option on, files.** The tree leaves out `.env`; `config.txt` reads with its token masked as `[secret]`; reading `.env` answers `files.read: credential file: not read`, through the bridge and on the socket.
3. **Option on, server and team state.** Alice reads the version, disk use, the roster and the server log, and gets the real "nothing there" answers from settings, evidence, screens, captures, a long request and a pull request. Bob asks for the log and gets `server.log.tail: permission denied: this requires the super_admin role`.
4. **The mark-reviewed card.** On a session with a reported success the card shows `Mark session <id> ("<title>") … complete, which closes it`, with the report time; after approval the session is `completed` and `accepted`. On a teammate's unprotected session the card names its owner and asks even with auto-approval on. On a protected session the call is refused before any card until `acknowledge` is true; the card then shows, and after approval the server refuses and the session is unchanged.
5. **A session the member cannot view.** After bob's access to `project` is revoked, every read answers `store: not found` for alice's session and for a made-up id alike.

**Not shown on the instance**, with the test that covers each:
- A connector's turn after a read: the instance has no edge. `TestConnectorPromptIsRefusedOnAMarkedConversation`, `TestConnectorPromptQueuedBeforeAReadIsRefusedWhenSent`, `TestConnectorTurnCannotCallAccessReads` and `TestConnectorTurnRaisesNoMarkReviewedCard`.
- A real GitHub read: there is no GitHub sign-in. `TestPullRequestReadsThroughTheToolSocket`, with a fake GitHub.
- A picture reaching a model: no capture exists and no model runs. `TestCaptureImageMatchesItsMetadataOrIsRefused`, `TestPictureBytesAreOnlyInTheImageContent` and `TestImageForAnAgentWithoutPicturesIsATextFallback`.
- Release notes (R1-h): the server built from a checkout is a dev build and never dials (`internal/selfupdate/check.go:303`), and the skill sets `AETHER_NO_UPDATE_CHECK` (`.agents/skills/verify-cloudfield/SKILL.md:87`). `TestNotesAreFetchedOncePerTag` with `releasetest` covers it.
- Terminals, captures, the pull-request reads and the plan E.3 acceptance script: not driven on the instance.

---

## Deferred

Each read below is cut from Release 1 under P2 or P5. None has a surface in this release.

| Read | Why it waits |
|---|---|
| `files.diff` | A directory path diffs every file below it (`internal/gitengine/files.go:906-907`), credential files included; no per-file screen of patch text is built. `aether_session_changes` already reads a session's diff. |
| `run.evidence.patch` | A whole-tree diff of the packet (`internal/gitengine/evidence.go:249-250`), same reason. |
| `run.evidence.transcript` | A raw agent transcript (`internal/sshd/collaboration.go:564-568`): command output in it is not reliably screened. |
| `dev.browser.snapshot`, `dev.browser.inspect` | Both wake a released sandbox (`internal/scheduler/development.go:354`); a snapshot drops the node handles a person's Browser tab holds (`images/browser/session.mjs:135-139, 204`); inspect takes viewport coordinates (`internal/browser/validate.go:115-118`). |
| Taking a capture (`dev.terminal.screenshot`, `dev.browser.screenshot`) | One creates a browser companion (`internal/scheduler/development_artifact.go:333`), the other wakes a sandbox. |
| `workspace.environment.get` | Plain values and the setup script (`internal/sshd/environment.go:39-48`). Waits with config contents for a value scrubber. |
| `run.git.status` `remotes` and `output` | Remote URLs can carry a token in userinfo (`internal/runrepo/git.go:100-129`). |
| `server.update_status` with `refresh` | Moves the check schedule (`internal/serverupdate/check.go:418-430`). |
| Linear descriptions | No Linear query fetches them (`internal/linear/api/client.go:133-134, 150`); this release adds no Linear method. |
| Ahead/behind in git status | `run.git.status` has no such field (`internal/protocol/runrepo.go:90-107`). |
| `files.search` | The query runs over unscreened content: the match cap, `truncated` and match offsets answer questions about a secret whose line is screened (`internal/gitengine/files_search.go:369-378, 532-541`). Needs the screen inside the search walk. |
| `dev.terminal.output` `format: raw`, screen `lines`/`cells`, `dev.terminal.wait` `contains` | Bytes and single cells cannot be screened; `contains` tests unscreened text (`internal/ptyhost/observation.go:288-289`). |
| `launch.waiting.list` by `id` | By id the handler answers a super admin with any member's launch (`internal/sshd/launch_wait.go:199-202`); the socket refuses any param. |

## For the liaison

- **Decided:** terminal text, CI log tails and pictures stay in Release 1. The member's own session agents already send the same terminal content to the same model provider the member chose. The guide says plainly what is screened and what is not (R1-c), and the option is off by default in #2741.
- After any new read, auto-approval, rules and grants stay off for the rest of that conversation. After a server restart, #2741 counted every earlier conversation as marked; #2783 counts only a conversation that called one of these reads. Whether today's reads in `tiers` (session history, PR feedback) should set the same mark is your choice; doing so makes auto-approval inactive in nearly every conversation.
- The screen applies only to the reads this release adds. Whether today's reads in `tiers` (`run.git.diff` among them) get it is your choice.
- Connector turns get none of the new reads, and a connector cannot ask in a conversation that read session content (P4). A conversation that read before a server restart stays marked until the member starts a new one; one that read nothing is not marked. Offering reads to connectors later needs a connector scope decision.
- `capture.image` sits outside `dev.*` so the bridge's 64 KiB reply cap for development methods does not apply. The alternative is a paged read: about 80 calls for a 3.5 MiB picture.

## For plan v2

- A stricter screen for hosted teams.
- `files.search` with the screen inside the search walk.

## Open points for the reviewer

| # | Point | Pick | Why |
|---|---|---|---|
| OP-1 | Bridge learns the switch | Variable in the bridge's environment; the server refuses regardless | Smallest; the server-side refusal is the real gate |
| OP-2 | The option after switch-on | Decided: it stays as an admin off switch; removal is decided after the last release | A server admin can turn the reads off without a revert |
| OP-3 | New control methods live before the switch-on | Live for members under their own role checks | They grant nothing a member lacks; each is reviewed with a security pass |
| OP-4 | Screenshots (`take_*`) on read tier | Withdrawn: not reached (P5) | Taking a capture starts a browser companion or wakes a sandbox |
| OP-5 | GitHub reads server-side, not `gh` in the session | Server-side | Works without a sandbox; one path; existing rate-limit handling; credential verified per call |
| OP-6 | Credential for a PR named by number, and for a session PR | The caller's own sign-in | Least reach; `account` says whether the caller launched the session |
| OP-7 | Release notes source | GitHub release body, fetched and cached per tag | Covers past releases; signing notes into the manifest needs a pipeline change |
| OP-8 | Server log source | In-memory redacted ring | No journal permission needed; nothing unredacted is held |
| OP-9 | `.env.example` refused with `.env.*` | Refuse | Reuses the existing deny rule unchanged |
| OP-10 | `config.*` and `workspace.environment.get` | Not in Release 1 | No value scrubber exists today |
| OP-11 | No CLI commands for the new methods | Not in Release 1 | Keeps the release on the Assistant; CLI and dashboard surfaces come later |

## For the owner

- **How a read shows in the conversation.** Each read shows as a grouped tool row that counts what it read, such as `Read 3 session files · 1 failed`. A picture the Assistant looked at does **not** appear in the panel in Release 1; the row counts it as a session capture. One alternative: show a thumbnail in the row.
- **A new card.** It reads: `Mark session <id> ("<session title>") complete, which closes it; success reported 15 Dec 08:37:26 UTC`. The approval rules and auto-approval never pass it, and a ChatGPT or Claude connector never sees it.
- **More cards after a read.** Once a conversation has read files, screens, logs, GitHub or Linear, every action in it shows its card, even with auto-approval on.
- **New words in the guide.** A section "What it reads", with one row per area: files, terminals and browser, captures, server, pull requests, team, your settings, Linear. Also that only Claude Code passes a picture to its model and another agent gets the capture's details and a link; that after one of these reads returns text the Assistant asks before every action for the rest of the conversation; that connectors cannot ask in it; and the statement on what is screened (R1-c).
- **Connectors after a read.** ChatGPT or Claude cannot ask the Assistant in a conversation that has read session content; it answers with the reason, and a new conversation in Cloudfield lets it ask again.
- **Release 1 merged off.** Switching it on for everyone is #2783, a draft, and your decision, after the proof.

## What I could not establish from the code

- Whether each pinned agent CLI passes MCP image content from a tool result to its model. The proof on the instance did not show a picture reaching a model; only R1-f's first task, with a recording fake model endpoint, can show this.
- Each model's own image size and dimension limits. The bound of 3.5 MiB and 8,000 pixels is set in code.
- Where the GitHub release body is written in the release pipeline. The workflows I searched create no release notes.
- That the pinned adapters advertise `session/resume` or `session/load`; the scripted Assistant handles both and `session/new` (R1-b).
- Whether the slog default handler can be wrapped without changing the journal output format, which some operators may grep (R1-i).
