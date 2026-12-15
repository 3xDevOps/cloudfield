## Questions and launches on a card (D-02, D-03, D-04)

All three parts are risk high. They sit on core's card pipeline, its
release switch, its push and its typed card payload; this section names
only what each part adds. Line numbers are `main` at `2fdecb1e1` unless a
branch is named.

### D-02 Owner questions on a card

**Rule.**
- A member can ask the Assistant to answer a question one of their own
  sessions asked, whether or not they use grants. The Assistant's
  `question.answer` becomes a card. The card shows the whole question, the
  whole chosen option or the whole words, and where the answer goes.
  **Approve** sends it as the member's own answer.
- The Assistant may also mark a reported result reviewed, dismiss a
  question of an ended session, ask a session a side question, resolve a
  room message, and take back a message it posted. Each one is a card.
- Refused, even on a card: a person-only (`in_person`) question, and once
  CLO-177 is merged, a question with pictures or in a group, and a later
  version until D-03 lands. For those the Assistant may only open the
  question.
- When anyone else answers, dismisses or replaces the question while the
  card waits, or it is withdrawn, the card says who did and cannot run.

**Today.**
- `question.answer` is in `tiers` as `tierConfirmed` (`internal/assistant/tools/tools.go:112`).
  The socket refuses it to a member who does not use grants (`dispatch` :245-250, `answersQuestions` :318-332).
- The card text comes from `summarizeAnswer` (`tools.go:618-650`). It reads `attention.list` and names the session,
  question and answer through `truncate` (:1148, `maxSummaryText` = 120, :1132).
- Handler `questionAnswer` (`internal/sshd/question_answer.go:85-150`) is registered under `permissions.Steer` (:22).
  It refuses the Assistant on an `in_person` question "even on a card" (:162-165). Before the call runs it writes a
  `delegate_actions` row, one per question (:170-180). An answer a person approved on a card carries no
  `Through` and stays the person's (:152-156).
- The recipient check runs under the run's control admission (`admitRecipient` :240-270): the controller while one
  holds the session, else its owner, who must still have Steer. A losing answer gets `questionClosed` (:327-358),
  which names who answered and when.
- `coord.AnswerQuestion` (`internal/coord/questions.go:335-405`) mails the answer under the member's name.
  Only a grant-passed answer gets the "not … consent" line (:381-387). `questionChanged` (:143-156) publishes
  `run.question` with the question's id and state on every change.
- Grants: `capabilities` maps `question.answer` to `answer.questions` (`internal/grant/decide.go:106`), the one
  `released` capability (:127). `Decide` passes only an option answer to an open, non-`in_person` question of the
  member's own session (:213-261).
- `question.answer` is not in `RuleMethods` (:92), so no approval rule and no auto-approval passes it
  (`internal/assistant/confirm.go:33-35`).
- Only a person approves a card, from a signed-in device. This is the Floor rule on
  `origin/cloudfield/assistant-card-approval-rules`, `internal/sshd/assistant_ask.go` `askDecide`.
- CLO-177 (`origin/cloudfield/clo-177-train`) adds `personAnswersRefusal` (`internal/sshd/question_answer.go:488-509`
  there): it refuses connectors and the Assistant on a question that is `in_person`, grouped or has pictures. It also
  refuses the Assistant on version > 1 (`intendDelegateAnswer` :230-234 there) and adds `personAnswers` to
  `summarizeAnswer`.
- PR 7's methods (the first plan's parity table, row 7) are not in `tiers`:
  - `run.review` (`internal/sshd/guard.go:139`, `permissions.Kill`; op `aether_mark_reviewed`
    `internal/ops/write.go:132`, which offers no Assistant tier).
  - `question.dismiss` (`question_answer.go:23`, :299-324, Steer).
  - `run.side.ask` (`internal/sshd/side_question.go:27`, Steer; `use_assistant` :68-71).
  - `run.room.resolve` and `run.room.take_back` (`internal/sshd/collaboration.go:64`, :66, View; handlers :417-460).

**Files.**
- `internal/assistant/tools/daily_questions.go` (new): `init` adds rows; `summarizeDailyAnswer`; card-time checks;
  summaries for the five PR 7 methods.
