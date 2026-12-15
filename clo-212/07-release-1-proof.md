# Release 1: Reads, proof on a private instance

Commit proved: `b9c41f14d` for items 1-6; `53ba7f617` for the re-shot card pictures. The pictures are in pull request #2741. Screenshots, accessibility snapshots, videos and server logs are kept with the session, not published.

The instance was a private, throwaway one with made-up members `alice` (`super_admin`, display name `admin`) and `bob` (`collaborator` of workspace `project`). Test values: `.env` held `API_KEY=testonly-not-a-key`; `config.txt` held `token = ghp_<made-up test value>`.

## Stand-ins

- The Assistant is scripted: no model chose the calls. The bridge, the tool socket, the approval cards and the server handlers are the real ones.
- Sessions run the `mock` agent in `busybox:1.36` containers. Files were written by the mock's `run:` prompt, and a reported success came from `cloudfield-internal report --outcome success ...` run inside the session. Setup calls (`run.launch`, `run.protect`, `workspace.access.revoke` and `grant`) went through `rpc`, not through the journey being proved.
- The option was turned on by passing the `serve` flag `--assistant-access` through a copy of the verification helper. The copy differs from the original only in its import paths and in that flag. The server reads `assistant-access` only as that flag or from the options file; no environment variable sets it. The option-off run used the unmodified helper.
- Not shown on this instance, with the test that covers each:
  - A connector's turn after a read: the instance has no edge, so no connector turn can be driven. Covered by `TestConnectorPromptIsRefusedOnAMarkedConversation`, `TestConnectorPromptQueuedBeforeAReadIsRefusedWhenSent`, `TestConnectorTurnCannotCallAccessReads` and `TestConnectorTurnRaisesNoMarkReviewedCard` in `internal/assistant/connector_access_test.go`.
  - A real GitHub read: there is no GitHub sign-in here. Covered by `TestPullRequestReadsThroughTheToolSocket` in `internal/sshd/pr_read_socket_test.go`, which uses a fake GitHub.
  - A picture reaching a model: no capture exists and no model runs. Covered by `TestCaptureImageMatchesItsMetadataOrIsRefused` in `internal/sshd`, and `TestPictureBytesAreOnlyInTheImageContent` and `TestImageForAnAgentWithoutPicturesIsATextFallback` in `internal/ops`.

## 1. Option off: the access tools are not there

With `assistant-access` off, alice's Assistant called `aether_session_files` and `aether_server_state`, then `files.tree` and `server.disk` on the tool socket. The bridge does not list the tools, and the server answers method not found; the `allowed methods` list holds none of the access methods. The scripted Assistant cannot print the bridge's whole tool list, so `unknown tool` is the evidence. The list itself is covered by `TestAccessOpsAreListedOnlyWithAccess` in `internal/ops/access_test.go`.

```
call aether_session_files: error: calling "tools/call": unknown tool "aether_session_files"
call aether_server_state: error: calling "tools/call": unknown tool "aether_server_state"
raw files.tree: error: method not found: files.tree; allowed methods: account.list, account.usage, agent.list, agent.models, assistant.docs, assistant.forget, assistant.preferences, assistant.remember, assistant.view_context, attention.list, changes.list, coord.messages.list, env.save, insights.get, launch.defaults.get, launch.defaults.set, member.list, memory.add, memory.pin, memory.search, memory.show, memory.unpin, question.answer, run.acp.history, run.acp.item, run.archive, run.children, run.close, run.close_check, run.discard, run.evidence.list, run.get, run.git.diff, run.git.log, run.handoff, run.inject, run.input.respond, run.kill, run.launch, run.list, run.mode.switch, run.overlaps, run.pause, run.pr.create, run.pr.feedback, run.pr.merge, run.pr.status, run.protect, run.relaunch, run.report.get, run.resume, run.room.list, run.room.post, server.info, template.launch, template.list, terminal.history, terminal.status, watch.create, watch.delete, watch.get, watch.list, watch.update, workspace.get, workspace.list, workspace.timeline [cloudfield error -32601]
raw server.disk: error: method not found: server.disk; allowed methods: account.list, account.usage, agent.list, agent.models, assistant.docs, assistant.forget, assistant.preferences, assistant.remember, assistant.view_context, attention.list, changes.list, coord.messages.list, env.save, insights.get, launch.defaults.get, launch.defaults.set, member.list, memory.add, memory.pin, memory.search, memory.show, memory.unpin, question.answer, run.acp.history, run.acp.item, run.archive, run.children, run.close, run.close_check, run.discard, run.evidence.list, run.get, run.git.diff, run.git.log, run.handoff, run.inject, run.input.respond, run.kill, run.launch, run.list, run.mode.switch, run.overlaps, run.pause, run.pr.create, run.pr.feedback, run.pr.merge, run.pr.status, run.protect, run.relaunch, run.report.get, run.resume, run.room.list, run.room.post, server.info, template.launch, template.list, terminal.history, terminal.status, watch.create, watch.delete, watch.get, watch.list, watch.update, workspace.get, workspace.list, workspace.timeline [cloudfield error -32601]
```

