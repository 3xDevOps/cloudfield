# CLO-212 · Findings: an Assistant-first mobile app, and the Assistant it needs

Research for CLO-212 · main at 9d08a81a1 · 2026-12-14 · read-only; nothing here is built.

This is the short account. Each section links to the appendix file that holds the detail and every citation. Paths are repository-relative. "Not found" means the search found nothing in the code.

Appendix files:
[01 mobile build](appendix/01-mobile-build.md) ·
[02 phone screens, core](appendix/02-phone-screens-core.md) ·
[03 phone screens, rest](appendix/03-phone-screens-rest.md) ·
[04 Assistant today](appendix/04-assistant-today.md) ·
[05 connectors, autonomy, team](appendix/05-connectors-autonomy-team.md) ·
[06 access parity](appendix/06-access-parity.md) ·
[07 memory and the coordinating-agent gap](appendix/07-memory-and-liaison-gaps.md)

## In one page

- The Android app is one WebView on the web dashboard (`MainActivity.kt:57-58`). iOS has no native app; an iPhone uses the dashboard as a home-screen web app.
- The dashboard already has a phone layout: five bottom tabs, a full-screen session, 391 documented rows of controls (some overlap). The Assistant is a tab, not the home.
- The Assistant is one conversation per member, stored on the server. It speaks only after a person's prompt. Nothing wakes it.
- It has 40 tools. 29 are shared with the ChatGPT/Claude connector, which is a different thing: the connector's own model calls the tools, with no Cloudfield card.
- A person's call passes without a tap only through a grant, a rule or auto-approval. Only `answer.questions` is a released grant.
- The wake pipeline is built up to its last step. Nothing consumes a closed batch of events.
- A team cannot add a tool such as Jira. The Assistant's tool list is fixed in Go.
- Of 323 member methods, the Assistant reaches 61. 262 are out of reach: 87 could open on a card, 79 as reads, 58 should stay person-only.
- Memory is spread over 21 stores listed in one table. The knowledge layer is merged but off by default per workspace, and the Assistant cannot read it.
- Against an outside coordinating agent, the Assistant does 0 of 11 jobs fully. The acceptance day passes 1 step of 16 scored, 4 in part.
- The CLO-177 picture-decision train (open drafts) is the nearest thing to a phone home for decisions.

## Mobile today

Detail: [01](appendix/01-mobile-build.md).

**How it is built.**
- One Kotlin app, 4,152 lines in 20 files, with 1,464 lines of tests (01 §1.1). Four dependencies; no Play services, Firebase or Compose.
- Everything after connecting is the web dashboard in a WebView. Native code does connection, security gates, push, update notices and system integration.
- Two modes (`Prefs.kt:27-33`): `TAILSCALE` loads the server's own HTTPS dashboard; `EDGE` loads `http://127.0.0.1:<port>` served by the Go CLI that the APK carries as `libaether.so` (`Gateway.kt:204-206`).
- The only JS-to-native seam is `window.AetherAndroid`, carrying push `state`, `enable`, `disable` (`PushBridge.kt:19`, `:73`).

**What ships for Android.**
- Two APKs from one source, `ai.cloudfield.android` and `io.aether.android`, plus one `.aab` (`Makefile:433-439`).
- Distribution is GitHub release assets. Nothing uploads the `.aab` to Google Play (`android/listing/README.md:3-5`); F-Droid: not found.
- Deep links `run`, `join`, `claim`; a text share target; a file picker; microphone permission for the page (01 §1.3).

**What an iPhone gets.**
- Nothing native. The plan decided: "Build a native iOS shell only if real use shows that web push is not enough" (`engineering/plans/2026-11-03-mobile.md:21-23`).
- The dashboard as a Safari home-screen web app: manifest, `apple-touch-icon`, standalone display (`web/src/app/manifest.ts:16-43`, `web/src/app/layout.tsx:14-24`).
- Limits: iOS 16.4 or later and home-screen launch for push; no notification actions; badge only while open; no offline mode; no Edge mode (`docs/networking.md:355-369`).

