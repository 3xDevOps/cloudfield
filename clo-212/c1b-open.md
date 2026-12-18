# C1b: status, open questions and wording awaiting a ruling

Kept by the C1b lead. Release pull request: #2790 (draft), branch
`cloudfield/c1b-answers`. Questions marked "in chat" are answered in chat only.

## Status

Hours are the lead's estimates for a part to be reviewed and on the release
branch. They are not hours to #2790 being ready, which also waits on W1, W2
and CLO-177, the whole-release pass, the security pass and the proof.

| Part | Head | Findings open | Round | Hours |
|---|---|---|---|---|
| Class leaf | landed, in `76a58580f` | 0 | 2 done | 0 |
| Carry scaffolding | landed, in `76a58580f` | 0 | 2 done | 0 |
| Grant store | landed, in `76a58580f` | 0 | 2 done | 0 |
| Setup | landed, in `76a58580f` | 0 | 2 and design done | 0 |
| Main merge (M1) | landed, `6d2c26053` | 0 | none: a merge | 0 |
| Setup rules, store side | landed, in `76a58580f` | 1 low, fixed with the setup follow-ups | 2 done | 0 |
| Widening writer, store side | landed, in `76a58580f` | 0 | 2 done | 0 |
| Setup: production wiring and rules half | landed, in `76a58580f` | 0 | 2 done | 0 |
| Home view | landed, `76a58580f` | 0 | 2 and the security pass done | 0 |
| Carried sets and owner request | landed | 0 | rounds and security pass done | 0 |
| Agent project settings at the reset (ASK 46) | landed | 0 | two rounds, a security read and two reads of its fixes done | 0 |
| Work strip and start request pictures | landed; pictures at `94a83b2dd` in the PR | 0 | two rounds, a security read and a design review done | 0 |
| Wiring, first step (ASK 54 ruled: build) | landed, release at `728e45136`; two rounds, one more read-rule fix, landing run passed | security pass: 0 findings (one reader) | CI on the new head read by the lead | 0 |
| Early whole-release read (ASK 54 ruled) | both readers done; fixes of lanes B, A and F landed, release at `72527fa5b`; lane D's three are in the wiring range | 16 from two readers (three shared): 13 landed, 3 in the wiring range | each with a test that fails without it, read again at the final whole-release pass | 0 (the rest is under Wiring) |
| Judge fact reader (unwired) | landed unwired, release at `12358dc2f`; two rounds and a security pass (0 findings in the pass); the named-fact lines 196 and 197 added after the pass | none open | the named-fact commit is read in the final whole-release pass; wired when a W part gives the missing facts a source | 0 |
| Design fixes for the wiring screens | landed, release at `83cc53c17`; design review applied, pictures at `75e47b524`; two rounds (second: no findings) | none open | read again in the release security pass | 0 |
| Final whole-release pass | two readers done (one Opus, one Codex), each finding checked by a second Opus reader against the release head and main; changes with lanes B, C, D and F on their own branches; main `655667d24` merged on `cloudfield/c1b-main-3`, landing runs in progress | 10 in work, 5 answered without a change | each with a test that fails without it; the release security pass follows | 10 |

The release is pull request #2930, branch `cloudfield/carry-answers-3`, one commit `d04db8e45` on main `faeb9f2e0` with the tree of #2790 at `8e1329bfe` merged with that main; #2790 stays open as a draft holding the review record until #2930 merges; #2912 is closed. Main ends at v193; ours are v194 to v199; re-checked right before ready. The squash message approved for main is in `clo-212/c1b-squash-message.txt`; it is that commit's message and the start of the description of #2930.

## Open questions

| ASK | Question | Lead's pick | State |
|---|---|---|---|
| 35 | in chat | in chat | closed 2026-12-17 |
| 44 | Where do a widening rule's classes live: a table beside the rule, or a field of the rule's predicate? | A table beside the rule, in this release's own migration; moved to the predicate before widenings ship if the rules' owner prefers it. | ruled 2026-12-17: a table beside the rule |
| 68 | Main takes a migration number several times a day and each one costs this release a renumber, a merge and a full run: may the pull request go ready on the first green head after the wording rulings, with the lead re-checking positions at that moment? | Yes. | yes, after the pull request carrying v192 merges |
| 70 | Should Carry this one be refused, with a reason, for a session that continues an existing branch or pull request? | Yes, refuse; the same rule as at launch. | ruled 2026-12-18: yes, as its own commit |
| 71 | Reword the drive card of a carried session, which says it runs with the launcher's home and git identity? | Yes, one string and one test. | ruled 2026-12-18: yes, in this pull request |
| 66 | Should `grant set` by capabilities and a personal `grant resume` need a signed-in device in this release? | No: unchanged by this release and stated in the guides; a separate task if wanted. | ruled 2026-12-17: unchanged in this release |

