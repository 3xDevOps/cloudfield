# T3 Code: several machines, read from its source

Collector 08 for `docs/plans/2026-11-27-multi-machine.md`. Follows
[COLLECTOR-RULES.md](COLLECTOR-RULES.md). Source read on 2026-12-03:
`https://github.com/pingdotgg/t3code` at commit
`dfba2c3b056816d0817fc9bfa2203689fa6b4469` (committed 2026-12-02), shallow
clone, read only, nothing built or run. This is the commit the earlier reader
named. Every claim ends with `path:line` in that repository at that commit.
"doc" marks a claim that rests on the project's own documentation and not on
code.

Marks: **Design** is what the code or docs say the system does. There are no
**Measured** results: nothing was run. **Not established** names what was
searched for and not found.

T3 Code's words: an *environment* is one running server and the machine it
owns; a *client* is a web, desktop or mobile UI; a *thread* is a durable
conversation; a *provider* is the agent runtime (Claude Code, Codex).
`docs/internals/00_glossary.md:10-15,35`

Sections: (1) what runs where, (2) state, (3) client and several machines,
(4) who dials whom, (5) provider logins, (6) a machine or link goes away,
(7) placement by load, (8) moving work, (9) stream resume, (10) a route must
answer as the expected server, then the earlier reader's claims and "For the
plan".

---

## 1. What runs on each machine

- **Design** (doc) An environment is "One running server and the machine, credentials, workspace access, and state it owns." `docs/internals/00_glossary.md:10`
- **Design** (doc) The server "Owns provider processes, terminals, Git, checkpoints, durable state, and project files." `docs/internals/01_architecture.md:10-11`
- **Design** (doc) Execution stays "in the environment that owns the workspace"; clients control it over authenticated RPC, and the desktop app bundles a server. `docs/internals/01_architecture.md:3-6`
- **Design** (doc) Direct access, Tailscale, SSH and T3 Connect "change how the client reaches the server; they do not introduce a different execution model." `docs/internals/05_remote.md:3-5`
- **Design** For an SSH host the desktop app's launcher script runs a `t3` of the same version already installed on the remote machine, or else unpacks a release archive under `$HOME/.t3/runtime/versions/<version>` there; a server is started with `serve`, so the remote machine also runs a full server. `packages/ssh/src/tunnel.ts:492-507,571,1035`
- **Design** (doc) SSH cleanup stops a remote server only if the launcher started it; one found already running survives the client's disconnect. `docs/internals/05_remote.md:74-75`
- **Not established:** a machine role that runs only agent sandboxes or VMs under another machine's server. Searched `docs/internals/*.md` and `apps/server/src` directory names for a host/worker role; every multi-machine path read (`packages/client-runtime/src/connection/`, `apps/server/src/peer/`) addresses a full environment by `environmentId`.

## 2. Where state lives

- **Design** Each server's database is one SQLite file in its own state directory: `dbPath = join(stateDir, "statev2.sqlite")`. `apps/server/src/config.ts:150-154`
- **Design** The server's secrets directory is under the same state directory. `apps/server/src/config.ts:179`
- **Design** (doc) "Each environment ... keeps independent SQLite state, signing keys, and revocation state." The sentence sits in the section on the reusable development credential. `docs/internals/04_environment-auth.md:141-142`
- **Design** (doc) Events, projections, command receipts and outbox effects are committed in one database transaction on the server that owns the thread. `docs/internals/01_architecture.md:35-37`
- **Design** (doc) "The environment issues its own sessions and enforces their capabilities"; a relay token "is never an environment login." `docs/internals/04_environment-auth.md:3-5`
- **Design** (doc) Client preferences live in the client; environment defaults live on their owning server; "An unavailable settings target must never fall back to another environment." `docs/internals/01_architecture.md:25-28`
- **Design** (doc) A project is "An environment-local workspace record rooted at a directory." `docs/internals/00_glossary.md:12`
- **Design** A peer link (section 4) is a row in the linking server's own table `peer_environment_links`, with its token in that server's secret store. `apps/server/src/peer/PeerLinks.ts:574-601`
- **Not established:** a database shared by two environments, or replication between them. Searched `apps/server/src/peer/*.ts` and `apps/server/src/config.ts`; the only cross-environment writes found are MCP tool calls (section 4) and the thread import (section 8).

## 3. How a client reaches and combines several machines

