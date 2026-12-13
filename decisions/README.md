# Focus · Decisions with pictures

**Varsh selected B, Focus.** Build one decision card in Cloudfield Assistant and Needs you. Preserve the board, sidebar and session list. Every decision must work from the board with the Assistant off.

[Build plan](plan.md) · [Wording awaiting approval](wording.md) · [Manifest](manifest.json) · [Example and six source pictures](example.json)

| Cloudfield Assistant | Needs you |
|---|---|
| [![Focus in Assistant on a phone](focus/assistant-phone.png)](focus/assistant-desktop.png) | [![Focus in Needs you on a phone](focus/live-phone.png)](focus/live-desktop.png) |

Select a phone image to see the desktop screen. The manifest uses repository-relative paths. The chart options A, B and C and their recommendation belong to the example question.

## One decision, two places to reach it

The Assistant surfaces the card when a question arrives. The person sees which workspace and session asked, what is running on which port and what the asking agent recommends. The same question appears in Needs you even with the Assistant off. A person can act from either place without reading the conversation. Conversational replies alone never select an option.

The pictures show B selected before confirmation. The example keeps the existing daily bars at 16:00 unless answered. The separate week-start question blocks work and requires a person. Each confirmation records one answer. **Review blocker** goes directly to the question holding up work.

- **Focus** gives the blocker the first position. A list beside one large picture becomes a row of choices above it on a phone. Switching keeps the same viewport and zoom where possible. Details are easier to see, but A and C need more switching.
- Keep option order stable. Compare pairs the chosen design's two sizes. Zoom keeps the label, revision, size switch and Fit visible. More captures get a caption and a position within that size. A missing size is named. Long lists and larger text scroll vertically with actions above the keyboard. No new tokens.

## Try the review path in pictures

Start in [Assistant](focus/assistant-phone.png) or [Needs you](focus/live-phone.png). **Open preview** goes to [the asking session's Browser](shared/browser-phone.png) on B. [Annotate the heading](shared/annotate-phone.png), press **Comment**, then [Send to agent](shared/send-phone.png). The return shows **Further changes** in [Assistant](shared/returned-phone.png) and [Needs you](focus/back-phone.png). The next decision is still open. Leaving before sending preserves the draft and returns to the card.

| View | Desktop | Phone |
|---|---|---|
| Three decisions | [Desktop](focus/group-desktop.png) | [Phone](focus/group-phone.png) |
| Needs you with a live preview | [Desktop](focus/live-desktop.png) | [Phone](focus/live-phone.png) |
| Assistant conversation | [Desktop](focus/assistant-desktop.png) | [Phone](focus/assistant-phone.png) |
| Desktop pictures | [Desktop](focus/open-desktop.png) | [Phone](focus/open-phone.png) |
| Phone pictures | [Desktop](focus/phone-desktop.png) | [Phone](focus/phone-phone.png) |
| Desktop and phone together | [Desktop](focus/compare-desktop.png) | [Phone](focus/compare-phone.png) |
| Zoom | [Desktop](focus/zoom-desktop.png) | [Phone](focus/zoom-phone.png) |
| Answer in words | [Desktop](focus/words-desktop.png) | [Phone](focus/words-phone.png) |
| Confirmed choice | [Desktop](focus/confirmed-desktop.png) | [Phone](focus/confirmed-phone.png) |
| Session Browser | [Desktop](shared/browser-desktop.png) | [Phone](shared/browser-phone.png) |
| Comment on the heading | [Desktop](shared/annotate-desktop.png) | [Phone](shared/annotate-phone.png) |
| Send to agent | [Desktop](shared/send-desktop.png) | [Phone](shared/send-phone.png) |
| Return to Needs you | [Desktop](focus/back-desktop.png) | [Phone](focus/back-phone.png) |
| Return to Assistant | [Desktop](shared/returned-desktop.png) | [Phone](shared/returned-phone.png) |
| Revision changed | [Desktop](focus/stale-desktop.png) | [Phone](focus/stale-phone.png) |
| Pictures expired | [Desktop](focus/expired-desktop.png) | [Phone](focus/expired-phone.png) |
| Preview stopped | [Desktop](focus/offline-desktop.png) | [Phone](focus/offline-phone.png) |

## Accessibility and evidence

Use Tab between controls, arrow keys within choice and viewport groups, and Enter or Space to activate. Selection alone sends nothing. Give every picture a caption and alt text. Announce the selected option, blocker, send status and receipt in words. Keep visible focus in the zoom dialog, support keyboard pan and zoom, and return focus on Escape or on leaving Browser. Keep the words path available without a pointer. Respect reduced motion with instant changes.

Chromium rendered the dashboard components in dark mode from a temporary copy of `f482d37fb`. The shell, board, tabs, controls, Assistant rows and composer, Browser annotation layer, note editor and feedback bar use dashboard code. Session data, revisions, Browser frames, conversation and delivery states are fixtures. These are stills. No agent, real account or live preview service was used.

Desktop is 1280 × 860. Phone is 390 × 844 CSS pixels at 2× with touch. The new decision controls measured at least 44 × 44 CSS pixels. Sampled foreground and background pairs in the decision UI exceeded the WCAG AA 4.5:1 text threshold. Keyboard, screen reader, software keyboard and real delivery checks remain for the build.