Ruled since the last list: 64 (merge main now, again when W1 lands), 65 (the side branch stays untouched; the range is remade on a new branch), 51 (A, as built: the controller is pushed at once in person with the waited time shown; telling the owner too is a later addition), 63 (ordinary, as built: carrying needs a signed-in device), 62 (a comment on #2803, no new issue), 61 (the lead's pick: issue #2820, no change to that test in this pull request), 58 (the lead's pick: no Resume control; line 149 stays), 59 (the lead's pick; such a session's questions reach Needs you and push as for any session), 60 (the lead's pick; the lift refusal for such a session says what is true and what the owner can do), 56 (the lead's pick, with three conditions: shown in Needs you at once while the dashboard is open; pushed at once when quiet hours end; the waited time shown), 57 (the lead's pick; the strip says in plain words that nothing is answered while paused), 43 (the lead's pick, refined: where memory is on now or was used before), 47 (yes), 39, 45, 48, 49 and 50 (the lead's picks), 46 (build it), and a signed-in device for allowing a force-push or a merge on a carried session (build it).

## Wording awaiting a ruling

Lines not marked `[!]` are approved as listed (liaison, 2026-12-15); the marked ones are with the owner.

`[!]` marks a line that states a price, a promise, a limit, what happens to a
person's data or code, or a new feature name. Approved lines are not listed.
The C1a lines are in [c1a-wording.md](c1a-wording.md), all `[!]` ones awaiting
a ruling.

### Owner request

1. `[!]` Guide: "When it cannot run as a carried session, its launch, wake or resume leaves it open with no sandbox and shows it on its owner's Needs you, where the owner may start it once as an ordinary session with their GitHub login (Start with my GitHub login) or keep it stopped (Keep it stopped). The request is pushed when it is raised and once more 30 minutes later."
2. `[!]` Guide: "starts as an ordinary session only when its owner allows it."
3. `[!]` Refusal to anyone but the owner: "answering this needs <owner>, whose GitHub login it uses"
4. `[!]` Reason words, `ask_first`: "this session is set to ask you first"
5. `[!]` Reason words, `taken_over`: "you took this session over"
97. `[!]` Refusal: "run.input.respond: only you can answer a request to start a carried session, from the Cloudfield app or the cloudfield CLI on a signed-in device"
98. `[!]` Start request after an allowed start failed: "Start <session> as an ordinary session, with your GitHub login? It cannot start as a carried session: <reason>. The start you allowed before failed: <error>."
99. `[!]` Guide: "An allowed start counts once: when it fails, such as on the checkout reset, the next start asks again, and that request ends with `The start you allowed before failed:` and the error."
110. `[!]` Refusal: "run.input.respond: only you can allow a carried session's force push, from the Cloudfield app or the cloudfield CLI on a signed-in device"
111. `[!]` Refusal: "run.input.respond: only you can allow a carried session's merge, from the Cloudfield app or the cloudfield CLI on a signed-in device"

### Work strip

6. `[!]` "Carried by your Assistant: answers routine questions and one-time permissions · cannot merge"
7. `[!]` "Carried by your Assistant: answers only with this session's own default · cannot merge · <reason words>"
8. `[!]` "Carried by your Assistant · may merge"
9. `[!]` "Your Assistant asks you first on this one"
10. `[!]` "You took this over. Your Assistant does nothing here."
11. `[!]` "Not carried: started before you set up your Assistant"
12. `[!]` Buttons: "Ask me first on this one", "Let it answer", "Take over", "Carry it again", "Carry this one", "Let this one merge"
13. `[!]` Reason words for a tree carried after it started: "it was already running when you carried it"
14. Refusal of adopt: "session <id> is not a live session of yours that nobody carries"

### What agents read of a carried session

15. `[!]` Without a name: "Only the owner and this session's own sessions' agents can read what a carried session writes."
16. `[!]` Title an agent outside the tree reads, without a name: "Its owner's carried session"
17. `[!]` Guide paragraph, as it will read after the approved changes:
    "Every person on the team reads what a carried session writes, as with any session. An agent reads it only as its tree's: your Assistant, your connector, or a session of the tree. Any other agent reads this in its place: "Only <your name> and this session's own sessions' agents can read what a carried session writes." That covers another member's session, Assistant or connector. It covers the session's reports, status, the titles it sets, the tasks it gives subsessions, its questions, requests, mail and transcripts. It holds after the tree stops being carried. After a handoff the new owner reads that text in person; only the first owner's agents read it. An agent that uses your teammate's signed-in CLI on their own machine reads as that teammate. In the API the field holds the line and a `<field>_redacted` flag beside it is `true`. That agent's search skips the words, and its live streams are refused. A carried session writes no team memory note or knowledge item."
84. `[!]` Guide, after the reader paragraph: "It also covers what the session wrote before its tree was carried."

### Home view and instructions

18. `[!]` Detail line: "Account: <display name>"
19. `[!]` `agent_forge_login` reason words: "its agent's login holds a GitHub, GitLab or Bitbucket token"
20. `[!]` Broker refusal: "session <id> runs as a carried session, which holds no omp login"
21. `[!]` Timeline note: "Left out of the copy of your instructions in this carried session's home: ~/<path> (<why>)", naming up to 20 paths and ending "; and N more."
22. `[!]` Why, one of: "a symlink or a file of another kind, not followed"; "could not be read"; "not a regular file"; "it has a second name" (lead proposes "it is hard-linked under another name"); "its text runs a shell command when loaded"; "read in part: the copy reads at most 4096 entries"; "not read: the copy reads at most 4096 entries"
23. `[!]` "developer_instructions in ~/.codex/config.toml (its file is larger than 1 MiB)"
24. `[!]` "developer_instructions in ~/.codex/config.toml (over the 128 KiB limit of a command-line argument)"
25. `[!]` Guide: "What another session of yours writes into your login files is visible to a carried session. The copy of your instructions is made as the session starts, so an edit reaches it at its next start."
26. `[!]` Guide: "~/.gemini/settings.json holding only security.auth.selectedType from the account's settings, the owner's on a shared account;"

### Setup and How I work

27. `[!]` Section name: "How I work"
28. `[!]` Opening: "I answer your sessions' routine questions and allow or deny a tool's one-time permission, then tell you what I did. I always bring you anything your users will see, anything that can't be undone, new spending, and work that is stuck. Teammates' work, sign-ins and access stay with you."
29. `[!]` Level names: "Carry it end to end" (tag "Default"), "Keep work moving", "Answer the routine", "Ask me everything"
30. `[!]` Carry it end to end: "Answer routine questions now. Keep work moving, open pull requests and close finished sessions as each is switched on here."
31. `[!]` Keep work moving: "Answer routine questions now. Message, relaunch and open pull requests once that is switched on here."
32. `[!]` Answer the routine: "Answer your sessions' questions when a listed option fits; allow or deny a tool's permission once."
33. `[!]` Ask me everything: "Answer nothing myself. I prepare a pick for each question and bring it to you."
34. `[!]` "When more is switched on here, I ask you once before I use it, the first time it would matter."
35. `[!]` "Migrations, dependencies and CI are checked against each session's changed files. Anything else I judge from what I read, and I can miss it."
36. `[!]` "Up to <n> answers a day for each session's work; past that, questions come to you."
37. `[!]` "<n> sessions you started before now stay with you." with the button "Carry these too"
38. `[!]` Examples: "A session asks which flag name to use → I answer it." and "A session asks to run a command once → I allow or deny it once.", each with "→ comes to you, with my pick."
39. `[!]` "Until you choose, I work as <level>. Change this any time in Settings → Assistant → How I work."
40. `[!]` "Using the defaults: <level>. I'll show these questions once more next time."
41. `[!]` "<server error>. Nothing changed: I prepare a pick for each question and bring it to you." with "Try again"
42. `[!]` Card: "New: I can answer your sessions' routine questions while you are away." and "Nothing changes until you save."
43. `[!]` Cap reason: "Your team allows up to <L1> in <a> and <b> (set by <X>, <date>); up to <L2> in <c> (set by <Y>, <date>)." Names are cut at three with "and N more".
44. `[!]` Cap reason, some workspaces: "Your team allows up to <L> in <web>; I work at that there."
45. `[!]` Tag on a level above the limit: "Team limit: <level>"
46. `[!]` Level row when capped everywhere: "Saved: <X> · Applies: <Y>, the most your team allows"
47. `[!]` Workspace lines: "<workspace>: paused", "<workspace>: revoked", "<workspace>: not applied yet", "<workspace>: <level>, the most your team allows there"
48. `[!]` Row label: "Ordinary sessions"
49. `[!]` "Could not check whether sessions with <agent> start as carried sessions: <error>"
50. `[!]` Conflict when only the level moved: "Your level changed to <level> since this opened. Check the answers and save again."
51. `[!]` "The Assistant is off. What you save here applies once you turn it on."
52. `[!]` Guide: "A level above your team's limit in every workspace stays a choice, tagged with the most any workspace allows. It is saved, and in each workspace the Assistant works at that workspace's limit."
53. `[!]` Guide: "The setup questions and an **Ordinary sessions** row in Settings say which of your agents start sessions as ordinary sessions, with your GitHub login, rather than carried sessions, and why. They check your launch-default agent and then each agent you have a login for, five agents at most, and only the agent and its login; a reason that comes from a repository, such as Git LFS, shows when a session starts there."
54. `[!]` Option help: "after a member's setup, let their assistant answer their own sessions' routine questions and allow or deny a tool's permission once"
55. `[!]` `docs/install.md` row for `assistant-carry-answers`: "Let each member's Assistant answer their own sessions' routine questions and allow or deny a tool's permission once, after the member's setup. Off, every question comes to the person with the Assistant's pick, and the setup questions are not shown."

### Levels, caps and Pause (methods and CLI)

56. `[!]` "<method>: lifting a limit on Assistants needs the Cloudfield app or CLI on a signed-in device"
57. `[!]` "give level or capabilities, not both"
58. `[!]` "unknown level <x>; levels are ask_everything, answer_routine, keep_moving, carry"
59. `[!]` "give workspace_id or server, not both"
60. `[!]` "store: apply level: store: conflict: the level is at version <n>"
61. `[!]` Usage: "cloudfield grant ceiling [--workspace <name>] [--set <capability>[,...] | --level <level>]", "cloudfield grant pause [--workspace <name> | --server]", and the same for resume
62. `[!]` `--level`: "cap every Assistant in the workspace at a level: ask_everything, answer_routine, keep_moving or carry; workspace admins only"
63. `[!]` `--workspace`: "every Assistant in this workspace; workspace admins only"; `--server`: "every Assistant on the server; super admins only"
64. `[!]` "give --set or --level, not both"
65. `[!]` Show: "level      carry (v3, setup 2026-12-20) effective answer_routine (capped)"
66. `[!]` Show: "ceiling    v4 answer_routine (by <member id> 2026-12-20) answer.permissions, answer.questions, observe"
67. `[!]` Show: "paused     workspace <id> since 2026-12-20 10:02 by <member id> via dashboard"
68. `[!]` Pause: "paused workspace <id> since <time> by <member id> via cli: nothing is done alone until it is resumed"; resume: "resumed: the Assistants' grants apply again" or "not paused"

### Kept checkout after a carried sandbox

71. `[!]` Timeline note: "Removed from this session's git settings after its carried sandbox: <keys and paths>; and N more."
72. `[!]` In that note: ".lfsconfig in the work tree differs from the base commit"
73. `[!]` Guide: "The first start of a session as an ordinary session after a carried sandbox gives each checkout it keeps the `.git/config` a new checkout of the session gets [...] Nothing a carried session wrote there runs, or decides where git sends your credentials, in the ordinary session. A timeline note names the keys and paths removed, never their values." The whole paragraph is in `docs/security.md` on `cloudfield/c1b-home-view`; its list of what is removed will change with the round's fixes.
74. Error: "guest: set up checkouts: the VM's helper did not reset the git settings of checkout <key>"

78. `[!]` Reset note, submodule: "Submodule '<path>' was moved to '<to>' with any uncommitted work in it; git submodule update --init '<path>' checks it out again." (<to> is .git/cloudfield-set-aside-<16 hex>/<k>)
79. `[!]` Reset note, repository: "'<path>' was moved to '<to>'; mv '<to>' '<path>' puts it back."
79a. `[!]` Reset note, submodule commits: "The commits of this checkout's submodules in .git/modules were moved to '<to>'; mv '<to>' .git/modules puts them back."
79b. Reset note, a name that cannot go in a command: "<quoted name> was moved to '<to>'; its name cannot go in a command line here, so move it back by hand."
79c. `[!]` Reset note, once after them: "What was set aside keeps the git settings and hooks the carried session wrote; read them before you use it."
80. Reset note: "An earlier record in .git/cloudfield-reset-plan could not be read and was dropped."
81. `[!]` Guide: "A failed reset fails the start with its error; the next start runs the reset again, and its note also names what the failed attempt removed and set aside."
81a. `[!]` Error: "the work tree holds more than 1048576 files and directories, the most a reset after a carried sandbox reads; the session stays stopped. Start a new session from its branch; work that was not pushed stays in this session's checkout"
81b. `[!]` Guide: "A work tree of more than 1,048,576 files and directories fails the reset and the start with an error saying so, and the session stays stopped: start a new session from its branch. Work that was not pushed stays in the stopped session's checkout."
82. `[!]` Guide, Codex in a carried session: "They reach Codex only in its launch's `developer_instructions` setting; each start removes the session's own `~/.codex/config.toml`, so what Codex saves there lasts until the next start."
83. Guide, instructions table, Codex row: "In a carried session this setting alone carries them, after the same screen as an instruction file; the session's own `~/.codex/config.toml` holds none."
93. `[!]` Guide, carried home list: "its agent's login files, written back to your home, so a token refresh is kept. The exceptions are files that a later session's agent reads as its environment, or that can name a command: Gemini's `~/.gemini/.env` is read-only, so a carried session cannot change it. Pi's `~/.pi/agent/auth.json` is a copy made at each start, so a token refresh in a carried Pi session does not reach your home, and you may need to sign in to Pi again. opencode's `~/.local/share/opencode/auth.json` is a copy made at each start, so a token refresh in a carried opencode session does not reach your home, and you may need to sign in to opencode again."

### Agent settings at the reset (ASK 46, about a person's files)

100. `[!]` Note: "Agent settings file '<path>', new or changed since the base commit, was moved to '<to>'; mv '<to>' '<path>' puts it back."
101. `[!]` Note: "Agent settings folder '<path>' held more than 32 files new or changed since the base commit and was moved whole to '<to>'; mv '<to>' '<path>' puts it back."
102. `[!]` Note, a name that cannot go in a command: "Agent settings file "<name>", new or changed since the base commit, was moved to '<to>'; its name cannot go in a command line here, so move it back by hand."
103. `[!]` Note, once after the moved lines: "The agent settings set aside can run commands or change what the agent may do; read them before you put them back."
104. `[!]` Note: "Changed since the base commit and left in place: <a>, <b>, <c> and <N> more."
105. `[!]` Note, right after it: "Instruction files such as AGENTS.md and CLAUDE.md and the repository's scripts are not checked; read these changes before the agent acts on them."
106. `[!]` Guide: "Each agent settings file in the work tree that is new or differs from the base commit is moved under the same folder: the files a supported agent reads as the project's settings and that can run a command, load a tool, MCP server or code, or change what the agent may do without asking, and the files in the folders it reads so", followed by the list of files for each agent (Claude Code, Codex, Gemini, opencode, Copilot, omp, Pi, Antigravity; Cursor: none).
107. `[!]` Guide: "A file the base commit holds unchanged stays. A symlink is moved as the link and never followed. A settings folder with more than 32 new or changed files is moved whole. The note gives, for each, the command that puts it back, `mv <to> <path>`; the agent settings set aside can run commands or change what the agent may do, so read them before you put them back."
108. `[!]` Guide: "The note then names every other path changed since the base commit, tracked or not, up to 50 and then how many more, and says that instruction files such as `AGENTS.md` and `CLAUDE.md` and the repository's scripts are not checked: read those changes before the agent acts on them."
109. `[!]` Guide, replacing the sentence that begins "Nothing a carried session wrote there runs": "No git setting or hook, and none of the agent settings files above, that a carried session wrote there runs, or decides where git sends your credentials, in the ordinary session."
112. `[!]` Note, Gemini session only: "'.env', new or changed since the base commit, was moved to '<to>' because Gemini loads it as the session's environment; mv '<to>' '.env' puts it back."
113. `[!]` Guide, Gemini item of the settings list, added: "and, when the session's agent is Gemini, a `.env` at the top of the work tree, which Gemini loads as the session's environment. For any other agent that `.env` stays and is named with the other changed files."
114. `[!]` Note: "Agent settings link '<path>', unchanged, points to a path new or changed since the base commit and was moved to '<to>'; mv '<to>' '<path>' puts it back."
115. `[!]` Note, replacing line 104: "Changed or deleted since the base commit and not moved: <a>, <b>, <c> and <N> more."
116. Note prefix when a session has more than one checkout: "In <path>: "
117. `[!]` Guide, settings list: opencode gains the folders `.opencode/agent/`, `agents/`, `command/`, `commands/`, `mode/`, `modes/`, `plugin/`, `plugins/`, `skills/`, `tools/` and `.opencode/package.json`; Cursor reads `.cursor/cli.json`, `.cursor/mcp.json` and `.cursor/hooks.json`; Codex gains `.codex/agents/`; Claude Code gains `.claude/skills/` in any folder of the work tree.

### Work strip and start request, added
118. `[!]` Strip: "Carried, but your Assistant is paused" (the owner's own Pause only)
119. `[!]` Strip suffix on every line of a tree with subsessions: "· with 1 subsession" / "· with N subsessions"
120. `[!]` Guide: "The buttons beside the line, below it on a phone, change it for the whole tree" and "Only you see it."
121. `[!]` Request title and push body: "Start <session title> as an ordinary session, with your GitHub login? It cannot start as a carried session: <reason words>."
122. `[!]` Appended after an allowed start failed: "The start you allowed before failed: <error, screened for secrets, 300 characters at most>."
123. `[!]` Answers: "Start with my GitHub login" / "Keep it stopped"; on the push the first reads "Start with my GitHub login…" and opens the app
124. Push after an answer from the notification: "Keep it stopped: <body>"; when refused "Not decided: <server error>"
125. `[!]` The start request is pushed at once, marked urgent, and once more 30 minutes later while it waits.
126. `[!]` Strip button while a tree may merge: "Stop merging"
127. `[!]` Item label for a start request, in place of "Permission requested": "Start request · Waiting 25m"
128. `[!]` Line 118 gains the merge part: "Carried, but your Assistant is paused · cannot merge" / "… · may merge"
129. Strip error (approved by the liaison): "Could not <button label>: <server error unchanged>", for example "Could not take over: assistant.carry.set: …"
130. `[!]` Line 121 with the title quoted: "Start “<session title>” as an ordinary session, with your GitHub login? …"
131. `[!]` Paused line, how to resume (ASK 52 ruled: no button): "Carried, but your Assistant is paused · cannot merge · resume it with cloudfield grant resume"; on a phone the last part may sit on its own line as "Resume it with cloudfield grant resume"
132. `[!]` Note, when the base commit cannot be checked in the checkout: "The base commit could not be read whole from this checkout, so every agent settings file in the work tree was moved aside and no other change is named; compare the work tree with the base commit before the agent acts on it."
133. `[!]` Refusal when a member who has not set up the Assistant tries to carry a session: "assistant.carry.adopt: set up your Assistant first"
134. `[!]` Strip, buttons disabled on a device with no sign-in: "Change this from the Cloudfield app or the cloudfield CLI on a signed-in device"
135. `[!]` Strip, buttons disabled while another member controls the session: "<Name> controls this session now"
136. Strip, after a change whose result is not known: "Not known until this session is read again" with the button "Read again"
137. Strip errors: "<Button> went through, but reading this session again failed: <error>" and "Could not read this session again: <error>"
138. `[!]` Every restore line now reads "mv -- '<to>' '<path>'"; a path that starts with a dash is written "./-…" (lines 100, 101, 112, 114 change the same way)
139. `[!]` Note beyond 100 restore lines for one checkout: "<N> more entries were moved aside; the command that puts each back is in '.git/cloudfield-set-aside-<hex>/restore-lines.txt'."
140. First line of that file: "# The commands that put back what the reset after a carried sandbox set aside; run them at the top of the work tree."
141. In that file, for a name with no safe command: "# <quoted name> cannot go in a command line; move it back by hand from '<to>'."
142. Line 115's names are each quoted, as in the restore lines.
143. Guide: setup is the first save with "Use defaults for now", your answers or "Keep current settings"; a later save does not move it (so which sessions read "started before you set up your Assistant" does not change).
144. `[!]` (build as written) Refusal: "carry.lift: only you can allow merging, from the Cloudfield app or the cloudfield CLI on a signed-in device"
145. `[!]` Refusal when a set-up member changes the mode of a session that is not carried: "assistant.carry.set: your Assistant does not carry this session; Carry this one carries a session you started before setup"
146. (approved) Refusal with no setup, same words as line 133 under the other method: "assistant.carry.set: set up your Assistant first"
147. `[!]` Guide (a limit): a git call of the reset that does not finish within two minutes fails the start with "git <args> did not finish within 2m0s", except a call reading the base commit, which then counts as a base that could not be read whole (line 132).
148. Guide: "The submodules the index lists count only when the base commit cannot be read whole. A file or symlink where the base commit holds a submodule counts as changed."
149. (approved; the app's place to resume named first if one exists) Paused line (ASK 57 condition), replaces 131: "Carried, but your Assistant is paused: it answers nothing · cannot merge · resume it with cloudfield grant resume"; on a phone the last part may sit on its own line as "Resume it with cloudfield grant resume"
150. (approved) Guide, by the push line: "a tap on the push, or its Start with my GitHub login, opens the request on Needs you."
151. (approved) Guide (ASK 56): "While the dashboard is open, Needs you shows it at once and the push waits until you leave; in your quiet hours the push waits until they end."

### Card sentences when a level grant does not answer alone (liaison's condition on the level-grant fix)

The card and its push ("<card summary>. <sentence>") name the reason.

152. (approved) Option off: "Your Assistant does not answer alone on this server yet."
153. (approved) Withheld: "I can do this alone once you say so."
154. (approved) Level: "Your level is <level name>, so this one is yours."
155. (approved) Level not applied in this workspace yet: "Your level is not applied in this workspace yet; it applies from the next session you start here."
156. (approved) Workspace cap (both paths): "This workspace's admin capped Assistants at <level name>, so this one is yours."
157. (approved) Paused: "Your Assistant is paused." / "Assistants are paused in <workspace>." / "Assistants are paused on this server."
158. (approved) Not the person's own session: "This session is not yours, so I never answer for it."
159. (approved) Controlled by another: "<name> controls this session, so it is theirs to answer."
160. (approved) Person-only or floor class: "This one is yours: <class words>."
161. (approved) Fallback: "On this session your Assistant can only pick the session's own default answer."
162. (approved) "This needs an answer in words." / "None of its options fits."
163. (approved) Bring class: "<Class names>, so it's yours."
164. (approved) Outside text read before: "I read text from outside your team before this, so I ask."
165. (approved) "I'm not sure: <reason>" / "The session asked this again after my answer, so it's yours now."
166. (approved; on the owner's page) Over budget: "I've answered as many of this session's needs today as I may, so this one is yours."
167. (approved with the liaison's condition, now met: fixed words only) "I couldn't check this: a fact it depends on could not be read."
168. (approved) "This one is yours: it is not a carried session." / "This one is yours: this session is set to ask you first." / "This one is yours: you took this session over."
169. (approved) Any reason with no sentence of its own: "Your Assistant asks you about this one."

### Levels and setup (whole-release read fixes)

170. Settings, on a page with no signed-in device: "Raising your level needs the Cloudfield app or CLI on a signed-in device."
171. Refusal: "<method>: carrying is not switched on on this server (assistant-carry-answers)" (reading or setting a level, pausing a workspace or the server)
172. Refusal: "assistant.level.set: set up your Assistant first"
173. Refusal: "assistant.level.set: changing what the Assistant may do without asking needs the Cloudfield app or CLI on a signed-in device"
174. (approved; on the owner's page) Guide, replaces "Closing it or Use defaults for now keeps Carry it end to end, ...": "Closing it sets no level. Use defaults for now sets Carry it end to end, or the most your team allows where it caps that everywhere. Either way it shows once more on your next visit."
175. (approved) Guide: "A grant your level wrote answers a question alone only when the checks of carried sessions pass that answer as it would run. Otherwise the question waits on a card that says why; neither an approval rule nor auto-approval passes that card. A grant you set by capabilities is not checked this way."
176. (approved) Guide, the cap: a cap "brings it down to the highest level whose whole set the cap allows"; with carrying off "a grant a level wrote passes nothing" and "Grants you set by capabilities still hold".
177. (approved) Guide: "... and one where you set a grant by capabilities keeps it."
178. Guide, replaces "or resuming needs the Cloudfield app or CLI": "or lifting a workspace or server Pause needs the Cloudfield app or CLI"
179. (approved) Install guide, option row, added: "reading or setting a level or a workspace or server Pause is refused, and a grant a level wrote passes nothing."
180. (approved) Guide, a workspace reached after the level was saved: "...when you save it, and in a workspace you reach later at your next session there."

### Option turned off, and sessions not launched in person (ASK 59, ASK 60)

181. (approved) Strip line, owner only, option off, on a session that started as a carried one; no control: "This session started as a carried session and still runs as one. Its merges come to you as requests on Needs you."
182. (approved) Refusal, replaces "lift: session <id> is not a carried session" for such a session only: "lift: session <id> started as a carried session and still runs as one, but it is not carried now, so it cannot be allowed to merge by itself; allow each of its merge requests on Needs you, from the Cloudfield app or the cloudfield CLI on a signed-in device"
183. (approved) Strip line with the Carry button, on a session of the owner started after setup and not carried (a connector, a schedule): "Not carried: it started as an ordinary session"
184. (approved; 184 split in two at "while") Guide, for line 183: "`Not carried: it started as an ordinary session`, on a live session you started after that setup without it being carried, such as one a connector started, while your sessions in its workspace are carried now: your level is saved, your Assistant is on and your grant there answers questions"
185. (approved; 184 split in two at "while") Guide, for lines 181 and 182: "With the option off, a session that started as a carried session keeps running as one. Its line reads `This session started as a carried session and still runs as one. Its merges come to you as requests on Needs you.`, with no buttons, and `cloudfield session lift` is refused with `started as a carried session and still runs as one, but it is not carried now`."
186. (replaced by 190) Security guide, which launches are carried (ASK 59, ASK 63): "A session you launch yourself, from the Cloudfield app, the `cloudfield` CLI on a signed-in device or the server's dashboard on your tailnet, is carried when you have set an Assistant level, your Assistant is on and it may answer questions in that workspace, also when it waited for room and those still hold when it starts. A session started by the `cloudfield` CLI signed in by your tailnet login alone, by a connector or by a template's schedule is not."

### Wiring round (start request answers without a device, launches carried, CI fallback)

187. (approved; on the owner's page) Refusal, replaces "only you can answer a request to start a carried session, ...": "run.input.respond: only you can start this session with your GitHub login, from the Cloudfield app or the cloudfield CLI on a signed-in device"
188. (approved; on the owner's page) Card line under a disabled "Start with my GitHub login" on the server's dashboard: "Starting it needs the Cloudfield app or CLI on a signed-in device."
189. (approved; on the owner's page) Refusal for a carried session in CI fallback: "lift: session <id> runs as a carried session, but <reason>, so it cannot be allowed to merge by itself; allow each of its merge requests on Needs you, from the Cloudfield app or the cloudfield CLI on a signed-in device", where <reason> is one of "GitHub Actions can write to the repository" / "the workflow files cannot be read" / "GitHub did not say whether Actions can write"
190. (approved; on the owner's page) Security guide, replaces 186: "A session you launch yourself, from the Cloudfield app, the `cloudfield` CLI on a signed-in device or the server's dashboard on your tailnet, is carried when you have set an Assistant level, your Assistant is on and it may answer questions in that workspace, also when it waited for room and those still hold when it starts, as is one you start by hand from a template. A session started by the `cloudfield` CLI signed in by your tailnet login alone, by a connector or by a template's schedule is not."
191. (approved; on the owner's page) Security guide, replaces 150 and 151: "The request is pushed when it is raised and once more 30 minutes later. Keep it stopped on the push answers it there; a tap opens the request on Needs you. Starting it needs the Cloudfield app or the `cloudfield` CLI on a signed-in device, so the server's dashboard shows Start with my GitHub login disabled; Keep it stopped works anywhere. Needs you shows the request at once; while you use a dashboard, the push waits until you have left every dashboard alone for a minute, and in your quiet hours until they end."
192. (approved; on the owner's page) Lift refusal for a carried session that runs as an ordinary session for a recorded reason: "lift: session %s is carried but runs as an ordinary session, with your GitHub login, because %s; it merges with that login, so there is nothing to allow". The second part is the server's recorded reason, such as "GitHub Actions can write to the repository".
193. (approved; on the owner's page) Security guide, replaces the second sentence of 191: "Where the browser shows a notification's buttons, Keep it stopped on the push answers it there; in Safari and the Android app, tap the push to open the request on Needs you."
194. (approved; on the owner's page) Assistant guide, the paragraph on turns the Assistant starts itself: "While a workspace or the server is paused (`cfd grant pause --workspace` or `--server`), a turn records no pick for a session there."
195. (approved; on the owner's page) Strip of an ordinary session, under "Carry this one": "Your Assistant answers this session's questions and it cannot merge until you allow it; from its next start it runs in a restricted sandbox."
196. (approved; on the owner's page) Card, a fact changed while it was read, with the server's own fixed name for the fact: "I couldn't check this: {name} changed while I read it."
197. (approved; on the owner's page) Card, a fact could not be read, replacing the general sentence of 167 where the fact is known: "I couldn't check this: {name} could not be read." The names: the question, the session, this session's carried state, your Assistant level, your grant, your ceiling, the accepted steps, your Pause, the workspace's Pause, the server's Pause.
198. (approved 2026-12-17) Strip, a carried session that runs with its owner's GitHub login: "Carried by your Assistant: answers only with this session's own default · runs with your GitHub login · {reason}"; while paused: "Carried, but your Assistant is paused: it answers nothing · runs with your GitHub login". "cannot merge" stays on the lines of a session in the restricted sandbox.
199. (approved 2026-12-17) Strip, by the Pause that holds: your own as in the guide; a workspace Pause: "Carried, but Assistants are paused in this workspace: it answers nothing · a workspace admin resumes them with cloudfield grant resume --workspace {name}"; a server Pause: "Carried, but Assistants are paused on this server: it answers nothing · the server admin resumes them with cloudfield grant resume --server".

### Setup, added since

75. `[!]` Refusal: "assistant.setup.save: this server does not check Ask me first rules, so none can be saved"
76. `[!]` Guide, end of the setup sentence: "and, where it checks your rules, what it always asks you first"
77. Buttons: "All rules", "Cancel"
85. Setup chip for a kept restriction: "Restriction kept · Review or lift in Rules" (the last five words are the link)
86. Guide: "A topic whose rule you forgot but kept as a restriction stays ticked, with `Restriction kept · Review or lift in Rules`; lift it there."
87. `[!]` Setup conflict: "Your rules changed in Settings > Rules since this opened. Check the answers and save again."
88. Setup chip for a topic whose rule was edited: "Edited in Rules · Open Rules"
89. `[!]` Note under the question while memory is off: "The Assistant's memory is off on this server, so these answers stay as they are."
90. `[!]` Refusal: "assistant.setup.save: the Assistant's memory is not switched on on this server"
91. `[!]` Guide: "A save that keeps your level leaves your workspace grants as they are."
92. Guide: one new paragraph in docs/assistant.md on `cloudfield/c1b-setup` on how the answers follow Settings > Rules (on, off, kept, edited, conflict, memory off); it replaces line 86.
94. `[!]` Server log and server.info: "assistant-carry-answers is on but does not take effect. assistant-memory is off and no rule or memory was ever saved on this server, so no Ask me first rule would be checked; turn assistant-memory on to use it."
95. `[!]` Install guide, end of the assistant-carry-answers row: "It takes effect only on a server that checks Ask me first rules, where `assistant-memory` is on or was used before: a rule or memory was saved. With `assistant-memory` off and nothing ever saved, it works as off, and the server log at start and `server.info` (`carry_answers_note`) say so."
96. `[!]` Guide, replacing line 76: "...how much the Assistant does without asking and what it always asks you first, checked against your rules. The option takes effect only on a server that checks rules." Line 75 (the refusal) is removed with its code.

### Held push

69. `[!]` Held-push reasons: "this request is not one your Assistant answers" and "your Assistant cannot answer here yet"
70. `[!]` A push for a question the Assistant may answer is held for 5 minutes, 15 at most.
200. (approved 2026-12-17) Guide, coordination, message fields: "A relayed watch notice or a session wait's wake adds `source_run_id`, the session it is about, while that session exists."
201. (approved 2026-12-17) Guide, coordination, after the history sentence: "Deleting the session a notice is about deletes the notice only where that session ran as a carried session."
202. (approved 2026-12-17) Guide, security, carried sessions: "...your Assistant is on and it may answer questions in that workspace under the workspace's cap, also when..."
203. (approved 2026-12-17) Guide, security, carried sessions: "A session already carried stays carried when a workspace admin caps Assistants there, as under a Pause, and each of its questions waits on a card."
199 as built (approved 2026-12-17; replaces the pick above): the workspace and server lines keep "· cannot merge" or "· runs with your GitHub login" before the resume part; the server line reads "a super admin resumes them with cloudfield grant resume --server"; with several Pauses the state words come from the first that holds (own, workspace, server), then one resume part per Pause.
204. (approved 2026-12-17; replaces 195) Under Carry this one on an ordinary session: "Until its next start it runs with your GitHub login and your Assistant answers only with this session's own default; from its next start it runs in a restricted sandbox and cannot merge until you allow it."
205. (approved 2026-12-17) Guide, security, state disk paragraph: "A carried session's starts have a state disk of their own, `<data dir>/scheduler/vm-databases/<session id>.carried/disk.img`, which goes when the carried session's sandbox does; an ordinary start never mounts it, and a carried start never mounts the ordinary one."
206. (approved 2026-12-17) Guide, assistant, after "A grant you set by capabilities is not checked this way.": "In a session tree you took over or set to ask first, no grant answers alone, whichever wrote it: the question waits on a card that says `This one is yours: you took this session over.` or `This one is yours: this session is set to ask you first.`"
207. (approved 2026-12-17) Strip, a workspace Pause on a workspace the session reaches that is not its own: "Carried, but Assistants are paused in the workspace {name}: it answers nothing ..." with the rest of line 199; its own workspace reads "in this workspace" as in 199.
208. (approved 2026-12-18) Refusal of Carry this one on a session that continues a branch or pull request: "a carried session can push only its own new branch; this session continues <branch>: finish it here, or start a new session on a new branch to carry". Guide, assistant, beside the launch rule: "A session that continues a branch or pull request cannot be carried usefully: it can push only its backup branch. Take it over to push the branch."
209. (approved 2026-12-18) Drive card of a carried session in the restricted sandbox, in place of "Runs with: <launcher>'s Cloudfield home and git identity": "Runs with: this session's restricted sandbox, without the owner's GitHub login". One form for every reader; the label stays "Runs with".
