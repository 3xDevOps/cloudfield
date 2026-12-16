# Proof pictures for #2810 at b144009fd

Dark mode, test data only (member `alice`, display `admin`; session
"Tidy the notes terminal"; ids are random ones the throwaway server made).
Made with the dashboard e2e harness (real server, real `cloudfield gui`
gateway, real Docker, fake agent `sleep 600`), run as root, because the
verify-cloudfield helper's `launch` cannot set a server option. `1280-*`
is 1280x800 (mouse); `390-*` is 390x844 (touch, mobile project).

## The PR's own capture specs at b144009fd

Desktop and phone specs passed both runs; the phone spec passed three
more (`--repeat-each=3`): 5 of 5. Logs in `transcripts/`.

## Notes on a capture, `assistant-actions` on (real, not planted)

| Picture | Shows |
| --- | --- |
| `*-01-captures-on-as-opened` | Captures as it opens on the packet, no scrolling. 1280: header row "terminal capture / Captured … · <id>" with Annotate at the bottom edge. 390: header row below the fold |
| `390-01b-captures-on-scrolled-to-header` | 390 scrolled to the header row; Annotate on the right, not wrapped |
| `*-02-dialog-open-fit-selected` | Notes dialog as opened, Fit selected |
| `*-02b-placed-pin-typed-at-once` | One tap (390) or click (1280) places Pin 1; its note holds the focus and the typed text lands with no second tap |
| `*-03-two-pins-and-notes` | Pins 1 and 2 with notes and the note for the session |
| `*-04-pin-focused-note-row-marked` | Pin 1's mark focused by Shift+Tab; its note row marked, nothing moves |
| `390-05a-zoomed-in`, `390-05b-zoomed-and-panned-no-pin` | Zoom in; a swipe pans and places no pin |
| `*-06-add-pin-new-note-in-view-focused` | After Add pin: the new pin's note row marked and in view (focused at 390, not at 1280) |
| `*-07-after-send-footer` | Footer: status on one line, Open session and Close on the next; fields read-only, no Done or Remove |
| `*-07b-after-send-pin-focused-no-row-marked`, `*-07c-…-pressed-…` | After the send, Pin 1's mark focused, then pressed: no note row marked |
| `*-08-message-in-chat` | The message in Chat: pins, note, "On capture …" last |
| `*-09-wide-capture-add-pin-twice-at-fit` | A 1696x448 capture at Fit, Add pin twice: pins apart |
| `*-10-send-after-session-killed` | Send after `run.kill`: the refusal shown as an error, draft kept |
| `*-notes-flow.txt`, `*-wide-and-killed.txt` | Measurements and the message as the session got it |

## `assistant-actions` off (real)

- `1280-11-option-off-list`, `*-11b-option-off-list-end`: plain list
  (Original source first), no header row, no Annotate.
- `*-11-option-off.txt`: the gateway's refusal of `run.capture.feedback`.

## D-03 answer card (PLANTED)

No Assistant ran: the cards come from `plantDaily` in
`web/e2e/daily-cards.ts`, with the server's method `question.answer`.

- `*-12-PLANTED-answer-card-waiting`: Session's pick, Session's reason.
- `*-13a-PLANTED-answer-card-replaced-facts`: "When it was made" over the
  facts. `*-13b-…-end`: "Can no longer run. Nothing was run: the session
  replaced this question; it is at version 2 now." with Dismiss and Ask
  again. 390 shots wait 2 s after the sheet opens.
- `*-answer-card.txt`: sheet, card and button edges against the viewport.

## Other files

- `transcripts/`: Playwright output of every run at b144009fd.
- `scratch-specs/`: the specs that made these pictures; not in the PR.
