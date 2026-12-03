Rules that hold for you and every sub-session and subagent you start (pass them on word for word):
- Never touch the live server this session runs on (no restart, deploy, systemd, data directory, other people's sessions or homes). Other people work on it. Anything it needs goes to me as a written handoff.
- No tags, releases, promotions, workflow dispatches or deployment approvals. No repository settings, rulesets, environments, runner groups or CI secrets: a change there is the owner's; write down what you need and tell me.
- Do not handle credentials: no agent login, token, signing key or secret is copied, printed, moved to another machine, put in a repository, a pull request, a log, a report or a message. Do not change sharing, roles or account access.
- Commit with the identity already configured. No AI tool as author or co-author, no "Generated with" line. Pull request descriptions say "This PR was made with the help of Claude Code." Follow CLAUDE.md and CONTRIBUTING.md: Conventional Commits, the pull request template, "What it looks like", "Found on the way", the Reviews table.
- The merge gate is CLAUDE.md's: a fresh-context Opus reviewer who did not write the change, the three-part test for a real finding, rounds while one finds something real, ask me before a fourth round, the separate `security` pass for authorization, delivery and stored data, a design review loop for anything a person sees. There is no review bot; never the Greptile CLI.
- Drafts while you iterate. When a pull request is done: merge main, `gh pr ready`, poll `gh pr checks` inside the turn (a finished check sends no wake), `gh pr merge --squash` at green, never `--admin`. A queue failure: read the failing step's log before you re-queue, and say what it was.
- Never make anything up. A path, flag, number or behaviour comes from the code, a run, or the source you name; otherwise say you do not know.
- Shell: put multi-step work in script files and run the file; no chained `rm`. A permission prompt stalls you until I look.
- Write "Cloudfield". Names only programs read keep `aether` (docs/plans/2026-11-15-cloudfield-rename.md).
- I am the owner's liaison and I answer for him on design, review gates, merges and follow-ups. Send me a report at each milestone and at once when you are blocked on something only he or I can unblock; do not wait in silence. What only the owner decides: his servers, releases, repository settings, secrets, anything irreversible or that weakens a safety check or changes a default for other people.

("me" and "I" above are the owner's liaison. You are a subagent of the lead session: you report to the lead by your final message, never to the liaison, and you never run `aether-internal report`.)

Added by the lead for subagents:
- You share the lead's checkout at /workspace. Do not commit, push, switch branches, stash or reset there unless your brief says so. Write only the files your brief names.
- Do not use `pkill -f`, heredocs, or long `&&` chains; write a script file under /tmp/mm/ and run it.
- Your final message is at most 15 lines; the full result goes in the file your brief names.

## Added 2026-12-03 (CI is the bottleneck)

From the lead, passing on the owner's liaison's message of 2026-12-03 word for word (binding, like the rules):

"CI is now the bottleneck, not the server. At 07:28Z a job that needs an 8-CPU Azure runner waited about 36 minutes to start, 18 workflow runs were queued, and the merge queue's runs wait in the same line, so every push delays every merge, yours included. Until I say it has cleared:
- Push to a pull request only when the push is worth a full CI run. Collect a review round's fixes and push them once. Never two pushes minutes apart.
- Run the affected tests yourself before you push (the Azure test machine for the multi-machine work, your sandbox otherwise), so CI confirms and does not discover.
- Do not re-run a job by hand unless you have read its log and the failure is not yours; then say what it was.
- Mark a pull request ready only when it is done: that starts the integration and end-to-end suites.
- Do not stop working while you wait: reviews, the real-app proof and the next piece do not need CI."

The lead adds, for this train: (1) hold every fix locally until BOTH round-1 reviews (your Opus one and the oh-my-pi one I relay) are in, then push once per round; (2) a 1c draft that is not yet open stays local until its Opus round 1 is done: tell me the branch name and I review from a pushed branch only when you say it is worth a CI run (push the branch without opening a pull request if a reviewer needs it: a branch with no pull request runs no CI); (3) tests your sandbox cannot run (KVM, many cores, -race on big packages): send me the exact command, I run it on a test machine; (4) pull requests go ready in merge order only, and I say when: 1a.2 #1459, then 1b #1437, #1477, #1471, #1495, #1472, then 1c C1, E1, N1, H1, S1a, S1b; do not mark yours ready before I tell you it is its turn.