**Push.**
- Web Push for browsers and a UnifiedPush distributor (ntfy) for Android. No FCM, no APNs (01 §4).
- The server will not post to a non-public address, so a tailnet-only ntfy fails (`internal/push/webpush.go:280-305`).
- Android Decline from a notification works only in Tailscale mode on Android 12 or later (`Notifications.kt:115-132`).

**Voice.**
- Dictation is server-side, English only (Parakeet), off until an admin runs `sudo cloudfield-server dictation install` (`docs/dictation.md:8-17`).
- The page records; the shell only grants the microphone permission (`AudioCapture.kt:10-14`). No test runs dictation in a WebView; iPhone behaviour is not documented. No voice out (04 §8).

**The dashboard's shape and size.**
- Next.js 16 static export, React 19, Zustand; no Next router. The URL query is the router (`?run=`, `?page=`, `?assistant=1&card=`) (01 §7).
- 126,462 non-test lines in 704 files, 100,347 test lines. 40 files branch on phone width. 31 phone Playwright specs.
- Phone is 767px or less (`web/src/lib/breakpoints.ts:3-9`).
- A new shell can host the dashboard only from a gateway origin or by loading the server's URL. No API client package exists outside the bundle.

## Every screen on a phone today

Detail: [02](appendix/02-phone-screens-core.md) (core) and [03](appendix/03-phone-screens-rest.md) (rest). 212 rows in 02, 179 in 03. The launch sheet appears in both, in summary (02) and in full (03).

**Navigation map.**

```
Empty address            Needs you (the phone's home)
?run=<id>                Run screen, full screen, no tab bar
?page=board              Home (board), from More
?assistant[&card=<id>]   Assistant sheet over the current screen
?new=1&prompt=..         New session sheet, text filled, never launched

Bottom tab bar: Needs you | Sessions | New | Assistant | More
  More drawer: workspace switcher; Home, Agents, Environment, Files, Memory,
               Knowledge, Templates, Insights, Activity, Linear (by capability);
               Manage workspaces, Members, Settings; account menu
Run tabs: Chat | Terminal | Changes; More menu: Trace, Files, Browser, details,
          side questions, commands
```

**One row per area.**

| Area | Features | Detail |
|---|---|---|
| Shell, navigation, connection and update banners | 32 | [02 §2](appendix/02-phone-screens-core.md) |
| Needs you | 16 | [02 §3](appendix/02-phone-screens-core.md) |
| Sessions, Overview, Home board, Lanes, Activity | 33 | [02 §4](appendix/02-phone-screens-core.md) |
| Run screen (header, chat, composer, requests) and multiplayer | 50 | [02 §5](appendix/02-phone-screens-core.md) |
| Terminal, Changes, Files, Browser, Trace | 37 | [02 §6](appendix/02-phone-screens-core.md) |
| Assistant (25), Launch summary (8), Dictation and ownership marks (11) | 44 | [02 §7-10](appendix/02-phone-screens-core.md) |
| More drawer (10), command palette (8), templates (7), launching in full (32) | 57 | [03 R-NAV, R-PAL, R-TPL, R-LCH](appendix/03-phone-screens-rest.md) |
| Settings (14 categories) | 30 | [03 R-SET](appendix/03-phone-screens-rest.md) |
| Agents (13), Environment (5), Workspaces (12), Members and Sign-ins (14) | 44 | [03 R-AGT, R-ENV, R-WS, R-MBR](appendix/03-phone-screens-rest.md) |
| Knowledge (4), team memory (7), Insights (9), Activity feed (5), Linear (5) | 30 | [03 R-KNW, R-MEM, R-INS, R-ACT, R-LIN](appendix/03-phone-screens-rest.md) |
| Onboarding and sign-in screen (10), update banners and system components (8) | 18 | [03 R-ONB, R-UPD](appendix/03-phone-screens-rest.md) |

