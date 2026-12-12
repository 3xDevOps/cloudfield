---
name: verify-mail-wake
description: "Model-check how the server wakes a session for unread mail against the agent's own `inbox --wait` call (internal/coord/acp_wake.go wakeEnhanced, readInTurn, markWokenLocked; internal/coord/mailbox.go Inbox, waiter, releaseWaiter, wakeInbox; internal/store/coord.go DeliverRunMessages). Use before and after any change to those functions, to s.inboxConsumers, s.enhancedWoken, s.enhancedReads, inboxAdmissionLock or enhancedWakeLock. While CLO-159 is open it checks the admission-lock ordering in full, but shows only the shortest route by which a wake is lost, so it cannot tell whether a change adds another route."
---

# Verify mail wake

When mail arrives for a session whose agent is idle, the server prompts
the agent to read its inbox (a *wake*). The agent can also wait for mail
itself with `cloudfield-internal inbox --wait`, in a turn or left running
outside one. A TLA+ model, `MailWake.tla`, checks every order of the steps
of four actors on one session: a sender, the agent's turns, its inbox
calls, and the server's wake. It checks two rules.

| Rule | Promise | Harm when broken |
|---|---|---|
| `WokenMailWasHanded` | Whenever no inbox call and no agent turn is in flight, every unread message the server marked woken was handed in a wake prompt, or was read in a turn: returned by an inbox read that began and was answered in one agent turn which ended with `end_turn` (`readInTurn`). | A message marked woken that was neither is never announced: the session sits idle with unread mail and no wake. |
| `PromptNeverRacesInboxWait` | When a wake is about to write a mail prompt, no `inbox --wait` call of the session is registered: a call registered first takes the mail and no mail prompt is written, and a call that starts later waits until the prompt is written. | An agent waiting in `inbox --wait` would also be prompted for the same mail, and a turn or steer is spent on mail its call returns. |

Sources. `WokenMailWasHanded`: docs/coordination.md, "A session owes a
wake while it has unread mail that no wake has yet started a turn for",
and "a `coord.inbox` read that began and was answered during one turn
settles the wake for the batch it returned once that turn ends with
`end_turn`"; the code is `readInTurn`, `noteRead` and `readWritten`.
`PromptNeverRacesInboxWait`: the comment in `wakeEnhanced`, "An agent
waiting in aether-internal inbox takes the mail from that call; the
admission lock orders this against the wait's start", and
docs/coordination.md for a Standard Codex session, "Mail that a
`cloudfield-internal inbox --wait` is waiting for goes to that call
instead". The same lock orders the native hook path (`hook_socket.go`),
which the model leaves out.

