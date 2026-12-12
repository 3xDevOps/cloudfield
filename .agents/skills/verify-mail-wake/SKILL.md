---
name: verify-mail-wake
description: "Model-check how the server wakes a session for unread mail against the agent's own `inbox --wait` call (internal/coord/acp_wake.go wakeEnhanced, markWokenLocked; internal/coord/mailbox.go Inbox, waiter, releaseWaiter, wakeInbox; internal/store/coord.go DeliverRunMessages). Use before and after any change to those functions, to s.inboxConsumers, s.enhancedWoken, inboxAdmissionLock or enhancedWakeLock, to how a message batch is read, or to the order of the calls in Inbox; and to judge whether such a change loses a wake or prompts an agent its waiting inbox call already serves."
---

# Verify mail wake

When mail arrives for a session whose agent is idle, the server prompts
the agent to read its inbox (a *wake*). The agent can also wait for mail
itself with `cloudfield-internal inbox --wait`. A TLA+ model,
`MailWake.tla`, checks every order of the steps of three actors on one
session: a sender, the agent's inbox calls, and the server's wake. It
checks two rules.

| Rule | Promise | Harm when broken |
|---|---|---|
| `WokenMailWasHanded` | Once no inbox call is in flight that could still return it, every unread message the server marked woken was handed to the agent, in a wake prompt or in an inbox result. | A message marked woken but never handed is never announced: the session sits idle with unread mail and no wake. |
| `PromptNeverRacesInboxWait` | When a wake is about to write its prompt, no `inbox --wait` call of the session is registered: a call registered first takes the mail and no prompt is written, and a call that starts later waits until the prompt is written. | An agent waiting in `inbox --wait` would also be prompted for the same mail, and a turn or steer is spent on mail its call returns. |

