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

Setup decides how your computer reaches the server. **Tailscale** is the
simplest: on a host where Tailscale runs, Enter at the tailnet question picks
it, and people link by this host's tailnet name with their tailnet login
([networking.md](networking.md#tailscale)). Otherwise setup turns on the
**edge**, a relay the Cloudfield project runs at `https://edge.cloudfield.ai`.
The server and your computer both dial out to it, so neither needs an open port.
SSH runs end to end through it: the edge cannot read your traffic, but sees
host names, IP addresses and who signs in ([edge.md](edge.md)). It signs
people in, so whoever controls the edge can sign in as any member.
`cfd-server config set edge-url ""` turns it off.

Setup asks these questions. Enter accepts the default shown in brackets:

| Prompt | Answer |
| --- | --- |
| `Continue without Docker` | Asked only when Docker does not answer. Enter stops with nothing written. Install or start Docker, then run setup again. |
| `SSH listen address for Cloudfield, not the system sshd` | Enter keeps `:2222`. |
| `Data directory` | Enter keeps `/var/lib/aether`. |
| `Use Tailscale to reach this server` | Asked only when Tailscale runs on this host. A **tailnet** is a private network made with Tailscale. Enter (yes) signs people in by their tailnet login; answer no when your computer is not on this tailnet, and setup turns tailnet sign-in off and uses the edge. |
| `Let anyone on the tailnet join ...`, `Dashboard HTTPS port` | Asked after a yes. Enter keeps admin approval for new members and the dashboard on port 443 for phones ([networking.md](networking.md#who-is-let-in)). |
| `Turn on the edge too` | Asked after a yes. Enter (no) keeps the edge off; yes also lets devices off the tailnet in. |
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

On a tailnet without the edge, item 2 only installs Cloudfield and item 3 is
`cloudfield link <tailnet name>`, this host's MagicDNS name, plus the
dashboard's `https://` address when setup turned it on. Any other setup
without the edge (no tailnet, `tailnet-sign-in = false`, or SSH bound to an
address off the tailnet) gets an item 1 that first turns the edge
on with `cloudfield-server config set edge-url https://edge.cloudfield.ai`,
and an item 3 that prints a claim code with `cloudfield-server edge claim-code`
before using it.

> [!WARNING]
> Whoever uses the claim link first becomes the server's super admin. It is
> valid for 30 minutes and 5 attempts. `sudo cfd-server edge claim-code`
> prints a new one until someone has joined.

Item 1 starts the server: run it now, on the server. Item 2 is step 1 on your
computer, if you have not done it, and with the edge signs you in. Item 3 is
step 3, so with the edge keep the claim code.

Setup never leaves a server with neither: the edge is how a person signs in
when the tailnet does not. Setup from an older release, such as v0.10.0, says
`aether` where these steps say `cloudfield`: the same CLI.

It worked if `sudo cfd-server edge status` shows `connection  connected since
<time>`, or without the edge, `systemctl status cloudfield-server` shows `active`.

### Set up over ssh, for agents and scripts

To drive setup from an agent over ssh, with no terminal on the server (`sudo`
there must not ask for a password), run the steps non-interactively:

```sh
ssh <user>@<server> 'curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --role none'
ssh <user>@<server> 'sudo cloudfield-server install --edge-url https://edge.cloudfield.ai'
ssh <user>@<server> 'sudo systemctl daemon-reload && sudo systemctl enable --now aether-server'
ssh <user>@<server> "timeout 300 sh -c 'until sudo cloudfield-server edge status >/dev/null; do sleep 5; done'"
ssh <user>@<server> 'sudo cloudfield-server edge claim-code'
```

If the wait times out, `sudo cloudfield-server edge status`
prints the `connection` line that says why; fix that before you claim. The
claim code goes to step 3: `cfd login`, then `cfd link --claim <code>`.

## 3. Link from your machine

Do this on your computer, with the claim link step 2 printed. Linking saves
the server in your client config. The first person to claim a fresh server
becomes its **super admin**; there is no password.

The desktop app opens on **Sign in to Cloudfield** until this computer is
linked:

1. Click **Sign in with GitHub**. Your browser opens the sign-in page; enter
   the code the app shows there.
2. The app lists **Your servers**: the servers your GitHub account reaches.
   Paste the claim link into **Have a link to a server?** and click
   **Use link**. A **Your new server** row appears; click **Claim**.

Opening the claim link on your computer opens the same screen with the link
filled in, so after signing in you only click **Claim**. An invite link from
an admin works the same way and makes a row with **Join**. A server already
in the list opens with **Open**, and one an admin invited you to comes first,
`Invited as <role>`, with **Join**; the first time on a computer, the row shows the
server's ID and goes on only on **Trust and open** (**Trust and join**), so
check that ID with the person who runs the server (`sudo cfd-server edge
status` prints it). With no servers the screen says `No servers yet.`, names
the account to invite, and shows the install command under **Set up your own
server**. Signed in with the wrong GitHub account, click **Sign out** beside
its name. When this computer is already linked through that account, it asks
first: signing out disconnects that server until you sign in again.

Or in a terminal:

- On a tailnet: `cfd link <server-host>`.
- Through the edge: run `cfd login`, open the address it prints, sign in
  with GitHub, and enter the code on that edge page. Then run
  `cfd link --claim '<claim link>'`, or
  `cfd link --claim <server id>-<secret>`.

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

On a tailnet the server knows you by your tailnet login. Everywhere else it
knows you by the GitHub account you signed in with; SSH keys sign nobody in
([networking.md](networking.md)).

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
4. Log in, in the terminal that opens. The login command is already typed, for
   example `claude` (then `/login`) or `codex login --device-auth`.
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

Without a terminal (an agent's shell, CI), `agent add` installs the agent and
prints the end of the install log. `agent login` prints a device code for
Codex; Claude Code and the others need the human at a terminal, or an API key
([harnesses.md](harnesses.md#use-an-api-key)). `cfd account usage` asks the
vendor whether the login works. Logins and limits per agent:
[harnesses.md](harnesses.md).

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
which always launches at Default. In **New session**, **Permission** at the top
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
`A-Za-z0-9._-` become `-`), on its own session branch `cloudfield/run-<task>-<id>` in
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
use the [Android app](install.md#android-app) or the tailnet dashboard
([networking.md](networking.md#the-dashboard)).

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

When you are done, close the session: **Close session…** in its **More** menu, or
`cfd close <session-id> --outcome merged` (or `abandoned`). Both first list
what the close affects, such as an open pull request or a session waiting on
this one, and ask ([failure-handling.md](failure-handling.md#before-a-close)).
Closing commits the
agent's latest work to the session's branch and keeps the sandbox up to 30 days
(`--run-container-ttl`; 7 for a Standard or mode-switched session on a Docker host), less once the server's disk is 85% full. Until then the **Relaunch** button where the message
box sat, **Relaunch** in the **More** menu, or `cfd reopen <session-id>` brings
the session back with its chat and files
([Relaunching a closed session](failure-handling.md#relaunching-a-closed-session)). The days stop counting while the session is
live again and start over when you close it.

`cfd pull <session-id>` fetches the branch, `cloudfield/run-<task>-<id>`
(`aether/run-<task>-<id>` for older sessions), into the clone linked for its
workspace, without merging.

### From a script or agent

For scripts and coding agents. Skip it when you work by hand.

```sh
cfd session - --workspace myproject --agent claude < task.md
cfd wait run-d6ay38tj8j --timeout 30m
cfd logs run-d6ay38tj8j
cfd sessions run-d6ay38tj8j
cfd answer run-d6ay38tj8j req-7 allow-1
cfd publish run-d6ay38tj8j
cfd close run-d6ay38tj8j --outcome merged
cfd pull run-d6ay38tj8j
```

`cfd wait` exits 0 when the session finished, 1 when it failed, 3 when it needs
you by the [Needs you](failure-handling.md#needs-you) rule (a question, a
permission request, a `needs-input` or `blocked` report, or a disconnected
agent), 4 when it is parked with nothing pending, because its turn ended with
an `answered` report or no report or it went silent, and a message continues it (`cfd message
<session-id> "<reply>"`), 5 when its wait broke (a condition it waited on resolved
and the wake never reached the agent, or its source went unread for an hour; see [Waits Cloudfield can
check](failure-handling.md#waits-cloudfield-can-check)) or it is
[stalled](failure-handling.md#stalled) by `owed-wake` (mail it was to be
woken by sat unread for 10 minutes and no turn started) or `ready-not-queued`
(a pull request it waits on can merge and nobody queued it; a
`message-behind-turn` stall exits 3), and 124 on timeout.
Before exiting it prints `session
<session-id> <state>: <reason>`, with the state as `cfd sessions` labels it. It keeps waiting
while the session waits on agents, CI or a process. When Cloudfield cannot vouch for that wait
it says so once on stderr: `session <session-id> still waits, but <condition>: status
unknown (last read 12m ago): <error>`. It also exits 1 on its
own error, such as an unknown session id, with the error on stderr and nothing on
stdout. `cfd sessions --needs-you` lists the sessions waiting on a member, then on stderr what each
needs from you with the command that answers it, or that it waits on another member, and
`cfd sessions <session-id>` prints that for one session on stdout. `cfd answer` allows a
permission request once or denies it once, never always.
`--json` on `cfd sessions <session-id>` and `cfd wait` prints the session as one JSON
object.

`cfd wait <session-id> <session-id> ...` waits on several sessions. It returns when the
first of them would end a wait on it alone, prints that session and exits with its code; when
more than one would, the first in the order given. A session already in such a state (finished,
failed, needs you, parked or a broken wait) ends the wait at once every time, so leave it out to
wait on the rest. It reads the sessions in the order given and stops at the one that ends the
wait, so an unknown id after that one is not reported. On timeout it prints every session, and
with `--json` nothing.

## Prove the plumbing without an agent subscription

The CLI-only agent `fake` runs a script from your repository, so you can try
the whole path without a vendor login. On the server, stop the service and run
it in the foreground with the script (a session's checkout is at `/workspace`):

```sh
sudo systemctl stop cloudfield-server
sudo CLOUDFIELD_FAKE_AGENT="sh /workspace/agent.sh" cfd-server serve
```

On your computer, create a throwaway repository. `cfd link --repo` adds an
`aether` remote to it, and the push gives the workspace its base branch. Give
the script a few seconds before you close the session:

```sh
mkdir demo && cd demo && git init -b main
echo 'echo hello > result.txt' > agent.sh
git add -A && git commit -m seed
cfd workspace add demo --base main
cfd link <server-address-or-id> --workspace demo --repo "$PWD"
git push aether main
cfd session "write a result file" --workspace demo --agent fake
cfd close <session-id> --outcome merged
cfd pull <session-id>
```

It worked if the pulled branch has a commit that adds `result.txt`. Stop the
foreground server with Ctrl-C, then `sudo systemctl start cloudfield-server`.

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
| `ssh: unable to authenticate, attempted methods [none], no supported methods remain`, then `a link by address signs in with your tailnet login alone; ...` | A link by address signs in by tailnet login only, and the server did not get one: this computer is off the server's tailnet, or the server has tailnet sign-in off. Sign in through the edge instead: `cfd login`, then `cfd link '<invite link>'` ([teams.md](teams.md#through-an-edge)). |
| `this server signs people in with GitHub, not SSH keys or invite codes: ...` | A client from before GitHub sign-in offered an SSH key or invite code. Update it, run `cfd login`, then link with the invite link an admin sends you ([teams.md](teams.md#through-an-edge)). A member who signed in by SSH key before asks a super admin to link them a GitHub account ([teams.md](teams.md#link-or-merge-sign-ins)). |
| `gitengine: mirror no-candidate for branch "<branch>": revision <sha> is waiting for an admin to adopt it; ...`, or **The server's copy is pending** in the dashboard | The mirror's current revision was never adopted. Check that `<sha>` is the upstream commit you expect, then an admin runs the `cloudfield workspace mirror adopt` command the error ends with, or, on the workspace's **Repository** page, opens **Advanced → Review source mirror** and clicks **Adopt candidate**. |
| `gitengine: workspace branch "main" has no commit` | A local-only workspace has no base yet. Push one: `git push aether main`. |
| `workspace "myproject" not found` or `--workspace is required when more than one workspace exists` | Pass a name that `cfd workspace list` prints. |
| `[cloudfield] harness exited with code 127` in a Standard session | The agent is not installed in your environment; set it up as in step 5. The session stays open in a shell. Any other code is the agent's own exit status. |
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
