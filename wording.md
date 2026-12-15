Collected at 82cd185137

# Wording list: branch cloudfield/clo-212-release-d-daily-actions vs origin/main

Line numbers of strings not touched since 46927aecb2 were not re-checked; they may be off by a few lines. Strings changed since then carry fresh line numbers.

Paths are relative to /workspace. Line numbers are of the branch head. "card" = a daily card the Assistant raises and a person approves. Text is exact; `%s`/`%d`/`<x>` are placeholders as written in source.

## 1. Feature and action names

- "What the Assistant does on a card" | docs title | docs/assistant-actions.md:1
- "What it does on a card" | docs heading | docs/assistant.md (new `## What it does on a card`)
- `assistant-actions` (server option, off by default, needs `assistant-access`) | docs, install table | docs/install.md, docs/assistant.md; error "needs the server option assistant-actions, which is off" internal/sshd/daily_switch.go:16, internal/assistant/tools/daily_switch.go:60
- Docs headings: "Checkouts" (13), "Templates and schedules" (73), "Workspaces" (110), "Your own settings" (220), "Sessions" (287), "Questions and launches" (357), "Launch on a branch, with an effort or a tool-request choice" (362), "Answer a session's question" (421), "Follow up on a session" (455), "Team knowledge" (475), "Your environment" (526) | docs/assistant-actions.md
- Assistant tool titles shown to the person as action names: "Administer a workspace" internal/ops/daily_admin.go:53; "Change a session's checkout" internal/ops/daily_checkout.go:30 (title text: "Change a session's checkout"); "Change your environment" internal/ops/daily_environment.go:17; "Follow up on a session" internal/ops/daily_follow_up.go:22; "Team knowledge" internal/ops/daily_knowledge.go:26; "Control a session" internal/ops/daily_session.go:56
- Action ids a person may see in the docs table / summaries: template_save, template_delete, schedule_save, schedule_delete, note_remove, workspace_add, workspace_import, workspace_delete, settings, origin, environment, mirror_warm, mirror_refresh, mirror_adopt, mirror_disable, mirror_configure, access_revoke, subsessions, notifications, rename, color, git_identity, login_rename, linear_disconnect, slack_unlink, connector_revoke, invitation_revoke, grant_revoke, rules, rule_revoke | internal/ops/daily_admin.go:20-49
- Session control actions: interrupt, set_model, wake, release, cancel_wait, cancel_launch, conversation, subsessions, republish | internal/ops/daily_session.go:62
- Checkout actions: write, rename, remove, commit, push | internal/protocol/daily_checkout.go:17-21
- Environment actions: stop, reset, draft_recipe, agent_install, agent_remove | internal/protocol/daily_environment.go:19-23
- Follow-up actions: dismiss_question, side_ask, resolve_message, take_back_message | internal/ops/daily_follow_up.go:24
- Knowledge actions: list, search, show, propose | internal/protocol/daily_knowledge.go:18-20
- Card "kind" words in push/notice summaries: "a session", "a workspace", "a question", "an environment", "a terminal", "a saved memory", "the server", "a member" | internal/assistant/cards_changed.go:86-87
- "Assistant" tool result lines shown in the conversation: "Done: %s." internal/ops/daily_admin.go:80, daily_environment.go:35; "Done: %s in session %s." daily_checkout.go:61; "Committed %s." daily_checkout.go:55; "Pushed %s to %s." daily_checkout.go:59; "Done: " + action + "." daily_follow_up.go:55; "Proposed rule %s; it applies once a person approves it in Knowledge." daily_knowledge.go:63; "%d items." daily_knowledge.go:84; "Stopped the turn of session %s." / "Changed the model or effort of session %s." / "Freed the sandbox of session %s." / "Cancelled a wait of session %s." / "Cancelled waiting launch %s." / "Opened the conversation of session %s." / "Set the subsessions of session %s." / "Tried again to publish the branches of session %s." internal/ops/daily_session.go:28-50

## 2. Card titles and button labels

Titles (card, title) and confirm button (card, button). Keep button: "Keep it" (secondary).

