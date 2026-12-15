## Screens: requirements for every D card

Each rule names the parts it covers and the test that holds it. Vitest cases live in
`web/src/components/assistant/daily-card.test.tsx`; end-to-end specs are
`daily-card-from-push.spec.ts` and `daily-card.mobile.spec.ts` (390 wide, dark).

1. R-UI-1: The title names the action and its target in plain words, and the line under it shows the real command, path or method and the session and workspace. All parts. Test: vitest "title names action and target".
2. R-UI-2: What is being decided (diff, message, task, options, keys, steps, note text) is drawn first, directly under the title; facts and the Assistant's reason follow it. All cards. Test: vitest "input renders before facts and reason".
3. R-UI-3: The whole input is on the card; long text scrolls inside the card and the card states its size in lines and bytes or as a count. D-01 to D-12. Test: vitest "long input is whole and sized".
4. R-UI-4: Every value the action changes is shown as before and after, and rows that do not change are left out. D-01, D-05, D-07, D-08, D-10. Test: vitest "before and after lists only changed values".
5. R-UI-5: The action bar has one primary button that names the action and its object, and one secondary that declines (Decline, or words for what stays such as "Keep it running"). All waiting cards. Test: vitest "primary names action and object".
6. R-UI-6: An irreversible action uses the danger button and a one-line "Cannot be undone" in the action bar, directly above the buttons. D-01 free, D-07 delete workspace, D-07 remove login. Test: `daily-card.mobile.spec.ts` "irreversible warning sits above the buttons".
7. R-UI-7: A launch or schedule with permission prompts set to allow, or a schedule that runs without another card, carries its warning line in the action bar. D-04, D-07 schedule. Test: `daily-card.mobile.spec.ts` "allow warning visible with Confirm".
8. R-UI-8: On a phone every card opens full height, from a push, Needs you or the thread; the card scrolls and the pinned action bar, at least 44 px tall, holds only the buttons and the one-line warning and covers no part of the card. All parts. Test: `daily-card.mobile.spec.ts` "bar covers nothing at 390".
9. R-UI-9: When part of a long input is below the fold on a phone, the action bar says how much is left. D-05 edit, D-11 review. Test: `daily-card.mobile.spec.ts` "below-fold size shown".
10. R-UI-10: A push notification shows no card content on the lock screen and one tap opens the card full height with its buttons in thumb reach. All parts. Test: `daily-card-from-push.spec.ts` "push opens the card".
11. R-UI-11: Needs you and the thread list a waiting card as a compact row with one button, Open card. All parts. Test: vitest "Needs you row has one Open card button".
12. R-UI-12: The Now bar names a card only while it waits; a done, expired or stopped card leaves the urgent row and the Needs you count. All parts. Test: vitest "Now bar counts waiting cards only".
13. R-UI-13: A card that can no longer run says why, marks its facts "As of <time>, out of date" in the past tense, and offers Ask again only when a new card could run; otherwise Dismiss alone. D-01 end a wait, D-03, D-05. Test: vitest "stale card: Ask again only when it can help".
14. R-UI-14: An answer is pinned to the question version read; a newer version stops the card and names both versions. D-02, D-03. Test: vitest "version change stops the answer".
15. R-UI-15: A push is pinned to the head commit read and a push to the repository's base branch is refused, shown as a card that can no longer run with Dismiss only. D-05. Test: vitest "base branch push refused".
16. R-UI-16: An edit is pinned to the file blob read and a changed file stops the card. D-05. Test: vitest "changed file stops the edit".
17. R-UI-17: A card that runs out of time stays, marked expired, with Dismiss and Ask again. All parts. Test: vitest "expired card offers Ask again".
18. R-UI-18: A done card says where and when it ran ("Done on your phone · 10:42") on every device. All parts. Test: `daily-card-from-push.spec.ts` "receipt on every device".
19. R-UI-19: Every card that starts or continues agent work names the account and login that pays. D-01 wake, model, replace, cancel; D-02; D-04; D-07 schedule. Test: vitest "spending card names the account".
20. R-UI-20: A card that acts on another member's session or account names that person in the title and says what they see. D-01 wake. Test: vitest "teammate card names the owner".
21. R-UI-21: Every list of affected people is drawn whole, scrolling inside the card when long, never cut to a count of the rest. D-07, D-12. Test: vitest "people lists are never cut".
22. R-UI-22: A question's options are all drawn, full row width, with the session's suggestion and the Assistant's choice labelled as two different chips. D-02, D-03. Test: vitest "options show both chips".
23. R-UI-23: A question with pictures, in a group, or for a person only has no Confirm, just Open the question. D-02. Test: vitest "person-only question has no Confirm".
24. R-UI-24: A card states only what the server holds; it makes no claim about what another site or program does. D-08 browser. Test: vitest "browser card wording".
25. R-UI-25: A card that cannot set something the person asked for says so in words on the card. D-07 pause. Test: vitest "pause card states no end date".
26. R-UI-26: A workspace-wide change names every member it applies to. D-07 settings, setup script. Test: vitest "workspace change names members".
27. R-UI-27: Why? shows what was done, the rule quoted with its date, the memory entries, the level, the evidence and the source of each text, with Open the rule and Close as secondary buttons. D-09. Test: `daily-card.mobile.spec.ts` "Why? bottom sheet".
28. R-UI-28: A lesson is kept only on Keep, and the card offers Keep, Don't keep and Edit. D-10. Test: vitest "lesson kept only on Keep".
29. R-UI-29: A memory push changes nothing until its review card is applied, and a refused file is named with its reason in the CLI and on the card. D-11. Test: vitest "memory push review card".
30. R-UI-30: Export as a folder says what it produces, a .zip with its file count and size. D-11. Test: vitest "export row states the zip".
31. R-UI-31: An annotation lists every note above Send to session, and pins stay inside the picture. D-13. Test: `daily-card.mobile.spec.ts` "annotate lists all notes".
32. R-UI-32: Reversible cards keep the save-a-rule row and Approve everything from now on; irreversible cards have neither. D-01 to D-08. Test: vitest "rule row only on reversible cards".

