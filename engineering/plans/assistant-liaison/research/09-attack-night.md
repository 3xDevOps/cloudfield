# Night review: docs/plans/2026-12-04-assistant-liaison.md

Adversarial pass, "3 a.m., nobody watching". Every code claim below was read
in this checkout (branch at f21f8644a). Plan sections are cited as §n.

## N1 (blocker) The Assistant has no grant-covered way to answer an ask, and "answer" and "default stands" can both reach the lead

Scenario: 01:00 a lead calls `ask --owner` with a 5 min deadline (D7 allows
it). The batch closes at 01:02, the wake turn runs and answers at 01:06.

- §1 lists what `answer.questions` passes: `run.input.respond` and
  "`run.inject` as the reply to an ask". §3 says an answer is "one
  transaction: the row and a `reply` mail into the lead's inbox". No method
  that does that transaction is named, and none is in the capability table.
  Today `cloudfield_answer` handles only `question` (→ `run.input.respond`) and
  `room_question` (→ `run.room.post`), and refuses every other kind
  (`internal/ops/write.go:741-773`). §4 says ask rows return
  `answer_with: cloudfield_answer`, so that tool needs a new branch calling a new
  method, which falls in "Nothing covers → park (24 h)" in §1's composition
  table. Result: either the Assistant cannot answer an ask unattended (the
  release's headline), or the model uses `run.inject`, which never touches
  `person_asks`.
- If it uses `run.inject`: the row stays `open`, and at 01:05 or later the
  server writes `your default "wait" stands` (§3). The lead gets the
  Assistant's answer in its terminal and then "default stands" by mail.
- Even with a dedicated method, §3 does not say the answer and the deadline
  each change state only from `open`. Timer at 01:05:00 and answer at
  01:05:00 both write mail.

Fix: name the method (for example `person_ask.answer {ask_id, option}`), list
it as the only thing `answer.questions` passes for asks, and drop
"`run.inject` as the reply to an ask". Answer, deadline and withdraw are
each `UPDATE ... WHERE id=? AND state='open'`, and only the winner writes
mail in the same transaction. An answer that loses returns
`ask <id> already defaulted at 01:05; the lead was told its default stands`.
Acceptance test: answer and deadline racing give exactly one mail.

## N2 (blocker) By morning every overnight ask has left the Needs you list

Scenario: 20 leads ask between 23:00 and 03:00 with the default 2 h deadline
(D7). Those outside the grant (or all of them once the wake budget runs out
or the Assistant is out of usage) are never answered. Each goes
`open → defaulted` by 05:00.

§4 reads asks from `person_asks ... WHERE state = 'open'`. §6 Needs you shows
open items; Decided for you lists "every answer or action taken under the
grant" — a default is neither. So at 07:00 the person sees an empty Needs you
and no line for the 20 questions the leads went ahead on. §6's only mention is
"While you were away ... as counts". That contradicts the plan's own promise
"In the morning one list shows what waits for him, each with a pick".

Fix: §6 gets a fourth group, **Went ahead on their default**, from
`state='defaulted'` since the person's presence ended, each with the default,
the Assistant's pick if it filed one, and **Send a different answer** while
the run is live. The brief, not the partial index, reads defaulted rows.
Acceptance test: an ask that defaults overnight is in the morning brief.

## N3 (blocker) Restart, 10-minute cancel or reset re-answers what was already answered; "card claim" does not cover grant passes

Scenario: at 03:08 a wake turn handles a batch of 10 needs. Five
`needs-input` leads are answered with `run.inject` under the grant. At 03:10
the server restarts.

`resumeQueue` marks the running entry interrupted
(`internal/assistant/queue.go:486-501`). §2 says "A batch whose entry was
interrupted reopens its events", so all 10 return in a new batch. A
`needs-input` report stays the run's state until the lead reports again
(`Run.NeedsAttention`), so the five already-injected leads still show the
need, and the new turn injects them again. The failure table says "no action
twice (card claim)", but a grant pass creates no card (§1: "pass, recorded
`grant`"); `claim` (`internal/assistant/card.go:517`) only guards approved
cards. "One reply per need" (§1) has no stored form in the plan: no table, no
key, no definition of a need's identity. The 10-minute cancel (§2 budgets,
"its events reopen") hits the same path.