- `internal/assistant/tools/tools.go` (touched, one condition): `answersQuestions` :327 lets a member without grants
  through while D's switch is on. This is a shared line (ruling 11).
- `internal/grant/daily_questions.go` (new): `init` appends the five PR 7 methods to `restricted` (`decide.go:96`).
  `question.answer` stays where it is.
- `internal/assistant/daily_question_watch.go` (new): withdraws a waiting answer card on `run.question`.
- `internal/sshd/daily_questions.go` (new): `dailyAnswerAuthority` (server check 6); `side_ask` refusal (check 9).
- `internal/sshd/question_answer.go` (touched, one call): `questionAnswer` calls `dailyAnswerAuthority` after
  `personAnswersRefusal` (CLO-177) or after `s.question` (main). `runSideAsk` gets the same one-line call in
  `side_question.go`.
- `internal/ops/daily_questions.go` (new): `init` sets `aether_mark_reviewed` to Assistant tier confirmed behind the
  switch, and registers one new op, `aether_session_follow_up`.
- `internal/protocol/daily_questions.go` (new): the card facts below.
- `web/src/lib/assistant-tools/daily.ts` (new): rows for the new tool, from the seams branch's format.
- `web/src/components/assistant/daily-answer-card.tsx` (new): the answer card body, and the closed state from the
  `run.question` event.
- `docs/assistant.md` (touched): "Answer a session's question on a card" and the follow-up actions.

**Data shapes.**

The answer tool is unchanged: `aether_answer` (`write.go:121`) takes `answer_id` and either `option_id` or `answer`.
New tool, Assistant only:

```text
aether_session_follow_up {
  action: dismiss_question | side_ask | resolve_message | take_back_message,
  run_id,                         # side_ask
  question_id,                    # dismiss_question
  message_id,                     # resolve_message, take_back_message
  outcome: done | deleted,        # resolve_message
  question,                       # side_ask, <= protocol side-question limit, shown whole
  reason                          # one line, for the card
}
```

The card facts go into core's typed card payload; the server writes them from the params and the question as it
reads them:

```go
// DailyAnswerFacts is what an answer card shows, whole.
type DailyAnswerFacts struct {
    QuestionID  string `json:"question_id"`
    RunID       string `json:"run_id"`
    RunTitle    string `json:"run_title"`
    Question    string `json:"question"`             // whole
    OptionID    string `json:"option_id,omitempty"`
    OptionLabel string `json:"option_label,omitempty"` // whole
    Words       string `json:"words,omitempty"`        // whole
    Goes        string `json:"goes"`                   // next_prompt | mail | parent_mail
    GoesTo      string `json:"goes_to"`                // the session that reads it
    Late        bool   `json:"late,omitempty"`         // past its default; sent as a late answer
    Recipient   string `json:"recipient"`              // member id read at card time
    Version     int    `json:"version,omitempty"`      // set by D-03
}

// DailyCardClosed is set when the card can no longer run.
type DailyCardClosed struct {
    Fact   string `json:"fact"`   // question_state | recipient | version
    State  string `json:"state"`  // answered, dismissed, superseded, withdrawn, defaulted
    By     string `json:"by,omitempty"`
    At     string `json:"at,omitempty"`
}
```

`Goes` is decided as follows:
- `next_prompt` when the question's source is `needs-input` (`question_answer.go:128`).
- `parent_mail` when the attention item has `to_parent` (`internal/protocol/attention.go:118`).
- `mail` otherwise.

**Server checks.**
1. With D's switch on, `question.answer` from the socket of a member without grants raises a card, never a refusal.
   With it off, today's refusal stands. `TestDailyAnswerWithoutGrantsRaisesCard`,
   `TestDailyAnswerSwitchOffKeepsGrantRefusal` (tools).
2. At card time, refused before any card: an `in_person` question; once CLO-177 is merged, one with pictures or a
   group, and version > 1 until D-03. The refusal gives the Needs you link `push.QuestionLink`
   (`internal/push/need.go:179`). `TestDailyAnswerCardRefusesPersonOnly` (tools).