### Wording

Marks: [price] spends or names an account or usage, [promise] a statement the server must hold true,
[limit] a number or bound, [data] what happens to a person's data, [new] a new feature name.

Shared
- Assistant's reason: · expires in 9 min [limit] · can no longer run · expired · Done on <device> · <time>
- Decline · Dismiss · Ask again · Open session · Open card · As of <time>, out of date.
- Can no longer run. <reason> · Expired. No answer in 10 minutes. [limit] · Asking again makes a new card from the current state. · Nothing ran. [promise]
- Cannot be undone: <what is lost> [data] · Scrolls inside the card. Nothing is cut. · <n> lines · <size> · whole
- Or save a rule: · Approve everything from now on
- A card in atlas waits for you · Open to see it. Nothing runs from the lock screen. [promise] · Tap opens the card
- Needs you · <n> · · waits for you · <n> changed lines in all. Scroll to read them before you apply.
- Page: Release D · Daily actions · card mockups · Desktop frames · Fit beside phone · Actual size

Anatomy and states
- Push 2 commits to cloudfield/fix-login-redirect · The 2 commits · Before and after · Now · After · What runs · Command · Remote · Head pinned · <sha>. A newer commit on the branch stops this card. [promise]
- Push 2 commits · The branch moved after this card was made. · Nothing was pushed. [promise] · Pushed 2 commits

