# Decision transcripts

All times are UTC. All run, question, packet, message, device and member identifiers in these files belong to throwaway data. The first member signs in as alice and appears as admin. The second is bob. The folder numbers below match the assignment, not execution order. JSON files contain selected RPC inputs and results, browser request paths in order, and answers read back through question.history. Browser logs omit headers, gateway URLs and retry keys. Session mail omits acknowledgement credentials. Paths below are relative to this directory.

## 1. A pictured question

I ran the repository helper, then launched the scripted mock using run.launch in Enhanced mode. See [launch parameters and settings](01/launch177-desktop.json).

```sh
H=/workspace/.agents/skills/verify-cloudfield/control-cloudfield
$H launch --second-member
R=/tmp/cfv-DgvZrm
$H doctor "$R"
$H drive "$R" /tmp/launch177.ts
```

The helper has no pictured ask recipe. I used docker exec -i cloudfield-run-run-e2z0arz3mb to operate the session-mounted CLI as the mock user inside its own private sandbox. The session had coord.ask.pictures. I copied decisions/example into /tmp/charts in that sandbox and started the following terminal through terminal start.

```sh
httpd -f -p 127.0.0.1:5173 -h /tmp/charts
```

The session ran browser open, browser screenshot and artifact retain for each of three desktop and three phone images. [Commands and responses](session/cap177.log) show a clean checkout at 28ab4c2 and six separate real packets. These are captures of static sample charts. I wrote [first.json](session/first.json) to /tmp/question.json inside the mock container.

```console
$ /usr/local/bin/cloudfield-internal ask --owner --question-file /tmp/question.json --idempotency-key test-first
{"schema_version":"v3","ok":true,"result":{"question_id":"q-fcdpjvef9z","version":1}}
```

Needs you showed the question, three options and six pictures. [Ask](session/firstask.log) · [screen](02/first177-phone-01-needs-you.png)

## 2. Assistant off, panel never opened

```sh
$H drive "$R" /tmp/first177.ts --viewport phone
```

Before opening the dashboard I set assistant.settings with use_assistant false and verified the setting. In a new phone context I opened Needs you, tapped the question and [selected B](02/first177-phone-02-selected.png). There was no Assistant button. Confirm B sent attention.list once and then question.answer with version 1 and option b. HTTP 200 returned {"state":"answered","version":1}. [Receipt](02/first177-phone-03-confirmed.png) showed Confirmed B and the revision. [History and network](02/first177-phone.json) show use_assistant still false and exactly one Assistant method, assistant.status. No Assistant setup, start or prompt request appeared. This observes dashboard traffic, not every outbound server connection. [One reply](session/firstmail.log) carries the two chosen digests.

## 3. A person answers in Assistant

```sh
$H drive "$R" /tmp/assistant177.ts
$H drive "$R" /tmp/assistant177.ts --viewport phone
```

I enabled the panel without signing in an agent. [Needs you](../A/same) and [Assistant](../A/assistant) exposed q-9htw08t3zx. The panel said Needs setup. Opening it automatically tried to start sign-in in the empty test sandbox. The phone showed this error.

```text
The sign-in could not start
scheduler: install Claude Code for the assistant exited 127: OCI runtime exec failed: exec failed: unable to start container process: exec: "npm": executable file not found in $PATH
```

No real login or agent CLI was used. I tapped Confirm B on the phone. [HTTP 200 and history](03/assistant177-phone.json) show the signed-in member's answer. [Receipt](03/assistant177-phone-05-assistant-confirmed-dark.png) · [other surface after answer](03/assistant177-phone-07-needs-after.png).

I repeated this with a single decision on the fresh proof board after the plain answer test. [Desktop Needs you](03/desktop-needs-dark.png) · [desktop panel](03/desktop-panel-dark.png) · [phone Needs you](03/phone-needs-dark.png) · [phone panel](03/phone-panel-dark.png) · [receipt](03/phone-receipt-dark.png) · [phone history](03/phone-single.json). The panel was scrolled to the start of the decision.