## 2. Option on: file reads leave out credential files and mask secrets

Alice's Assistant read a session's files. The tree leaves out `.env`, `config.txt` is read with its token masked as `[secret]`, and reading `.env` directly is refused. (`revision` reads `[secret]` because it is a 64-character digest.) The panel groups the calls as `Read 3 session files · 1 failed`.

```
call aether_session_files {"action":"tree","run_id":"run-gpapakgepa","workspace_id":"ws-0vxgjjrf98"}
call aether_session_files {"action":"read","run_id":"run-gpapakgepa","workspace_id":"ws-0vxgjjrf98","path":"config.txt"}
call aether_session_files {"action":"read","run_id":"run-gpapakgepa","workspace_id":"ws-0vxgjjrf98","path":".env"}
raw files.read {"run_id":"run-gpapakgepa","workspace_id":"ws-0vxgjjrf98","path":".env"}
[...]
Read 3 session files · 1 failed

call aether_session_files: ok

text: {"entries":[{"name":"README.md","kind":"file","size":10},{"name":"agent.sh","kind":"file","size":560},{"name":"config.txt","kind":"file","size":61},{"name":"src","kind":"dir","size":0}]} call aether_session_files: ok
text: {"binary":false,"path":"config.txt","revision":"[secret]","size":61,"untrusted":{"content":"name = demo\ntoken = [secret]\n"}} call aether_session_files: error
text: files.read: credential file: not read raw files.read: error: files.read: credential file: not read [cloudfield error -32001]
```

For comparison, alice's own `files.tree` of the same session through her gateway lists `.env` (27 bytes) beside the same files:

```
{
 "entries": [
  {
   "name": ".env",
   "kind": "file",
   "size": 27
  },
  {
   "name": "README.md",
   "kind": "file",
   "size": 10
  },
  {
   "name": "agent.sh",
   "kind": "file",
   "size": 560
  },
  {
   "name": "config.txt",
   "kind": "file",
   "size": 61
  },
  {
   "name": "src",
   "kind": "dir",
   "size": 0
  }
 ]
}
```

## 3. Option on: server and team state, with the role check

Alice (`super_admin`) read the server version, disk use, the team roster and the server log. The other new reads answered too: `aether_my_settings` (grant), `aether_session_evidence`, `aether_session_screens`, `aether_view_capture`, `aether_read_request` and `aether_pull_request`. The last two answered with the real "nothing there" errors, shown below.

```
call aether_server_state: ok

text: {"version":{"auto_update":"off","capable":true,"channel":"beta","channel_pending":true,"phase":"idle","server_version":"v0.11.0-nightly.139-94-gb9c41f14d","update_available":false}} call aether_server_state: ok
text: {"disk":{"cache_bytes":230,"containers":[{"bytes":94208,"owner_id":"run-4e714rwghh","owner_kind":"run"},{"bytes":94208,"owner_id":"run-gpapakgepa","owner_kind":"run"}],"containers_measured_at":"2026-12-15T07:58:43.06514979Z","database_bytes":5340664,"docker":{"build_cache_bytes":0,"containers_bytes":188416,"free_bytes":9879105536,"images_bytes":7016174,"reclaimable_bytes":7016174,"shared_filesystem":true,"total_bytes":18843648000,"used_bytes":7981400064,"volumes_bytes":0},"evidence_bytes":37,"free_bytes":9867845632,"home_bytes":39647954,"other_bytes":114661557,"repo_bytes":30045,"scratch_bytes":978,"snapshot_bytes":55312,"total_bytes":18843648000,"transcript_bytes":11159,"used_bytes":7992659968,"worktree_bytes":113553}} call aether_team_state: ok
text: 0 members present. {"members":[]} call aether_server_state: ok
text: 3 log lines; the server kept lines from 2026-12-15T07:53:36Z {"log":{"dropped_before":0,"started_at":"2026-12-15T07:53:36.927419778Z"},"untrusted":{"log_lines":[{"t":"2026-12-15T08:00:21.72441653Z","level":"INFO","msg":"assistant tool","attrs":{"method":"server.update_status","outcome":"ok","tier":"read"}},{"t":"2026-12-15T08:00:21.731797218Z","level":"INFO","msg":"assistant tool","attrs":{"method":"server.disk","outcome":"ok","tier":"read"}},{"t":"2026-12-15T08:00:21.73887905Z","level":"INFO","msg":"assistant tool","attrs":{"method":"presence.roster","outcome":"ok","tier":"read"}}]}} call aether_my_settings: ok
text: {"action":"grant","untrusted":{"ceiling":{"capabilities":["act.close","act.launch","act.message","act.pr_create","act.steer","answer.permissions","answer.questions","observe"],"version":0,"workspace_id":"ws-0vxgjjrf98"},"grant":null,"pause":null}} call aether_session_evidence: ok
text: {"packets":[]} call aether_session_screens: ok
text: 0 terminals in session run-gpapakgepa. {"run_id":"run-gpapakgepa","terminals":[]} call aether_view_capture: ok
text: {"captures":[],"truncated":false} call aether_read_request: error
text: session run-gpapakgepa has no request no-such-request pending for you; it may be answered already; call aether_needs_attention for what is pending call aether_pull_request: error
text: session run-gpapakgepa has no recorded pull request; call aether_list_sessions for session ids
```

