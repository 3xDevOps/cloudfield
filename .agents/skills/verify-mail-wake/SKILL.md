---
name: verify-mail-wake
description: "Model-check how the server wakes a session for unread mail against the agent's own `inbox --wait N` call (internal/coord/acp_wake.go wakeEnhanced, readInTurn, markWokenLocked; internal/coord/mailbox.go Inbox, waiter, releaseWaiter, wakeInbox; acp_wake.go MailOwedAgain; internal/store/coord.go DeliverRunMessages). Use before and after any change to those functions, to s.inboxConsumers, s.enhancedWoken, s.enhancedClears, s.enhancedReads, inboxAdmissionLock or enhancedWakeLock."
---

# Verify mail wake

For eligible unread mail, the server can prompt an idle session's
agent to read its inbox (a *wake*). The agent can also wait for mail
itself with `cloudfield-internal inbox --wait 30`.
The wait can outlast a turn. `MailWake.tla` is a bounded TLA+ model
of four actors on one session: a sender, the agent's turns, its inbox
calls, and the server's wake, whose turns the model provider can refuse.
It checks three rules.

| Rule | Promise | Harm when broken |
|---|---|---|
| `WokenMailWasHanded` | Whenever no inbox call and no agent turn is in flight, every unread message the server marked woken was handed in a wake prompt, or was read in a turn: returned by an inbox read that began and was answered in one agent turn which ended with `end_turn` (`readInTurn`). | An incorrect mark can leave the session idle with unread mail. |
| `PromptNeverRacesInboxWait` | When a wake is about to write a mail prompt, no waiting inbox call of the session is registered: a registered call suppresses the mail prompt even if it misses the mail. Registration during the write waits for the admission lock. | A prompt could duplicate mail returned by the wait and spend a turn or steer. |
| `RefusedMailIsOwedAgain` | After the refusal count resets and `MailOwedAgain` runs, check when no inbox call, turn or wake is in flight. Unread mail last prompted in a turn refused before the reset must be unmarked unless read in a turn. | The mail of a refused turn can leave the session idle after recovery. |

Quotations from the coordination guide refer to product commit `7e626c3bb`.

`WokenMailWasHanded`: docs/coordination.md, "A session owes a
wake while it has unread mail that no wake has yet started a turn for",
and "a `coord.inbox` read that began and was answered during one turn
settles the wake for the batch it returned once that turn ends with
`end_turn`"; the code is `readInTurn`, `noteRead` and `readWritten`.
`PromptNeverRacesInboxWait`: `wakeEnhanced` orders the prompt against
waiter registration with `inboxAdmissionLock`. For a Standard Codex
session, docs/coordination.md says "Mail that a
`cloudfield-internal inbox --wait` is waiting for goes to that call
instead". The same lock orders the native hook path (`hook_socket.go`),
which the model leaves out.

