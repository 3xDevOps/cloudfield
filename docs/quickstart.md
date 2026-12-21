# Quickstart

[Start here](../user-docs/README.md) to set up a server or join your team.

Start a Codex session on your Linux server, review its change on your
computer and open a GitHub pull request. A **session** is one agent working
on one task in its own sandbox and Git branch.

These steps follow v0.10.0. Check the version after installing. **Developer
nightly** notes cover the newer setup for people iterating on Cloudfield
([release channels](install.md#release-channel)).

- **Server** - Linux (amd64 or arm64) with sudo, systemd, Docker Engine,
  git and `ssh-keygen`. Allow at least 2.5 GiB of available memory and 6 GiB
  of free disk plus space for images. Check the
  [server prerequisites](install.md#server-prerequisites) first.
- **Your computer** - Linux, macOS or Windows. Install the client here.
- **Accounts** - a GitHub repository with at least one commit. You must be able
  to push a branch and open a pull request. Use a ChatGPT account with
  Codex access and device code login enabled. [Agents](harnesses.md) covers other CLIs.

If a teammate invited you, install only the client in step 1. For an
invitation link, run `cloudfield login` on your computer, then
`cloudfield link '<invite link>'`. Replace the quoted URL with the whole
private link and keep the quotes. On Windows, use PowerShell and
`aether.exe link '<invite link>'` to pass the URL directly.
Wait for device approval if requested. A server ID alone is insufficient.
For a direct address or invite code, [choose your connection](networking.md#which-path-to-use).
Check `cloudfield workspace list` and continue at step 5.

For help from a coding agent, install the client first and give it the
prompt from `cloudfield help agents`. This reads the installed guide.
See the [glossary](README.md#concepts) for Cloudfield terms.

## 1. Install

Run the install script in a terminal on each Linux or macOS machine.

```sh
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh
```

At the `role` prompt, answer `server` on the server. It installs
`cloudfield-server` and `cloudfield` in `/usr/local/bin` with `sudo`, then starts the
setup in step 2. Answer `client` on your computer. It installs the `cloudfield` CLI
in `~/.local/bin` without `sudo`, then builds the desktop app with `cloudfield gui
build`, which downloads Electron and takes a few minutes. If `~/.local/bin` is
not on your `PATH`, the script prints the line that adds it.

On Windows, run the installer in PowerShell. It installs the CLI and the
desktop app without administrator rights:

```powershell
powershell -ExecutionPolicy ByPass -c "irm https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.ps1 | iex"
```

Check `cloudfield version` on your computer and `cloudfield-server version`
on the server after setup. Open a new terminal if the installer changed
your PATH. You may see `aether` and `aether-server` in the output. These
[older names](install.md#old-names) run the same programs. Where later
examples use `cfd` and `cfd-server`, type `cloudfield` and
`cloudfield-server`. The short names may be missing on macOS.

[install.md](install.md) covers every platform, `--role none` (binaries only),
upgrades and removal.

## 2. Start the server

Do this on the server. Answering `server` already ran setup. If you skipped it,
run `sudo cloudfield-server setup`.

This walkthrough uses the **edge**, Cloudfield's relay at
`https://edge.cloudfield.ai`. Both machines dial out. SSH runs end to end.
The relay handles GitHub sign-in and sees host names, IP addresses and
who signs in ([edge details](edge.md)). You need no inbound port for it.

Setup asks these questions. Enter accepts the default shown in brackets:

| Prompt | Answer |
| --- | --- |
| `Continue without Docker` | Asked only when Docker does not answer. Enter stops with nothing written. Install or start Docker, then run setup again. |
| `SSH listen address for Cloudfield, not the system sshd` | Enter keeps `:2222`. |
| `Data directory` | Enter keeps `/var/lib/aether`. |
| `Use Tailscale to reach this server` | If asked, answer no to follow this relay walkthrough. |
| `Choose 1 or 2` | Choose `1` for invited accounts to join with GitHub or `2` to require approval for new devices too. Setup has no default. |
| `Write it` | Enter writes `/etc/aether/server.conf` and the systemd unit. |
| `Let agents use Docker inside their sessions?` | Enter installs Sysbox, the container runtime that lets agents run Docker inside their sessions (Ubuntu and Debian only). |

**Developer nightly.** On a new server setup uses GitHub through the
edge and skips the Tailscale and device approval questions.

Keep the claim link and code that setup prints. Start the service on the
server. The systemd unit still uses the name `aether-server`.

```sh
sudo systemctl daemon-reload && sudo systemctl enable --now aether-server
```

> [!WARNING]
> Whoever uses the claim link first becomes the server's super admin. It is
> valid for 30 minutes and 5 attempts. `sudo cloudfield-server edge claim-code`
> prints a new one until someone has claimed the server.

Run `sudo cloudfield-server edge status` on the server. Wait for
`connected since` on the `connection` line before continuing. If it
stays disconnected, read the error and check
`sudo journalctl -u aether-server -n 50`.

### Set up over ssh, for agents and scripts

Skip this if you ran setup. For an unattended install, run the
[installer](install.md#the-install-script) with `--role none` on the server.
On v0.10.0, `sudo cloudfield-server install` needs both
`--edge-url https://edge.cloudfield.ai` and the owner's choice of
`--edge-access account` or `--edge-access approved-devices` for this route.
Add `--sysbox=false` to skip Docker inside sessions. Start the service and
check the connection as above, then run `sudo cloudfield-server edge claim-code`.

**Developer nightly.** Omit `--edge-access`. The hosted edge is on by
default for new installs.

## 3. Sign in and claim your server

On your computer, choose one route. Use the GitHub account that should own
the server.

- **Desktop app** - in **Onboarding → Connect**, choose **Cloudfield relay**
  and **Sign in with GitHub**. Open the address shown and confirm the code.
  Paste the claim link into **Claim or invite link** and click **Claim and
  link**. Look for **Connected**.
- **Terminal** - run `cloudfield login`, open the printed address and enter
  the code. Run `cloudfield link --claim <code>`, replacing `<code>` with the
  full claim code from step 2. Use the code on Windows too. A link with
  `&` can break in the Windows command wrapper. Check for your role
  `(super_admin)` in the output.

**Developer nightly.** In **Sign in to Cloudfield**, choose **Sign in with
GitHub**. Under **Your servers**, paste the link into **Have a link to a
server?**, click **Use link**, then **Claim**.

`cloudfield status` shows where you are:

- What this computer is linked to: the edge it is signed in to, the server and
  your role.
- The workspaces, and which agents your environment has installed and whether
  their login file is there.
- The command for the next missing step. It is prefixed `an admin runs:` or
  `a human runs in a terminal:` when it is not yours or needs a terminal.

`cloudfield status --json` prints the same as one JSON object. When the server
cannot be reached, `cloudfield status` prints what this computer holds and the
error, then exits 1.

Optional - set the name and email your agents commit as with
`cloudfield member git --name "<your name>" --email "<your email>"`.

## 4. Create a workspace

A **workspace** is one repository, its **base branch** (the default starting
point), and the sessions started from it. Only an admin or super admin can create one, and the creator owns it ([workspace access](teams.md#workspace-access)).

Open the **dashboard**, the web app where you work with Cloudfield. The desktop
app shows it, and so does `cloudfield gui`, which serves it in a browser tab from
your computer. It shows **Onboarding** (**Repository**, **Agent**, **First
session**, which match steps 4 to 6 here) until you finish. If you linked
in a terminal, it opens at **Board** instead; click **Add your repository**
there. **Settings → General → Setup guide → Open guide** reopens onboarding.

### GitHub repository

1. In **Onboarding → Repository**, under **From GitHub**, click **Add GitHub
   repository**.
2. Click **Connect GitHub**, then **Copy code and open GitHub**. Enter the code
   on GitHub and authorize **GitHub CLI**, which Cloudfield uses to connect. The
   dialog shows **Connected as `<login>`** by itself.
3. Choose the GitHub repository you want Codex to work in.
4. Check the workspace name and branch. Keep **Publish changes to** set to
   a repository you can push to. Use **Advanced** to choose your fork.
5. Click **Review repository**. The server creates the workspace and fetches
   the branch.
6. Check the **Revision**, then click **Use repository**. That exact commit
   becomes the workspace's base.

It worked if onboarding moves on to **Agent**, and the workspace is in the
sidebar's workspace switcher.

Cloudfield saves the GitHub connection in your [home](environment-home.md)
on the server. Sessions you launch use it to push, and the server uses
it for later fetches. If the fetch fails, the workspace still exists:
click **Retry fetch**, or **Source settings** to reconnect. **Settings → GitHub
→ Add repository** adds another repository later. To connect one to an existing
workspace, use **Workspace settings → Repository → Choose from GitHub**
([connect a source](teams.md#source-mirror)).

### Other sources

| Source | In **Add a workspace** |
| --- | --- |
| Public Git URL | **From a Git URL → Import repository**, then **Public HTTPS**. |
| Private Git URL | Same form with **Read-only deploy key**. Install the public key at the Git host, then **Continue to workspace settings → Fetch branch → Use this commit**. |
| A clone on your computer | **From a local clone → Create from local clone**, then push the base branch. Needs the desktop app or `cloudfield gui` on that computer. Or [from the CLI](#from-the-cli). |

**Developer nightly.** Linking a local clone adds the remote. Choose **Push now**
or run the displayed Git command to put the branch on the server.

[teams.md](teams.md) covers each source. A workspace can also run a setup script
(such as `npm ci`) and set variables in new sessions: **Environment** on its
**Repository** page, or `cloudfield workspace env`
([environments.md](environments.md#workspace-environment)).

### From the CLI

As an alternative to the dashboard, run `cloudfield github connect` on
your computer. Follow the device prompt if shown. This authorizes repository
access separately from signing in to Cloudfield.

Run `cloudfield workspace import https://github.com/OWNER/REPO` with your
repository's URL. Check the fetched branch and commit against GitHub, then
run the printed `workspace mirror adopt` command to accept that commit.
Keep the workspace name for step 6.

For a local clone instead, `cloudfield workspace import ~/code/myproject`
pushes its checked-out branch to the server. To publish a pull request,
check the workspace's push destination first.

## 5. Set up your agent

Your **environment** is your personal sandbox on the server. Cloudfield
installs Codex there when you ask. Its login persists across workspaces.
Choose one setup method.

1. In **Onboarding → Agent**, or on the **Agents** page, click **Set up**
   beside Codex.
2. Choose **Enhanced**. **Standard** is the agent's own terminal, as on
   your computer. **Enhanced** shows its messages, tool calls, file changes and
   approvals as dashboard controls. In both modes, the agent acts without
   asking by default. See [Enhanced sessions](enhanced-sessions.md).
3. Click **Install Codex**.

   **Developer nightly** — Choose **ChatGPT device code → Start device
   sign-in** for your ChatGPT plan. Follow the browser prompt and choose
   **Done** in the dialog.

   **v0.10.0** — Click **Copy login command**. Paste
   `codex login --device-auth` at the environment's shell prompt, review it
   and press Enter. Open the printed URL in your browser and enter the
   one-time code. Click **Check**.
4. **Both versions** — Look for **Installed** and **Login found**, then
   **Done**.

**CLI alternative.** Run each command on your computer. On v0.10.0 the
first two commands attach to your environment's main terminal. Make sure
it is at a shell prompt before each command. Before you type `exit` to
return to your computer, save and finish work in other environment
tabs. Exiting the main shell stops them all.

1. Run `cloudfield agent add codex --enhanced`. Wait for installation to finish.
2. Run `cloudfield agent login codex`. Complete the browser step above.
3. Run `cloudfield agent list`. Check the Codex row for `yes` under
   `INSTALLED`, `installed` under `ENHANCED` and `found` under `LOGIN`.
   This checks for a login file. `cloudfield account usage` checks the subscription.

**Developer nightly.** Install and sign-in open their own tabs and close
them on success. In the dashboard, follow the sign-in dialog. See
[Codex sign-in](harnesses.md#codex) for API billing.

### Upload agent configuration

Optional: copy your own agent settings to the server.

Settings, instruction files such as `CLAUDE.md`, commands, skills, hooks and MCP
configuration live in a directory such as `~/.claude`; sessions read the same path
in your home on the server. To copy yours, open **Agents → Agent config files**,
click **Copy prompt**, and paste it into an agent on the computer that has your
configuration (it needs the `cloudfield` CLI, linked). Review the preview before
approving the upload. [Upload and edit
configuration](environment-home.md#upload-and-edit-configuration) lists the
commands, what is left out and the errors.

### Connect GitHub for publishing

Skip this if you connected GitHub in step 4. Otherwise open **Agents →
GitHub → Connect GitHub**. As a collaborator, run the login command the
dialog shows in the environment terminal. Complete the browser step and
click **I've logged in**. An admin can also run `cloudfield github connect`
on their computer and approve the code at github.com/login/device.
[Check your connection](environment-home.md#from-the-cli) before publishing.

## 6. Launch a session

In **First session**, or on the **New session** page, select your workspace,
**Codex** and **Enhanced** (on the page, they sit under the task box). Keep the
default [permission](security.md#permission-tiers). In the task box, enter "Add
a one-sentence project summary to README.md. Leave it for me to review." Click
**Launch**, or press Enter on the page. The page stays until the session is on
screen, then hands over to it: in Enhanced its box moves to the bottom of the
chat and your task becomes the first message. A refused launch leaves the page
as it was, with the server's reason above the box.

Or run this on your computer, replacing `myproject` with your workspace name.

```sh
cloudfield session "Add a one-sentence project summary to README.md. Leave it for me to review." --workspace myproject --agent codex --mode enhanced
```

It prints `session <session-id> running`. `--mode` picks `standard`, `enhanced`
or `background`; without it, the session is Enhanced when the agent's Enhanced
mode is installed, and Standard otherwise. `--model` picks the model,
`--effort` the effort or thinking level
([harnesses.md](harnesses.md#choose-an-effort)), and `--permission` what the
agent may change outside its checkout: `root`, `default` (the default) or
`isolated` ([permission tiers](security.md#permission-tiers)).
The first session on a server pulls the environment image, so it starts slower. To
let an agent hand parts of a task to other agents, see [subsessions](teams.md#subsessions).

**Developer nightly.** By default the agent [names a new branch](coordination.md#name-the-session-branch).
In **New session**, open **More options** and select the branch beside **New branch** to start elsewhere.
Use **Continue** to work on that branch, or select an open GitHub pull request
by title or number. Launch only code you trust: setup scripts can run in your
sandbox. [Branch choices and CLI examples](teams.md#working-on-branches).
A launch can [wait for room](agents.md#6-launch-the-first-session).
Ctrl-C while waiting cancels the launch.

If a launch is interrupted or the reply gets lost, look for a retry
command with `--idempotency-key`. Use that exact command. It returns
the session if it already started or starts it once otherwise.

Find the session under **Working** on the **Board** (**Home** on a
developer nightly) or in `cloudfield sessions`. Use its actual ID in place
of `<session-id>` below.

### Working across repos

Optional: skip it on your first session, and go on to step 7.

A session belongs to one **primary** workspace, checked out at `/workspace`. Add
`--repo <workspace>` (repeatable) to check out other existing workspaces beside
it:

```sh
cloudfield session "rename the /users endpoint in the API and the web client" \
  --workspace web --repo api --repo shared-types --agent codex
```

Each extra repo is cloned to `/repos/<workspace name>` (characters outside
`A-Za-z0-9._-` become `-`), on its own session branch in
its own workspace. The agent's startup prompt lists the extra paths. The
dashboard shows each repo on the session page, and the per-session Git, pull request
and **Changes** methods take a `repo` (the repo's workspace ID) to pick one;
without it they act on the primary repo.

**Changes** compares each repo with its base at launch. Open **Files** beside
**Changes** to start in the same repo. You can then switch repos independently.
The tree leaves out linked worktrees.

`cloudfield files cat <workspace|session-id> <path>` writes the exact bytes
to standard output. Redirect binary files to a file. Above 64 MiB the command
fails without writing a partial file.

A launch is all or nothing. If any repo cannot be checked out, no session starts
and the error names that repo:

```
session run-d6ay38tj8j failed: provisioning: create checkout: repo "api" (workspace 01m2xwb3es63c0cs0e7aewqpeq): gitengine: base commit "..." is unavailable
```

Limits: extras must already exist as workspaces and cannot repeat or include the
primary one. The setup script, environment, agent account and budget are the
primary workspace's. `cloudfield pull <session>` fetches each repo's branch into the
clone linked for its workspace and skips, naming it, an extra repo with no
linked clone. Evidence packets cover the primary repo only, and the dashboard's
Compare menu is the primary repo's.
Extra branches are published to their own workspaces; closing the session commits
and publishes every repo. Each pull request is per repo; there is no cross-repo
merge. A subsession inherits its parent's extra repos ([teams.md](teams.md#subsessions)); templates use one workspace.

## 7. Watch it

The **Board** groups sessions into **Needs you**, **Working** and **Finished**.
Open a session to see its views:

| View | Shows |
| --- | --- |
| **Chat** | An Enhanced session's messages, tool calls and approvals, with a message box |
| **Terminal** | A Standard session's agent terminal, and extra shells in its container |
| **Changes** | The session's edits, starting at the commit you launched from |
| **Files** | The session's checkout. **Save** writes your edit into it. |
| **Browser** | A Chromium on the server beside the session, where `localhost` is the session's own app |

On a desktop window, sessions and views sit side by side as tiles. Hover a
session in the sidebar and click **Open to the side**, or drag it, a tab or a
view such as **Changes** to an edge of the page. **Split right** and **Split
down** are at the top right of the focused tile, with **Maximize** once there
are two tiles. Closing a
tab never ends its session.

### The status pill

The pill at the right end of every page's toolbar counts what needs you,
the sessions that failed and the ones working, for example
`3 need you / 1 failed / 2 working`. Its first number is the count on the
**Needs you** tab. A failed session waits there until it is opened, so it
counts in both of the first two numbers. The pill reads **All quiet** when
nothing works or waits. On a computer, when a session starts needing you,
fails or finishes, the pill names it for six seconds.

Click the pill, or press **Cmd+J** on macOS or **Alt+J** on Windows and
Linux, to open the status panel. It lists what needs you, with the same
answers as the **Needs you** page. It also lists the sessions working, with
their to-dos where the agent reports them, and those that finished since
anyone opened them. **Esc** closes it. Inside a terminal on Windows
and Linux, Alt+J stays with the terminal, so click the pill there.

From the CLI, on your computer:

- `cloudfield message <session-id> "also update the README"` messages the agent and
  prints the receipt (`delivered`, or `queued` for the member in control).
  Before the session id, `--attach <path>` sends a file with it and `--steer`
  adds it to an Enhanced agent's running turn
  ([Messages and notes](terminal.md#messages-and-notes)).
- `cloudfield logs <session-id>` prints what the agent did as plain text.
  `--follow` keeps printing an Enhanced session's conversation as it is written.
- `cloudfield attach <session-id>` attaches your terminal to a Standard session's agent.
  Every key, Ctrl-C included, goes to the agent; close the terminal to detach,
  and the session keeps going. `cloudfield attach --read-only <session-id>` only watches.

For VS Code, Cursor or Zed, run `cloudfield ssh-config` once, then **Open in
editor…** in the session's **More** menu ([terminal.md](terminal.md)). On a phone,
use the [Android app](install.md#android-app) in **Cloudfield Edge** mode.

## 8. Review and publish the result

If Codex finishes and you see **Mark complete?**, choose **Review later**
to keep the session open for publishing.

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

**CLI alternative.** Review **Changes** before publishing. If the edit
is uncommitted, run
`cloudfield message <session-id> "Commit the reviewed README.md change"`
and wait for the commit. Then run `cloudfield publish <session-id>` while
the session is open. It pushes only commits. Check the pull request link.

**Before closing**, check **Changes** against the pull request. Commit and publish
any remaining changes you want reviewed with **Publish…**. Copy out files you need that
Git ignores and anything you want to keep from `/tmp`.

**Developer nightly.** To push without opening a pull request, clear
**Open a pull request** and choose **Push branch**. To finish without
merging, use **Mark complete** or `cloudfield close <session-id> --outcome completed`.
Neither closing nor marking complete pushes upstream.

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

Follow [Invite a teammate](teams.md#invite-a-teammate) to give them access
to your workspace. Send the invitation link privately. On v0.10.0 they
need the link to [join](teams.md#join-with-your-invitation), even if they
already signed in with GitHub.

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
| `gitengine: mirror no-candidate for branch "<branch>": revision <sha> is waiting for an admin to adopt it; ...`, or **Review required** in the dashboard | A workspace admin must check the commit against the upstream branch. Open **Workspace settings → Repository → Review commit** and click **Use this commit**, or run the `cloudfield workspace mirror adopt` command at the end of the error. |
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
