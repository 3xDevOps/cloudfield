# Spike track A: one real server

A real Cloudfield server with session VMs on one test machine (`<host>`:
8 vCPU, 32 GiB, Ubuntu 24.04, kernel 7.0, XFS data directory), built from
`origin/main` (commit in `raw/01-build.log`), Cloud Hypervisor v55.0, the
repository's mock agents. No real agent, no login.

Scope: the first agent did the install and **A1**; a continuation agent
did the A1 follow-ups, **A3** (how agents write their files), **A2** (the
brake) and **A4** (the Refresh gate: scripts and a mock run; the gate
itself needs a spare login). `PROGRESS.md` has the log.

## A1. Freeze and thaw (plan question 2)

Plan's bar: "A VM frozen 5 minutes mid-turn, with open terminal, agent
bridge and git watch, comes back without ending its session, for Enhanced,
Standard and Background."

| Question | Verdict | Numbers |
| --- | --- | --- |
| Freeze alone, server running, 30 s / 60 s / 300 s, on the slice (the plan's group) | **pass**, all modes | 12 of 12 sessions ended as the unfrozen baseline did; 230 of 230 ticks; 0 lines lost on any stream |
| The same on each VM's own unit | **pass**, all modes | the same |
| Guest clock across a freeze | **pass**: it keeps time, nothing has to set it | host minus guest 40 to 97 ms before, 46 to 102 ms after a 300 s freeze (a shift of 4 to 6 ms, within the stream's jitter) |
| Variant C: server restart, no freeze | **pass** (today's documented behaviour) | restart 1.2 s, recovery 2.3 s; Background over ACP has its turn interrupted and is prompted to continue |
| Variant R: slice frozen, server restarted, thaw after 300 s | **FAIL for Enhanced and for Background over ACP**; pass for Standard and Background without a bridge | stop took 31.1 s; recovery waited 65 s for each agent's keeper, then `enhanced session failed`; the Enhanced session is `Disconnected` and stays so after the thaw |
| Variant R with a freeze on each VM's unit | not a 300 s freeze: **the stopping server thawed the VMs itself** after 9 s | shows the plan's point that a per-VM freeze does not hold |
| Variant R, thaw at 30 s and 60 s (inside recovery's 1-minute wait for the keeper) | **pass** at 30 s, all four modes; at 60 s three modes (Standard, Enhanced, Background): the Background-over-ACP launch failed at boot (`raw/a1/R-slice-60/launch.err`) and was not tested | at 30 s the Enhanced and the Background-over-ACP sessions reattached 17.3 s and 17.4 s into recovery, about 1 s after the thaw; at 60 s the Enhanced session reattached at 46.8 s; every tick recorded |
| Variant R, 300 s: does a person's message revive the `Disconnected` session | **fail** | refused at once: `message ... was not sent: ... the Enhanced agent is not running: reattach to the agent's keeper: ...`; nothing retries; still `Disconnected` 380 s after the thaw, the server's log at tick 39 of 150 |
| Variant R, 300 s: how Background over ACP ends | **fail** | never ends: `Working` 380 s after the thaw, its conversation stopped at tick 32 of 150 (the agent finished all 150) |
| **R2**: Variant R 300 s, then one more server restart 30 s after the thaw | **pass**, all four modes | recovery reattached Enhanced in 1.76 s and Background over ACP in 2.33 s; 480 of 480 ticks in each conversation, each once, including those the agents made while no server was attached (from tick 50 for Enhanced, from tick 44 for Background over ACP); the git watch had resumed at the thaw |
| Recovery time with silent Enhanced guests | **measured** | 4 sessions 1 min 5.03 s, 8 sessions 2 min 10.05 s (`at_once=4`, 1 minute per keeper plus 5 s); control calls answered throughout recovery |
| Found on the way: Background over ACP stays `Working` | **reproduced on main**, no freeze, no client | issue #1496: the server ends the run with `kill -USR1 1` as the session's user; PID 1 of the VM is root |

Verdict against the plan's bar: a 5 minute freeze by itself ends nothing,
in any mode. What ends an Enhanced session's attachment is today's
*recovery* meeting a guest that does not answer. On a host that is exactly
the case the plan must build: a primary restart while the host's group is
frozen.

### How it was run

Four sessions per run, each working for about 230 s (`scripts/agent.sh`: one
line a second with the guest's clock, appended to `ticks.log` in the
checkout, so the turn streams and the git watch has an uncommitted change):

| Name | Launch | Agent bridge |
| --- | --- | --- |
| S | `--agent fake --mode standard` | none (PTY) |
| E | `--agent claude --mode enhanced`, the ACP mock as its adapter | keeper and bridge, as Claude Code |
| B | `--agent fake --mode background` | none (one-shot process) |
| BA | `--agent codex --mode background`, the ACP mock | ACP bridge, one-shot |

`PROGRESS.md` has the exact commands and the server's `agent-definitions`.

Clients per session: a `cloudfield ssh <id>` command that prints the
guest's realtime clock and uptime every second (the attached terminal with
a running command; every line stamped on the host); a read-only
`cloudfield attach` on S; `cloudfield logs --follow` on E and BA. Around
them: `cloudfield sessions` every 2 s, timed; every unit's `cgroup.freeze`
and effective `frozen` every second; the server's copy of each session's
snapshots (`checkouts/<id>.diffsnap`, `refs/aether/history`).

One run is `scripts/a1-run.sh <label> <unit|slice|none> <seconds>
[restart]`: 75 s of work, freeze, optional `systemctl restart
aether-server` 10 s into the freeze, thaw, 170 s of watching. The series is
`scripts/a1-all.sh`; `scripts/a1-summary.sh` turns the raw files into
`raw/a1/summary.txt`. The freeze is `echo 1 >
/sys/fs/cgroup/aether.slice/cgroup.freeze` (slice) or the same file of each
`aether-vm-<id>.service` (unit).

### Results per run

Final status 170 s after the thaw. The baseline (no freeze) is the
reference: S `Working` (the script ended, the shell stays), E `Waiting`
(`turn ended without a report`: the mock cannot report), B `Completed`
(`agent exited; results committed`), BA `Working` (see "Found on the way").

| Run | Frozen | S | E | B | BA | Ticks done (S/E/BA of 230; B's VM is gone at the end) | Longest gap on the ssh stream |
| --- | --- | --- | --- | --- | --- | --- | --- |
| baseline | 0 | Working | Waiting | Completed | Working | 230/230/230 | 1.2 s |
| unit-30 | 30.4 s | = | = | = | = | 230/230/230 | 31.6 s |
| unit-60 | 60.3 s | = | = | = | = | 230/230/230 | 62.0 s |
| unit-300 | 302.6 s | = | = | = | = | 230/230/230 | 303.7 s |
| slice-30 | 30.3 s | = | = | = | = | 230/230/230 | 31.8 s |
| slice-60 | 60.6 s | = | = | = | = | 230/230/230 | 62 s |
| slice-300 | 302.4 s | = | = | = | = | 230/230/230 | 303.3 s |
| R-slice-300 | 303.3 s, restart at +10 s | Working | **Disconnected** | Completed | Working, **bridge lost** | 230/230/230 in the VM; the server's log of E has 83, of BA 76 | cut at the restart; a new client after the thaw worked |
| R-unit-300 | meant 300 s; the server's stop thawed all four after 9 s | Working | Waiting | Completed | Working | 230/230/230 | cut at the restart |
| C-restart | none, restart only | Working | Waiting | Completed | Working, turn interrupted | 230/230/**87** | cut at the restart |

"=" is "as the baseline". All numbers: `raw/a1/summary.txt`.

### What was recorded, item by item (brief step 3)

Freeze alone (unit and slice behave the same):

- **Session.** Live and `Working` in every `cloudfield sessions` call
  during the freeze (`raw/a1/*/sessions.log`); the turn continued at thaw
  and finished. No error reached the agent or the timeline.
- **Terminal.** The `cloudfield ssh` stream and the read-only attach
  survived 303 s of silence and resumed at their place: the attach client
  saw each of the 230 ticks exactly once; the ssh streams have their usual
  241 to 243 lines with one gap the length of the freeze.
- **Agent bridge (ACP).** E's and BA's conversations in the server's log
  hold all 230 ticks. No reconnect was needed: the vsock streams stayed
  open across the freeze.
- **Git watch.** No snapshot while frozen (history stays at 2). The next
  one arrived 3 to 4 s after the thaw, then one a minute: history 3 at
  +3 s, 4 at +64 s, 6 at +177 s (`state.log`).
- **Guest clock.** The guest's clocksource is `tsc`. Realtime and uptime
  both advanced by the full freeze: uptime moved 305.3 to 305.9 s over the
  same host time. Offset (host stamp minus the guest's own stamp on the
  same line) before and after a 300 s freeze: unit S 40.2 → 46.4 ms, unit E
  68.4 → 72.5 ms, slice S 46.0 → 52.0 ms, slice E 97.2 → 101.7 ms. Nothing
  sets the clock at a thaw (`SyncClock` has one caller, after a restore:
  `internal/runtime/vm/save.go:385`) and nothing needs to. The plan's "assume
  the worst: when the VM thaws, every timeout inside it has passed" is
  what happens: the tick loop's own clock stepped 303 s between two lines.
- **Timeouts that fired in the server.** Only the stats poll: `scheduler:
  read container memory events ... guest: stats: rpc error: code =
  DeadlineExceeded`, 40 lines in 300 s for four VMs. It ended nothing. No
  stall, no idle sleep, no brake action in 300 s. Not tested past 300 s:
  the stall threshold is 10 min, an Enhanced turn's quiet grace 5 min.
- **Timeouts inside the VM.** None observable with the mock: it holds no
  model request and makes no coordination call mid-turn. A real agent's
  model request in flight is **not shown**.
- **The server during the freeze.** 277 control calls, 0 failed, slowest
  69 ms.
- **What the server sees.** With the slice frozen each unit's own
  `cgroup.freeze` reads `0` and its `cgroup.events` reads `frozen 1`
  (`freeze.log`: `slice=1 S=0/1 ...`). The server's brake reads
  `cgroup.freeze`, so it does not know these VMs are frozen and its thaw
  writes cannot reach them, as the plan says.

Variant R, slice frozen, `systemctl restart aether-server` 10 s in
(`raw/a1/R-slice-300/journal.log`):

- **The stop** took 31.1 s (1.2 to 1.6 s unfrozen): `stop ssh execution;
  will retry ... DeadlineExceeded` for each attached command, `detach from
  the agent's keeper error="acpkeeper: detach: context deadline exceeded"`
  twice. 15 control calls failed in that window.
- **Recovery** of S and B: `session done took=5.02s` each, attached to a
  guest that does not answer; they came back at the thaw by themselves (a
  new ssh client and attach worked, snapshots resumed, B completed and
  committed).
- **Recovery** of E and BA: 65.0 s each, then `enhanced session failed
  error="reattach to the agent's keeper: recover the keeper exec: runtime:
  managed execution unavailable: guest: status ...: rpc error: code =
  DeadlineExceeded ... vsock connect to port 1024: read unix
  @->/var/lib/aether/vm/<id>/vsock.sock: i/o timeout"`. `recovery: sessions
  done took=1m5.028s` for four sessions, four at once.
- **At the thaw** nothing reattaches. E reads `Disconnected`, reason
  `Enhanced could not start: reattach to the agent's keeper: ...`, state
  `needs-attention`, 170 s after the thaw. Its agent kept working in the VM
  the whole time (230 ticks in the checkout); the server recorded 83. BA
  logged the same failure, still reads `Working`, and its conversation
  stops at tick 76; whether and how it ever ends was not watched past
  170 s.
- This is the plan's finding 5 seen on a real server, with one difference:
  the session is not ended, it is parked `Disconnected` for a person.

Variant R on the units: the stopping server thawed all four VMs (`freeze.log`:
9 lines of `1/1`, then `0/0` while the script still held them "frozen"),
because a server that stops with memory to spare thaws what it finds
frozen (`internal/scheduler/vm_freeze.go:86-97`). The restart then took
1.6 s and recovery 0.84 s.

Variant C: stop 1.2 s, `recovery: sessions done took=2.252s`. S, E and B
carried on; E's turn kept streaming through the keeper (230 of 230 ticks
in the server's log). BA's turn ended `Turn interrupted: acphost:
session/prompt: {"code":-32603,...,"peer disconnected before response"}`
and the server sent `Cloudfield's server restarted and interrupted your
previous turn. Continue the task where you stopped.`, as
`docs/enhanced-sessions.md` says for a Background session. The mock's
command died with its turn at tick 87; a real agent decides for itself.

### Follow-ups: can today's attach code bring the session back? (continuation agent)

Scripts: `a1-followup.sh all` (F1, R-slice-30, R-slice-60,
R-slice-300-long), `a1-r2.sh`, `a1-rtime.sh 4` and `8`, `a1-2e.sh`; raw
in `raw/a1/<label>/`. Each run once. In these runs the stop with frozen
guests took 9 s (31.1 s in the first series); not investigated.

**Thaw inside recovery's wait (R-slice-30, R-slice-60).** Slice frozen,
restart 5 s later, thaw 30 s or 60 s after the freeze. Recovery's
connect for each ACP session waits up to 1 minute
(`acpConnectTimeout`, `internal/scheduler/acp_driver.go:32`); the thaw
landed inside it, and the reattach finished about a second after the
thaw: `recovery: session done ... took=17.276s` and `17.424s` (30 s
freeze), `46.759s` (60 s). All four sessions ended as the baseline did,
every tick in the server's log. (R-slice-60 has three sessions: its
Background-over-ACP launch failed at boot with `mount volumes: mount
home 0 at /root: interrupted system call`, seen once.)

**A person's message after Variant R (R-slice-300-long).** 40 s after the
thaw, `cloudfield message <E> 'run echo hello-after-thaw'` was refused
at once: `message ... was not sent: ptyhost: no terminal for session:
scheduler: the Enhanced agent is not running: reattach to the agent's
keeper: recover the keeper exec: ... i/o timeout`. The input path only
reads the error the failed open stored (`liveNow`,
`internal/scheduler/acp_driver.go:390-391`); nothing opens the session
again. E stayed `Disconnected` for the 380 s watched, its server log at
tick 39 while the agent finished 150. BA stayed `Working`, its
conversation at tick 32 of 150.

**R2: Variant R, then a second restart after the thaw.** Freeze 300 s,
restart 5 s in, thaw, restart again 30 s after the thaw (`a1-r2.sh`;
sessions work 480 ticks).

| | S (Standard) | E (Enhanced) | B (Background) | BA (Background over ACP) |
| --- | --- | --- | --- | --- |
| After restart 1 (guests frozen) | `Working`, recovery 5.0 s | `Disconnected` after 65 s, server log stops at tick 49 | `Working`, 5.0 s | `Working` but detached after 65 s, log stops at tick 43 |
| Thaw + 30 s, before restart 2 | carries on by itself (84 of 85 ticks recorded) | still `Disconnected`, 49 recorded of 83 done | carries on (81 of 82) | 43 recorded of 79 done |
| Restart 2 recovery | 45 ms | **reattached, 1.757 s**, `Working` | 187 ms | **reattached, 2.325 s** |
| Conversation / output after | continuous | 480 of 480 ticks, each once; the replay brought ticks 50 on in; the only mark of the gap is the earlier `Enhanced agent failed` notice in the item log | `Completed`, results committed | 480 of 480, each once |
| Git watch | resumed at the thaw (snapshot 3 at thaw + 10 s), one a minute after | resumed at the thaw while still `Disconnected` | resumed | resumed |
| End | `Working` (the shell stays) | `Waiting`, `turn ended without a report` (as the baseline) | `Completed` | `Working` (issue #1496, as the baseline) |

At the reattach E's status went `needs-attention` → `needs-attention`
(`turn ended without a report`) → `running` (`agent resumed`) within 3
ms (`timeline.E.jsonl`): a flicker a dashboard would show. The clients
opened right after restart 2 started before the server listened
(`connect: connection refused`; `systemctl restart` returned in 60 ms), so
the terminal-attach offset after a reattach is **not shown** by a client;
the server's own records above show nothing lost.

**What ended the session in Variant R, from the code.** Recovery runs
`Resume` → `connect(openRestore)` for each ACP session
(`internal/scheduler/acp_driver.go:182`) under a 1-minute context
(`:463`). `open` tries to reattach to the keeper the run records
(`:567-568`); `reattach` calls `managed.RecoverExec`
(`internal/scheduler/acp_keeper.go:232`), which needs the guest to answer
and fails at the deadline. With the context spent, `open` returns
`errKeeperUnreached` (`acp_driver.go:577-578`) and leaves the keeper
recorded (the comment at `:494-499`). `connectLocked` then calls
`d.fail` for an Enhanced session (`:481`), which stores the error and
reports `enhanced session failed: ...`, the `Disconnected` status
(`:877-885`), or for a one-shot session only `d.disconnected`
(`:477-479`), which leaves it `Working` with no session. Nothing calls
`connect` again for that run until the next `Resume`: the next server
start, a wake, or a resume after a pause (`:146-183`, `:985-993`).

So it is **a decision recovery makes on a silent guest**, not something
inside the VM: the keeper and the agent kept working through the whole
freeze and the unsupervised minutes, the keeper still held the
conversation, and the existing `reattach` adopted it in under 2.5 s as
soon as it was asked again with the guest answering. The plan's change
("a session on an unreachable machine is left alone" plus "reattaching
one session while the server keeps running") fixes exactly this; nothing
in the VM needs to change for it.

**Recovery time with silent guests (`a1-rtime.sh`).** Enhanced sessions,
the slice frozen, server restarted, thawed when recovery logged done:

| Sessions | Restart (stop with frozen guests + start) | Each session | Recovery total | Control calls during recovery |
| --- | --- | --- | --- | --- |
| 4 | 9.0 s | 1 min 5.02 s to 1 min 5.03 s | **1 min 5.03 s** | all answered (9 failed during the restart itself) |
| 8 | 9.0 s | 1 min 5.02 s to 1 min 5.03 s | **2 min 10.05 s** | all answered (9 failed during the restart) |

So recovery is `ceil(n / 4)` × 65 s with `runRecoveryConcurrency = 4`
(`internal/scheduler/recovery.go:32`, the slots at `:723`): by that
formula, not measured, 17 to 20 silent Enhanced sessions take 5 min 25 s,
past the 5 minutes the plan allows an update. Whether the update's health
check waits for recovery was not checked. Every session ended
`Disconnected` (`sessions.thaw20.txt`).

**Found on the way, reproduced (`a1-2e.sh`): issue
[#1496](https://github.com/3xDevOps/cloudfield/issues/1496).** One
Background-over-ACP session, no freeze, no client: `Working` 60 s after
its 20-tick turn ended, with `end the background run's container ...
kill: Operation not permitted`. Cause, from the code and the guest: the
server ends a Background run with `/bin/sh -c "kill -USR1 1"` through
`Runtime.Exec` (`internal/scheduler/acp_turn.go:224`); in a VM that exec
runs as the session's user with `no_new_privs`
(`internal/runtime/vm/exec.go:76-85`; in the guest `uid=1000`,
`NoNewPrivs: 1`), while PID 1 is the guest helper as root (`Uid: 0`,
`internal/guest/helper/main_linux.go:1`), so `kill -0 1` already fails
with `Operation not permitted`. It happened to each of the 15
Background-over-ACP sessions whose turn ended on this server.

### Not shown, and what each needs

1. **A terminal client reattaching at its offset after an ACP reattach**
   (R2's clients started before the server listened). Needs `a1-r2.sh`
   with the clients started after the server answers.
2. **A model request in flight across a freeze** and any other timeout
   inside a real agent. Needs a real agent against the mock model
   (`docs/testing.md`, "Real agents against a mock model") on the VM
   runtime, or a login.
3. **A freeze longer than 5 minutes** (stall threshold 10 min, idle sleep
   for an idle VM 5 min, `stream-quiet-grace` 5 min). Needs `a1-run.sh
   slice-900 slice 900`.
4. **An idle session frozen** (not mid-turn): the idle-sleep save would
   meet a frozen guest. Needs a run that freezes after the turn ended.
5. Each run was made once.

### What this should change in phase 1

- **The group freeze itself is safe to build on.** Five minutes cost the
  sessions nothing but the time, the guest clock needs no correction, and
  open streams survive as long as their server end does.
- **Recovery must learn "frozen" before step 1c.** Today a restarted
  server that meets a silent guest gives an Enhanced agent 65 s and then
  parks the session `Disconnected`, and nothing reattaches at the thaw.
  With the plan's rule "after a restart the agent starts with the group
  frozen until the primary says otherwise" every primary restart would do
  this to every Enhanced session on every host. Reattaching one session
  while the server runs (the plan's "largest new piece") is also the fix
  here, and R2 shows it needs no new attach mechanism: today's
  `connect(openRestore)` adopted both keepers in under 2.5 s, with every
  line of the unsupervised work, once it was called again on a guest that
  answers. Phase 1c can be built as designed: leave the session alone
  while its machine is unreachable, call the existing open again when it
  answers.
- **Recovery time grows with silent guests**: 65 s per batch of four
  Enhanced sessions (`at_once=4`), measured 1 min 5 s for 4 and 2 min
  10 s for 8. Twenty of them (by the formula) is over 5 minutes, the
  limit after which the plan says an update is rolled back
  ("Updates and versions"), so "recovery does not wait for hosts"
  has to cover the keeper wait too.
- **A stop meets frozen guests too**: 31 s in the first series for four
  sessions, 9 s in the later runs, inside the unit's 90 s; `docs/failure-handling.md` bounds it at about 41 s.
- **The server cannot see a group freeze** in `cgroup.freeze`; anything
  that should treat "frozen by the link" differently from "does not
  answer" has to read `cgroup.events` or be told.
- **A per-VM freeze does not hold** across a server stop, measured.

### Found on the way (the same on `main`, not caused by a freeze)

- A Background-over-ACP session (the mock as `codex`) stays `Working`
  after its turn ended, in the unfrozen baseline too. The server logs
  `scheduler: end the background run's container run=<id> code=1
  stderr="/bin/sh: 1: kill: Operation not permitted\n\n" error=<nil>`.
  Reproduced with no client and no freeze; the cause is the server's
  `kill -USR1 1` run as the session's user against a root PID 1: issue
  #1496 (Follow-ups above).
- After a Background session completes with a `cloudfield ssh` command
  attached: `sshd: ssh execution left running ... rpc error: code =
  Canceled desc = grpc: the client connection is closing`.
- `docs/harnesses.md` names `CLOUDFIELD_FAKE_AGENT`; the code reads it
  through `envname` under both names. An explicit `fake` entry in
  `agent-definitions` works without either.
- A member home made by the first launch was `0:0 0700`; the next
  Enhanced launch noted `Home restored: ... Cloudfield gave it back to
  1000:1000`. `scripts/04-mock-home.sh` ran between the two as root, so
  the spike may have caused it.

## A3. How agents write their login and conversation files

Public releases, never signed in, as plain processes in one scratch home
per agent on `<host>` (outside the server): Claude Code 2.1.335 (the
vendor's installer), Codex 0.173.0 (the static release binary; the server
installs it through npm), OpenCode 1.19.6 (the release tarball). Traced
with `strace -f -tt -y` over file, write, fsync, lock, rename and connect
calls. Each command ran against a local mock model
(`scripts/a3-mockmodel.py`, the event shapes of
`internal/server/mockmodel_integration_test.go`). For the login, a fake
login with an expired token was planted (`test-access`, `test-refresh`)
and a local HTTPS proxy with its own test CA (`scripts/a3-oauthproxy.py`)
answered the vendor's token endpoint with `test-access-<n>`: the agent
then performed and wrote a refresh. Nothing left the machine. Codex was
pointed at the proxy with its own `CODEX_REFRESH_TOKEN_URL_OVERRIDE`;
Claude Code and OpenCode through `HTTPS_PROXY` and `NODE_EXTRA_CA_CERTS`.

| Agent, file | Syscalls (traced) | Lock | Can a reader, or a cut, see a partial file? |
| --- | --- | --- | --- |
| Claude Code `~/.claude/.credentials.json` (login), refresh | `mkdir ~/.claude/.oauth_refresh.lock` (owner file beside it, temp + rename), `mkdir ~/.claude.lock`, POST to the token endpoint, `mkdir ~/.claude/.storage-write.lock`, `open .credentials.json.tmp.<hex> O_CREAT\|O_EXCL`, one `write` (196 B), `fsync`, `rename` over, `chmod`, then the lock directories removed | directories made with `mkdir` (no `flock`/`fcntl`); held across the network refresh | **No**: temp, fsync, rename. A crash can leave a `.tmp.<hex>` file and a stale lock directory |
| Claude Code, sign-out (`claude auth logout`) | `mkdir .storage-write.lock`, `unlink .credentials.json` | the same | no |
| Claude Code `~/.claude.json` (account, settings) | `mkdir ~/.claude.json.lock`, `open ~/.claude.json.tmp.<pid>.<hex> O_EXCL`, `write`, `fchmod 0600`, `fsync`, `rename` (the very first, with no `~/.claude.json` yet, is a `link` of the temp file); 7 such writes in one first turn; a copy into `~/.claude/backups/.claude.json.backup.<ms>` written in place | `mkdir` directory | no for `~/.claude.json`; the backups are written in place |
| Claude Code conversation `~/.claude/projects/<cwd>/<session>.jsonl` | per batch: `open O_WRONLY\|O_APPEND`, one `write` (228 B to 57 KB), `close`; no `fsync` | none | the last line can be partial after a cut; earlier lines are not rewritten |
| Claude Code `~/.claude/sessions/<pid>.json` | `open` without `O_TRUNC`, `write`, `ftruncate`; removed at exit | none | yes, in place, but per process |
| Codex `~/.codex/auth.json` (login), refresh, API-key login, sign-out | `flock(LOCK_EX)` on `~/.codex/auth.lock`, `flock(LOCK_EX\|LOCK_NB)` on `~/.codex/auth.json.lock`, `open ~/.codex/.auth-XXXXXX O_EXCL`, one `write` (453 B), `fsync`, `rename` over; sign-out `unlink`s under the same locks | `flock` on two files, taken **after** the network refresh | **No**: temp, fsync, rename |
| Codex conversation `~/.codex/sessions/YYYY/MM/DD/rollout-<time>-<thread>.jsonl` | one `open O_RDWR\|O_APPEND` per run, writes from several threads, no `fsync` | `flock(LOCK_EX\|LOCK_NB)` on `~/.codex/thread-writer-locks/<thread>.lock` and `.coordination.lock` | last line can be partial |
| Codex state | `state_5.sqlite`, `logs_2.sqlite`, `thread_history_1.sqlite`, `goals_1`, `memories_1`, `queue_1`: SQLite in WAL mode with `-shm` | POSIX `fcntl` byte-range locks, shared memory | SQLite's own guarantees on one kernel; not across machines |
| OpenCode `~/.local/share/opencode/auth.json` (login), refresh | `open O_WRONLY\|O_CREAT` (**no** `O_TRUNC`, no temp file), one `write` (168 B), `ftruncate(168)`, `close`, `chmod` | **none** seen | **Yes**: rewritten in place. Between `open` and `write` a reader sees the old login; between `write` and `ftruncate`, the new bytes followed by the old file's tail when the old one was longer, which is not valid JSON |
| OpenCode conversation `~/.local/share/opencode/opencode.db` | SQLite WAL: `-wal` writes, `fsync`, checkpoint into the db at exit, `-wal` truncated and removed | `fcntl` locks, `-shm` | as SQLite; not across machines |

**Raw traces.** The syscall table's rows for Claude Code and Codex and
the Codex and Claude Code refresh claims below rest on `summary-<step>.txt`
only: the raw trace was lost to a scrub fault. OpenCode's rows rest on its
traces (`raw/a3/opencode/*.strace*`, long ones as head and tail). The
`.out` files, `proxy-requests.log` and `model-requests.log` are intact.

Two processes refreshing the same expired login at once
(`raw/a3/*/proxy-requests.log`, which records the refresh token each
request carried):

- **Codex: both refreshed.** Two `codex exec` 12 ms apart each read
  `auth.json` and each sent `refresh_token: test-refresh`. The second took
  `auth.lock` after the first had renamed its result in, read `auth.json`
  again and did not write its own (the file holds `test-refresh-2`, the
  first one's). So the lock covers the write, not the request: a server
  that rotates refresh tokens sees the old one presented a second time.
  What the vendor's server does with that is **not shown** (needs a real
  login).
- Claude Code: one refresh for two processes, but the second process
  reached its token check after the first had written, so the
  `.oauth_refresh.lock` was not contended here. A4 holds the refresh open
  3 s: still one refresh, the second process waited on the lock.
- OpenCode: one refresh for two processes; why the second did not
  refresh is not established.

Not observable without a real login: the vendors' answers (rotation,
reuse detection, revocation of a token family), a refresh triggered by a
401 mid-turn instead of a known expiry, Claude Code's profile and
role fetches that follow a refresh (they got 404 here), OpenCode's
interactive `auth login` and `auth logout` (they wait on a terminal
prompt; the traced `auth logout` wrote nothing in 120 s).

What this means for the plan: Claude Code and Codex never leave a
half-written login, so a cut link can only leave the old or the new file,
plus temp files and, for Claude Code, a lock directory that outlives a
killed process. OpenCode can leave a corrupt `auth.json`. Claude Code's locks are directories beside the login (`mkdir`), Codex's
are `flock`s on files beside it; whether either holds between two
machines depends on how the home is shared, which this spike did not test.

Scripts: `a3-install.sh`, `a3-trace.sh`, `a3-reset.sh`, `a3-run.sh`,
`a3-summarize.py`, `a3-mockmodel.py`, `a3-oauthproxy.py`. Raw:
`raw/a3/<agent>/`: `steps.log`, `<step>.strace` (OpenCode only: the first
and last 200 lines for the traces over 300 KiB, in `.head-tail.txt`),
`summary-<step>.txt` (the calls per file), `<step>.out`, the login file before and after,
`proxy-requests.log`, `model-requests.log`.

## A2. The brake

`scripts/a2-brake.sh 11500` on the server, under the lock. Session VMs
were raised to 12 GiB (`scripts/a2-config.sh raise`, put back with
`restore`): at the default 8 GiB three VMs cannot exhaust 32 GiB. Floor:
the larger of 2 GiB and a tenth of MemTotal, 3208 MiB (the server's log
says the same). Clock: seconds from the start of the fill. Digest:
`raw/a2/summary.txt` (`scripts/a2-summary.py`).

| Question | Verdict | Numbers |
| --- | --- | --- |
| Part 1: three Standard VMs each fill 11.5 GiB. Does the brake stop the host running out? | **pass** | brake froze every VM at +57 s at 3141 MiB available; lowest 2951 MiB; 301 s under the floor; no OOM line in the kernel log (`raw/a2/summary.txt` read the whole log; `raw/a2/kernel.log.head-tail.txt` keeps only its ends) |
| Does the control plane answer while VMs are frozen? | **pass** | 506 `cloudfield sessions` calls, 0 failed, slowest 0.13 s |
| Does the guard then save the frozen VMs to disk and let the rest run? | **fail** for the three filling VMs | it saved only a fourth, idle VM (`run-gw74evssyw`, a leftover of an aborted start). The three stayed frozen from +65 s until they were killed at +360 s. Each had a `cloudfield ssh` command in flight, and `saveCandidate` skips a run that `heldAwakeLocked` reports busy ("a delivery, exec or browser operation is in flight": `internal/scheduler/vm_memory.go:427`, `internal/scheduler/sleep.go:579-580`). The `ssh` stream on V1 stopped at the freeze |
| Does sshd on the host answer? | **not shown** | the probe used `/dev/tcp` under `dash` and failed every time, before the fill too; needs the corrected `bash -c` probe (now in the script) run again |
| Part 2: a host process takes memory, the brake freezes the VMs, then `aether.slice` is frozen as a host group freeze is, then memory returns. Does the brake's thaw undo the group freeze? | **pass**: no | the brake set each unit's `cgroup.freeze` back to 0 from +407 s, but `cgroup.events` stayed `frozen 1` for every VM until the slice was thawed at +469 s (62 s) |
| What does the guard do meanwhile? | **shown** | it saved W2 at +402 s, before the slice freeze. Its wake at +436 s spent 32.4 s in the unit step and finished at the slice thaw (`wake steps ... unit_ms=32351.5`). W1 was saved at +470 s, after the host had memory again, and woken 0.6 s later |

What this means for the plan: the brake and a group freeze can share the
slice without fighting, because the effective state is the OR of both. A
guard wake on a host whose group is frozen blocks until the thaw, so a wake
must check the group freeze first. A VM with a `cloudfield ssh` command in
flight can be neither saved nor run while memory is short.

## A4. The Refresh gate

The gate: two sessions refresh one expired login at the same moment, on
two machines, while the link is cut; afterwards the login file is whole and
a third session still signs in. It needs a spare login, so this spike ran
only its mechanics with real agent CLIs and a fake login, and leaves the
gate as scripts. Scripts in `scripts/refresh-gate/`, each with a header
saying where it runs:

- `force-window.py <claude|codex> <home>`: makes the login due for a
  refresh at the next start. Claude Code: `claudeAiOauth.expiresAt` = now
  minus 1 s. Codex: the `exp` claim of `tokens.access_token` = now minus
  60 s (header and signature kept) and `last_refresh` = 2020;
  `last_refresh` alone did not make Codex 0.173.0 refresh
  (`raw/a4-run1/`). Prints no token.
- `check-login.py <claude|codex> <home> [<digest before>]`: parses the
  login, checks its fields, prints a sha256 prefix and what a cut can leave
  beside it (temp files, lock directories). Prints no token.
- `cut-at-window.sh <claude|codex> <home> <log>`: waits for the refresh
  window (`TRIGGER_CMD`; default Claude Code's `.oauth_refresh.lock`
  directory, Codex's `.auth-` temp file), runs `CUT_CMD`, and runs
  `HEAL_CMD` `CUT_SECONDS` later. The hooks are any "cut the link now" and
  "heal it" commands.
- `refresh-gate.sh`: the gate, **not run**. Two Enhanced sessions A and B
  start together on the forced login with the cut armed; then C. Pass when
  the file parses with its fields, C answers, and neither A nor B shows a
  sign-in error. Enhanced because of #1496.
- `mock-run.sh <claude|codex> <contend|cut|rotate>` and `mock-fetch.sh`:
  the mock run below.

Mock run (`raw/a4/<agent>-<scenario>/`): two processes A and B of the real
CLI share one scratch home with the fake login; the A3 proxy holds every
token request 3 s; then C runs. The mock model does not check tokens, so C
answering shows only that the login file is usable.

| Scenario | Claude Code 2.1.335 | Codex 0.173.0 |
| --- | --- | --- |
| contend: both start at once | one token request; B waited on the lock; file changed and whole; A, B, C answered | **two** requests with the same refresh token; file whole (one result kept); A, B, C answered |
| cut: the proxy closes held requests without an answer, healed 5 s later | request 1 cut; a second request with the **old** refresh token 3 s later succeeded; file whole; all answered | both requests cut; both retried with the old token and succeeded; B logged `Failed to refresh token: Account credentials changed during refresh.`; file whole; all answered |
| rotate: the proxy refuses a refresh token seen before (a model, not a vendor measurement) | one request, no refusal | the second request got 400 `invalid_grant`; the file kept the first result; neither A nor B showed an error; C answered |

Verdicts: the file is never left half-written by either agent under a cut:
**pass** (mock). Claude Code serialises a refresh on one machine; Codex
sends the same refresh token twice, so a vendor that rotates and detects
reuse could revoke the login: **not shown** (needs the real gate). Whether
the lock directories and `flock`s hold across two machines: **not shown**.

The real gate, for a person with a spare login (never a personal one):

1. Sign the spare login in, inside a member home on the primary, with the
   agent's own `login` command in a session of that member.
2. Copy `scripts/refresh-gate/` to the primary; link `cloudfield` as that
   member.
3. Pick the hooks: `CUT_CMD` cuts the link between the two machines,
   `HEAL_CMD` heals it (track B's `scripts/fault.sh cut` and `heal`).
4. Run, once per agent:
   `AGENT=claude MEMBER_HOME=/var/lib/aether/homes/<member id> CUT_CMD='...' HEAL_CMD='...' PLACE_A='...' PLACE_B='...' sh refresh-gate.sh`,
   with `PLACE_A` and `PLACE_B` putting A and B on different machines.
5. For Codex, set `TRIGGER_CMD` to something that sees the request leave
   (the default trigger, the temp file, opens after the request is
   answered, so the cut would miss it).
6. Read `refresh-gate-out/events.log`: the last line is the verdict.

## Files

- `scripts/`: every script that ran, each with a header saying where it
  runs. `h.sh`, `bg.sh`, `bgcf.sh`, `waitunit.sh`, `fetch-a1.sh`,
  `scrub.sh` run in the lead's sandbox; the rest on the machine.
- `raw/01-build.log`, `02-install.log`, `03-member.log`, `prep.log`: the
  install.
- `raw/a1/<run>/`: `events.log` (what the script did, host clock),
  `freeze.log`, `state.log`, `sessions.log`, `control.log`,
  `guestclock.log`, `ssh.*.log`, `attach.S.*.log`, `logs.*.log`,
  `agentlog.*.txt`, `ticks.*.txt`, `timeline.*.jsonl`, `journal.log` (the
  server), `kernel.log` (kept as `kernel.log.head-tail.txt`, its first and last
  200 lines; the sizes are on the first line), `final.log`. `raw/a1/try/` is the first trial
  (30 s, shorter turn). `raw/a1/summary.txt` is the digest. Follow-ups:
  `raw/a1/F1-ba-alone`, `R-slice-30`, `-60`, `-300-long`, `R2-slice-300`,
  `rtime-4`, `rtime-8`, `2e`.
- `raw/a2/`, `raw/a3/<agent>/`, `raw/a4/<agent>-<scenario>/`: see their
  sections.
- The compressed raw traces of Claude Code and Codex and `raw/a2/mem.log.gz`
  were corrupted by a scrub run over compressed files and are not in this
  tree. `mem.log` and OpenCode's traces were fetched again from the test
  machine; `raw/a2/mem.log.head-tail.txt` and the OpenCode `.strace`
  files are scrubbed text. The test machine no longer holds the final runs
  of Claude Code or Codex, so only their `summary-<step>.txt` files remain.
- Raw text files are scrubbed of the machine's name, addresses and key
  fingerprints (`scripts/scrub.sh`). Run ids, the test member id and the
  workspace id are test data.