D-01
- Stop the current turn in fix-login-redirect · What stops · Turn · Running now · After: The agent waits for your next message. · What stays · Kept: The sandbox, branch, every file and the conversation. [data] · Stop the turn · Keep it running
- Change model and effort for billing-export · Model · Effort · Applies: From the next turn. The current turn keeps its model. [promise] · Account: Yours: Claude Code login … · 41% of the 5-hour limit used, unchanged [price][limit] · Change billing-export to Sonnet · medium
- Wake Noor Haddad’s session search-reindex · Message sent on wake · Owner · Sleeping since · On wake · Paid by: The session’s account: Noor Haddad’s Claude Code login [price] · Noor sees: The message in her session, marked as sent by Sam Rivera [promise] · Noor Haddad owns this session, so this asks even with auto-approval on. · Wake search-reindex
- End fix-login-redirect’s wait for checks · What it waited for · Waited for · Since · The wait already ended. · All 5 checks finished at 10:44 and the agent continued on its own.
- Commit, push and free docs-refresh’s sandbox · 1 · Commits first · Commit message · 2 · Then pushes · 3 · Then frees · Files git ignores (1.5 GB) and running processes are removed. [data][limit] · Kept: The session, its branch, commits and conversation. Its next message, mail or Resume starts a new sandbox. [data][promise] · Commit, push and free · Keep the sandbox
- Replace the lost conversation of api-rate-limit · The new conversation starts with · What was lost · Facts · Kept: Branch …, files and commits [data] · Account [price] · Start a new conversation
- Cancel the queued launch perf-budget · Task · Queued · Waits for: A free slot: 4 of 4 sessions run on this server [limit] · Account [price] · Starting it again later puts it at the back of the queue. [promise] · Cancel perf-budget · Keep it queued · Open queue
- Stop subsessions for billing-export · Subsessions: Allowed, up to 3 → Stopped [limit] · Running now · The running subsession finishes its turn. No new one starts. [promise] · Stop subsessions · Keep allowing

D-02, D-03
- Answer billing-export’s question · The question, version 2 · Session suggests · Assistant chose · Where the answer goes · To · Answers · Account [price] · Recorded as: Answered by Sam Rivera, on a card the Assistant made [data] · Answer: Keep one header row · Open the question
- billing-export asks which chart to show · This question has pictures, so only you can answer it. The Assistant cannot answer it for you. [promise]
- The question as read, version 2 · Where the answer would have gone · You read version 2 · the question is now at version 3. · Nothing was sent. [promise]

D-04
- Start a session in atlas: fix invoice rounding · Kind · Workspace · Agent · Effort · Permission prompts · Branch · Account [price] · Fallback · Start fix-invoice-rounding
- Cloudfield notifies you here, on the desktop app and on your phone when it finishes or needs you. [promise]
- Permission prompts: allow. The agent runs every command and edits any file in its sandbox without asking you. [promise]

D-05
- Edit web/src/auth/redirect.ts in fix-login-redirect · The whole change · Where · Checkout · Pinned to · After: The file changes in the checkout only. Nothing is committed or pushed. [promise] · Apply the edit to redirect.ts
- Commit 3 files in fix-login-redirect · Message · Files · Branch · Author · Always approve commits in fix-login-redirect · Commit 3 files · Open changes
- The file changed after this card was made. · Nothing was written. [promise] · The change as read
- Push 1 commit to main · Pushes to main, the repository’s base branch, are refused. [limit] · Push to the session’s branch and open a pull request instead.

D-06
- Publish docs-refresh’s 2 branches again · Not yet published · Last try · Since then · GitHub login: Renewed by you at 10:30 · Hourly try: Continues either way [promise] · Publish 2 branches