Bob (`collaborator`) asked for the same log and was refused:

```
call aether_server_state {"action":"log","limit":3}
raw server.log.tail {"limit":3}
[...]
Read 1 server status · 1 failed

call aether_server_state: error

text: server.log.tail: permission denied: this requires the super_admin role raw server.log.tail: error: server.log.tail: permission denied: this requires the super_admin role [cloudfield error -32001]
```

## 4. Option on: the mark-reviewed card

**The owner.** Session `R1 review` reported success, so `run.get` showed it ready for review:

```
{
 "id": "run-4e714rwghh",
 "status": "needs-attention",
 "review": "ready",
 "task": "R1 review"
}
```

Alice's Assistant called `aether_mark_reviewed` with action `complete`. The card was shown on the desktop, left pending, then found on the phone (390x844) and approved there. `assistant.status` listed it as pending with origin `dashboard`:

```
Mark session run-4e714rwghh ("R1 review") reviewed: complete, which closes it; success reported 2026-12-15T07:59:21Z

run.review

expires
in 10 minutes
Details
2
Session
run-4e714rwghh
Action
complete
Decline
Approve
```

```
 "method": "run.review",
 "params": {
   "run_id": "run-4e714rwghh",
   "action": "complete"
 },
 "state": "pending",
 "origin": {
   "door": "dashboard"
 }
```

After approval:

```
call aether_mark_reviewed {"run_id":"run-4e714rwghh","action":"complete"}
[...]
Marked session R1 review reviewed

Done · approved by you

call aether_mark_reviewed: ok

text: Marked reviewed (complete) session run-4e714rwghh; it is completed. {"activity":"","paused":false,"review":"accepted","run_id":"run-4e714rwghh","state":"completed","url":"","write":"done"}
```

```
{
 "id": "run-4e714rwghh",
 "status": "completed",
 "review": "accepted",
 "finished_at": "2026-12-15T08:04:22Z",
 "task": "R1 review"
}
```

```
$ cloudfield sessions run-4e714rwghh
run        run-4e714rwghh
status     Completed
reason     closed
sandbox    none; cloudfield resume run-4e714rwghh starts a new one
workspace  project (ws-0vxgjjrf98)
branch     cloudfield/r1-review
state      completed
agent      mock
mode       enhanced
report     success: Wrote the release notes
[exit 0]
```

**A teammate, unprotected session.** Bob, a collaborator, asked for alice's session `R1 review 2` to be marked reviewed. Collaborators may close others' sessions (docs/teams.md), so there was no refusal. Bob's card named the owner and asked even with auto-approval on. After his approval the session was `completed`, `review accepted`.

```
Mark session run-8x75z9zrf8 ("R1 review 2"), owned by admin, reviewed: complete, which closes it; success reported 2026-12-15T08:00:56Z

run.review

expires
in 10 minutes
Details
2
Session
run-8x75z9zrf8
Action
complete
Decline
Approve

admin owns this session, so this asks even with auto-approval on.
```

```
call aether_mark_reviewed {"run_id":"run-8x75z9zrf8","action":"complete"}
[...]
Marked session R1 review 2 reviewed

Done · approved by you

call aether_mark_reviewed: ok

text: Marked reviewed (complete) session run-8x75z9zrf8; it is completed. {"activity":"","paused":false,"review":"accepted","run_id":"run-8x75z9zrf8","state":"completed","url":"","write":"done"}
```

```
{
 "id": "run-8x75z9zrf8",
 "status": "completed",
 "review": "accepted"
}
```

**A teammate, protected session.** Alice ran `run.protect` on `R1 review 3`. Without `acknowledge`, bob's request was refused before any card:

```
call aether_mark_reviewed {"run_id":"run-867ensfed5","action":"complete"}
[...]
Mark session R1 review 3 reviewed

Failed

call aether_mark_reviewed: error

text: closing session run-867ensfed5 has warnings (protected), listed under untrusted.warnings; show them to the user, then retry with acknowledge true to close anyway {"untrusted":{"warnings":[{"kind":"protected","detail":"Protected: only its owner or an admin can steer, message or close it"}]}}
```

With `acknowledge` true a card was shown. After bob approved it, the action was refused and the session did not change:

```
Mark session run-867ensfed5 ("R1 review 3"), owned by admin, reviewed: complete, which closes it; success reported 2026-12-15T08:07:49Z

run.review

expires
in 9 minutes
Details
2
Session
run-867ensfed5
Action
complete
Decline
Approve

admin owns this session, so this asks even with auto-approval on.
```

```
"acknowledge":true}

Mark session R1 review 3 reviewed

Failed · approved by you

run.review: permission denied: session is protected: only its owner or an admin may kill

call aether_mark_reviewed: error

text: run.review: permission denied: session is protected: only its owner or an admin may kill
```

```
{
 "id": "run-867ensfed5",
 "status": "needs-attention",
 "review": "ready",
 "protected": true
}
```

## 5. A session the member cannot view answers as missing

Bob first read alice's `R1 files` session while he had view access to `project`. The tree answered, and a made-up id, `run-zz00zz00zz`, answered `store: not found`:

```
call aether_session_files: ok

text: {"entries":[{"name":"README.md","kind":"file","size":10},{"name":"agent.sh","kind":"file","size":560},{"name":"config.txt","kind":"file","size":61},{"name":"src","kind":"dir","size":0}]} raw files.tree: ok {"entries":[{"kind":"file","name":"README.md","size":10},{"kind":"file","name":"agent.sh","size":560},{"kind":"file","name":"config.txt","size":61},{"kind":"dir","name":"src","size":0}]} call aether_team_state: ok
text: Nobody controls session run-gpapakgepa; 0 watching. {"workspace_id":"ws-0vxgjjrf98","run_id":"run-gpapakgepa","protected":false,"watchers":[],"queued_steers":0} call aether_session_files: error
text: store: not found; call aether_list_sessions for session ids raw files.tree: error: store: not found [cloudfield error -32000] call aether_team_state: error
text: store: not found; call aether_list_sessions for session ids
```

Alice then revoked his access to `project`:

```
{
 "workspaces": []
}
```

Every read then answered the same for alice's session (`run-gpapakgepa`) and for the missing one (`run-zz00zz00zz`):

```
call aether_session_files {"action":"tree","run_id":"run-gpapakgepa","workspace_id":"ws-0vxgjjrf98"}
raw files.tree {"run_id":"run-gpapakgepa","workspace_id":"ws-0vxgjjrf98"}
call aether_team_state {"action":"room","run_id":"run-gpapakgepa","workspace_id":"ws-0vxgjjrf98"}
raw run.get {"run_id":"run-gpapakgepa"}
call aether_session_files {"action":"tree","run_id":"run-zz00zz00zz","workspace_id":"ws-0vxgjjrf98"}
raw files.tree {"run_id":"run-zz00zz00zz","workspace_id":"ws-0vxgjjrf98"}
call aether_team_state {"action":"room","run_id":"run-zz00zz00zz","workspace_id":"ws-0vxgjjrf98"}
raw run.get {"run_id":"run-zz00zz00zz"}
[...]
Read 2 session files and 2 team statuses · 4 failed

call aether_session_files: error

text: store: not found; call aether_list_sessions for session ids raw files.tree: error: store: not found [cloudfield error -32000] call aether_team_state: error
text: store: not found; call aether_list_sessions for session ids raw run.get: error: store: not found [cloudfield error -32000] call aether_session_files: error
text: store: not found; call aether_list_sessions for session ids raw files.tree: error: store: not found [cloudfield error -32000] call aether_team_state: error
text: store: not found; call aether_list_sessions for session ids raw run.get: error: store: not found [cloudfield error -32000]
```

## 6. What was not shown

- A connector's turn after a read, a real GitHub read (`aether_pull_request` answered `session run-gpapakgepa has no recorded pull request; call aether_list_sessions for session ids`), and a picture reaching a model (`aether_view_capture` answered `{"captures":[],"truncated":false}`). See "Stand-ins" for the tests that cover each.
- Re-shoot at `53ba7f617`: the same stand-in was used. The card title on the desktop and the phone read `Mark session run-psrsbnm2fa ("R1 review") complete, which closes it; success reported 15 Dec 08:37:26 UTC`. The phone's files picture comes from a second, identical files prompt sent on the phone, because the phone panel did not render the earlier row. The pictures are in pull request #2741.

## Differences from the guide

- The protected-session refusal for a review ends in "may kill": `run.review: permission denied: session is protected: only its owner or an admin may kill` (issue #2774).