The skill provides no model actor to attempt this in the private instance. The [separate test transcript](14/authority.log) exercises the real tool dispatcher and AssistantLocal against isolated test fixtures. The dispatcher returned -32001 for the pictured question.

```text
question.answer: question q-pictures has pictures, a group or a later version, so the Assistant cannot answer it; answer it yourself in Needs you or with `cloudfield answer`
```

## 4. In words

```sh
$H drive "$R" /tmp/more177.ts --label wordsrace
```

[Typed](04/wordsrace-desktop-01-written.png) “Keep the hourly map and add total sessions above it.” Send answer issued question.answer with text and version, no intervening attention.list. [Receipt](04/wordsrace-desktop-02-receipt.png) and [history](04/wordsrace-desktop.json) agree on the exact text, answer_kind words and no winning option. The later tab setup in this same drive failed. See 8.

## 5. Deadline

```sh
cloudfield-internal ask --owner --question-file /tmp/question.json --idempotency-key test-default
$H drive "$R" /tmp/default177.ts
$H drive "$R" /tmp/sweep177.ts
```

[Input](session/default.json) set five minutes and A. No clock or data changes. At 07:00:59.5788588 the deadline passed. The [first history check](05/default177-desktop.json) still found no closed row. The server sweeps once per minute (internal/coord/questions.go). At 07:01:45.841319151 it closed the question, about 46 seconds late. [History](05/sweep177-desktop.json) records state defaulted, answer_kind default, version 1, option a, no answered_by. [Screen](05/sweep177-desktop-02-default.png) says “Went ahead on its default: A · Daily bars”. [Mail](session/defaultmail.log) says nobody answered.

## 6. Checkout changed

```sh
$H drive "$R" /tmp/stale177.ts
$H drive "$R" /tmp/stale177.ts --viewport phone
```

The helper's BusyBox has no git. I committed test text to insights.txt from the sandbox host in the skill-owned checkout while the session was open. See 12 for timing. [Pictures out of date](../A/stale) appeared for 28ab4c2 → 8d8fe0e. The person could still confirm B. [Receipt](06/stale177-phone-03-answered-stale.png) · [history-stop2](06/stale177-phone.json) · [mail](session/stalemail.log). History returned answer_checkout 8d8fe0e2b758bc9097b1b1d42575d43962ec6be6, answer_checkout_observed_at 2026-12-14T06:58:36.398422278Z and pictures_out_of_date true. Past questions did not display that observation timestamp.

I also ran an ordinary mock edit.

```sh
$H cli "$R" -- cloudfield message run-e2z0arz3mb 'run echo Weekend >> insights.txt; echo Edited'
$H drive "$R" /tmp/dirty2.ts
```

The first ask reused expired B from test 7 and [failed at admission](session/dirtyask.log). I asked a separate [A/C question](session/dirty2.log) with still-valid captures at 8d8fe0e. The checkout had a modified file at that same HEAD. [Before Confirm](06/dirty2-desktop-01-dirty2.png) showed no warning because current_revision was absent. [Answer record](06/dirty2-desktop.json) had answer_checkout_dirty and pictures_out_of_date both true. [Mail](session/dirtymail.log) named the uncommitted changes. The screen and the session can disagree.

## 7. Expired pictures

Fixture for [all expiry pictures](../A/expired). After the ask I set the two B packets' expires_at to one second in the past in the private SQLite database. Their original lifetime was 30 days. [Exact packet IDs and nanoseconds](session/expfix.log).

```sql
UPDATE evidence_packets SET expires_at=? WHERE run_id=? AND id=?
```

```sh
$H drive "$R" /tmp/expired177.ts
$H drive "$R" /tmp/expired177.ts --viewport phone
```

The screen said Pictures expired and removed Confirm for B. I submitted B via question.answer through the gateway to check enforcement. [HTTP 409](07/expired177-phone.json) gave -32003, reason pictures_expired. I selected [A](07/expired177-phone-03-valid.png) in that same decision and [confirmed](07/expired177-phone-04-confirmed-a.png). HTTP 200, option a.