**Desktop-only today** (hidden or disabled under 768px; [02 §12](appendix/02-phone-screens-core.md), [03](appendix/03-phone-screens-rest.md)).
- Tiles, dock, drag, side-by-side runs, open to the side, row right-click menu, run hover details (`tile-area.tsx`, `sidebar-runs.tsx:475`).
- The desktop sidebar and header, the docked and floating Assistant, the notes rail, the board List tab, the always-visible diff file list (`file-list.tsx:64`), quick "Launch again" (`new-run-button.tsx:59-111`).
- Files Download, Collapse all, Upload folder and drag; the PR Checks button in Details.
- On a hosted phone: Settings "This computer" rows, Link local repository, Create workspace from a local clone, Forward port, "Choose folder". Window controls need the desktop bridge.

**Not in the dashboard at all** (corrected list, [03](appendix/03-phone-screens-rest.md)).
- Install, uninstall, the install script, host and VM prerequisites, XFS moves (`docs/install.md`); quickstart "Starting over"; running `cfd gui` and its HTTP and WebSocket contract (`docs/local-gateway.md`).
- Running an edge: DNS, nginx, relays, operator commands, account deletion, console recovery (`docs/edge.md:1204`, `docs/edge-retire.md`); choosing a network route (`docs/networking.md`).
- The in-container MCP server and mailbox integration (`docs/mcp-bridge.md`, `docs/harness-integration.md`); registering an unsupported agent's integration; `cloudfield-server host join` (`docs/machines.md`, named as text at `hosts.tsx:75`).
- Security, privacy and notices: no in-app policy or licence screen.
- Upgrading is not on this list: Settings > Server has Version, Update, Release channel and Automatic updates.

## The Assistant today

Detail: [04](appendix/04-assistant-today.md).

**What it is.**
- An Enhanced (ACP) session of a vendor coding agent, one per member (`internal/assistant/assistant.go:1-3`). Claude Code first, then Codex (`agents.go:12`).
- It has its own sign-in, stored in `<data>/assistant/<member>/home`, checked on every start (`docs/assistant.md:101-118`). It runs in its own container or VM, not in the member's environment.
- Usage bills the vendor account it signed in with. No Cloudfield metering exists for its turns.
- "Use the Assistant" is a per-member switch, on by default. Off removes the surface everywhere in the dashboard (`docs/assistant.md:147-160`). Collaborators and admins only.

**Conversation model.**
- One conversation per member across all workspaces. No threads. No sharing (`docs/assistant.md:809`, `:896`).
- The transcript lives in `<data>/assistant/<member>/items.jsonl`; every dashboard streams the same log.
- A turn ends by stopping the adapter and starting the next in a fresh container; the agent's session files carry the context (`queue.go:349-368`).
- **New conversation**, and any agent switch, delete the transcript (`assistant.go:795-833`, `:487-494`). Nothing bounds or compacts the log.
- Temporary chat only stops preference reads and saves; the transcript is kept.

**Tools.**
- 40 tools: 19 read, 4 reversible, 17 confirmed.
- 35 on the connector. 29 shared. 11 Assistant-only. 6 connector-only.

**Cards and confirmation.**
- The model writes Markdown only. Every card is built from server records or tool calls.
- A confirmed call passes through, in order: a grant, an approval rule, auto-approval; otherwise a card (`internal/assistant/confirm.go:43-53`).
- A dashboard turn waits 10 minutes for a card. A connector turn parks it for 24 hours (`card.go:27-32`).
- A late approval runs once, is written into the conversation and does not wake the model (`card.go:590-645`).

**Proactivity.**
- It cannot speak first. Only the dashboard's `assistant.prompt` and the connector's `assistant.ask` queue a turn (`internal/sshd/assistant.go:132`, `assistant_ask.go:255`).
- The server writes model-free lines into the conversation: watch notices, late-approval outcomes, warnings (`notice.go:36-82`).
- Pushes for session needs come straight from `internal/push`, not from the model.