**At the sync commit, `WokenMailWasHanded` breaks on the code.** That is a
known reliability fault, tracked in CLO-159 ("Mail that arrives while an
inbox wait is ending is marked woken but never delivered"). See
[The known break](#the-known-break), [What the check cannot tell while
CLO-159 is open](#what-the-check-cannot-tell-while-clo-159-is-open) and
[When the CLO-159 fix lands](#when-the-clo-159-fix-lands).
`PromptNeverRacesInboxWait` holds.

## Files

- `MailWake.tla`: the model. Each action names the code it stands for.
- `MailWakeHanded.cfg`: checks `WokenMailWasHanded`.
- `MailWakeRace.cfg`: checks `PromptNeverRacesInboxWait` and deadlock.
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
git grep -n -e inboxConsumers -e enhancedWoken -e enhancedReads -e markWokenLocked -e inboxWaiters -e inboxAdmissionLock -e enhancedWakeLock -- internal ':!*_test.go'
```

At the sync commit this lists these files only:
`internal/coord/acp_wake.go`, `internal/coord/children.go`,
`internal/coord/coord.go`, `internal/coord/hook_socket.go`,
`internal/coord/hook_wait.go`, `internal/coord/mailbox.go`,
`internal/coord/socket.go`. A new file in the list, or a new line in one
of them, is new code on the guarded state: read it and decide whether the
model must cover it.

`s.enhancedWoken` has these writers besides `wakeEnhanced`'s
`markWokenLocked` call, all left out of the model:

- `acp_wake.go` `wakeEnhanced`, typed path: a held typed wake whose notice
  is settled (`HoldWake` returns `settled`) marks the listed mail woken.
- `acp_wake.go` `TypeHeldWake`: marks the mail it types a line for.
- `children.go` `notifyRun`: a server notice stored to a session with no
  sandbox (`stored` true and `SandboxNone`) is marked woken without a
  prompt, so it starts no sandbox by itself (docs/coordination.md: "The
  server's own notices ... never start one"). Peer mail from
  `sendMessage` is never marked that way.
- `socket.go` `Release` deletes the session's wake state, and
  `wakeEnhanced` deletes it after a refusal from an earlier opening of
  the agent's session (`enhancedRefusals`).

## Run the check

Get TLC and Java, and run, with the `statechart` skill
([`../statechart/SKILL.md`](../statechart/SKILL.md)). It says how to
install the tools on this machine. Pass it absolute paths. Run it twice,
each time with a new output folder outside the checkout, such as one
under `/tmp`:

1. spec `MailWake.tla`, config `MailWakeHanded.cfg`, view `view.mjs`;
2. spec `MailWake.tla`, config `MailWakeRace.cfg`, view `view.mjs`.

Read each `report.md` with the `statechart` skill.

Then run the Go tests that tie the model to the code, from the repository
root. The existing ones:

```sh
go test ./internal/coord -run 'TestEnhancedWakeOncePerUnreadSet|TestWakeLeavesMailToAnInboxWait' -count=1
```

The skill's own:

```sh
sh .agents/skills/verify-mail-wake/run-go-tests.sh
```

The script makes a new directory with `mktemp -d`, adds a detached
worktree of `HEAD` there, writes `git diff HEAD -- internal` to a file in
that directory and applies it, copies `mail_wake_test.go.txt` in as
`internal/coord/verify_mail_wake_test.go`, runs
`go test ./internal/coord -run TestVerifyMailWake -count=1 -v`, removes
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
| `TestVerifyMailWakeMailAnInboxCallOutsideATurnReturnedIsWokenAfterIt` | control | the outside-a-turn call without a racing sweep: the sweep then prompts for the message |
| `TestVerifyMailWakeInboxCallWaitsForAPromptBeingWritten` | `PromptNeverRacesInboxWait` | holds a wake inside `Waker.Wake` and wants an inbox call started then to wait for it |

The four route tests hold an inbox call inside
`CountUndeliveredRunMessages`, after its last read and before
`releaseWaiter`, let the 50 ms test sweep run, and want a wake. The pause
only widens a window the code has. The fake waker has no agent turn in
flight, so every test call runs outside a turn. The last test fails when
`inboxAdmissionLock` is dropped from `waiter` or from the `wakeEnhanced`
callback.

## Expected results at the sync commit

Run 1 (`MailWakeHanded.cfg`, 15 to 20 seconds), `report.md`:

- `## WokenMailWasHanded breaks`, `The shortest path has 12 steps`, in an
  Enhanced session:
  1. another session's message is stored
  2. the agent runs inbox --wait
  3. the inbox call registers
  4. the inbox call reads 1 message
  5. the inbox call fails after its read
  6. a sweep or turn end starts a wake
  7. the wake lists 1 message unread
  8. the wake checks what is neither woken nor read in a turn
  9. admission runs the wake
  10. the inbox call returns an error and no messages
  11. the wake sees the inbox call and writes no mail prompt
  12. the wake marks the mail woken

  The TLC actions, in `tlc.out`: SendAppend, InboxBegins, InboxRegister,
  InboxFirstRead, InboxFails, WakeStartSweep, WakeList, WakeUnwoken,
  WakeAdmitted, InboxRelease, WakePrompt, WakeMark.
- `## Rules not checked`: `NoDeadlock`. After a break `statechart` caps
  its rerun; run 2 checks deadlock.

Run 2 (`MailWakeRace.cfg`, 10 to 15 seconds): `TLC reached 326,307
states`, and `## Rules that hold`: `PromptNeverRacesInboxWait,
NoDeadlock`.

The existing Go tests pass. `run-go-tests.sh` takes 25 to 40 seconds with
the build and exits 1: the four route tests fail, each with
`while the inbox call holds its waiter: N message(s) marked woken, 0 prompts`
(N is 2 for the full batch, 1 otherwise) and
`a message stays unread and no wake was sent for it`; the two controls and
`TestVerifyMailWakeInboxCallWaitsForAPromptBeingWritten` pass.

## Tell the known break from a new one

- The known break: run 1 reports `WokenMailWasHanded` broken, run 2
  passes, and the Go results are the ones above. A run-1 path that differs
  from the one above but ends with "the wake sees the inbox call and
  writes no mail prompt; the wake marks the mail woken" is another route to
  the known break: add it to [The known break](#the-known-break).
- A new break, which is your change's until you prove otherwise:
  - run 2 reports any rule broken;
  - run 1 reports a path that does not end that way;
  - a Go test that passes above fails;
  - run 2's state count moved without a model change: diff the model.
- Before calling it a bug, replay the path against the real code step by
  step. If a step cannot happen in the code, the model is wrong: fix the
  model and say what was wrong. If every step can happen, report it as a
  bug with the path in the code's words. Never weaken a rule or narrow
  the model to make it pass.

## What the check cannot tell while CLO-159 is open

`WokenMailWasHanded` already breaks, and TLC reports one shortest path per
rule. A change that opens another route to losing a wake, for example in
`Inbox`, `DeliverRunMessages`, `readInTurn`, `noteRead` or `readWritten`,
does not show in run 1 unless its path is shorter or does not end in the
known marking, and the Go tests cover only four of the five known routes
(the caller going
away has none). So for
such a change the check gives no verdict on `WokenMailWasHanded` until the
fix lands. Say so in your hand-off. `PromptNeverRacesInboxWait` and
deadlock are checked in full by run 2.

Removing the known marking from the model does not help: if a wake whose
callback saw an inbox call marks nothing, every message is marked only
right after a prompt for it, and the rule holds by construction whatever
the inbox does.

## The known break

At the sync commit the code breaks `WokenMailWasHanded`. Every route has
the same end:

1. The agent runs `inbox --wait`. `Service.Inbox` calls `waiter`, which
   counts it in `s.inboxConsumers[run]`. `releaseWaiter` is deferred.
2. Before the call reaches `releaseWaiter`, a wake from
   `sweepEnhancedWakes` or a turn end (`WakeIdle`) runs `wakeEnhanced`.
   `ListUnackedRunMessageIDs` lists a message that the call will not
   settle, `readInTurn` does not cover it, and `unwoken` finds it fresh.
3. The admission callback reads `s.inboxConsumers[run] > 0` as true and
   writes no mail prompt. The callback returns nil.
4. `wakeEnhanced` calls `markWokenLocked` for every listed ID. Every later
   wake finds them in `s.enhancedWoken[run]` and sends nothing.

The routes differ in why the call does not settle the message:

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
- **The call returns the message outside a turn.** The agent left
  `inbox --wait` running with no turn in flight, as a background command
  of an idle Enhanced session. The call's last read returns the message,
  but a read that did not begin in a turn never settles a wake
  (`readInTurn`), and the response goes to a command nobody reads. Without
  the racing wake, the next sweep prompts for it.

The message is announced again only when new mail arrives or after a
server restart. An agent that reads its inbox on its own gets it, but no
wake tells it to. It is exposed in sessions that `Scheduler.Wakeable`
reports wakeable while an inbox call is in flight: an idle Enhanced
session whose agent left an `inbox --wait` running, or a Standard Codex
session on its app-server, where no inbox read settles a wake.

Two candidate fixes, tried as scratch model changes: marking only the
listed IDs the call returned still breaks the rule (the outside-a-turn
route); marking nothing when the callback saw an inbox call passes, but
see [above](#what-the-check-cannot-tell-while-clo-159-is-open) for why
that pass alone proves little. Neither is a prescription.

## When the CLO-159 fix lands

The fix is done when `WokenMailWasHanded` holds on the fixed code. In the
same change as the fix, or right after it:

1. **Model.** Change the actions the fix touches to describe the fixed
   code, most likely `WakePrompt`'s next `wpc` and `WakeMark`. Use
   [Mapping a code change to a model change](#mapping-a-code-change-to-a-model-change).
2. **Expected results.** Run 1 must report no rule broken and
   `## Rules that hold`: `WokenMailWasHanded, NoDeadlock`; write its state
   count and run time. `run-go-tests.sh` must exit 0 with all seven tests
   passing; replace the expected Go results with that.
3. **Able to fail.** Put the old marking back as a scratch change to the
   code and the matching change to the model. Run 1 and the four route
   tests must fail. Drop the scratch change.
4. **Text.** Delete the CLO-159 paragraph at the top, the CLO-159 sentence
   in the frontmatter description, [The known break](#the-known-break),
   [What the check cannot tell while CLO-159 is open](#what-the-check-cannot-tell-while-clo-159-is-open),
   this section, and the known-break item in
   [Tell the known break from a new one](#tell-the-known-break-from-a-new-one):
   from then on any broken rule is a new break.
5. **Sync commit.** Set it to the commit with the fix in the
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
| `TurnStarts`, `TurnEnds` | the agent session's turn state, as `scheduler/acp_session.go` `AgentTurn` and `AgentTurnStop` report it; a wake prompt also starts a turn (`WakePrompt`) | one state change of the agent session |
| `InboxBegins` | `coord/mailbox.go` `Inbox` -> `coord/acp_wake.go` `turnBegun` | one read of `AgentTurn` |
| `InboxRegister` | `coord/mailbox.go` `waiter` | `inboxAdmissionLock`, then `s.mu` |
| `InboxFirstRead`, `InboxSecondRead`, `InboxLastRead` | `coord/mailbox.go` `Inbox`, its three `DeliverRunMessages` calls; `store/coord.go` `DeliverRunMessages`: `ackBatch` (first read only, with the agent's token), the outstanding batch alone, or a new batch cut by `batchFit` | one store transaction each |
| `InboxWaitEnds`, `InboxCancelled` | `coord/mailbox.go` `Inbox`, the `select` on the waiter channel or timer, and on `ctx.Done` | one select |
| `InboxReturns`, `InboxFails` | `coord/mailbox.go` `Inbox` after its last read: `GetCoordReport`, `CountUndeliveredRunMessages`, then `coord/acp_wake.go` `noteRead`; or an error from either | `noteRead` is one `s.mu` section; the store calls before it change nothing the model reads |
| `InboxRelease` | `coord/mailbox.go` `releaseWaiter`, deferred in `Inbox` | `s.mu` only, not `inboxAdmissionLock` |
| `InboxResponds`, `InboxResponseLost` | `coord/socket.go` writes the response, then `coord/acp_wake.go` `readWritten`; or the write fails | `readWritten`: one `AgentTurn` read, then `s.mu` |
| `WakeStartSpawned`, `WakeStartSweep` | `coord/acp_wake.go` `wakeEnhanced` entry (`Waker.Wakeable`, then `enhancedWakeLock`), from `wakeEnhancedLocked`, `sweepEnhancedWakes` or `WakeIdle` | `enhancedWakeLock`: one wake per run at a time |
| `WakeList` | `coord/acp_wake.go` `wakeEnhanced` -> `ListUnackedRunMessageIDs` | one store call |
| `WakeUnwoken` | `coord/acp_wake.go` `readInTurn`, then `unwoken` | merged, see below |
| `WakeRefused`, `WakeAdmitted` | `cfg.WakeAdmission` refusing, or running the callback, which takes `inboxAdmissionLock` and reads `s.inboxConsumers[run]` under `s.mu` | admission, then `inboxAdmissionLock` |
| `WakePrompt`, `WakePromptFails` | the callback's empty-prompt return, or `cfg.Waker.Wake`, which fails unless the session is still wakeable (`domain.ErrPromptRefused` counts as handed); other `Wake` errors | still under `inboxAdmissionLock` |
| `WakeMark` | `coord/acp_wake.go` `markWokenLocked` | `s.mu` |

`WakeUnwoken` merges `readInTurn` and `unwoken`, which take `s.mu`
separately. Between them only `noteRead` or `readWritten` can change the
recorded read. `unwoken` reads only `s.enhancedWoken`, and `noteRead` and
`readWritten` write only `s.enhancedReads`, so a read recorded between
the two is the same as one recorded after the merged step, an order the
model has; the merge hides no marking.

The state: `admissionHeld` is the wake between `WakeAdmitted` and the end
of its prompt; `InboxRegister` waits for it. `batch` is the unread
messages stamped with a `delivery_token`; `tokenHeld` is the agent having
that token. `readIds`, `readTurn` and `readWr` are `s.enhancedReads[run]`.
`turn` is the agent turn in flight, 0 for none; `normal` holds the turns
that ended with `end_turn`. `kind` is the session: "enhanced" is wakeable
only with no turn in flight, and `AgentTurn` reports its turns; "codex"
is wakeable mid-turn (a steer), and `AgentTurn` reports none, so its
reads never settle a wake. Messages are numbered in the order they are
stored, which is the batch order (`created_at, rowid`).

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
- A new caller of `wakeEnhanced` or of `markWokenLocked`, or new code that
  writes `s.enhancedWoken`, `s.enhancedReads`, `s.inboxConsumers` or the
  unread mail: a new action, or new starts for the existing ones.
- A new branch in `wakeEnhanced` that returns before `markWokenLocked`, or
  marks under a new condition: change `WakePrompt`'s next `wpc` or
  `WakeMark`.
- A change to when `Inbox` reads, waits, fails or releases: change the
  `cpc` actions to match the new order.

## Bounds, assumptions and what is not covered

- Bounds: one session, Enhanced and Codex; 2 messages; 1 agent turn that
  no wake starts, plus one per wake prompt; 2 wakes from the sweep or a
  turn end, plus one per stored message; `inbox --wait` calls made one
  after the other, 2 in run 1 and 1 in run 2 (2 calls in run 2 take
  3,113,899 states and about 75 seconds, and pass).
- Assumed: admission either runs the callback or refuses. Any non-empty
  prefix of the unread messages can fill a batch. The agent's
  conversation and agent session stay the same.
- Not modeled: a new conversation or a reopened agent session
  (`ConversationCleared`, `enhancedOpens`, `enhancedRefusals`); the
  100-message inbox limit; inbox reads without `--wait` and the
  acknowledging calls (`AckOnly`) that `internal/coordcli/inbox.go` makes
  (the model acknowledges only through a `--wait` call's first read); a
  batch an earlier server stamped that `batchFit` splits; typed wakes
  (`HoldWake`, `TypeHeldWake`); overlap steers, which a callback that saw
  an inbox call can still write; the timing of the retry loop in
  `wakeEnhancedLocked`; the hook path in `hook_socket.go` and
  `hook_wait.go`; the other writers of `s.enhancedWoken` listed above; and
  the wait notices in the prompt.
- Not checked: that a wake is eventually sent (liveness); that a message is
  never announced twice.

## Coverage record

Sync commit: `c99c11f69bb8aac870a40586f2e47ae2ae081b8a`. At that commit the
model describes:

- `internal/coord/acp_wake.go`: `WakeIdle`, `offerWakeLocked`,
  `sweepEnhancedWakes`, `wakeEnhancedLocked`, `wakeEnhanced` (typed false),
  `markWokenLocked`, `unwoken`, `enhancedWakeLock`, `noteRead`,
  `turnBegun`, `readWritten`, `readInTurn`.
- `internal/coord/mailbox.go`: `Inbox`, `sendMessage`, `appendRunMessage`,
  `waiter`, `releaseWaiter`, `wakeInbox`.
- `internal/coord/socket.go`: the response write and `readWritten` call in
  the request loop.
- `internal/coord/coord.go`: `inboxAdmissionLock`.
- `internal/store/coord.go`: `DeliverRunMessages`, `ackBatch`,
  `outstandingToken`, `batchFit`.
- `internal/scheduler/acp_session.go`: `Scheduler.Wakeable`, `AgentTurn`,
  `AgentTurnStop`, as described for the two session kinds.
- Left out on purpose: `internal/coord/children.go` `notifyRun`,
  `internal/coord/socket.go` `Release`, the typed path of `wakeEnhanced`
  and `TypeHeldWake`.

Move the sync commit only after you confirm that the model describes the
code at the new commit, and the expected results above are what the check
reports there. For drift that built up across commits made without this
skill, use the `maintain-formal-verification-skill` skill
([`../maintain-formal-verification-skill/SKILL.md`](../maintain-formal-verification-skill/SKILL.md)).
