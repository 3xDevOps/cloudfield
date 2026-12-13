# Focus wording for Varsh’s approval

**Pending approval.** This list covers the shared decision card, Assistant, dashboard asking, Browser and receipts. Submit any additions or changes with the final screenshots before merge. Braces are live values. The asker supplies questions, option labels, reasons, captions and image descriptions. The person supplies answers and comments. Show server errors verbatim beside the failed action.

## Arrival and group

| Use | Proposed wording |
|---|---|
| Assistant arrival | “{count} decisions on {work}. {blocking} block work.” |
| Assistant after an answer | “{count} decisions left. {blocking} block work.” |
| Singular and no blockers | “One decision on {work}.” · “One decision left.” · “One blocks work.” · “None block work.” |
| Rendered examples | “Three decisions on weekly insights. One blocks work.” · “Two decisions left. One blocks work.” |
| Identity | “{session}” · “{workspace}” · “Asked by {asker}” |
| Group | “{count} decisions” · “{answered} of {total} answered” · “{position} of {total}” · “{count} options · {pictures} pictures” |
| Priority | “Blocks work” · “{count} blocking” · “Review blocker” · “Only you can answer” |
| Navigation | “Back to {session}” · “Open session” · “Review decision” · “Next decision” · “View past questions” |
| Accessible group names | “Decisions for {session}” · “Review {question}” · “Back to decisions for {session}” |
| Recommendation | “Agent picks {option}” · “Agent’s pick” · “{reason}” |
| Fallback | “Default at {time} · {option}” · “Default at {time} · {fallback}” · “No deadline” |
| Loading and empty | “Loading decisions…” · “No decisions left.” · “This decision is no longer waiting for an answer.” |
| Read failed | “Could not load this decision” · “Retry” |

Keep **Answer**, **Waiting**, **Past questions**, **Nothing needs you** and **No past questions yet** as written today. Omit absent recommendations, previews and defaults. Use singular forms for one decision, option, picture, annotation or minute. Show the supplied default action, for example “Keep A (daily bars)”. Keep existing controller, deadline, withdrawal, ended-session and late-answer messages.

## Picture viewer and Compare

| Use | Proposed wording |
|---|---|
| Choice and caption | “{option} · {label}” · “{caption}” · “{revision}” |
| Controls | “Desktop” · “Phone” · “Compare” · “Previous picture” · “Next picture” |
| Picture metadata | “{viewport} · {width} × {height}” · “{position} of {total}” · “Revision {revision}” |
| Zoom | “Zoom {label}” · “Zoom in” · “Zoom out” · “{percent}%” · “Fit” · “Close” |
| Accessible names | “Options for {question}” · “Picture size” · “Compare desktop and phone” · “{option}, {label}, {viewport}, picture {position} of {total}” |
| Announcements | “Selected {option}, {label}.” · “Showing {viewport}, picture {position} of {total}.” · “Use the arrow keys to pan.” |
| Loading and failure | “Loading picture…” · “Could not load this picture” · “Retry” |
| Missing picture | “No picture for this option.” · “No desktop picture.” · “No phone picture.” · “Compare needs both a desktop and a phone picture.” |
| Missing access | “You can’t view this picture.” |
| Version unavailable | “Revision unknown” · “The session couldn’t verify which code produced this picture.” |
| Changed | “Pictures out of date” · “The code moved from {before} to {after}. Ask for new pictures before choosing.” |
| Expired | “Expired” · “Pictures expired” · “The session no longer has these pictures.” · “This picture has expired.” |
| Read-only | “You can no longer answer this decision.” · “This session has ended. Fresh proof is unavailable.” |
| Refresh | “Request fresh proof” · “Requesting fresh proof…” · “Fresh proof requested. This decision is still open.” · “Could not request fresh proof” · “Retry” |
| Replaced | “New pictures are ready. Review them before confirming.” · “View new pictures” |

Read each supplied image description with its caption. Keep text-only option labels usable. Show an unavailable size only when that size is requested. Never label a failed read as an expired capture.

## Answer and history