**Inputs.**
- Text only. Images are refused: "The Assistant takes text only" (`web/src/components/assistant/composer.tsx:159`).
- Voice in via server dictation; voice out not found. Slash commands and mentions not found.

## The connector is not the Assistant

Checked assumption: "the in-app Assistant is the same one the connector serves, with the same tools". It is wrong in three ways ([04 §3](appendix/04-assistant-today.md)).

| Difference | Connector | In-app Assistant |
|---|---|---|
| Who decides | ChatGPT's or Claude's own model calls the ops as the member. Only `aether_ask_assistant` reaches the Assistant: it waits 25 s and returns at most 4 KiB (`assistant_ask.go:26`, `assistant/connector.go:29-30`) | Cloudfield's own agent session |
| Tools | 35, in a 15,000-byte budget with 16 bytes left | 40, with no budget |
| Authority | Writes have no Cloudfield card; the host asks its own user. Can mark a result reviewed and set `always` on a permission. Can answer owner questions with write or control scope | Writes raise a card unless a grant, rule or auto-approval passes them. Cannot pass `always`, cannot mark reviewed, answers owner questions only under a grant |

Both surfaces use one registry, `internal/ops`, with a connector `Scope` and an Assistant `Tier` set separately (`internal/ops/ops.go:184-202`, `:410-417`). The dashboard can do what the connector does and more through its own RPCs.

## Tools a team uses

Detail: [05 Topic 1](appendix/05-connectors-autonomy-team.md). The code says "connector" for one direction only. This report says **inbound connector** (ChatGPT or Claude drives Cloudfield) and **integration** (Cloudfield calls a service).

| Tool | Who connects | Where the sign-in lives | What the Assistant can do |
|---|---|---|---|
| Inbound connector (ChatGPT, Claude) | Each member, per device, with a pairing code (`authorize.go:320-362`) | Hashed tokens in the `connectors` table (`internal/store/connector.go:65-70`) | Nothing; it is a separate surface |
| Linear | Each member, with a personal API key | One file per member, `<data>/linear/<member-id>.key`, outside the database, never mounted into a session (`internal/linear/api/keys.go:21-33`) | Nothing. It can pass a `linear_issue_url` on a launch (`internal/ops/write.go:53`). No `linear.*` method is in its tier map. The API client is read-only |
| Slack | An admin installs once (`sudo cfd-server slack setup`); each member links their own account | Two server-wide token files under `<data>/slack/`; a `SlackLink` row per member | Nothing. Slack DMs a run's owner what Web Push sends; a reply becomes `run.inject` as the member |
| GitHub | An admin in the dashboard (`gh auth login --web`); any member through their own `gh` | `~/.config/gh/hosts.yml` in each member's home | Reads PR status, feedback, evidence. Creates and merges a PR on a card, as the session's account member (`runrepo.go:113-141`) |
| Anything else (Jira, others) | No one | None | Nothing |

**Why a team cannot add a tool today** ([05 §1c](appendix/05-connectors-autonomy-team.md)).
1. The Assistant gets one MCP server, `aether`, fixed in code (`assistant.go:617-619`).
2. The tool socket refuses any method missing from the Go map `tiers` (`tools.go:42-44`, `:239-244`).
3. The Assistant's home is wiped at every start except sign-in files, which also removes agent settings and MCP config (`internal/scheduler/assistant_home.go:20-31`).
4. Its working directory and policy are read-only (`assistant_container.go:26-55`).
5. No credentials are mounted into it (`assistant_container.go:195-198`).

The shell inside the Assistant container is not a supported path: its calls raise no card and write no audit row (`internal/sshd/audit.go:135-157`). A team can delegate to a session instead: add a workspace secret, give the agent a Jira MCP server, ask the Assistant to launch it. That works, costs a sandbox per call, and the secret is available to every session in the workspace (`docs/security.md:34`).

## Deciding alone

Detail: [05 Topic 2](appendix/05-connectors-autonomy-team.md).

