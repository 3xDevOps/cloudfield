# CLO-177 strings on origin/cloudfield/clo-177-proof (67e9cf3ef) against main

Updated from 14e3aa296 to 67e9cf3ef. Total rows: 226 (the 14e3aa296 list counted the same way has 224; the user-given 218 count differs by how rows are counted; +2 NEW). NEW: 2. CHANGED: 7. Removed: 0 whole rows, 2 string fragments (see Removed).
Marks: NEW = row not in the 14e3aa296 list; CHANGED = string or its condition differs from 14e3aa296 (old in the note). Unmarked rows still exist at 67e9cf3ef with their file:line updated.

Base: merge-base d4f45203d. Paths are relative to the repo root; line numbers are at 67e9cf3ef.
Placeholders: {x} is a JS template value, %s / %d / <x> as in Go. `named()` in cmd/aether rewrites the word "cloudfield" in CLI text to the running command name (cli.SelfCommand()), so the draft's `cfd` is how it reads when run as cfd. Go refusals are `method: text`; the method prefix is added in code and shown here where it is part of the message.

## 1. Dashboard - decision view (Focus) and Needs you

| Text | Where a person sees it | file:line |
|---|---|---|
| `{n} of {total}` (position of the question in its group) | Focus header, right of the back button | web/src/components/focus/decision.tsx:772 |
| `Back to {item.title}` | Focus back button | decision.tsx:770 |
| `{blockers.length} blocking` | Focus header button to the first other blocker | decision.tsx:776 |
| `Blocks work` | Focus badge; also on group card lead | decision.tsx:780; web/src/components/focus/group.tsx:206 |
| `Agent picks {letter}` (+ the asker's reason beside it) | Focus pick line | decision.tsx:784 |
| `Agent’s pick` | Focus option tile chip (wide layout) | decision.tsx:278 |
| `Default at {time} · {letter} ({label})` | Focus default line | decision.tsx:762 |
| `Went ahead with: {letter} ({label})` | Focus, a defaulted question | decision.tsx:789 |
| `The session ended, so it takes no other answer now.` | Focus, defaulted and ended | decision.tsx:793 |
| `The session ended: your answer goes to its parent session.` | Focus, ended with parent | decision.tsx:795 |
| `The session ended: nothing reads an answer now. Launch a follow-up session with your answer, or dismiss the question.` | Focus, ended, no parent | decision.tsx:796 |
| `You can no longer answer this decision.` | Focus footer, defaulted and not answerable | decision.tsx:864 |
| `{holderName} owns this session and nobody controls it, so the question is theirs to answer.` | Focus footer when the viewer is not the one answering (vacant control) | decision.tsx:865 |
| `{holderName} controls this session, so the question is theirs to answer.` | same, someone controls | decision.tsx:865 |
| `Pictures out of date` | Callout title | decision.tsx:800 |
| CHANGED `The code moved from {before} to {after}. These pictures were taken before the code moved.` | Out-of-date callout body, clean checkout (before/after are 7-char revisions). Text identical to 14e3aa296; the condition changed. Appears when: the question has a current_revision, the chosen option has a verified, unexpired picture with a revision, one of those revisions differs from current_revision, and current_dirty is not true. Old condition: any verified picture (expired or not) at another revision. | decision.tsx:802 (condition: decisions.ts:97-101) |
| NEW `The session has uncommitted changes since {before}. These pictures were taken before them.` | Out-of-date callout body, same revision but uncommitted changes. Appears when: current_dirty is true, current_revision is set, and every verified unexpired revisioned picture of the chosen option is at current_revision (the first such picture is `before`, equal to `after`). | decision.tsx:804 |
| NEW `The code moved from {before} to {after} and has uncommitted changes. These pictures do not show the current code.` | Out-of-date callout body, moved and uncommitted. Appears when: current_dirty is true and a verified unexpired revisioned picture of the chosen option is at another revision than current_revision. | decision.tsx:805 |
| `Pictures expired` | Callout title | decision.tsx:810 |
| `The session no longer has these pictures.` (or the server refusal text when the answer was refused for expiry) | Expired callout body | decision.tsx:811 |
| `New pictures are ready. Review them before confirming.` | Callout when a replacement brought new pictures | decision.tsx:816, :480 |
| `This decision changed. Review it again.` | Callout (also title on a version_changed refusal) | decision.tsx:817, :819, :480 |
| `View new pictures` / `Back to decision` | Button in the draft-behind callout over the words form | decision.tsx:476 |
| `Ask for new pictures` | Focus button | decision.tsx:899 |
| `Asking for new pictures…` | same button while the request is in flight | decision.tsx:899 |
| `{asked.by_name} asked for new pictures at {time}. This decision is still open.` (the second sentence is omitted when the question is defaulted) | Status line after a request | decision.tsx:723 (`still` at :719) |
| `New pictures requested. This decision is still open.` (same omission) | Status line after this session's request | decision.tsx:723 |
| `This session has ended. New pictures are unavailable.` | Under the out-of-date / expired callout when the session ended | decision.tsx:729 |
| `Could not ask for new pictures` + server text | Failed request | decision.tsx:737 |
| `Retry` | Failed request button (retryable) | decision.tsx:742 |
| `Refresh` | Failed request button when reason is version_changed, question_closed, session_ended or no_pictures | decision.tsx:741 |
| `Confirm {letter}` / `Confirm {letter} · {label}` (narrow / wide); `Follow up: {letter}` / `Follow up: {letter} · {label}` on an ended session | Confirm button | decision.tsx:758, :907-908 |
| `Choose an option or answer in words.` | Confirm button when nothing chosen; also placeholder in the pictures area | decision.tsx:910, :858 |
| `Sending…` | Confirm button while sending | decision.tsx:904 |
| `Checking whether your answer was sent…` | Confirm button after the send is past its deadline | decision.tsx:904 |
| `Answer in words` / `Follow up in words` | Button and field label | decision.tsx:894, :468 |
| `Answer to {title}` | Words field aria-label | decision.tsx:487 |
| `Your answer…` | Words field placeholder | decision.tsx:488 |
| `Enter an answer before sending.` | Words form validation | decision.tsx:501 |
| `Cancel` | Words form | decision.tsx:503 |
| `Send answer` / `Launch a follow-up` | Words form submit | decision.tsx:506 |
| `Dismiss` | Focus button on an ended question | decision.tsx:890 |
| `Could not send your answer` | Failed answer title | decision.tsx:875 |
| `Could not dismiss the question` | Failed dismissal title | decision.tsx:875 |
| `Retry` / `Retry dismissal` | Failed answer / dismissal button | decision.tsx:879 |
| `This decision was answered elsewhere.` | Focus footer and stored refusal text | decision.tsx:868, :688 |
| `View answer` | Button beside it, opens Past questions | decision.tsx:869; web/src/routes/needs-you/ask-card.tsx:112 |
| `Picture size` (aria-label); `Desktop`, `Phone`, `Compare`; `Compare desktop and phone` (aria-label of Compare) | Size switch | decision.tsx:824, :246, :828 |
| `Compare needs both a desktop and a phone picture.` | Under the size switch | decision.tsx:837 |
| `Selected {letter}, {label}.` | Screen reader announcement | decision.tsx:839 |
| `Options for {q.text}` | Option list aria-label | decision.tsx:842 |
| `{letter}, {label}` | Option tile aria-label | decision.tsx:260 |
| `Review {q.text}` | Focus section aria-label | decision.tsx:766 |
| `No picture for this option.` / `No desktop picture.` / `No phone picture.` | Empty picture frame | decision.tsx:324 |
| CHANGED `Previous picture` / `Next picture` / `{at} of {n}` | Picture stepper. In Compare (a labelled frame) the two buttons are icon-only (chevron left/right, 44 px) named `Previous picture` / `Next picture` by aria-label; in Desktop and Phone they keep the visible words. Old: visible text buttons in every size. | decision.tsx:331-341 (Compare :333-335, others :339-341) |
| `Showing {Desktop\|Phone\|Compare}, picture {at} of {n}.` | Screen reader (live) | decision.tsx:346 |
| `{letter}, {label}, {Desktop\|Phone\|Compare}, picture {at} of {n}` | Picture alt name | decision.tsx:318 |
| `Zoom {label}` / `Zoom {label}, {Desktop\|Phone\|Compare}` | Zoom button label | decision.tsx:376 |
| `{letter} · {label} · ` + caption | Picture caption line | decision.tsx:360 |
| `Desktop: {caption} · Phone: {caption}` | Compare caption when they differ | decision.tsx:405 |
| `Desktop {revision}` / `Phone {revision}` | Compare revisions when they differ | decision.tsx:408-409 |
| `Revision unknown` (visible) with title `The session couldn’t verify which code produced this picture.` | Revision chip | decision.tsx:422 |
| `. The session couldn’t verify which code produced this picture.` | Revision chip, screen reader text | decision.tsx:425 |
| `Loading picture…` | Picture while loading | web/src/components/focus/picture.tsx:107; zoom.tsx:89 |
| `Expired` (tile and frame) | Expired picture | picture.tsx:89 and the thumbnail branch just above it |
| `{name}: This picture has expired.` / `This picture has expired.` | Screen reader text of an expired picture | picture.tsx:90 |
| `You can’t view this picture.` / `Could not load this picture` + error | Picture read failure | picture.tsx:111; zoom.tsx:84 |
| `Retry` | Picture read failure | picture.tsx:113; zoom.tsx:86 |
| `{Desktop\|Phone}[ · {w} × {h}][ · Revision unknown]` then ` · {revision7}` | Zoom header | zoom.tsx:55-56 |
| `Use the arrow keys to pan.` | Zoom dialog description (sr-only) | zoom.tsx:58 |
| `{letter}, {label}, {Desktop\|Phone} picture, zoomed` | Zoom pan area aria-label | zoom.tsx:63 |
| `This picture has expired.` | Zoom body when the picture is gone | zoom.tsx:73 |
| CHANGED `Zoom out`, `Zoom in` (aria-labels), `Fit`, readout `{fit}%` or `{scale*100}%` | Zoom controls and readout. The dialog opens at Fit (was 150%). At Fit the readout shows the computed fit percentage (`{fit}%`), or the word `Fit` until the picture and dialog sizes are known. Zoom out and Zoom in are disabled when no smaller/larger step exists (from Fit, steps continue from the fit size); the `Fit` button is disabled while already at Fit. Old: readout `Fit` or `{scale*100}%`, opens at 150%, out/in disabled only at the first/last step. | zoom.tsx:94-97 |
| `Desktop` / `Phone` | Zoom switch to the other size | zoom.tsx:101 |
| `Decisions for {group.item.title}` (aria-label) | Needs you group card | web/src/components/focus/group.tsx:184 |
| `{group name or title}`; source `{title if named} · {workspace} · {tally}` | Group card title and source line | group.tsx:186-187 |
| `{n} decision(s)` or `{k} of {total} answered` | Tally | group.tsx:166 |
| `{n} option(s) · {m} picture(s)` or `{n} option(s) · Default at {time} · {letter}` / `... · No deadline` | Row of a decision in the group | group.tsx:74-78 |
| `Review {q.text}` | Row aria-label | group.tsx:123 |
| `Only you can answer` | Group card lead | group.tsx:208 |
| `Review blocker` | Group card lead button | group.tsx:209 |
| `All decisions answered.` | Group card after the last answer | group.tsx:199 |
| `Answer sent to the session` / `Answer sent to the parent session` / `Sent: the session reads it after its default` | Receipt line, group card, and the ask card's note | group.tsx:67-69 |
| `Confirmed {letter} · {label}` / `Answered in words` | Receipt row | group.tsx:101 |
| CHANGED `Pictures were out of date · {revision}` | Receipt row for an option confirmed on out-of-date pictures. Text identical to 14e3aa296; now also set when the confirmed pictures were at the current revision but the checkout had uncommitted changes (revision is the 7-char `before` of the notice, from decision.tsx:625 via proofOf with the checkout the confirm sent). | group.tsx:102 |
| `Desktop and phone · {rev}` / `Desktop · {rev}, Phone · {rev}`; `Revision unknown` | Receipt row, what the pictures showed | group.tsx:86-89 |
| `Answered decisions` (aria-label) | Needs you list of finished groups | web/src/routes/needs-you/index.tsx:689 |
| `Could not load this decision` + error + `Retry` | Needs you, deep link to a decision failed | index.tsx:622-624 |
| `Could not read what needs you` + error + `Retry` | Needs you, list read failed (text moved into the shared `readError`; was inline before) | index.tsx:632-634 |
| `Loading decisions…` | Needs you, deep link while loading | index.tsx:652 |
| `This decision is no longer waiting for an answer.` | Needs you, deep link to a closed question | index.tsx:653 |

## 2. Dashboard - Assistant panel

| Text | Where a person sees it | file:line |
|---|---|---|
| `Decisions` (aria-label) | Assistant panel section holding open decisions | web/src/components/focus/assistant-decisions.tsx:98 |
| `{workspace} · Asked by {asker} · {tally}` (asker only when someone else's session; tally is `{n} decision(s)` or `{k} of {total} answered`) | Heading above an open decision in the panel | assistant-decisions.tsx:35 |
| `{n} decision(s) on {group name or title}.` / `{n} decision(s) left.` + ` {k} blocks work.` / ` {k} block work.` | Screen reader status when a group arrives or an answer lands | assistant-decisions.tsx:17-18 |
| `Back to Needs you` | Button on a finished group in the panel | assistant-decisions.tsx:132 |
| Every Focus string in section 1 (the panel renders `Decision` with surface "assistant") | Panel | decision.tsx |
| Refusals of departed decisions with `View answer` and `Dismiss` | Panel | web/src/routes/needs-you/ask-card.tsx:112-114 |

## 3. Dashboard - Past questions / history

| Text | Where a person sees it | file:line |
|---|---|---|
| `{who} answered{ through X}: {letter} · {label}` (for a decision; a plain question keeps the label alone). With who = `You` when the viewer answered. Same pattern after `... answered ... after its default was taken: ...` | Past questions outcome line | web/src/routes/needs-you/history.tsx:65, :67 (option text from `named()`, :48-52) |
| `It had gone ahead on its default: {letter} · {label}` / `Went ahead on its default: {letter} · {label}` | Past questions | history.tsx:67, :69 |
| `Its pick: {letter} · {label}` | Past questions | history.tsx:112 |
| `Asked earlier · {n}` | Disclosure of earlier versions of a replaced question | history.tsx:127 |
| `Asked {time}` ` · ` `{letter} {label}, ...` | Earlier version row | history.tsx:133, :136 |
| `Agent picks {letter}` | Earlier version row | history.tsx:139 |
| `Zoom {label}, {Desktop\|Phone}, picture {n}` (aria-label); picture name `{letter}, {label}, {Desktop\|Phone}, picture {n}` | Earlier thumbnail | history.tsx:161, :158 |

## 4. Server refusals

question.answer (internal/sshd):

| Text | Where an agent or person sees it | file:line |
|---|---|---|
| `question.answer: unknown question {id}` (also question.dismiss and question.pictures.request, with their method name) | Caller of the method; also for a question the caller may not see | internal/sshd/question_answer.go:70 |
| `version must be a question version from 1` | question.answer invalid params | question_answer.go:123 |
| `idempotency_key is invalid` | question.answer invalid params | question_answer.go:125 |
| `store: the answer must name the question version it answers` | question.answer, no version on a question that needs one | internal/store/questions.go:89 (via question_answer.go questionChangeError) |
| `question.answer: question {id} changed: it is at version {n} now; review it again and answer that version` (reason version_changed) | question.answer and question.dismiss | question_answer.go:345 |
| `question.answer: idempotency_key already answered question {id} with another answer; use a new key for a new answer` | question.answer | question_answer.go:348 |
| `question.answer: every picture of option {id} has expired; ask the session for new pictures, or answer in words` (reason pictures_expired) | question.answer | internal/sshd/question_pictures.go:65 |
| `question.answer: question {id} has pictures, a group or a later version, so the Assistant cannot answer it, even on a card` | Assistant answering | question_answer.go:223 |
| `question {id} is already {state}` (existing text, now carries a reason and answer data for already_answered) | question.answer | question_answer.go:399 |

question.pictures.request (internal/sshd/question_pictures_request.go; all prefixed `question.pictures.request: ` unless shown):

| Text | Where | file:line |
|---|---|---|
| `version is required: the question version whose pictures you saw` | invalid params | :77 |
| `idempotency_key is required and must be valid` | invalid params | :79 |
| `question.pictures.request: only a person in the Cloudfield app or CLI may ask for new pictures, not {connector label}` | connector caller (reason not_allowed) | :86 |
| `question.pictures.request: only a person in the Cloudfield app or CLI may ask for new pictures, not the Assistant` | Assistant caller (reason not_allowed) | :89 |
| `question.pictures.request: this server keeps no questions` | unavailable | :93 |
| `question.pictures.request: only the person who answers question {id} now may ask for new pictures` | member not allowed (reason not_allowed) | :132 |
| `question.pictures.request: workspace {id} has the questions setting off (a workspace admin turns it on with `cloudfield workspace settings --questions on`)` | unavailable | :142 |
| `question {id} is a needs-input report's and shows no pictures; answer it instead` | invalid params | :144 |
| `question.pictures.request: question {id} is already {state}, so it takes no new pictures` (state with `_` replaced by space; reason question_closed) | conflict | :147 |
| `question.pictures.request: question {id} changed: it is at version {n} now; review it again` (reason version_changed) | conflict | :150 |
| `question.pictures.request: question {id} shows no pictures, so there are none to take again; answer it, in words if no option fits` (reason no_pictures) | conflict | :153 |
| `question.pictures.request: session {run} waits on a needs-input question; answer that first, then ask for new pictures for question {id}` (reason answer_first) | conflict | :156 |
| `question.pictures.request: session {run} has ended, so nothing would take new pictures for question {id}` (reason session_ended) | conflict | :159 |
| `question.pictures.request: asking for new pictures is not available yet` | while the picture-questions switch is off | internal/coord/question_pictures_request.go:16 |

coord.ask (internal/coord; invalidParams adds the `coord.ask: ` prefix):

| Text | Where | file:line |
|---|---|---|
| `coord.ask: pictures, groups and replaces are not available yet; ask without them` | switch off | internal/coord/questions.go:255, :60 |
| `coord.ask: options, pick, reason, default, deadline_minutes, urgency, in_person, group and replaces are only for to owner` | ask to a session | internal/coord/mailbox.go:338 |
| `coord.ask: replaces names no question session {run} asked` | not found | questions.go:268 |
| `coord.ask: the question replaces names is no longer open; read your inbox for what closed it` | conflict | questions.go:270 |
| `coord.ask: a needs-input question cannot be replaced; your next report replaces it` | invalid params | questions.go:272 |
| `coord.ask: the workspace has the questions setting off` | unavailable | questions.go:274 |
| `coord.ask: question {id} already matched {16} idempotency keys; retry one of those asks with its key and its payload unchanged, or, while it has fewer than {16} versions, replace it with replaces` | key cap | questions.go:277 |
| `coord.ask: question {id} has {16} versions, the most it may have; withdraw it with ask --withdraw {id}, then {again}; if the withdrawal is refused because the question was answered, read that answer in your inbox instead` where {again} = `ask again under a new idempotency key`, or `put it in your next report's questions under a new idempotency key, as it has no default` when the question has no default | version cap | questions.go:284 (again: :281-283) |
| `coord.ask: replaces keeps the text, options, default, urgency, in_person and group of the question and changes only pictures, pick and reason; ask a new question to change more` | invalid params | questions.go:287 |
| `coord.ask: group id {id} must be 1 to {n} letters, digits, - or _` ; `group name exceeds {n} bytes or is not valid UTF-8` | invalid params | internal/protocol/question.go:284, :287 |
| `option {id} shows at most {n} pictures` | invalid params | question.go:309 |
| `option {id} picture {i} needs a packet_id and an artifact_id of letters, digits, - or _` | invalid params | question.go:314 |
| `option {id} picture {i}: viewport must be desktop or phone` | invalid params | question.go:316 |
| `option {id} picture {i} needs a caption of at most {n} bytes` | invalid params | question.go:318 |
| `option {id} picture {i} needs alt text of at most {n} bytes` | invalid params | question.go:320 |
| `option {id} picture {i}: packet {p} is not one this session retained; retain your captures with `cloudfield-internal artifact retain` and name the packet_id it returns` (option/picture prefix from caller) | invalid params | internal/coord/question_pictures.go:47 (prefix :36-ish) |
| `... packet {p} has expired; take the pictures again and retain them in a new packet` | invalid params | question_pictures.go:50 |
| `... capture {a} is not in packet {p}` | invalid params | question_pictures.go:56 |
| `... capture {a} in packet {p} was retained before pictures carried a digest; retain it again` | invalid params | question_pictures.go:60 |

coord.report, coord.question, coord.reply and other mail senders:

| Text | Where | file:line |
|---|---|---|
| `coord.report: question {n}: pictures, groups and replaces are not available yet; ask without them` | switch off | questions.go:372 via mailbox.go:652 |
| `coord.report: question {n}: a report's question cannot replace one; replace it with coord.ask to owner and replaces` | report with replaces | questions.go:374 |
| `coord.report: question {n}: {picture problem}` (same texts as the picture rows above) | report with bad picture | mailbox.go:661 |
| `coord.question: question_id and a version from 1 are required` | invalid params | questions.go:142 |
| `coord.question: session {run} did not ask question {id} and no answer to it reached the session` | not found | questions.go:147 |
| `coord.question: workspace {id} has the questions setting off` | unavailable | questions.go:165 |
| `coord.question: question {id} has no version {v}; it is at version {n}` | not found | questions.go:174 |
| `idempotency_key may not start with "question:", which keys the server's question mail` (prefix is the method: coord.reply, coord.send, coord.report etc.) | any mail sender | questions.go:675; used at mailbox.go:387, :1459 |

## 5. Mail to sessions

Answer mail body is `{head} {shown}` + the picture/out-of-date text; `{asked}` is `question {id} ({quoted text})` for a plain question and `question {id} ({quoted text}), version {n},` for one with pictures, a group or a later version (questions.go:598-603). `{inWords}` is ` in words` for such a versioned question, else empty.

| Text | Where a session sees it | file:line |
|---|---|---|
| `Your {asked} was answered:` | Option answer, to the asker | internal/coord/questions.go:541 |
| `Your {asked} was answered after your default was taken:` | Option answer after default | questions.go:539 |
| `Your subsession {run} ended before its {asked} was answered. Its answer:` | Option answer, to the parent | questions.go:542 |
| `{who} answered your {asked}{inWords} after your default was taken:` | Words answer after default | questions.go:544 |
| `Your {asked} was answered by {who}{inWords}:` | Words answer | questions.go:546 |
| `Your subsession {run} ended before its {asked} was answered. {who} answered{inWords}:` | Words answer, to the parent | questions.go:547 |
| `Nobody answered your {asked} by its deadline, so your default stands: {label} ({id}).` | Default taken | questions.go:713 |
| `Option {id} picture {i}: {viewport}, packet {p}, artifact {a}[, digest {d}][, revision {r}].` (one line per picture, each preceded by a newline) | Appended to an option answer or default | questions.go:609-626 (pictureLines) |
| `Its pictures do not fit this mail: read them with `{cli} question {id} --version {n}`.` | Appended instead when the lines would exceed the mail limit | questions.go:630 |
| CHANGED `The pictures were out of date: taken at {rev} [and {rev}...], your checkout was at {commit}[ with uncommitted changes] when the server read it, {n} s before the answer.` (old: `... when last seen, {n} s before the answer.`) | Option answer on out-of-date pictures, to the asker (n is at most 60, store.AnswerCheckoutMaxAge). Appears when: the answer chose an option, carried a checkout the server read at most 60 s before, and at least one kept verified picture revision of the option differs from that checkout or the checkout was dirty; the revisions are listed once each. | questions.go:508-513 |
| CHANGED `The pictures were out of date: taken at {rev} [and {rev}...], subsession {run}'s checkout was at {commit}[ with uncommitted changes] when the server read it, {n} s before the answer.` (old: `... when last seen, ...`) | Same, to the parent session when the asking subsession has ended. | questions.go:512-515 |
| `This is not {name}'s consent for releases, credentials, repository settings or other restricted actions.` | Unchanged text, now appended after the picture lines | questions.go:550 |
| `Your owner asks for new pictures for your question {id}. Take them again and replace that question's pictures; the question stays open. Replace them with `{cli} ask --owner --question-file <path> --replaces {id}`, or aether_ask with replaces.` (one string; the two sentences join with a space) | Sent to the asking session when a person presses Ask for new pictures | internal/coord/question_pictures_request.go:32-33 |

## 6. CLI (`cfd answer`, ask/report files, listings)

cmd/aether/answer.go:

| Text | Where | file:line |
|---|---|---|
| `cloudfield answer <session-id> <question-id> [--version <n>] --option <option-id> \| <answer> \| -` | `--help` usage line | answer.go:27 |
| examples `cloudfield answer run-d6ay38tj8j q-1 --option wait` and `... q-1 --version 2 --option wait` | help examples | answer.go:29-30 |
| `   or: cloudfield answer <session-id> <question-id> [--version <n>] --option <option-id> \| "<answer>" \| -   (a session's question)` and `   or: cloudfield answer <session-id> <question-id> "<answer>"\|-   (a teammate's question)` | usage error text | answer.go:37-38 |
| `A session's question: --option chooses an option; anything else is your answer in words, - reads it from stdin.` | usage | answer.go:39 |
| `On a question at version 1 with no pictures and no group, an answer that is an option's id chooses that option, as before;` / `send such words with printf '%s\n' <words> \| cloudfield answer <session-id> <question-id> -. Any other question needs --version <n>,` / `the version you reviewed, which cloudfield sessions <session-id> prints in each command that answers it.` | usage | answer.go:40-42 |
| `Before the answer, --option and --version are flags; an answer that starts with them goes after -- or through stdin.` | usage, last line | answer.go:43 |
| `the id of the option to choose for a session's question` / `the version of a session's question you reviewed` | flag help | answer.go:106-107 |
| `"{s}" is not a question version, a whole number from 1` (prefixed `--version: `) | flag error | answer.go:63, :121 |
| `--version: given twice, as {a} and {b}` | flag error | answer.go:66, :121 |
| `--option: given twice, as {a} and {b}` | flag error | answer.go:84, :121 |
| `--{name} needs a value` | flag error | answer.go:116 |
| `{usage}\n   (after -- comes only the answer; quote it as one argument)` | error | answer.go:129 |
| `{usage}\n   (quote a text answer as one argument)` | error (existing text, new position) | answer.go:139 |
| `--option chooses an option of a session's question and takes no answer in words, --values or --always` | error | answer.go:141 |
| `--version names the version of a session's question and takes no --values or --always` | error | answer.go:143 |
| `--option chooses an option of a session's question; {id} is a {kind}: cloudfield answer {run} {id} <option-id>` | error | answer.go:555 |
| `--version names the version of a session's question; {id} is a sudo request` / `... is a {kind}` | error | answer.go:566, :588 |
| `{id} is a teammate's question, answered in words: cloudfield answer {run} {id} "<answer>"` | error | answer.go:553 |
| `question {q} on session {r} has pictures, a group or a later version, so name the version you reviewed with --version <n>; it is now:` + listing | error without --version | answer.go:402 |
| `question {q} on session {r} has no option {x}: choose one of {ids}, or answer in words: cloudfield answer {r} {q}[ --version {n}] "<answer>"` | error, unknown --option | answer.go:426 |
| `{x} is the id of option {x} ({label}); to choose it: cloudfield answer {r} {q}[ --version {n}] --option {x}. To send {x} as words: printf '%s\n' {x} \| cloudfield answer {r} {q}[ --version {n}] -` | error, words equal an option id on a pinned question | answer.go:434 |
| `{server message}; it is now:` + listing (fallback `{server message}; cloudfield sessions {run} lists it as it is now`) | error on version_changed | answer.go:494, :496 |
| `{server message}; Past questions in Needs you in the Cloudfield dashboard (cloudfield gui) shows the answer` | error on already_answered | answer.go:498 |
| CHANGED `{server message}; Ask for new pictures is in Needs you in the Cloudfield dashboard (cloudfield gui)` (old: `{server message}; answer in words, or message the session for new pictures`) | error on pictures_expired (a refused answer whose option's pictures all expired). | answer.go:500 |
| `session {r} question {q}: {state} {shown}` (shown: `in words` or `{option} ({label})`) | success line | answer.go:452 |
| Listing head: `{run} ask {id} version {n}: {text}` (version only when above 1) | `cloudfield sessions <run>` | answer.go:238 |
| `cloudfield answer {run} {q}[ --version {n}] --option {id}    # {label}` | listing, per option | answer.go:355 |
| `option {id}: {label}` | listing, option the viewer cannot answer | answer.go:357 |
| `  picture {i}, {viewport}: {caption}[ (expired)]` | listing | answer.go:364 |
| `cloudfield answer {run} {q}[ --version {n}] "<answer>"` | listing | answer.go:369 |
| `this question has 1 picture, which a terminal cannot show; view it in Needs you in the Cloudfield dashboard (cloudfield gui)` | listing | answer.go:374 |
| `this question has {n} pictures, which a terminal cannot show; view them in Needs you in the Cloudfield dashboard (cloudfield gui)` | listing | answer.go:376 |

Agent-side `cloudfield-internal` (internal/coordcli):

| Text | Where | file:line |
|---|---|---|
| `  question    read a question you asked your owner and its answer` | help command list | coordcli/cli.go:182 |
| `usage: aether-internal question <question-id> --version <n>` + paragraph from `Read version <n> of a question you asked your owner, ...` to `... when the chosen option's pictures do not fit the mail.` | `question --help` | cli.go:262-270 |
| `the question version to read` | flag help | cli.go:444 |
| `question requires one question id and --version from 1` | usage error | cli.go:458 |
| `with --owner: one question as JSON, with pictures and a group` | flag help | cli.go:743 |
| `with --owner: the id of your open question this ask shows new pictures for` | flag help | cli.go:744 |
| `--question-file and --replaces go with --owner` | usage error | cli.go:760 |
| `--replaces takes the id of your open question` | usage error | cli.go:762 |
| ask usage block starting `usage: aether-internal ask --owner --question-file <path> [--replaces <question-id>] [--idempotency-key <key>]` through `... its version goes up by one.` (shown only when coord.status lists coord.ask.pictures) | `ask --help` | cli.go:355-372 |
| report usage paragraph `Each question may also carry "group": {"id", "name"} and, per option, ...` through `ask --owner --question-file <path> --replaces <question-id>.` (same condition) | `report --help` | cli.go:374-378 |
| `{what}: replaces is not a question field; use ask --owner --replaces <question-id>` | file error (what = `report: --questions-file` or `ask: --question-file`) | coordcli/questions.go:57 |
| `{what}: questions are read from a file, not from standard input` | file error | questions.go:93 |
| `{what}: "digest" is set by the server; leave it out` (same for revision, verified, width, height, expired) | file error | questions.go:103 |
| `{what}: unexpected data after the list or object` | file error | questions.go:109 |
| `--question-file replaces --{flag}; put it in the file` | usage error | questions.go:127 |
| `--question-file replaces the message body; put the question's text in the file` | usage error | questions.go:129 |

## 7. Connector and Assistant tools

| Text | Where | file:line |
|---|---|---|
| `aether_answer with version and option_id or answer, once the user saw its pictures in Needs you in the Cloudfield dashboard` | aether_needs_attention row `answer_with`, question with pictures | internal/ops/attention.go:216 |
| `aether_answer with version and option_id or answer` | `answer_with`, question with a group or later version | attention.go:218 |
| `a person in Needs you in the Cloudfield dashboard or cloudfield answer; the Assistant may not answer it` | `answer_with` on the Assistant surface for such a question | attention.go:168 |
| `the version its item lists` | aether_answer `version` input schema description | internal/ops/write.go:75 |
| `question {id} has pictures, a group or a later version, so aether_answer takes version, the one its aether_needs_attention item lists` | aether_answer refusal when version is missing | write.go:802 |
| `question.answer: the Assistant answers no question with pictures or a later version, so it names no version; answer that question yourself in Needs you or with `cloudfield answer`` | Assistant tool socket, an answer that names a version (any letter case) | internal/assistant/tools/tools.go:339 |
| `{method}: question {id} has pictures, a group or a later version, so the Assistant cannot answer it; answer it yourself in Needs you or with `cloudfield answer`` | Assistant tool socket, a card for such a question | tools.go:642 |
| ` Refused with any close warnings; show them to the user, then retry with acknowledge true.` (was ` With close warnings it is refused with them; ...`) | tail of the aether_mark_reviewed and aether_stop_session descriptions | write.go:104 (used :134, :145) |
| `... aether_get_session with it later reads the message's state, such as accepted while delivery runs. Without one, a repeat within 60s of a message not refused is sent once.` | aether_message_session description tail | write.go:120 |
| `... A pause is not use: after 48 hours unused the server removes a paused Standard or Enhanced session's sandbox; it stays open and paused until aether_resume_session starts a new one.` | aether_pause_session description tail | write.go:127 |
| `Use this when the user wants a session ended: its work is committed to its branch and its sandbox removed; aether_resume_session reopens it in a new one. Without outcome it is killed and ends abandoned, never a way to park one; with outcome it closes as merged or abandoned.` + closeRule + killRule | aether_stop_session description | write.go:145 |

## Draft entries not found in the code

- "Asking for new pictures is not available yet." as a disabled-button reason in the dashboard: not in web/src. Only the server refusal `question.pictures.request: asking for new pictures is not available yet` exists.
- "Earlier pictures · {n}": gone, replaced by `Asked earlier · {n}`.
- "{session} · {workspace}" identity row + "Asked by {asker}": no such row. Only `{workspace} · Asked by {asker} · {tally}` in the Assistant panel heading; the group card source is `{title if named} · {workspace} · {tally}`.
- "You answered: {letter} · {label}" as a literal: not present; the line is `{who} answered{ through X}: {answer}` with who = `You` and answer = `{letter} · {label}`.
- Draft "{name} asked for new pictures at {time}. This decision is still open." as fixed text: the suffix is dropped on a defaulted question (code at decision.tsx:719-723).
- "Retry" for version_changed, question_closed, session_ended, no_pictures: replaced by `Refresh`.
- Mail "taken at <rev>, your checkout was at <commit> with uncommitted changes." without a read time: not in code; the text carries ` when the server read it, {n} s before the answer.` (was ` when last seen, ...` at 14e3aa296).
- #2715 report hint "Question <n> is question q-..., still open; it already matched 16 idempotency keys ...": not in code (removed).
- #2715 "coord.ask: the question replaces names has 16 versions, the most it may have; ask a new question instead": not in code; final text is in section 4.
- #2715 "retry with one of them, or replace it with replaces": reworded, see section 4.
- Draft "Ended session ... replaces wording.md 'Fresh proof is unavailable.'": the old wording is not in code.
- "Stopped"/"Unreachable" rows saying "Request fresh proof": no such strings in web/src (searched "Request fresh", "Fresh proof"). PR 3 live review not on this branch.
- "five description trims": code shows four tools changed (message, pause, mark_reviewed and stop through the shared closeRule, stop's own text); the fifth is not distinguishable in the diff.

## Changed existing strings (old -> new)

- internal/ops/write.go:104 closeRule: ` With close warnings it is refused with them; show them to the user, then retry with acknowledge true.` -> ` Refused with any close warnings; show them to the user, then retry with acknowledge true.`
- write.go:120 aether_message_session: `aether_get_session with it reads the message's state later, as for state accepted, a delivery still running.` -> `aether_get_session with it later reads the message's state, such as accepted while delivery runs.`
- write.go:127 aether_pause_session: `after 48 hours without use the server removes ... sandbox, and the session stays open and paused until ...` -> `after 48 hours unused the server removes ... sandbox; it stays open and paused until ...`
- write.go:145 aether_stop_session: `... its sandbox removed, and aether_resume_session reopens it in a new one. ... never a way to park one. With outcome it is closed as merged or abandoned.` -> `... its sandbox removed; aether_resume_session reopens it in a new one. ... never a way to park one; with outcome it closes as merged or abandoned.`
- coord/mailbox.go:338 coord.ask: `options, pick, reason, default, deadline_minutes, urgency and in_person are only for to owner` -> `options, pick, reason, default, deadline_minutes, urgency, in_person, group and replaces are only for to owner`
- coord/questions.go answer mail heads: `Your question {id} ({text}) was answered:` (and the 5 sibling heads) -> `Your {asked} was answered:` etc.; for a plain question {asked} renders the same as before; for a versioned one it adds `, version {n},` and the words-answer heads add ` in words`.
- coord/questions.go default notice: `Nobody answered your question {id} ({text}) by its deadline, ...` -> `Nobody answered your {asked} by its deadline, ...` (same rendering rule).
- coord mail idempotency keys: `question:{id}:{to}` -> `question:{id}:{version}:{to}` (not shown to people).
- cmd/aether/answer.go usage line: `cloudfield answer <session-id> <question-id> <answer|->` -> `cloudfield answer <session-id> <question-id> [--version <n>] --option <option-id> | <answer> | -`
- answer.go answerUsage: `   or: cloudfield answer <session-id> <question-id> "<answer>"|-   (a teammate's question)` -> now a third line after a new `(a session's question)` line, plus five added paragraph lines (section 6).
- answer.go listing: `cloudfield answer {run} {q} {optionID}    # {label}` -> `cloudfield answer {run} {q}[ --version {n}] --option {optionID}    # {label}`; `cloudfield answer {run} {q} "<answer>"` -> adds `[ --version {n}]`.
- answer.go option-id reply: old behaviour answered an option when the words equalled an option id; now on a pinned question it refuses with the `is the id of option` text (section 6).
- sshd/question_answer.go: `question.answer: unknown question {id}` unchanged text, now method-aware (also question.dismiss, question.pictures.request).
- coordcli report: `report: questions are read from a file, not from standard input` -> `report: --questions-file: questions are read from a file, not from standard input` (prefix `{what}: `); `report: --questions-file: {json error}` -> `{what}: {json error}` with the same prefix.
- web/src/routes/needs-you/ask-card.tsx: refusal actions: `Dismiss` alone -> `View answer` (for an already-answered refusal) plus `Dismiss`.
- web/src/routes/needs-you/history.tsx: option labels in outcome lines `{label}` -> `{letter} · {label}` for decisions (pictures or a group).
- web/src/routes/needs-you/index.tsx: the inline `Could not read what needs you` callout moved into `readError` with the same title, text and Retry button.
- web/src/components/focus/decisions.ts proofOf: out of date when a verified, unexpired picture with a revision is at another revision than current_revision, or the checkout is dirty (new current_dirty); was: any verified picture with a revision at another revision. The notice has three texts (decision.tsx:802-805); the Confirm answer now sends shown_checkout (the revision and dirty flag the notice was drawn from).
- decision.tsx Compare: Previous picture / Next picture become icon buttons (aria-label unchanged); Compare layout, scroll padding and pinned actions changed with no new text.
- zoom.tsx: opens at Fit; readout shows `{fit}%`; Zoom out, Zoom in and Fit are disabled where they would do nothing.
- cmd/aether/answer.go:500 pictures_expired hint: `; answer in words, or message the session for new pictures` -> `; Ask for new pictures is in Needs you in the Cloudfield dashboard (cloudfield gui)`.
- internal/coord/questions.go:513 out-of-date mail: ` when last seen, {n} s before the answer.` -> ` when the server read it, {n} s before the answer.`; the revisions listed are now the answer's kept verified picture revisions (store.QuestionAnswer.PictureRevisions) that differ from the checkout or all of them when it was dirty.

## Removed

Strings in the 14e3aa296 list that no longer exist at 67e9cf3ef (each is replaced by a CHANGED row above; no whole row is gone):

- `; answer in words, or message the session for new pictures` (cmd/aether/answer.go:500)
- ` when last seen, {n} s before the answer.` (internal/coord/questions.go:511, parent variant :512)
