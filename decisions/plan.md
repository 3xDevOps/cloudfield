# Focus build handoff

Varsh selected **B, Focus**. [Screens](README.md) · [Manifest](manifest.json) · [Wording awaiting approval](wording.md)

## Hard requirements

1. **Cloudfield Assistant is a first-class home.** When enabled, show Focus in the conversation as the question arrives. Include workspace, session, blocker, running preview, pictures, recommendation and deadline. Let the person review, compare, answer and see the receipt there without opening Needs you or reading earlier chat. A confirmation in the Assistant uses the signed-in person’s dashboard authority. This feature adds no automated answers and leaves grants unchanged.
2. **Keep the existing board intact and fully usable without Assistant.** From Home → Needs you → Answer or the Needs you bell, every eligible question must offer the same review, reply, Browser, recovery and receipt paths. Require no Assistant setup, conversation or model call. Keep the sidebar, phone session list, Board, Map, Lanes, Working, Finished and review groups, counts, filters, order, folding, shortcuts and ordinary actions unchanged.

Both surfaces use one question ID and version. Answering in either updates both. Keep the blocker first **inside its group**. A direct link opens the requested question even when a different one blocks work. Show a list beside one large viewer, with the choices above it on phones. **Compare** pairs desktop and phone for that option. Option order stays fixed. Selecting, switching sizes, zooming and opening Browser never send an answer.

## Board impact by pull request

| PR | Existing board files to edit | Behavior and boundary |
|---|---|---|
| 1 · Questions and proof | None | Extend the server payload for each question. Preserve the existing attention items, reasons, ordering and question events. No new session state or group row on the board. |
| 2 · Focus in both homes | `web/src/routes/board/board.test.tsx` only | Test that **Answer** still opens the right question with Assistant off. Keep the production card and route unchanged. Render the group and controls at the destination. |
| 3 · Live review | None | Open Browser from Focus. Return to the original question, show the receipt and refresh through the existing question event. Other decisions stay open. No board polling or new badges. |

**Reuse without editing** (paths under `web/src/`)

- `routes/board/index.tsx`, `selectors.ts` and `run-card.tsx` in that directory keep their columns, grouping and card actions. `lib/needs-you.ts` gives a session ask the **Answer** action. `routes/board/card-action.tsx` already routes it to `needs-you` with the question ID.
- `routes/needs-you/attention.ts` keeps the oldest ask per session in `askItems` for that shortcut. Read the **full** attention list for Focus. A second question, a child session or a higher-priority permission must never hide a decision from Needs you.
- `store/selectors.ts`, `components/shell/sidebar-runs.tsx`, `components/shell/needs-you-button.tsx`, `components/shell/phone-tab-bar.tsx` and `routes/sessions.tsx` keep their current counts and navigation.

## Three pull requests

### 1. Questions and proof

Extend [question options](../internal/protocol/question.go), storage, attention, history and [reply mail](../internal/coord/questions.go). Group by asking session and explicit group ID. Keep a separate question ID and confirmation for each decision. Each picture carries the retained packet and artifact IDs, digest, capture revision, viewport, caption and alt text. Record the checkout at capture time. [Retention](../docs/coordination.md#development-terminals-browser-and-captures) can happen later. Treat dirty or unknown revisions as unverified.

Validate session, access, expiry and revision at ask, read and answer. Bind the answer to the version shown. A retry must never reuse a question with different proof. Return the chosen option and exact picture references to the asker. For words, preserve the text and immutable mapping for all options without inferring a winner. Use a versioned reference to stay within the 4 KiB mail limit. Preserve the existing reply path in the same transaction as the answer. Keep needs-input prompt delivery, late answers, parent routing, limits and defaults. A default never records personal approval.

Extend `cloudfield-internal ask --owner`, `report --questions-file` and session MCP `aether_ask` with structured input. Add a scoped external connector ask operation for an authorized session. Keep `cfd answer` and connector answers version-aware. Identify the real asker and enforce the workspace switch, controller and person-only rules on the server. Only a person in the app or CLI can answer `in_person`.

### 2. Focus in both homes

Use `web/src/routes/needs-you/index.tsx`, `ask-card.tsx` and `history.tsx` alongside `web/src/components/assistant/panel.tsx` and `transcript.tsx`. Share Focus, version checks and the dashboard answer path. Leave plain questions and Assistant approval cards alone. New picture questions must remain reviewable without enabling Assistant, even if its conversation is unavailable. Add dashboard asking from the session's retained captures. Preserve fallback and deadline separately from the recommendation. Allow a mixed response in words. **Request fresh proof** sends one correlated request and leaves the decision open. Retain earlier versions in history. A replacement requires fresh selection. Preserve drafts and never confirm stale proof.

### 3. Live review

Bind the preview to the session, option, revision, local port and path. Check availability and reuse [Browser navigation](../web/src/routes/browser/open.ts) and control rules. Never forward the port automatically. A stopped preview offers fresh proof. Keep a return link to the exact card and restore focus. If Assistant was turned off during review, return to Needs you.

[Annotate](../web/src/routes/browser/annotate.tsx) already pins element notes. [Send to agent](../web/src/routes/browser/feedback-bar.tsx) currently posts chat feedback. Scope decision notes separately from existing drafts. Show the consequence before sending. Bind the message ID and reviewed version to one **Further changes** answer, never an option approval. Check authority, question state and revision at send. Use one durable operation and reconcile retries by ID. A queued, refused or uncertain send must not claim success or close the question. On accepted delivery record one answer and one receipt without a duplicate post or wake. Preserve unsent notes and actual errors. Ordinary Browser feedback stays unchanged.

## Release checks

- **High risk** covers stored data, access to proof, asking and answering authority, and delivery. Require a fresh Fable or Opus security pass on those changes. Test conflicting answers, timeouts, cross-session references, retries and person-only questions through every path.
- Each PR carries focused tests and guide updates. On a private instance with test accounts, answer a real two-option question from the phone and verify the version received. Start from the board with Assistant never opened, then repeat inside Assistant. Check multiple decisions, blockers, Compare, words, annotations, return, expiry and stopped previews. Verify unchanged board behavior and counts with other sessions active.
- Check keyboard and screen reader use, focus return, reduced motion, 44 px touch targets and WCAG AA contrast. Use existing tokens. Submit desktop and phone dark-mode pictures and the complete [wording list](wording.md) to Varsh for approval before any merge.