**What passes without a tap today.**
- All reads. Reversible calls: pause, resume, `remember`, `watch.create`/`update` (`tools.go:80-81`, `:103`, `:109-110`).
- Reopening an ended session, and a watch that relays into sessions, are promoted to a card (`tools.go:261-296`).
- A confirmed call passes in three ways, in this order (`confirm.go:43-53`):
  1. **Grant.** Member x workspace, versioned, with expiry, an admin ceiling and a Pause. It passes only when the capability is held, the ceiling allows it, a turn is running and the session is the member's own (`decide.go:205-305`). Only `answer.questions` is released; `observe` gates nothing (`decide.go:125-134`).
  2. **Approval rule.** Made by a person clicking **Always approve this kind**. Covers launch, inject, kill and env.save only, never another member's session (`rules.go:100-106`).
  3. **Auto-approval.** A per-member switch, off by default, same four methods.
- Never passed without a tap: the restricted list (template launch, env save, launch defaults, protect, handoff, adopt, memory pin, remember, forget, discard), `memory.add`, anything on another member's session, any call no running turn vouches for (`decide.go:96-103`, `:209`; `confirm.go:51-52`).
- Session tool permissions (Always allow) are a separate system. The Assistant may not set it (`internal/sshd/auto_allow.go:35-37`).

**The wake pipeline.** An event cannot wake the Assistant.

| Stage | State | Source |
|---|---|---|
| Record | Built | `internal/coord/questions.go:153`, `internal/assistant/card.go:556` |
| Route | Built | `internal/memberevent/policy.go:43-60` |
| Batch | Built (2 min blocking, 10 min otherwise) | `internal/store/wake_batch.go:17-22` |
| Follow | Built | `internal/watch/grant_follow.go:16-34` |
| Prepare | Built, never called: `BuildStatePack` has no production caller | `internal/assistant/statepack.go:48` |
| Start a turn | Missing: `Service.Prompt` has two callers, the dashboard and the connector | `internal/assistant/queue.go:83` |
| Authority for a wake turn | Missing: `grant.Decide` needs a running origin and nothing makes one | `internal/grant/decide.go:39-46`, `:181` |
| Wake budget | Missing: planned 100 per 24 h; `Grant` has no budget field | `internal/store/delegate_grant.go:78-93` |
| Stored reason and evidence | Missing | none |
| "Handled for you" and Overrule | Missing in `web/src` | none |

**What is recorded.**
- Every pass is written to the transcript before it runs; one that cannot be recorded does not run (`confirm.go:52-53`).
- Audit rows carry `Approval`, `GrantID`, `GrantVersion`, `CardID` (`internal/store/audit.go:37-56`). A grant pass names the grant version.
- An Assistant answer is not a typed actor: `AnsweredBy` is the member. The Assistant shows only in `AnsweredThrough` text, a `delegate_actions` row and `via=assistant` on audit (`question_answer.go:170-196`).
- Nothing stores the reason or the evidence behind a decision.

## Team

Detail: [05 Topic 3](appendix/05-connectors-autonomy-team.md).

**Whose Assistant.** One per member: own sandbox, sign-in, conversation, settings, rules, grants, preferences (`assistant.go:129`, `:231-239`). No team Assistant, no shared conversation. No session can address the Assistant.

**What member A's Assistant may do to member B's session.** It uses the same handlers as A, with `permissions.Check` on every call (`internal/sshd/guard.go:92-146`). It is never wider than A.

| On B's session | A by hand | A's Assistant |
|---|---|---|
| Read state, history, reports | Yes, if A reaches the workspace | Same |
| Message | Yes; held 45 s if someone controls | Always a card |
| Pause or resume an open session | Yes | Reversible tier (`tools.go:80-81`); the plan puts it behind a card |
| Stop, close, archive, switch mode | With `Kill` or `Steer` | Always a card |
| Take control (lease) | Yes | Never (`internal/sshd/local.go:49-55`) |
| Answer B's owner question | Only if A holds control | No; A is not the recipient (`question_answer.go:240-259`) |
| Decide B's permission request | Yes if A steers | Card, only when nobody holds control |
| Handoff, protect | Owner or admin | Card; on the restricted list |
| Set Always allow | Yes if A steers | Never (`auto_allow.go:35-37`) |

