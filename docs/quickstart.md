# Quickstart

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

A **workspace** is one repository, its **base branch** (the branch new sessions
start from), and the sessions started from it. Only an admin or super admin can create one, and the creator owns it ([workspace access](teams.md#workspace-access)).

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
→ Add repository** adds another repository later.

### Other sources

| Source | In **Add a workspace** |
| --- | --- |
| Public Git URL | **From a Git URL → Import repository**, then **Public HTTPS**. |
| Private Git URL | Same form with **Read-only deploy key**. Install the public key it shows at the Git host, then **Verify** and **Adopt candidate**. |
| A clone on your computer | **From a local clone → Create from local clone**, then push the base branch. Needs the desktop app or `cloudfield gui` on that computer. Or [from the CLI](#from-the-cli). |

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
3. Click **Install Codex**. Once installed, click **Copy login command**.
   Paste `codex login --device-auth` at the environment's shell prompt,
   review it and press Enter.
4. Open the printed URL in your browser and enter the one-time code.
   Click **Check**. Look for **Installed** and **Login found**, then **Done**.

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

In **First session** or **New session**, select your workspace, **Codex**
and **Enhanced**. Keep the default [permission](security.md#permission-tiers).
In **Task**, enter "Add a one-sentence project summary to README.md. Leave
it for me to review." Click **Launch**.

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

**Developer nightly.** The agent [names the branch](coordination.md#name-the-session-branch).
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
| **Changes** | The diff against the base branch |
| **Files** | The session's checkout. **Save** writes your edit into it. |
| **Browser** | A Chromium on the server beside the session, where `localhost` is the session's own app |

On a desktop window, sessions and views sit side by side as tiles. Hover a
session in the sidebar and click **Open to the side**, or drag it, a tab or a
view such as **Changes** to an edge of the page. **Split right** and **Split
down** are at the top right of the focused tile, with **Maximize** once there
are two tiles. Closing a
tab never ends its session.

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

When you are done, close the session: **Close session…** in its **More** menu, or
`cfd close <session-id> --outcome merged` (or `abandoned`). Both first list
what the close affects, such as an open pull request or a session waiting on
this one, and ask ([failure-handling.md](failure-handling.md#before-a-close)).
On v0.10.0, save ignored files first. You can use **Relaunch** or
`cloudfield reopen <session-id>` before the displayed deadline.

**Developer nightly.** Closing commits the
agent's latest work to the session's branch, then removes the sandbox, with
the files git ignores. **Resume** on the session's page or on its row in
any list, **Resume and send** with a message in its box, or
`cfd resume <session-id>` brings the session back with
its chat in a new sandbox on the session's branch
([Resuming an ended session](failure-handling.md#resuming-an-ended-session)).
When the checkout holds work the branch lacks, such as a stash, the server
keeps it, and Resume starts there
([A kept checkout](failure-handling.md#a-kept-checkout)).

`cfd pull <session-id>` fetches the branch, `cloudfield/<name>` under the
default prefix (`cloudfield/run-<task>-<id>` or `aether/run-<task>-<id>` for older
sessions), into the clone linked for its workspace, without merging. From
then on the session's agent can no longer rename it.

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

## Invite a teammate

In **Members**, click **Invite member** and enter their GitHub username, or
run `cfd invite --github <login> --workspace <workspace>`: a member reaches
only the workspaces they are granted. Tell them: they install Cloudfield on
their computer (step 1), click **Sign in with GitHub** in the app and
select **Join** beside your server. Roles, workspaces, the invite link and
the terminal steps are in [teams.md](teams.md#join-the-server).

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
cfd link <server-id> --workspace demo --repo "$PWD"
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