D-07
- Save the schedule “weekday dependency update” in atlas · When · Runs · Next · Runs as · Account [price] · Stop it: Settings → Schedules · This runs on its own at these times, without another card. [price][promise] · Save the schedule
- Delete the workspace atlas-prototype · What is deleted · Live work: The 2 live sessions stop. Unpublished commits on 1 branch, proto-auth, are lost. [data] · Members: 3 lose access · Kept: The remote repository … is not touched. [promise] · the workspace, its 23 sessions, their conversations and the checkouts the server keeps are deleted. [data] · Delete atlas-prototype · Keep the workspace
- Change 2 settings of atlas · Session limit 4 → 6 [limit] · Free an unused sandbox after 48 hours → 24 hours [limit][data] · The other settings stay as they are. · Applies to every member of atlas: … · Save 2 settings
- Save atlas’s setup script and 3 variables · Setup script · Variables · not set · not set yet: set it yourself in Settings · Runs in every new sandbox of atlas, for all 4 members [promise] · Secret values are set by you in Settings. The Assistant never sees or sends them. [data][promise] · Save the setup script
- Remove Noor Haddad’s access to atlas · Who · Person · Role now · After · Loses · Her sessions: … keep running on her account; she can no longer open them [price][data] (to confirm) · Noor is told: No. Nothing is sent to her. (to confirm) · Undo: Invite her again from Settings · Remove Noor’s access · Keep her access
- Change notifications for Sam’s phone · Sam’s phone (Android), added 2 Dec · Decisions and failures → Decisions only · Save notifications
- Remove the Codex login sam.rivera@example.com · Login · Agent · Added · Used by: api-rate-limit, open. It stops at its next turn until you choose a login. [promise] (to confirm) · the stored sign-in is deleted. Signing in again is the only way back. [data] · Remove the Codex login · Keep the login
- Pause your Assistant · Paused until you resume it · While paused · Stops · Keeps: Memory, your rules and this conversation [data] · Open cards: 2 stay; you can still confirm them [promise] · Resume: Settings → Assistant. This card sets no end date. · Pause the Assistant · Keep it on
- I can pause now. A card cannot set an end date; you resume me yourself.
- Take back “Merge when checks pass” · No: a card asks you · This narrows what the Assistant may do. · Take back merging · From now on a merge waits for your card. [promise]

D-08
- Type into terminal 2 of fix-login-redirect · The keys, in order · Terminal now · Send 3 keys to terminal 2 · Open terminal
- Run 5 browser steps in fix-login-redirect · Steps · Runs in the session’s own browser. A page it opens may contact other sites. · Run 5 browser steps · Open browser
- Install opencode in your environment · What is installed · Version · From: the opencode release on GitHub, checksum checked [promise] (to confirm) · Size [limit] · Where · Next: Sign in to it from Settings → Agents before a launch · Install opencode
- Change Claude Code’s settings in your environment · Applies to new turns of every Claude Code session in your environment. [promise] · Apply to settings.json

D-09 [new: Why?]
- Why? · Why I answered billing-export · What I did · The rule I used · You typed this in the Assistant on <date> · Memory entries used · Level [new] · Answers routine questions for you. Questions with pictures, or only for a person, still come to you. [promise] · Evidence · Where the text I read came from · session · you · memory · Open the rule · Close

D-10 [new: lessons]
- Keep a lesson from your change · Proposed sentence · What you changed · Kept in your private memory. Used the next time a question like this comes up. [data][promise] · Keep · Don't keep · Edit

D-11 [new: Memory as a folder]
- Assistant · Memory · Export as a folder [new] · Downloads a .zip of 142 files, 38 KB. [data] · From the command line · `cloudfield memory pull` writes the folder, `cloudfield memory push` sends changes back for review here. [new]
- CLI: Reading ./assistant-memory against your memory at version 57 · changed · added · refused · widens a rule (merge without asking). · Widening is done in the app, on a card. [promise] · 3 changes wait for your review … · Nothing changes until you apply them. [promise]
- Apply 3 memory changes pushed from the command line · 1 more file was refused at push: … widens a rule. · Apply 3 memory changes · Don't apply

D-12 [new: team notes]
- Propose a team note to atlas · The note · Who will see it · Members: All 4 members of atlas: … · Their assistants: Read it as a team note, marked as written by Sam Rivera [data] · Before they see it · Who accepts: An owner of atlas. Until then it stays a proposal. [promise] (to confirm) · Propose to 4 members

D-13 [new: Annotate a picture]
- Annotate a picture · Click the picture to add a pin. · Tap the picture to add a pin · 3 notes · picture from <session> · <time> · Sent as a message to fix-login-redirect, with the picture and its pins. [data] · Discard · Send to session