## 8. Two tabs

```sh
$H drive "$R" /tmp/race177.ts
```

I opened q-73vhbpy32f twice in one browser context. A chose Daily bars. B chose Hourly map. A Playwright barrier waited for both question.answer requests, then released both unchanged. [Tab B](08/tab-b.png) got HTTP 200 and the receipt. [Tab A](08/race177-desktop-02-tab-a.png) showed “This decision was answered elsewhere.” HTTP 409 had reason already_answered and the winning member. [Both responses and history](08/race177-desktop.json) · [one reply for that correlation ID](session/race2mail.log). The second tab used the helper’s unresized 1280 × 720 desktop context.

Two driver failures preceded this check. I first used page=needs-you&question= instead of the app’s page=needs-you&id=. Then I opened the second tab from the page’s post-navigation URL and could not find the B radio. Opening the original helper navigation in the same context worked. [Logs and failure pictures](attempts). The second tab was waiting on its selector when I started the first checkout timing test. This overlapped two browser jobs for about 22 seconds. Subsequent drives ran serially.

## 9. CLI

I used the skill’s cloudfield link to the built CLI. The helper accepts that spelling of cfd. The question was already at version 2.

```console
$ cloudfield answer run-e2z0arz3mb q-4hpzsm31jn --version 1 --option b
cloudfield: question.answer: question q-4hpzsm31jn changed: it is at version 2 now; review it again and answer that version; it is now:
```

The CLI printed the new options and captions, then exited 1. [Full transcript and exit codes](09/cli.txt).

```console
$ cloudfield answer run-e2z0arz3mb q-4hpzsm31jn --version 2 --option b
session run-e2z0arz3mb question q-4hpzsm31jn: answered b (Hourly map)
```

## 10. Replacement

```sh
$H drive "$R" /tmp/replace177.ts
cloudfield-internal ask --owner --question-file /tmp/question.json --idempotency-key test-fresh2 --replaces q-4hpzsm31jn
```

The second command ran in the mock sandbox while the first was displaying B. The session got the same ID with version 2. [Before](10/replace177-desktop-01-before-replace-dark.png) · [after the event](10/replace177-desktop-03-replaced-dark.png) · [after selecting again](10/replace177-desktop-05-review-v2-dark.png). The screen said “New pictures are ready. Review them before confirming.” Confirm was disabled until a new choice. The UI showed the new revision, with no numeric version label. The [list and refusal](10/replace177-desktop.json) show version 2 and HTTP 409 version_changed for a version 1 answer. The successful CLI answer in 9 produced [history with earlier](../A/logs/history177-desktop.json) and [expanded thumbnails](../A/history).

## 11. New pictures

```sh
$H drive "$R" /tmp/request177.ts
$H drive "$R" /tmp/request177.ts --viewport phone
$H drive "$R" /tmp/dup177.ts
$H drive "$R" /tmp/dup177.ts --viewport phone
$H drive "$R" /tmp/refuse177.ts
$H drive "$R" /tmp/refuse177.ts --viewport phone
```