Fix: a table `assistant_replies(member_id, need_key, call, grant_version,
at) UNIQUE(member_id, need_key)`, written in the same transaction as the
call's dispatch in `grant.Decide`'s pass branch; a second call for the same
`need_key` is refused, not parked. `need_key` is defined once:
`input:<run>:<request id>`, `report:<run>:<report seq>`, `ask:<id>`. Reopen
only events whose `need_key` has no reply row. Acceptance test: restart after
half a batch answered; the second wake answers only the other half.

## N4 (should fix) A start failure with nobody present loses the batch and blocks the member for up to 10 minutes

Scenario: 03:10 restart (Close stops every Assistant,
`internal/assistant/assistant.go:256-270`). At 03:12 a class A batch needs the
Assistant started. The server is recovering 20 leads, so memory pressure is
above 10 % (`maxMemoryPressure`, `internal/scheduler/capacity.go`).

- The Assistant's own start reserves capacity like a launch
  (`internal/scheduler/assistant_host.go:164-168`) and is refused with
  `ErrMemoryPressure`. §2 says "class A still wakes" under memory pressure; it
  cannot.
- The start is also refused when the vendor sign-in check fails, when npm is
  unreachable for an adapter install after an upgrade, or when the sign-in
  account changed (`docs/assistant.md`, "Where it runs"). The plan classifies
  only out of usage, signed out and vendor unreachable during a turn.
- `send` holds `m.op` while `ensureLocked` starts the session with a
  10-minute `startTimeout` (`assistant.go:827-856`,
  `protocol.AssistantStartTimeout`). A failed start ends the entry `failed`
  (`queue.go:223`); §2 reopens events only for interrupted or cancelled
  entries, so the batch's events are never looked at again until the hourly
  sweep (which, per N8, only re-creates ids "no wake has seen").

Fix: add a row to §2's conditions table: "Assistant cannot start" — the
start error is shown as-is in the brief and one push; the batch's events
reopen; retry after 5 min doubling to 30 for capacity and vendor errors, no
retry for sign-in changed or signed out. Class A under memory pressure wakes
only if the Assistant is already running. Acceptance test: a capacity-refused
start reopens the batch and retries.

## N5 (should fix) A cancel the adapter ignores leaves the queue stuck all night

Scenario: 02:30 the vendor hangs mid-stream. At 02:40 the server calls
`Service.Cancel` (§2 budgets). That only sends ACP `session/cancel`
(`internal/assistant/assistant.go:1011-1023`, `acphost/session.go:521-527`).
The entry ends only in `turnIdle` when the agent reports idle
(`queue.go:311-341`) or in `sessionEnded`. An adapter stuck on a socket never
reports idle, so `m.running` stays set, `advance` returns at once
(`queue.go:163-167`), and every later wake and the person's own 07:00 prompt
wait behind it. The failure table's "Cancelled at 10 minutes; events reopen"
does not happen.

Fix: after cancel, wait a grace (for example 60 s) for the turn to end, then
stop the Assistant's session (`endExec`), which runs `sessionEnded` and fails
the entry; the next wake starts a fresh container. Acceptance test with a
mock adapter that ignores cancel.

## N6 (should fix) The wake budget runs out mid-night by the plan's own numbers, and class B or one looping lead can spend it

- §2 Cost: "A busy hour with 20 leads ... about 20 turns, at most 30 ... 100
  wakes a day is about four such hours." A night of twenty leads has more than
  four busy hours, so the budget is gone around 04:00 and every later ask
  defaults unanswered — the exact case the release exists for.
- Class B and C wake on their own, with at least 15 minutes between wakes
  (§2). CI flapping on 15 own PRs gives a B event every few minutes all night:
  4 wakes an hour, 96 in 24 h, the whole budget with no ask in it. The PR
  watch keys each check run anew (`checks.Key + ":failed"`,
  `internal/watch/pr_evaluate.go:94-110`), so re-runs are new notices.