| Use | Proposed wording |
|---|---|
| Selection | “Choose an option or answer in words.” · “Confirm {option}” · “Confirm {option} · {label}” |
| Written answer | “Answer in words” · “Answer to {session}” · “Your answer…” · “Cancel” · “Send answer” |
| Empty answer | “Enter an answer before sending.” |
| In progress | “Sending…” · “Checking whether your answer was sent…” |
| Failure | “Could not send your answer” · “Retry” |
| Concurrent change | “This decision was answered elsewhere.” · “View answer” · “This decision changed. Review it again.” |
| Other destinations | “Answer sent to the parent session” · “Follow-up session started” |
| Receipt | “Answer sent to the session” · “Confirmed {option} · {label}” · “Answered in words” · “Desktop and phone · {revision}” · “{viewport} · {revision}” |
| Completion | “All decisions answered.” · “Back to Needs you” · “Back to Assistant” |

Show the person's exact words for a written answer. Use the existing **Send a different answer**, **Follow up in words**, **Launch a follow-up**, **Dismiss** and history attribution where applicable. Use the actual recipient for a parent or follow-up. Never describe a default as a confirmation.

## Live preview and Browser notes

| Use | Proposed wording |
|---|---|
| Preview link | “{option} live” · “{host}:{port}{path}” · “Open preview” |
| Accessible link | “Open {option} in the Browser for {session}” |
| Opening | “Checking preview…” · “Opening preview…” |
| Stopped | “Preview stopped” · “Nothing is listening on port {port} in this session.” · “Request fresh proof” |
| Unreachable or unavailable | “Could not open preview” · “Browser unavailable” · “Retry” · “Request fresh proof” |
| Browser context | “Decision” · “Back to {question}” · “{option} · {label}” · “{question} · {revision}” |
| Annotation | “Annotate” · “Annotating” · “Select an element to leave a note.” |
| No inspection support | “Annotations unavailable” · “Answer in words” |
| Before sending | “Sending notes requests changes to {option}.” · “{count} annotations” |
| Unlinked notes | “These notes belong to another page. Return to the preview to request changes.” · “Return to preview” |
| Queued | “Notes queued. This decision is still open.” |
| Uncertain | “Checking whether your notes were sent. This decision is still open.” · “Check delivery” |
| Failed or declined | “Notes weren’t sent. This decision is still open.” · “Retry” |
| Context changed | “The preview changed. Review your notes before sending.” · “This decision closed before you sent your notes.” · “Back to decision” |
| Receipt | “Notes sent · {count} annotations” · “Further changes · {option}, {label}” · “Notes sent · Further changes” · “{count} annotations · {host}:{port}{path}” |

Reuse the Browser’s **Comment**, **Cancel**, **Edit note**, **Delete note**, **Discard**, **Send to agent** and **Take over** controls and their existing prompts. Keep the real Browser error visible. “Notes sent” requires confirmed delivery. Return to the originating card, with Needs you available even if Assistant was switched off.

## Asking from the dashboard

| Use | Proposed wording |
|---|---|
| Entry and group | “Ask for a decision” · “Session” · “Decision group” · “New group” · “Group name” · “Add decision” · “Remove decision” |
| Question | “Question” · “What do you need decided?” · “Options” · “Option {option}” · “Label” · “Add option” · “Remove option” |
| Evidence | “Add picture” · “Retained screenshots” · “Loading screenshots…” · “Choose screenshot” · “Remove picture” · “Caption” · “Screen reader description” · “Viewport” · “Desktop” · “Phone” · “Revision” |
| Empty or failed | “No retained screenshots in this session.” · “Open Captures” · “Could not load screenshots” · “Retry” |
| Recommendation | “Recommended option” · “No recommendation” · “Reason” · “Why this option?” |
| Timing and authority | “Default option” · “Deadline” · “Minutes” · “Urgency” · “Blocking” · “Soon” · “For information” · “Only a person can answer” |
| Preview | “Link a running preview” · “Preview option” · “Port” · “Path” · “No listening ports found.” · “Remove preview” |
| Validation | “Enter a question.” · “Enter an option label.” · “Choose a retained screenshot.” · “Add a caption and screen reader description.” · “Choose a viewport.” · “Choose a default option.” · “Enter a deadline from 5 to 1,440 minutes.” · “Choose a port in this session.” · “Enter a path starting with /.” |
| Group result | “{sent} of {total} decisions requested.” · “Could not ask decision {position}” |
| Submit | “Cancel” · “Ask” · “Asking…” · “Decision requested.” · “Could not ask for a decision” · “Retry” |

Keep the current question and option limits. Show actual server validation errors for refusals and any partial group submission. Command help and connector descriptions must accompany the final input schema for approval.