**Who is steering.** The wire carries owner, controller, last controller and launched-by (`internal/protocol/wire.go:18-20`, `:62`, `:128-134`). The Assistant's session rows drop all of them (`internal/ops/read.go:169-182`). It cannot say who owns or steers a session.

**Team notes.** The Assistant can search notes, and add or pin one on a card; pin always needs a card and reaches every new session's brief. No remove tool. A note it adds is stored as the member's own; only the audit row says otherwise (`internal/memory/memory.go:97-100`).

**Agent message layer.** The Assistant has no send, ask, inbox or report tool. It can list messages read-only. It reaches a session by `run.inject` or `run.room.post` (both on a card) or a watch's `relay_to`. A person-style message cancels the session's waits.

**Roles.** viewer, collaborator, admin, super admin (`internal/domain/domain.go:478-489`). The Assistant reaches no settings, access, role, integration or server method.

## Access

Detail: [06](appendix/06-access-parity.md). Counts come from a dump of the one control-channel registry (`internal/sshd/control.go:349-361`).

| Measure | Count |
|---|---|
| Member control-channel methods | 323 |
| On the Assistant's tool socket (`tiers`) | 66 = 61 member methods + 5 Assistant-only |
| Of the 61: read / reversible / confirmed | 35 / 4 / 22 |
| Methods a connector may call | 63 |
| **Member methods the Assistant cannot reach** | **262** |
| ... open on a card | 87 |
| ... open as a read | 79 |
| ... keep person-only | 58 |
| ... not applicable | 34 |
| ... already covered by Assistant-only methods | 4 |

The boundary is `tiers`, not the tool list: the socket refuses any method missing from `tiers` (`tools.go:238-244`).

**Ten important unreachable actions.**
1. Read a session's files: `files.tree`, `read`, `find`, `search`, `diff` (read).
2. Read evidence packets, patches and transcripts: `run.evidence.get`, `patch`, `transcript` (read).
3. See a session's captures: `dev.artifact.get` needs a new image-returning op (read).
4. Mark a result reviewed: `run.review`. The connector has it, the Assistant does not (card).
5. Stop a turn without a lease: `run.interrupt` (card).
6. Change a session's model or effort: `run.option.set` (card).
7. Read server capacity, disk, load, update state: `server.capacity`, `server.disk`, `system.stats`, `server.update_status` (read).
8. Read Linear issues: `linear.issues`, `linear.issue` (read).
9. Know who is online: `presence.roster` (read).
10. Read past questions and waiting launches: `question.history`, `launch.waiting.list` (read).

**No product method at all** ([06 §3](appendix/06-access-parity.md)).
- Server logs. `cloudfield logs` prints a session's output, not the server's (`cmd/aether/logs.go:20-28`).
- A release's notes text. Only `notes_url`.
- The merge queue's entries and order. Only per-PR state.
- A CI job's log. `RunPRCheck` has name, status, conclusion, URL (`protocol/runrepo.go:313-317`).
- A PR's file list and size, for a PR not made from a session.
- Capture picture bytes in any op; they come only over HTTP (`webgate/gateway.go:112`).

**Keep person-only (58 methods and 2 fields), with the reason.**

| Group | Why |
|---|---|
| The Assistant's own authority: `grant.set`, `ceiling.set`, `delegate.resume`, `assistant.settings`, `assistant.confirm`, `run.adopt`, `budget.set`, child and run limits | They widen what it does unasked, or approve itself |
| Answering for a person: `run.auto_allow.set` (on), `member.permission_prompts.set` | Always allow answers for a person |
| Raw credentials and sign-in: `agent.login.*` sign-in steps, `linear.connect`, `github.*` sign-in, `connector.code`, sign-ins export and import, `home.*` | Keys, tokens and sign-in files |
| Giving people use of a credential: `account.share`, `agent.login.share` (on) | Teammates run on a paid login |
| Who may act on the server: workspace access grant, owner set, invitations, `member.role`, `member.remove`, `steer_others` | Authorization changes for people |
| How people sign in: device revoke, identity link and remove, merges | One wrong call locks a person out |
| The server's code, releases and host: `server.update`, release channel, auto-update, `server.sysbox.install`, edge claim, `host.*` | Replaces the code that enforces its limits; root on the host |