- Class A has no spacing at all. A lead that loops on `ask --owner` every 30
  s produces a class A batch every 2 minutes: 30 wakes an hour, the budget
  in about 3 h 20 min, for one lead. "At most 3 per session" bounds a prompt,
  not wakes, and the plan sets no limit on open asks per run.

Fix: (a) B and C never wake on their own; they ride along with the next A
wake or appear in the brief; (b) at most N open asks per run (for example 3;
a fourth is refused with the open ids) and an identical question while one is
open returns the open id; (c) reserve part of the budget for class A, or
widen the batch window as the budget drains (2 min → 10 min past 50 %);
(d) state what "a day" is (rolling 24 h, since no member time zone exists for
"today") and what Reset for today resets.

## N7 (should fix) New conversation or an agent switch silently drops a queued or running wake

Scenario: 07:00 the person opens the panel, sees a night of wake turns in
the chat, and presses New conversation, or picks the other agent. Both call
`resetLocked` → `dropQueue`, which deletes the member's whole queue
(`assistant.go:722-728`, `queue.go:474-482`); a queued entry of an older
generation is removed with `New conversation removed it`
(`queue.go:181-187`). The open event batch's entry goes with it, and §2
reopens events only for interrupted or cancelled entries, so its asks are
never woken on again.

Fix: on reset, event entries are not deleted but their batches reopen (or the
entry is re-enqueued under the new generation). Better still, wake turns run
in a conversation of their own (see N13), so the person's reset does not
touch them.

## N8 (should fix) The sweep and the event path create two events for one need

§2 keys events `watch:<notice id>`, `ask:<id>`, `card:<id>:failed`,
`stall:<run>:<since>`. The sweep compares `attention.list` ids, which are not
watch notice ids, "with the ids every earlier wake carried". Two failures:

- Same need, two keys: a `needs-input` seen by the watch as `watch:N42` and
  by the sweep as its attention id passes `UNIQUE(member_id, event_key)`
  twice.
- An event that is stored but not yet woken on (budget reached at 04:00,
  B waiting 15 min, out of usage) was carried by no wake, so each hourly sweep
  re-creates it.

Fix: both paths derive the same `need_key` (N3) as `event_key`, and the
sweep compares against `assistant_wake_events` rows in any state, not against
what wakes carried.

## N9 (should fix) Existing pushes keep buzzing the phone for every need the Assistant will handle

§6: "Push only what only the person can fix ... Decisions the Assistant made
are not pushed." Two existing paths are untouched by the plan:

- `internal/push` pushes the owner every need of every own run
  (`internal/push/need.go`, `needOf`), so 20 leads' questions at 03:00 each
  reach the phone before the Assistant answers them two minutes later.
- Watch notices of Assistant watches are pushed unless the run's own push
  already sent them (`internal/watch/evaluate.go:484-507`). §2 adds `ci` and
  `pr_merged` to followed PRs, so N6's flapping CI pushes every result on 15
  PRs.

Fix: in a workspace with a grant of Answer or more, hold the run's need push
for the batch window plus the turn limit and drop it if the need was handled;
Assistant-source watches of the liaison write no push channel. List both
changes under PR 5 and add an acceptance test for "a covered question at
03:00 sends no push".

## N10 (should fix) Pause or Revoke mid-turn turns a steered turn into a flood of parked cards and pushes

Scenario: 03:20 the person sees an odd push and taps Pause on the phone. The
running wake turn continues. §1: "a call already in flight parks"; the
failure table: revoked grant → "The next call ... parks". Every parked call
is "a card ... shown in Needs you ... pushed like cards today". A steered
turn trying 30 calls gives 30 cards and pushes, and each may be approved by
mistake in the morning.