Checkout (internal/sshd/daily_checkout.go)
- Title `Edit <path>` / `Create <path>` / `Rename <path>` / `Remove <path>` / `Commit to <branch>` / `Push <branch>` (fallbacks "Edit a file", "Create a file", "Rename a file", "Remove a file", "Commit to a branch", "Push a branch") :289,291,333,377,450,500, titled() :680-683
- Title `Remove %d files` :375
- Buttons: "Save edit" :289, "Create file" :291, "Rename" :333, "Remove %d files" :375, "Remove file" :377, "Commit" :450, "Push" :500
Environment (internal/sshd/daily_environment.go, daily_environment_agents.go)
- "Stop your environment" / button "Stop environment" :215 (was "Stop"); "Reset your environment" / "Reset environment" :227 (was "Reset"); "Draft your environment recipe" / "Save recipe" :266; "Install "+prof.Label() / "Install" agents:71; `Remove <agent>` (fallback "Remove an agent") / "Remove" agents:107
Templates and schedules (internal/sshd/daily_admin_templates.go)
- "Save template " + name / "Save template" :243; "Delete template " + name / "Delete template" :283; "Run a template on a schedule" / "Save schedule" :322; "Stop schedule for " + template / "Stop schedule" :345; "Remove 1 team note" / "Remove note" :388
Workspaces (internal/sshd/daily_workspace.go)
- "Warm %s's mirror" / "Warm" :39; "Refresh %s's mirror" / "Refresh" :40; "Turn off %s's mirror" / "Turn off" :41; "Change <ws> settings" / "Save" :226 (more than one change); one change: confirm "Turn Questions on|off" / "Turn Knowledge on|off" / "Change the branch prefix", title is that confirm + " in <ws>" :251-257; "Set <ws>'s origin" / "Set origin" :262; "Change <ws>'s environment" / "Save" :382; "Delete workspace <ws>" / "Delete <ws>" :566; "Remove <person> from <ws>" / "Remove <person>" :653; "Use commit %s as %s's base" / "Use this commit" :707; "Set up %s's mirror" / "Save" :764; "Add workspace <name>" / "Add" :808,785; "Import %s as a workspace" / "Add" :832; "Change your subsession default" / "Save" :875
Your own settings (internal/sshd/daily_settings.go)
- "Change your notifications" / "Change" :139; "Rename you to <name>" / "Change" :185; "Change your color" / "Change" :198; "Set your git identity" / "Change" :214; "Rename login <name>" / "Change" :252; "Disconnect Linear" / "Disconnect" :267; "Unlink Slack" / "Disconnect" :317; "Revoke connector <client>" / "Revoke" :344; "Revoke the invitation for <invitee>" / "Revoke" :365; "Revoke my grant in <ws>" / "Revoke" :390; "Remove approval rule" / "Remove rule" :408
Sessions (internal/assistant/tools/daily_session.go)
- "Stop the current turn" / "Stop the turn" :128; "Change model and effort" / "Change" :165; "Wake session" / "Wake" :178 (FLAG: a reviewer suggested "Resume"; open question; the release card's Then line says "Resume starts a new sandbox." :214); "Free the sandbox" / "Free the sandbox" :209; "Cancel a wait" / "Cancel the wait" :232; "Cancel a waiting launch" / "Cancel the launch" :273-274; "Retry the conversation" / "Retry" :327; "Start a new conversation" / "Start a new conversation" :329; "Turn subsessions off" / "Turn off" :373; "Follow your subsession setting" / "Follow the setting" :376; "Publish branches again" / "Publish again" :508
Launch (internal/assistant/tools/daily_launch.go)
- "Launch <agent> in <workspace>" / "Launch" :175; button "Launch with always allow" :178
Questions / follow-up
- "Answer <session>'s question" / "Send answer" internal/assistant/tools/daily_answer.go:123-124
- "Dismiss <session>'s question" / "Dismiss question" daily_follow_up.go:47-49; "Ask <session> a side question" / "Ask" :92-95; "Mark message resolved: <outcome>" / "Mark resolved" :122-125; "Take back your message" / "Take back" :142-144
Knowledge
- "Propose a team rule" / "Propose rule" internal/sshd/daily_knowledge.go:187,191
Dashboard buttons (web)
- "Dismiss" web/src/components/assistant/daily-card.tsx:327; "Ask again" :328; "Open card" web/src/routes/needs-you/assistant-card-row.tsx:27; "Copy the command" daily-card.tsx:97; fallback confirm "Approve" daily-card.tsx:243; composer text `Ask again: ${title}` daily-card.tsx:273
Card section labels (body): "Before it ran" daily-card.tsx:178; "Now" (heads the facts of a waiting card, after its lines) :176; "Assistant's reason:" :181
Past-tense labels on a card that ran (web map, daily-card.tsx:144-150): "Frees" to "Freed", "Keeps" to "Kept", "Sessions it deletes" to "Sessions deleted", "Also deletes" to "Also deleted", "Files it removes" to "Files removed", "Files it commits" to "Files committed", "Commits it pushes" to "Commits pushed"
A fact whose line already shows the same value is not shown again (daily-card.tsx:155-157); the member fact shows "you" for the person's own member id :169

## 3. Card line and fact labels

Lines (label: value pattern) and facts (fact label shown beside the line; fact "name" is internal).
- Answer card (internal/assistant/tools/daily_answer.go:106-129): lines "Question", "Answer", "Goes to" (value `<goesTo> (session <reader>)`), "Sent as" (value "your answer"), "Late"; facts "Question", "Answered by", "Goes to", "Read by", "Version". Goes-to values: "<session>'s inbox", "<session>, as its next prompt", "the session <session> reports to", "<card label>, which <session> reports to"
- Follow-up (daily_follow_up.go): lines "Question", "Account" (value "Uses the session's account"), "By", "Outcome", "Message"; facts "Question", "Session owner", "By", "Message", "Resolved" (value "no" when unresolved)
- Launch (daily_launch.go:136-212): lines "Launch", "Model", "Repositories", "Linear issue", "Effort", "Branch", "Tool requests", "Falls back to" / "May fall back to" (numbered "%d. %s", "<name> (<id>)", "your account"); fact "Accounts it may fall back to" (value "none" if empty); body "Task". Tool-request values: "Always allow: Cloudfield answers this session's tool requests, and its subsessions', with allow once, without asking you" :20; "Ask me: tool requests in this session wait for you" :21
- Session cards (daily_session.go): lines "Owned by" :77, "Controlled by" :88, "Turn" (value "Started <turn>") :130, "Effect" :131,169,235,337,512, "Model" / "Effort" (values `<before> → <after>`, "unchanged", "default") :167-168, "Then" (wake of a session with no sandbox, value "A new sandbox starts on <account>.") :192 (the "Sandbox" and "Asleep since" lines are gone), "Frees" :212 (was "Freed"), "Keeps" :213 (was "Kept"), "Then" :214, "Waits for" :234, "Workspace" / "Agent" / "Waiting since" :277-279, "Now" / "After" :378, "Commits" :511 (the conversation card's "Error" line is gone: its only line is "Effect" :334); body labels "Task", "Branches" (table headers "Branch", "Head", "This try"); facts "Owner", "In control", "Current turn", "Model", "Effort", "Status", "Sandbox" (one fact for the sandbox state and sleep: "<state>", "asleep since <time>" or "<state>, session asleep since <time>", daily_session.go:424-436; replaces "Sleep state" and "Asleep since"), "Sandbox instance", "Wait", "Conversation", "Subsessions", "Launch", "Unpublished branches"; values "will be tried", "not tried: <reason>", "nobody", "none", "gone", "waiting", "unknown", "awake", "open", "the owner's setting", "on, as your setting is", "off, as your setting is"
- Checkout (sshd/daily_checkout.go): lines "Session" (value "yours" / "<name>'s") :227, "File" :293, "Head" :451,502, "Message" :451, "To" (value `<remote> (<repo>), branch <branch>`) :503; bodies "Diff", "Content" ("An empty file."), "Rename", "Files it removes" :384, "Files it commits" :452 (table headers "Path", "Change", "Size"), "Commits it pushes" :504 (headers "Commit", "Subject", "Author"); (a card that ran shows "Files removed", "Files committed", "Commits pushed"); a SHA-256 commit id shows as its first 40 hex digits and a container id as its first 32 (cardCommit/cardDigest, daily_checkout.go:706-717); change words "added", "deleted", "renamed", "modified", "renamed from <path>", "renamed to <path>", ", then written again"; size "%d bytes" / "-"; facts "SHA-256 of <path>" / "SHA-256 of the listed files" :656-662, "Branch", "Head commit" :666, "Commits to push" :505
- Environment (daily_environment.go, _agents.go): lines "File" (value `~/<recipe path>`) :267, "Runs in" (value "your environment, as you, in ~") agents:72, "Removes" agents:109; body "Recipe", "Command"; facts "Member", "Running", "Terminal tabs", "Container", "Environment version", "Saved image", "SHA-256 of the drafted recipe", "SHA-256 of ~/<recipe path>", "Installed", "Enhanced installed" (values "yes"/"no"/"none"/"no file")
- Templates (daily_admin_templates.go): lines "Template" ("new" / "replaces version <digest>") :254,257, "Agent", "Parameter defaults", "Budget hint", "Next runs" :264, "When" :323, "Runs as" :325 (value "you, on your %s login the server picks at each run"), "Each run" :327, "Template version now" :328, "Replaces" :331, "Schedules" :170, "Note" :389; body "Task", "Task, unchanged"; facts "Your role in the workspace", "Template version", "Template budget hint", "Schedule", "Note text (SHA-256)"; budget value "$%.2f a run" :213; `<cron>; next <YYYY-MM-DD HH:MM UTC>` :314, `<interval>; first run <n> after it is saved` :316
- Workspaces (daily_workspace.go): lines "Workspace", "Questions", "Knowledge", "Branch prefix", "Origin", "Egress control", "Unmerged work", "Sessions it deletes" :582 (value "%d, all ended"; was "Sessions deleted"), "Also deletes" :583 (was "Also deleted"), "Members who lose it", "Member", "Mirror", "Mirror now", "Source", "Branch", "Auth" (value "public, no credential"), "Commit", "Generation", "Replaces" ("no base yet"), "Name", "Base branch", "Subsessions", `<harness> on <account>`; bodies "Changes" (table "Change","Name","Before","After"; cells "set","remove","allow host","deny host","allowed","not allowed","set, not shown","not set"; "set, not shown" is the Before cell when a secret-named variable is removed, daily_workspace.go:375), "Sessions" (table "Session","Title","Unmerged work"), "Variables" (table "Variable","Value"); facts "Members who reach the workspace", "The variables it changes (SHA-256)", "Egress control", "Egress hosts (SHA-256)", "Sessions in the workspace", "Team notes in the workspace", "Their access" (value "granted <t>"), "Their role", "Mirror", "Origin", "Your role on the server", "Your subsession settings"; values "(unchanged)", "<a> → <b>", "none", "on", "off"; "%d templates, %d schedules, %d team notes and knowledge items, the server repository, the mirror, %d secrets" :548; "%d sessions have work on no branch the server knows is merged." :568
- Settings (daily_settings.go): lines "Push", "Level", "Digest", "Quiet hours", "Name", "Color", "Git name", "Git email", "Slack", "Connector", "Invited", "Made by", "Now", "After", "Rule", "Covers", "Method"; facts "Your name", "Your color", "Your git name", "Your git email", "Your Claude logins", "Your saved Linear key (SHA-256)", "Slack link", "Connector", "Invitation", "Your grant" (value "version %d"), "The rule"; values "the fallback", "only the default", "<name> (<id>, automatic on|off)", "user %s in team %s, linked %s", `<start> to <end> <tz>`, "off", "none"; after-line "No grant in <ws>: I act there only on cards you approve and your approval rules." :391
- Knowledge (sshd/daily_knowledge.go): lines "Applies to", "Kind" ("Rule" / "Directive"), "Expires", "Who approves"; body "Rule text"; facts "Knowledge in the workspace", "Your role in the workspace", "Session owner" (value "not visible to you"), "Rules in this scope"; applies values "The whole workspace", "Repository <ref>", "Paths:\n<ref>", "Session <ref>, owned by <owner>", "The sessions of <target>", "Your sessions"; who-approves "A workspace admin, in Knowledge", "<who> or a workspace admin, in Knowledge"
- Facts marked as fingerprints show dimmed (file_sha256, files_sha256, recipe_sha256, linear, egress_hosts, note, variables, container, generation, sandbox_instance) daily-card.tsx:122
- Web: "Scrolls inside the card. Nothing is cut." daily-card.tsx:116; `${n} more changed line(s) below. Read them before you tap <confirm>.` daily-card.tsx:243

## 4. Warnings on cards

- "This session will run tools without asking you." internal/assistant/tools/daily_launch.go:22 (card.Warning)
- "This schedule starts a session on its own at each time below. You will not be asked again." internal/sshd/daily_admin_templates.go:30 (Warning)
- "Each run uses the template as it is saved at that run." :31
- Every Lost text now starts lower case, because the web card shows it after "Cannot be undone: " (daily-card.tsx:205)
- "deleting the template deletes its schedule with it. Sessions already running go on." :32 (Lost)
- "this note is deleted for everyone in %s. This cannot be undone." :33 (Lost)
- "Stops the container and every terminal tab in it. Your home, saved image and unsaved changes stay." internal/sshd/daily_environment.go:219
- "deletes the sandbox, unsaved changes and your saved image." daily_environment.go:231 (Lost)
- "Its config and sign-in stay." daily_environment_agents.go:110
- "Your agents' sign-ins live here; this command can read them." daily_environment_agents.go:20
- "its running processes and terminals stop." internal/assistant/tools/daily_session.go:210 (Lost)
- "the old conversation is replaced." daily_session.go:329 (Lost)
- "None: only the heads listed are published, and nothing runs if they changed." daily_session.go:516
- "the files are deleted from the session's checkout, with any change not committed." internal/sshd/daily_checkout.go:379 (Lost)
- "Sessions push here from their next push." internal/sshd/daily_workspace.go:57
- "this deletes the workspace, its %d sessions, the work Cloudfield kept for them, its files, history and server repository. It cannot be undone. Members, their environments and the external repository stay." daily_workspace.go:60 (Lost)
- "%s loses access to %s. Their sessions there must be ended first." :61; "%s keeps access to %s as a super admin; this removes only their grant." :62
- "Cloudfield deletes the Linear key you saved." internal/sshd/daily_settings.go:268; "<client>'s connection to Cloudfield as you is deleted." :344
- "Cards waiting for you still push." daily_settings.go:39
- Web: "Cannot be undone: <lost>" daily-card.tsx:205 (every Lost text is prefixed with this, so each starts lower case)
- Web ended-card text: "Can no longer run." :314; "Expired." "No answer in 10 minutes." :319; "Asking again makes a new card from the current state." (not re-checked); "As of <time>, out of date." and " Nothing ran." :336; "Done on <where>" / "Done" then " · " and the time :305; action-card.tsx:41 "No answer in 10 minutes"

## 5. Refusal sentences (the Assistant will not do something)

Person-only / by-hand (sentences shown as the refusal):
- "%s: question %s is for a person, so the Assistant cannot %s it, even on a card; open it in Needs you: %s" internal/assistant/tools/daily_answer.go:141; same for dismiss internal/sshd/question_answer.go:397
- "%s: question %s is %s and nothing reads an answer to it now; open it in Needs you: %s" daily_answer.go:67; "%s: session %s is %s's to answer now; ask them, or take control in the dashboard" :80; "%s: question %s is not open in Needs you" :62; "%s: the words are %d bytes; an answer takes at most %d bytes" :47
- "%s: %s controls session %s, so %s; ask them, or take control in the dashboard" daily_session.go:86; reasons "the turn is theirs to interrupt", "its model and effort are theirs to change", "its sandbox is theirs to release" :60-62; "...so the shell in its agent's terminal is theirs to end; ask them, or take control in the dashboard" :321
- "%s: you have no waiting launch %s; the Assistant cancels only your own waiting launches" daily_session.go:302; sshd/daily_session.go:51
- "%s: session %s is a Standard session, where the model and effort change only inside the agent's own terminal: run cloudfield attach %s and change them there" daily_session.go:154
- "%s: session %s has a failed commit, and publishing again from a card publishes only commits already made; use Publish again in the dashboard, or cloudfield republish %s" daily_session.go:505
- Subsessions: "on another member's session the Assistant only turns subsessions off; its owner changes them by hand" protocol/children.go:232; "only you turn a session's subsessions on, from its More menu (Allow subsessions); the Assistant turns them off" :233; "your subsession setting is on, so following it turns this session's subsessions on; only you do that, from its More menu; the Assistant turns them off" :234; "...only you turn subsessions on, in Settings → Subsessions; the Assistant turns them off" sshd/daily_workspace.go:849
- Launch: "%s: login, limits and cached_base are not accepted from the Assistant; launch from the dashboard or `cfd session` to set them" daily_launch.go:89, sshd/daily_launch.go:36; "%s with <field> runs only from a card you approve; no rule, grant or auto-approval passes it" sshd/daily_launch.go:49; "%s with permission_prompts or branch runs only from a card you approve" internal/grant/decide.go:195; "branch is blank; leave it out to let the session name its branch" daily_launch.go:93; "%s: use_assistant is not accepted from the Assistant" daily_follow_up.go:86, sshd/side_question.go:56
- Approval: "the Assistant runs this only from a card you approve in the Cloudfield app" sshd/daily_card.go:22, daily_admin_templates.go:423; "only the Assistant calls this, from a card you approve, while the server's assistant-actions option is on" sshd/daily_checkout.go:90, daily_environment.go:104; "only the Assistant reads this card, while the server's assistant-actions option is on" daily_checkout.go:62; "%s was not run: no card you approved names this answer" sshd/daily_answer.go:35; "%s: %s needs the server option assistant-actions, which is off" daily_switch.go
- Card-shape refusals (internal/protocol/daily_card.go:130-215): "%s holds a control character at byte %d; a card shows text as it is sent." / "%s is %d characters; a card shows at most %d characters, whole." / "%s holds a line break at byte %d; it is one line." / "the card has %d lines; a card shows at most %d lines." / "body has %d lines; a card shows at most %d lines, whole." / "body has %d rows; a card shows at most %d rows, whole." / "body row %d has %d cells; a card shows at most %d cells a row, whole." / "body is %d bytes; a card shows at most %d bytes, whole. Send a smaller change." / "a body is text, diff, command or table, not %q."
- Secret text: ": the card would show text shaped like a secret, so the Assistant cannot make this change. Make it yourself." internal/assistant/tools/daily_facts.go:122; "%s: the card would show text shaped like a secret, so the Assistant cannot make this change. Make it yourself." sshd/daily_workspace.go:63
- Edit refusal: "%s: the Assistant cannot show or make this change. Each edit's old text must be found exactly once in a text file with LF line endings, and the change must alter the file, keep it within 1 MiB, fit a card of 32 KiB or 600 lines, change no sign-in setting and show no control character and nothing shaped like a secret. Make this change yourself." sshd/daily_edit.go:16-18
- Checkout: "%s: %s is a credential file; the Assistant does not change it" daily_checkout.go:202; "%s: The Assistant does not change an agent's settings or sign-in files. Change them yourself." :205; "The Assistant does not push to %s. Open a pull request instead." :463; "%s: The Assistant edits a session's checkout, not a workspace base." :189; "%s: The Assistant changes only the session's own checkout, not an extra repository." :192; "%s: action %q: the actions are write, rename, remove, commit and push. The Assistant writes text files only; upload a file yourself." :242; "%s: The Assistant removes and renames files only in a checkout on the server, not in a session's VM. Do it yourself there." :583; "%s: %s is not a file the Assistant can change" :561; "%d files is more than the Assistant removes at once (at most 200)." :345; "The list of files is %d KiB; a card shows at most 32 KiB. Remove fewer files at once." :382; "The commit message is %d characters; a card shows at most %d." :397; "The push has more than 50 commits; a card lists at most 50." :489; "%s: nothing to push: %s at %s already holds %s" :491; "%s: params are %d bytes; at most %d" :51; "%s: %s exists; send edits to change it" :281
- Environment: ": only you change an agent's config files, config snapshots and definitions, even on a card. Change them in the dashboard or with cloudfield profile and cloudfield agent." daily_environment.go:63; "%s is where a sign-in is kept. The Assistant cannot change it; edit it in the Environment terminal." :320; "...your environment is not running and has no saved image; reset a stopped sandbox yourself with cloudfield env reset" :224; "...your environment is not running. Start it first, then ask again: drafting a recipe runs commands in it." :247; "...drafting the recipe failed; run `cfd env draft` to see why" :250; "persistent homes are not enabled" :240
- Settings: "%s: only you stop sharing your account, with cloudfield account revoke; the Assistant does not" daily_settings.go:51; "only you change which login your sessions use and bill, on the Agents page; the Assistant does not" :53; "only you change your <agent> logins; the Assistant changes Claude logins" :223; "Only you change another member's profile, from Members." :37; "Only the connector's owner revokes it from the Assistant." :38; "invalid git name: no angle brackets, line breaks, or surrounding spaces" :208; "invalid git email: want one address of the form user@example.com" :211; "Linear is not configured on this server" :259; "You have no Linear key saved." :263; "You have no Slack account linked." :314; "You hold no grant in %s." :384; "That rule no longer exists." :405
- Workspaces (daily_workspace.go:51-64): "steer_others is changed only by you, in the workspace's settings."; "The setup script is changed only by you, in the workspace's environment settings."; "Only you set a secret, in the workspace's environment settings."; "%s holds a secret; only you change or remove it."; "The Assistant does not set variables that choose a provider, an endpoint or a key. Set %s yourself in the workspace's environment settings."; "auth %s: a GitHub or deploy-key source is set up only by you, by hand; the Assistant sets up public sources."; "A delete card lists every session it deletes, and the %d sessions of %s do not fit on one. Delete %s from its page in the dashboard."; "%s in a workspace you cannot see, and a delete card lists every session it deletes. Delete %s from its page in the dashboard."; "%s may hold a credential, which no card shows; only you change it, by hand."; "Session %s is %s; close or stop unfinished sessions before deleting the workspace." :508; "%s still has %s in %s; they must be ended first." :647; "%s has no access to %s to remove." :611; "origin must be empty or a git URL (https://, http://, ssh://, git://, an absolute path, or user@host:path)" :253
- Templates: "Only the schedule's creator or a workspace admin may change it." daily_admin_templates.go:365; "the Assistant removes one team note by id; remove a session's notes in Memory" :373; "Template %s no longer exists." :281,297; "Template %s has no schedule." :340
- Knowledge: "%s: type must be rule, knowledge, lesson or decision; a member's preferences are their own" sshd/daily_knowledge.go:106; "%s: knowledge is not switched on in %s" :86; "%s: propose a new rule; change rule %s in Knowledge" :141; "%s: directive marks rules in a list; set action list and type rule" :108; "type must be rule; got %q; notes are written with memory add" internal/memory/daily_knowledge.go:32; "%s: this server's team memory cannot serve the Assistant's knowledge cards" :60

### 5a. Refusals that end a card's Retry: web/src/lib/assistant-refusals.json (31 sentences, new)

A failed call whose error matches one of these shows no Retry button (web/src/lib/assistant-actions.ts, refusedAgain). `{}` stands for a part that varies. A refusal over content or settings that can change (for example "the card would show text shaped like a secret") keeps Retry, docs/assistant.md.
1. "{}: question {} is for a person, so the Assistant cannot {} it, even on a card; open it in Needs you: {}"
2. "{}: message {} is {}'s; only its author takes it back"
3. "{}: use_assistant is not accepted from the Assistant"
4. "{}: login, limits and cached_base are not accepted from the Assistant; launch from the dashboard or `cfd session` to set them"
5. "on another member's session the Assistant only turns subsessions off; its owner changes them by hand"
6. "only you turn a session's subsessions on, from its More menu (Allow subsessions); the Assistant turns them off"
7. "{}: question {} has pictures, a group, a later version or the in-person mark, so the Assistant cannot answer it; answer it yourself under Needs you or with `cloudfield answer`"
8. "{}: the Assistant runs this only from a card you approve in the Cloudfield app"
9. "{} was not run: no card you approved names this answer"
10. "daily.checkout.change: {} is a credential file; the Assistant does not change it"
11. "daily.checkout.change: The Assistant does not change an agent's settings or sign-in files. Change them yourself."
12. "The Assistant does not push to {}. Open a pull request instead."
13. "daily.checkout.change: The Assistant removes and renames files only in a checkout on the server, not in a session's VM. Do it yourself there."
14. "{} is where a sign-in is kept. The Assistant cannot change it; edit it in the Environment terminal."
15. "daily.environment: only you change an agent's config files, config snapshots and definitions, even on a card. Change them in the dashboard or with cloudfield profile and cloudfield agent."
16. "{} with {} runs only from a card you approve; no rule, grant or auto-approval passes it"
17. "launch.waiting.cancel: the Assistant cancels only your own waiting launches"
18. "Only you change another member's profile, from Members."
19. "only you change your {} logins; the Assistant changes Claude logins"
20. "Only the connector's owner revokes it from the Assistant."
21. "{}: only you stop sharing your account, with cloudfield account revoke; the Assistant does not"
22. "{}: only you change which login your sessions use and bill, on the Agents page; the Assistant does not"
23. "steer_others is changed only by you, in the workspace's settings."
24. "{}'s origin may hold a credential, which no card shows; only you change it, by hand."
25. "The setup script is changed only by you, in the workspace's environment settings."
26. "Only you set a secret, in the workspace's environment settings."
27. "The Assistant does not set variables that choose a provider, an endpoint or a key. Set {} yourself in the workspace's environment settings."
28. "auth {}: a GitHub or deploy-key source is set up only by you, by hand; the Assistant sets up public sources."
29. "The source may hold a credential, which no card shows; only you change it, by hand."
30. "The origin may hold a credential, which no card shows; only you change it, by hand."
31. "child.settings: only you turn subsessions on, in Settings → Subsessions; the Assistant turns them off"
Source for all 31: web/src/lib/assistant-refusals.json (read in full). Go sources of the matching sentences, verified: agent-settings refusal internal/sshd/daily_checkout.go:205; VM rename/remove refusal :583; provider/endpoint/key sentence internal/sshd/daily_workspace.go:55 (used :320).
Web: a failed call's error text is shown in the proportional font, not code font (action-card.tsx:193), and a fenced error "```\n<error>\n```" is unfenced (assistant-actions.ts, unfenced).
docs/assistant.md (changed): "A call the server refuses for what was asked, such as an action only you take, has no **Retry**; a refusal over content or settings that can change, such as a card that would show text shaped like a secret, keeps it."

## 6. "Not run" / changed-after-the-card messages

- "Nothing was run: %s changed after the card was made." internal/assistant/tools/daily_facts.go:94; " It was %s; it is now %s." :96; values "not set" :76,84
- "Nothing was run: %s could not be read again: %s" daily_facts.go:68; "Nothing was run: " + readErr.Error() internal/assistant/confirm.go:157
- "Nothing was run: %s changed after the card was made. It was %s; it is now %s." internal/sshd/daily_answer.go:63 (docs/assistant.md says the same)
- "Nothing was run: the session that reads an answer to question %s changed after the card was made; ask again for a new card" internal/sshd/question_answer.go:370
- "Not run: the commits to push changed after this card was made." sshd/daily_checkout.go:109; "Not run: %s changed after this card was made." :112,590,630 and daily_environment.go:129; "Not run: the files changed after this card was made." :634; "Not run: the branch head moved from %s to %s." :532
- "Stopped at %s: %s. Files removed before it (%d): %s." daily_checkout.go:157; reason "it changed after this card was made" :151
- "Nothing was removed: your saved Linear key changed while it was being removed." daily_settings.go:299
- "%s: nothing was unlinked: your Slack link changed after the card was made." sshd/slack.go:122 (verified, method prefix then this sentence); "the last message to your Slack link failed: <err>" internal/slack/slack.go:245
- "%s: session %s has another sandbox than the card showed; nothing was freed" sshd/daily_session.go:76
- "%s: session %s is in no turn now; the turn started %s has ended" :37; "...is in a turn that started %s, not the turn started %s" :40
- "%s: session %s's unpublished branches changed after the card was made; nothing was tried" internal/scheduler/daily_session.go:49; "publish session %s's branches again: the try did not end within %s; the server tries again within the hour" :57
- "Commit %s of generation %d is not %s's candidate now; its mirror reads: %s." sshd/daily_workspace.go:705
- "question %s is %s now, so this card cannot run" internal/assistant/daily_question_watch.go:86 (withdrawn-card line in conversation)
- Notice title prefix `<verb>: <summary>` internal/assistant/confirm.go:425
- "card <id> shows its whole input only in Cloudfield <version> or later: update this app, then approve the card there" sshd/daily_confirm.go:36; "card <id> is not the card this app drew: open it again and approve what it shows" :39
- "%s did not finish: %s. Its reply: %s" internal/ops/daily_admin.go:78; "the commit failed: %s" / "the push failed: %s" ops/daily_checkout.go:53,57; "%s: the install did not finish. Run it in the environment terminal to see its output." daily_environment_agents.go:129; "the install command exited %d" :131
- docs: "A card that expires, or that **New conversation** or turning the Assistant off withdraws, also ends with one line in the conversation that says why." docs/assistant.md

## 7. Push notification and Needs you text

- Verified unchanged since 46927aecb2: push text is fixed words plus the kind of the target (dailySummary, cards_changed.go:93-98); the card's own text is never in it. No per-kind sentence beyond the list below exists in source.
- Card summary elsewhere (Needs you, conversation): the card title, then " · " and the target label when it has one, internal/assistant/tools/daily_facts.go:50 (e.g. `Answer <session>'s question · <session>`). Private-preference cards push "Save a preference", "Forget a saved preference", or "An action that uses a saved preference" internal/assistant/cards_changed.go:72-83
- Answer card option line: `<option id> · <option label>` daily_answer.go:112
- Push / card summary (daily card): "An action on a session" | "...a workspace" | "...a question" | "...an environment" | "...a terminal" | "...a saved memory" | "...the server" | "...a member"; fallback "An action" | push text and card state summary | internal/assistant/cards_changed.go:94-96 (the full title is not sent in a push)
- Needs you row (web): source "The Assistant asks for your approval" web/src/routes/needs-you/assistant-card-row.tsx:21; "expires <time>" :22; button "Open card" :27; row title = card title, reason = target label (internal/sshd/daily_attention.go:~37)
- Needs you / header count: "Needs you, %d waiting" / "Needs you" web/src/components/shell/needs-you-button.tsx:21 (existing text; count now includes waiting cards)
- Card in the Assistant panel: "expires <time>" daily-card.tsx:197
- Panel header status: "Waiting for you" joined to the agent name with " · " panel.tsx:302 (existing)
- Docs (new, docs/assistant-actions.md): "A card cuts a long id so it can show it: a commit id of a repository that names objects by SHA-256 shows as its first 40 hex digits, and a container id as its first 32. The change still compares the whole commit id." :13-16; "A waiting card shows what the action changes first and, under **Now**, the values it was made on; a value a change already shows as where it starts is not repeated. Digests, versions and instance ids show dimmed: compare them, there is nothing to read." :18-21; "A card that pins the sandbox shows its state in one Sandbox row, with the time the session fell asleep if it did." :323; environment card "pins what it shows: your member id, shown as `you`, ..." ; settings row "**Turn *switch* on** or **off**, or **Change the branch prefix**, for one change; **Save** for more"; environment buttons **Stop environment**, **Reset environment**
- Docs: "Such a card also shows in **Needs you** while it waits" docs/assistant.md

## 8. Limits stated to a person

- Card: title 120 characters, label 40, one line 1000 characters, 16 lines, body 32 KiB / 1000 lines, table 200 rows x 8 cells | internal/protocol/daily_card.go (DailyTitleMaxRunes etc.), shown in the refusals of section 5
- Edit: file within 1 MiB; diff 32 KiB or 600 lines | internal/sshd/daily_edit.go:17-18; docs/assistant-actions.md:50-51,71
- Remove: at most 200 files at once | daily_checkout.go:345; list at most 32 KiB :382
- Commit: 1 to 50 paths; message at most 1000 characters | protocol DailyCommitMaxPaths; daily_checkout.go:393,397; docs:27
- Push: at most 50 commits on a card | daily_checkout.go:489; docs:28
- Params 64 KiB | protocol DailyCheckoutMaxParamsBytes; daily_checkout.go:51
- Model / effort value: 120 characters | daily_session.go:145 ("%s: %s is %d characters; the limit is %d")
- Branch name: at most 200 bytes | daily_launch.go:95; docs:370,409
- One card line 1000 characters (launch task) | docs:391
- Answer text: at most 4096 bytes | daily_answer.go:47; docs:439
- Republish: "Runs the hourly try now, for at most %d minutes." (5) | daily_session.go:510; docs:307
- Card expiry: "No answer in 10 minutes" | web daily-card.tsx:283, action-card.tsx:41
- Rule text: at most 2048 bytes; directive expires within 24 hours | docs:489,509,512
- Delete workspace: card fits at most 199 sessions / 32 KiB | docs:185
- Knowledge list rows 50 | sshd/daily_knowledge.go:42
- Setup script / variable value size limits "larger than %d bytes" | sshd/environment.go:96,108
- "a time-zone prefix needs a space and a rule after it, such as "CRON_TZ=Europe/Berlin 0 9 * * *"" internal/templates/cron.go:73

## FLAG

Feature names (new): "What the Assistant does on a card"; `assistant-actions` (server option); "Ask again"; "Open card"; "Launch with always allow"; "Cards waiting for you still push."; the card kinds in section 1.

Promises ("never" / "always" / "cannot be undone" / what happens to data):
- "Each always shows its card and waits for your **Approve**: no approval rule, grant or auto-approval passes it." docs/assistant.md; "runs only from a card you approve; no rule, grant or auto-approval passes it" sshd/daily_launch.go:49
- "it never grants." / "It never widens what it may do alone." docs/assistant.md, docs/assistant-actions.md:266
- "The Assistant never writes, approves, supersedes, withdraws or restores a..." docs/assistant-actions.md:523; "...never the card's text." :11; "a rename or removal takes only a regular file, never..." :37; "never an install's output" :561; "A launch with an `effort` is never answered with a recent session" :414; "never starts one:" :544
- "Always allow: Cloudfield answers this session's tool requests, and its subsessions', with allow once, without asking you" daily_launch.go:20; "This session will run tools without asking you." :22; button "Launch with always allow"
- "This schedule starts a session on its own at each time below. You will not be asked again." daily_admin_templates.go:30
- "This note is deleted for everyone in %s. This cannot be undone." :33; "...It cannot be undone." daily_workspace.go:60; web "Cannot be undone: <lost>" daily-card.tsx:169
- Data deleted (each Lost text starts lower case now): "deletes the sandbox, unsaved changes and your saved image." daily_environment.go:231; "the files are deleted from the session's checkout, with any change not committed." daily_checkout.go:379; "the old conversation is replaced." daily_session.go:329; "its running processes and terminals stop." :210; "Cloudfield deletes the Linear key you saved." daily_settings.go:268; "<client>'s connection to Cloudfield as you is deleted." :344; "deleting the template deletes its schedule with it..." :32; "%s loses access to %s..." daily_workspace.go:61; "Remove 1 team note" / "Remove note"; "this deletes the workspace, its %d sessions, the work Cloudfield kept for them, its files, history and server repository..." :60
- Kept data: "Your home, saved image and unsaved changes stay." daily_environment.go:219; "Its config and sign-in stay." agents:110; "Members, their environments and the external repository stay." workspace:60; "Keeps: the session, its checkout, branch and conversation" daily_session.go:213 (a card that ran says "Kept"); "Frees: the sandbox, its running processes and terminals" :212
- New feature wording to confirm: "Turn Knowledge on|off" / "Turn Questions on|off" daily_workspace.go:251-253; "Stop environment" / "Reset environment" daily_environment.go:215,227; "Wake" (open question: a reviewer suggested "Resume") daily_session.go:178; "Sessions it deletes" / "Also deletes" daily_workspace.go:582-583; present-tense labels "Frees", "Keeps", "Files it removes", "Files it commits", "Commits it pushes"; "you" for the person's own member id daily-card.tsx:169; the provider/endpoint/key sentence daily_workspace.go:55; "set, not shown" daily_workspace.go:375; "nothing was unlinked" sshd/slack.go:122; web refusal list (5a) states what the Assistant will never do (sections 5 and 5a)
- Data handling: "Your agents' sign-ins live here; this command can read them." agents:20; "Nothing is cut." daily-card.tsx:116; "Nothing was run: ..." (section 6); "Nothing ran." daily-card.tsx:300; "Uses the session's account" daily_follow_up.go:94; "Runs as: you, on your %s login the server picks at each run" templates:325; "Sent as: your answer" daily_answer.go:119; secret refusals (section 5); "Cards waiting for you still push." daily_settings.go:39; "the last message to your Slack link failed" (Slack farewell message is sent on unlink) slack.go:245
- Price / cost: "$%.2f a run" (template budget hint) daily_admin_templates.go:213; "Template budget hint" fact; docs/assistant-actions.md:174 "since subsessions may cost..."; docs:155 "uses and bills"; "only you change which login your sessions use and bill" daily_settings.go:53
- Limits (numbers): everything in section 8, plus "for at most 5 minutes", "the server tries again within the hour", "No answer in 10 minutes", "at most 200 files", "at most 50 commits".