3. At card time, refused: a question that is not open, or is past its default on an ended session. Also refused: a
   question whose recipient (`controller_member_id`, else `member_id`, `internal/protocol/wire.go:130`) is not the
   member. The refusal names the recipient. `TestDailyAnswerCardRefusesAnotherRecipient` (tools).
4. At card time, words over `protocol.CoordMaxBodyBytes` are refused with that limit named, never cut. The store's
   mail-fit limit (`coord/questions.go:395-403`) is checked again at run. `TestDailyAnswerWordsOverLimitRefused`
   (tools).
5. No approval rule, auto-approval or grant passes an answer card for a member without grants. `question.answer`
   stays out of `RuleMethods`. A grant passes only as today (`decide.go:213-261`) for a member who uses grants.
   `TestDailyAnswerNeverPassedByRuleOrAutoApproval` (assistant).
6. At run, `dailyAnswerAuthority` checks an Assistant `question.answer` with no grant pass (`grant.PassOf`). It must
   carry a voucher card (`grant.VoucherOf`, set at `confirm.go:502`) that is in state `running`, with method
   `question.answer` and the same params. This is the test of `grant_backstop.go:33-40`, run for every member.
   Otherwise it is refused: "question.answer was not run: no card you approved names this answer".
   `TestDailyAssistantAnswerNeedsApprovedCard` (sshd).
7. At run, through core's run-time re-check, the question is re-read: state, recipient, and version once D-03 is in.
   A changed fact fails the card and names it. The handler checks again under `admitRecipient`, and `CloseQuestion`
   lets one answer win. `TestDailyAnswerCardRefusedAtRunWhenRecipientChanged` (assistant).
8. While the card waits, `daily_question_watch.go` reads each `run.question` event. When the question is no longer
   open, it moves the member's pending or approved `question.answer` cards for that question to `withdrawn` with
   `DailyCardClosed`. The Assistant's waiting call then returns the same words. `TestDailyAnswerCardWithdrawnWhenAnsweredElsewhere`
   (assistant).
9. `run.side.ask` with `use_assistant: true` from the Assistant is refused by the server.
   `TestDailySideAskRefusesUseAssistantFromAssistant` (sshd).
10. The five PR 7 methods are in `tiers` as confirmed, in `restricted`, and not in `RuleMethods`.
    `TestDailyFollowUpMethodsAreCardOnly` (tools).
11. The card for `run.review complete` shows the close warnings it read (`run.close_check`). If the warnings differ
    at run, the card is refused at run. `TestDailyReviewCardRefusedWhenCloseWarningsChange` (assistant).

**The card.**
- Title: "Answer Fix login flake's question".
- Lines, each whole:
  - "Question" with the question text.
  - "Answer": the option label and id ("B · Retry with backoff"), or the words in a quoted block.
  - "Goes to": "Fix login flake, as its next prompt", "Fix login flake's inbox" or "Release train, which Fix login
    flake reports to".
  - "Sent as": "your answer".
  - "Late" only when it is past the default.
  - The Assistant's reason as core shows it.
- Buttons: core's **Approve** and **Decline** (`web/src/components/assistant/cards.tsx:164-165`). Each card also
  has **Open question**, which opens `/?page=needs-you&id=<id>`.
- Closed state: the buttons go and one line says why, such as "Answered by Grace on her phone at 10:42. This card
  cannot run." The question's own Needs you row stays the only row for it (plan F.4 "one need, one row").
  `TestDailyAnswerCardLeavesOneNeedsYouRow` (sshd: `attention.list` returns one `ask` item).
- Refused state, when the Assistant made no card: the Assistant's reply shows the refusal and **Open question**.
- At 390 wide: one column. The question and words wrap with no line clamp. **Approve** is pinned to the bottom of
  the sheet, with **Open question** above **Decline**.
- Follow-up cards:
  - "Mark Fix login flake reviewed: complete", with the close warnings listed.
  - "Dismiss Fix login flake's question", with the question whole.
  - "Ask Fix login flake a side question", with the question whole and "Uses the session's account".
  - "Mark message resolved: done".
  - "Take back your message", with the message whole.