- **Design** (doc) "Each connection joins a client to one environment over HTTP and WebSocket." `docs/internals/05_remote.md:3`
- **Design** (doc) Web, desktop and mobile share "one connection owner per environment" in `packages/client-runtime`. `docs/internals/09_connection-runtime.md:3-5`
- **Design** The client's registry holds a map from environment id to catalog entry; connections are scoped per environment. `packages/client-runtime/src/connection/registry.ts:289`
- **Design** (doc) "The hosted web app stores its connection catalog in the browser and connects directly to each environment without proxying traffic." `docs/internals/05_remote.md:50-51`
- **Design** (doc) Repository identity can correlate clones across environments, "but work never silently crosses environments." `docs/internals/05_remote.md:9-11`
- **Design** (doc) "All environments" in settings is "an explicit bulk edit of currently connected servers, not a durable global default or sync promise." `docs/internals/01_architecture.md:27-28`
- **Design** (doc) A hosted service exists (T3 Connect): its relay "manages environment links, bootstrap credentials, and managed tunnel allocations", and regular HTTP and WebSocket traffic goes from clients to the environment's tunnel hostname; "the relay Worker is not in the data path." `docs/internals/06_t3-connect.md:3-5`
- **Design** (doc) The one forwarded exception is automation webhooks, which the relay can also hold while the environment is offline. `docs/internals/06_t3-connect.md:7-12`
- **Design** (doc) With T3 Connect, traffic travels over a Cloudflare tunnel run by `cloudflared` on the user's machine. `docs/user/faq.md:66`
- **Design** (doc) One host can have several routes (LAN, Tailscale, VPN, public URL, SSH, T3 Connect); the client connects over the fastest working one and switches back to a higher-priority route later; on Android, connections follow the saved order. `docs/user/remote-access.md:30`
- **Not established:** a central store of threads or a central scheduler. Searched `infra/`, `apps/server`, `apps/mobile` and `apps/desktop` for `loadBalanc|chooseLoadBalanced` (one hit, a desktop client-settings test) and read `docs/internals/06_t3-connect.md`; the relay is described only as a broker of links, credentials and tunnels.

## 4. Who dials whom and what authenticates it

Client to server:

- **Design** (doc) Pairing delegates a set of scopes; exchanging a bootstrap credential can narrow a grant, never widen it. `docs/internals/04_environment-auth.md:10-11`
- **Design** (doc) A successful socket handshake grants no extra authority: every RPC declares and checks its required scope. `docs/internals/04_environment-auth.md:28-31`
- **Design** (doc) Through T3 Connect, the relay asks the environment to mint a one-time bootstrap credential bound to the client's DPoP key; the client redeems it with the environment directly and "The relay never sees session tokens". `docs/internals/06_t3-connect.md:18-21`
- **Design** (doc) "DPoP protects an honest exchange, not a compromised relay signing key"; a setting moves trust to approved device keys. `docs/internals/06_t3-connect.md:27-30`

Server to server ("peer links"):

