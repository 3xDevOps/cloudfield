---
name: verify-mail-wake
description: "Model-check how the server wakes a session for unread mail against the agent's own `inbox --wait` call (internal/coord/acp_wake.go wakeEnhanced, internal/coord/mailbox.go Inbox, waiter, releaseWaiter, wakeInbox). Use before and after any change to those functions, to s.inboxConsumers, s.enhancedWoken, inboxAdmissionLock or enhancedWakeLock, or to the order of the store calls in Inbox; and to judge whether such a change loses a wake or prompts an agent its waiting inbox call already serves."
---

# Verify mail wake

When mail arrives for a session whose agent is idle, the server prompts
the agent to read its inbox (a *wake*). The agent can also wait for mail itself with
`cloudfield-internal inbox --wait`. A TLA+ model, `MailWake.tla`, checks
every order of the steps of three actors on one session: a sender, the
agent's inbox call, and the server's wake. It checks two rules.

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
- `MailWake.cfg`: the code as it is. 1 message, 1 inbox call, 2 wakes from
  the sweep or a turn end. 677 states, about 5 seconds.
- `MailWakeFixShape.cfg`: the same model with `MarkWhileInboxReads = FALSE`,
  which no code has yet. It lets the check see past the known break.
  2 messages, 2 inbox calls, 2 sweep wakes. 16,211 states, about 3 seconds.