**Tests.**
- Written first: `TestDailyAnswerWithoutGrantsRaisesCard`, `TestDailyAnswerSwitchOffKeepsGrantRefusal`,
  `TestDailyAnswerCardRefusesPersonOnly`, `TestDailyAnswerCardRefusesAnotherRecipient`,
  `TestDailyAnswerWordsOverLimitRefused`, `TestDailyFollowUpMethodsAreCardOnly` (`internal/assistant/tools`).
- Written first: `TestDailyAnswerNeverPassedByRuleOrAutoApproval`, `TestDailyAnswerCardRefusedAtRunWhenRecipientChanged`,
  `TestDailyAnswerCardWithdrawnWhenAnsweredElsewhere`, `TestDailyReviewCardRefusedWhenCloseWarningsChange`
  (`internal/assistant`).
- Written first: `TestDailyAssistantAnswerNeedsApprovedCard`, `TestDailySideAskRefusesUseAssistantFromAssistant`
  (`internal/sshd`).
- Written after: `TestDailyAnswerFromCardIsThePersons` (`internal/sshd`: the mail names the member with no
  `through`); `TestDailyAnswerCardLeavesOneNeedsYouRow` (`internal/sshd`).
- Written after: `daily-answer-card.test.tsx` (closed state from a `run.question` event; 390 layout).
- The existing `TestQuestionAnswerOnlyForAMemberWhoUsesGrants` (tools `grant_test.go`) keeps passing with the switch
  off.

**Size.** About 600 lines with tests and docs. The table's 350 did not count PR 7's five methods; without them it
is about 380. **Needs:** S1 and core. **Can be built beside:** D-04. D-03 follows it.

**Wording.**
- "Answer {session}'s question"
- "Question" · "Answer" · "Goes to" · "Sent as" · "your answer"
- "{session}, as its next prompt" · "{session}'s inbox" · "{parent}, which {session} reports to"
- "Late: the session already took its default; this answer reaches it as a late answer" (states what happens to
  the answer)
- "Open question"
- "Answered by {name} on {device} at {time}. This card cannot run." · "Dismissed by {name} at {time}. This card
  cannot run." · "The session replaced this question. This card cannot run." · "The session withdrew this
  question. This card cannot run."
- Error: "question.answer: question {id} is for a person, so the Assistant cannot answer it, even on a card; open
  it in Needs you: {link}"
- Error: "question.answer: session {id} is {name}'s to answer now; ask them, or take control in the dashboard"
- Error: "question.answer: the words are {n} bytes; an answer takes at most {limit} bytes" (states a limit)
- Error: "question.answer was not run: no card you approved names this answer"
- Error: "run.side.ask: use_assistant is not accepted from the Assistant"
- "Mark {session} reviewed: {complete|later|not yet}" · "Dismiss {session}'s question" · "Ask {session} a side
  question" · "Uses the session's account" (states who pays) · "Mark message resolved: {done|deleted}" · "Take
  back your message"

### D-03 Versioned answers by the version read

**Rule.**
- The Assistant may answer a question at any version, provided it names the version it read. The card pins that
  version and the server pins the answer to it.
- An answer for a version that is no longer current is refused at card time and again at run, naming the current
  version.
- A retry of the same answer to the same version gets the first answer's result. No second card and no second
  answer.
- Pictured, grouped and person-only questions stay a person's (D-02).
- Built only after #2745 (CLO-177) merges.

**Today** (`origin/cloudfield/clo-177-train`).
- A question carries `Version`. A replacement keeps the id and raises the version (`coord.ask` with `replaces`,
  `internal/coord/questions.go:73-85` there). Retired versions are listed in `Earlier` (`internal/protocol/question.go:57-73`
  there).
- `QuestionAnswerParams` has `version` and `idempotency_key` (`question.go:343-350` there). A stale version is
  refused with `CodeConflict` and data `QuestionRefusal{reason: version_changed, version, state}` (:367-388 there;
  `questionChangeError` `internal/sshd/question_answer.go:349-355` there).
- For a non-person caller, the handler pins the answer to the version it judged: `max(p.Version,1) != q.Version` is
  refused (:136-144 there). The store replays the same key and the same answer with `ErrAnswerReplayed`, and refuses
  the same key for another answer with `ErrAnswerKeyConflict` (`internal/store/questions.go:476-486` there).
