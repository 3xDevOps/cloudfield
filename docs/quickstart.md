# Quickstart

This guide takes you from nothing to an agent's change published as a pull
request, in eight steps. Each step ends with how you know it worked.
Cloudfield's terms are defined in the [glossary](README.md#concepts).
A coding agent can do these steps from the CLI: paste the prompt in
[agents.md](agents.md) into it.

You need:

- A Linux machine (amd64 or arm64) with Docker Engine and git, and at least
  2.5 GiB of available memory and 6 GiB of free disk: the **server**, where
  agents run. It needs no desktop and no open port
  ([prerequisites](install.md#server-prerequisites)).
- Your own computer (Linux, macOS or Windows): the **client**, where you work.
  The `cloudfield` CLI and the desktop app run here and talk to the server.
- A GitHub account, and a login for at least one coding agent, such as a Claude
  or ChatGPT subscription.

Steps 1 to 3 use both machines, and each says which one it runs on. From step 4
on you work only from your computer. If someone else already runs your server,
do step 1 on your computer only, join the way
[teams.md](teams.md#join-the-server) describes instead of step 3, then continue
at step 5.

## 1. Install

Run the install script on the server, then on your computer (Linux or macOS):

```sh
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh
```

At the `role` prompt, answer `server` on the server. It installs
`cloudfield-server` and `cloudfield` in `/usr/local/bin` with `sudo`, then starts the
setup in step 2. Answer `client` on your computer. It installs the `cloudfield` CLI
in `~/.local/bin` without `sudo`, then builds the desktop app with `cfd gui
build`, which downloads Electron and takes a few minutes. If `~/.local/bin` is
not on your `PATH`, the script prints the line that adds it.

On Windows, run the installer in PowerShell. It installs the CLI and the
desktop app without administrator rights:

```powershell
powershell -ExecutionPolicy ByPass -c "irm https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.ps1 | iex"
```

The guides type the CLI as `cfd`, which comes with the first release that
carries it. Where `cfd` is not found or is another program, type `cloudfield`
or the name the installer printed. An existing install gets `cfd` when it
first runs after an update to a release that carries it. On macOS the
installer does not make `cfd`: the client makes it the first time a release
that knows it runs.

On the server the guides type `cfd-server`. Where `cfd-server` is not found
or is another program, type `cloudfield-server`, the same command. The
install script makes `cfd-server`, and an existing server gets it when it
first starts on a release that carries it.

It worked if `cfd version` (or the name above) prints the release on your
computer, and `cfd-server version` (or `--version`) on the server.

[install.md](install.md) covers every platform, `--role none` (binaries only),
upgrades and removal.

## 2. Start the server

Do this on the server. Answering `server` already ran setup. If you skipped it,
run `sudo cfd-server setup`.

Setup turns on the **edge**, a relay the Cloudfield project runs at
`https://edge.cloudfield.ai`, through which people sign in with GitHub. The
server and your computer both dial out to it, so neither needs an open port.
SSH runs end to end through it: the edge cannot read your traffic, but sees
host names, IP addresses and who signs in ([edge.md](edge.md)). It signs
people in, so whoever controls the edge can sign in as any member.
`cfd-server config set edge-url ""` turns it off, and then nobody new can
join. On a host where Tailscale runs, members who are on the same tailnet also
connect to the server directly; a tailnet login alone admits nobody
([networking.md](networking.md#tailscale)).

Setup asks these questions. Enter accepts the default shown in brackets:

| Prompt | Answer |
| --- | --- |
| `Continue without Docker` | Asked only when Docker does not answer. Enter stops with nothing written. Install or start Docker, then run setup again. |
| `SSH listen address for Cloudfield, not the system sshd` | Enter keeps `:2222`. |
| `Data directory` | Enter keeps `/var/lib/aether`. |
| `Keep signing in members by their Tailscale login` | A **tailnet** is a private network made with Tailscale. Not asked on a new server: only where Tailscale runs and some member joined by tailnet login before GitHub sign-in. Enter (yes) lets them keep signing in by it; no stops it ([networking.md](networking.md#tailscale)). |
| `Dashboard HTTPS port` | Asked after a yes. Enter serves the dashboard on port 443 to the phones of those members. |
| `Write it` | Enter writes `/etc/aether/server.conf` and the systemd unit. |
| `Let agents use Docker inside their sessions?` | Enter installs Sysbox, the container runtime that lets agents run Docker inside their sessions (Ubuntu and Debian only). |

Setup ends on what it did and the three steps left for you. With the edge on,
the last step holds the claim code and the claim link:

```
Done: the server is set up. Server id <server id>.
Next:
  1. Start the server here:
       sudo systemctl daemon-reload && sudo systemctl enable --now aether-server
  2. On your computer, install Cloudfield (Windows: docs/install.md) and sign in with GitHub:
       curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --client
       cloudfield login
  3. Claim the server. The first GitHub account to claim it owns it:
       cloudfield link --claim <server id>-<secret>
     or paste the claim link into the app: aether://claim?edge=https%3A%2F%2Fedge.cloudfield.ai&server=<server id>#<secret>
     The code is valid for 30 min, until 2026-10-25 15:04 UTC, 5 attempts. New code: sudo cloudfield-server edge claim-code
```

In a terminal the commands are orange, `Done:` is green and the deadline is
yellow. `NO_COLOR=1` or `TERM=dumb` turns color off. sudo drops `NO_COLOR`,
so run the server command as `sudo NO_COLOR=1 cloudfield-server setup` or
with `TERM=dumb`.

> [!WARNING]
> Whoever uses the claim link first becomes the server's super admin. It is
> valid for 30 minutes and 5 attempts. `sudo cfd-server edge claim-code`
> prints a new one until someone has claimed the server.

Item 1 starts the server: run it now, on the server. Item 2 is step 1 on your
computer, if you have not done it, and signs you in. Item 3 is step 3, so keep
the claim code.

It worked if `sudo cfd-server edge status` shows `connection  connected since
<time>`.

### Set up over ssh, for agents and scripts

To drive setup from an agent over ssh, with no terminal on the server (`sudo`
there must not ask for a password), run the steps non-interactively:

```sh
ssh <user>@<server> 'curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --role none'
ssh <user>@<server> 'sudo cloudfield-server install'
ssh <user>@<server> 'sudo systemctl daemon-reload && sudo systemctl enable --now aether-server'
ssh <user>@<server> "timeout 300 sh -c 'until sudo cloudfield-server edge status >/dev/null; do sleep 5; done'"
ssh <user>@<server> 'sudo cloudfield-server edge claim-code'
```

If the wait times out, `sudo cloudfield-server edge status`
prints the `connection` line that says why; fix that before you claim. The
claim code goes to step 3: `cfd login`, then `cfd link --claim <code>`.

## 3. Sign in and claim your server

Do this on your computer, with the claim link from step 2. Whoever claims the
server first becomes its **super admin**; there is no password.

The desktop app opens on **Sign in to Cloudfield** until this computer is
linked:

1. Click **Sign in with GitHub**. Your browser opens the sign-in page; enter
   the code the app shows there.
2. The app lists **Your servers**: the servers your GitHub account reaches.
   Paste the claim link into **Have a link to a server?** and click
   **Use link**. A **Your new server** row appears; click **Claim**.

Opening the claim link on your computer opens the same screen with the link
filled in, so after signing in you only click **Claim**. On your next
computer the server is already in the list, with **Open**; the first time,
the row shows the server's ID and goes on only on **Trust and open**, so
compare it with what `sudo cfd-server edge status` prints on the server.
Signed in with the wrong GitHub account, click **Sign out** beside its name.

Or in a terminal:

```sh
cfd login                          # open the address it prints and enter the code
cfd link --claim '<claim link>'    # or cfd link --claim <server id>-<secret>
```

On Windows, type `aether` instead of `cfd` for a command that takes a
link: `cfd.cmd` passes it to `cmd.exe`, which splits it at the `&`
([install.md](install.md#old-names)).

It worked if the app moves on to **Onboarding → Repository**, or `cfd link`
prints `Connected to <server>` and your role, such as `Connected to server
<server id> through edge.cloudfield.ai as <your name> (super_admin).`

`cfd status` shows where you are:

- What this computer is linked to: the edge it is signed in to, the server and
  your role.
- The workspaces, and which agents your environment has installed and whether
  their login file is there.
- The command for the next missing step. It is prefixed `an admin runs:` or
  `a human runs in a terminal:` when it is not yours or needs a terminal.

`cfd status --json` prints the same as one JSON object. When the server
cannot be reached, `cfd status` prints what this computer holds and the
error, then exits 1.

The server knows you by your GitHub account. On the server's tailnet your
computer connects directly, with nothing to type
([networking.md](networking.md#tailscale)).

Optional: set the name and email your agents commit as (otherwise they commit
as your display name at `<member-id>@aether.local`):

```sh
cfd member git --name "Ada Lovelace" --email ada@example.com
```

## 4. Create a workspace

A **workspace** is one repository, its **base branch** (the branch new sessions
start from), and the sessions started from it. Only an admin or super admin can create one, and the creator owns it ([workspace access](teams.md#workspace-access)).

Open the **dashboard**, the web app where you work with Cloudfield. The desktop
app shows it, and so does `cfd gui`, which serves it in a browser tab from
your computer. It shows **Onboarding** (**Repository**, **Agent**, **First
session**, which match steps 4 to 6 here) until you finish. If you linked
in a terminal, it opens at **Home** instead; click **Add your repository**
there. **Settings → General → Setup guide → Open guide** reopens onboarding.

### GitHub repository

1. In **Onboarding → Repository**, under **From GitHub**, click **Add GitHub
   repository**.
2. Click **Connect GitHub**, then **Copy code and open GitHub**. Enter the code
   on GitHub and authorize **GitHub CLI**, which Cloudfield uses to connect. The
   dialog shows **Connected as `<login>`** by itself.
3. Choose a repository. Private and organization repositories need no deploy
   key.
4. Check the workspace name, the branch, and **Publish changes to** (where sessions
   push). **Advanced** changes them: pick a fork, or **None** to not publish.
5. Click **Review repository**. The server creates the workspace and fetches
   the branch.
6. Check the **Revision**, then click **Use repository**. That exact commit
   becomes the workspace's base.

It worked if onboarding moves on to **Agent**, and the workspace is in the
sidebar's workspace switcher.

The GitHub connection is stored in your home on the server (step 5 explains
it); sessions you launch push with it, and later fetches use it. Members see the
code, not your credentials. If the fetch fails, the workspace still exists:
click **Retry fetch**, or **Source settings** to reconnect. **Settings → GitHub
→ Add repository** adds another repository later.

### Other sources

| Source | In **Add a workspace** |
| --- | --- |
| Public Git URL | **From a Git URL → Import repository**, then **Public HTTPS**. |
| Private Git URL | Same form with **Read-only deploy key**. Install the public key it shows at the Git host, then **Verify** and **Adopt candidate**. |
| A clone on your computer | **From a local clone → Create from local clone**, then push the base branch. Needs the desktop app or `cfd gui` on that computer. Or [from the CLI](#from-the-cli). |

[teams.md](teams.md) covers each source. A workspace can also run a setup script
(such as `npm ci`) and set variables in new sessions: **Environment** on its
**Repository** page, or `cfd workspace env`
([environments.md](environments.md#workspace-environment)).

### From the CLI

```sh
cfd workspace import ~/code/myproject
cfd workspace import https://github.com/acme/myproject
```

A path creates a workspace named after the clone, with its checked-out branch as
the base branch, adds the `aether` remote and pushes the base branch, ending
with `pushed <branch> to workspace <name>`. A GitHub URL makes the server fetch
the default branch with your GitHub connection and print the
`cloudfield workspace mirror adopt` command that makes the fetched commit the base;
review the commit first. Both are safe to re-run: a clone already imported is
linked to its existing workspace.

## 5. Set up your agent

An **agent** is the coding CLI a session starts: Claude Code, Codex, OpenCode, pi,
oh-my-pi, GitHub Copilot CLI, Gemini CLI, Cursor CLI or Antigravity CLI. Agents
run on the server, not on your computer. You install each one in your
**environment**, your own sandbox there (a container or virtual machine), with
the vendor's own login. Your **home** there persists, so this is done once.

1. In **Onboarding → Agent**, or on the **Agents** page, click **Set up**
   beside an agent.
2. Choose how sessions show it. **Standard** is the agent's own terminal, as on
   your computer. **Enhanced** shows its messages, tool calls, file changes and
   approvals as dashboard controls; it misses some agent-specific commands and
   starts a few seconds slower ([enhanced-sessions.md](enhanced-sessions.md)). In both,
   the agent acts without asking by default; the Enhanced card says whether it
   can be made to ask.
3. Click **Install `<agent>`**. It runs the vendor's install command in your
   environment. A failure shows **Install failed** and the command's output.
4. Sign in. For Codex, choose ChatGPT device sign-in or an OpenAI API
   key when offered. For Claude Code, choose a subscription or Anthropic
   Console. Follow the prompts.
5. Click **Check**.

It worked if the dialog shows **Installed** and **Login found**, and after
**Done** the agent's button reads **Run**. Cloudfield only looks for the login
file; the agent proves the login when a session starts.

From the CLI, on your computer. The environment has no `cfd` command, so do
not run these in its terminal:

```sh
cfd agent add codex
cfd agent login codex
cfd agent list
cfd account usage
```

For API billing, run `cfd agent login codex --with-api-key` instead of
`cfd agent login codex`. Enter the key at the hidden prompt or supply it on
stdin. The saved login applies across workspaces. In Background `codex exec`,
`CODEX_API_KEY` overrides the saved login and pays for the request. Review
[replacement and sharing](harnesses.md#codex) before adding `--replace`.

Without a terminal (an agent's shell, CI), `agent add` installs the agent and
prints the end of the install log. By default `agent login` prints a device
code for Codex. Other agents need a human at a terminal or a provider key
([harnesses.md](harnesses.md#use-an-api-key)). `cfd account usage` checks
subscriptions. Only a successful request using the saved API key verifies it.
See [Logins and limits per agent](harnesses.md).

### Upload agent configuration

Optional: copy your own agent settings to the server.

Settings, instruction files such as `CLAUDE.md`, commands, skills, hooks and MCP
configuration live in a directory such as `~/.claude`; sessions read the same path
in your home on the server. To copy yours, open **Agents → Agent config files**,
click **Copy prompt**, and paste it into an agent on the computer that has your
configuration (it needs the `cloudfield` CLI, linked). That agent previews with
`cfd config push --dry-run`, asks you, then runs `cfd config push`.
Logins, tokens, history, and files the secret scanner flags are never uploaded,
and only `--overwrite` replaces a different server file. Edit uploaded files on
**Files → My files**. [Upload and edit
configuration](environment-home.md#upload-and-edit-configuration) lists the
commands, what is left out and the errors.

### Connect GitHub for publishing

Sessions push and open pull requests with the GitHub login in your home. If you
connected GitHub in step 4, skip this. Otherwise click **Connect GitHub** under
**Agents → GitHub**, or run `cfd github connect` on your computer. It prints
a code, waits while you approve it at github.com/login/device, then finishes
the setup ([environment-home.md](environment-home.md#from-the-cli)).

## 6. Launch a session

A **session** is one agent on one task, in its own sandbox and on its own git
branch. It uses your home, so your agent login and configuration come along.

In the dashboard, click **New session**, or continue to onboarding's **First session**,
which always launches at Default. In **New session**, **Permission**
starts on **Default**: the agent runs unprivileged and every `sudo` waits for
you to allow it. **Root access** lets `sudo` run
without asking, and **Isolated** keeps every change outside the checkout
inside the session ([permission tiers](security.md#permission-tiers)). Enter the
**Task**, pick the **Agent** and the **Mode**, and click **Launch** or press
**Cmd+Enter** on Mac or **Ctrl+Enter** on Windows and Linux.
**Background** mode runs the task once with no interaction. On a phone, tap
**New**, type the task and tap **Launch**: the repository and agent start on
your last session's unless you saved a default agent, and Permission and Mode
are under **More options**. From the CLI:

```sh
cfd session "add a health check endpoint" --workspace myproject --agent claude
```

It prints `session run-d6ay38tj8j running`. `--mode` picks `standard`, `enhanced`
or `background`; without it, the session is Enhanced when the agent's Enhanced
mode is installed, and Standard otherwise. `--model` picks the model,
`--effort` the effort or thinking level
([harnesses.md](harnesses.md#choose-an-effort)), and `--permission` what the
agent may change outside its checkout: `root`, `default` (the default) or
`isolated` ([permission tiers](security.md#permission-tiers)).
The first session on a server pulls the environment image, so it starts slower. To
let an agent hand parts of a task to other agents, see [subsessions](teams.md#subsessions).

The session's branch starts as `cloudfield/<task>`, such as
`cloudfield/add-a-health-check-endpoint`; `cloudfield/` is the default of
the workspace's [branch prefix](coordination.md#name-the-session-branch).
After reading its first prompt the agent names it, as `cloudfield/<name>`; an agent that names nothing gets one
at the end of its first turn, from the session's title and its Linear issue.
The session's id is added only when another branch has the name. Once the
branch is pushed or pulled, it keeps its name
([Name the session branch](coordination.md#name-the-session-branch)).

Every launch carries an idempotency key. If the call fails or you press
Ctrl-C, the CLI prints the exact retry with `--idempotency-key`; running it
returns the same session instead of starting another. Ctrl-C while the
command waits for room on a full server cancels the launch instead
([Launch the first session](agents.md#6-launch-the-first-session)).

It worked if the session is under **Working** on **Home**, the dashboard's
page of sessions, and `cfd sessions` lists it.

### Working across repos

Optional: skip it on your first session, and go on to step 7.

A session belongs to one **primary** workspace, checked out at `/workspace`. Add
`--repo <workspace>` (repeatable) to check out other existing workspaces beside
it:

```sh
cfd session "rename the /users endpoint in the API and the web client" \
  --workspace web --repo api --repo shared-types --agent claude
```

Each extra repo is cloned to `/repos/<workspace name>` (characters outside
`A-Za-z0-9._-` become `-`), on its own session branch `cloudfield/<task>` in
its own workspace. The agent's startup prompt lists the extra paths. The
dashboard shows each repo on the session page, and the per-session Git, pull request
and **Changes** methods take a `repo` (the repo's workspace ID) to pick one;
without it they act on the primary repo.

A launch is all or nothing. If any repo cannot be checked out, no session starts
and the error names that repo:

```
session run-d6ay38tj8j failed: provisioning: create checkout: repo "api" (workspace 01m2xwb3es63c0cs0e7aewqpeq): gitengine: base commit "..." is unavailable
```

Limits: extras must already exist as workspaces and cannot repeat or include the
primary one. The setup script, environment, agent account and budget are the
primary workspace's. `cfd pull <session>` fetches each repo's branch into the
clone linked for its workspace and skips, naming it, an extra repo with no
linked clone. Evidence packets cover the primary repo only, and the dashboard's
Compare menu is the primary repo's.
Extra branches are published to their own workspaces; closing the session commits
and publishes every repo. Each pull request is per repo; there is no cross-repo
merge. A subsession inherits its parent's extra repos ([teams.md](teams.md#subsessions)); templates use one workspace.

## 7. Watch it

**Home** groups sessions into **Needs you**, **Working** and **Finished**.
Open a session to see its views:

| View | Shows |
| --- | --- |
| **Chat** | An Enhanced session's messages, tool calls and approvals, with a message box |
| **Terminal** | A Standard session's agent terminal, and extra shells in its container |
| **Changes** | The diff against the base branch |
| **Files** | The session's checkout; **Save** writes your edit into it, **Upload** or dropping files adds files to it, and a row's **…** menu renames, moves, downloads and deletes. **Go to file** (Ctrl/Cmd-P) opens a file by name, **Search** (Ctrl/Cmd-Shift-F) finds text in every file, and **Open in editor** opens the checkout in VS Code, Cursor or Zed |
| **Browser** | A Chromium on the server beside the session, where `localhost` is the session's own app |

On a desktop window, sessions and views sit side by side as tiles. Hover a
session in the sidebar and click **Open to the side**, or drag it, a tab or a
view such as **Changes** to an edge of the page. **Split right** and **Split
down** are at the top right of the focused tile, with **Maximize** once there
are two tiles. Closing a
tab never ends its session.

From the CLI, on your computer:

- `cfd message <session-id> "also update the README"` messages the agent and
  prints the receipt (`delivered`, or `queued` for the member in control).
  Before the session id, `--attach <path>` sends a file with it and `--steer`
  adds it to an Enhanced agent's running turn
  ([Messages and notes](terminal.md#messages-and-notes)).
- `cfd logs <session-id>` prints what the agent did as plain text.
  `--follow` keeps printing an Enhanced session's conversation as it is written.
- `cfd attach <session-id>` attaches your terminal to a Standard session's agent.
  Every key, Ctrl-C included, goes to the agent; close the terminal to detach,
  and the session keeps going. `cfd attach --read-only <session-id>` only watches.

For VS Code, Cursor or Zed, run `cfd ssh-config` once, then **Open in
editor…** in the session's **More** menu ([terminal.md](terminal.md)). On a phone,
use the [Android app](install.md#android-app) in **Cloudfield Edge** mode.

## 8. Review and publish the result

1. Open the session's **Changes**. To ask for changes, click **+** beside a line
   number, write what should change and click **Comment**. **Send to agent**
   sends all your comments as one message.
2. Click **Publish…**. The first line shows the branch, the commit, and the
   GitHub login the push uses, or that login's error.
3. If the agent left uncommitted work, select the paths, click **Review
   selected paths**, write a **Commit message**, click **Commit selected**,
   then **Continue to push**.
4. Check the **PR title** and **PR description**, and click **Push and open
   pull request**. It pushes the session's branch without force and opens a pull
   request into the base branch.

It worked if the dialog shows **Pushed: yes** and the pull request. The session page
then shows the pull request number and its checks, such as **2 failing**; a
failing check has **Send to agent**. Review and merge on GitHub as usual.

`cfd publish <session-id>` is the CLI form of **Publish…**.

**Before closing**, check **Changes** against the pull request. Commit and publish
any remaining changes you want reviewed with **Publish…**. Copy out files you need that
Git ignores and anything you want to keep from `/tmp`.

After merging on GitHub, choose **More → Close session… → Close as merged** or run
`cloudfield close <session-id> --outcome merged`. If you decided against
the change, choose **Close as abandoned** or use `--outcome abandoned`. Read any
[close warnings](failure-handling.md#before-a-close) before confirming.
Closing tries to save work to the session branch. It can finish even if
a commit or push fails. After closing, verify the commit on the branch.
Closing does not merge a pull request.

On **v0.10.0** the branch and chat history outlast the sandbox. To continue
before the deadline shown on the session, choose **Relaunch** or run
`cloudfield reopen <session-id>`. The default is 30 days for a VM or a
Docker session that started and ended in Enhanced mode. Other interactive
Docker sessions get 7 days. Low disk space can shorten that time.
[Check what stays](failure-handling.md#what-stays-after-a-session-ends).

**Developer nightly.** On these builds for rapid iteration, closing
removes the sandbox. **Resume** or `cloudfield resume <session-id>` starts
a new one on the same branch. If the server
[kept the checkout](failure-handling.md#a-kept-checkout) because it held
extra work such as a stash, Resume uses that checkout.

Save any local-only commits on a separate branch first. In a linked
clone, `cloudfield pull <session-id>` updates the local session branch.
It can advance your checkout if you are on that branch. It leaves the
workspace's base branch alone.

### From a script or agent

To submit a task from a file, replace `myproject` with your workspace
name. Review the instructions in `task.md` first.

```sh
cloudfield session - --workspace myproject --agent codex < task.md
```

Use the ID it prints in `cloudfield wait <session-id> --timeout 30m`.
Inspect the reason and who needs to act. Read `cloudfield logs <session-id>`
and `cloudfield sessions <session-id>` before answering a request.
Review the work before [publishing and closing](#8-review-and-publish-the-result).

`cloudfield wait` exits 0 when the session finished, 1 when it failed, 3 when it needs
attention (possibly from another member) by the [Needs you](failure-handling.md#needs-you) rule (a question, a
permission request, a `needs-input` or `blocked` report, or a disconnected
agent), 4 when it is parked with nothing pending, because its turn ended with
an `answered` report or no report or it went silent, and a message continues it (`cloudfield message
<session-id> "<reply>"`), 5 when its wait broke (a condition it waited on resolved
and the wake never reached the agent, or its source went unread for an hour; see [Waits Cloudfield can
check](failure-handling.md#waits-cloudfield-can-check)) and 124 on timeout.

**Developer nightly.** The CLI also exits 5 if the session is
[stalled](failure-handling.md#stalled) by `owed-wake` or `ready-not-queued`.
A `message-behind-turn` stall exits 3.

Before exiting it prints `session
<session-id> <state>: <reason>`, with the state as `cloudfield sessions` labels it. It keeps waiting
while the session waits on agents, CI or a process. When Cloudfield cannot vouch for that wait
it says so once on stderr: `session <session-id> still waits, but <condition>: status
unknown (last read 12m ago): <error>`. It also exits 1 on its
own error, such as an unknown session id, with the error on stderr and nothing on
stdout. `cloudfield sessions --needs-you` lists the sessions waiting on a member, then on stderr what each
needs from you with the command that answers it, or that it waits on another member, and
`cloudfield sessions <session-id>` prints that for one session on stdout. `cloudfield answer` allows a
permission request once or denies it once, never always.
`--json` on `cloudfield sessions <session-id>` and `cloudfield wait` prints the session as one JSON
object.

`cloudfield wait <session-id> <session-id> ...` waits on several sessions. It returns when the
first of them would end a wait on it alone, prints that session and exits with its code; when
more than one would, the first in the order given. A session already in such a state (finished,
failed, needs you, parked or a broken wait) ends the wait at once every time, so leave it out to
wait on the rest. It reads the sessions in the order given and stops at the one that ends the
wait, so an unknown id after that one is not reported. On timeout it prints every session, and
with `--json` nothing.

## Invite a teammate

In **Members**, click **Invite member** and enter their GitHub username, or
run `cfd invite --github <login> --workspace <workspace>`: a member reaches
only the workspaces they are granted. Tell them: they install Cloudfield on
their computer (step 1), click **Sign in with GitHub** in the app and
select **Join** beside your server. Roles, workspaces, the invite link and
the terminal steps are in [teams.md](teams.md#join-the-server).

## Prove the plumbing without an agent subscription

Use a disposable test server with a linked client. The `fake` agent
runs a repository script in the session without a provider account.
Do not stop a server that other people are using.

1. On the test server, stop the service with `sudo systemctl stop aether-server`.
   Run the server in the foreground in the same terminal.

   ```sh
   sudo CLOUDFIELD_FAKE_AGENT="sh /workspace/agent.sh" cloudfield-server serve
   ```

2. On your computer, start in a directory outside a repository. Create a
   new test repository and import it into a workspace named `demo`.

   ```sh
   (
     set -e
     mkdir demo
     cd demo
     git init -b main
     echo 'echo hello > result.txt' > agent.sh
     git add agent.sh
     git commit -m seed
     cloudfield workspace import "$PWD" --name demo
   )
   ```

3. Run `cloudfield session "write a result file" --workspace demo --agent fake`.
   Check for `result.txt` in the session's changes before closing.
4. Stop the foreground test server with Ctrl-C. Run
   `sudo systemctl start aether-server` to restore normal operation.

## Troubleshooting

| Error | Fix |
| --- | --- |
| `writing the unit and the config file needs root; re-run with sudo` | Run `sudo cfd-server setup`. |
| `Docker does not answer: ...`, then `Continue without Docker` | Install or start Docker on the server (`sudo systemctl start docker`), then run setup again. |
| `cli: dial <host>:2222: dial tcp <ip>:2222: connect: connection refused` | The server is not running, or the port is blocked. On the server, run `sudo systemctl enable --now aether-server` and check `systemctl status aether-server`. Open TCP 2222, or use the edge. |
| `not signed in to edge.cloudfield.ai; run: cloudfield login --edge https://edge.cloudfield.ai` | Run `cfd login`, then link again. |
| `edgeproto: claim code must look like <26-character server id>-xxxxxxxxxxxxxxxx` | The code was cut short. Copy the whole `<server id>-<secret>`, or pass the claim link in single quotes: `cfd link --claim '<claim link>'`. |
| `claim code is wrong`, `claim code expired` or `claim code has no attempts left` | On the server, `sudo cfd-server edge claim-code` prints a new link. |
| `... refused: server is not connected to the edge (HTTP 503)` | On the server, `sudo cfd-server edge status` says why: the service is stopped, still starting, or cannot reach the edge. |
| `device "<label>", signed in as <account>, is waiting for approval: this server is older ...` | The server runs a release that still approves each device. Its admin updates it, or runs the command the message prints on the server. |
| `ssh: unable to authenticate, attempted methods [none], no supported methods remain`, then `a link by address signs in with your tailnet login alone; ...` | A link by address signs in by tailnet login only, and the server did not get one: this computer is off the server's tailnet, or the server has tailnet sign-in off. Sign in through the edge instead: `cfd login`, then `cfd servers` ([teams.md](teams.md#join-the-server)). |
| `this server signs people in with GitHub, not SSH keys or invite codes: ...` | A client from before GitHub sign-in offered an SSH key or invite code. Update it, run `cfd login`, then `cfd servers` ([teams.md](teams.md#join-the-server)). A member who signed in by SSH key before asks a super admin to link them a GitHub account ([teams.md](teams.md#link-or-merge-sign-ins)). |
| `gitengine: mirror no-candidate for branch "<branch>": revision <sha> is waiting for an admin to adopt it; ...`, or **The server's copy is pending** in the dashboard | The mirror's current revision was never adopted. Check that `<sha>` is the upstream commit you expect, then an admin runs the `cloudfield workspace mirror adopt` command the error ends with, or, on the workspace's **Repository** page, opens **Advanced → Review source mirror** and clicks **Adopt candidate**. |
| `gitengine: workspace branch "main" has no commit` | A local-only workspace has no base yet. Push one: `git push aether main`. |
| `workspace "myproject" not found` or `--workspace is required when more than one workspace exists` | Pass a name that `cfd workspace list` prints. |
| `[cloudfield] the agent exited with code 127. This terminal is now a shell in /workspace. ...` in a Standard session | The agent is not installed in your environment; set it up as in step 5. The session stays open in a shell. Any other code is the agent's own exit status. |
| **The agent is not signed in** in an Enhanced session | Log the agent in from a terminal in the session, then send your message again. |
| `scheduler: insufficient host memory headroom: ...` | The server keeps 2 GiB (or a tenth of its memory) free, plus 512 MiB for each session that is starting and, for each saved session VM that wakes, the memory it saved. Free memory, or wait for other sessions to start. The error can instead say `the server stalled on memory for <n>% of the last 60s`: the server is blocked on memory even though some is free. See [Recover from memory pressure](failure-handling.md#recover-from-memory-pressure). |
| `runrepo: gh exited <n>: ...` in **Publish…** | The session's account has no working `gh` login. Connect GitHub as in step 5, then click **Refresh status**. |
| `session <id> not found; cloudfield sessions lists sessions` | Pass a session id that `cfd sessions` prints; `cfd sessions --all` also prints the finished sessions past the newest 100. |
| `no clone of workspace <id> is linked; in your clone of it run: cloudfield link <server> --repo . --workspace <id>` | `cfd pull` writes to the clone linked for the session's workspace, not the current directory. Run the printed command in your clone, or `cfd workspace import <path>`. |

Later failures, such as reboots, full disks and stalls, are in
[failure-handling.md](failure-handling.md).

## Starting over

[install.md](install.md) has the removal order for the server, the client and
your clones. Session containers outlive the server unit; remove them separately. A
reinstalled server has a new host key, so linking by address fails with
`knownhosts: key mismatch` until you run `ssh-keygen -R '[<server-host>]:2222'`
and the same with its IP address.
