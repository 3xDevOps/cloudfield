# Set up and drive Cloudfield from a coding agent

This guide is for a coding agent, such as Claude Code, Codex or opencode,
working in a shell on a developer's computer. With it the agent installs
Cloudfield, sets up the server over ssh, and launches and follows sessions through the
`cloudfield` CLI. The human keeps every sign-in, approval and secret.

Cloudfield's terms: the **server** is the Linux machine where agents run
(`cloudfield-server`); this computer is a **client** (`cloudfield`). A **workspace** is
one repository on the server. A **session** is one agent working on one task in its
 own sandbox (a container or virtual machine), with its own git checkout. The
**edge** is a relay with GitHub sign-in at `https://edge.cloudfield.ai` that the
server and clients dial out to, so neither needs an open port. The
[glossary](README.md#concepts) has the rest.

`cloudfield <command> --help` prints any command's usage, flags and an example.
`cloudfield help agents` prints this guide.

This guide assumes the project relay. For a self-hosted relay, check
[the sign-in address](teams.md#another-edge) before adding a laptop.

## The prompt

The human pastes this into their coding agent:

```text
Set up Cloudfield on my server and this computer, or do this Cloudfield task: <task>.
Read the guide first: run `cloudfield help agents` (use `aether` wherever
`cloudfield` is not found), or if neither is installed, fetch
https://raw.githubusercontent.com/3xDevOps/cloudfield/main/docs/agents.md

Rules:
1. Run `cloudfield status` first, if Cloudfield is installed, and do only what
   is missing.
2. Before you change anything, ask me every question you need in one message:
   - the server as user@host, and whether that user is root or has
     passwordless sudo
   - which coding agent, and whether it signs in with a subscription or an
     API key
   - which repository: a path on this computer or a GitHub URL
   - whether sessions may use Docker inside them, which installs Sysbox and
     changes /etc/docker/daemon.json on the server
   - for a new v0.10.0 server, whether each new device needs approval
     (approved-devices) or GitHub sign-in suffices for a member (account)
   - CLI only, or the desktop app too
3. Never ask me for a password, sudo password, token or key in chat.
4. Hand every sign-in to me as "open this URL and enter this code", then wait
   for it to finish.
5. Never invite anyone unless I ask you to. Leave member, device and session
   approvals to me.
6. Ask before anything that costs money or publishes: firewall changes,
   deploy keys, pushes to GitHub, pull requests.
7. If a command fails, stop and show me the real error and the command it
   names. Do not work around a check.
```

## Before you start

- **Human** marks a step only the human does, in their own terminal or
  browser.
- `cloudfield login --json`, `cloudfield github connect` and `cloudfield agent login codex`
  print a URL and a code, then wait until the human finishes or the code
  expires after 10 to 15 minutes. Run them in the background with output to a
  file, give the human the URL and code, and wait for the command to exit 0.
- `cloudfield wait` runs until the session needs something or its `--timeout`. Run it
  in the background too, or give it a `--timeout` shorter than your shell
  tool's limit and repeat it.
- `cloudfield status` prints what this computer is linked to and a `next` line with
  the command for the first missing step. `an admin runs:` or
  `a human runs in a terminal:` before it means it is not yours to run.
  `cloudfield status --json` prints the same as one object.

## Set up

### 1. Install the CLI on this computer

CLI only, into `~/.local/bin`, without `sudo`:

```sh
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --client --role none --bin-dir "$HOME/.local/bin"
```

With the desktop app too (it downloads Electron and takes a few minutes):

```sh
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --role client
```

Check with `cloudfield version`. On Windows, follow
[install.md](install.md#windows-install-script).

### 2. Install the server over ssh

The server needs Linux, Docker Engine and git, and at least 2.5 GiB of
available memory ([install.md](install.md#server-prerequisites)). These need a
user that is root or has passwordless `sudo`. If `sudo` asks for a password,
**Human:** run each command below in their own terminal as
`ssh -t <user>@<host> '...'`.

The first `ssh` to a new server fails without a terminal to confirm its host
key. **Human:** ssh to it once and check the key. Never pass
`StrictHostKeyChecking=no` or `accept-new`.

On a fresh v0.10.0 server, run the following over SSH, one step at a time.

1. Install the binaries with
   `curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --role none`.
2. Run `sudo cloudfield-server install --edge-url https://edge.cloudfield.ai --edge-access <policy> --tailnet-require-key`.
   Replace `<policy>` with the human's choice of `approved-devices` or
   `account`. The `--tailnet-require-key` flag matches declining Tailscale
   sign-in during setup. Add `--sysbox=false` unless the human allowed
   Docker inside sessions.
3. Run `sudo systemctl daemon-reload && sudo systemctl enable --now aether-server`.
4. Check `sudo cloudfield-server edge status`. Exit 3 means the server
   is still connecting or cannot connect. Show the human the `connection`
   line if it stays disconnected. Continue once the command exits 0.

**Developer nightly.** On `main` omit both `--edge-access <policy>` and
`--tailnet-require-key`.

If `install` prints a `warning:` line or `Docker does not answer`, show it to
the human before you go on.

### 3. Sign in and claim the server

```sh
cloudfield login --json
```

**Human:** open `verification_uri` from the first JSON line, sign in with
GitHub and enter `user_code`. The second line reads `"state":"signed_in"`.
In your own terminal on the server, run `sudo cloudfield-server edge claim-code`.
On your computer, run `cloudfield link --claim <code>` with that private
code within 30 minutes. Look for `claimed server` and `(super_admin)`.
If the code expires, print a new one on the server.

### 4. Add the repository

```sh
cloudfield workspace import ~/src/app
cloudfield workspace import https://github.com/acme/app
```

A path imports the clone and pushes its checked-out branch to the server. A
GitHub URL needs GitHub connected first ([Publish](#bring-results-back-and-publish)
shows `cloudfield github connect`). It prints `fetched <branch> at <commit>` and
the adopt command's workspace, generation and commit: show the human the commit
and, once they confirm it, run
`cloudfield workspace mirror adopt --workspace <workspace-id> --generation <n> --commit <commit> --yes`
with those values.

### 5. Install and sign in the agent

```sh
cloudfield agent add claude
```

The agent signs in inside the human's environment on the server. **Human:**
sign it in from the dashboard, the main way: **Agents**, then **Sign in** on the
agent's row ([Sign in from the dashboard](#sign-in-from-the-dashboard)). The CLI
does the same:

- For Codex with ChatGPT, `cloudfield agent login codex` prints a URL and
  a code. **Human:** open it and enter the code. For API billing instead,
  **Human:** run `cloudfield agent login codex --with-api-key` in your own
  terminal. Enter the key at the hidden prompt. Never give it to an agent.
  [Codex sign-in](harnesses.md#codex) covers replacement and account sharing.
- Claude Code and the others need typed input. **Human:** run
  `cloudfield agent login <name>` in their own terminal. For Claude Code this
  runs `claude auth login`, a Claude subscription sign-in;
  `cloudfield agent login claude --console` runs `claude auth login --console`,
  an Anthropic Console sign-in billed per API use
  ([Claude subscription or Anthropic Console](#claude-subscription-or-anthropic-console)).
- For a key scoped to a workspace, **Human:** run
  `cloudfield workspace env set --secret ANTHROPIC_API_KEY` for Claude Code, which
  reads the key with input hidden. Other agents' keys are in
  [harnesses.md](harnesses.md#use-an-api-key).

Check with `cloudfield agent list --json` (`login_found`) and
`cloudfield account usage`, which checks subscription usage. A saved Codex
API key reports `unsupported` there. Only a successful request using the
saved key verifies it. In Background `codex exec`, `CODEX_API_KEY` overrides
the saved login and pays for the request.
Both commands look only for a login in your home. A key set with
`cloudfield workspace env set --secret` writes none, so `login_found` stays
false, `account usage` reports the agent unauthenticated, and `cloudfield status`
keeps naming `cloudfield agent login`; go on to step 6. A Claude Code sign-in
through the Anthropic Console is a login: `login_found` is true, and
`account usage` reports `unsupported`, because the API bills it and no usage
window measures it ([harnesses.md](harnesses.md#claude-code)).

### 6. Launch the first session

```sh
cloudfield session "add a health check endpoint" --workspace app --agent claude
cloudfield wait run-d6ay38tj8j --timeout 30m
```

`cloudfield session` prints `session <session-id> running`. If it fails or is interrupted, it
prints the retry with `--idempotency-key`; that retry returns the same session
instead of starting another. `cloudfield session - < task.md` reads the task from
stdin.

When the server has no memory or disk for the session, the command waits:
the server keeps the launch and starts it when there is room
([A launch that waits for room](failure-handling.md#a-launch-that-waits-for-room)).
It prints the server's refusal on stderr, again when the kind of refusal
changes, and then the same `session <session-id> running` line on stdout
once the session runs. The output and exit status of a launch that succeeds
are unchanged; a script that relied on a full server failing at once now
blocks for up to a day, and passes `--no-wait` to keep the old behaviour.

Ctrl-C once it has printed that it waits cancels the launch on the server
and exits 130: nothing starts later. So do SIGTERM and, unless the command
was started under `nohup`, a closed terminal (SIGHUP); on Windows, Ctrl-C,
Ctrl-Break and closing the console window. Before that line the interrupt
ends the command at once, as it always did, because the server may be
provisioning the session. When the server refuses or does not confirm the
cancel within 10 seconds, or the connection is lost while waiting, the
launch may still be kept. In each of these cases the command says so and
prints the command that follows the same launch, where Ctrl-C cancels it
while it waits. Once the session exists, an interrupt leaves it running
and prints the command that stops it. A second Ctrl-C gives up on a cancel
the server has not answered. A session that started after the wait
and ended `failed`, `interrupted` or `abandoned` before it ran exits 1 with
its reason.

A command that is killed cancels nothing: SIGKILL, or on Windows `taskkill
/F`, Task Manager's End task, or a console window that Windows closes before
the server answered the cancel. The launch stays waiting and starts when
there is room; the dashboard lists it with **Cancel launch**.

`--no-wait` fails at once with the refusal instead, as the command did
before, and so do a server that does not keep launches and
`cloudfield session --template`.

By default a session starts a new branch from the workspace base and the
agent [names it](coordination.md#name-the-session-branch). To choose another
starting point for the primary repository:

```sh
cloudfield session "backport the fix" --agent claude --from release --branch fix/backport
cloudfield session "finish the migration" --agent claude --continue-branch migration
cloudfield session "address review comments" --agent claude --pr 42
```

- `--from <branch>` starts a **new** branch from that branch. With or without
  `--from`, `--branch <name>` sets the new name exactly, without a prefix.
  Choose an unused, unprotected name. The agent can't rename that branch
  through Cloudfield.
- `--continue-branch <branch>` checks out the **existing** branch, even
  `main`. On a mirrored workspace, both branch selectors read the source by
  default. Add `--from-workspace` to read the workspace's copy instead.
- `--pr <number>` checks out the head branch of a pull request on the
  workspace's GitHub source, including a fork's branch.

None of these commands pushes upstream. `cloudfield sessions <session-id>`
shows the working branch and, when different, the backup branch that
`cloudfield pull` fetches. With `--json`, read `working_branch` when present
and `branch` otherwise. `HEAD` means a detached checkout.

`--linear-issue <url>` links the session to a Linear issue, for example
`--linear-issue https://linear.app/acme/issue/ENG-123`. Without it, the first
Linear issue link in the task is used. The link is fixed at launch. A
malformed URL fails with
`linear issue URL "<value>" must have the form https://linear.app/<workspace>/issue/<TEAM>-<number>[/<slug>]`.

Sessions of harnesses that carry Cloudfield's instructions, such as Claude Code,
Codex and opencode, are told the linked issue and to put `Fixes ENG-123` in
the description of any pull request they open. Gemini, Cursor, Antigravity and
custom harnesses are not told. `cloudfield
publish` and the Changes view's **Publish…** append that line when the body
does not already name the identifier, before any trailing `Co-authored-by`
trailers, so Linear's GitHub integration links the pull request and closes the
issue when it merges. A pull request the agent opens itself with `gh pr
create` gets no appended line.

## Add a repository

```sh
cloudfield workspace import <path|url>
```

Only an admin can add one. Re-running it for a clone already imported links the
clone to its workspace.

## Work across repos

```sh
cloudfield session "rename the /users endpoint in the API and the web client" --workspace web --repo api --agent claude
```

 Each `--repo` workspace is checked out at `/repos/<name>` on its own branch.
 `cloudfield pull <session-id>` fetches every repo's backup branch into the clone linked for
its workspace.

## Add another laptop

Install the CLI there (step 1), then:

```sh
cloudfield login --json
cloudfield servers
```

These commands use the default relay on a fresh laptop. For
[another edge](teams.md#another-edge), add `--edge` with its verified
URL to both commands and to the link command below.

Have the human sign in with their existing GitHub account. Confirm
the server ID with their admin, then run `cloudfield link <server-id>`.
If approval is required, wait for the human to
[approve the device](teams.md#devices) and retry the link command.

## Add a teammate

On v0.10.0, confirm the GitHub login, role and workspace with the admin.
An admin can invite collaborators and viewers into workspaces they own.
[Check the workspace](teams.md#invite-a-teammate) with `cloudfield workspace list`.

Have the human run `cloudfield invite --github <login> --role <role> --workspace <workspace>`
in their own terminal and send the private link directly to the teammate.
They need [the link](teams.md#join-with-your-invitation) to join.
On `approved-devices` the inviting admin or a super admin approves the
device. Then both [confirm access](teams.md#check-your-workspace).

**Developer nightly.** Builds from `main` are for fast iteration. An
invited account can usually join from **Your servers** after GitHub
sign-in, without a separate device approval. In a terminal, use the
server ID for an account invitation or the full link if needed.
The teammate runs
`cloudfield login`, then `cloudfield link <server id>` or
`cloudfield link '<invite link>'` (`aether link` on Windows).

## Add a coding agent

```sh
cloudfield agent add codex
cloudfield agent login codex
cloudfield agent list --json
```

For a shipped agent, on a terminal, `cloudfield agent add` runs its install
command in a new tab of the human's Environment terminal,
`install-<agent>-<six letters or digits>`, never in a tab already open. The tab
closes when the install succeeds; when it fails, the tab stays open at its
shell with the error until the human types `exit`
([harnesses.md](harnesses.md#set-up-an-agent)). At six tabs it stops with
`at most 6 terminal tabs are open; close one and try again` and how to close a tab. A name
Cloudfield does not ship is registered as your own agent, and no tab opens.

Sign-in works as in step 5, from **Agents** in the dashboard or the CLI; the
dashboard's **Sign in** needs an agent with a login command, so sign a custom
agent in from your Environment terminal. Agent names: `claude`, `codex`, `opencode`, `pi`,
`omp`, `copilot`, `gemini`, `cursor`, `antigravity`
([harnesses.md](harnesses.md)).

## Sign in from the dashboard

The dashboard signs an agent in without a terminal of your own. Interactive
sign-in needs a gateway that serves the terminal socket, as `cloudfield gui`
does. Saving a Codex API key needs no terminal. Each entry opens one
sign-in dialog, with the steps **Name** (adding a login only), **Sign in** and
**Done**:

- **Agents**, **Sign in** on an installed agent's row, or **Sign in again**
  once its login is signed out. This signs in the agent's default login. Only
  an agent with a login command has it, as the shipped agents do; sign an agent
  without one in from your Environment terminal with its own login command.
- **Agents**, **Switch account** on the default Claude Code login's row.
  When that row is hidden, look in the Claude Code row with the default
  mode selector. The button appears when the default login is signed in
  without a problem and the server offers Console sign-in. You can
  [switch the default login's account](#switch-the-default-logins-account)
  using either sign-in method.
- On **Agents**, choose **Add private login** beside [Codex](#named-codex-logins)
  or **Add named login** beside [Claude Code](#several-logins) to keep another
  login alongside the default. Select the login count to manage those logins.
- On the **New session** page for Claude Code, **Add a login…** in the **Login** menu
  adds a login and picks it for the session. A refusal naming a signed-out added login has **Sign in
  to `<name>` again** beside it, and a signed-out agent has **Sign in again**.
- The signed-out band, which reports the default login's problems only: **Sign
  in again**.
- The Chat of an Enhanced session that has not ended and was refused by
  authentication, when the refused login is yours (the session's account member,
  else its launcher, is you): **Sign in to `<name>` again** for your added
  login, **Sign in again** for your default login. Anyone else gets no button;
  the text tells its owner where to sign in.

For Claude Code, the dialog first asks which account to sign in to, before
anything runs, except when it signs an added login of known kind in again,
which runs that kind ([Claude subscription or Anthropic Console](#claude-subscription-or-anthropic-console)).

For Codex, choose ChatGPT device sign-in or an OpenAI API key when the
server offers it. **Sign in** and **Switch account** change your default
Codex login across workspaces. Saving a key over an existing login needs
confirmation. A later account share can give teammates access to the
default key ([Codex](harnesses.md#codex)). [Named Codex logins](#named-codex-logins)
stay private.

For terminal sign-ins, the dialog opens a terminal and types the agent's own
sign-in command, such as `claude auth login`. For a sign-in link on a
vendor's own sign-in host (Claude Code's and Codex's), **Open sign-in page**
opens it and **Copy link** copies it, so you can sign in on another device;
for any other agent, use the terminal. **Paste code** is only for Claude Code:
enter the code the page gives you and choose **Send**. Codex with ChatGPT shows a device
code in the terminal, which you enter on the website. The default login runs its
command in a new tab of your Environment terminal. A named login runs
the sign-in command in its own sandbox, as the CLI does. **Cancel sign-in** stops it. **Close** leaves it
running. For an added login, **Agents** then shows **Return to the sign-in**,
from this or any other device. Opening **Add private login** for Codex or
**Add named login** for Claude Code while it runs offers the same button.
A default login's sign-in keeps running in the Environment terminal tab the
dialog names. Opening **Sign in** again starts a new one. **Done** shows the login Cloudfield found.

On a server with [scoped sessions](scoped-sessions.md#what-a-scoped-session-sees-of-the-home),
`cloudfield agent login claude` and `cloudfield agent login codex` run the
default login's sign-in in a sandbox of its own, and every other agent's
sign-in is refused. The dashboard starts no default sign-in there: **Sign
in** and setup show `Run this command in your terminal to sign in.` above
`cloudfield agent login <agent>`, with a copy button. For an agent the
server does not sign in, **Agents** has **See why** in place of **Sign
in**, which shows the server's reason. Added logins sign in from the
dashboard as before.

The CLI does the same:

```sh
cloudfield agent login claude              # your default login
cloudfield agent login claude --console    # your default login, through the Anthropic Console
cloudfield agent login claude --as work    # add a login named work
cloudfield agent login claude --attach lgn-…
```

For a terminal sign-in on the default login, the CLI opens a new tab
of your Environment terminal, named `login-<agent>-<six letters or digits>`,
types `exec env <login command>` into it, so the tab closes when the sign-in
ends, Ctrl-C included, and attaches your terminal until then. It never types into a tab already open, such as `main`, where an editor
or an agent would take the command as input. At six tabs the server refuses
the new one and the CLI stops with its error:

```text
cloudfield: at most 6 terminal tabs are open; close one and try again
the sign-in runs in a terminal tab of its own, never in one already open. Close a tab other than main that you no longer need: cloudfield terminal status lists them; in cloudfield terminal --tab <name>, quit the program it runs, and if you are still in that tab, type exit at its shell prompt. Exiting main stops every tab. Then run cloudfield agent login claude again
```

### Switch the default login's account

For Codex, `cloudfield agent list` shows **API key** or **ChatGPT sign-in**
when Cloudfield recognizes your saved login. Completing device sign-in
replaces the current default login.
The CLI checks for sessions using a healthy login first on a server offering
API key sign-in. To replace it with a key, run
`cloudfield agent login codex --with-api-key --replace`. The server checks
again before saving, including when the existing login is signed out.
End Codex sessions using your login or your home first, even when another
account pays. Free any sandboxes those sessions keep.
A session on a [named Codex login](#named-codex-logins) mounts its own
Codex directory and leaves the default alone.

For Claude Code, **Switch account** opens the sign-in dialog on your signed-in default login,
with **Sign in with** as above, so you can move it to another account or from
a Claude subscription to an Anthropic Console account. The CLI is
`cloudfield agent login claude`, with `--console` for the Console.

The sign-in rewrites the login files in your home that every session on the
default login reads. So before anything runs, the dialog and the CLI ask the
server with `agent.login.check`, which refuses while Claude Code sessions use
the default login, in the words a login removal uses: your own sessions by id, your
teammates' counted. The dialog shows the refusal with **Retry**; the CLI
stops with it:

```text
cloudfield: your default login is in use by your sessions run-… (they hold it until they end and their sandboxes are removed), and signing it in again rewrites the files they sign in with; sign it in again once no session uses it
```

A spare session, made ahead of a launch and hidden from everyone, does not
count, nor does another agent's session on your account: it reads other
files. The dialog checks when it opens, again on **Start sign-in**, and on
**Start again**; a session started while the sign-in runs is not refused. The CLI checks only a default login that is
signed in with no problem, and the dialog only from **Switch account**: the
other entries (**Sign in again** on a signed-out login, a session's Chat, the
Usage page) answer a refused sign-in, and the sessions waiting for it would
otherwise hold it up. A server without `agent.login.check` checks nothing.

**Done** reads the default login back. When it is the same kind, with the
same recorded organization and email, as before the sign-in, Done says the default login did not change and offers
**Start again**: a sign-in that failed in the terminal leaves the old login in
place. When its kind is not the one you
chose, it says what Cloudfield found in which file instead of a plain
success, then what Anthropic documents Claude Code uses. Anthropic documents
that a keyless Console sign-in signs out a claude.ai login stored on the
machine; when `~/.claude/.credentials.json` still holds a subscription
afterwards, a claude.ai login that still works ranks above the active Console
profile (`~/.config/anthropic/credentials/<profile>.json`), so the login
still reads as a subscription and Claude Code may still use it. Anthropic does
not document which of a subscription sign-in and a saved Console API key
Claude Code uses; when the sign-in may have saved one, Done says Cloudfield
cannot tell. How Cloudfield labels a home holding several sign-ins, and when
that label may not be the account Claude Code bills, is in
[harnesses.md](harnesses.md#claude-code). Cloudfield deletes no login file.

### Claude subscription or Anthropic Console

Claude Code signs in to one of two kinds of account. The dialog's **Sign in
with** offers both before the sign-in starts; the CLI takes `--console` for the
second:

| Choice | Runs | Bills |
| --- | --- | --- |
| **Claude subscription**: Pro, Max, Ultra, Team or Enterprise, signed in at claude.ai | `claude auth login` | The subscription's usage windows |
| **Anthropic Console** (`--console`) | `claude auth login --console` | Per API use, to the Console organisation |

If Claude Code asks how to sign in, choose **Sign in with your Console
account**. Claude Code's documentation describes that question, **Sign in
with your Console account** or **Create an API key**, at its `/login` prompt,
and lists settings under which the first answer is not offered, such as
`forceLoginOrgUUID` in any settings file
([Claude Code authentication](https://code.claude.com/docs/en/authentication#sign-in-without-an-api-key)).
What happens depends on what the sign-in saved:

- An Anthropic profile, as **Sign in with your Console account** saves,
  holds no API key. As the default login it is kept under
  `~/.config/anthropic`; as an added login, in the login's directory.
- A Console API key, as **Create an API key** saves. As the default login it
  is kept as `primaryApiKey` in Claude Code's configuration in your home,
  kind `api_key`. As an added login Cloudfield refuses it and adds nothing
  ([Add a login](#add-a-login)); signing an added login in again, it
  replaces nothing.

Either Console sign-in as the default login is billed per use and is not
used by a session on your account that a teammate starts
([harnesses.md](harnesses.md#claude-code)). For the default login, **Sign
in with** starts at **Anthropic Console** when that login is of kind
`console` or `api_key`, else at **Claude subscription**. **Sign in again** of
an added login of kind `subscription` or `console` offers no choice: the
server runs the sign-in of the kind the login recorded, also when the client
sends no `console`, and refuses `console` for a subscription login, so the
dialog says which kind it runs; to sign in with the other kind, add a new
login. One of unknown kind offers **Sign in with**, and the server runs what
it sends. The dialog offers it,
and the CLI takes `--console`, only when `agent.list` gives the agent a
`console_login_command`: an older server lists none, and would ignore a
`console` it does not know and run `claude auth login`. `--console` without
one, on such a server or with another agent, stops with `--console: the server lists no Anthropic Console sign-in for <name> (agent.list
gives no console_login_command): only Claude Code has one, and a server older
than this CLI lists none; an admin updates it with cloudfield server update`.
`--attach` with `--console` is refused, because the sign-in it returns to
already runs the command it started with; on a terminal it names that
command when `agent.login.list` lists the sign-in. A Claude Code sign-in run
on a terminal, without `--console` and without `--attach`, on a server whose
`agent.list` gives a `console_login_command`, first prints `claude auth login signs in with a
Claude subscription; add --console to sign in with an Anthropic Console
account (API usage billing) instead`.

## Named Codex logins

A collaborator or admin can add private logins for the shipped Codex agent
on a server with the `codex-logins` feature. On **Agents**, choose
**Add private login** beside Codex. Give it a unique name and choose
**Continue**. For **ChatGPT device code**, enable device code login in
ChatGPT’s security settings or your workspace’s permissions. Choose
**Start device sign-in** and enter the code on the sign-in page. **Close** leaves
it running. On **Agents**, choose **Return to the sign-in** to reconnect
or **Cancel sign-in** to stop it. For **OpenAI API key**, use the masked
field over HTTPS or localhost and choose **Save API key**.

Select the count next to **Add private login** to open **Private Codex
logins**. Each row shows its method and any remaining ChatGPT usage.
**Sign in again** uses the same ChatGPT account.
**Replace API key** changes the saved key. Confirm either replacement or
**Remove** on the login you chose.

On the **New session** page, choose Codex, check that your own account is
picked under **Account**, then choose the name in the **Login** menu
under the task box. New sessions start with **Default login** unless you
choose a private login. On a phone, **New session** in **Private Codex logins**
opens the same page.
Standard, Enhanced and Background can use a private login even when the
default is signed out. If the login disappears, pick another or explicitly
choose **Default login**. After changing agents or accounts, restore your choice
or choose **Clear private Codex login** to continue without it.

From your computer, use `--as` to add the login and `--login` to select it.

```sh
cloudfield agent login codex --as work
cloudfield agent login codex --as project --with-api-key
cloudfield agent logins codex
cloudfield session "review the tests" --agent codex --login work
```

For ChatGPT, enter the device code on the page Codex prints. To return to
an interrupted sign-in, run the printed `cloudfield agent login codex
--attach <login-id>` command in a terminal. For an API key, use the hidden
prompt or pipe the key on stdin. Never type it into a shell command.
Saving a key checks the file. A successful request confirms access.

Only you can select the login. Choose it when starting a new session.
Leaving out `--login` keeps the usual default behavior. A named login
is private, with no automatic fallback or subscription switching.
Resume with `cloudfield resume <session-id>` to keep the same login.
Start a new session to change accounts.

- A named ChatGPT login serves one session at a time. A second session
  could try to refresh the same token. End the first session and free
  its sandbox, or choose another login for a new session.
- An API key is billed per use and has no ChatGPT usage windows.
  Concurrent sessions can use the same named key. A Codex subsession
  inherits the named login, so the one-session limit blocks a second
  Codex session on a named ChatGPT login.
- Use the shipped Codex agent on Docker with Default or Root permission.
  VM and Isolated sessions cannot use a named login. If the server
  refuses the mount or reports a conflicting setting, see
  [Codex runtime requirements](harnesses.md#codex).

To sign in again, repeat the original command with `--replace`. Keep the
same sign-in method and, for ChatGPT, the same account. Replacing a key
can change who pays for future requests. To delete the login and its
Codex files, run `cloudfield agent logins remove work --agent codex`.
This does not revoke access at OpenAI. Replacement and removal are
refused while a session or a queued subsession uses the login; an ended
session uses it until its sandbox is removed. To find active session IDs,
run `cloudfield agent logins codex --json` and check `sessions` for that
login. An ended session whose sandbox is still being removed does not
appear in that list.

## Several logins

For Codex, see [Named Codex logins](#named-codex-logins). The priority
order and sharing controls below apply to Claude Code.

A **login** is one sign-in of an agent. Your **default login** is the one in
your home, which **Agents** > **Sign in** or `cloudfield agent login claude`
signs in. Claude Code can also keep **added logins**, stored on the server
outside your home, so that a session can start or continue on another of your
subscriptions when one runs out. Add one with **Agents** > **Add named login** or from
the CLI:

```sh
cloudfield agent login claude --as work     # add a login named work
cloudfield agent logins                     # list your logins in the order Cloudfield tries them
cloudfield session "fix the flaky test" --agent claude --login work
```

Notes, reasons and prompts name a login as its member's name with an added
login's name after it, `Ada (work)`; a default login is the member's name
alone. The dashboard's **Agents** page lists the same logins with the same
controls, and the **Login** menu on the **New session** page names one or,
with **Add a login…**, adds one and picks it. The CLI prints a
server's refusal as `rpc error <code>: <message>`, and the dashboard shows the
same message after `agent.login.result: `; the quotes below are the message.

### Add a login

Adding a login needs a role that may launch sessions, collaborator or above
([teams.md](teams.md#roles)); a viewer is refused with `agent.login.add:
permission denied: launching sessions requires the collaborator role`. It
also needs Claude Code installed in your environment, or the CLI stops with
`agent claude is not installed in your environment; run cloudfield agent add
claude first`, and a server that advertises the `logins` feature; against an
older one it stops with `--as: server <version> lacks the "logins" feature, so
it keeps only the login in your home; update the server with cloudfield
server update`, which a super admin runs. In the dashboard, **Add named login** is
disabled with the server's reason when the server refuses added logins, and a
member whose role may not launch sessions sees the server's refusal under
**Sign-in not started** when they choose **Start sign-in**.

In the dashboard, **Name** takes the login's name and shows the rule below as
you type. Here and in **Rename**, a typed space becomes `-` and capitals become
lowercase. **Sign in with** picks **Claude subscription** or **Anthropic
Console**; **Use for shares** is set there, but it is disabled, with "Your account is not shared with anyone, so this has no effect until you share it.", while your account is shared with nobody, and **Start sign-in** starts it. The
sign-in step is described in [Sign in from the
dashboard](#sign-in-from-the-dashboard). **Done** shows the kind, email and
organisation Cloudfield read, where the login sits in your order, and the
**Automatic** and **Use for shares** switches. The CLI output quoted below is
the CLI's; the refusals and rules apply to both.

A new login starts with **Automatic** on, at once: Cloudfield may start or
move your sessions onto it. **Use for shares** decides whether the sessions
of teammates you share your account with can run on it
([teams.md](teams.md#shares-and-several-logins)). You choose it when you add
the login: `agent.login.add` takes `shared`, true or false, and the server
writes the login with that setting, with no interval in which it is shared
against your choice. The server remembers the choice for your next add and
returns it from `agent.login.list` as `share_new`, true until you first
choose. An add without `shared`, such as `cloudfield agent login claude --as
<name>`, follows the remembered choice, and the sign-in's last line says
which it did. A server that does not list the `logins-share-choice` feature
ignores `shared` and adds a subscription login on for shares. A Console
login starts with **Use for shares** off whatever you chose, because a
teammate's session on it would be charged per use to your Console
organisation; your remembered choice stays as you made it. `cloudfield
agent logins share <name> on` turns it on, and Cloudfield does not tell you
when a teammate's session lands there. A server that does not list the
`logins-per-use-unshared` feature adds it shared, and the sign-in's last line
says which it did. A Console login added before this rule keeps
the setting it has, on unless you turned it off: `cloudfield agent logins`
shows it under `SHARES`, and `cloudfield agent logins share <name> off` turns
it off.

From the CLI, `--as <name>` runs `claude auth login`, or with `--console`
`claude auth login --console`, in a sandbox of its own (a
container, or a VM on a server that runs sessions as VMs), with your home
mounted and the new login's directory mounted over the files that hold your
default login, so Claude Code saves the sign-in into the new login. The
`claude` it runs is the one in your home's `~/.local/bin`: code planted in your
home runs during the sign-in and can capture the new login
([security.md](security.md#several-logins)). It prints:

```text
adding login work as lgn-…: claude auth login runs in a sandbox of its own; follow its prompts
if this terminal goes before the sign-in ends, return to it with: cloudfield agent login claude --attach lgn-…
```

**Human:** run it in your own terminal and follow the prompts; without a
terminal it prints the command for one and reserves nothing. It ends with:

```text
added login work: subscription, plan max, <email>, organisation <name>
Automatic is on: Cloudfield may start or move your sessions onto it; turn it off with: cloudfield agent logins auto work off
Use for shares is on: teammates you share your account with can be served by it; turn it off with: cloudfield agent logins share work off
```

The first line leaves out what Claude Code did not record and ends with
`billed per use` for a Console login, whose Automatic line adds `, and those
sessions are charged per use to it` before the `;` and whose last line reads:

```text
Use for shares is off, because a teammate's session on it would be charged per use to it; turn it on with: cloudfield agent logins share console on
```

When your remembered choice is off, a subscription login's last line reads:

```text
Use for shares is off, as you last chose for a new login; turn it on with: cloudfield agent logins share work on
```

A name has 1 to 32 lowercase letters, digits and `-`, starts with a letter or
digit, and is unique among your logins. `default` and names starting with
`lgn-`, the form of a login's id, are refused.

You can add a Claude subscription (claude.ai) sign-in, or, with **Anthropic
Console** or `--console`, an Anthropic Console sign-in that creates no API key.
`agent.login.add` takes `console: true` for the second. Nothing is added when
the sign-in:

- saved a Console API key: `the sign-in saved an Anthropic Console API key,
  which Cloudfield does not keep as an added login: Claude Code copies it into
  backups in your home, where it would outlive the login. Keep the key as your
  default login or as a workspace secret (docs/harnesses.md#use-an-api-key);
  nothing was added` ([harnesses.md](harnesses.md#use-an-api-key)). Cloudfield
  does not revoke the key;
- saved nothing: `the sign-in ended before Claude Code saved a login; nothing
  was added`;
- recorded the same email and organisation as a login you have: `this sign-in
  is the account and organisation your login "work" is signed in to, so it was
  not added; sign in to another account to add a login`. When a login you have
  cannot be read for this check: `your login "work" could not be read to check
  this sign-in is another account, so it was not added: <error>`.

You run one sign-in at a time: a second `--as` fails with `store: conflict: the
sign-in of login "work" (lgn-…) is still running; finish it first`, followed by
`that sign-in ends by itself about 15 minutes after its terminal opened, or 10
minutes after it was started if none did; to finish it sooner, return to it
with:` and the `--attach` command. A sign-in whose terminal is not opened
within 10 minutes, or whose container does not start within 5, ends with
nothing added; one still running 15 minutes after its container started,
which can be minutes after its terminal opened, is stopped. Closing
your terminal does not end it: `cloudfield agent login claude --attach
<login-id>` returns to it, or, for 10 minutes after it ended, prints how it
ended. When the connection is lost while the CLI waits for that outcome, the
CLI says so and prints the `--attach` command, then asks once more on a new
connection to the same server for up to 30 seconds, the dial included: a
sign-in that has ended prints how it ended; one still running does not answer,
and the error names both failures, says the sign-in may still be running, and
gives the `--attach` command again. The server keeps a running sign-in and its
outcome in memory: after a server restart, run `cloudfield agent logins` and,
if the login is not listed, add it again.

### Sign a login in again

A launch on a signed-out added login is refused with the reason
([harnesses.md](harnesses.md#claude-code)), which `agent.login.list` also
returns as the login's `problem`. **Sign in again**, on the login's row on the
**Agents** page, **Sign in to `<name>` again** beside that refusal in the launch
dialog, or in the Chat of an Enhanced session that has not ended, on a login of yours the agent refused, opens the same dialog as **Add named login**
without the **Name** step: it says which kind the login signs in with, as
this login does, and that the other kind needs a new login, and for an
Anthropic Console login what an API key leads to (nothing is replaced); then
**Start sign-in**, then the terminal. A login whose kind Cloudfield does not
know offers **Sign in with** instead. On a server whose `agent.list` gives no
`console_login_command`, an Anthropic Console login is not signed in again:
the dialog says the server must be updated, and offers **Close**. It runs
`agent.login.add` with `replace` set to the login's id; the server runs the
sign-in of the kind the login recorded, `console` deciding only for a login
of unknown kind, and refuses `console` for a subscription login with
`no Anthropic Console sign-in: your login "work" is a subscription login, so
it signs in again with a subscription; add an Anthropic Console login as a
new login`. When it succeeds, it keeps the
login's id, name, place in your order, switches and usage limit as they are
when it ends, so a rename or switch you change meanwhile stays. The CLI has no such
command: `cloudfield agent logins remove <name>`, then `cloudfield agent
login claude --as <name>`, with `--console` for an Anthropic Console login,
adds it again as a new login, last in its place, with new switches, and is
refused while a session holds it.

The sign-in must be of the login's kind and, when the login recorded an email
and organisation, of that account; otherwise nothing changes and it fails
with `this sign-in is a console login and your login "work" was added as a
subscription login, so it was not signed in again; add it as a new login`, or
`this sign-in is <email> in organisation <name>, not <email> in organisation
<name>, the account your login "work" holds, so it was not signed in again;
add it as a new login`. A login that recorded no email or organisation takes
any sign-in of its kind and is turned off for shares, as `cloudfield agent
logins share <name> off` does; check the account `cloudfield agent logins`
shows before turning it on. The check for an account you already have skips
the login being signed in again.

Cancelled, failed or timed out, it leaves the login's files as they were. A
login removed while it ran is not added back: `login work was removed while
you signed in; nothing was added`. A session running on the login, yours or
a teammate's, keeps the old sign-in's files and runs on until it ends. A
session started afterwards gets the new sign-in, and so does an ended
session resumed afterwards, in its new sandbox. On a server that runs
sessions as VMs
(`session-runtime vm`), the new sign-in goes to a new directory, so a
session that went to sleep, a container kept from before the server
switched to VMs included, wakes with the old files too; the old directory is
removed once no session is on the login. A login signed in
again that way gets a new directory at every later sign-in again too, also
after the server switches back to containers. Start a new session to be
sure of the new sign-in.

### Manage logins

`cloudfield agent logins` prints one row per login:

| Column | Meaning |
| --- | --- |
| `#` | Position in your order |
| `LOGIN` | Name; `default` is the login in your home |
| `KIND` | `subscription`, `console` (a Console sign-in without a key), or `api_key` (a default login only) |
| `PLAN`, `EMAIL`, `ORGANISATION` | What Claude Code recorded at sign-in |
| `USAGE` | Each usage window's share used; otherwise the read's status, such as `unsupported` for a Console login, which has no windows, or `stale`; `not read` when the request failed; `-` when nothing was read. Errors are printed under the table |
| `AUTOMATIC`, `SHARES`, `CREDITS` | The three switches below |
| `LIMIT` | The login's [usage limit](#use-only-part-of-a-plan), `100%` when you set none; `-` for a Codex login, or from a server without it |
| `BILLED` | `per use` when the recorded kind is `console` or `api_key`. It labels the sign-in Cloudfield reads, not who pays: [What does not work](#what-does-not-work-with-added-logins) and [security.md](security.md#several-logins) list what can pay instead |
| `YOUR SESSIONS` | How many of your sessions that have not ended run on it; `-` when they could not be read, with the error on stderr. Ended sessions whose sandbox is still being removed and teammates' sessions, which also block **Remove**, are not counted |

`--json` prints the same, with the ids of those sessions (`null` when they
could not be read). The other commands take a login's name or id:

With a second added login, `spare`:

```sh
cloudfield agent logins order work default spare   # every login once, default included
cloudfield agent logins auto spare off
cloudfield agent logins share work off
cloudfield agent logins credits work on
cloudfield agent logins limit work 60
cloudfield agent logins rename spare personal
cloudfield agent logins remove personal         # asks first; --yes without a terminal
```

- **Order** is the order Cloudfield tries your logins in, for your sessions
  and your teammates'. A new login of kind `subscription` goes just before
  the first login in your order whose recorded kind is `console` or
  `api_key`, or last when there is none; a new `console` login goes last. The
  dashboard marks the first login with Automatic on **tried first**: a launch
  that names no login starts there unless the rules in
  [Which login a session starts on](#which-login-a-session-starts-on) pick
  another.
- **Rename** changes the name; the id stays.
- **Remove** deletes the login's files and its row from the server.
  Cloudfield does not sign the login out at Anthropic. Adding it again gives
  a new id, and the place, switches and usage limit a new login gets.

Automatic is on when the login is added, Use for shares is as you chose
([Add a login](#add-a-login)),
[usage credits](#spend-usage-credits-at-the-plan-limit) are off, and the
[usage limit](#use-only-part-of-a-plan) is 100%:

| Off | Does | Does not |
| --- | --- | --- |
| **Automatic** | Cloudfield never starts a session on the login unless you name it with `--login`, and never moves a session onto it unless you pick it in [Switch subscription](teams.md#switch-subscriptions-mid-session). A teammate's session no longer starts there, and a teammate's resume of an ended session on it is refused with the logins they may name instead. | Move or stop a session already on it, yours or a teammate's, which still wakes there from sleep, or a move already under way to it. |
| **Use for shares** | No new teammate's session starts or moves there. Teammates' running sessions on it are moved to another login or account they may use, or stopped, shortly after ([teams.md](teams.md#shares-and-several-logins)). | Touch your own sessions, or recall a token a session already copied. |
| **Usage credits** | At its plan limit, the login is passed over for one with usage left. | Stop a session already on the login from spending the account's usage credits: Claude Code does that itself once the account has them on. |

**Remove** is refused while anything may still mount the login: a session on
it that has not ended and has a sandbox or is starting one, an ended
session whose end has not removed its sandbox yet
([failure-handling.md](failure-handling.md#how-a-session-ends)), a
move taking a session to it, a [subsession](teams.md#subsessions) queued or
launching on it, or, just
after a server start, a sandbox whose record the server has not read
yet (`the server is still recovering its sessions; try again in a moment`).
The refusal names your own sessions and counts your teammates':

```text
login "work" is in use by your sessions run-… (they hold it until they end and their sandboxes are removed) and 1 of your teammates' sessions, which hold it until they end and their containers go (revoking the share you gave a teammate, with cloudfield account revoke <member-id>, moves their running sessions off it)
```

An ended session holds the login only until its end has removed its
sandbox. For teammates' sessions, `cloudfield agent logins share <name>
off` moves their running ones off the login.

On a terminal, `cloudfield agent logins remove <login>` describes the login
and asks before it removes anything:

```text
login personal: subscription, plan max, <email>, organisation <name>
Removing it deletes its files from Cloudfield and does not sign it out at Anthropic; Cloudfield refuses while a session is on it. Remove? [y/N]:
```

Only `y` or `yes`, in any case, removes it; any other answer prints
`cloudfield agent logins remove: nothing was removed`. Without a terminal it
refuses unless you add `--yes`, which skips the question: `--yes is required
because cloudfield agent logins remove deletes the login's files from
Cloudfield: cloudfield agent logins remove personal --yes`.

The default login is not renamed or removed here. Order, the switches and the
usage limit cover it once you have added a login; before that they fail with
`you have only the default login; add a login first`. A switch or limit you
changed on the default login stays so after you remove your last added login.
The dashboard lists the default login until you set it back, there or with
`cloudfield agent logins auto default on`, `cloudfield agent logins share
default on`, `cloudfield agent logins credits default off` and `cloudfield
agent logins limit default 100`.

### Use only part of a plan

To keep part of a Claude subscription's usage for yourself, set the login's
usage limit: in the dashboard, **Agents**, the login count on the Claude Code
row, then **Use only up to** on the login; or with the CLI:

```sh
cloudfield agent logins limit work 60    # 5 to 100, in steps of 5; 100 removes the limit
```

`cloudfield agent logins` then shows `60%` under `LIMIT`. Once the login's
five-hour or seven-day usage reads 60% or more, Cloudfield passes it over as it
does any login at 95%, for your sessions and your teammates': a session
[starts on](#which-login-a-session-starts-on) or
[moves to](#when-a-login-runs-out) another login or account with usage left.
**Agents** then says **At its 60% limit** on the login, without a warning, since
you chose it; from 95% it warns **At its limit**. A session that asks for a
model the plan limits [on its own](#when-a-plan-limits-one-model) goes by that
figure too. **New session** says so too
where it reads the login's usage: every subscription login's when only your own
account is offered and you have several logins, and the default login's alone
when a teammate's account is offered too. It does not read a lone default
login's.

The limit does not cap what the login spends:

- A session already on the login keeps going past the limit. Cloudfield moves
  a running session only when Claude Code itself reports a usage limit.
- A launch starts on the login anyway when no other login or account it may
  use has, or may have, usage left, and always with `--no-fallback`. A login
  that reads 95% or more of the [own limit of the model a launch asks
  for](#when-a-plan-limits-one-model) refuses it instead.
- [Switch subscription](teams.md#switch-subscriptions-mid-session) still moves
  a session there.
- While the login's usage cannot be read, the limit has nothing to compare.

The dashboard shows the slider only when the server lists the
`logins-usage-limit` feature, and only on a login of kind `subscription`, or of
another kind while its limit is below 100%, where it does nothing and you can
set it back. A limit below 100% on a login [billed per
use](#when-a-login-runs-out) is refused with `login "console" is billed per
use, so it has no plan usage to limit`, and on one with no sign-in Cloudfield
recognises with `login "default" has no Claude subscription sign-in Cloudfield
can read, so it has no plan usage to limit; sign it in with a Claude
subscription first`.

### Spend usage credits at the plan limit

**Usage credits** are paid usage a Claude subscription account can spend past
its plan limit
([Claude Code's documentation](https://code.claude.com/docs/en/costs#add-usage-credits-to-your-subscription)).
To keep sessions on a login at its plan limit rather than pass it over, with
its [usage limit](#use-only-part-of-a-plan) at 100% (below that the switch is
kept but has no effect, since the login is passed over from its limit on; back
at 100% it acts again):

1. Turn usage credits on for the account at claude.ai, **Settings** >
   **Usage**; `/usage-credits` in Claude Code opens that page. On a Team or
   Enterprise plan an admin turns them on.
2. Turn the login's switch on: in the dashboard, **Agents**, the login count on
   the Claude Code row, then **Use usage credits** on the login; or with the
   CLI:

   ```sh
   cloudfield agent logins credits work on
   ```

`cloudfield agent logins` then shows `on` under `CREDITS`. The dashboard shows
the switch only when the server lists the `logins-usage-credits` feature, and
only on a login of kind `subscription`, or of another kind while the switch is
still on, where it does nothing and you can turn it off. The switch neither
turns usage credits on for the account nor buys them. When the account has
them off, Claude Code refuses the session's
first turn and the session [moves on or stops](#when-a-login-runs-out).

In **Agents**, open the Claude Code login list, or run `cloudfield agent logins`.
Where Anthropic reports the amounts, you see `Usage credits spent: USD 12.34
of USD 50.00` and `Usage credits balance: USD 5.00`. Only the login owner sees
these amounts. An increase in available credits clears a recent refusal.
It does not turn on spending credits.

On a subscription login the dashboard also shows what sessions reported, as of
when the list and its usage loaded:

| The login shows | Meaning |
| --- | --- |
| `Claude refused at the limit. Passed over until <time>.` | The switch is on, the usage limit is 100%, your own session on the login got a usage-limit message, and the login is [counted as spent](#when-a-login-runs-out) until then. It goes early once a later usage read shows the login below its limit, unless the newest read failed. |
| **Using usage credits**, and `A session on this login reported using usage credits at <time>.` | Claude Code said so in an Enhanced or Background session, yours or a teammate's, whether the switch is on or off. It goes once a session there reports otherwise, your own session there gets a usage-limit message, or a later usage read shows every window below 95%, and stays away until a session reports it again. A Standard session reports nothing here. |

Loading the list asks Anthropic for nothing: it goes by usage already read, as
by the dashboard's usage bars or a launch. The server keeps both in memory, so a restart forgets them. `agent.login.list`
returns them as `credits_refused_until` and `using_credits_at`.

Teammates' sessions spend them too on a login with **Automatic** and **Use for
shares** on. The switch turns on only for a login signed in with a Claude
subscription. One [billed per use](#when-a-login-runs-out) is refused with
`login "console" is billed per use, so it has no plan limit and spends no
usage credits`; one with no sign-in Cloudfield recognises, such as a default
login that only an `apiKeyHelper` signs in, with `login "default" has no
Claude subscription sign-in Cloudfield can read, so it has no usage credits to
spend; sign it in with a Claude subscription first`.

### Which login a session starts on

`--login <name>` takes one of your own logins by name or id; `--login default`
is the login in your home. Only a login's owner names it.

Without `--login`, the session starts on the first login in your order that is
automatic and can serve it: it holds a sign-in, the session can mount it, and
nothing in [What does not work](#what-does-not-work-with-added-logins) rules
it out. A default login whose files the server cannot read counts as able to
serve. When a workspace or server variable or `~/.claude/settings.json` signs
Claude Code in, the session starts on the default login, since that setting
pays whatever the login. When none of your logins can serve, the launch fails
with:

```text
none of your logins starts a session unless you name it: <login>: <why>; name one with cloudfield session --agent claude --login <name>, or let Cloudfield choose it with cloudfield agent logins auto <name> on
```

`<login>: <why>` repeats, separated by `; `, once for each login, and reads
`<login> is automatic off` for a login with Automatic off. The full command is
`cloudfield session "<task>" --agent claude --login <name>`.

Named or not, when a usage read shows the login's five-hour or seven-day
window at 95% or more, the session starts on the first other candidate whose
usage reads below that: your other automatic logins in your order, then the
accounts shared with you, as [usage fallback](teams.md#usage-fallback) ranks
them. A login with a lower [usage limit](#use-only-part-of-a-plan) is judged by
that instead of 95%, as the start and as a candidate. A login set to
[spend usage credits](#spend-usage-credits-at-the-plan-limit) counts as having
usage left at 95% or more: a session that would start there does, and it keeps
its place in your order. Your own login on credits is therefore used before a
teammate's account, whatever the `--fallback` order. Only those other accounts
are ranked by usage, and only without `--fallback`: among them a login on
credits comes after every account with a login that has plan usage left. When
no candidate has usage left, the session takes the first whose usage cannot be
read. Cloudfield tries a login [billed per use](#when-a-login-runs-out)
last, even when you have only an API key and a teammate shares a
subscription. With no alternative the session starts where it was going to. The
**At its limit** mark on **Agents** goes by the five-hour and seven-day windows
alone, not by a model's own. The CLI says where the session started when that is not the login you
named, and when the login is billed per use:

```text
session run-4zjmsfgn3s running
started on your login console, not work; billed per use
```

`--no-fallback` turns every automatic change off, between your own logins
too: the session starts on the login you named or, unnamed, on the first
automatic login that can serve it, whatever its usage or billing, and never
moves.

### When a plan limits one model

A Claude plan can limit one model beside its five-hour and seven-day limits.
Where Anthropic's usage answer has a figure for a model, **Agents** draws it as
a bar of its own on the login, and `cloudfield agent logins` prints it under
`USAGE`, such as `7 days (Opus) 97%`. A launch that asks for that model, with
`--model`, a template's model or a subsession's, counts the figure with the
login's five-hour and seven-day usage: a login that reads 95% or more on any of
them, or its lower [usage limit](#use-only-part-of-a-plan), is passed over for
that model. It still serves the others.

The launch then goes on as for any login at its limit, in the same order. A
subscription set to [spend usage
credits](#spend-usage-credits-at-the-plan-limit) keeps its place. When no
subscription is known to have the model left below its usage limit, the launch
goes to the next login in the order that can serve it, such as one [billed per
use](#when-a-login-runs-out), and is then billed. A login billed per use that
you name with `--login` starts the session whatever the others have left,
except for 30 minutes after your own session on it reported a usage limit: it
is then passed over like any login at its limit.

Cloudfield starts a Claude Code subsession on the owner's first login that can
serve its model, then tries shared accounts. A login billed per use comes
last. An agent does not choose or name a login.

When none can serve the model and the login the launch would start on reads 95%
or more of the model's own limit, the launch is refused:

```text
No login has Opus usage left; choose another model
```

A subsession's parent gets that as the reason it did not start. A launch is not
refused when:

- the login it would start on is held back only by its five-hour or seven-day
  usage, or by the usage limit its owner set: it starts there, as for any
  model;
- an eligible subscription has usage Cloudfield cannot read, including a
  teammate's shared default login. Cloudfield tries that subscription before
  a login billed per use;
- it has `--no-fallback`, or a variable or `~/.claude/settings.json` signs
  Claude Code in: a model's own figure then changes nothing.

Anthropic can omit any window. A missing bar tells you nothing about how much
usage is left. Cloudfield matches a model's figure to an alias or a full id: a figure for Opus counts
for `opus`, `opus[1m]` and `claude-opus-5-5`, and one for Fable 5 for `fable`
and `claude-fable-5-1` but not `claude-fable-4`. When a plan lists several versions,
an alias counts only limits that apply to all versions. Use the full id to
include the limit for a specific version. Without a matching figure, only the general windows count
towards the percentage.

Once **New session** has read every subscription login of yours and none can
serve the model, it warns `Can only start on a login billed per use` and names each
login it can bill, or, with none, `Launch may be refused`. Where a workspace
variable or `~/.claude/settings.json` signs Claude Code in, it says nothing of
the model's limit.

If Claude refuses your own session at a usage limit, Cloudfield tries the
next eligible login, checking the requested model on each candidate. A
five-hour or seven-day limit alone stops counting when it resets. For a
model limit, Cloudfield skips the subscription for that model until its
reported reset. If no bar explains the refusal or the model has no reset
time, the skip lasts up to 30 minutes. A refusal alone cannot send a launch
to a login billed per use. If a subscription could still serve, Cloudfield
tries it first.

A new reading that shows room for that model, a detected credit top-up,
signing in again, changing the login's usage limit or credits switch, or
restarting the server clears the refusal. A reading with no figure for the
model leaves it in place. **New session** explains the skip, for example `At its Fable limit:
Claude refused a launch here. Skipped for Fable for 30 minutes.`

### When a login runs out

A session moves only when a turn ends on one of Claude Code's usage-limit
messages, those starting with a prefix in the list in
`internal/agentstatus/agentstatus.go`, such as `You've hit your` or `You're
out of usage credits` ([harnesses.md](harnesses.md#usage-limit-signals)). Any
other error, such as a signed-out login or a transient 429, moves nothing.
Cloudfield stops the agent, starts a new container on the next login, resumes
the same conversation there, and sends the agent one prompt:

```text
Your previous turn stopped because Ada's usage ran out. The session continues on Ada (work)'s account. Continue the task where you stopped.
```

The candidates are those of a launch, and a login the session already ran on
is not tried again (a teammate's login only once Cloudfield confirmed its
mount in the container). Only a spent balance moves a session between the
logins of one account; a seat, allocation, group or model message restricts
the whole account, so the session skips its other logins and moves to another
account or stops. When the session is not its login owner's own, Cloudfield
first reads the login's usage again and moves it only when a current window,
of any kind, reads 95% or more, whatever the login's usage limit
([security.md](security.md#several-logins)). A
teammate's session on a Console login, which has no windows, therefore stops
on such a message instead of moving.

The session's notes, which its **Chat** view in the dashboard shows, get
`Continued on Ada (work)'s account because Ada's usage ran out.` An Enhanced
session ([enhanced-sessions.md](enhanced-sessions.md)) gets the continuation prompt at most once, and not at all when a person's
message reaches the agent first; a Standard or
[Background](enhanced-sessions.md#background-sessions) session gets it as
the prompt of the command that resumes the conversation. A message sent
while a move is in flight is refused with `ptyhost: no terminal for session:
scheduler: the session is moving to another account or login; send the
message when it finishes`.

A login **billed per use** has no usage windows: the API bills each request.
That is a Console login and, once you have added a login, a default login
kept as an API key or a Console profile, or signed in by an `apiKeyHelper` or
a key in `~/.claude/settings.json`. Unless you name it or launch with
`--no-fallback`, a session reaches one, at launch or by a move, only when no
subscription it may use has usage left. Cloudfield tries subscriptions
whose usage it cannot read before a login billed per use. Landing on it adds
`Ada (console)'s account is billed per use.` to the session's log and notes,
and `cloudfield sessions` shows `billed per use`.

Cloudfield enforces no spending cap on a login billed per use;
[workspace budgets](teams.md#budgets) refuse new sessions at the cap and do
not stop a running one. A session moves off such a login for usage only on
one of Claude Code's usage-limit messages, and no test here shows which
message, if any,
Anthropic gives a Console account out of credit: if it matches none of the
prefixes, the session stops with Claude Code's error instead of moving. After
such a message on a per-use login or without a named model on an unreadable
subscription, Cloudfield counts the login as spent for 30 minutes after your
own session runs out, except as the start of
a launch that names no login. The server keeps this in memory: a restart, or
removing one of your logins, forgets it.

A login set to [spend usage
credits](#spend-usage-credits-at-the-plan-limit), with no lower usage limit, is
a candidate at its plan limit. After a usage-limit message from your own session on it, Cloudfield
counts it as spent for the same 30 minutes while it stays at its limit, and
the session moves on. A teammate's session moves on too, but does not mark
your login.

When no login or account the session may use has usage left, an interactive
session parks as **Needs you** and a Background session fails. Once the
session has run on two logins or more, the reason lists those it left
because they ran out, such as `Usage limit reached on Ada (work)'s account;
no fallback has usage left; logins tried: Ada, Ada (work); the first is
usable again at 2026-11-27T18:00:00Z`
([failure-handling.md](failure-handling.md#several-logins)).

### What does not work with added logins

| Setup | Refusal | Why |
| --- | --- | --- |
| A workspace or server variable that signs Claude Code in, such as `ANTHROPIC_API_KEY` | `scheduler: a sign-in outside the login pays here: a workspace or server variable signs the agent in, so login lgn-… would not pay; launch on the default login` | Claude Code would pay with the variable. A launch that names no login stays on the default login. |
| `apiKeyHelper`, or a variable that signs Claude Code in under `env`, in `~/.claude/settings.json` | The first row's refusal, with `apiKeyHelper in ~/.claude/settings.json signs the agent in`, or `ANTHROPIC_API_KEY under env in ~/.claude/settings.json signs the agent in`, in place of `a workspace or server variable signs the agent in` | Claude Code prefers those settings to a login file. |
| A `~/.claude/settings.json` the server cannot read: not a regular file, another hard link, not JSON, or over 1 MiB | The first row's refusal, with `~/.claude/settings.json may sign the agent in and cannot be read: <error>` in place of `a workspace or server variable signs the agent in` | It may hold either of the above. Fix the file the error names, or launch on the default login. |
| An agent definition (`--agent-definitions`) that gives `claude` its own executable | `scheduler: added logins require Claude Code or the shipped Codex agent. Codex also requires Docker with writable directory mounts and shared locks. Otherwise use the default login: this server runs claude from its --agent-definitions entry, whose executable leaves no place for an added login; use the default login, or the server's operator removes executable from that entry, or the entry, to use added logins` | The definition has no sign-in command and no account configuration to mount a login into. |
| An [Isolated](security.md#permission-tiers) session on an added Console login | `scheduler: login lgn-…: an Isolated session cannot use a Console login: it is a whole directory the session could change for later sessions; launch it at Default, or on another login` | The session could change the login's directory for later sessions. A Console default login runs Isolated as before. |

Anthropic's pages show how to stay [signed in to several accounts, each in
its own configuration directory](https://code.claude.com/docs/en/authentication),
offer [a Console account at a subscription
limit](https://support.claude.com/en/articles/11145838), and say [you can belong
to several Team or Enterprise
organizations](https://support.claude.com/en/articles/13566435), while the
[Usage Policy](https://www.anthropic.com/legal/aup) rules out creating multiple
accounts to "circumvent product guardrails", [Claude Code's legal
page](https://code.claude.com/docs/en/legal-and-compliance) says "Advertised
usage limits for Pro, Max, and Ultra plans assume ordinary, individual usage",
and, on sharing a login with teammates, the [consumer
terms](https://www.anthropic.com/legal/consumer-terms) say "You may not share
your Account login information, Anthropic API key, or Account credentials with
anyone else"; none of them says whether moving
between two of your own subscriptions at a usage limit is allowed or
forbidden.

## Follow and answer sessions

```sh
cloudfield sessions --needs-you
cloudfield sessions <session-id> --json
cloudfield wait <session-id> [<session-id>...] --timeout 30m
cloudfield logs <session-id>
cloudfield messages <session-id> --json
cloudfield message <session-id> "<reply>"
cloudfield interrupt <session-id>
cloudfield session set <session-id> --model <model> --effort <level>
```

Given several session ids, `cloudfield wait` returns when the first of them
would end a wait on it alone, prints that session and exits with its code;
when more than one would, the first in the order given. A session already in
such a state (finished, failed, needs you, parked or a broken wait) ends the
wait at once every time, so leave it out to wait on the rest. It reads the
sessions in the order given and stops at the one that ends the wait, so an
unknown id after that one is not reported. On timeout it prints every session,
and with `--json` nothing.

`cloudfield wait` exits 0 when the session finished, 1 when it failed, 3 when it needs
you, 4 when it is parked with nothing pending (its turn ended without a
report, or it went silent) and a message continues it, 5 when its wait broke
(a condition resolved and the wake never reached the agent, or its source
went unread for an hour), and 124 on
timeout. `cloudfield sessions --needs-you` prints on stdout a table of the
sessions waiting on a member, excluding paused sessions. A finished result
ready for review does not need a reply. Questions with an automatic default
are optional unless marked blocking or asked in a needs-input report.
`cloudfield sessions <session-id>` lists optional questions and how to answer
them; they do not end a wait. `cloudfield sessions --needs-you` prints on
stderr what each listed session needs from you, since when (`since <time>`:
when a request or a message was sent, when the server found a session
[stalled](failure-handling.md#stalled), else the session's last status
change; a request has no time from a server older than v0.11.0-nightly.2, or
when the server does not know it) and the command that answers
it, or that it waits on another member. `cloudfield
sessions <session-id>` prints that for one session on stdout, and for each
[wait](watches.md#session-waits) it holds an `until` line with since when, when it was last
checked and its deadline. With `--json` a
session carries its `agent`, its `mode`
(`standard`, `enhanced` or `background`, as `--mode` takes it),
`unacked_messages` (agent mail it has not acknowledged) and, when set,
`stalled` (the rule's name), `warning` (an
[Enhanced session's](enhanced-sessions.md) warning), `needs_you_since` (when the oldest request it
waits on a person for opened), `parent_run_id` (on a subsession, with `detached` once it runs on its own),
`wait_conditions` and `controller_member_id`. For one session,
`last_interruption` gives the time, [cause and available evidence](failure-handling.md#why-a-session-stopped)
when an agent connection or sandbox was lost. The owner can also see the
command to read a [saved VM console](terminal.md#saved-vm-console).

`cloudfield messages <session-id>` prints
the messages the session sent to or received from other agents, bodies
included; a line from the session to itself is one the server wrote to wake
it. What you send with `cloudfield message` reaches the agent as a prompt and
is not listed.

`cloudfield message --attach <path> <session-id> "<text>"` sends a file from
this computer with the message, and `--steer` adds the message to an Enhanced
agent's running turn instead of queueing it. Both flags go before the session
id: every word after it is the message, and either flag there is refused.

A permission request is the human's: show it with its options, and run the
`cloudfield answer <session-id> <request-id> <option-id>` they pick. It allows or
rejects once, never always. Relay a session's question to the human unless the
task they gave you already answers it.

`cloudfield interrupt` stops the agent's current turn and leaves the session
open; `cloudfield message` then starts the next one. It works on an Enhanced
session and on a Standard Codex session that is not paused. It prints
`sent an interrupt to session <session-id>` and exits 0 whether or not a turn
was running; `cloudfield timeline <session-id>` then shows the note
`sent an interrupt` with the member who ran it. A session the server saved to
disk for memory while it worked keeps its turn: the command fails; run
`cloudfield resume <session-id>` to wake it first. Any other Standard agent
stops only on its own key, so the command fails; **Human:** run
`cloudfield attach <session-id>` and press the key there. While
another member controls the session it fails with their name.

`cloudfield session set` changes the model, the effort or both of a running
Enhanced session, to values its agent offers: `cloudfield agent models <agent>`
lists models, and `cloudfield agent list --json` each agent's `effort_levels`.
It prints `session <session-id> set to model <model>, effort <level>` with the
values the agent reports afterwards, which can differ from the ones passed;
`cloudfield timeline <session-id>` then shows the note
`set model <model>, effort <level>` with the member who ran it. The model is
set first and stays changed if the effort then fails: the error then ends with
`; the session is now set to model <model>`. A paused session fails; run
`cloudfield resume <session-id>` first. A Standard session changes them only
inside the agent's own terminal, so the command fails; run
`cloudfield attach <session-id>` and change them there, or first
`cloudfield session switch <session-id> --mode enhanced` when its agent can
switch a running session
([enhanced-sessions.md](enhanced-sessions.md#switching-a-running-agent)). While
another member controls the session it fails with their name.

## Bring results back and publish

Ask the human before pushing or opening a pull request. Ask before
`cloudfield github connect`: it grants `repo`, `read:org`, `gist` and
`admin:ssh_signing_key`. **Human:** open the URL and enter the code.

Choose one command while the session is open:

- `cloudfield publish <session-id> --push-only` pushes commits without
  looking up or opening a pull request. This can update `main` directly.
- `cloudfield publish <session-id> --pr` pushes and opens or updates a
  GitHub pull request. A new branch targets its starting branch. A
  continued branch targets the workspace base.

For a new branch, plain `cloudfield publish <session-id>` includes the pull
request on GitHub. If that exact commit was already merged through the
matching PR, the command prints its link instead of pushing again.
For a session started with `--pr`, it updates that open
request. Stay on the pull request's branch and use a push remote for its
head repository, not a branch of the same name on another fork. If the
workspace destination differs, the new checkout has no `origin`. Check
`git remote -v` and add the verified head repository before publishing.
For `--continue-branch` or after switching away from a new branch, choose
a mode explicitly. Pushes use the branch's upstream or, without one, the
workspace origin. For other destinations, use Git in the session terminal.

Publish never force-pushes. It pushes commits only. If needed, ask the
agent to commit with `cloudfield message <session-id> "commit your changes"`.
A finished session needs `cloudfield resume <session-id>` before publishing.

`cloudfield close <session-id> --outcome completed` finishes a task without
claiming a merge. Use `--outcome merged` after merging, or `--outcome abandoned`
for work you decided against. None of these pushes or merges. After close,
`cloudfield pull <session-id>` fetches the backup branch into the linked clone.

When an ended session's branch did not reach its workspace (its final commit
or publish failed, the workspace's size bound refused it, or the server
keeps its checkout), `cloudfield sessions <session-id>` prints an
`unpublished` line per branch, then the error, and for a branch the retry
skips, why (`publish_refusals` with `--json`).
`cloudfield republish <session-id>` tries again now what the server tries
every hour, prints what is still not published and exits 1 while any is
([teams.md](teams.md#push-and-publish-bounds)). A checkout the server
keeps holds work its branch lacks: `cloudfield resume <session-id>` starts a
new sandbox with it, and `cloudfield discard <session-id>` deletes it and
that work; ask before you discard. `cloudfield close` and `cloudfield kill`
print the same when the end finishes before they answer: a `session
<session-id>: <branch> is not published: <outcome>` line per branch, then
the error and the commands. They still exit 0, since the session did close.

## Update

```sh
cloudfield server update --status
cloudfield update --check --json
```

Update the server before the clients. Ask the human first: `cloudfield server
update` (admin only) restarts the server, and `cloudfield update` replaces this
CLI. Sessions keep going through a server update.

## Remember Cloudfield

With the human's consent, add this line to their global agent instructions,
for example `~/.claude/CLAUDE.md` or `~/.codex/AGENTS.md`:

```text
This machine uses Cloudfield; for Cloudfield tasks run `cloudfield help agents` (`aether help agents` if `cloudfield` is not found).
```