- From the Assistant:
  - The socket refuses any `version` field (`refusedAnswerVersion`, `internal/assistant/tools/tools.go` there).
  - `personAnswers` refuses `q.Version > 1` at card time.
  - `intendDelegateAnswer` refuses `q.Version > 1` at run (`question_answer.go:230-234` there).
  - A repeated Assistant answer is never replayed as its own (:178-187 there).
- Connectors already answer by version. `aether_answer` takes `version`, refuses a pinned question without it except
  on the Assistant surface, and derives the key `connector-answer-<id>-v<version>` (`internal/ops/write.go` `answer`
  there).
- The dashboard keeps one idempotency key per question, version and choice, and resends it on a retry
  (`web/src/components/focus/decision.tsx:657-700` there).

**Files.** Each file below is one CLO-177 owns or changes. D-03 touches it only after #2745 merges.
- `internal/assistant/tools/tools.go`:
  - `refusedAnswerVersion` refuses `version` only while D's switch is off.
  - `personAnswers` drops the `q.Version > 1` clause while the switch is on.
- `internal/sshd/question_answer.go`:
  - `intendDelegateAnswer` drops the `q.Version > 1` refusal while the switch is on. The version pin above it stays.
  - `questionAnswer` calls `dailyAnswerReplay` before `intendDelegateAnswer`.
- `internal/ops/write.go`, `answer`: the `c.surface != Assistant` exemption is dropped while the switch is on, so the
  Assistant must name `version` for a pinned question.
- `internal/protocol/question.go`: `QuestionAnswerParams` gains `ReplayOnly bool` (`json:"replay_only,omitempty"`),
  as `TemplateLaunchParams` has (`internal/protocol/template.go:99-101`).
- CLO-177 tests updated, behaviour unchanged with the switch off: `TestAssistantAnswersNameNoVersion` (tools
  `grant_test.go`), `TestAssistantCannotAnswerAQuestionWithPicturesOrALaterVersion` (sshd
  `question_delegate_test.go`), `TestAssistantLeavesAQuestionByVersionToThePerson` (ops `ask_test.go`).
- `internal/sshd/daily_answer_version.go` (new): `dailyAnswerReplay`.
- `internal/assistant/tools/daily_answer_version.go` (new): the card-time version check and the replay before the
  card.