Sources: docs/coordination.md ("A session owes a wake while it has unread
mail that no wake has yet started a turn for"; "an earlier registered
consumer keeps priority, but a consumer registered after an admitted frame
cannot revoke the already-accepted wake") and the comment in
`wakeEnhanced`: "the admission lock orders this against the wait's start".

**At the sync commit, `WokenMailWasHanded` breaks on the code.** That is a
known reliability fault, tracked in CLO-159 ("Mail that arrives while an
inbox wait is ending is marked woken but never delivered"). See
[The known break](#the-known-break) and
[When the CLO-159 fix lands](#when-the-clo-159-fix-lands).
`PromptNeverRacesInboxWait` holds.

## Files

- `MailWake.tla`: the model. Each action names the code it stands for.
- `MailWake.cfg`: the code as it is.
- `MailWakeFixShape.cfg`: the same model and bounds with
  `MarkWhileInboxReads = FALSE`, which no code has yet. It lets the check
  see past the known break.
- `view.mjs`: plain-English labels for the `statechart` report.
- `mail_wake_test.go.txt`: Go tests of both rules on the real code. The
  suffix keeps it out of every Go package and of `gofmt`.
- `run-go-tests.sh`: runs those tests in a throwaway worktree.

## Does a change touch the verified code?

From the repository root:

```sh
git diff c99c11f69bb8aac870a40586f2e47ae2ae081b8a -- internal/coord internal/store/coord.go internal/scheduler/acp_session.go
```

The change needs this check when it touches any function in the
[coverage record](#coverage-record), or any other code that reads or
writes the state the rules guard:

```sh
git grep -n -e inboxConsumers -e enhancedWoken -e markWokenLocked -e inboxWaiters -e inboxAdmissionLock -e enhancedWakeLock -- internal ':!*_test.go'
```

At the sync commit this lists these files only:
`internal/coord/acp_wake.go`, `internal/coord/children.go`,
`internal/coord/coord.go`, `internal/coord/hook_socket.go`,
`internal/coord/hook_wait.go`, `internal/coord/mailbox.go`,
`internal/coord/socket.go`. A new file in the list, or a new line in one
of them, is new code on the guarded state: read it and decide whether the
model must cover it.

`children.go` `notifyRun` is the one other writer of `s.enhancedWoken`:
for a server notice stored to a session with no sandbox (`stored` true and
`SandboxNone`), it marks the notice woken without a prompt, so the notice
starts no sandbox by itself (docs/coordination.md: "The server's own
notices ... never start one"). Peer mail from `sendMessage` is never
marked that way. The model leaves these notices out.

## Run the check

Get TLC and Java, and run, with the `statechart` skill
([`../statechart/SKILL.md`](../statechart/SKILL.md)). It says how to
install the tools on this machine. Pass it absolute paths. Run it twice,
each time with a new output folder outside the checkout, such as one
under `/tmp`:

1. spec `MailWake.tla`, config `MailWake.cfg`, view `view.mjs`;
2. spec `MailWake.tla`, config `MailWakeFixShape.cfg`, view `view.mjs`.

Read each `report.md` with the `statechart` skill.

Then run the Go tests that tie the model to the code, from the repository
root. The existing ones:

```sh
go test ./internal/coord -run 'TestEnhancedWakeOncePerUnreadSet|TestWakeLeavesMailToAnInboxWait' -count=1
```

The skill's own, with your uncommitted changes under `internal/`:

```sh
sh .agents/skills/verify-mail-wake/run-go-tests.sh
```

The script makes a new directory with `mktemp -d`, adds a detached
worktree of `HEAD` there, applies `git diff HEAD -- internal` to it,
copies `mail_wake_test.go.txt` in as
`internal/coord/verify_mail_wake_test.go`, runs
`go test ./internal/coord -run TestVerifyMailWake -count=1 -v`, removes
only that worktree and directory, and exits with `go test`'s status. It
stops before the test if the worktree or the patch fails. Nothing is
added to your checkout.

- `TestVerifyMailWakeMailArrivingAsAnInboxWaitEndsIsWoken`,
  `TestVerifyMailWakeMailOfAFailedInboxCallIsWoken` and
  `TestVerifyMailWakeMailLeftOutOfAFullBatchIsWoken` are
  `WokenMailWasHanded`, one per route to it.
  Each holds an inbox call inside `CountUndeliveredRunMessages`, after its
  last read and before `releaseWaiter`, lets the 50 ms test sweep run, and
  wants a wake. The pause only widens a window the code has.
- `TestVerifyMailWakeMailAfterAnInboxWaitIsWoken` is their control: a
  message sent after the call returned.
- `TestVerifyMailWakeInboxCallWaitsForAPromptBeingWritten` is
  `PromptNeverRacesInboxWait`: it holds a wake inside `Waker.Wake` and
  wants an inbox call started then to wait for it. It fails when
  `inboxAdmissionLock` is dropped from `waiter` or from the `wakeEnhanced`
  callback.

## Expected results at the sync commit

Run 1 (`MailWake.cfg`, about 5 seconds), `report.md`:

- `TLC reached 41,665 states`.
- `## WokenMailWasHanded breaks`, `The shortest path has 11 steps`:
  1. another session's message is stored
  2. the agent runs inbox --wait
  3. the inbox call reads 1 message
  4. the inbox call fails after its read
  5. a sweep or turn end starts a wake
  6. the wake lists 1 message unread
  7. the wake checks what is not yet woken
  8. admission runs the wake
  9. the inbox call returns an error and no messages
  10. the wake sees the inbox call and writes no prompt
  11. the wake marks the mail woken

  The TLC actions, in `tlc.out`: SendAppend, InboxRegister,
  InboxFirstRead, InboxFails, WakeStartSweep, WakeList, WakeUnwoken,
  WakeAdmitted, InboxRelease, WakePrompt, WakeMark.
- `## Rules that hold`: `PromptNeverRacesInboxWait, NoDeadlock`.

Run 2 (`MailWakeFixShape.cfg`, about 3 seconds): `TLC reached 36,917
states`, and `## Rules that hold`: `WokenMailWasHanded,
PromptNeverRacesInboxWait, NoDeadlock`.

The existing Go tests pass. `run-go-tests.sh` takes about 25 seconds with
the build, exits 1, and reports, with file and line prefixes, times and
log lines left out:

```
    while the inbox call holds its waiter: 1 message(s) marked woken, 0 prompts
    a message stays unread and no wake was sent for it
--- FAIL: TestVerifyMailWakeMailArrivingAsAnInboxWaitEndsIsWoken
    while the inbox call holds its waiter: 1 message(s) marked woken, 0 prompts
    a message stays unread and no wake was sent for it
--- FAIL: TestVerifyMailWakeMailOfAFailedInboxCallIsWoken
    while the inbox call holds its waiter: 2 message(s) marked woken, 0 prompts
    a message stays unread and no wake was sent for it
--- FAIL: TestVerifyMailWakeMailLeftOutOfAFullBatchIsWoken
--- PASS: TestVerifyMailWakeMailAfterAnInboxWaitIsWoken
--- PASS: TestVerifyMailWakeInboxCallWaitsForAPromptBeingWritten
```

## Tell the known break from a new one

- The known break: run 1 reports `WokenMailWasHanded` broken, run 2
  passes, and the Go output is the one above. Run 2 differs from run 1
  only in the step every route of the known break needs: a wake that saw
  an inbox call marks the mail woken. So while run 2 passes, a
  `WokenMailWasHanded` path in run 1 that differs from the one above is
  another route to the known break. Check that it ends with "the wake sees
  the inbox call and writes no prompt; the wake marks the mail woken", and
  add the route to [The known break](#the-known-break).
- A new break, which is your change's until you prove otherwise:
  - `PromptNeverRacesInboxWait` breaks in either run;
  - run 2 reports any rule broken;
  - a Go test that passes above fails;
  - a state count that moved without a model change means the model
    changed by accident: diff it.
- Before calling it a bug, replay the path against the real code step by
  step. If a step cannot happen in the code, the model is wrong: fix the
  model and say what was wrong. If every step can happen, report it as a
  bug with the path in the code's words. Never weaken a rule or narrow
  the model to make it pass.

## The known break

At the sync commit the code breaks `WokenMailWasHanded`. Every route has
the same end:

1. The agent runs `inbox --wait`. `Service.Inbox` calls `waiter`, which
   counts it in `s.inboxConsumers[run]`. `releaseWaiter` is deferred.
2. Before the call reaches `releaseWaiter`, a wake from
   `sweepEnhancedWakes` or a turn end (`WakeIdle`) runs `wakeEnhanced`.
   `ListUnackedRunMessageIDs` lists a message the call will not return,
   and `unwoken` finds it fresh.
3. The admission callback reads `s.inboxConsumers[run] > 0` as true and
   writes no prompt. The callback returns nil.
4. `wakeEnhanced` calls `markWokenLocked` for every listed ID. Every later
   wake finds them in `s.enhancedWoken[run]` and sends nothing.

The routes differ in why the call does not return the message:

- **The call fails after its read** (the shortest path). Its
  `DeliverRunMessages` stamped the message, then `GetCoordReport` or
  `CountUndeliveredRunMessages` failed, or ctx was done before them.
  `Inbox` returns an error and no messages.
- **The caller goes away.** The wait ends on `ctx.Done`; the call skips
  its last read and returns no messages.
- **The message arrives as the wait ends.** The timer fired and the last
  `DeliverRunMessages` ran just before the message was stored.
  `wakeInbox` started no wake for it, because the call still counted as a
  consumer (`wakeEnhancedLocked`).
- **The batch is full.** `DeliverRunMessages` returns at most
  `store.RunMessageBatchBytes` (16 KiB as printed; `batchFit`), and an
  outstanding batch alone. The call returns the oldest messages with
  `more` set; the rest were listed and marked woken.

The message is announced again only when new mail arrives or after a
server restart. An agent that reads its inbox on its own gets it, but no
wake tells it to. It is exposed in sessions that `Scheduler.Wakeable`
reports wakeable while an inbox call is in flight: a Standard Codex
session on its app-server, or an idle Enhanced session whose agent left an
`inbox --wait` running.

`MailWakeFixShape.cfg` sets `MarkWhileInboxReads = FALSE`: a wake whose
callback saw an inbox call marks nothing, and the mail stays owed. A fix
must be at least this strong for the model to pass. It is not the only
possible fix.

## When the CLO-159 fix lands

The fix is done when `WokenMailWasHanded` holds on the fixed code. In the
same change as the fix, or right after it:

1. **Model.** Change the actions the fix touches to describe the fixed
   code. Most likely that is `WakePrompt`'s next `wpc` (what
   `wakeEnhanced` does after a callback that saw an inbox call), or the
   `cpc` actions (if `Inbox` changes when it reads, fails or releases).
   Use [Mapping a code change to a model change](#mapping-a-code-change-to-a-model-change).
   Delete the constant `MarkWhileInboxReads` from `MailWake.tla` and
   `MailWake.cfg`, and delete `MailWakeFixShape.cfg`.
2. **Run the check** keeps only run 1: delete run 2 from the list.
3. **Expected results.** Run 1 must report no rule broken and
   `## Rules that hold`: `WokenMailWasHanded, PromptNeverRacesInboxWait,
   NoDeadlock`. Write its new state count and run time. `run-go-tests.sh`
   must exit 0 with all five tests passing; replace the expected Go
   output with that.
4. **Able to fail.** Put the old marking back as a scratch change to the
   code and the matching change to the model. Run 1 and the three
   `WokenMailWasHanded` Go tests must fail. Drop the scratch change.
5. **Text.** Delete the CLO-159 paragraph at the top, the
   `MailWakeFixShape.cfg` line in [Files](#files),
   [The known break](#the-known-break), this section, the
   reference to that section in the list of Go tests, and the known-break
   item and the run-2 item in
   [Tell the known break from a new one](#tell-the-known-break-from-a-new-one):
   from then on any broken rule is a new break.
6. **Sync commit.** Set it to the commit with the fix in the
   [coverage record](#coverage-record) and in the `git diff` command of
   [Does a change touch the verified code?](#does-a-change-touch-the-verified-code),
   update the `git grep` file list, and add any function the fix adds to
   the record.

## Map from model to code

"Atomic" says why one model step is one step in the code.

| Action | Code | Atomic |
|---|---|---|
| `SendAppend` | `coord/mailbox.go` `sendMessage` -> `appendRunMessage` | one store transaction |
| `SendWakeInbox` | `coord/mailbox.go` `wakeInbox` -> `coord/acp_wake.go` `offerWakeLocked` -> `wakeEnhancedLocked` | `s.mu` |
| `InboxRegister` | `coord/mailbox.go` `waiter` | `inboxAdmissionLock`, then `s.mu` |
| `InboxFirstRead`, `InboxSecondRead`, `InboxLastRead` | `coord/mailbox.go` `Inbox`, its three `DeliverRunMessages` calls; `store/coord.go` `DeliverRunMessages`: `ackBatch` (first read only, with the agent's token), the outstanding batch alone, or a new batch cut by `batchFit` | one store transaction each |
| `InboxWaitEnds`, `InboxCancelled` | `coord/mailbox.go` `Inbox`, the `select` on the waiter channel or timer, and on `ctx.Done` | one select |
| `InboxReturns`, `InboxFails` | `coord/mailbox.go` `Inbox` after its last read: `GetCoordReport`, `CountUndeliveredRunMessages`, `noteRead`; either returns an error | the outcome is decided here; nothing else in the model reads it |
| `InboxRelease` | `coord/mailbox.go` `releaseWaiter`, deferred in `Inbox`, then the result reaching the agent | `s.mu` only, not `inboxAdmissionLock` |
| `WakeStartSpawned`, `WakeStartSweep` | `coord/acp_wake.go` `wakeEnhanced` entry, from `wakeEnhancedLocked`, `sweepEnhancedWakes` or `WakeIdle` | `enhancedWakeLock`: one wake per run at a time |
| `WakeList` | `coord/acp_wake.go` `wakeEnhanced` -> `ListUnackedRunMessageIDs` | one store call |
| `WakeUnwoken` | `coord/acp_wake.go` `unwoken` | `s.mu` |
| `WakeRefused`, `WakeAdmitted` | `cfg.WakeAdmission` refusing, or running the callback, which takes `inboxAdmissionLock` and reads `s.inboxConsumers[run]` under `s.mu` | admission, then `inboxAdmissionLock` |
| `WakePrompt`, `WakePromptFails` | the callback's empty-prompt return or `cfg.Waker.Wake` (`domain.ErrPromptRefused` counts as handed), and the other `Wake` errors | still under `inboxAdmissionLock` |
| `WakeMark` | `coord/acp_wake.go` `markWokenLocked` | `s.mu` |

`admissionHeld` in the model is the wake between `WakeAdmitted` and the
end of its prompt. `InboxRegister` waits for it. `batch` is the unread
messages stamped with a `delivery_token`; `tokenHeld` is the agent having
that token from a call that returned it. Messages are numbered in the
order they are stored, which is the batch order (`created_at, rowid`).
`InboxRelease` hands the call's result to the agent at once: a response
that is lost after it is the same as `InboxFails`.

### Mapping a code change to a model change

- A lock added to or removed from a function: change which actions are
  disabled while it is held. Dropping `inboxAdmissionLock` from `waiter`,
  or from the `wakeEnhanced` callback, means deleting `~admissionHeld`
  from `InboxRegister`.
- A store call or critical section split in two: split the action in two,
  with a new `cpc` or `wpc` value between them.
- A change to what `DeliverRunMessages` returns or stamps: change
  `Deliver`.
- A new caller of `wakeEnhanced` or of `markWokenLocked`, or new code that
  writes `s.enhancedWoken`, `s.inboxConsumers` or the unread mail: a new
  action, or new starts for the existing ones.
- A new branch in `wakeEnhanced` that returns before `markWokenLocked`, or
  marks under a new condition: change `WakePrompt`'s next `wpc`.
- A change to when `Inbox` reads, waits, fails or releases: change the
  `cpc` actions to match the new order.

## Bounds, assumptions and what is not covered

- Bounds (both configs): one session, 2 messages, 2 `inbox --wait` calls
  made one after the other, 2 wakes from the sweep or a turn end, plus one
  wake per stored message.
- Assumed: the session stays wakeable throughout (`Scheduler.Wakeable`
  true; not modeled). Admission either runs the callback or refuses. Any
  non-empty prefix of the unread messages can fill a batch.
- Not modeled: inbox reads without `--wait` and the acknowledging calls
  (`AckOnly`) that `internal/coordcli/inbox.go` makes (they count no
  consumer; the model acknowledges only through a `--wait`
  call's first read); a batch an earlier server stamped that `batchFit`
  splits; typed wakes (`HoldWake`, `TypeHeldWake`); overlap steers;
  `readInTurn` (mail read in a turn that ended); `enhancedRefusals` and
  `enhancedOpens`; the timing of the retry loop in `wakeEnhancedLocked`;
  the hook path in `hook_socket.go` and `hook_wait.go`; the server notices
  `children.go` `notifyRun` marks woken; `Service.Release` in `socket.go`,
  which retires the session's mailbox (`RetireRunMessages`) and its wake
  state; and the wait notices in the prompt.
- Not checked: that a wake is eventually sent (liveness); that a message is
  never announced twice.

## Coverage record

Sync commit: `c99c11f69bb8aac870a40586f2e47ae2ae081b8a`. At that commit the
model describes:

- `internal/coord/acp_wake.go`: `WakeIdle`, `offerWakeLocked`,
  `sweepEnhancedWakes`, `wakeEnhancedLocked`, `wakeEnhanced`,
  `markWokenLocked`, `unwoken`, `enhancedWakeLock`.
- `internal/coord/mailbox.go`: `Inbox`, `sendMessage`, `appendRunMessage`,
  `waiter`, `releaseWaiter`, `wakeInbox`.
- `internal/coord/coord.go`: `inboxAdmissionLock`.
- `internal/store/coord.go`: `DeliverRunMessages`, `ackBatch`,
  `outstandingToken`, `batchFit`.
- `internal/scheduler/acp_session.go`: `Scheduler.Wakeable` (assumed true,
  not modeled).
- Left out on purpose: `internal/coord/children.go` `notifyRun`,
  `internal/coord/socket.go` `Release`.

Move the sync commit only after you confirm that the model describes the
code at the new commit, and the expected results above are what the check
reports there. For drift that built up across commits made without this
skill, use the `maintain-formal-verification-skill` skill
([`../maintain-formal-verification-skill/SKILL.md`](../maintain-formal-verification-skill/SKILL.md)).