- `view.mjs`: plain-English labels for the `statechart` report and chart.
- `mail_wake_test.go.txt`: Go tests of both rules on the real code, kept
  out of every Go package. Copy it into a throwaway worktree to run it
  ([Run the check](#run-the-check)).

## Does a change touch the verified code?

```sh
git diff c99c11f69bb8aac870a40586f2e47ae2ae081b8a -- internal/coord/acp_wake.go internal/coord/mailbox.go internal/coord/coord.go internal/scheduler/acp_session.go
```

The change needs this check when it touches any function in the coverage
record below, or any other code that reads or writes `s.inboxConsumers`,
`s.enhancedWoken`, `s.inboxWaiters`, `inboxAdmissionLock` or
`enhancedWakeLock`:

```sh
git grep -n -e inboxConsumers -e enhancedWoken -e inboxWaiters -e inboxAdmissionLock -e enhancedWakeLock -- internal ':!*_test.go'
```

The listing at the sync commit had these files only:
`internal/coord/acp_wake.go`, `internal/coord/mailbox.go`,
`internal/coord/coord.go`, `internal/coord/hook_wait.go`,
`internal/coord/hook_socket.go`, `internal/coord/socket.go`. A new file in the list is new code on the
guarded state: read it and decide whether the model must cover it.

## Run the check

Get TLC and Java, and run, with the `statechart` skill
([`../statechart/SKILL.md`](../statechart/SKILL.md)). It says how to
install the tools on this machine. Pass it absolute paths. Run it twice,
each time with a new output folder outside the checkout, such as one
under `/tmp`:

1. spec `MailWake.tla`, config `MailWake.cfg`, view `view.mjs`;
2. spec `MailWake.tla`, config `MailWakeFixShape.cfg`, view `view.mjs`.

Read each `report.md` with the `statechart` skill.

Then run the Go tests that tie the model to the code. The existing ones:

```sh
go test ./internal/coord -run 'TestEnhancedWakeOncePerUnreadSet|TestWakeLeavesMailToAnInboxWait' -count=1
```

The skill's own tests, from the repository root, in a throwaway worktree
that carries your uncommitted change, so nothing is added under
`internal/` in your checkout:

```sh
git worktree add --detach /tmp/verify-mail-wake-wt HEAD
git diff HEAD -- internal | git -C /tmp/verify-mail-wake-wt apply --allow-empty
cp .agents/skills/verify-mail-wake/mail_wake_test.go.txt /tmp/verify-mail-wake-wt/internal/coord/verify_mail_wake_test.go
(cd /tmp/verify-mail-wake-wt && go test ./internal/coord -run TestVerifyMailWake -count=1 -v)
git worktree remove --force /tmp/verify-mail-wake-wt
```

- `TestVerifyMailWakeMailArrivingAsAnInboxWaitEndsIsWoken` is
  `WokenMailWasHanded`: it pauses an inbox call between its last read and
  `releaseWaiter`, sends a message, lets the 50 ms test sweep run, and
  wants a wake.
- `TestVerifyMailWakeMailAfterAnInboxWaitIsWoken` is its control: the same
  message after the call returned.
- `TestVerifyMailWakeInboxCallWaitsForAPromptBeingWritten` is
  `PromptNeverRacesInboxWait`: it holds a wake inside `Waker.Wake` and
  wants an inbox call started then to wait for it. It fails when
  `inboxAdmissionLock` is dropped from `waiter` or from the `wakeEnhanced`
  callback.

## Expected results at the sync commit

Run 1 (`MailWake.cfg`), `report.md`:

- `TLC reached 677 states`.
- `## WokenMailWasHanded breaks`, shortest path of 12 steps, these actions
  in this order: InboxRegister, InboxFirstRead, InboxSecondRead,
  SendAppend, InboxCancelled, WakeStartSweep, WakeList, WakeUnwoken,
  WakeAdmitted, InboxRelease, WakePrompt, WakeMark. In the view's words:
  the agent runs inbox --wait; the inbox call reads its mail (twice);
  another session's message is stored; the inbox caller goes away; a sweep
  or turn end starts a wake; the wake lists unread mail; the wake checks
  what is not yet woken; admission runs the wake; the inbox call returns;
  the wake sees the inbox call and writes no prompt; the wake marks the
  mail woken.
- `## Rules that hold`: `PromptNeverRacesInboxWait, NoDeadlock`.

Run 2 (`MailWakeFixShape.cfg`): `TLC reached 16,211 states`, and
`## Rules that hold`: `WokenMailWasHanded, PromptNeverRacesInboxWait,
NoDeadlock`.

The existing Go tests pass. The skill's tests take about 6 seconds after
the build and report, with file and line prefixes and times left out:

```
    while the inbox call holds its waiter: 1 message(s) marked woken, 0 prompts
    the message stays unread and no wake was sent for it
--- FAIL: TestVerifyMailWakeMailArrivingAsAnInboxWaitEndsIsWoken
--- PASS: TestVerifyMailWakeMailAfterAnInboxWaitIsWoken
--- PASS: TestVerifyMailWakeInboxCallWaitsForAPromptBeingWritten
```

The test pauses inside a store call only to widen a window the code has;
it changes no product code.

## Tell the known break from a new one

- The known break: run 1 reports only `WokenMailWasHanded` broken with the
  path above, and run 2 passes.
- A new break, which is your change's until you prove otherwise:
  - `PromptNeverRacesInboxWait` breaks in either run;
  - run 2 reports any rule broken;
  - run 1's `WokenMailWasHanded` path differs from the one above. The
    known break can hide a second path to the same rule, and run 2 is how
    to see one: it removes only the step the known break needs.
  - a state count that moved without a model change means the model
    changed by accident: diff it.
- Before calling it a bug, replay the path against the real code step by
  step. If a step cannot happen in the code, the model is wrong: fix the
  model and say what was wrong. If every step can happen, report it as a
  bug with the path in the code's words. Never weaken a rule or narrow
  the model to make it pass.

## The known break

At the sync commit the code breaks `WokenMailWasHanded`:

1. The agent runs `inbox --wait`. `Service.Inbox` calls `waiter`, which
   counts it in `s.inboxConsumers[run]`. `releaseWaiter` is deferred.
2. Its reads find no mail, and it waits.
3. Another session's message is stored (`appendRunMessage`). `wakeInbox`
   calls `wakeEnhancedLocked`, which starts no wake while
   `s.inboxConsumers[run] > 0`.
4. The inbox call ends without returning the message: its caller went away
   (`ctx.Done`), or its timer fired and its last `DeliverRunMessages` ran
   just before the message was stored. The call has not yet reached
   `releaseWaiter`.
5. A wake from `sweepEnhancedWakes` or a turn end (`WakeIdle`) runs
   `wakeEnhanced`. It lists the message, and `unwoken` finds it fresh.
6. Its admission callback reads `s.inboxConsumers[run] > 0` as true and
   writes no prompt. The callback returns nil.
7. The inbox call reaches `releaseWaiter` and returns.
8. `wakeEnhanced` calls `markWokenLocked` for the message. Every later wake
   finds it in `s.enhancedWoken[run]` and sends nothing.

The message is announced again only when new mail arrives, when the agent
reads its inbox on its own, when `Service.Release` (`socket.go`) drops the
run's wake state, or after a server restart. It is exposed in
sessions that `Scheduler.Wakeable` reports wakeable while an inbox call is
in flight: a Standard Codex session on its app-server, or an idle Enhanced
session whose agent left an `inbox --wait` running.

`MailWakeFixShape.cfg` sets `MarkWhileInboxReads = FALSE`: a wake whose
callback saw an inbox call marks nothing, and the mail stays owed. A fix
must be at least this strong for the model to pass. It is not the only
possible fix.

## When the CLO-159 fix lands

The fix is done when `WokenMailWasHanded` holds on the fixed code. In the
same change as the fix, or right after it:

1. **Model.** Change the actions the fix touches to describe the fixed
   code. Most likely that is `WakePrompt`'s next `wpc` (what
   `wakeEnhanced` does after a callback that saw an inbox call), or
   `InboxRelease` and `InboxRegister` (if `releaseWaiter` starts taking
   `inboxAdmissionLock`). Use
   [Mapping a code change to a model change](#mapping-a-code-change-to-a-model-change).
   Delete the constant `MarkWhileInboxReads`, its use in `WakePrompt`,
   its line in `MailWake.cfg`, and `MailWakeFixShape.cfg`.
2. **Expected results.** Run 1 must report `## Rules that hold`:
   `WokenMailWasHanded, PromptNeverRacesInboxWait, NoDeadlock`, with no
   rule broken. Write its new state count into
   [Expected results](#expected-results-at-the-sync-commit). In the Go
   output, `TestVerifyMailWakeMailArrivingAsAnInboxWaitEndsIsWoken` must
   now pass; all three tests pass.
3. **Able to fail.** Put the old marking back as a scratch change to the
   code and the matching change to the model. Run 1 and the Go test must
   both fail as listed above. Drop the scratch change.
4. **Text.** Delete [The known break](#the-known-break), this section, the
   CLO-159 sentence at the top, the run-2 item and the
   known-break item in [Tell the known break from a new one](#tell-the-known-break-from-a-new-one):
   from then on any broken rule is a new break.
5. **Sync commit.** Set it to the commit with the fix, in the coverage
   record, and add any function the fix adds to the record.

## Map from model to code

All in `internal/coord`. "Atomic" says why one model step is one step in
the code.

| Action | Code | Atomic |
|---|---|---|
| `SendAppend` | `mailbox.go` `sendMessage` -> `appendRunMessage` | one store transaction |
| `SendWakeInbox` | `mailbox.go` `wakeInbox` -> `acp_wake.go` `offerWakeLocked` -> `wakeEnhancedLocked` | `s.mu` |
| `InboxRegister` | `mailbox.go` `waiter` | `inboxAdmissionLock`, then `s.mu` |
| `InboxFirstRead`, `InboxSecondRead`, `InboxLastRead` | `mailbox.go` `Inbox`, its three `DeliverRunMessages` calls | one store call each |
| `InboxWaitEnds`, `InboxCancelled` | `mailbox.go` `Inbox`, the `select` on the waiter channel or timer, and on `ctx.Done` | one select |
| `InboxRelease` | `mailbox.go` `releaseWaiter`, deferred in `Inbox` | `s.mu` only, not `inboxAdmissionLock` |
| `WakeStartSpawned`, `WakeStartSweep` | `acp_wake.go` `wakeEnhanced` entry, from `wakeEnhancedLocked`, `sweepEnhancedWakes` or `WakeIdle` | `enhancedWakeLock`: one wake per run at a time |
| `WakeList` | `acp_wake.go` `wakeEnhanced` -> `ListUnackedRunMessageIDs` | one store call |
| `WakeUnwoken` | `acp_wake.go` `unwoken` | `s.mu` |
| `WakeRefused`, `WakeAdmitted` | `cfg.WakeAdmission` refusing, or running the callback, which takes `inboxAdmissionLock` and reads `s.inboxConsumers[run]` under `s.mu` | admission, then `inboxAdmissionLock` |
| `WakePrompt`, `WakePromptFails` | the callback's empty-prompt return or `cfg.Waker.Wake` (`domain.ErrPromptRefused` counts as handed), and the other `Wake` errors | still under `inboxAdmissionLock` |
| `WakeMark` | `acp_wake.go` `markWokenLocked` | `s.mu` |

`admissionHeld` in the model is the waker between `WakeAdmitted` and the
end of its prompt. `InboxRegister` waits for it.

### Mapping a code change to a model change

- A lock added to or removed from a function: change which actions are
  disabled while it is held. Dropping `inboxAdmissionLock` from `waiter`,
  or from the `wakeEnhanced` callback, means deleting `~admissionHeld`
  from `InboxRegister`.
- A store call or critical section split in two: split the action in two,
  with a new `cpc` or `wpc` value between them.
- A new caller of `wakeEnhanced` or of `markWokenLocked`, or new code that
  writes `s.enhancedWoken`, `s.inboxConsumers` or the unread mail: a new
  action, or new starts for the existing ones.
- A new branch in `wakeEnhanced` that returns before `markWokenLocked`, or
  marks under a new condition: change `WakePrompt`'s next `wpc`.
- A change to when `Inbox` reads, waits, or releases: change the `cpc`
  actions to match the new order.

## Bounds, assumptions and what is not covered

- Bounds: one session, 1 or 2 messages, 1 or 2 inbox calls made one at a
  time, 2 wakes from the sweep or a turn end, plus one wake per sent
  message.
- Assumed: the session stays wakeable throughout (`Scheduler.Wakeable` true;
  not modeled). Admission either runs the callback or refuses.
- Not modeled: typed wakes (`HoldWake`, `TypeHeldWake`), overlap steers,
  `readInTurn` (mail read in a turn that ended), acknowledgements,
  `enhancedRefusals` and `enhancedOpens`, the timing of the retry loop in
  `wakeEnhancedLocked`, the hook path in `hook_socket.go` and
  `hook_wait.go`, `Service.Release` in `socket.go`, and the wait notices in
  the prompt. Acknowledgements, session opens and `Release` only remove
  obligations; none of the rest marks mail woken
  on the paths checked.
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
- `internal/scheduler/acp_session.go`: `Scheduler.Wakeable` (assumed true,
  not modeled).

Move the sync commit only after you confirm that the model describes the
code at the new commit, and the expected results above are what the check
reports there. For drift that built up across commits made without this
skill, use the `maintain-formal-verification-skill` skill
([`../maintain-formal-verification-skill/SKILL.md`](../maintain-formal-verification-skill/SKILL.md)).