- `web/src/components/assistant/daily-answer-card.tsx` (D-02's file): the version line and the replaced state.
- `docs/assistant.md` (touched).

**Data shapes.**

```text
aether_answer { answer_id, option_id | answer, version }   # version as aether_needs_attention lists it
```

```text
question.answer params the card pins:
{ question_id, option_id | text, version: <read>, idempotency_key: "assistant-answer-<question_id>-v<version>-<sha256(option_id|text)[:16]>" }
```

`DailyAnswerFacts.Version` (D-02) is set. A refusal carries CLO-177's `QuestionRefusal` as data unchanged.

**Server checks.**
1. At card time, the socket reads the question at the version named. It refuses a version that is not current with
   `CodeConflict` and `version_changed`: "question {id} is at version {current} now; read it again and answer that
   version". `TestDailyAnswerCardRefusesStaleVersion` (tools).
2. At card time, the server sets the key from the question, version and answer. A key the model sends is replaced.
   `TestDailyAnswerCardPinsVersionAndKey` (tools).
3. Before raising a card, the socket calls `question.answer` with `replay_only: true`. If the question records this
   key, by this member, for this answer and version, the first result returns with no card. Otherwise
   `replay_only` writes nothing and the card is raised. `TestDailyAnswerRetryReturnsFirstResultWithoutCard` (tools).
4. At run, the handler's version pin (CLO-177) refuses a replaced version, and the card fails naming the current
   version. While the card waits, D-02's watcher withdraws it on a replacement event with `fact: version`.
   `TestDailyAnswerCardRefusedAtRunWhenReplaced` (assistant).
5. `dailyAnswerReplay` replays only when `q.AnswerKey` equals the key, `q.AnsweredBy` is the member and the answer and
   version match. Any other answered state stays refused as `questionClosed`. `TestDailyAnswerReplayOnlyForSameMemberKeyAndAnswer`
   (sshd).
6. Pictured, grouped and `in_person` questions are refused at every version. `TestDailyAnswerVersionDoesNotOpenPersonOnly`
   (sshd).
7. With the switch off, every CLO-177 refusal stands. `TestDailyAnswerVersionSwitchOff` (tools).

**The card.**
- As in D-02, with one more line: "Version: 2 (the session replaced its question once)".
- Replaced state: "The session replaced this question; it is at version 3 now. This card cannot run." with **Open
  question**.
- At 390 wide: the version line sits under the title.

**Tests.**
- Written first: checks 1, 3 and 7 (tools), 4 (assistant), 5 and 6 (sshd).
- Written after: `TestDailyAnswerCardPinsVersionAndKey`.
- The three CLO-177 tests above are updated in the same change.

**Size.** About 250 lines with tests and docs. **Needs:** #2745 merged, then D-02. **Can be built beside:** D-04.

**Wording.**
- "Version: {n}" · "(the session replaced its question {n-1} times)"
- "The session replaced this question; it is at version {current} now. This card cannot run."
- Error: "question.answer: question {id} is at version {current} now; read it again and answer that version"
- Error: "question.answer: question {id} was already answered by {name} at {time}" (CLO-177's `questionClosed`,
  unchanged)

### D-04 Branch, effort and prompts on a launch card

**Rule.**
- The Assistant's launch tool accepts `branch`, `effort` and `permission_prompts`. The launch card shows each one
  whole beside the task.
- A launch that carries `permission_prompts` (`ask` or `allow`) or `branch` runs only from a card the member
  approves. No approval rule, auto-approval or grant passes it.
- The card says in plain words what `allow` means for that session.
- The server refuses `login`, `limits` and `cached_base` from the Assistant. D opens only `branch`, `effort` and
  `permission_prompts`.

**Today.**
- `RunLaunchParams` (`internal/protocol/wire.go:647-709`) has these fields:
  - `effort` (:656-658): one of the agent's `effort_levels` (:1354-1356), checked by `domain.ValidEffort`
    (`internal/domain/domain.go:380-388`, `handlers.go:167`).
  - `permission_prompts` (:663-668): `ask` or `allow` for ACP tool requests; the server records the client kind with
    the choice.
  - `login` (:671-674): one of the account's named logins; only the account's owner may name one.
  - `cached_base` (:675-677): retries a transient base-capture failure with the accepted mirror commit.
  - `limits` (:695-697): CPU, memory and process overrides for the run.
  - `branch` (:700-708): the session's final branch name, used exactly as given.
- The Assistant's tool `aether_launch_session` takes its input from `connectorLaunchInput` (`internal/ops/write.go:39-60`),
  which has no `effort`. The op hides `permission_prompts` and `branch` from the Assistant (`.hide(Assistant, …)`
  :114), and `shape` deletes hidden fields from the schema (`internal/ops/ops.go:381-383`). `launchRun` builds the
  params (:427-430).
- `runLaunch` (`internal/sshd/handlers.go:152`) handles `permission_prompts` (:198-213). Any `permission_prompts` from
  the Assistant reaches `autoAllowClient`, which refuses it (`internal/sshd/auto_allow.go:34-37`). A connector needs
  `control` for `allow` (`handlers.go:214-218`). The Assistant's launches never wait (:248).
- The card's summary comes from `summarizeLaunch` (`internal/assistant/tools/tools.go:800-837`). It names agent, mode,
  model, effort, account, fallback, extra repositories, subsessions and permission, then the task's first line.
  The dashboard rows come from `launchRows` (`web/src/components/assistant/launch-summary.tsx:53-75`), with an Effort
  row (:63) and the whole task (:71-72).
- `run.launch` is in `RuleMethods` (`internal/grant/decide.go:92`). `autoApprovable` reads only the method and
  another-member mark (`internal/assistant/confirm.go:33-35`).
- `ruleKey` (`internal/assistant/rules.go:105-149`) keys a launch rule on workspace, agent, mode, model, effort,
  permission, account and no-fallback. It declines extras, fallback, children, `limits` and `cached_base` (:138-139).
- The server can tell that a person approved the card. The Assistant's caller puts the approved card's id on the
  call (`grant.Voucher{Card}`, `confirm.go:500-506`). A rule, an auto-approval and a grant hold the call without a
  card id (`rules.go:83`, `confirm.go:257`, :273). `grantBackstop` reads that card and requires state `running` with
  the same method and params (`internal/sshd/grant_backstop.go:33-40`).
- `run_auto_allow.client` is limited to `dashboard`, `cli`, `connector` or empty (`internal/store/migrate.go:2817`).

**Files.**
- `internal/ops/daily_launch.go` (new): `init` adds `effort` to the launch op's input, and lifts the Assistant hide of
  `branch` and `permission_prompts` while D's switch is on. This uses core's per-switch field gate on `Op.shape`.
- `internal/ops/write.go` (touched, two lines):
  - `connectorLaunchInput` gains `Effort string` (`json:"effort,omitempty"`), hidden from the Connector surface so
    connectors see no change.
  - `launchRun` passes `Effort` (:427-430).
- `internal/grant/daily_launch.go` (new): `CardOnly(method, params)`, which is true for `run.launch` with
  `permission_prompts` or `branch` set. `Decide` reads it before `RuleMethods` (:194) and `autoApprovable` reads it
  (`confirm.go:34`); one call each.
- `internal/assistant/tools/daily_launch.go` (new): `summarizeDailyLaunch` writes the launch facts; it refuses
  `login`, `limits` and `cached_base`, and checks `effort` against `agent.list`.
- `internal/sshd/daily_launch.go` (new): `assistantLaunchCard(ctx, member, params)`.
- `internal/sshd/handlers.go` (touched, :206-213): when `fromAssistant(ctx)`, it calls `assistantLaunchCard` and
  records client `""` instead of calling `autoAllowClient`.
- `internal/sshd/grant_backstop.go` (refactor): extract `approvedCard` from :33-40 so both checks share it.
- `web/src/components/assistant/launch-summary.tsx` (touched): rows "Branch" and "Tool requests" in `launchRows`.
- `docs/assistant.md` and `docs/enhanced-sessions.md` (touched): the Assistant's launch fields and the card rule.

**Data shapes.**

```text
aether_launch_session (Assistant, switch on) adds:
  effort:              string   # one of aether_launch_options' effort_levels for the agent
  branch:              string   # used as typed; omit to let the agent name it
  permission_prompts:  ask | allow
```

```go
// DailyLaunchFacts are a launch card's rows beside the task, whole.
type DailyLaunchFacts struct {
    Effort            string `json:"effort,omitempty"`
    Branch            string `json:"branch,omitempty"`
    PermissionPrompts string `json:"permission_prompts,omitempty"` // ask | allow
    Task              string `json:"task"`                         // whole
}
```

**Server checks.**
1. A launch from the Assistant that names `permission_prompts` or `branch` runs only with a voucher card that is in
   state `running`, with method `run.launch` and the same params (`approvedCard`). Otherwise it is refused:
   "run.launch with permission_prompts allow runs only from a card you approve; no rule, grant or auto-approval
   passes it". This holds whether the member uses grants or not. `TestDailyLaunchPromptsNeedsApprovedCard` (sshd).
2. `grant.CardOnly` keeps such a launch from every pass: `autoApprovable` is false, `ruleKey` offers no rule, and
   `Decide` returns `Rules`, so the approver raises a card. `TestDailyLaunchCardOnlyNeverPassedByRuleOrAutoApproval`
   (assistant), `TestCardOnlyLaunchIsNeverGranted` (grant).
3. From the Assistant, `login`, `limits` and `cached_base` are refused at card time and by the server.
   `TestDailyLaunchRefusesLoginLimitsCachedBaseFromAssistant` (tools and sshd).
4. At card time, `effort` must be one of `agent.list`'s `effort_levels` for the agent and account. The refusal lists
   them. The server's `ValidEffort` stays. `TestDailyLaunchCardRefusesUnknownEffort` (tools).
5. At card time, a `branch` over 200 bytes or blank after trimming is refused, naming the limit. Every other branch
   rule is the server's at run (`wire.go:700-708`), and its refusal reaches the card's failed state.
   `TestDailyLaunchCardRefusesLongBranch` (tools).
6. At card time, a server without `FeatureAutoAllow` refuses `permission_prompts`, as `launchRun` does
   (`write.go:423-425`). `TestDailyLaunchPromptsNeedServerFeature` (ops).
7. With D's switch off, the op schema hides the three fields as today, and the server keeps refusing
   `permission_prompts` from the Assistant (`auto_allow.go:34-37`). `TestDailyLaunchSwitchOff` (sshd and ops).
8. A launch with `effort` only and no other new field keeps today's path: a rule whose key names the same effort may
   pass it (`rules.go:141`). `TestDailyLaunchEffortKeepsRuleKey` (assistant).

**The card.**
- Title: "Launch Claude Code in api".
- Today's rows, then these new ones, each whole:
  - "Effort: high"
  - "Branch: fix/login-flake"
  - "Tool requests" with one of:
    - "Always allow: Cloudfield answers this session's tool requests, and its subsessions', with allow once, without
      asking you"
    - "Ask me: tool requests in this session wait for you"
  - "Task" with the whole task.
- With `allow`, the card shows a warning line under the rows: "This session will run tools without asking you."
- Buttons: core's **Approve** and **Decline**. No **Always approve** offer appears on a card-only launch, because
  `ruleKey` offers no rule.
- Expired and refused states are core's. A server refusal at run, such as a taken branch name, shows its exact text.
- At 390 wide: the rows stack label over value, and the branch shows in monospace without truncation. The warning
  line sits right above **Approve**.

**Tests.**
- Written first, before any code: `TestDailyLaunchPromptsNeedsApprovedCard`,
  `TestDailyLaunchRefusesLoginLimitsCachedBaseFromAssistant`, `TestDailyLaunchSwitchOff` (`internal/sshd`).
- Written first: `TestDailyLaunchCardOnlyNeverPassedByRuleOrAutoApproval`, `TestDailyLaunchEffortKeepsRuleKey`
  (`internal/assistant`); `TestCardOnlyLaunchIsNeverGranted` (`internal/grant`).
- Written after: `TestDailyLaunchCardRefusesUnknownEffort`, `TestDailyLaunchCardRefusesLongBranch`
  (`internal/assistant/tools`); `TestDailyLaunchPromptsNeedServerFeature` (`internal/ops`).
- Written after: `launch-summary.test.ts` (the "Branch" and "Tool requests" rows and the `allow` warning).
- `TestEveryConfirmedMethodHasItsOwnSummary` (`internal/assistant/tools/ops_test.go:84`) gets the new launch params.

**Size.** About 320 lines with tests and docs, and no migration. **Needs:** S1 and core. **Can be built beside:**
D-02, D-03.

**Wording.**
- "Effort" · "Branch" · "Tool requests" · "Task"
- "Always allow: Cloudfield answers this session's tool requests, and its subsessions', with allow once, without
  asking you" (states what happens in the session)
- "Ask me: tool requests in this session wait for you"
- "This session will run tools without asking you." (a promise about the session)
- Error: "run.launch with permission_prompts allow runs only from a card you approve; no rule, grant or
  auto-approval passes it" (the same sentence with `ask` or `branch` for those)
- Error: "run.launch: login, limits and cached_base are not accepted from the Assistant; launch from the dashboard
  or `cfd session` to set them"
- Error: "run.launch: effort {value} is not one of {agent}'s levels: {levels}"
- Error: "run.launch: branch is {n} bytes; a branch name takes at most 200 bytes" (states a limit)

### Open decisions (picks in bold)
- **D-03 reads plan F.2's "in a later version" as "later than the version read".** CLO-177 refuses every version > 1
  from the Assistant. D-03 replaces that with the version pin. The alternative keeps version > 1 refused, and D-03
  only pins version 1.
- **A launch with `permission_prompts` records client `""`, so no migration.** The card id goes in the audit note
  (`handlers.go:202-204`). The alternative adds an `assistant-card` client kind, which needs a rebuild of the
  `run_auto_allow` CHECK (`migrate.go:2817`).
- **`effort` alone stays rule-passable through a rule whose key already names it (`rules.go:141`).** Making it
  card-only would stop today's saved rules.
- **PR 7's five methods ride in D-02.** The alternative is a separate D part.
