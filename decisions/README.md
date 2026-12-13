# Decisions with pictures

**Pick Gallery.** The person can see A, B and C together, even on a phone. Focus gives small differences more room. Both keep the session, recommendation, fallback and action together.

| Gallery | Focus |
|---|---|
| [![Three choices in Needs you](gallery/live-phone.png)](gallery/live-desktop.png) | [![One large preview in Needs you](focus/live-phone.png)](focus/live-desktop.png) |
| [Assistant on a phone](gallery/assistant-phone.png) · [Desktop](gallery/assistant-desktop.png) | [Assistant on a phone](focus/assistant-phone.png) · [Desktop](focus/assistant-desktop.png) |

Select a phone image to see the desktop screen. The [manifest](manifest.json) uses repository-relative paths. The [example](example.json) contains the six original pictures and their descriptions. The chart choices A, B and C are separate from the choice between Gallery and Focus.

## One decision, two places to reach it

The Assistant surfaces the card when a question arrives. The person sees which workspace and session asked, what is running on which port and what the asking agent recommends. The same question appears in Needs you even with the Assistant off. A person can act from either place without reading the conversation. Conversational replies alone never select an option.

The pictures show B selected before confirmation. The example keeps the existing daily bars at 16:00 unless answered. The separate week-start question blocks work and requires a person. Each confirmation records one answer. **Review blocker** goes directly to the question holding up work.

- **Gallery** keeps the group in order with a shortcut to the blocker. Peer choices get equal space. Desktop pictures use rows on a phone, portrait pictures use columns. Tap the picture to zoom or its label to select. The trade-off is small text inside thumbnails.
- **Focus** gives the blocker the first position. A list beside one large picture becomes a row of choices above it on a phone. Switching keeps the same viewport and zoom where possible. Details are easier to see, but A and C need more switching.
- **Both** keep option order stable. Compare pairs the chosen design's two sizes. Zoom keeps the label, revision, size switch and Fit visible. More captures get a caption and a position within that size. A missing size is named. Long lists and larger text scroll vertically with actions above the keyboard. No new tokens.

## Try the review path in pictures

Start in [Assistant](gallery/assistant-phone.png) or [Needs you](gallery/live-phone.png). **Open preview** goes to [the asking session's Browser](shared/browser-phone.png) on B. [Annotate the heading](shared/annotate-phone.png), press **Comment**, then [Send to agent](shared/send-phone.png). The return shows **Further changes** in [Assistant](shared/returned-phone.png) and [Needs you](gallery/back-phone.png). The next decision is still open. Leaving before sending preserves the draft and returns to the card.

| View | Gallery | Focus |
|---|---|---|
| Three decisions | [Desktop](gallery/group-desktop.png) · [Phone](gallery/group-phone.png) | [Desktop](focus/group-desktop.png) · [Phone](focus/group-phone.png) |
| Needs you with a live preview | [Desktop](gallery/live-desktop.png) · [Phone](gallery/live-phone.png) | [Desktop](focus/live-desktop.png) · [Phone](focus/live-phone.png) |
| Assistant conversation | [Desktop](gallery/assistant-desktop.png) · [Phone](gallery/assistant-phone.png) | [Desktop](focus/assistant-desktop.png) · [Phone](focus/assistant-phone.png) |
| Desktop pictures | [Desktop](gallery/open-desktop.png) · [Phone](gallery/open-phone.png) | [Desktop](focus/open-desktop.png) · [Phone](focus/open-phone.png) |
| Phone pictures | [Desktop](gallery/phone-desktop.png) · [Phone](gallery/phone-phone.png) | [Desktop](focus/phone-desktop.png) · [Phone](focus/phone-phone.png) |
| Desktop and phone together | [Desktop](gallery/compare-desktop.png) · [Phone](gallery/compare-phone.png) | [Desktop](focus/compare-desktop.png) · [Phone](focus/compare-phone.png) |
| Zoom | [Desktop](gallery/zoom-desktop.png) · [Phone](gallery/zoom-phone.png) | [Desktop](focus/zoom-desktop.png) · [Phone](focus/zoom-phone.png) |
| Answer in words | [Desktop](gallery/words-desktop.png) · [Phone](gallery/words-phone.png) | [Desktop](focus/words-desktop.png) · [Phone](focus/words-phone.png) |
| Confirmed choice | [Desktop](gallery/confirmed-desktop.png) · [Phone](gallery/confirmed-phone.png) | [Desktop](focus/confirmed-desktop.png) · [Phone](focus/confirmed-phone.png) |
| Session Browser | [Desktop](shared/browser-desktop.png) · [Phone](shared/browser-phone.png) | [Desktop](shared/browser-desktop.png) · [Phone](shared/browser-phone.png) |
| Comment on the heading | [Desktop](shared/annotate-desktop.png) · [Phone](shared/annotate-phone.png) | [Desktop](shared/annotate-desktop.png) · [Phone](shared/annotate-phone.png) |
| Send to agent | [Desktop](shared/send-desktop.png) · [Phone](shared/send-phone.png) | [Desktop](shared/send-desktop.png) · [Phone](shared/send-phone.png) |
| Return to Needs you | [Desktop](gallery/back-desktop.png) · [Phone](gallery/back-phone.png) | [Desktop](focus/back-desktop.png) · [Phone](focus/back-phone.png) |
| Return to Assistant | [Desktop](shared/returned-desktop.png) · [Phone](shared/returned-phone.png) | [Desktop](shared/returned-desktop.png) · [Phone](shared/returned-phone.png) |
| Revision changed | [Desktop](gallery/stale-desktop.png) · [Phone](gallery/stale-phone.png) | [Desktop](focus/stale-desktop.png) · [Phone](focus/stale-phone.png) |
| Pictures expired | [Desktop](gallery/expired-desktop.png) · [Phone](gallery/expired-phone.png) | [Desktop](focus/expired-desktop.png) · [Phone](focus/expired-phone.png) |
| Preview stopped | [Desktop](gallery/offline-desktop.png) · [Phone](gallery/offline-phone.png) | [Desktop](focus/offline-desktop.png) · [Phone](focus/offline-phone.png) |

## Accessibility and evidence

Use Tab between controls, arrow keys within choice and viewport groups, and Enter or Space to activate. Selection alone sends nothing. Give every picture a caption and alt text. Announce the selected option, blocker, send status and receipt in words. Keep visible focus in the zoom dialog, support keyboard pan and zoom, and return focus on Escape or on leaving Browser. Keep the words path available without a pointer. Respect reduced motion with instant changes.

Chromium rendered the dashboard components in dark mode from a temporary copy of `f482d37fb`. The shell, board, tabs, controls, Assistant rows and composer, Browser annotation layer, note editor and feedback bar use dashboard code. Session data, revisions, Browser frames, conversation and delivery states are fixtures. These are stills. No agent, real account or live preview service was used.

Desktop is 1280 × 860. Phone is 390 × 844 CSS pixels at 2× with touch. The new decision controls measured at least 44 × 44 CSS pixels. Sampled foreground and background pairs in the decision UI exceeded the WCAG AA 4.5:1 text threshold. Keyboard, screen reader, software keyboard and real delivery checks remain for the build.

[Build plan](plan.md) · [Wording for approval](wording.md)
