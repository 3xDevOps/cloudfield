# Self-started turns with assistant-actions on

The server will not start with both `assistant-wake` and
`assistant-actions` on (`cmd/aether-server/main.go:515`). This note says
what the code does once that check is removed, what breaks, the rule to
keep, and what lifting the check needs. "Ran" means a scratch Go test in
an unpushed worktree. "Read" means I read the code and did not run it.

Setup: the real `Service.toolServer`, wired as `oneoff.go:351-357` wires
it, on a socket bound to wake `wkb-1`, with Sandbox, Wake, Access and
Actions on. m1 owns run-1 (one need, q-1), has a `run.kill` rule,
auto-approval on, and an `answer.questions` grant where noted. Lifecycle
cases ran a real one-off on `acpmock`. Each case also ran with Actions off.

## 1. What happens with both on

| Case | Outcome with Actions on | Evidence |
| --- | --- | --- |
| Read (`run.list`) | Answered; counted as a read on the wake | ran |
| Reversible (`run.pause`, `watch.create`) | Refused: `method not offered in this session` | ran; `wake/methods.go`, `TestWakeMethodsAreToolMethods` |
| `run.kill`, covered by a rule and auto-approval | Parked on a card; rule and auto-approval not used | ran; `confirm.go:63`, `grant/wake.go:302` |
| `question.answer` with `reason`, member uses grants | **Refused**: `invalid params: json: unknown field "reason"` | ran; `tools.go:360-384`, `daily_answer.go:26` |
| `question.answer` with no `reason`, member uses grants | Recorded as the pick | ran |
| `question.answer`, member uses no grants | **Refused**: `question.answer needs a turn the member started` | ran; `outside_read.go:50` |
| `question.answer` on an in-person question | **Refused**: `question q-1 is for a person, so the Assistant cannot answer it, even on a card` | ran; `daily_answer.go:68` |
| `run.inject` to own session, auto-approval on | Parked on a card | ran |
| `run.launch` | Refused: `raises a card only for the one need of a session it prepares for` | ran; `door_gate.go:202` |
| `run.launch` with `permission_prompts` | Refused: `run.launch needs a turn the member started` | ran |
| `run.mode.switch` on own session | Parked on a card | ran |
| `run.inject` to a teammate's session | Refused: `session run-2 is not your own` | ran |
| Memory write, preference write, `files.read` | Refused: not offered. Memory also cannot be on beside Sandbox | ran; `main.go:512` |
| Second `run.kill` after the first card was declined | New card | ran |
| Action after a team-text read (`coord.messages.list`) | Parked on a card, with the level note | ran |
| Hold stands | Refused: `held since you turned the Assistant off: review what resumes in Settings → Assistant` | ran (door facts stub); `grant/wake.go:276` |
| Pause | Refused: `paused at <time> from dashboard` | ran; `grant/wake.go:283` |
| Card left past the one-off's end | Stays pending for 24 h; the turn never waits on it | ran; `card.go:35`, `card.go:101` |
| Restart with that card waiting | Same card, same expiry; approving it runs it (`Approved`, then `Succeeded`) | ran; `card.go:661` |

Cards (ran) keep the existing summary (`Stop session run-1 ("Fix login")`),
carry the note `Asked because this turn your Assistant started on its own
has read text from outside your team.`, expire after 24 h, and have origin
door `wake`. Each call is counted on the wake, and each park and pick is
recorded. Only the bold rows differ from Actions off: all are answers.

`go test -p 1 ./internal/assistant/...` with the check removed: all pass
(ran). Only `TestServerRefusesWakeWithActions` asserts the check (ran).

## 2. What breaks, and the smallest change

With Actions on, `question.answer` goes through the answer path built for
a person's turn before the wake door sees it. That path admits the call as
a read the member vouches for (`daily_switch.go:34-37`, `tools.go:360`),
screens the params with a fixed shape, and summarizes it with the card's
rules (`tools.go:790`). A pick runs nothing, but each step refuses it:

1. A member with no grants: every pick is refused, because a one-off sets
   no `m.running` (`outside_read.go:50`).
2. Any member: a pick with the `reason` the wake's `aether_answer` sends
   (`ops/write.go:126`) is refused by the screen, which runs before
   `statedReason` removes the reason.
3. In-person questions: refused, where with Actions off they are recorded.
4. A launch with `permission_prompts` or `branch` gets the wrong refusal
   text. It is refused either way.

Smallest change for all four (ran as a prototype):

- `tools/daily_switch.go:36`: `return a, ok && !s.Wake && (...)`. A wake
  socket uses no Actions addition, as `replayDailyAnswer` already skips one
  (`daily_answer_version.go:53`).
- `tools/tools.go:790`: `if s.Actions && !s.Wake`. A wake pick then goes
  to `summarizeAnswer`, which already lets a wake through.

With both, every answer row records the pick and the launch reaches the
door; tools tests and the assistant Wake/OneOff/Door/Daily tests pass (ran).

## 3. Rule for writes from a self-started turn

Keep the wake door. Actions adds nothing a self-started turn may do:

- An answer to the turn's own need (a question option, or a one-time
  permission option) is recorded as the pick and never runs. No rule,
  grant or auto-approval applies to it, and no card is raised.
- Any other acting call in `wake.Methods` on that need's session parks on
  a 24-hour card, even where a rule, grant or auto-approval would pass it.
  The card is the one a person's turn shows, with the wake level note.
- Everything else is refused: other sessions, another member's sessions,
  launches, restricted methods, reversible methods, and every method behind
  `assistant-access` or `assistant-actions` (not offered). Also refused
  while the Assistant is off, while the hold stands, while Paused, and in a
  workspace whose grant is revoked.
- An approved card runs on the server with the member's own caller and its
  rechecks (`runParked`), as any parked card does.

Card text: no new lines; existing summaries, `parkedText`, `recordedText`
and `WakeNote` cover every case.

Wording to confirm (`docs/assistant.md`, While you are away): "With
`assistant-actions` on as well, a one-off session acts no more than
without it: its answers are still recorded as picks, and no action from
its cards runs until you approve it."

## 4. What lifting the check needs, in order (one PR)

1. Code, about 2 lines: the two `!s.Wake` conditions.
2. Tests, each seen failing first, about 120 lines, served by
   `svc.toolServer` as a one-off serves it, with Access and Actions on:
   a pick with a reason, a pick for a member without grants, and a pick on
   an in-person question are all recorded; calls covered by a rule, grant
   or auto-approval still park; a launch with `permission_prompts` gets
   the door's refusal.
3. Remove the check (`main.go:515-517`). Replace
   `TestServerRefusesWakeWithActions` with a start that accepts both on
   (about 30 lines).
4. Docs: in `docs/install.md:1008`, drop the sentence about refusing both
   on. Add the sentence above to `docs/assistant.md`. In
   `docs/assistant-actions.md` under "Answer a session's question", add
   that a one-off session's answer is a pick, not a card.

Not checked: a real server run, the notices to the person, a real batch's level.

## 5. Open questions for the person who decides

1. In-person questions with Actions on. (a) Record the pick as without
   Actions; the person still answers. (b) Refuse, to match "even on a
   card". Pick: (a). Nothing runs.
2. A pick on a later version of a question. (a) Record it (the door
   ignores the version). (b) Refuse. Pick: (a).
3. A launch from a self-started turn. (a) Keep it refused. (b) Park it.
   Pick: (a). It is not about the need the turn was started for.
4. How to skip the answer path. (a) `!s.Wake` in the two places. (b) Add
   `reason` to the screen's shape and admit wake calls. Pick: (a). The door
   decides every wake call, and a pick returns only server-written text.
5. Order. (a) All of section 4 in one PR. (b) Fix first. Pick: (a).
