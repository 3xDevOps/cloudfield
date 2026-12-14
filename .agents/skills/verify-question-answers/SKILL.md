---
name: verify-question-answers
description: "Model-check how a question a session asked its owner gets answered, replaced, defaulted and reopened (internal/sshd/question_answer.go questionAnswer, deliverNeedsInputAnswer; internal/coord/questions.go AnswerQuestion, defaultDueQuestions, ReopenQuestion; internal/store/questions.go CloseQuestion, questionReply, insertQuestionReply, ReopenQuestion; internal/store/question_versions.go ReplaceQuestion). Use before and after any change to those functions, to the questions or question_versions tables, to replyKey, or to the question.answer refusal reasons version_changed and already_answered."
---

# Verify question answers

A session asks its owner a question with `coord.ask` to owner (or a
report's questions, or a needs-input report). A person answers it with
`question.answer`; the deadline sweeper takes its default; the asker can
replace it with a new *version* (new pictures, same options). An answer to
a needs-input question is delivered as the session's next prompt through
`run.inject`, and reopened when that delivery surely failed. A TLA+ model,
`QuestionAnswers.tla`, checks every order of the steps of two answer
requests, the sweeper, a replacement, and the rest of what changes the
question, against six rules.

| Rule | Promise | Harm when broken |
|---|---|---|
| `VersionIsTheOneNamed` | The recorded answer's version is the version the request named (1 when it named none), and a default's is the version the sweeper read. | A person who chose from version 1 is recorded as choosing from version 2, whose pictures they never saw. |
| `OneAnswerBetweenReopenings` | At most one person's answer is recorded between reopenings; a second answerer never overwrites it. | The session acts on one answer while the record and Needs you show another. |
| `DefaultNamesNoPerson` | A deadline default never names a person, and a person's answer is never recorded as a default. | History says a member chose what the server took on its own. |
| `OneMailPerRecord` | Each recorded answer or default of a non-needs-input question writes exactly one reply mail in its transaction; a needs-input answer writes none. | The session never learns its answer, or reads it twice. |
| `RetryReturnsTheFirstResult`, `NeedsInputOkOnlyWhenSent` | A retry under the same key and answer returns the first result, with no second record or mail; a needs-input answer is reported taken only by the request whose own `run.inject` delivery was sent, never by a replay. | A client retrying after a timeout records twice, or is told a prompt arrived that is uncertain or was undone. |
| `RefusalReasonsAreTrue` | `version_changed` is given only when the version named differs from the question's; `already_answered` only while a person's answer under another key is recorded, or to a needs-input retry of that same answer, which is refused on purpose (question_answer.go, "its retry learns the question is answered, never that the prompt arrived"). | The dashboard tells a person to review a version that did not change, or that someone answered when nobody did. |

Sources: docs/coordination.md on questions, versions and retries; the doc
comments of `AnswerQuestion`, `CloseQuestion`, `insertQuestionReply` ("A
reply whose key is taken fails the change, so no answer is recorded
without its mail") and `questionAnswer`.

At the sync commit every rule holds on the code.

## Files

- `QuestionAnswers.tla`: the model. Each action names the code it stands for.
- `QuestionAnswers.cfg`: the bounds and all seven rules (six above plus
  deadlock). `Broken = "none"` checks the code as it is.
- `check.sh`: runs TLC on the model, one worker; an argument picks a
  broken variant.
- `view.mjs`: plain-English labels for the `statechart` report.

## Does a change touch the verified code?

From the repository root:

```sh
git diff 54ba6cf639b17a8c02083a70d56b081bf1ba1ad9 -- internal/sshd/question_answer.go internal/coord/questions.go internal/store/questions.go internal/store/question_versions.go
```

The change needs this check when it touches any function in the
[coverage record](#coverage-record), or other code that writes a
question's state, version or answer, or a reply mail key:

```sh
git grep -n -e "UPDATE questions" -e dismissQuestions -e "CloseQuestion(" -e "ReopenQuestion(" -e "replyKey(" -- internal ':!*_test.go'
```

At the sync commit `UPDATE questions` and `dismissQuestions` appear only
in `internal/store/handoff.go`, `merge_rows.go`, `question_versions.go`,
`questions.go` and `runs.go`; the three outside the coverage record change
only `owner_member_id`, or are `dismissQuestions` on archive (the model's
`Archive`). `CloseQuestion(` is called only from `AnswerQuestion` and
`defaultDueQuestions`, the store's `ReopenQuestion(` only from coord's
`ReopenQuestion`, which only `questionAnswer` calls, and
`replyKey(` only from `questionMail` and `defaultDueQuestions`. A new
caller or writer is new code on the guarded state: read it and decide
whether the model must cover it.

## Run the check

Get TLC and Java with the `statechart` skill
([`../statechart/SKILL.md`](../statechart/SKILL.md)), which says how to
install them on this machine. Set `TLA2TOOLS` to the absolute path of
`tla2tools.jar`, and `JAVA` to the Java binary unless `java` is on `PATH`.
Then, from the repository root:

```sh
sh .agents/skills/verify-question-answers/check.sh
```

It copies the model to a `mktemp -d` directory, removed on exit, and exits
0 when every rule holds, 12 when one breaks.

To read a result, run the `statechart` skill on spec
`QuestionAnswers.tla`, config `QuestionAnswers.cfg` and view `view.mjs`,
with absolute paths and a new output folder outside the checkout, and read
its `report.md` with that skill. For a broken rule it gives the shortest
path as numbered steps in the code's words. To read a broken variant's
path, copy `QuestionAnswers.cfg` outside the checkout, set its `Broken`
line, and pass the copy as the config.

## Expected results at the sync commit

`check.sh` (about 75 seconds on one worker): `Model checking completed. No
error has been found.` with `5352564 distinct states found` and depth 12.
The `statechart` run lists all seven rules under `## Rules that hold`.

Each broken variant stands for one scratch change to the code. Run
`check.sh <variant>`; it must exit 12 with the rule shown broken, in under
a few seconds:

| Variant | Scratch change it stands for | Rule broken | Shortest path |
|---|---|---|---|
| `noVersionGuard` | drop `AND (? = 0 OR version = ?)` from the UPDATE in `store.CloseQuestion` | `VersionIsTheOneNamed` | r1 answers naming no version and `AnswerQuestion` reads version 1; the asker replaces the question with version 2; `CloseQuestion` records r1's answer at version 2 |
| `noStateGuard` | drop `AND state = 'open'` (the `from` of `answered`) from that UPDATE | `OneMailPerRecord`, then `OneAnswerBetweenReopenings` and `RetryReturnsTheFirstResult` | r1 records an answer with 1 reply mail; r2 (a retry under r1's key, for the third rule) reads the answered question, is settled so sizes no mail, and `CloseQuestion` records again with 0 mails |
| `sweeperNamesMember` | `defaultDueQuestions` passes `AnsweredBy`, and `CloseQuestion` loses its "a default names no person" check | `DefaultNamesNoPerson` | the sweeper reads version 1 and takes the default naming m1 |
| `silentMailConflict` | `insertQuestionReply` returns nil when `ON CONFLICT ... DO NOTHING` inserted no row | `OneMailPerRecord` | r1 reads version 1; a stored message of the session holds `question:<id>:1:answered`; `CloseQuestion` records r1's answer with 0 reply mails |
| `replayNeedsInput` | drop the needs-input branch after `ErrAnswerReplayed` in `questionAnswer` | `NeedsInputOkOnlyWhenSent` | r1 records a needs-input answer under k1; before its delivery, r2 retries under k1 and is told `answered` as a replay |
| `reasonOnEveryClose` | `questionClosed` attaches the `already_answered` refusal to every state, not only answered and answered_late | `RefusalReasonsAreTrue` | r1 reads the open question; the asker withdraws it; `CloseQuestion` changes nothing and r1 is refused `already_answered` |

`check.sh` stops at the first broken rule; the `statechart` run also
reports the others a variant breaks.

The model ties to the code through the Go tests of the same rules. With
the `noVersionGuard` scratch change made in `internal/store/questions.go`
(the UPDATE's `(? = 0 OR version = ?)` turned into `(? = 0 OR ? <> 0)`),
both of these fail, and pass again once it is dropped:

```sh
go test ./internal/store -run 'TestCloseQuestionBindsTheVersionAndReplaysItsKey|TestAnswerRacingAReplacementNeverLandsOnTheNewVersion' -count=1
```

Other tests on the same rules, not run against a scratch change:
`TestCloseQuestionHasOneWinner`, `TestDefaultNeverNamesAPerson`,
`TestDefaultedQuestionHoldsNoPersonsAnswer` (internal/store);
`TestReplyKeyTakenBySessionMailLosesNoAnswer`,
`TestAnswerRetryIsResolvedBeforeItsMailIsSized` (internal/coord);
`TestNeedsInputAnswerRetryDoesNotHideAnUncertainDelivery`,
`TestNeedsInputAnswerNotSentReopensTheQuestion`,
`TestConcurrentVersionedAnswersHaveOneWinner`,
`TestQuestionAnswerIsBoundToItsVersion` (internal/sshd).

## When a check fails

- Any of these is a new break, which is your change's until you prove
  otherwise: `check.sh` exits non-zero with `Broken = "none"`; the state
  count moved without a model change (diff the model); a Go test above
  fails.
- Read the path with the `statechart` skill, then replay it against the
  real code step by step. If a step cannot happen in the code, the model is
  wrong: fix the model and say what was wrong. If every step can happen,
  report a bug with the path in the code's words. Never weaken a rule or
  narrow the model to make it pass.

## Map from model to code

"Atomic" says why one model step is one step in the code.

| Action | Code | Atomic |
|---|---|---|
| `AnsRead` | `sshd/question_answer.go` `questionAnswer` -> `admitRecipient` (takes `s.authorizationMu`) -> `coord/questions.go` `AnswerQuestion`: `s.Question` (`QuestionByID`), the version pick, `settled`, the `ErrQuestionChanged` pre-check, the mail sizing | one SELECT; the rest reads only that snapshot |
| `AnsClose` | `store/questions.go` `CloseQuestion`: the guarded UPDATE, the lost-change switch, `questionReply` -> `insertQuestionReply`; then `questionAnswer`'s replay branch, `questionChangeError`, `questionClosed`; `admitRecipient` releases the lock | one store transaction; the response reads only what it returned |
| `AnsDeliver` | `sshd/question_answer.go` `deliverNeedsInputAnswer` (`s.inject`), after the lock is released | its outcome only: sent, uncertain, internal error, not sent |
| `AnsReopen` | `coord/questions.go` `ReopenQuestion` -> `store/questions.go` `ReopenQuestion` | one UPDATE ... RETURNING |
| `SweepRead`, `SweepClose` | `coord/questions.go` `defaultDueQuestions`: `DueQuestions`, then `CloseQuestion` to defaulted with the read version and `replyKey(q, defaulted)` | one SELECT; one transaction |
| `Replace` | `coord/questions.go` `askOwner` with `replaces` -> `store/question_versions.go` `ReplaceQuestion` | one transaction |
| `Withdraw` | `store/questions.go` `WithdrawQuestion` | one transaction |
| `ReportAgain` | `coord/questions.go` `reportQuestionsDone` -> `askNeedsInput`, `SupersedeNeedsInputQuestions` | merged; see below |
| `PromptSupersedes` | `sshd/handlers.go` `runInject` -> `promptAnswersInput` -> `SupersedeNeedsInputPostedBy` | one UPDATE |
| `RunEnds`, `Archive` | the run's status turning terminal; archiving runs `dismissQuestions` (`store/runs.go`) | one transaction |
| `Dismiss` | `sshd/question_answer.go` `questionDismiss` -> `store/questions.go` `DismissQuestion`, under `admitRecipient` | one transaction |
| `PlantReplyKey` | a `run_messages` row from the run already under a reply key, as `TestReplyKeyTakenBySessionMailLosesNoAnswer` plants with `AppendRunMessage`; coord refuses such keys from send, ask and reply (`questionMailPrefix`) | one INSERT |

`ReportAgain` merges filing the newer needs-input question and superseding
this one, two transactions. Between them this question is open while a
newer one exists. An answer or a prompt that lands there leaves it closed,
so the supersede skips it, and a later `ReopenQuestion` sees the newer
question: the same outcome as the model's order, that step first and then
`ReportAgain`.

The state: `st`, `ver` and `ans` are the question's `state`, `version` and
answer columns (`answer_kind`, `answered_by`, `answer`, `answer_version`,
`answer_key`). `mailKeys` are the run's `run_messages` keys of the form
`question:<id>:<version>:<state>` (`replyKey`). `log` records every
change that recorded or cleared an answer, with the number of reply mails
its transaction wrote. `lock` is `s.authorizationMu`. A request's `rv` is
the version it named, `eff` the one `AnswerQuestion` binds (1 for none),
`sv` the version it read. `resp` is the response, with the question as the
deciding read or transaction saw it.

### Mapping a code change to a model change

- A new condition in the `CloseQuestion` UPDATE, or one dropped: change
  `win` in `AnsClose` or `SweepClose`.
- A change to the lost-change switch, `questionChangeError` or
  `questionClosed`: change the `CASE` arms of `AnsClose`, and the rule text
  if the promised reason changed on purpose.
- A change to what `AnswerQuestion` decides before the transaction
  (`settled`, the version pick, the pre-check, which mail it builds):
  change `AnsRead`.
- A change to `replyKey`, `questionReply` or `insertQuestionReply`: change
  `mkey`, `target` and `taken`.
- A new writer of the question's state, version or answer: a new action.
- Moving a step out of `admitRecipient`, or a new lock: change `LockFree`
  and `Take`.

## Bounds, assumptions and what is not covered

- Bounds: one question; two answer requests, each sent once, from two
  members, with key none or k1 and answer a or b, naming no version or any
  version that exists when it reads; versions up to 2; the sweeper reads
  and closes any number of times; at most one planted reply key. Both
  sources: `ask` (stands for report questions too) and `needs-input`.
- Assumed: a request names only a version that existed when it was sent.
  The deadline has always passed, so the sweeper may run whenever the
  question is open and the run live. The questions setting stays on.
  Option and words answers are one kind; the replay check compares kind,
  option and words together, which the model folds into one value.
- Also checked once, not part of `check.sh`: with `AuthMu = FALSE` (no
  `s.authorizationMu` around `AnswerQuestion`) every rule still holds
  (9,683,380 states, about 2.5 minutes), so the rules rest on the store
  transactions, not on that lock.
- Not modeled: the questions setting turned off (`ErrQuestionsOff`),
  pictures and `ErrQuestionVersionRequired` for a version 1 question with
  pictures, mail sizing (`ErrAnswerTooLong`), the Assistant's delegate
  actions (`intendDelegateAnswer`, `failDelegateAnswer`), connector scope
  and in-person refusals, who may answer (`admitRecipient`'s control and
  Steer checks), `CreateQuestion` and its key matching, `QuestionForReader`
  and `QuestionRecord`, handoff of the owner, events and push
  (`questionChanged`, `QuestionSettled`), and the inbox wake after a reply.
- Not checked: that an answer or default is eventually recorded
  (liveness). A planted reply key blocks every answer under that key
  forever, which these safety rules allow.

## Coverage record

Sync commit: `54ba6cf639b17a8c02083a70d56b081bf1ba1ad9`. There the model
describes:

- `internal/sshd/question_answer.go`: `questionAnswer`, `admitRecipient`
  (the lock only), `deliverNeedsInputAnswer` (its outcomes),
  `questionChangeError`, `questionClosed`, `questionDismiss`.
- `internal/coord/questions.go`: `AnswerQuestion`, `ReopenQuestion`,
  `defaultDueQuestions`, `replyKey`, `questionMail`, `askOwner` (the
  `replaces` path), `reportQuestionsDone` (supersede only).
- `internal/store/questions.go`: `CloseQuestion`, `questionReply`,
  `insertQuestionReply`, `ReopenQuestion`, `DismissQuestion`,
  `WithdrawQuestion`, `DueQuestions`, `supersedeNeedsInput`,
  `dismissQuestions`.
- `internal/store/question_versions.go`: `ReplaceQuestion`.
- Left out on purpose: `CreateQuestion`, `questionByKey`, `askedAlike`,
  `QuestionForReader`, `QuestionVersions`, `sweepQuestions` (only the
  ticker around `defaultDueQuestions`).

Move the sync commit only after you confirm that the model describes the
code at the new commit, and the expected results above are what the check
reports there. For drift that built up across commits made without this
skill, use the `maintain-formal-verification-skill` skill
([`../maintain-formal-verification-skill/SKILL.md`](../maintain-formal-verification-skill/SKILL.md)).