Fix: Pause and Revoke cancel the running event turn (with N5's escalation);
calls from origin `event` after Pause or after the version they started
under are refused with `paused at 03:20 by <device>`, not parked.

## N11 (should fix) Watches on long-lived sessions expire at 14 days and come back blind

`Follow` creates assistant watches with `DefaultExpiry` 14 days
(`internal/watch/service.go:37`, `watch/assistant.go:57-147`). An expired
watch is renewed only when `Follow` runs again, which today happens when the
Assistant launches or writes to the run. A lead alive for three weeks stops
waking the Assistant on day 15. `renew` then takes the need the run stands in
as seen (`baseline`, `assistant.go:129-147`), so a need standing at renewal
never produces an event.

Fix: the liaison's follow sets `expires_at` to the run's life (renewed by the
wake loop on any event of the run, or no expiry while a grant of Watch or
more exists), and a renewal does not baseline needs: an open need at renewal
becomes an event keyed by `need_key`, which N3/N8 deduplicate.

## N12 (should fix) Override has no meaning after the lead acted, after the run ended, or for an agent's own question

- §6: **Override** "while the ask's deadline holds". An answer at 02:05 to
  an ask with the default 2 h deadline can be overridden until about 04:00,
  so by morning almost no Override button is live.
- Before then, Override arrives after the lead acted on the answer; the plan
  does not say what the lead receives (a new reply? marked as superseding?).
- A run that finished does not read mail: `coord` refuses with
  `session <id> has finished (...) and reads no mail`
  (`internal/coord/mailbox.go:1292-1296`).
- An answer given with `run.input.respond` to an agent's own question tool
  has no deadline and cannot be taken back.

Fix: Override writes a reply mail headed `<person> overrides the answer of
02:05 to ask <id>: <option>`; it is offered while the run is live, not while
the deadline holds; the row shows what the lead did since (its reports since
the answer); on a final run it is replaced by **Launch a follow-up**; for
`run.input.respond` decisions it is replaced by **Message the session**.

## N13 (note) "A quiet hour costs no model tokens" holds; a busy night's cost and memory are understated

- True: watch notices are written into the transcript with no turn
  (`internal/assistant/notice.go:40-82`); no event, no queue entry.
- The sweep is not "one query": `attention.list` reads several sources per
  workspace (`internal/sshd/attention.go:352-500`), plus asks, cards and the
  bus cursor. Harmless, but say so.
- Wake turns are entries of the member's own queue, so they run in the
  person's conversation (`queue.go:140-141`, one generation). Each wake
  resends the whole conversation, which grows with every wake; the person's
  morning turn carries the night. Consider a separate conversation for
  wakes.
- No idle stop exists for the Assistant's container (no stop outside Close,
  reset, fence, remove: `assistant.go:270,728,768,794`), so the first night
  wake keeps a container of `RunMemoryBytes` limit alive until restart, on a
  server already under memory pressure.

## N14 (note) Ask deadlines, out-of-usage pushes and startup

- Deadlines must fire after a restart: say "on start and every minute, from
  the open-ask index", as `Resume` does for cards (`card.go:625-633`). A
  timer-only design misses a 03:05 deadline across a 03:10 restart.
- Out of usage: "wakes stop until the reset ..., else 60 min" plus "one
  push". Say the push is per state entry, not per failed hourly retry, or the
  phone is pushed every hour all night.
- Each unattended start refreshes the sign-in; a server that stops between
  refreshing and writing the tokens back leaves the Assistant signed out
  (`docs/assistant.md`). The plan now starts it unattended after every
  restart with a pending batch; note it in the Signed out row.

## Checked, no finding

- GitHub rate limits: the PR source already honors REST and GraphQL limits
  per member and retries at `RetryAt` (`internal/watch/pr_source.go:70-200,
  290-300`); 20 PRs at `PRPollBusy` 1 min is 1,200 requests an hour, under
  REST's 5,000.
- Event bus drops: `Subscribe` with `Replay`/`AfterSeq` recovers a gap
  (`internal/events/bus.go:81-110`), as §2 says.
- A forged `event` origin: `Door()` maps any client name except phone and
  desktop to dashboard (`internal/assistant/card.go:63-68`).