## Memory

Detail: [07 Part 1](appendix/07-memory-and-liaison-gaps.md).

**Stores that exist.** Team memory notes; a note-to-brief for coding sessions; private preferences; preference tombstones; the Assistant conversation and queue rows; cards and action history; approval rules; grants; `delegate_actions`; member events and wake batches; audit; launch defaults; watches; session work records; past questions; portable export; sign-ins export. The Assistant's home is wiped each turn and auto-memory is off, so the agent keeps no file of its own (`assistant_host.go:52`). It gets no brief and no preferences by default; it must call `aether_my_preferences`.

**The knowledge layer.**
- A versioned, workspace-scoped store of rules and directives, delivered to coding sessions as a context pack that replaces the brief (`engineering/knowledge.md:1-54`).
- 15 Release 1 pull requests are merged, from #1877 to #2700. Not built: C1 (Assistant and connector ops for `knowledge.*`), D3 to D8, U2b (the tab that switches Release 1 on).
- The Assistant reads and writes nothing in it. It never receives a context pack.
- Every item is readable by every member of the workspace, so it cannot hold private Assistant memory (`engineering/knowledge.md:89-91`).
- **The switch.** `domain.Workspace.Knowledge`, default off (`internal/domain/domain.go:512-514`; migration v137). Only a workspace admin flips it, by `POST /api/v1/workspace.settings` with `"knowledge":true` (`internal/sshd/settings.go:22`, `:155`). No CLI flag and no dashboard control. Docs call it "Developer nightly only" (`docs/knowledge.md:3-5`).
- Why off: "each release stays off until its last pull request turns it on" (`knowledge-layer.md:53-58`); the repository holds no text on why work stopped after #2369.

**The nine memory layers of the accepted plan.**

| # | Layer | Today |
|---|---|---|
| 1 | Standing words, dated, with reason | Partly: verbatim and dated; no reason, no "until", no version |
| 2 | Decisions made | Partly: team notes; past questions unreadable by the model |
| 3 | Lessons | Missing for the Assistant |
| 4 | Live board each round | Exists as server state, not delivered as memory |
| 5 | Append-only journal | Partly: `items.jsonl` is deleted by New conversation |
| 6 | Playbooks | Partly: templates (launch only); knowledge rules off and unreadable |
| 7 | Private security notes | Missing |
| 8 | Sourced facts, superseded not deleted | Partly: preferences are overwritten in place |
| 9 | Monthly compaction | Missing: `last_used_at` exists, nothing lists stale entries |

## Can the Assistant replace an outside coordinating agent today?

Detail: [07 Parts 2 and 3](appendix/07-memory-and-liaison-gaps.md). No. Of 11 jobs, 0 are YES, 8 are PARTLY and 3 are NO.

| # | Job | Today | What is missing |
|---|---|---|---|
| 1 | Intake | NO | No tracker method; no ticket shape or risk tier anywhere |
| 2 | Launch | PARTLY | No effort, branch or prompts; ticket text is copied by the model; nothing writes the run id back |
| 3 | Rounds | NO | Nothing wakes the model; detectors for quiet turns, stale waits, idle failures missing |
| 4 | Decides | PARTLY | Answers owner questions only under a grant in a person-started turn; no "changes what users see" flag; picture questions refused |
| 5 | Check results | PARTLY | No capture pictures, PR size, CI log, repo-wide merge queue or release read |
| 6 | One page of what matters, with pictures | PARTLY | The model writes Markdown only; it cannot file its own question to its member |
| 7 | Keeps the tracker current | NO | No tracker write |
| 8 | Works inside written authority | PARTLY | Grant versions keep no words or reason; the model cannot read its authority |
| 9 | Memory in layers | PARTLY | See the nine layers above |
| 10 | Survives restarts | PARTLY | Nothing re-injects rules or board; New conversation erases the transcript |
| 11 | Reads the server itself | PARTLY | Reads version, sandbox, disk; capacity, load, update state and logs not offered |

