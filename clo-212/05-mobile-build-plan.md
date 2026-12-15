# CLO-212 · Mobile build plan: direction B on the phone

Status: a plan, written against plan v2 section J (`clo-212/plan-v2.md` on
branch `reports/clo-212-plan-v2`, below "plan v2"). Nothing here is built.
Where this plan and plan v2 differ, plan v2 stands, and the difference is an
open question in [section 7](#7-open-questions-for-the-owner). Facts about the
code are from `main` at `f7ec37897`. The design is
[04-mobile-design.html](04-mobile-design.html): direction B, "Thread with a
Now bar", plus direction A's "While you were away" card. Every label below is
placeholder copy until the owner approves it (question Q1).

**Words used here.**
- *Cloudfield*: the self-hosted server, its CLI and its web dashboard. A *session* is one coding agent's run; a *workspace* holds a team's repositories and sessions.
- *Assistant*: one per member, a coding agent Cloudfield runs in its own sandbox with Cloudfield's tools. It is optional.
- *Needs you*: the page of what waits for a person. On a phone today it is the home (`web/src/components/shell/phone-tab-bar.tsx:59`).
- *Card*: the confirmation the app shows before the Assistant runs a call that changes something.
- *Decision*: a question to a person, from a session or (after release M) from the Assistant, drawn by coded components.
- *Handled for you*: the list of what the Assistant did or prepared without the person (release W, part W-14).
- *Shell*: a native app around the dashboard. `desktop/` and `android/` are the two today.
- *Release*: one overhaul pull request (R1, W, M, C1, …) from plan v2 H.2; a *part* such as `W-05` is a reviewed run of commits inside it.
- *Now bar*: direction B's strip above the composer with four counts and the most urgent item; tapping or pulling it opens the *Now sheet*.

## 1. Goal and scope

**Goal:** a person on a phone uses the Assistant conversation as home, sees
what needs them and what is running in the Now bar, and answers decisions
there, with everything still usable when the Assistant is off.

Out of scope:
- An iOS app (section 5). An iPhone gets the same screens through the
  home-screen web app that exists today.
- A store listing for either platform.
- Screens whose content only later releases produce (C2, D, X, T). The app
  needs nothing from them (plan v2 J); their rows appear when those releases
  switch on.
- The setup screen and the level control on the phone: release C1 builds them
  for desktop and phone (C-12, C-13). This track does not build a second one.
- Answering a decision from a notification or the lock screen (plan v2 F.4
  and L, "Left out").
- A queue for messages typed while offline, unless the owner adds it (Q8).

## 2. What exists today that the build reuses

| What | Where |
| --- | --- |
| Phone layout below 768 px; one breakpoint | `web/src/lib/breakpoints.ts:3-9` |
| Phone navigation: five bottom tabs, Needs you as home | `web/src/components/shell/phone-tab-bar.tsx` |
| Needs you rows, in the server's order | `web/src/lib/needs-you.ts`; `internal/push/need.go` mirrors its order |
| Needs you page, focus view, ask cards, history | `web/src/routes/needs-you/` |
| Assistant panel, transcript, composer, cards, decisions slot | `web/src/components/assistant/` (`panel.tsx`, `transcript.tsx`, `composer.tsx`, `cards.tsx`) |
| Dictation: the page records, the server transcribes | `web/src/components/dictation/`; `docs/dictation.md` |
| What the server offers, read by the dashboard | `web/src/lib/capability.ts`, `web/src/store/hooks.ts` (`useCapability`) |
| Offline page before load | `web/src/offline.test.tsx`; "There is no offline mode" (`docs/networking.md`, home-screen section) |
| Push: Web Push, and in the Android app a push distributor app on the phone | `web/src/lib/push.ts`, `web/src/lib/android-push.ts`; `docs/networking.md#notifications` and `#in-the-android-app` |
| Notification levels and quiet hours | `docs/watches.md#notification-levels` |
| Link that opens a question without the Assistant | `QuestionLink` in `internal/push/need.go:179` (`/?page=needs-you&id=<id>`) |
| Android shell: one web view, two connection modes, push bridge, deep links, microphone grant | `android/app/src/main/kotlin/io/aether/android/` (`MainActivity.kt`, `Prefs.kt`, `Gateway.kt`, `PushBridge.kt`, `Notifications.kt`, `AudioCapture.kt`, `SetupActivity.kt`) |
| Android connect and trust screen (Edge mode) | `SetupActivity.kt`, `GateCheck.kt` |
| Home-screen web app for phones, iPhone included | `web/src/app/manifest.ts`; `docs/networking.md` (home-screen section) |
| Server options with a default, set by `cfd-server config set <key> <value>` | `docs/install.md#server-options`; `assistant-access` is the pattern of a default-off switch |
| Phone end-to-end specs to extend | `web/e2e/phone-shell.mobile.spec.ts`, `assistant-journeys.mobile.spec.ts`, `android-push.mobile.spec.ts`, `dictation.mobile.spec.ts`, `reconnect.mobile.spec.ts` |
| Dark pictures at desktop and phone width | the scratch Playwright config in `engineering/testing.md#pictures-for-a-pull-request` |
| Real-app proof on a private instance | `.agents/skills/verify-cloudfield` |

Two facts set how the work ships:
- In **Edge mode** the Android app runs the Cloudfield CLI it carries
  (`Gateway.kt:204-206`), and that CLI serves its own copy of the dashboard.
  The desktop app carries one too. So a phone in Edge mode gets new screens
  only with a new app build; a phone on the server's own dashboard (the
  Android app's other mode, a browser, the home-screen web app) gets them with
  the server.
- Merged work reaches people in the hourly nightly. Every screen in this plan
  therefore sits behind a default-off switch until the last pull request turns
  it on after its proof.

## 3. The pull requests

Four pull requests, plus one only if the owner asks for it (Q8). Each is a
`feat(dashboard)` change except the switch-on.

### PR 1 · The Now bar home, behind a switch

**Goal:** with the switch on, a phone opens on the Assistant conversation with
the Now bar, built from records the server sends today.

**A person can:** see on every home screen four counts (placeholder labels
Needs you, Working, Failed, Finished) and the line of the first Needs you row;
tap or pull the bar to open the Now sheet with a Needs you segment and a
Sessions segment, both usable with the Assistant off; with the Assistant off
or not set up, see the same Now content as a page, with one line saying how to
turn it on.

**Touches:** a new phone home component and Now bar files under
`web/src/components/shell/`; `phone-tab-bar.tsx` (the bar hides when the Now
home is on); reuse of `web/src/routes/needs-you/` and the sessions list as
sheet segments; the server option and its row in `docs/install.md`; the phone
section of `docs/assistant.md` and `docs/networking.md`.

**Depends on:** nothing in the overhaul for its data. It must not edit
`web/src/components/assistant/panel.tsx` before the onboarding changes and
seam S5 merge (plan v2 H.4); it hosts the panel as it is. Whether section J
lets this start before W is Q2.

**Proof:** `cd web && bun run typecheck && bun run test`; a new phone spec
beside `phone-shell.mobile.spec.ts` (switch off: today's tabs; switch on: the
Now bar, the sheet by tap and by pull, the Assistant-off page);
`assistant-journeys.mobile.spec.ts` unchanged; pictures in dark mode at 360
and 430 widths; one design review; a real-app proof with the switch on.

**Switch:** introduces it, off by default (name and kind in Q3).

### PR 2 · While you were away, Handled for you, and the thread

**Goal:** the phone home shows what happened since the person last looked
and keeps the thread short.

**A person can:** on return, read a "While you were away" card in the thread
with up to three outcomes and decisions, the rest one tap away; open the
Handled for you segment of the Now sheet; scroll earlier conversations behind
their dividers; see answered cards collapse to one-line receipts naming who
answered; see a decision answered after its default labelled late, with the
default shown as applied and the late answer sent to the session as a message
(today's late answer, `docs/coordination.md`); open a push and land on its
item inside the Now home.

**Touches:** new thread and sheet files under `web/src/components/shell/` or
a new phone folder; the scroll rule that brings a newly arrived tall card to
its own top, not the bottom; reuse of W-14's Handled for you component and
W-07's Assistant-off home.

**Depends on:** release W: W-03 (who answered), W-05 (history across
dividers), W-06 (conversation items), W-07 (home with the Assistant off), W-08
(push opens the item), W-14 (Handled for you, as a read). Per J, it starts
against W's integration branch once those parts pass their second review
round, rebases at W's merge and ships nothing before W merges.

**Proof:** component tests; phone specs for the card, the receipts, the late
label and push landing (extend `android-push.mobile.spec.ts` for the landing);
pictures at 360 and 430; design review; real-app proof with a scripted session
whose question takes its default before the person answers.

**Switch:** behind PR 1's switch.

### PR 3 · Decisions in the phone thread

**Goal:** a person answers every decision from the phone's thread or its
decision page, with the Assistant on or off.

**A person can:** see a decision arrive in the thread and as the Now bar's
line; open the decision page from the card or a push, with the session,
workspace and server named in its bar; see the Assistant's pick line where
release M shows it and not where W-13 hides it; open a decision that was
answered elsewhere and see who answered, when and on which device, with
nothing to send and buttons waiting while it reconnects; read the person's
rules and remembered entries (placeholder label "What you've told me") with a
link to Settings → Rules and Settings → Memory.

**Touches:** the phone client's `kinds` declaration (M-11) so that an older
copy of the dashboard gets the update row (plan v2 F.4); placement of M's
decision components (`present` kinds `recommend`, `decide`, `order`, `open`,
`rule`) in the Now home; the already-answered state.

**Depends on:** release M: M-11 (`screen` item and `kinds`), M-12 (decisions
without a session, option actions, who answered and on which device; M-12
also covers the Android shell's answer path), M-07 and M-02 (rules and memory
as reads). Starts against M's branch once those parts pass round two; ships
after M merges.

**Proof:** component tests; phone specs: three decisions answered on the
phone, one with the Assistant off, each running its shown action (M's own
proof, at phone width in the Now home); an already-answered decision opened
from a push; an older client that declares fewer kinds gets the update row.
If any file under `android/` changes, `make android`. Pictures at 360 and 430;
design review; real-app proof.

**Switch:** behind PR 1's switch.

### PR 4 · Switch on

**Goal:** turn the Now home on by default.

**A person can:** open the phone dashboard on the Now home without setting
anything.

**Touches:** the switch's default (one line) and the guides that name it.

**Depends on:** PR 3 merged, release M merged, and whatever Q4 decides about
C1. The proof runs first on a private instance: two members, scripted
sessions, the server's own dashboard and an Edge-mode Android build of the
same commit; switch on; a decision answered on the phone with the Assistant on
and one with it off; While you were away after an hour away; Assistant off
shows the same Now content; switch off returns today's tabs with nothing lost.

**Switch:** the option stays as the off switch.

### PR 5 (only if the owner asks) · Messages kept while offline

**Goal:** a message typed with the server unreachable stays on the phone,
marked as not sent, and sends on reconnect or is cancelled.

**Depends on:** nothing in the overhaul; the dashboard holds no unsent
messages today (the design page says this queue is new work). Proven with
`reconnect.mobile.spec.ts` extended. Behind PR 1's switch.

### Size

Four pull requests (five with PR 5). No line counts are given: plan v2 prices
the overhaul releases, not this track, and the component work for decisions,
Handled for you and the Assistant-off home is inside W and M.

## 4. What can start early, and what waits

| Work | Can start | Waits for |
| --- | --- | --- |
| PR 1 Now bar home over today's records | Now, if Q2 allows | Onboarding changes and S5 only if it must edit `panel.tsx` |
| Owner answers to Q1 (labels) and Q5 (first run) | Now | nothing |
| Checking dictation in the Android web view in Edge mode (open in the design page) | Now, on a device; no repository check runs it | a device |
| PR 2 | W-03, W-05, W-06, W-07, W-08, W-14 past round two | W merged to ship |
| PR 3 | M-11, M-12, M-02, M-07 past round two | M merged to ship; M-12 waits for CLO-177 (plan v2 H.7) |
| PR 4 | after PR 3 | M merged; Q4 on C1; the proof |
| Setup and level on the phone | not this track | C1 (C-12, C-13) |
| Handled rows from carry, teammate lines, connection cards, merge settings on launch cards | not this track | C1, C2, T, X switched on |

The overhaul's order is R1 (merged as #2741, its switch-on #2783 a draft),
then the seams refactor, then W, M, C1, C2 in series (plan v2 H.5). This track
follows W and M and never edits their files ahead of them.

## 5. iOS

- The repository has no iOS shell: no Swift or Xcode project, no `ios/`
  directory on `main`.
- An iPhone today uses the dashboard added to the home screen, with Web Push on
  iOS 16.4 or later, no notification actions, a badge only while open, no
  offline mode and no Edge mode (`docs/networking.md`, home-screen section).
  Direction B ships to it the same day as to any browser, because the screens
  are in the dashboard.
- The approved 2026-11-03 mobile plan says: build a native iOS shell only if
  real use shows that web push is not enough
  (`engineering/plans/2026-11-03-mobile.md`, recommendation 5).
- Plan v2 section J says nothing about iOS. Its F.4 and L name "the Android
  app" only.
- The dashboard end-to-end suite has no WebKit browser, so iOS is not covered
  by any repository test (`engineering/testing.md`, dashboard suite).
- The design page recommends a thin iOS shell and lists what is unknown: who
  runs the push provider the iOS system requires, whether an iOS app can run
  the Edge gateway, whether a system web view inside an app gets Web Push, how
  an app connects to a server with no dashboard port, and how a store reviewer
  gets in. None is answered in the repository or plan v2. This plan builds no
  iOS shell and proposes no store path (Q7).

## 6. Notifications on the phone

What plan v2 and the code give:
- Today the server pushes when a session starts needing its owner, by the
  Needs you rule, with the wording table in `docs/networking.md#notifications`.
  Browsers use Web Push; the Android app registers a push distributor app's
  address with the same sender. The server posts only to public addresses.
- Notification levels (`blockers`, `batched` the default, `all`) and quiet
  hours are in Settings → Notifications (`docs/watches.md`).
- An Assistant card's push offers **Review…** and **Decline**; on Android,
  **Decline** asks for an unlock (`Notifications.kt:115-132`).
- W-08: a push opens the item it is about. W-04: going over a budget sends one
  push. C-07: a push for something the Assistant may answer is held back, never
  past half the question's remaining time.
- F.4: a push opens the decision; no answer from the lock screen; content stays
  private there. Every screen has the Assistant-free link
  `/?page=needs-you&id=<id>`.

What this track adds: nothing on the server. PR 2 lands a push on its item in
the Now home; PR 3 opens decisions from a push.

Not known:
- Whether "Interrupt me for · decisions and failures" (design first run,
  question 3) maps onto today's notification levels or needs a new setting (Q5).
- The design's "Notifications unavailable" screen as question 4 of a first run:
  the error text exists today in the Android app; the first-run step does not
  exist in plan v2 G (Q5).
- iOS push beyond the home-screen web app (section 5).

## 7. Open questions for the owner

Each has a recommended default, the option cheapest to undo.

| # | Question | Options | Default |
| --- | --- | --- | --- |
| Q1 | Labels. Not approved: Now / the Now bar; Needs you, Working, Failed, Finished as tile names; Handled; While you were away · since <time>; What you've told me; Always comes to you; Assistant is off · Turn on in Settings; Spoken · Not sent · sends when connected · Cancel · Last known <n> min ago · actions wait for the server; Already answered · Chosen <time> · Checked with <server> just now. Nothing was sent from this phone.; decide by <time>; ready to merge; Prepared · waiting on you · Answered · for a teammate · Allowed once; Overrule · Open the decision · Show the answer · Message the session; Summary from the session's report; Nothing saved on this phone yet · Offline · nothing loaded yet; Pin a comment; Connect to your server · Check the server's ID · Join with an invite; Notifications can't reach this phone yet · Phone settings · Try again; the drawer's five entries; the rest of the design page's "Wording to confirm" list | (a) approve as drawn; (b) the owner's own; (c) plan v2 K.2 names where they overlap (Rules, Memory, Handled for you) | (c), with everything else kept as placeholder behind the switch until approved |
| Q2 | May PR 1 start before W, since it reads only today's records? J gates "the app" on W's parts | (a) start now behind the switch; (b) wait for W's gating parts | (a); the switch keeps it unseen and it is removable |
| Q3 | The switch: what kind | (a) a server option, default off, like `assistant-access`; (b) a per-device setting; (c) both | (a); one line to flip, one to undo |
| Q4 | J's table lists C-05 and C-12 (level and setup record) as needs, but its last sentence says the app "can ship after M merges". Does switch-on wait for C1? | (a) switch on after M; until C1 the phone keeps today's approval card; (b) wait for C1 | (a), as J's closing sentence says; switching off undoes it |
| Q5 | First run. The design asks four questions on first open: answer agents' routine questions, merge when checks pass, what to interrupt you for, notifications on this phone. Plan v2 G has two questions and an optional line (merge; how much; things to ask first), merge only when the repository requires checks and a review or a queue (C.7), the merge question left out until C2, and the screen never opening by itself (G.1) | (a) plan v2 G as C1 builds it, on the phone as one scrollable sheet; (b) the design's four questions; (c) G plus a notifications step after it | (a); C1 owns the screen and the design's version would be a second one |
| Q6 | The Now bar's counts. The design shows Needs you, Working, Failed, Finished; plan v2's brief (F.1) counts finished, waiting for you and at its limit | (a) the design's four; (b) the brief's three; (c) the brief's three plus Working | (b) once W ships the brief; PR 1 uses today's Needs you count and run states until then |
| Q7 | iOS | (a) home-screen web app only, as the 2026-11-03 plan decided; (b) a design study of an iOS shell and its push provider, no build | (a) |
| Q8 | Messages kept while offline (design's Offline rows) are not in plan v2 | (a) leave out; (b) PR 5 | (a); nothing to remove later |
| Q9 | Screens drawn from releases J says the app does not need: "Merges when checks pass" on a launch card (C2), a failed session "relaunched once" (C2), "Allowed once" (C1), the teammate Assistant line (T), a connection write card (X), "Wakes today · 14 of 100" (W-04, not in J) | (a) each appears when its release switches on, built by that release at phone width; (b) this track builds them | (a) |
| Q10 | The Assistant's pick on a decision card. The design shows it always ("Agent picks B" on the card, "Assistant's pick: B" on the page); W-13 hides the pick on a random fifth of items until the person answers; F.1 words it "The Assistant recommends B, because …" | (a) follow W-13 and F.1; (b) always show | (a) |
| Q11 | Voice. The design keeps the tiles visible while listening; J is silent; dictation is untested in the Android web view and on an iPhone | (a) today's dictation button in the composer, checked on a device before PR 4; (b) a new listening bar in PR 1 | (a) |
| Q12 | A Needs you item shown three times (thread card, Now bar line, Needs you segment). F.4's rule is one need, one row | (a) one row drawn in three places, answered once; (b) drop the thread card when the Now bar shows the item | (a), as the design's conditions state |

## 8. Where direction B and plan v2 section J disagree

1. First run: four questions on first open versus G's two and an optional line, shown only on the first deliberate Assistant visit (Q5).
2. Merge condition: "when checks pass" versus checks plus a required review or a queue (C.7), and merging only from C2 (Q5, Q9).
3. Now bar counts versus the brief's counts (Q6).
4. The pick line always shown versus W-13's hidden sample (Q10).
5. "What you've told me" versus K.2's Rules and Memory; the design lets the person narrow and undo there and shows the level as a preset, while J lists rules and memory as reads and the level as C1 (Q1, Q4).
6. Screens that need C1, C2, X, T or W-04, which J says the app does not need (Q9).
7. The design's "decide by <time>" urgent line: `decide` has no default and no deadline (F.1), so the line applies only to session questions with a default.
8. Not in J at all: an offline send queue (Q8), voice (Q11), the connect screen and a notifications step (Q5), iOS (Q7).

## 9. Risks that would change the cut

| Risk | Effect on the cut |
| --- | --- |
| CLO-177 lands late; M-12 waits for it (H.7) | PR 3 and PR 4 wait. If the reviewer moves `decide` out of M (plan v2 L), PR 3 splits into the M part and a later part |
| Onboarding changes or S5 not merged when PR 1 needs `panel.tsx` | PR 1 hosts the panel unchanged or waits |
| Edge-mode Android phones run an older dashboard copy | They keep today's tabs until updated; the `kinds` row covers decisions only. An Android release must follow PR 4 |
| The bottom chrome: the design measured 197 of 844 points at 390 wide | If tall cards stay unreadable at 360, the Now bar shrinks or hides while typing; a design change, not a new pull request |
| Dictation fails in the Android web view in Edge mode | A shell fix in `android/` with `make android`, before PR 4 |
| The owner picks the design's first run (Q5 b) | A first-run pull request coordinated with C1's C-12, or C1 changes |
| The owner adds offline messages (Q8 b) | PR 5 |
| The web layout does not feel right on real phones after PR 3 | The design page names a second UI as the fallback; that is a new plan, not part of this cut |