[Asking](../A/asking) and [Retry](../A/failed) used a held request and an injected Chromium connection failure. I tapped Retry on the phone and let the request through. [HTTP 200 requested](11/request177-phone.json) left the decision open and wrote [one request mail](session/freshmail.log). The list showed the name and time. I handed the session to Bob using run.handoff so he was now entitled to answer. [Bob's screen](../A/already) identified admin as requester. Bob’s own question.pictures.request returned [already_requested](11/dup177-desktop.json), also on [phone](11/dup177-phone.json). He handed it back. The session [captured new sizes and retained them](session/newpics.log), then replaced the pictures as in 10. The new version had no pictures_requested.

For [Refresh](../A/refused), I replaced another question while the browser was sending the request and held list updates. This changed the recommendation reason without changing option IDs. [Real server 409](11/refuse177-phone.json) named version 3 on phone and version 2 on desktop. I pressed Refresh and released the list. The refreshed control became available again.

## 12. Confirm and list timing

```sh
$H drive "$R" /tmp/stop177.ts
$H drive "$R" /tmp/stop2.ts
$H drive "$R" /tmp/stop2.ts --viewport phone
$H cli "$R" -- cloudfield close run-e2z0arz3mb --outcome abandoned
$H drive "$R" /tmp/dismiss177.ts
```

I counted browser requests starting at the press and ending immediately before the write. The raw network arrays include later refreshes.

| Press | List calls before write | Result |
|---|---:|---|
| [Confirm B, Needs you](02/first177-phone.json) | 1 | question.answer |
| [Confirm B, Assistant](03/assistant177-phone.json) | 1 | question.answer |
| [Send answer in words](04/wordsrace-desktop.json) | 0 | question.answer |
| [Dismiss after close](12/dismiss177-desktop.json) | 0 | question.dismiss |
| [Changed list, desktop](12/stop2-desktop.json) and [phone](12/stop2-phone.json) | No write | Two list calls total, the check and a refresh. Both showed [This decision changed. Review it again.](../A/stopped) |

For each timing test I appended a line to insights.txt and committed it in the private checkout just as the browser requested attention.list. [Immediate test](12/stop177-desktop.json) moved 28ab4c2 → cfde08d. The UI sent the answer, with no warning. Its [history-stop](06/stale177-phone.json) shows the older reading at 06:57:32.195881294. The files named stop177-desktop-02-stopped and 03-stopped show that unexpected **accepted** answer. The label describes what the test sought. On another question I waited 5.4 seconds before each press. Both new HEADs were seen and neither answer went out. The five-second reuse window is documented in docs/coordination.md and implemented in internal/sshd/question_pictures.go. One list read does not ensure a new checkout observation.

## 13. Member outside the workspace

```sh
$H drive "$R" /tmp/access177.ts
$H drive "$R" /tmp/restore177.ts
```

Alice revoked Bob's test workspace access. Bob’s workspace.list returned an empty list. For the real open question and a made-up ID he got HTTP 404, code -32000, with only the ID differing.

```text
question.answer: unknown question q-33yq14pxhj
question.answer: unknown question q-test000000
question.dismiss: unknown question q-33yq14pxhj
question.dismiss: unknown question q-test000000
```

[Requests, results and audit.list](13/access177-desktop.json) · [Bob’s screen](13/access177-desktop-01-bob-no-access.png). For each method Bob saw only his two attempts. Alice could see 19 answer rows. The real question remained open. While Bob was intentionally removed, doctor reported “FAIL bob reaches workspace project ws-mn6vs33m1y”. I restored his access and doctor passed.

## 14. Connector and Assistant authority

The skill does not expose a live connector or Assistant tool caller. I ran the existing focused tests separately from the private server. A Go overlay outside the checkout added t.Logf calls only to test files to print results. [Transcript](14/authority.log).

```sh
go test -overlay=/tmp/test177.json -count=1 -p=1 -v -run '^(TestAssistantAnswersNameNoVersion|TestAssistantCannotAnswerAQuestionWithPicturesOrALaterVersion|TestConnectorAnswersAQuestionByVersion|TestAssistantLeavesAQuestionByVersionToThePerson)$' ./internal/assistant/tools ./internal/sshd ./internal/ops
```

The real ops tool against a fake caller refused aether_answer without version before calling question.answer. With version 1 it forwarded version 1 to the fake caller even though the listed question was at 2. This checks the forwarding contract. It does not establish a successful live connector answer. The real Assistant dispatcher and the separate server test both refused the pictured question, including an attempted answer without version.

## Capture record

[Session checks](session/claim.log). I put a later real test commit in a picture's revision field and tried to ask again. The CLI exited 2 with -32602 and “ask: --question-file: \"revision\" is set by the server; leave it out”. The session’s /proc/self/mountinfo showed /run/aether ro,relatime. test -w on the original capture JSON returned 1. artifact get still showed the clean original 28ab4c2. I checked writability and attempted an override through the ask file. I did not change host metadata or remount anything.