The server already detects three stalls without a model: `owed-wake`, `ready-not-queued`, `message-behind-turn` (`internal/domain/domain.go:199-208`). Silent agents, stale waits and turns ended without a report raise no event.

**Acceptance script on today's code** (17 steps on a private instance with a fake tracker, mock leads and a fake GitHub; [07 Part 3](appendix/07-memory-and-liaison-gaps.md)).
- 1 passes: step 13, a declined card is not retried.
- 4 pass in part: steps 4, 7, 8, 10.
- 11 fail: steps 1, 2, 3, 6, 9, 11, 12, 14, 15, 16, 17.
- Step 5, a restart, is setup and is not scored.

## Corrections to earlier research

**CLO-174 (pinned at `7bdc48a5`)**, checked at HEAD ([04 §0](appendix/04-assistant-today.md)).
- Tool count is 40, not 39. `aether_discard_checkout` arrived in #2606 (`internal/ops/act.go:56`).
- Plan paths moved from `docs/plans/` to `engineering/plans/` (#2690, #2698).
- `aether_get_session` now reports `sandbox` and `disk` (`internal/ops/read.go:486-530`); pause says the sandbox goes after 48 hours (`write.go:126`).
- The CLO-177 train did not exist. It is open drafts.
- Still true: `BuildStatePack` has no production caller; the Assistant instructions still say it runs "in your environment".
- CLO-174 said the knowledge plan "says nothing is built". The plan's status line still says so (`engineering/plans/2026-12-04-knowledge-layer.md:3`), but 15 Release 1 pull requests are merged.

**The brief's PR numbers** ([04 §6](appendix/04-assistant-today.md)).
- #2708 is the checkout-recording change (1b-ii). The brief's "ask for new pictures" is #2714.
- #2703 (CLI and MCP flags for pictures; refuses the Assistant a picture question) and #2706 (`question.pictures.request`) are not in the brief.
- All are open drafts; the last, #2724, switches `PictureQuestions` on after 16 others.

**Within this report.**
- The acceptance tally in 07 was corrected to 1 pass, 4 partly, 11 fail.
- The phone manifest is generated by `web/src/app/manifest.ts:16-43`; 02 §13 said it was not found.

## Found on the way

Faults outside this ticket's goal that are the same on main. No issues were opened.

- The connector consent page says "every member can read every run on this server" (`internal/connector/authorize.go:643`); the guide says a connector reads only the workspaces the member reaches (`docs/connectors.md:355-358`).
- The knowledge-layer plan's status line says "Nothing here is built" (`engineering/plans/2026-12-04-knowledge-layer.md:3`) while 15 of its pull requests are merged.
- Sign-in dialogs hard-code `aether link` and `cloudfield member merge` instead of the configured command name (`web/src/routes/members/sign-ins.tsx:260`, `:352`).
- The Workspaces page says "The sidebar shows one workspace at a time" (`web/src/routes/workspaces/index.tsx:104`); a phone has no sidebar.
- Settings > Subsessions points to "Options" in the launch dialog; the phone label is "More options" (`web/src/routes/settings/children.tsx:18`).
- Assistant instructions and guide say it runs in the member's environment (`internal/assistant/instructions.md:3-5`, `docs/assistant.md:340-342`); it runs in its own container.
- The error and not-found buttons in `components/missing-run.tsx` say "Back to board" and are not phone-aware.
- Kotlin comments cite `docs/dashboard-frontend.md` (`MainActivity.kt:441`); the file is now `engineering/dashboard-frontend.md`.
