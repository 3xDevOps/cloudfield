# Dashboard design: the hold after Off, a card's reason line, an unreadable conversation, no method label

Read on `main` at 306f321c2. The server's unreadable-conversation sentences come with #2832, and the "earlier action failed" note with #2831.
All sentences marked PROPOSED need someone else's approval. Quoted server sentences are already in code and are shown as they are.

## What already exists (facts the design rests on)

- `assistant.status` carries `resume` (`internal/protocol/assistant.go:280-282`, type in `internal/protocol/assistant_resume.go`:
  `held_since`, `items[]{kind,id,version,workspace_id,wording,paused,inactive}`, `digest`). The server sets it only while the hold
  stands, the Assistant is on, and `assistant-wake` is on (`internal/assistant/resume.go:51-62`, `internal/assistant/assistant.go:481-489`).
  With the option off it is never sent, so the dashboard needs no option check.
- `assistant.resume {digest}` -> `{resumed}` (`internal/sshd/assistant_resume.go:20-44`). A stale digest is `CodeConflict` (-32003),
  message `what resumes changed since you looked; review the new list`, with the new list as `data`. While the Assistant is off it
  is refused with the off error (`resume.go:87-89`). The Assistant and connectors are refused by `memberOnly`
  (`internal/sshd/assistant.go:256-262`); a person on the dashboard is never refused for lack of a right. Success calls `m.notify()`, so the
  status frame drops `resume` with no client re-read.
- The server already points people at this screen: the held reason under `status.wake.held` reads
  `held since you turned the Assistant off: review what resumes in Settings → Assistant, then choose Resume these`
  (`internal/wake/outcome.go:19`). The button label and its place are already set by shipped server text.
- The dashboard side to add: `web/src/lib/assistant-types.ts:143-166` has no `resume` or `wake`, `:29-63` has no `level_note`
  or `held`, and `web/src/lib/api.ts:847-880` has no `assistantResume`.
