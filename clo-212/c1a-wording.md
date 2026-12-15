# C1a wording list

Every text of release C1a (pull request #2756, head 9c56627c8) that a person or a session's agent reads, as each builder copied it from the source. One line each: where it shows | the text | OLD: what main shows there today, or new. [!] marks a line that states a promise, a limit, or what happens to a person's data or code.

## Lane A part 1

Needs you item and push, refused wake/resume/move of a session that was carried | Sandbox did not start: This session ran as a carried session before and can only run that way. It cannot right now: <reason words>. Fix that, or start a new session. | OLD: Sandbox did not start: <start error>
Needs you item and push, refused wake/resume of a subsession whose parent is carried | Sandbox did not start: This session can only run as a carried session, as its parent does, and it cannot right now: <reason words>. <fix> | OLD: Sandbox did not start: <start error>
<fix> in the line above, reason ci_write/ci_unparsed/ci_unknown | Fix that in the repository's settings, or start a new session. | OLD: new
<fix> in the line above, every other reason | Fix that, or start a new session. | OLD: new
Launch refusal (CLI/agent error), Ended item on Needs you and push for a subsession refused at launch | This session can only run as a carried session, as its parent does, and it cannot right now: <reason words>. <fix> | OLD: new
Error to an unattended wake (mail, CLI wake) after a carried refusal | The session's sandbox did not start, and Cloudfield will not try again on its own. Resume the session to try again. | OLD: the session's sandbox did not start, and Cloudfield does not start it on its own again; resume the session to try again: <start error>
Session reason after a refused account move with the sandbox still running | <usage-limit lead>. The session cannot continue on another account because it can only run as a carried session, and it cannot right now: <reason words>. | OLD: <usage-limit lead>; cannot continue on another account: <cause>
Error, reason machine | its VM is on another machine | OLD: new
Error, reason no_proxy | the server has no egress proxy | OLD: new
Error, reason lfs | a repository uses Git LFS | OLD: new
Error, reason default_branch | it works on the default branch | OLD: new
Error, reason account_dir_login | it uses a shared login that is a directory | OLD: new
Error, reason home_links | a credential path in its home is a link | OLD: new
Error, reason home_token | a file in its home sets or holds a forge token | OLD: new
Error, reason checkout_credential | a checkout holds its own credential | OLD: new
Error, reason ci_write | GitHub Actions can write to the repository | OLD: new
Error, reason ci_unparsed | the workflow files cannot be read | OLD: new
Error, reason ci_unknown | GitHub did not say whether Actions can write | OLD: new
Session timeline, carried start | Carried: this session started without your GitHub login. | OLD: new
Session timeline, carried start with emptied variables | Carried: this session started without your GitHub login. Emptied: <names>. | OLD: new
Session timeline, push forwarded | cloudfield: <session id> pushed <branch> through Cloudfield | OLD: new
Agent's terminal, egress refused in a carried session | cloudfield: egress to <host> denied; a carried session reaches GitHub only through Cloudfield: git push origin HEAD:<branch>, cloudfield-internal pr create, cloudfield-internal pr view | OLD: cloudfield: egress to <host> denied; allow it with cloudfield workspace env egress allow --workspace <workspace> <host>
Agent's git, not a fetch or push | cloudfield: the carried endpoint serves only git fetch and push | OLD: new

## Lane A part 2

Agent's git, session not carried | cloudfield: this session is not carried; push with git as usual | OLD: new
Agent's git push, push replaced | cloudfield: this push is no longer current | OLD: new
Agent's git push, another push forwarding | cloudfield: another push of this session is being forwarded; push again | OLD: new
[!] Agent's git push, tag | cloudfield: a carried session does not push tags; a person tags and releases. Say in your report that the tag is due. | OLD: new
Agent's git push, push option | cloudfield: push options are not passed on from a carried session; push without -o, and open the pull request with cloudfield-internal pr create | OLD: new
Agent's git push, rules unreadable | cloudfield: the rules GitHub applies to <branch> could not be read: <error>; nothing changed; push again | OLD: new
Agent's git push, kept branch asked | cloudfield: <member> has been asked to publish it. | OLD: new
Agent's git fetch, no origin | cloudfield: <repository> has no origin to fetch from | OLD: new
Agent's git fetch, other repository | cloudfield: <repository> is not one of this session's repositories | OLD: new
Agent's git fetch, own repository by public name | cloudfield: <repository> is this session's own repository; fetch it from <origin> | OLD: new
[!] Agent's git push, other ref | cloudfield: a carried session pushes only refs/heads/<branch>, not <ref> | OLD: new
Agent's git push, how to push | cloudfield: push your work with git push origin HEAD:<branch>, then open a pull request with cloudfield-internal pr create | OLD: new
[!] Agent's git push, delete | cloudfield: a carried session does not delete <branch> | OLD: new
[!] Agent's git push, force push | cloudfield: a carried session does not rewrite <branch>; <member> has been asked to allow this force push (<old>..<new>). You get a message when they decide. To go on now, add commits on top instead (git merge or git revert). | OLD: new
[!] Agent's git push, workflow files | cloudfield: A carried session cannot push a change to a file under `.github/workflows/`. Changed: <paths>. | OLD: new
Agent's git push, default branch | cloudfield: <branch> is the default branch of <repository>; work on your own branch: cloudfield-internal branch <short-name> | OLD: new
Agent's git push, branch moved | cloudfield: <branch> moved since this push began; nothing changed. Fetch it, put your commits on top, and push again: git pull --rebase origin <branch> | OLD: new
Agent's git push, branch exists | cloudfield: <branch> exists on github.com/<repository>; nothing changed. Fetch it and push again: git fetch origin <branch> | OLD: new
Agent's git push, branch someone else's | cloudfield: <branch> already exists on github.com/<repository> and is not this session's; name your own: cloudfield-internal branch <short-name> | OLD: new
Agent's git push, protected branch | cloudfield: <branch> is protected on github.com/<repository>; <member> has been asked to publish it (<request id>). You get a message when they decide. | OLD: new
Agent's git push, GitHub refused | cloudfield: github.com refused the push: <GitHub's message> | OLD: new
Agent's git push, GitHub silent | cloudfield: GitHub did not answer: <error>; nothing changed; push again | OLD: new

## Lane A part 3

Agent's git push, no GitHub login | cloudfield: <member> has no working GitHub login on this server (<error>); they have been asked to connect GitHub. Push again after you get a message that it is connected. | OLD: new
Agent's git push, forwarded | cloudfield: forwarded <branch> to github.com/<repository> (<old>..<new>) | OLD: new
[!] Agent's git push, host takes no pushes | cloudfield: kept in Cloudfield; <host> takes no pushes from Cloudfield, so a person publishes this branch | OLD: new
Agent's git push, hook errors | cloudfield: unreadable push command <command> / cloudfield: read the push: <error> / cloudfield: hand the push to the server: <error> | OLD: new
Agent's git, endpoint errors | cloudfield: read the workspace repository: <error> / cloudfield: look up workspace <id>: <error> / cloudfield: read whether the session is carried: <error> | OLD: new
docs/environment-home.md cache pools | Your sessions share one cache pool, and your Environment terminals another. A [carried session](security.md#carried-sessions) uses a third, one per workspace, which no other sandbox mounts. Each pool counts in your total and follows the rules below. | OLD: Your sessions share one cache pool, and your Environment terminals another. Each pool counts in your total and follows the rules below.
docs/security.md heading | ## Carried sessions | OLD: new
docs/security.md intro | A carried session is one your Assistant may act on for you. A carried session holds no GitHub login: | OLD: new
[!] docs/security.md bullet 1 | Its home is an overlay over your member home: changes it makes to home files are not kept in your home. Only the agent's own login files are written through, so a token refresh is kept; nothing else, such as omp's plugins or another agent's login, is shared with your home. Its `/tmp` is its own. | OLD: new
[!] docs/security.md bullet 2 | It never sees `~/.config/gh/hosts.yml`, `~/.git-credentials`, `~/.config/git/credentials`, `~/.netrc`, `~/_netrc`, the Copilot CLI's `~/.copilot/config.json` unless Copilot is its agent, the sockets of git's credential cache, `~/.ssh`, `~/.gnupg`, `~/.config/cloudfield` and `~/.config/aether` and everything in them, or a git configuration file that names its own credential helper, sets an HTTP extra header, holds a URL with a password, or holds a secret, or the file or socket git's own `store` or `cache` helper is told to keep credentials in with `--file` or `--socket`. Files an earlier start of the session left in its overlay are read the same way. A Docker session reads a placeholder at each of those paths, and a later start as an ordinary session shows your files again; a session VM finds nothing there. | OLD: new
[!] docs/security.md bullet 3 | `GH_TOKEN`, `GITHUB_TOKEN`, `GH_ENTERPRISE_TOKEN`, `GITHUB_ENTERPRISE_TOKEN`, `GH_HOST`, `GH_CONFIG_DIR`, `XDG_CONFIG_HOME`, `GIT_ASKPASS` and `SSH_ASKPASS` are empty, as is any workspace variable or secret whose value is a GitHub, GitLab or Bitbucket token. The session's timeline names the ones it emptied. `GIT_CONFIG_GLOBAL` names `~/.gitconfig`, which holds your git identity and signing settings, and `SSH_AUTH_SOCK` is Cloudfield's commit signing agent, which holds only the key `cloudfield github connect` registers on GitHub as a signing key. | OLD: new

## Lane A part 4

docs/security.md bullet 4 | git uses no credential helper, and each checkout's `origin` is `http://git.cloudfield.internal/<workspace>.git`. | OLD: new
docs/security.md bullet 5 | Its tool cache is a pool of its own, shared only by your other carried sessions in the same workspace. | OLD: new
[!] docs/security.md fallback | When a session cannot run as a carried session, it starts as an ordinary session, with your GitHub login, and gives the reason: | OLD: new
docs/security.md table | Reason / When rows: `machine` Its VM is on another machine. `no_proxy` The server has no egress proxy. `lfs` A repository uses Git LFS. `default_branch` It works on the default branch. `account_dir_login` It uses a shared login that is a directory. `home_links` A credential path in its home is a link (below). `home_token` A file in its home sets or holds a forge token (below). `checkout_credential` A checkout holds its own credential (below). `ci_write` GitHub Actions can write to the repository. `ci_unparsed` The workflow files cannot be read. `ci_unknown` GitHub did not say whether Actions can write. | OLD: new
[!] docs/security.md home_links | It gives `home_links` when one of those paths is a symlink, lies under a symlink, or has a second hard link in your home, or a git configuration file includes one outside your home, one that is missing or whose path git cannot parse, more than 32 in all, or one larger than 4 MiB, or names a `store` or `cache` file other than a plain `~/` path. A symlink or second name the session itself left in its overlay at, or on the way to, one of these paths or a file read for tokens is removed from the overlay first and gives no reason, except at a move to another account, which decides while the session's sandbox still runs: there it is left and gives `home_links`. Your home is never changed. | OLD: new
docs/security.md checkout_credential | It gives `checkout_credential` when a checkout it keeps holds a credential in its own `.git/config`, sets a push URL or a URL rewrite there, has an include that cannot be read as above, or is on a session VM disk that last ran as an ordinary session. | OLD: new
[!] docs/security.md home_token | It gives `home_token` when one of these files sets `GH_TOKEN`, `GITHUB_TOKEN`, `GH_ENTERPRISE_TOKEN`, `GITHUB_ENTERPRISE_TOKEN`, `GH_HOST`, `GH_CONFIG_DIR`, `XDG_CONFIG_HOME`, `GIT_CONFIG_GLOBAL`, `GIT_ASKPASS` or `SSH_ASKPASS`, or holds a GitHub, GitLab or Bitbucket token: `~/.bashrc`, `~/.bash_profile`, `~/.bash_login`, `~/.profile`, `~/.zshenv`, `~/.zprofile`, `~/.zshrc`, `~/.zlogin`, `~/.config/fish/config.fish`, `~/.npmrc`, `~/.docker/config.json`, `~/.claude.json`, `~/.claude/settings.json`, `~/.codex/config.toml`, `~/.config/opencode/opencode.json`, `~/.config/opencode/opencode.jsonc`, `~/.gemini/settings.json`, `~/.gemini/.env` or `~/.copilot/mcp-config.json`. None of these files is hidden, and tokens in any other file of your home are not looked for. | OLD: new

## Lane A part 5

[!] docs/security.md stays carried | A session that ran as a carried session before, or whose parent session runs as one, never starts as an ordinary session. When it cannot run as a carried session, its launch is refused, a wake or resume leaves it with no sandbox and shows it on Needs you, and a move to another account leaves it on the account it is on. A move decides again once the old sandbox is gone; refused then, the session stays on the new account with no sandbox and shows on Needs you. The refusal says the reason in the words of the table. Fix that cause, or start a new session. | OLD: new
[!] docs/security.md workflows | A carried session cannot push a change to a file under `.github/workflows/`. One exception: the file may be brought in line with the same file on the base branch, so a branch can take the base branch's workflow changes. The base branch is compared as the server last read it from GitHub, or from Cloudfield's own copy for a branch kept in Cloudfield. | OLD: new
[!] docs/security.md lift | `cloudfield session lift <session-id>` lets every session of that session's tree merge its own pull requests with your GitHub login; `cloudfield session lift --undo <session-id>` makes their merges requests to you again. A carried session's requests show on Needs you, where its two buttons answer them. | OLD: new

## Lane B part 1

[!] file the agent reads at each hidden home path (Docker) | # This carried session has no GitHub login. Push with / # git push origin HEAD:<branch>; see cloudfield-internal skill git. | OLD: new
[!] session timeline note at a carried start | Carried: this session started without your GitHub login. | OLD: new
[!] same note, when variables were emptied | Carried: this session started without your GitHub login. Emptied: <VAR>, <VAR>. | OLD: new
reason words in lane A's "It cannot right now: <words>." refusals | a credential path in its home is a link | OLD: new
reason words, same place | a file in its home sets or holds a forge token | OLD: new
reason words, same place | a checkout holds its own credential | OLD: new
sandbox start error (hidden path not readable) | hide <path> from the carried session: <path>: <why> | OLD: new
<why> in that error | it is one git configuration include too many to read | OLD: new
<why> | it is too large to read whole | OLD: new
<why> | it is included and not there | OLD: new
<why> | it names a credential store that cannot be found | OLD: new
<why> | it has an include path that cannot be read | OLD: new
<why> | it includes <path>, outside the tree | OLD: new
<why> | <dir> is not a plain directory | OLD: new
<why> | it is not a plain file | OLD: new
<why> | it has another name in the tree | OLD: new
<why> | it has another name in the home | OLD: new
sandbox start error | read <path> in the home overlay: <error> | OLD: new
sandbox start error | open the home: <error> | OLD: new
sandbox start error | open the home overlay: <error> | OLD: new
sandbox start error | remove <path> from the home overlay: <error> | OLD: new
sandbox start error | GIT_CONFIG_COUNT is "<value>", not a count | OLD: new
sandbox start error | runtime: hide <path> from the carried session: <error> | OLD: new
sandbox start error | runtime: hide paths of <container path>: <error> | OLD: new
sandbox start error | runtime: show <path> again: <error> | OLD: new
sandbox start error | runtime: read the hidden paths of <path>: <error> | OLD: new
sandbox start error | runtime: record the hidden paths of <container path>: <error> | OLD: new
sandbox start error | runtime: open the upper layer of <overlay>: <error> | OLD: new
sandbox start error | runtime: read <path> in the upper layer of <overlay>: <error> | OLD: new
sandbox start error | hidden paths need an overlay mount | OLD: new
sandbox start error | hidden path "<path>" must be a clean path inside the mount | OLD: new

## Lane B part 2

sandbox start error (Docker or host checkout) | gitengine: list the remotes of session <session>: <error> | OLD: new
sandbox start error | gitengine: read the origin of session <session>: <error> | OLD: new
sandbox start error | gitengine: remove the origin of session <session>: <error> | OLD: new
sandbox start error | gitengine: point session <session> at its origin: <git error, origin shown as <origin>> | OLD: new
VM boot error from the guest | checkout <key>: list remotes: <error> | OLD: new
VM boot error from the guest | checkout <key>: read origin: <error> | OLD: new
VM boot error from the guest | checkout <key>: remove origin: <error> | OLD: new
VM boot error from the guest | checkout <key>: set origin: <git error, origin shown as <origin>> | OLD: new
sandbox start error (checkout scan) | read the checkout of <key>: <error> | OLD: new
sandbox start error | scheduler: read whether the session was carried: <error> | OLD: new
Not listed: server log lines (slog), which only an operator reads; and docs (lane A lists them).

## Lane C part 1

CLI help, cloudfield-internal pr --help (coordcli/pr.go prUsage) | usage: aether-internal pr create --title <title> (--body <text> | --body-file <file>) [--head <commit>] [--base <branch>] [--draft] [--repo <workspace>] / aether-internal pr view [--checks] [--repo <workspace>] / aether-internal pr merge [--method squash|merge|rebase] [--repo <workspace>] | OLD: new
[!] CLI help, pr --help body | For a session the Assistant carries, which has no GitHub login: Cloudfield opens, reads and merges this session's pull request on GitHub with its person's login. Push first with git push origin HEAD:<branch>. pr create opens it only when --head, git rev-parse HEAD when omitted, is the commit you pushed, and returns the open pull request of this branch when there is one. pr merge asks the person, and the result is {"requested": "<request id>"}; you get a message when they decide. A session that is not carried uses gh. | OLD: new
CLI flag help, pr --repo | an extra repository's workspace | OLD: new
CLI flag help, pr create --title | the pull request's title | OLD: new
CLI flag help, pr create --body | the pull request's description | OLD: new
CLI flag help, pr create --body-file | a file holding the description; - reads standard input | OLD: new
CLI flag help, pr create --base | the branch to merge into; the session's base branch when empty | OLD: new
CLI flag help, pr create --draft | open it as a draft | OLD: new
CLI flag help, pr create --head | the commit you pushed; git rev-parse HEAD when empty | OLD: new
CLI flag help, pr view --checks | also list the pull request's checks | OLD: new
CLI flag help, pr merge --method | squash, merge or rebase; squash when empty | OLD: new
CLI usage error, pr | pr requires a subcommand: create, view or merge | OLD: new
CLI usage error, pr create | pr create needs --head <commit> outside a git checkout: git rev-parse HEAD: <git error> | OLD: new
CLI usage error, pr create | pr create requires --title | OLD: new
CLI usage error, pr create | pr create requires --body or --body-file | OLD: new
CLI usage error, pr merge | pr merge --method must be squash, merge or rebase | OLD: new
CLI usage error, pr | unknown pr subcommand <name>; use create, view or merge | OLD: new
CLI usage error, pr | pr <subcommand> takes no positional arguments | OLD: new
GitHub pull request body, last line (forgewrite) | Opened from Cloudfield session <run id> | OLD: new
Session error, carry.pr.* in a session that is not carried | <method>: this session is not carried; use gh in this session | OLD: new
Session error, carry.pr.* unknown method | method not found: <method> | OLD: new
[!] Session/run.pr.create error, title or body too long | <method>: the title must be one line of at most 512 bytes and the body at most 32 KiB | OLD: new
Session/run.pr.create error, head not the last forward | <method>: push first: git push origin HEAD:<branch> | OLD: new
Session/run.pr.create error, branch on GitHub not at the pushed head | <method>: <branch> is at <sha> on github.com, not <head>: the branch on github.com is not at the pushed head; push first | OLD: new
Session/run.pr.create error, branch missing on GitHub | <method>: <branch> is not on github.com: the branch on github.com is not at the pushed head; push first | OLD: new

## Lane C part 2

[!] Session/run.pr.create error, pull request at another head (open) | <method>: #<n> is open at <sha>, not <head>: the pull request is at another head than the pushed one; the pull request exists at that head, not the one you pushed, so its head is not verified; push again, then check it with pr view | OLD: new
[!] Session/run.pr.create error, pull request GitHub opened at another head | <method>: github.com opened #<n> at <sha>, not <head>: the pull request is at another head than the pushed one; the pull request exists at that head, not the one you pushed, so its head is not verified; push again, then check it with pr view | OLD: new
Session/run.pr.* error, no GitHub reads on the server | <method>: GitHub reads are unavailable on this server | OLD: new
Session/run.pr.* error, no recorded pull request | <method>: this session has no pull request yet; open it with cloudfield-internal pr create | OLD: new
Session/run.pr.* error, workspace without a GitHub origin | <method>: this repository has no GitHub origin, so a person publishes its branch | OLD: new
Session/run.pr.* error, origin changed | <method>: the pull request's repository is no longer this workspace's: the workspace's GitHub repository is now <owner/name>, not <owner/name> | OLD: new
Session/run.pr.* error, origin cleared or off GitHub | <method>: the pull request's repository is no longer this workspace's: this repository has no GitHub origin, so a person publishes its branch | OLD: new
[!] Session/run.pr.* error, owner's login unusable (also raises the login request) | <method>: <login error>; <owner name> has been asked to connect GitHub | OLD: new
Session/run.pr.* error, login request could not be raised | <method>: <login error>; asking <owner name> to connect GitHub failed: <error> | OLD: new
Session/run.pr.* error, owner not readable | <method>: <error>; reading who connects GitHub failed: <error> | OLD: new
Session/run.pr.* error, GitHub refused | <method>: github.com answered <status>: <GitHub message> | OLD: new
Session read stops, run no longer carried | the session is no longer carried | OLD: new
[!] run.pr.merge error, connector or Assistant | <method>: a person merges a carried session's pull request in Cloudfield, not a connector or the Assistant | OLD: new
run.pr.merge error, not the member's own connection | <method>: a person merges a carried session's pull request from their own signed-in connection | OLD: new
[!] run.pr.merge error, not the tree owner | <method>: permission denied: only <owner name>, who owns this carried session, merges its pull request | OLD: new
run.pr.merge / carry.pr.merge error, bad method | <method>: the merge method must be merge, squash or rebase | OLD: new
[!] run.pr.merge error, no expected head | <method>: name the head commit you saw with expected_head; a carried session's pull request merges only at that head | OLD: new
run.git.push error, carried session to another remote | run.git.push: a carried session pushes only to <carried endpoint> | OLD: new
Merge result after a tap or lifted merge (shown inside lane D's "#<n> merged: <result>") | merged #<n> into <base> | OLD: new

## Lane C part 3

Tap result, pull request changed (lane D shows it as the withdrawn reason) | the pull request changed since it was shown: #<n> is now <head> into <base> by <login>; request <id> asks again | OLD: new
Tap result, changed at the write | the pull request changed since it was shown: <write error>; request <id> asks again | OLD: new
Tap result, asking again failed | <change>; asking again failed: <error> | OLD: new
Tap result, re-read failed | <write error>; reading #<n> again failed: <error> | OLD: new
Tap result, already merged | the pull request is merged already: #<n> | OLD: new
Tap result, origin changed | the pull request's repository is no longer this workspace's: the workspace's GitHub repository is now <owner/name>, not <owner/name> | OLD: new
Tap result, request not allowed | request <id> is <state>, not an allowed merge | OLD: new
Tap result, server cannot merge | this server does not merge for carried sessions | OLD: new
Merge error, wrong pull request | github.com returned a different pull request | OLD: new
Merge error, not the session's branch | #<n> is not this session's branch <branch> | OLD: new
Merge error, not open | #<n> is <state> | OLD: new
Merge error, base changed | #<n> now merges into <base>, not <shown base>: the pull request changed since it was shown | OLD: new
Merge error, head moved | #<n> head moved to <sha>: the pull request changed since it was shown | OLD: new
Merge error, GitHub 409 | #<n> changed before the merge: github.com answered 409: <GitHub message>: the pull request changed since it was shown | OLD: new
Merge error, login changed | the GitHub login is now <login>, not <shown login>: the pull request changed since it was shown | OLD: new
Merge error, GitHub did not merge | github.com did not merge #<n> | OLD: new
Merge error, bad method (forgewrite) | merge method must be squash, merge or rebase | OLD: new
Merge error, no head | a merge needs the pull request number and its full head commit | OLD: new
Create error, no head | a pull request needs the full head commit | OLD: new
Create error, no title | a pull request needs a title | OLD: new
Forge call error, bad repository | repository must be an owner/name on github.com | OLD: new
Forge call error, missing target | a forge write needs the session, its member and its head and base branches | OLD: new
Forge call error, network | github.com did not answer: <error> / github.com did not answer | OLD: new
Forge call error, answer | cannot read the answer from github.com / github.com sent an answer that is not valid / github.com returned invalid pull request metadata / invalid GitHub request | OLD: new
Stored CI read error (Settings, repository CI state) | github.com did not tell this login the default workflow permission | OLD: new
[!] Fallback reason label, CI write (dashboard and session) | GitHub Actions can write to the repository | OLD: new
Fallback reason label, workflows unreadable | the workflow files cannot be read | OLD: new
Fallback reason label, CI unknown | GitHub did not say whether Actions can write | OLD: new
[!] Admin statement error, connector or Assistant (carry.ci.state) | <method>: a person states this in Cloudfield, not a connector or the Assistant | OLD: new

## Lane C part 4

Admin statement error, bad value | <method>: default must be read or write | OLD: new
Admin statement error, server without carry | <method>: carried sessions are not available on this server | OLD: new
Admin statement error, wrong repository | <method>: <owner/name> is not the GitHub repository of workspace <name> | OLD: new
[!] Admin statement error, not an admin | <method>: permission denied: only a workspace admin can state what GitHub Actions in <owner/name> may write | OLD: new

## Lane D part 1

[!] Needs you card title, push body (force push, GitHub) | Force-push <branch> to <owner/repo> on GitHub (<old7>..<new7>, <n> commits rewritten) | OLD: new
[!] Needs you card title, push body (force push, no commit count) | Force-push <branch> to <owner/repo> on GitHub (<old7>..<new7>, history rewritten) | OLD: new
[!] Needs you card title, push body (force push, no repository) | Force-push <branch> to GitHub (<old7>..<new7>, <n> commits rewritten) / ...history rewritten) | OLD: new
[!] Needs you card title, push body (force push kept in Cloudfield) | Force-push <branch> to <owner/repo> in Cloudfield (<old7>..<new7>, <n> commits rewritten) / ...history rewritten) | OLD: new
[!] Needs you card title, push body (merge) | Merge <owner/repo>#<n> at <head7> into <base> (<method>, as <github-login>) | OLD: new
Needs you card title, push body (publish) | Publish <branch>: <session> kept it here | OLD: new
Needs you card title, push body (protected branch) | Publish <branch>: GitHub protects it from <session>'s push | OLD: new
Needs you card title, push body (GitHub login) | Connect GitHub so <session> can push <branch> | OLD: new
Needs you card buttons (force push) | Force push / Keep history | OLD: new
Needs you card buttons (merge) | Merge / Not now | OLD: new
Needs you card buttons (GitHub login) | Connect GitHub / Not now | OLD: new
Needs you card buttons (publish, protected) | Publish myself / Not now | OLD: new
Needs you card buttons (other kinds) | Allow / Not now | OLD: new
Push notification title | <session title> (existing session title, unchanged) | OLD: same as other push notifications
[!] Session message (force push allowed) | <name> allowed the force push of <branch>; push again with git push --force-with-lease origin HEAD:<branch> within the hour. | OLD: new
Timeline line (force push allowed) | <name> allowed the force push of <branch> (<old>..<new>). | OLD: new
Session message (force push denied) | <name> kept the history of <branch>; add commits on top instead. | OLD: new
[!] Timeline line (merge done) | <name> merged #<n> for this session. | OLD: new
Timeline line (merge failed) | <name> allowed merging #<n>; the merge failed: <result> | OLD: new
Timeline line (merge not done) | <name> allowed merging #<n>; <why> | OLD: new
Session message (merge denied) | <name> did not merge #<n>; leave it for them to merge. | OLD: new
Session message (publish allowed) | <name> will publish <branch> themselves. | OLD: new
[!] Session message (publish not now) | <name> is not publishing <branch> now; it stays in Cloudfield. | OLD: new
[!] Session message (GitHub login not now) | <name> did not connect GitHub now; your push waits until they do. | OLD: new
Session message + <why> (merge, head moved) | #<n> changed after it was shown, so it was not merged; it waits for a new answer. / why: it changed after it was shown, so it waits for a new answer. | OLD: new
Session message + <why> (already merged) | #<n> is already merged. / why: it was already merged. | OLD: new
Session message + <why> (merge failed) | #<n> was not merged: <error> / why: it was not merged: <error> | OLD: new
Merge error (server cannot merge) | this server cannot merge for a carried session | OLD: new

## Lane D part 2

Session message (stale force push) | The force push of <branch> is no longer asked for: a later push of it went through. | OLD: new
Session message (GitHub reconnected) | GitHub is connected again; push again. | OLD: new
Session message (merge request withdrawn, merged) | Merge request <id> is withdrawn: #<n> is merged. | OLD: new
Session message (merge request withdrawn, replaced) | Merge request <id> is withdrawn: a newer request for #<n> replaces it. | OLD: new
git push refusal (allowed pair expired or used) | carry: the force push of <branch> from <old> is no longer allowed | OLD: new
Refusal, answering (connector or Assistant) | <method>: a person answers this in Cloudfield, not a connector or the Assistant | OLD: new
Refusal, answering (session closed) | session <id> is closed, so its request was withdrawn | OLD: new
Refusal, answering (not the owner) | <method>: permission denied: allowing this needs <name>, whose GitHub login it uses | OLD: new
[!] Refusal, answering (GitHub not connected) | <method>: connect GitHub in Cloudfield; this request closes when the session's next push goes through | OLD: new
Refusal, answering (request replaced) | <method>: request <id> was replaced by a newer request; answer that one | OLD: new
Refusal, answering (already answered) | <method>: request <id> no longer waits | OLD: new
Refusal, answering (wrong option) | a carried session's request is answered allow or deny, not "<option>" | OLD: new
Refusal, server without carry | carried sessions are not available on this server | OLD: new
[!] Refusal to a carried session's agent (mail) | <method>: a carried session messages only carried sessions; ask the person with cloudfield-internal ask | OLD: new
[!] Refusal to a carried session's agent (team memory, knowledge writes) | <method>: a carried session writes no team memory; ask the person with cloudfield-internal ask | OLD: new
Refusal, lift (not carried) | lift: session <id> is not a carried session | OLD: new
Refusal, lift (already lifted) | carry.lift: session <id> may already merge | OLD: new
Refusal, undo (not lifted) | carry.lift.undo: session <id> is not allowed to merge | OLD: new
Refusal, lift (connector or Assistant) | <method>: a person lifts this in Cloudfield, not a connector or the Assistant | OLD: new
Refusal, lift (not the owner) | <method>: permission denied: only <name>, whose GitHub login this session uses, can let it merge | OLD: new
[!] Timeline line, every session of the tree (lift) | <name> let this session tree merge with their GitHub login. | OLD: new
[!] Session message, every session of the tree (lift) | <name> let this session tree merge with their GitHub login; cloudfield-internal pr merge now merges. | OLD: new
Timeline line, every session of the tree (undo) | <name> stopped letting this session tree merge. | OLD: new
Session message, every session of the tree (undo) | <name> stopped letting this session tree merge; cloudfield-internal pr merge asks again. | OLD: new

## Lane D part 3

CLI usage, cloudfield session help and lift errors | usage: cloudfield session lift [--undo] <session-id>   (every session of its tree) | OLD: new
CLI help example | cloudfield session lift run-d6ay38tj8j | OLD: new
CLI flag help | -undo: make the sessions of its tree ask you before merging again | OLD: new
[!] CLI receipt (lift) | Session <id> and every other session of its tree may merge their pull requests with your GitHub login; they stay carried. To stop: cloudfield session lift --undo <id> | OLD: new
CLI receipt (undo) | Session <id> and every other session of its tree ask you before merging again. | OLD: new
Error sentences on a store or read failure (agent or person reads them as the cause) | carry: mode of <id>: <err> / carry: read the session tree of <id>: <err> / carry: read the lift of <id>: <err> / carry: read the sandbox of <id>: <err> / carry: read the forward of <branch>: <err> / carry: read workspace <id>: <err> / carry: raise <kind>: read session <id>: <err> / carry: show request <id>: <err> / carry: read request <id> of session <id>: <err> / carry: read session <id>: <err> / carry: read member <id>: <err> / carry: decide request <id>: <err> / carry: close request <id>: <err> / carry: finish request <id>: <err> / carry: read allowed force pushes: <err> / carry: record the force push: <err> / carry: withdraw stale force pushes: <err> / carry: close GitHub login requests: <err> / carry: withdraw merge requests of <repo>#<n>: <err> / carry: withdraw requests of <id>: <err> / carry: read request <id>: <err> / carry: read waiting requests: <err> / carry: record refusal: <err> / carry: report refusal <id>: <err> / carry: read the mark of <id>: <err> / <method>: read session <id>: <err> / <method>: read the session tree of <id>: <err> / <method>: read member <id>: <err> / <method>: read question <id>: <err> / scheduler: message session <id>: <err> / scheduler: message session <id>: coordination cannot deliver a notice / scheduler: note on session <id>: <err> | OLD: new
Server log lines (operator) | scheduler: tell carried sessions GitHub is connected again / push: read a carry request; trying again later / push: a device was not told a carry request ended; trying again later / push: read notification settings for a carry request; trying again later / push: list subscriptions for a carry request; trying again later / push: a carry request was not delivered / server: show the waiting requests of carried sessions | OLD: new
Dashboard Needs you card (carried request) | no new text of mine: title and both buttons come from the server lines above | OLD: new

## Lane D correction

Refusal, answering (wrong option) | a carried session's request is answered allow-once or deny-once, not "<option>" | OLD: new