- **Design** Peer links exist. Linking "signs this environment in to the peer's `/mcp` as an outside agent with a pairing code from the peer, the same MCP OAuth flow an outside agent uses, without a browser." `apps/server/src/peer/PeerLinks.ts:93-98`
- **Design** The sign-in is register, a decision carrying the pairing code and the access level, then a token exchange with PKCE (`S256`). `apps/server/src/peer/PeerLinks.ts:330-421`
- **Design** Direction: the linking server is the HTTP client; each call is a POST to `<peer url>/mcp` with `authorization: Bearer <link token>`. `apps/server/src/peer/PeerMcpClient.ts:161-171`
- **Design** (doc) "Links are one-way ... and do not chain"; a second link is needed for the other direction. `docs/user/remote-access.md:78`
- **Design** No chaining in code below full access: work that a link below full access started may not use the receiving environment's own links. Work started over a full-access link, and a moved thread its user there adopted, is not fenced and may use them. `apps/server/src/peer/PeerForwarding.ts:121-132`, `apps/server/src/mcp/linkOrigin.ts:31-35,58-63`, `packages/contracts/src/orchestrationV2.ts:134-140`
- **Design** The feature is off by default (`linkedEnvironmentsEnabled` decodes to `false`) and `link` fails with reason `disabled` while it is off. `packages/contracts/src/settings.ts:1556`, `apps/server/src/peer/PeerLinks.ts:514-516`
- **Design** (doc) It is labelled beta and must be enabled on both machines. `docs/user/remote-access.md:74-76`
- **Design** Plain `http` is accepted for a peer only on loopback or a Tailscale address; any other peer address must be `https`. `apps/server/src/peer/PeerLinks.ts:172-201`
- **Design** Redirects are not followed, so a pairing code or token goes only to the origin that was checked. `apps/server/src/peer/PeerLinks.ts:265-269`
- **Design** What a link authorises: an access level (`read-only` up to `full-access`). A call that names a `runtimeMode` above the link's level is refused before it is sent; a read-only link, and a call that names no mode, are left to the peer to enforce. `apps/server/src/peer/PeerForwarding.ts:145-165,181`
- **Design** Every forwarded call also carries the calling agent's own modes in a `T3-Mode-Limit` header, so the peer enforces the narrower of the two. `apps/server/src/peer/PeerMcpClient.ts:36-40,252-254`
- **Design** (doc) Below full access, threads started over a link carry an immutable `linkOrigin`; linked work can change only threads with the same origin and cannot touch projects, settings, scheduled tasks or further links. `docs/internals/05_remote.md:31-37`
- **Design** (doc) "Full-access links are not fenced because their agents already run as the receiving OS user." `docs/internals/05_remote.md:37-38`
- **Design** All callers on the linking side share one session on the peer, so a retry key is hashed with the caller's namespace before it leaves. `apps/server/src/peer/PeerForwarding.ts:134-143`
- **Design** The peer owns the link's lifetime: the MCP client session lasts 30 days and using a link renews it; the linking side only records the new expiry the peer reports. `apps/server/src/auth/EnvironmentAuth.ts:88-96`, `apps/server/src/peer/PeerMcpClient.ts:173-190`
- **Design** Unlinking deletes the row and the token here first, then asks the peer to revoke, best effort. `apps/server/src/peer/PeerLinks.ts:670-728`
- **Design** What links are used for: `delegate_task` to a linked environment, where the child is an ordinary thread there and a follower here completes the task when that thread ends. `apps/server/src/peer/RemoteDelegation.ts:85-90`
- **Design** A client of the linking environment can read a linked thread through a relay of "the linked environment's own thread subscription, passed on item by item". `apps/server/src/peer/PeerThreadRelay.ts:38-42`
- **Design** (doc) That relay is read-only. `docs/internals/05_remote.md:44-46`
- **Design** Only a full-access link may mint a one-time client pairing on the linked environment. `apps/server/src/peer/PeerClientPairing.ts:105-115`
- **Design** A launch in a linked environment cannot carry attachments. `apps/server/src/peer/PeerForwarding.ts:182-188`

## 5. Provider logins across machines

- **Design** (doc) "A remote client must never substitute its own filesystem, provider credentials, or machine state for the environment's." `docs/internals/01_architecture.md:4-5`
- **Design** (doc) T3 Code "drives your Claude Code installation, login, skills, and plugins" on the host. `docs/user/providers-claude.md:3`
- **Design** The thread-import request that moves a thread carries source ids, project id, title, model selection, modes, an optional git bundle reference, messages and a continuation prompt; it has no credential field. `packages/contracts/src/orchestratorMcp.ts:698-729`
- **Design** Automatic placement only considers a machine whose own provider instance is installed, not in error and not `unauthenticated`. `apps/web/src/components/chat/useDraftEnvironmentRouting.ts:144-161`
- **Not established:** any code that copies or forwards a provider login between environments. Searched `apps/server/src/peer/handoff/*.ts`, `RemoteDelegation.ts` and `PeerThreadRelay.ts` for `credential|auth.json|apiKey|api_key|oauth` (no non-test hit). The only secret a peer link stores is its own link token (`apps/server/src/peer/PeerLinks.ts:574-577`); linking also sends the peer's pairing code and its sign-in's authorization code and PKCE verifier (`apps/server/src/peer/PeerLinks.ts:374,405-408`).

## 6. When a machine or link goes away

Client link:

- **Design** (doc) The supervisor "is the sole owner of transport retries. Endpoint resolution and opening an RPC session are single attempts." `docs/internals/09_connection-runtime.md:9-10`
- **Design** Retry delay is jittered exponential from 1 s, capped at 300 s; the first loss of a live session retries after about 250 ms; the ladder resets after a connection stays up 30 s. `packages/client-runtime/src/connection/supervisor.ts:48-51,79,173-176,1362-1379`
- **Design** Refused and unreachable are different error types: `ConnectionTransientError` (network, timeout, transport, endpoint/relay/remote unavailable, session or approval pending) and `ConnectionBlockedError` (authentication, configuration, permission, unsupported). `packages/client-runtime/src/connection/model.ts:61-78`
- **Design** A blocked error sets phase `blocked` with no `retryAt` and waits for a signal; a transient one sets phase `backoff` with a `retryAt`. `packages/client-runtime/src/connection/supervisor.ts:1336-1353,1386-1398`
- **Design** Per route, a preflight tells `refused` (the host refused this device's credential) from `unprepared`, and from `silent` (the public descriptor did not answer as the expected environment). `packages/client-runtime/src/connection/driver.ts:202-219,231-246`
- **Design** Probing before replacing: "Returning to the app, an explicit retry, and the network reporting offline all probe the live session instead of replacing it, so a healthy socket is not torn down". `packages/client-runtime/src/connection/supervisor.ts:856-859`
- **Design** A probe still unanswered after 500 ms checks the host with a fresh request; "If the host answers while the socket stays silent, the socket is dead." `packages/client-runtime/src/connection/supervisor.ts:66-69`
- **Design** (doc) An involuntary disconnect keeps the registration and cached projections; cached projections stay readable offline but "must never imply a live connection". `docs/internals/09_connection-runtime.md:16-18,35-36`
- **Design** (doc) "Reconnection never auto-replays mutations—retry and idempotency belong to each operation." `docs/internals/09_connection-runtime.md:50-51`

Peer link:

- **Design** A failed call tells three cases apart for the calling agent: no address answered so "the call did not run there"; the peer answered the reachability check but no session started (nothing sent); the request left and no reply came ("The call may still have run there ... Do not repeat a send or launch unless reading there shows it did not arrive"). `apps/server/src/peer/PeerMcpClient.ts:76-79,86-102`
- **Design** A refusal by the peer (401 revoked, 403 feature off there, an error result) is kept apart from transport loss, and "A refusal is still an answer: the link works, so only this call fails." `apps/server/src/peer/PeerMcpClient.ts:299-306,340-353,380-381`
- **Design** A 5xx from the peer's address is treated as a tunnel or proxy reporting that the peer is down, restarting, or took too long; if the tool request had already been sent, the outcome is reported as unknown. `apps/server/src/peer/PeerMcpClient.ts:103-108,117-121`
- **Design** The peer keeps MCP sessions in memory; after it restarts it answers 404 and the caller opens a new session and repeats the call once. `apps/server/src/peer/PeerMcpClient.ts:157-159,293-298`
- **Design** The follower of a delegated task retries a peer that stops answering with exponential backoff from 2 s capped at 5 minutes; refusals that retrying cannot change (`capability_denied`, `thread_not_found`, `run_not_found`) are final. `apps/server/src/peer/RemoteDelegation.ts:58-73,148-156`
- **Design** A forwarded wait is one request capped at 45 s; waiting longer takes another call. The cap returns "before MCP client timeouts and T3 Connect's ~100 s idle drop." `apps/server/src/peer/PeerForwarding.ts:32-34,235-249`
- **Design** A relayed thread stream that is silent for 75 s is treated as a lost connection (the peer heartbeats every 20 s). `apps/server/src/peer/PeerThreadRelay.ts:32-36`
- **Design** A link's list status is `expired`, `unreachable` or `reachable`, decided by racing a 3 s probe of its addresses. `apps/server/src/peer/PeerLinks.ts:57-58,626-640`
- **Not established:** anything that freezes or pauses agents when a client or peer link drops, and any failover of a thread to another machine. Searched `apps/server/src/peer/*.ts` and `packages/client-runtime/src/connection/supervisor.ts` for `freeze|pause|failover`; `packages/client-runtime/src/connection/hostFreeze.ts:10-13` is a notice about a server whose event loop stalled, not a link rule. The delegated thread is "an ordinary thread there" (`apps/server/src/peer/RemoteDelegation.ts:86-87`), so it runs under the peer's own server.

## 7. Placement by load

- **Design** The chooser is a pure function in the client runtime; its only callers are in the web app's hook. `packages/client-runtime/src/load-balancing.ts:4-13`, `apps/web/src/hooks/useLoadBalancedEnvironment.ts:70,74`
- **Design** (doc) It is offered "On web and desktop with 2+ connected machines", "per client", for "new threads in shared projects". `docs/user/remote-access.md:41`
- **Design** It is opt-in: `loadBalancingEnabled` defaults to `false`, and the weights are a client setting. `packages/contracts/src/settings.ts:437-438`
- **Design** It applies only to an unsent draft: not when the machine is locked, the project is a scratch project, the user picked a machine by hand, or the draft already has a worktree path. `apps/web/src/components/ChatView.tsx:1447,1537-1547`
- **Design** Inputs per machine: `sampledAt`, `cpuUtilization` (0 to 1 or null), `cpuCount`, `availableMemoryBytes`, `totalMemoryBytes`, read from each server by RPC. `packages/contracts/src/resourceTelemetry.ts:95-104`, `apps/server/src/ws.ts:3011`
- **Design** Candidates are filtered first: connected, weight above 0, able to read every attached thread, and holding a usable provider instance. `apps/web/src/components/chat/useDraftEnvironmentRouting.ts:134-166`
- **Design** A machine is skipped when it has no report, its report is older than 15 s (timed by the client's receipt, "avoids comparing clocks on different machines") or more than 5 s in the future, CPU utilisation is unknown or at least 0.95, or available memory is at most 5% of total. `packages/client-runtime/src/load-balancing.ts:8-9,17-32`
- **Design** Score is `weight * cpuCount * (1 - cpuUtilization) * memoryAvailable`; the highest wins. `packages/client-runtime/src/load-balancing.ts:33-37`
- **Design** Levels and their weights: Prefer 100, Normal 50, Less often 25, Manual only 0; an unset weight is 50. `apps/web/src/components/settings/LoadBalancingSettings.tsx:17-22`, `apps/web/src/hooks/useLoadBalancedEnvironment.ts:66`
- **Design** The choice is made again at send time with a fresh read bounded at 5 s, but not in every case: a draft with attachments, among others, is sent to the machine already chosen. `apps/web/src/hooks/useLoadBalancedEnvironment.ts:54-70`, `apps/web/src/components/chat/useDraftEnvironmentRouting.ts:210-218,253`, `apps/web/src/components/chat/useComposerSend.ts:1960-1967`
- **Design** Nothing queues: when no machine qualifies the send returns with a warning ("No eligible machine has available resources. Choose a machine in the composer to override."). `apps/web/src/components/chat/useComposerSend.ts:544-556`, `apps/web/src/components/chat/composerSend.logic.ts:62-74`
- **Design** Resource polling is mounted "Only ... for unresolved automatic drafts, so idle clients do not poll hosts." `apps/web/src/hooks/useLoadBalancedEnvironment.ts:43`
- **Not established:** load balancing in the mobile app or on any server. `grep -rn loadBalanc apps/mobile/src` returns nothing; `grep -rl "loadBalanc|chooseLoadBalanced" infra apps/server` returns nothing.

## 8. Moving work between machines

- **Design** "Moves a thread to a linked environment with its conversation and git work. One copy stays live: this one takes no turns while moving and only reads once moved; a failed move releases it." `apps/server/src/peer/handoff/ThreadHandoff.ts:52-57`
- **Design** An agent can only ask (a card in its thread); a person accepts and picks the machine. `apps/server/src/peer/handoff/ThreadHandoff.ts:55-56,634-641`
- **Design** Destinations are linked environments that are reachable and not read-only. `apps/server/src/peer/handoff/ThreadHandoff.ts:538-553`
- **Design** The thread must be idle: a running turn refuses a move the agent did not ask for, and background subagents still working refuse it. `apps/server/src/peer/handoff/ThreadHandoff.ts:782-789,809-814`
- **Design** Conversation copied: user and assistant messages only, newest first up to 2,000 messages and 4 MiB, each cut to 200,000 characters. `apps/server/src/peer/handoff/ThreadHandoff.ts:263-292`
- **Design** Code copied: the working tree is committed on top of the tip in a private index (`git add --all`), and a git bundle of that snapshot is made with `--not --remotes=origin`. "Ignored files stay behind." `apps/server/src/peer/handoff/HandoffGit.ts:261-293`
- **Design** A bundle over 50 MiB is refused ("Push the branch, then hand off again"). `apps/server/src/peer/handoff/HandoffGit.ts:12-13,46,307-309`
- **Design** Repositories with submodules or Git LFS files are refused. `apps/server/src/peer/handoff/HandoffGit.ts:215-218,239-245`
- **Design** A thread outside git moves with its conversation only. `apps/server/src/peer/handoff/ThreadHandoff.ts:400-403`
- **Design** The bundle is uploaded to the peer over its signed upload route and applied there in a new worktree of the matching project. `apps/server/src/peer/handoff/ThreadHandoff.ts:302-360`, `apps/server/src/peer/handoff/HandoffImport.ts:20-24`
- **Design** If the destination branch has commits the source lacks, the import fails (`HandoffBranchDivergedError`). `apps/server/src/peer/handoff/HandoffGit.ts:380-383`
- **Design** The source copy turns read-only: a `departing` or `departed` thread refuses a new message (a continuation included), a workspace move and an answer to a pending question, with "This thread is moving to <label>." while `departing` and "This thread moved to <label>. Continue it there." once `departed`. Other commands, such as mode, model or provider changes and a rename, still apply. `apps/server/src/orchestration-v2/Orchestrator.ts:322-337,5005-5007,7644-7655,12368,16984-16995,17023-17025`
- **Design** States are `pending`, `departing`, `departed`, `failed`; `departed` "continues there as `threadId` and only reads here." `packages/contracts/src/orchestrationV2.ts:180-210`
- **Design** Lost reply: the source persists `confirmingImport` before it sends the import "whose reply may be lost", repeats the same import once on an `orchestration_error`, and when the outcome stays uncertain it does not mark the move failed. `apps/server/src/peer/handoff/ThreadHandoff.ts:443-462`
- **Design** Uncertain moves are settled again every 30 s and at server start. `apps/server/src/peer/handoff/ThreadHandoff.ts:935-965`
- **Design** The thread's mode at the destination is lowered to what the link allows. `apps/server/src/peer/handoff/ThreadHandoff.ts:179-194`
- **Design** (doc) Over a link below full access the thread arrives fenced; the doc says moving it from an app also connected to the destination lifts this, and otherwise a person there chooses "Make it a normal thread". `docs/user/remote-access.md:99`. In code the fence is lifted by the adopt call: the moving client makes it itself when the move returns `departed` and it has a connection to the destination, and "Make it a normal thread" makes it otherwise. `packages/client-runtime/src/state/peerLinks.ts:186-213`, `apps/server/src/peer/handoff/ThreadHandoff.ts:853-872`, `apps/web/src/components/chat/ThreadHandoffBanner.tsx:85-115`
- **Design** (doc) Files, images and HTML renders of a linked thread "stay on the remote machine until you connect directly." `docs/user/remote-access.md:85`
- **Not established:** moving a running agent process or its provider session. The import starts a new first turn from a continuation prompt (`packages/contracts/src/orchestratorMcp.ts:726-728`); no provider session id is in the import request (`packages/contracts/src/orchestratorMcp.ts:698-729`).

## 9. Stream resume

- **Design** A thread subscription can resume from `afterSequence`. A cursor above the server's high-water mark, or below both the high-water mark and the pruned boundary, gets a snapshot then live events. `apps/server/src/ws.ts:1102-1108`
- **Design** Replay is capped at 128 events and 1,048,576 encoded bytes (and the same bound on raw stored payload). `apps/server/src/orchestration-v2/ThreadStream.ts:18-23`
- **Design** Over the cap, or with an impossible cursor, the plan is "one current snapshot" instead of replay. `apps/server/src/orchestration-v2/ThreadStream.ts:99-118`
- **Design** Within the cap the server sends the replayed events, a completion marker, then live events from the high-water mark, with duplicates removed. `apps/server/src/ws.ts:1170-1184`
- **Design** (doc) The event log keeps only a bounded replay window, so projections cannot be rebuilt from it. `docs/internals/01_architecture.md:45-47`
- **Design** (doc) The client commits cached state and its replay cursor together, only after an update completes. `docs/internals/09_connection-runtime.md:47-49`

## 10. A route must answer as the expected server

- **Design** (doc) The rule: "Routes are untrusted hints ... Verify a direct or learned route answers as the expected environment before sending credentials, and never let a token paired over HTTPS downgrade to plain HTTP." `docs/internals/05_remote.md:15-18`
- **Design** Client, before a bearer token is used: `authorizeBearer` first calls `verifyDirectEndpoint`, which reads the public descriptor and fails with an environment-mismatch error when `descriptor.environmentId` differs from the expected id. `packages/client-runtime/src/authorization/service.ts:226-257,269`
- **Design** Client, per route: the descriptor check "sends no credential to whatever answers at a saved LAN address on a different network"; a route counts as `answered` only when the ids match. `packages/client-runtime/src/connection/driver.ts:229-246`
- **Design** Client, after authorising: the resolver compares the descriptor's id with the target's again. `packages/client-runtime/src/connection/resolver.ts:316-321`
- **Design** Client, downgrade: a paired token goes to plain HTTP outside the tailnet only when it was paired that way. `packages/client-runtime/src/connection/routes.ts:380-394`
- **Design** Server, at linking: when the user picked a machine, only addresses whose descriptor answers with that `environmentId` receive the pairing code; one that "answered as another environment" is rejected, and this machine's own loopback is never accepted. `apps/server/src/peer/PeerLinks.ts:454-482,518-527`
- **Design** Server, at every call: `resolve` probes the link's addresses and "The token goes only to an address that still answers as this peer". `apps/server/src/peer/PeerLinks.ts:754-773`
- **Design** Server, at revoke: "only the linked peer may see the token". `apps/server/src/peer/PeerLinks.ts:676-687`
- **Design** When the user typed an address and did not pick a machine, an address that answers as an already linked machine cannot move that link; the user must forget the link first. When the user picked the machine (`expectedEnvironmentId` set), the check is skipped and the link's addresses are replaced. `apps/server/src/peer/PeerLinks.ts:535-546`
- **Design** The check is the descriptor's self-reported id, fetched without credentials, bounded at 3 s on loopback and 10 s elsewhere and retried once unless it failed on a certificate. `apps/server/src/peer/PeerLinks.ts:55-56,276-300`
- **Not established:** a cryptographic proof of the server's identity in that check (a pinned key or signature on the descriptor). Read `apps/server/src/peer/PeerLinks.ts:276-300` and `packages/client-runtime/src/authorization/service.ts:226-257`; both compare `environmentId` from the descriptor response. TLS is what authenticates an `https` route (`apps/server/src/peer/PeerLinks.ts:60-75` classifies certificate failures).

---

## The earlier reader's claims

- **Confirmed** a full server on every machine with its own SQLite store, sessions and logins; the client connects to each. Sections 1 to 3.
- **Wrong citation** `docs/internals/04_environment-auth.md:257`: the file has 158 lines. The sentence is at `docs/internals/04_environment-auth.md:141-142`, inside the section on the reusable development credential.
- **Wrong citation** `docs/internals/05_remote.md:12-16`: the rule is at `docs/internals/05_remote.md:15-18`.
- **Partly wrong** "no central service ... nothing provisioned". No central store or scheduler was found, but a hosted relay brokers links, bootstrap credentials and tunnels (`docs/internals/06_t3-connect.md:3-5`), and the desktop app can install and start a server on an SSH host (`packages/ssh/src/tunnel.ts:498-507,571,1035`).
- **Confirmed** one-way peer links over the other's `/mcp`; delegation, read-only following and thread moves; git bundle plus conversation; source read-only; ignored files stay; one copy live. Sections 4 and 8. Added: off by default and beta, links below full access do not chain, 50 MiB cap, no submodules or LFS, conversation capped.
- **Confirmed** placement in the client, opt-in, unsent drafts only; 15 s, 0.95 CPU, 5% memory; the score; the four levels; nothing queues. Section 7. Added: the score also multiplies by `cpuCount`, and the function lives in the client runtime but only the web app calls it.
- **Confirmed** per-machine logins; no forwarding found. Section 5.
- **Confirmed with a limit** "nothing freezes when a link drops": no freeze was found (a search, not a proof), and delegated work is an ordinary thread on the peer. Section 6.
- **Confirmed** resume by sequence cursor with a cap then one snapshot; the logic is split between `apps/server/src/orchestration-v2/ThreadStream.ts:99-118` and `apps/server/src/ws.ts:1102-1184`.
- **Confirmed** one retry owner per link, probe before replace, refused apart from unreachable. Section 6.

## For the plan

Facts only. Decision names are the plan's.

Freeze on link loss:

- T3 Code has no freeze on link loss that this reading found; the machine that runs the agent also holds its database and supervises it. `docs/internals/01_architecture.md:10-11`, `apps/server/src/config.ts:150-154`
- The side that waits on remote work retries with backoff capped at 5 minutes and treats only named refusals as final. `apps/server/src/peer/RemoteDelegation.ts:58-73,148-156`
- A call whose reply is lost is reported as outcome unknown, apart from "did not run there", and the caller is told not to repeat a send or launch without reading first. `apps/server/src/peer/PeerMcpClient.ts:76-102`
- A move persists a marker before the one call whose reply may be lost and does not fail the move while the outcome is uncertain. `apps/server/src/peer/handoff/ThreadHandoff.ts:443-462`
- Retry keys are scoped to the caller before they cross a link. `apps/server/src/peer/PeerForwarding.ts:134-143`
- An open socket is not taken as proof of a live link: a probe, then a fresh request to the host, decide. `packages/client-runtime/src/connection/supervisor.ts:66-69,856-859`

One home served from the primary:

- T3 Code keeps provider logins per machine and its import request has no credential field. `docs/internals/00_glossary.md:10`, `packages/contracts/src/orchestratorMcp.ts:698-729`
- Its placement skips a machine whose provider reports `unauthenticated`; a status of `unknown` passes, and Codex reports `unknown` with no account when OpenAI sign-in is not required. `apps/web/src/components/chat/useDraftEnvironmentRouting.ts:144-161`, `apps/server/src/provider/CodexProvider.ts:1138-1160`

No link through a hosted relay:

- T3 Code's hosted relay is not in the data path for client traffic; traffic goes through a tunnel to the environment. `docs/internals/06_t3-connect.md:3-5`
- A peer link may run over a relayed route; the code gives such a route a 10 s probe. A forwarded wait is capped at 45 s, the cap local waits already have for MCP client timeouts; the comment also names the tunnel's idle drop of about 100 s. `apps/server/src/peer/PeerLinks.ts:51-56`, `apps/server/src/peer/PeerForwarding.ts:32-34`, `apps/server/src/mcp/OrchestratorMcpService.ts:149-151`
- A 5xx on a link is read as the tunnel or proxy answering for a peer that is down, restarting or slow; when the request had left, the outcome is unknown. `apps/server/src/peer/PeerMcpClient.ts:103-108,117-121`
- The relay is documented as a trusted broker whose compromised signing key DPoP does not protect against. `docs/internals/06_t3-connect.md:27-28`

Primary and hosts, not peers:

- T3 Code is the plan's shape (c), separate servers joined in the client, with optional one-way server-to-server links; no replicated database was found. `docs/internals/05_remote.md:3-5,24-26`, section 2
- What does not cross servers there: settings never fall back to another environment; links below full access do not chain; a remote launch cannot carry attachments; a linked thread's files stay on its machine. `docs/internals/01_architecture.md:26`, `apps/server/src/peer/PeerForwarding.ts:121-132,182-188`, `apps/server/src/mcp/linkOrigin.ts:31-35`, `docs/user/remote-access.md:85`
- Balancing there is done by the client, for new threads only, and a full set of machines refuses the send instead of queueing it. `apps/web/src/components/ChatView.tsx:1537-1547`, `apps/web/src/components/chat/useComposerSend.ts:544-556`
- A move is a copy with limits (idle thread, 50 MiB, no ignored files, no submodules or LFS, a new provider session), not a migration of a running session. `apps/server/src/peer/handoff/HandoffGit.ts:12-13,215-218,239-245,263`, `packages/contracts/src/orchestratorMcp.ts:726-728`
- Peer links are off by default and labelled beta. `packages/contracts/src/settings.ts:1556`, `docs/user/remote-access.md:74`

Trust boundary:

- A link's authority is an access level set at linking, intersected downward with the calling agent's modes on every call. `apps/server/src/peer/PeerMcpClient.ts:36-40`, `apps/server/src/peer/PeerForwarding.ts:151-165`
- A full-access link is not fenced, on the stated ground that its agents already run as the receiving OS user. `docs/internals/05_remote.md:37-38`
- The receiving side lists, expires and revokes the link as one of its own sessions. `docs/internals/05_remote.md:25-26`, `apps/server/src/auth/EnvironmentAuth.ts:88-96`
- Credentials are sent only to an address that currently answers as the expected environment; the identity checked is the self-reported `environmentId` over TLS, loopback or a tailnet, not a pinned key. `apps/server/src/peer/PeerLinks.ts:172-201,754-773`
- A machine picked by the user is linked only through addresses that answer as it, and an address typed without picking a machine cannot take over an existing link. `apps/server/src/peer/PeerLinks.ts:518-546`