For `RefusedMailIsOwedAgain`, see [when the refusal count resets](../../../docs/enhanced-sessions.md#a-conversation-the-provider-keeps-refusing).
After a reset, `endRefusals` calls `MailOwedAgain` in
`internal/coord/acp_wake.go`. It clears the wake marks and increments
`s.enhancedClears[run]` so a wake already in flight cannot restore stale marks.

These are bounded model checks. A pass does not establish them for all server paths.

## Files

- `MailWake.tla`: the model. Each action names the code it stands for.
- `MailWakeHanded.cfg`: checks `WokenMailWasHanded` and deadlock.
- `MailWakeRace.cfg`: checks `PromptNeverRacesInboxWait` and deadlock.
- `MailWakeRefused.cfg`: checks all three rules and deadlock on an Enhanced
  session whose turns the model provider can refuse.
- `view.mjs`: plain-English labels for the `statechart` report.
- `mail_wake_test.go.txt`: Go tests of the first two rules on the real code. The
  suffix keeps it out of Go package discovery and `gofmt -l .`.
- `run-go-tests.sh`: runs those tests in a throwaway worktree.

## Does a change touch the verified code?

From the repository root:

```sh
git diff 64ab1b3c4934582c5966c5da81bda0b51b0d9596 -- internal/coord internal/store/coord.go internal/store/coord_observer.go internal/scheduler/acp_session.go internal/scheduler/refused_turns.go
```

Since the sync commit, the model has incorporated the reader guard and
`MailOwedAgain` reset. The final `wakeEnhanced` mark requires `!reading`,
`!quietHeld` and an unchanged `s.enhancedClears[run]`. The model omits quiet mail.

The change needs this check when it touches any function in the
[coverage record](#coverage-record), or any other code that reads or
writes the state the rules guard:

```sh
git grep -n -e inboxConsumers -e enhancedWoken -e enhancedClears -e enhancedReads -e markWokenLocked -e inboxWaiters -e inboxAdmissionLock -e enhancedWakeLock -- internal ':!*_test.go'
```

At the sync commit this lists these files only:
`internal/coord/acp_wake.go`, `internal/coord/children.go`,
`internal/coord/coord.go`, `internal/coord/hook_socket.go`,
`internal/coord/hook_wait.go`, `internal/coord/mailbox.go`,
`internal/coord/socket.go`. The current list also includes
`internal/coord/quiet.go` (`owedMail` reads marks). Inspect new matches
for changes to guarded state.

Besides `wakeEnhanced`'s final `markWokenLocked` call, the model covers
`MailOwedAgain` and pruning of `s.enhancedWoken` in `unwoken`. It omits these paths.

- `acp_wake.go` `wakeEnhanced`, typed path: a held typed wake whose notice
  is settled (`HoldWake` returns `settled`) marks the listed mail woken.
- `acp_wake.go` `TypeHeldWake`: marks the mail it types a line for.
- `children.go` `notifyRun`: a server notice stored to a session with no
  sandbox (`stored` true and `SandboxNone`) is marked woken without a
  prompt, so it starts no sandbox by itself (docs/coordination.md: "The
  server's own notices ... never start one"). Peer mail from
  `sendMessage` is never marked that way.
- `acp_wake.go` `quietMail` uses `ListQuietRunMessageIDs` in
  `internal/store/coord_observer.go`. Self-sent `NotifyQuiet` notices
  stay quiet. Below the inbox limit, while `Config.SuccessStands` holds,
  stored quiet mail and non-reopening mail other than the session's own
  wait notices are quiet too (see `reopeningMail`).
  Quiet mail alone can trigger a steer in a working turn. Without a
  steerable turn it starts no turn and is held unmarked. Loud mail can
  carry quiet IDs with it. Admission rechecks loud mail in case a success
  made it quiet. The hook wait path (`wakingMail`) filters quiet mail.
- `socket.go` `Release` deletes the session's wake state, and
  `wakeEnhanced` deletes it after a refusal from an earlier opening of
  the agent's session (`enhancedRefusals`).

## Run the check

Get TLC and Java, and run, with the `statechart` skill
([`../statechart/SKILL.md`](../statechart/SKILL.md)). It says how to
locate or install the tools. Pass it absolute paths. Run it three times,
each time with a new output folder outside the checkout, such as one
under `/tmp`:

1. spec `MailWake.tla`, config `MailWakeHanded.cfg`, view `view.mjs`;
2. spec `MailWake.tla`, config `MailWakeRace.cfg`, view `view.mjs`;
3. spec `MailWake.tla`, config `MailWakeRefused.cfg`, view `view.mjs`.

Read each `report.md` with the `statechart` skill.

Then run the Go tests that tie the model to the code, from the repository
root. The existing ones:

```sh
go test ./internal/coord -run 'TestEnhancedWakeOncePerUnreadSet|TestWakeLeavesMailToAnInboxWait|TestMailStaysOwedWhenRefusalsEndBeforeItsWakeMarksIt' -count=1
```

The skill's own:

```sh
sh .agents/skills/verify-mail-wake/run-go-tests.sh
```

The script makes a new directory with `mktemp -d`, adds a detached
worktree of `HEAD` there, writes `git diff HEAD -- internal` to a file in
that directory and applies it, copies `mail_wake_test.go.txt` in as
`internal/coord/verify_mail_wake_test.go`, runs
`go test ./internal/coord -run TestVerifyMailWake -count=1 -v`, attempts to remove
only that worktree and directory, and exits with `go test`'s status. It
stops before the test if the worktree or the patch fails. It carries your
uncommitted changes to tracked files under `internal/`; a new file you
have not added with `git add` is left out. Nothing is added to your
checkout.

| Test | Rule | What it does |
|---|---|---|
| `TestVerifyMailWakeMailArrivingAsAnInboxWaitEndsIsWoken` | `WokenMailWasHanded` | route: the message arrives as the wait ends |
| `TestVerifyMailWakeMailOfAFailedInboxCallIsWoken` | `WokenMailWasHanded` | route: the call fails after its read |
| `TestVerifyMailWakeMailLeftOutOfAFullBatchIsWoken` | `WokenMailWasHanded` | route: the batch is full |
| `TestVerifyMailWakeMailAnInboxCallOutsideATurnReturnsIsWoken` | `WokenMailWasHanded` | route: the call returns the message outside a turn |
| `TestVerifyMailWakeMailAfterAnInboxWaitIsWoken` | control | a message sent after the call returned wakes |
| `TestVerifyMailWakeMailAnInboxCallOutsideATurnReturnedIsWokenAfterIt` | control | the outside-a-turn call without an injected pause checks the prompt for that message |
| `TestVerifyMailWakeInboxCallWaitsForAPromptBeingWritten` | `PromptNeverRacesInboxWait` | holds a wake inside `Waker.Wake` and wants an inbox call started then to wait for it |

The four route tests hold an inbox call inside
`CountUndeliveredRunMessages`, after its last read and before
`releaseWaiter`, let the 50 ms test sweep run, and want a wake. The pause
only widens a window the code has. The fake waker has no agent turn in
flight, so every test call runs outside a turn. The last test targets the race exposed when
`inboxAdmissionLock` is dropped from `waiter` or from the `wakeEnhanced`
callback.

## Expected results

These are historical reference results. Confirm them on the revision under test.

Run 1 (`MailWakeHanded.cfg`, about 30 seconds): `TLC reached 2,840,146
states`, and `## Rules that hold`: `WokenMailWasHanded, NoDeadlock`.

Run 2 (`MailWakeRace.cfg`, about 5 seconds): `TLC reached 298,161
states`, and `## Rules that hold`: `PromptNeverRacesInboxWait,
NoDeadlock`.

Run 3 (`MailWakeRefused.cfg`, about 20 seconds): `TLC reached 1,822,539
states`, and `## Rules that hold`: `RefusedMailIsOwedAgain,
WokenMailWasHanded, PromptNeverRacesInboxWait, NoDeadlock`.

Expect the existing Go tests to pass and `run-go-tests.sh` to exit 0 with all seven
tests passing.

Try each fault separately in a disposable worktree. In `wakeEnhanced`,
remove `!reading &&` from the final guard on `markWokenLocked`.
In `WakePrompt`, set `wpc' = "mark"`. Repeat run 1 and `run-go-tests.sh`.
Expect `WokenMailWasHanded` to break in 12
steps ending "the wake sees the inbox call and writes no mail prompt; the
wake marks the mail woken", and the four route tests should fail. Look for the log
`while the inbox call holds its waiter: N message(s) marked woken, 0 prompts`
(N is 2 for the full batch, 1 otherwise). The assertion is `a message stays unread and no wake was sent for it`. Drop the scratch change.

For run 3, drop the `s.enhancedClears` comparison in `wakeEnhanced`.
Add `_ = clears` above that guard so Go still compiles. In `WakeMark`,
set `woken' = woken \cup ids`. Rerun the model and existing Go tests.
Expect `RefusedMailIsOwedAgain` to break in 10 steps. Check the last
`WakeMark` in `tlc.out`. It adds the message to `woken` even if the chart
label says it was left unmarked.
`TestMailStaysOwedWhenRefusalsEndBeforeItsWakeMarksIt` should fail with
`no enhanced wake`. Drop the scratch change.

## When a check fails

- Any of these is a new break, which is your change's until you prove
  otherwise:
  - any run reports a rule broken;
  - a Go test fails;
  - a state count moved without a model change: diff the model.
- Before calling it a bug, replay the path against the real code step by
  step. If a step cannot happen in the code, the model is wrong: fix the
  model and explain the mismatch. If the trace is feasible and violates the promise, report a
  bug with the path in the code's words. Never weaken a rule or narrow
  the model to make it pass.

## Map from model to code

The paths below are relative to `internal/`. Atomicity is a model assumption where the mapping combines operations.

| Action | Code | Atomic |
|---|---|---|
| `SendAppend` | `coord/mailbox.go` `sendMessage` -> `appendRunMessage` | one store transaction |
| `SendWakeInbox` | `coord/mailbox.go` `wakeInbox` -> `coord/acp_wake.go` `offerWakeLocked` -> `wakeEnhancedLocked` | `s.mu` |
| `TurnStarts`, `TurnEnds` | the agent session's turn state, as `scheduler/acp_session.go` `AgentTurn` and `AgentTurnStop` report it; a delivered wake starts a turn when idle or steers a busy Standard Codex session (`WakePrompt`) | one state change of the agent session |
| `TurnEnds`, its refused branch | `scheduler/refused_turns.go` `turnEnded`, for a turn that ended with `refusal`: the count goes up. Only an Enhanced session has one | `Scheduler.mu` |
| `RefusalsEnd` | `scheduler/refused_turns.go` `endRefusals` -> `clearRefusalsLocked`: a turn that ended otherwise, or a new conversation, model, login or mode | `Scheduler.mu` |
| `MailOwedAgain` | `coord/acp_wake.go` `MailOwedAgain`, called by `endRefusals` after it let `Scheduler.mu` go: forgets the marks and moves `s.enhancedClears[run]` | `s.mu` only, not `enhancedWakeLock` |
| `InboxBegins` | `coord/mailbox.go` `Inbox` -> `coord/acp_wake.go` `turnBegun` | one read of `AgentTurn` |
| `InboxRegister` | `coord/mailbox.go` `waiter` | `inboxAdmissionLock`, then `s.mu` |
| `InboxFirstRead`, `InboxSecondRead`, `InboxLastRead` | `coord/mailbox.go` `Inbox`, its three `DeliverRunMessages` calls; `store/coord.go` `DeliverRunMessages`: `ackBatch` (first read only, with the agent's token), the outstanding batch alone, or a new batch cut by `batchFit` | one store transaction each |
| `InboxWaitEnds`, `InboxCancelled` | `coord/mailbox.go` `Inbox`, the `select` on the waiter channel or timer, or cancellation via `ctx.Done` or `s.serveCtx.Done` | one select |
| `InboxReturns`, `InboxFails` | `coord/mailbox.go` `Inbox` after its last read: `GetCoordReport` for correlated messages, `CountUndeliveredRunMessages`, then `coord/acp_wake.go` `noteRead`; or a fatal error (`store.ErrNotFound` on report lookup is ignored) | `noteRead` is one `s.mu` section; the store calls before it change nothing the model reads |
| `InboxRelease` | `coord/mailbox.go` `releaseWaiter`, deferred in `Inbox` | `s.mu` only, not `inboxAdmissionLock` |
| `InboxResponds`, `InboxResponseLost` | `coord/socket.go` writes the response, then `coord/acp_wake.go` `readWritten`; or the write fails | `readWritten`: one `AgentTurn` observation, then `s.mu`, modeled together |
| `WakeStartSpawned`, `WakeStartSweep` | `coord/acp_wake.go` `wakeEnhanced` entry (`Waker.Wakeable`, then `enhancedWakeLock`), from `wakeEnhancedLocked`, `sweepEnhancedWakes` or `WakeIdle` | `enhancedWakeLock`: serializes the body per run after the wakeability check |
| `WakeList` | `coord/acp_wake.go` `wakeEnhanced` -> `ListUnackedRunMessageIDs` | one store call |
| `WakeUnwoken` | `coord/acp_wake.go` `readInTurn`, then `unwoken` | merged, see below |
| `WakeRefused`, `WakeAdmitted` | `cfg.WakeAdmission` refusing, or running the callback, which takes `inboxAdmissionLock` and reads `s.inboxConsumers[run]` and `s.enhancedClears[run]` under `s.mu` | admission, then `inboxAdmissionLock` |
| `WakePrompt`, `WakePromptFails` | the callback returns without a mail prompt when it sees a reader. Otherwise the model requires `Wakeable` for a successful prompt. `cfg.Waker.Wake` returning `domain.ErrPromptRefused` counts as handed. Other errors skip the mark | still under `inboxAdmissionLock` |
| `WakeMark` | `coord/acp_wake.go` `markWokenLocked`, when `!reading`, `!quietHeld` and `s.enhancedClears[run] == clears` | `s.mu` |

`WakeUnwoken` combines `readInTurn` and `unwoken`. The former snapshots
the read under `s.mu`, checks turn completion outside it and can cache
the result. The latter prunes `s.enhancedWoken` under `s.mu`. The model
abstracts away intervening read updates, turn completion, quiet-mail
lookup and concurrent resets. Check those interleavings separately.

The state: `admissionHeld` is the wake between `WakeAdmitted` and the end
of its prompt; `InboxRegister` waits for it. `batch` is the unread
messages stamped with a `delivery_token`. `InboxRelease` sets `tokenHeld`
before the response write. `InboxResponseLost` leaves it set, so the
model can allow an ack the CLI could not make after a lost first reply.
`readIds`, `readTurn` and `readWr` represent `s.enhancedReads[run]`.
`turn` is the agent turn in flight, 0 for none; `normal` holds the turns
that ended with `end_turn`. In the model, `kind` is the session: "enhanced" is wakeable
only with no turn in flight, and `AgentTurn` reports its turns; "codex"
is wakeable mid-turn (a steer), and `AgentTurn` reports none, so its
reads never settle a wake. The model assumes append order matches
batch order (`created_at, rowid`).

`refusing` records whether the refusal count is positive, `clearing` the step
between `endRefusals` and its `MailOwedAgain`, and `cleared` whether
`s.enhancedClears[run]` moved since the wake's callback read it.
`turnMail`, `refusedMail` and `owedAgain` track the rule. The model
allows failed wakes through `WakeRefused` and `WakePromptFails` but
does not enforce the server's stop after three consecutive refusals.

### Mapping a code change to a model change

- A lock added to or removed from a function: change which actions are
  disabled while it is held. Dropping `inboxAdmissionLock` from `waiter`,
  or from the `wakeEnhanced` callback, means deleting `~admissionHeld`
  from `InboxRegister`.
- A store call or critical section split in two: split the action in two,
  with a new `cpc` or `wpc` value between them.
- A change to what `DeliverRunMessages` returns or stamps: change
  `Deliver`.
- A change to when a read settles a wake (`noteRead`, `readWritten`,
  `readInTurn`, `turnBegun`): change `InboxReturns`, `InboxResponds` and
  `ReadInTurn`, and the rule text if the promise changed on purpose.
- A change to when the count of refused turns starts again, or to what
  `MailOwedAgain` clears or locks: change `RefusalsEnd`, `MailOwedAgain`
  and `WakeMark`.
- A new caller of `wakeEnhanced` or of `markWokenLocked`, or new code that
  writes `s.enhancedWoken`, `s.enhancedReads`, `s.inboxConsumers` or the
  unread mail: a new action, or new starts for the existing ones.
- A new branch in `wakeEnhanced` that returns before `markWokenLocked`, or
  marks under a new condition: change `WakePrompt`'s next `wpc` or
  `WakeMark`.
- A change to when `Inbox` reads, waits, fails or releases: change the
  `cpc` actions to match the new order.

## Bounds, assumptions and what is not covered

- Bounds: one session, Enhanced and Codex (Enhanced alone in run 3, the
  only one with refusals); 2 messages; 1 agent turn that
  no wake starts, plus one per idle wake prompt; 2 wakes from the sweep or a
  turn end, plus at most one per stored message; waiting inbox calls made one
  after the other, 2 in run 1 and 1 in runs 2 and 3 (the recorded two-call variant of run 2 took
  2,840,146 states and about 30 seconds, and passed).
- Assumed: admission either runs the callback or refuses. Any non-empty
  prefix of the unread messages can fill a batch. The agent's
  conversation and agent session stay the same.
- Not modeled: a new conversation or a reopened agent session
  (`ConversationCleared`, `enhancedOpens`, `enhancedRefusals`); the
  100-message inbox limit; inbox reads without `--wait` and the
  acknowledging calls (`AckOnly`) that `internal/coordcli/inbox.go` makes
  (the model acknowledges only through a waiting call's first read); a
  batch an earlier server stamped that `batchFit` splits; typed wakes
  (`HoldWake`, `TypeHeldWake`); overlap steers, which a callback that saw
  an inbox call can still write; the timing of the retry loop in
  `wakeEnhancedLocked`; the hook path in `hook_socket.go` and
  `hook_wait.go`; the other writers of `s.enhancedWoken` listed above; and
  the wait notices in the prompt.
- Not checked: that a wake is eventually sent (liveness); that a message is
  never announced twice. In the model, since a wake marks only the IDs it just prompted
  for, `woken` stays inside `prompted` in every state, so
  `WokenMailWasHanded` catches a change to the marking but not mail left
  owed with no wake to come, for example by a change in `Inbox`.

## Coverage record

The last full sync was at `64ab1b3c4934582c5966c5da81bda0b51b0d9596`.
The list includes [later changes to the wake guards](#does-a-change-touch-the-verified-code)
and the refusal handling added in `13351eb6f`, including `MailOwedAgain`
and the new `internal/scheduler/refused_turns.go` file.

- `internal/coord/acp_wake.go`: `WakeIdle`, `offerWakeLocked`,
  `sweepEnhancedWakes`, `wakeEnhancedLocked`, `wakeEnhanced` (typed false),
  `markWokenLocked`, `MailOwedAgain`, `unwoken`, `enhancedWakeLock`, `noteRead`,
  `turnBegun`, `readWritten`, `readInTurn`.
- `internal/coord/mailbox.go`: `Inbox`, `sendMessage`, `appendRunMessage`,
  `waiter`, `releaseWaiter`, `wakeInbox`.
- `internal/coord/socket.go`: the response write and `readWritten` call in
  the request loop.
- `internal/coord/coord.go`: `inboxAdmissionLock`.
- `internal/store/coord.go`: `DeliverRunMessages`, `ackBatch`,
  `outstandingToken`, `batchFit`.
- `internal/scheduler/acp_session.go`: `Scheduler.Wakeable`, `AgentTurn`,
  `AgentTurnStop`, as abstracted for the two session kinds.
- `internal/scheduler/refused_turns.go`: `turnEnded`, `endRefusals`, `clearRefusalsLocked`.
- Left out on purpose: `internal/coord/children.go` `notifyRun`,
  `internal/coord/socket.go` `Release`, the typed path of `wakeEnhanced`
  and `TypeHeldWake`.

Move the sync commit only after you confirm that the model describes the
code at the new commit, and the expected results above are what the check
reports there. For drift that built up across commits made without this
skill, use the `maintain-formal-verification-skill` skill
([`../maintain-formal-verification-skill/SKILL.md`](../maintain-formal-verification-skill/SKILL.md)).