- `level_note` is served on every card (`protocol/assistant.go:132-134`). On main it is one of four sentences
  (`internal/contextlevel/matrix.go:55-58`: outside text, a teammate's words, more than one of your sessions, one session to another),
  plus "an earlier action failed..." from #2831. On a card from a turn the Assistant started itself, "this conversation"
  becomes "this turn your Assistant started on its own" (`matrix.go:108`). `docs/assistant.md` gains them here.
- Unreadable conversation (PR #2832): `Subscribe`, `History` and `Item` return `errUnreadableLog`, `CodeInternal`, message
  `This conversation could not be read. Start a new conversation.` `internal/webgate/assistant.go:42-53` writes it as a refused ack
  (`code`, `error` only; `ACPStreamResponse` has no `data`, `internal/protocol/acp.go:31-46`). The client's `refused()`
  (`web/src/lib/acp-stream.ts:152-161`) stops only on `-32602`. On every other code it detaches and retries.
  The session does not fill, so the panel shows `EmptyConversation` (`panel.tsx:247-258`).
- `refusal()` (`web/src/lib/api.ts:382-392`) prefixes `${method}: ` unless the message already starts with it. `errorSentence`
  (`web/src/lib/format.ts:101-107`) strips every such prefix, call site by call site. The panel's New conversation confirm shows
  `message(err)` (`web/src/components/confirm.tsx:72-75`), so a person reads `assistant.reset: The previous conversation...`.

## 1. The hold after Off

**What the member sees.** There are two places. Both use the same component (`HeldResume`, new, in `web/src/components/assistant/held.tsx`)
and render only while `status.resume` is set.

- Settings → Assistant, inside the "On or off" section directly under Use the Assistant (`routes/settings/assistant.tsx:175-197`), because the
  server's sentence sends people here. A `Callout tone="needs-you"` shows the held line, then the list with each item's server wording, then
  each `inactive` reason under its item in muted text. The primary **Resume these** button sits at the foot of the list it resumes.
- The panel, in the slot where `AutoApproveLine` sits (`panel.tsx:160-173`, rendered at `:236`). This is the surface where the hold bites:
  cards that a rule would have passed now ask. It shows one line, then **Resume these**, then a disclosure **What resumes (N)** that opens the
  same list inline. Nothing goes in an overflow menu. While the hold stands the line replaces `AutoApproveLine`, because auto-approval
  passes nothing until then.

```
Desktop 1280, panel docked (360-480px)        Phone 390, Assistant tab
+--------------------------------------+      +------------------------------+
| Assistant  · Idle         [hist][+][x]|      | Assistant · Idle     [+] [x] |
| ! Held since you turned the Assistant |      | ! Held since you turned the  |
|   off: ... until you resume them.     |      |   Assistant off: ...         |
|   [Resume these]  What resumes (3) v  |      | [ Resume these          ]44px|
|   - Always approve launches of ...    |      | What resumes (3) v           |
|   - Act without asking: ...           |      |------------------------------|
|     Still stopped: paused until ...   |      | (conversation)               |
|--------------------------------------|      | [composer]                   |
| (conversation)                        |      +------------------------------+
+--------------------------------------+
Settings → Assistant → On or off (both widths: the list stacks, button full width below 768)
  [x] Use the Assistant      On. ...
  ! Held since 2026-12-15 09:30: ... until you resume them.
    - <item wording>            - <item wording> / Still stopped: <inactive>
    [Resume these]
```

**Uses.** `status.resume` (new TS type `AssistantResume`, `AssistantResumeItem` in `assistant-types.ts`), `api.assistantResume(digest)` (new,
`call('assistant.resume', {digest})`), `ApiError.code` and `.data` (`api.ts:394-402`), `useStore((s) => s.assistantStatus?.resume)`,
`Callout`, `Button`, `RelativeTime`. The Settings page already shares `assistantStatus` (`routes/settings/assistant.tsx:35`).
**Server or protocol change: none.**

**States.**
- Loading (status not read yet): nothing is shown. The status read error already shows in the On or off section (`:190-195`).
- Resuming: the button reads **Resuming…** and is disabled. On success the status frame removes the block. A toast confirms (W1.5).
- Conflict: the list is replaced from `err.data`, and the server message is shown under it as `role="alert"`, unchanged. The button stays,
  bound to the new digest.
- Any other failure: the real error text is shown under the button, exactly as the server sent it (with the item 4 rule).
- Assistant off: the server sends no `resume`, so nothing is shown. If it is turned off in another tab mid-click, the server's off error is shown.
- `assistant-wake` off: the server never sends `resume`, so nothing is shown.
- A member without the right: the Assistant and connectors are refused server-side, and every person may resume their own hold, so there
  is no disabled state for people. Show the server refusal if one comes.
- Phone: buttons `coarse:h-11` and full width, the list collapsed by default in the panel, and the panel line wraps.
- Pause text: `inactive` may contain `paused until cfd grant resume` (`AssistantResumePaused`, which "a client names its own command in place of
  cfd"). The dashboard has no Pause control. Replace it with W1.6, as the CLI does at `cmd/aether/memberassistant_resume.go:79`.

**Wording to confirm (PROPOSED).**
- W1.1 panel and Settings line: "Held since you turned the Assistant off: your approval rules, grants and auto-approval ask on a card until you resume them."
- W1.2 Settings line with time: "Held since {time}: your approval rules, grants and auto-approval ask on a card until you resume them."
- W1.3 button **Resume these** (fixed by `wake/outcome.go:19`), busy **Resuming…**, disclosure **What resumes ({n})**.
- W1.4 item reason prefix: "Still stopped: {inactive}"
- W1.5 success toast: "Resumed: a Pause or a revoked grant still stops what it covers."
- W1.6 pause reason: "paused until you run cloudfield grant resume"
- Docs (`docs/assistant.md` "What waits when you turn it on again"): replace "The card does not name the hold ... Only you can resume, with the
  CLI" with: "Settings → Assistant and the Assistant panel show the hold, what it keeps, and **Resume these**." Keep the CLI block as the
  second way. Fix "Only you can resume, with the CLI" to "Only you can resume, in the dashboard or with the CLI."

## 2. A card's reason line

**What the member sees.** On a pending card, `level_note` shows as one muted `text-ui-sm` line in `RequestFooter`. It sits beside
`private_read` and `asked_by.line` (`web/src/components/assistant/cards.tsx:178-184`), placed after `private_read` and before `asked_by.line`,
the server's sentence as is with no label. When `private_read` is also set, both lines show (`private_read` keeps **Start fresh**). On phone the
line wraps above the actions. The approved/running footer (`:234-238`) does not show it.

```
| [glyph] Launch claude (acp) in api        expires in 4m |
| What starts ...                                          |
| Asked because this conversation has read text from      |
| outside your team.                                       |
| [Decline] [Approve]                                      |
```

**Uses.** New `level_note?: string` in `AssistantConfirmation` (`assistant-types.ts:29-63`). **Server change: none.** The second sentence
arrives when #2831 merges, and the card shows whatever string comes.

**States.** Loading and failure: none of its own, the card's are unchanged. Option off: the field is absent, so nothing shows. Phone: wraps.
A daily card (`daily`) shows the line too, above `DailyWarning`.

**Wording to confirm (PROPOSED).** The card has no new wording. Docs, in "Approve an action", after the paragraph on **Approve**/**Decline**:
- D2: "A card may carry one line on why it asked even where an approval rule, a grant or auto-approval would have passed it:
  `Asked because this conversation has read text from outside your team.` after the conversation read a pull request, an issue or another
  source outside your team, and `Asked because an earlier action failed and its error message came from outside your team.` after a failed
  call returned an error written outside your team."
  (Two sentences in one bullet; the approver may want one per line. See Q2 on whether to name the other three.)

## 3. A conversation that cannot be read

**What the member sees.** In place of the empty conversation, a `Callout tone="failed" role="alert"` shows the server's sentence and a
**New conversation** button inside the callout. The composer stays. The same callout shows when the older-history read or an item read fails with it.

```
Desktop 1280 (panel)                         Phone 390
| ! This conversation could not be read.  |  | ! This conversation could   |
|   Start a new conversation.             |  |   not be read. Start a new  |
|   [New conversation]                    |  |   conversation.             |
|                                         |  | [ New conversation     ]44px|
```

**Uses and missing pieces.**
- `acp-stream.ts:152-161`: stop, not retry, on a refused ack that the server marks as unreadable. `stop()` already raises
  `onState('refused', error)`, which reaches `streamError` (`store/sessions.ts:315`) and the existing refused callout (`panel.tsx:231-235`).
  Extend that callout to offer New conversation when the mark is present.
- Marking it. **This needs a server and protocol change.** The ack is `CodeInternal` like any other internal failure, and `ACPStreamResponse` has no `data`.
  Add `reason` to `ACPStreamResponse` and `data.reason` to `errUnreadableLog` (constant `ErrorReasonConversationUnreadable` beside
  `ErrorReasonAlreadyAnswered`, `internal/protocol/acp_rpc.go:17`). Copy it in `internal/webgate/assistant.go:46-51`. The history and item calls
  carry it in `ApiError.data.reason` already.
- Generic part: a refused ack's `error` is shown while reconnecting (kept through the retry), so the real error always reaches the panel.
- New conversation: `api.assistantReset()` then `restartAssistantConversation()` (`panel.tsx:332-334`, `store/assistant.ts:253-256`).
  The generation bump reconnects the stream (`panel.tsx:485`).
- History: `loadOlderAssistant` (`store/assistant-stream.ts:54-72`) sets `olderError`, shown in `transcript.tsx:172`. Item:
  `loadWholeItem` (`store/session-stream.ts:226-238`). Route both to the same callout when `data.reason` matches.
- Depends on PR #2832 being merged.

**States.** Loading: the existing "Connecting…". Reset failing: the real error under the button (for example PR #2832's
`The previous conversation could not be read, and New conversation did not finish. Try again.`), with the button enabled again. Busy: **Starting…**.
Option off: not applicable (with `assistant-sandbox` off the log can still be unreadable, and the same callout shows). Phone: full-width button.

**Wording to confirm (PROPOSED).** Button **New conversation** (the existing header label), busy **Starting…**. No new sentence.

## 4. No method-name label before a sentence written for a person

**Rule (pick).** In `refusal()` (`web/src/lib/api.ts:385`), do not prefix the label when the server's message is a sentence written for a
person: it starts with an uppercase letter and ends with `.`, `?` or `!`. Every other message keeps the label. The server's text is never
cut: only the client's own label is left off. Go errors start lowercase without a final stop, the repo's style and lint rule. A scan of
`Message:` literals on main finds the uppercase ones without a stop keep the label (`GitHub refused the merge`, `Internal error: ...`). Those with a stop are
person sentences (`Not run: the files changed after this card was made.`, `That rule no longer exists.`).
**Server change: none.** `errorSentence` is unchanged.

**States.** It affects every call's error text. A test pins both shapes. Toasts built as `${action} failed: ${message}` are unchanged.

**Wording to confirm.** None new.

## Tests

- vitest `web/src/lib/api.test.ts`: the label is left off for `This conversation could not be read. Start a new conversation.` and kept for
  `the assistant is off: ...` and `GitHub refused the merge`.
- vitest `web/src/components/assistant/action-cards.test.tsx`: `level_note` renders between `private_read` and `asked_by.line`, and not on a running card.
- vitest `web/src/components/assistant/assistant.test.tsx`: the panel held line, the disclosure, Resume success, conflict replacing the list
  with the server message, a generic failure shown as is, and no line without `resume`. Also the unreadable callout from a refused ack with
  the reason, New conversation calling reset, and a reset failure shown.
- vitest `web/src/routes/settings/assistant.test.tsx`: the Settings block, the W1.6 replacement, and the off state with no block.
- vitest `web/src/store/` (new case in an existing stream test, or `lib/acp-stream` test): a marked refused ack stops, and an unmarked one retries with its error kept.
- Go: `internal/webgate` copies `reason`, and `internal/assistant/replace_test.go` checks `data.reason` on the three reads.
- End-to-end: new `web/e2e/assistant-hold.spec.ts` (+ `.mobile`) turns the Assistant off and on with a rule saved, Resume these, and the block gone.
  I do not know whether the harness can start `--assistant-sandbox --assistant-wake`: the server refuses `assistant-wake` without the push service
  (`internal/server/server.go:840-844`). If not, prove it with the verify-cloudfield skill and keep it to vitest. The card line and the unreadable
  conversation are vitest only, because a planted unreadable log is a server fixture.
- Screenshots (dark, 1280 and 390): panel with the hold (closed and open list), Settings block, a card with `level_note`, the unreadable callout,
  the confirm dialog's reset error before and after (label gone).

## Size and cut

About 550-650 lines with tests: hold ~300, card ~40, unreadable ~150 (server ~40), label ~30, docs ~25. **Pick: one pull request**, built after
PR #2832 merges. Every item is a person-facing Assistant surface, so they share one design review and one picture set. Over 400 lines,
it takes a second round-1 reviewer. If #2832 has not merged when building starts, ship item 1 + item 2 first, then items 3 + 4.
Items 3 and 4 then form the step that ships on its own, not one PR per item.

## Open questions for the approver

- Q1 Where the hold shows. (a) Settings only, as the server sentence says. (b) Settings + the panel line. (c) Also on each held card, using the
  card's `held` field. **Pick (b):** the panel is where cards suddenly ask, and (c) repeats one fact on every card.
- Q2 Which reason lines the docs name. (a) The two in the brief. (b) All five, plus the variant for turns the Assistant starts itself. **Pick (b):** the card
  shows whatever the server sends, and docs that list two leave three unexplained.
- Q3 How the client knows the conversation is unreadable. (a) A `reason` on the ack and `data.reason` (protocol change). (b) Compare the exact
  sentence. **Pick (a):** a wording change would silently break (b).
- Q4 Does New conversation in the unreadable callout skip the "Start a new conversation?" confirm? (a) Skip it: nothing readable is lost, one tap.
  (b) Keep it. **Pick (a).**
- Q5 Label rule. (a) Sentence shape (uppercase start, final stop). (b) A server mark on each person sentence. (c) `errorSentence` at the
  affected call sites only. **Pick (a):** narrowest client-only rule; (c) also strips server source prefixes such as `assistant: `.
- Q6 W1.5: a toast on success, or nothing (the block disappearing is the result)? **Pick:** the toast, because it carries the one caveat the CLI also prints.
