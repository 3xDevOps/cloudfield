# Run Cloudfield sessions from a coding agent

Use this reference to launch and follow sessions through the Cloudfield CLI.
Run `cloudfield help agents` to read it or `cloudfield <command> --help` to check flags.

## Set up

### 1. Confirm the machines

Confirm the Linux server that runs sessions, the user's computer that runs the
client, the repository and the user's choice of coding agent. Replace angle
brackets and their contents with the confirmed values.

Leave sudo, storage choices, claim links, sign-ins and approvals to the user
in a private terminal or browser. Never request, view or store passwords,
tokens, keys, device codes or claim links. Ask before incurring charges,
changing firewall rules, inviting people, pushing or publishing.
On failure, stop and report the failed step and the error with secrets removed.

### 2. Install the server over ssh

For a fresh install, follow [Install Cloudfield with the user](https://cloudfield.ai/install.md).
Have the user handle the installer in their own SSH terminal on the server.
Follow that page through the first reply, then stop. The remaining sections
are for tasks on a configured server.

### 3. Check the client connection

Run `cloudfield status` on the user's computer. Check the linked server
and the next missing step. Stop and hand it off if it starts with
`an admin runs:`, `a human runs:`, `a human runs in a terminal:` or
`a super admin links your GitHub account:`.
Also hand off any `agent login` command. Codex device sign-in can appear
without a prefix. Use `cloudfield status --json` for structured output.
For a self-hosted relay, confirm [the sign-in address](teams.md#another-edge).

A workspace is a repository on the server. Each session runs a coding agent
in a container or VM with its own checkout.

### 4. Add the repository

Choose one source.

```sh
cloudfield workspace import ~/src/app
cloudfield workspace import https://github.com/acme/app
```

A path imports the clone and pushes its checked-out branch to the server.
On a server with scoped sessions, import a local clone by path. A GitHub
URL import needs a personal GitHub login in the Environment, which scoped
sessions cannot use. On other servers, set up
[GitHub access](#bring-results-back-and-publish) first.
For a new mirror candidate, show the user `fetched <branch> at <commit>`.
Have them review the commit. If they accept it, they run
`cloudfield workspace mirror adopt --workspace <workspace-id> --generation <n> --commit <commit> --yes`
with the ID, generation and commit from the suggested command.

### 5. Install and sign in the agent

Install the user's [chosen agent](harnesses.md).

```sh
cloudfield agent add <agent>
```

**Human only.** In **Agents**, choose [Sign in](#sign-in-from-the-dashboard)
on the agent's row, or run `cloudfield agent login <agent>` in a private
terminal for an agent with a login command.

Check `cloudfield agent list --json` for `login_found`. This checks for saved
credentials. Only a successful request confirms that a key works.
A [workspace secret](harnesses.md#use-an-api-key) does not create a home
login. If the user configured a workspace key and `cloudfield status`
keeps naming `cloudfield agent login`, test the key with the user's permission.

### 6. Launch the first session

```sh
cloudfield session "summarize the README without editing files" --workspace app --agent <agent>
cloudfield wait <session-id> --timeout 30m
```

`cloudfield session` normally prints `session <session-id> <status>`. Use that
ID with `wait`. If your shell tool has a time limit, run `wait` in the
background or set `--timeout` below that limit and repeat on exit 124.
If a launch may have reached the server, use the printed
retry with `--idempotency-key` to follow the same launch.
`cloudfield session - --agent <agent> < task.md` reads the task from stdin.

For an eligible memory or disk refusal, the command waits if the server
keeps the launch. The server retries when there is room
([A launch that waits for room](failure-handling.md#a-launch-that-waits-for-room)).
It prints the server's refusal on stderr, again when the kind of refusal
changes, and then the same `session <session-id> running` line on stdout
once the session runs. The default waiting period is one day. The server
can change it. Pass `--no-wait` for immediate refusal.

After the waiting line, Ctrl-C requests cancellation. Confirmed cancellation
exits 130 and nothing starts later. The CLI also handles SIGTERM and
SIGHUP unless SIGHUP was ignored. On Windows, Ctrl-C and Ctrl-Break
request cancellation. Closing the console can terminate the CLI before
cancellation completes. Before the waiting line an interrupt
can end the command while the server is already
provisioning the session. When the server refuses or does not confirm the
cancel within 10 seconds, or the connection is lost while waiting, the
launch may still be kept. In each of these cases the command says so and
prints the command that follows the same launch, where Ctrl-C cancels it
while it waits. Once the session exists, an interrupt leaves it running
and prints the command that stops it. A second Ctrl-C gives up on a cancel
the server has not answered. A session that started after the wait
and ended `failed`, `interrupted` or `abandoned` before it ran exits 1 with
its reason.

A forced kill can leave the launch waiting. It may start when there is
room. Check the dashboard for **Cancel launch**.

`--no-wait` returns the refusal immediately. A server without waiting
support and `cloudfield session --template <name>` also skip this wait.

By default a session starts a new branch from the workspace base and the
agent [names it](coordination.md#name-the-session-branch). To choose another
starting point for the primary repository:

```sh
cloudfield session "backport the fix" --agent <agent> --from release --branch fix/backport
cloudfield session "finish the health check" --agent <agent> --continue-branch health-check
cloudfield session "address review comments" --agent <agent> --pr 42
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

When the session receives the role card with a linked issue, the agent
is asked to put `Fixes ENG-123` in the pull request description.
When creating a pull request, `cloudfield publish` and the Changes view's
**Publish…** use the server's body builder. It inserts the line before
trailing `Co-authored-by` trailers unless the body names the identifier.
Linking and closing depend on Linear's GitHub integration. Cloudfield
does not edit a body submitted directly with `gh pr create`.

## Add a repository

```sh
cloudfield workspace import <path|url>
```

Only an admin can add one. Re-running it for a clone already imported links the
clone to its workspace.

## Work across repos

```sh
cloudfield session "rename the /users endpoint in the API and the web client" --workspace web --repo api --agent <agent>
```

Each `--repo` workspace gets its own branch under `/repos/<name>`.
`cloudfield pull <session-id>` fetches each backup branch into the linked
clone and can fast-forward the checked-out branch.

## Add another laptop

**Human only.** Install the [client](client-install.md) on that laptop, then run these commands privately.

```sh
cloudfield login
cloudfield servers
```

These commands use the default relay on a fresh laptop. For
[another edge](teams.md#another-edge), add `--edge` with its verified
URL to both commands and to the link command below.

Use the same GitHub account. Confirm
the server ID with their admin, then run `cloudfield link <server-id>`.

## Add a teammate

The teammate needs a GitHub account of their own. Confirm their GitHub
login, role and workspace with the admin. An admin can invite collaborators
and viewers into workspaces they own.
[Check the workspace](teams.md#invite-a-teammate) with `cloudfield workspace list`.

Have the human run `cloudfield invite --github <login> --role <role> --workspace <workspace>`
in their own terminal and send the private link directly to the teammate.
An invited account can usually join from **Your servers** after GitHub
sign-in. In a terminal, use the server ID for an account invitation or the
full link if needed. On Windows, run `cloudfield.exe link '<invite link>'`
in PowerShell for a full link.
The `.cmd` shims can split links at `&` or expand `%`.
The teammate runs
`cloudfield login`, then `cloudfield link <server id>` or
`cloudfield link '<invite link>'`. Then both
[confirm access](teams.md#check-your-workspace).

## Add a coding agent

```sh
cloudfield agent add <agent>
# Human only, for an agent with a login command
cloudfield agent login <agent>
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
agent in from your Environment terminal. See [supported agents](harnesses.md).

## Sign in from the dashboard

Interactive dashboard sign-in needs a gateway with a terminal socket,
such as `cloudfield gui`. Saving a supported Codex API key needs no
terminal. The dialog shows **Sign in** and **Done**, with **Name** first
when adding a login.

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
- In an open Enhanced session's Chat, an authentication refusal can
  offer **Sign in to `<name>` again** for an added login or **Sign in
  again** for the default. The viewer must own the account (the account
  member or, if unset, the launcher) and the gateway must support sign-in.

When the server offers both Claude Code sign-in methods, choose one
before starting. Reauthenticating an added login of known kind uses
[the recorded method](#claude-subscription-or-anthropic-console).

For Codex, choose ChatGPT device sign-in or an OpenAI API key when the
server offers it. **Sign in** and **Switch account** change your default
Codex login across workspaces. Saving a key over an existing login needs
confirmation. To keep a separate sign-in, use [Named Codex logins](#named-codex-logins).

For terminal sign-ins, the dialog opens a terminal and types the agent's own
sign-in command, such as `claude auth login`. For a sign-in link on a
vendor's own sign-in host (Claude Code's and Codex's), **Open sign-in page**
opens it and **Copy link** copies it, so you can sign in on another device;
for any other agent, use the terminal. **Paste code** is only for Claude Code:
enter the code the page gives you and choose **Send**. Codex with ChatGPT shows a device
code in the terminal, which you enter on the website. An ordinary default login runs its
command in a new tab of your Environment terminal. A named login runs
the sign-in command in its own sandbox, as the CLI does. **Cancel sign-in** stops it. **Close** leaves it
running. For an added login, **Agents** then shows **Return to the sign-in**,
from this or any other device. Opening **Add private login** for Codex or
**Add named login** for Claude Code while it runs offers the same button.
A default login's sign-in keeps running in the Environment terminal tab the
dialog names. Opening **Sign in** again starts a new one. **Done** shows the login Cloudfield found.

On a server with [scoped sessions](scoped-sessions.md#what-a-scoped-session-sees-of-the-home),
the shipped Claude Code and Codex default sign-ins can run in separate
sandboxes. Other default sign-ins are refused. For Claude Code use
`cloudfield agent login claude` for a subscription. A Console login must
be added separately. For Codex use `cloudfield agent login codex`.
For a sandbox sign-in the dashboard shows `Run this command in your
terminal to sign in.` with a copy button, or **See why** for a refusal.
Added logins depend on server support. Worker sign-ins have further limits.

For Claude Code on a server without scoped sessions, the user can run these commands privately.

```sh
cloudfield agent login claude              # your default login
cloudfield agent login claude --console    # your default login, through the Anthropic Console
cloudfield agent login claude --as work    # add a login named work
cloudfield agent login claude --attach lgn-…
```

For a default terminal sign-in outside scoped sessions, the CLI opens a new tab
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
End Codex sessions using your login or your home first. Free any sandboxes
those sessions keep.
A session on a [named Codex login](#named-codex-logins) mounts its own
Codex directory and leaves the default alone.

For Claude Code, **Switch account** opens the sign-in dialog on your signed-in default login,
with **Sign in with** as above, so you can move it to another account or from
a Claude subscription to an Anthropic Console account. The CLI is
`cloudfield agent login claude`, with `--console` for the Console.

An ordinary default sign-in can rewrite the files sessions use. For a
switch, the dialog and CLI ask the server with `agent.login.check`
before starting. It refuses while Claude Code sessions use
the default login. The dialog shows the refusal with **Retry**; the CLI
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

After a switch, **Done** reads the default login back. If the kind,
organisation ID and email match the previous values, with at least one
account field recorded, it says the login did not change and offers
**Start again**. When the kind differs from the one you
chose, it says what Cloudfield found in which file instead of a plain
success. If `~/.claude/.credentials.json` still holds a subscription,
the dialog warns Claude Code may still use it. With a saved Console API
key as well, the dialog cannot identify which account pays.
How Cloudfield labels a home holding several sign-ins, and when
that label may not be the account Claude Code bills, is in
[harnesses.md](harnesses.md#claude-code). Cloudfield deletes no login file.

### Claude subscription or Anthropic Console

Where supported, the dialog's **Sign in with** offers two methods
before sign-in starts. The CLI takes `--console` for the second.

| Choice | Runs | Bills |
| --- | --- | --- |
| **Claude subscription** | `claude auth login` | The subscription's usage windows |
| **Anthropic Console** (`--console`) | `claude auth login --console` | Per API use, to the Console organisation |

For Anthropic Console, check what Claude Code saved. When signing in
again with an added login, choose the method that matches its kind.

- **Sign in with your Console account** saves a profile (kind `console`)
  without an API key. As the default login it is kept under
  `~/.config/anthropic`; as an added login, in the login's directory.
- **Create an API key** stores a Console key (kind `api_key`). The
  default login keeps it as `primaryApiKey` in Claude Code's configuration.
  An added login keeps it outside your home. Sessions using that login get
  the key as `ANTHROPIC_API_KEY` ([Several logins](security.md#several-logins)).

Either Console sign-in as the default login is billed per use
([harnesses.md](harnesses.md#claude-code)). For the default login, **Sign
in with** starts at **Anthropic Console** when that login is of kind
`console` or `api_key`, else at **Claude subscription**. **Sign in again** of
an added login of kind `subscription`, `console` or `api_key` offers no
choice: the server runs the sign-in of the kind the login recorded, also when the client
sends no `console`, and refuses `console` for a subscription login, so the
dialog says which kind it runs; to sign in with the other kind, add a new
login. One of unknown kind offers **Sign in with**, and the server runs what
it sends. The dialog offers it,
and the CLI takes `--console`, only when `agent.list` gives the agent a
`console_login_command`. On a scoped-sessions server, add a separate Console login with
`cloudfield agent login claude --as <name> --console`. A default login
cannot use `--console` there. Do not combine `--attach` with `--console`.
Attaching returns to the existing sign-in.

## Named Codex logins

Collaborators and higher roles can add private logins for shipped Codex
when the server supports `codex-logins` and the runtime below. On **Agents**, choose
**Add private login** beside Codex. Give it a unique name and choose
**Continue**. For **ChatGPT device code**, enable device code login in
ChatGPT's security settings. If unavailable, check your workspace permissions. Choose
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
under the task box. A fresh launch uses **Default login** unless you
choose a private login. Check **Login** again after changing agents or accounts.

**Human only.** In a private terminal, use `--as` to add the login and `--login` to select it.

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
Leaving out `--login` keeps the usual default behavior.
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
order and Automatic switch below apply to Claude Code.

A **login** is one sign-in of an agent. Your **default login** is the one in
your home, which **Agents** > **Sign in** or `cloudfield agent login claude`
signs in. Claude Code can also keep **added logins**, stored on the server
outside your home. Choose the login for each project when you launch.
Add one with **Agents** > **Add named login** or from
the CLI:

```sh
cloudfield agent login claude --as work     # add a login named work
cloudfield agent logins                     # list your logins in priority order
cloudfield session "fix the flaky test" --agent claude --login work
```

Notes, reasons and prompts name a login as its member's name with an added
login's name after it, `Ada (work)`; a default login is the member's name
alone. The dashboard's **Agents** page lists the same logins with the same
controls, and the **Login** menu on the **New session** page names one or,
with **Add a login…**, adds one and picks it. The CLI strips the RPC error prefix for
`cloudfield agent login` and `cloudfield agent logins`. The dashboard may
prefix a sign-in failure with `agent.login.result:`.

### Add a login

Adding a login needs a role that may launch sessions, collaborator or above
([teams.md](teams.md#roles)); a viewer is refused with `agent.login.add:
permission denied: launching sessions requires the collaborator role`. It
also needs Claude Code installed in your environment, or the CLI stops with
`agent claude is not installed in your environment; run cloudfield agent add
claude first`, and a server that advertises the `logins` feature.
In the dashboard, **Add named login** is
disabled with the server's reason when the server refuses added logins, and a
member whose role may not launch sessions sees the server's refusal under
**Sign-in not started** when they choose **Start sign-in**.

In the dashboard, **Name** takes the login's name and shows the rule below as
you type. Here and in **Rename**, a typed space becomes `-` and capitals become
lowercase. **Sign in with** picks **Claude subscription** or **Anthropic
Console**. Select **Start sign-in**. The
sign-in step is described in [Sign in from the
dashboard](#sign-in-from-the-dashboard). **Done** shows the kind, email and
organisation Cloudfield read, where the login sits in your order, and the
**Automatic** switch. A new login starts with **Automatic** on. Turn it off
if you want to use the login only when you name it.

From the CLI, `--as <name>` runs `claude auth login`, or with `--console`
`claude auth login --console`, in a separate sandbox. The new login's directory
receives the sign-in. Scoped sessions use a separate home for sign-in.
Other sessions mount your home. In both cases, the sandbox uses
`claude` from your `~/.local/bin`. Sign in only if you trust that copy.
See [Several logins](security.md#several-logins). The CLI prints:

```text
adding login work as lgn-…: claude auth login runs in a sandbox of its own; follow its prompts
if this terminal goes before the sign-in ends, return to it with: cloudfield agent login claude --attach lgn-…
```

**Human:** run it in your own terminal and follow the prompts; without a
terminal it prints the command for one and reserves nothing. After signing
in, check the account and plan with `cloudfield agent logins`. For the new
login `work`, the CLI also prints:

```text
Automatic is on: Cloudfield may start your sessions on it; turn it off with: cloudfield agent logins auto work off
```

A name has 1 to 32 lowercase letters, digits and `-`, starts with a letter or
digit, and is unique among your logins. `default` and names starting with
`lgn-`, the form of a login's id, are refused.

You can add a Claude subscription (claude.ai) sign-in, or, with **Anthropic
Console** or `--console`, an Anthropic Console sign-in, with or without
creating an API key. `agent.login.add` takes `console: true` for the second.
Removing a login that holds an API key deletes Cloudfield's copy and does not
revoke the key: delete it in the Anthropic Console. Nothing is added when the
sign-in:

- saved nothing: `the sign-in ended before Claude Code saved a login; nothing
  was added`;
- recorded the same email and organisation as a login you have: `this sign-in
  is the account and organisation your login "work" is signed in to, so it was
  not added; sign in to another account to add a login`. When a login you have
  cannot be read for this check: `your login "work" could not be read to check
  this sign-in is another account, so it was not added: <error>`.

Only one managed sign-in runs per member. For a second Claude Code
`--as` during a Claude Code sign-in, the CLI prints
`the sign-in of login "work" (lgn-…) is still running; finish it first`
and shows how to attach. For another agent, follow the printed
`--attach` command. While a Codex API key is being saved, wait and
check `cloudfield agent logins codex` instead.

A sign-in whose terminal is not opened
within 10 minutes, or whose container does not start within 5, ends with
nothing added; one still running 15 minutes after its container started,
which can be minutes after its terminal opened, is stopped. Closing
your terminal does not end it: `cloudfield agent login claude --attach
<login-id>` returns to it, or, for 10 minutes after it ended, prints how it
ended. When the connection is lost while the CLI waits for that outcome, the
CLI says so and prints the `--attach` command, then asks once more on a new
connection to the same server for up to 30 seconds, the dial included.
The CLI prints a result if it arrives. Otherwise the error names both
failures, says the sign-in may still be running and gives the `--attach`
command again. The server keeps a running sign-in and its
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
Anthropic Console login which answer to give Claude Code: **Create an API
key** for a login of kind `api_key`, **Sign in with your Console account** for
one of kind `console`; then
**Start sign-in**, then the terminal. A login whose kind Cloudfield does not
know offers **Sign in with** instead. On a server whose `agent.list` gives no
`console_login_command`, an Anthropic Console login is not signed in again:
choose **Close**. For supported sign-ins the dialog runs
`agent.login.add` with `replace` set to the login's id; the server runs the
sign-in of the kind the login recorded, `console` deciding only for a login
of unknown kind, and refuses `console` for a subscription login with
`no Anthropic Console sign-in: your login "work" is a subscription login, so
it signs in again with a subscription; add an Anthropic Console login as a
new login`. When it succeeds, it keeps the
login's id, name, place in your order and Automatic setting as they are
when it ends, so a rename or switch you change meanwhile stays. The CLI has no such
command. Removing and adding a login creates a new login with fresh
settings in the usual order. Removal deletes the saved files and is
refused while a session holds the login.

The sign-in must be of the login's kind and, when the login recorded an email
and organisation, of that account; otherwise nothing changes and it fails
with `this sign-in is a console login and your login "work" was added as a
subscription login, so it was not signed in again; add it as a new login`, or
`this sign-in is <email> in organisation <name>, not <email> in organisation
<name>, the account your login "work" holds, so it was not signed in again;
add it as a new login`. A login that recorded no email or organisation takes
any sign-in of its kind. Check the account `cloudfield agent logins`
shows. The check for an account you already have skips
the login being signed in again.

Cancelled, failed or timed out, it leaves the login's files as they were. A
login removed while it ran is not added back: `login work was removed while
you signed in; nothing was added`. A session running on the login
keeps the old sign-in's files and runs on until it ends. A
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
| `KIND` | `subscription`, `console` (a Console sign-in without a key), or `api_key` (a Console API key) |
| `PLAN`, `EMAIL`, `ORGANISATION` | What Claude Code recorded at sign-in |
| `USAGE` | Each usage window's share used; otherwise the read's status, such as `unsupported` for a Console login, which has no windows, or `stale`; `not read` when the request failed; `-` when nothing was read. Errors are printed under the table |
| `AUTOMATIC` | Whether the login is eligible by default |
| `BILLED` | `per use` when the recorded kind is `console` or `api_key`. It labels the sign-in Cloudfield reads, not who pays: [What does not work](#what-does-not-work-with-added-logins) and [security.md](security.md#several-logins) list what can pay instead |
| `YOUR SESSIONS` | How many of your sessions that have not ended run on it; `-` when they could not be read, with the error on stderr. Ended sessions whose sandbox is still being removed, which still block **Remove**, are not counted |

`--json` prints the same, with the ids of those sessions (`null` when they
could not be read). The other commands take a login's name or id:

With a second added login, `spare`:

```sh
cloudfield agent logins order work default spare   # every login once, default included
cloudfield agent logins auto spare off
cloudfield agent logins rename spare personal
cloudfield agent logins remove personal         # asks first; --yes without a terminal
```

- **Order** sets the priority for launches without `--login`.
  A new login of kind `subscription` goes just before
  the first login in your order whose recorded kind is `console` or
  `api_key`, or last when there is none; a new `console` or `api_key` login goes last. The
  first eligible login with Automatic on is the
  [launch default](#which-login-a-session-starts-on).
- **Rename** changes the name; the id stays.
- **Remove** deletes the login's files and its row from the server.
  Cloudfield does not sign the login out at Anthropic. Adding it again gives
  a new id and the settings a new login gets.

**Automatic** is on when the login is added. Turning it off does not stop
existing sessions. You can still name the login with `--login` or choose it
in [Switch subscription](teams.md#switch-subscriptions-mid-session).

**Remove** is refused while anything may still mount the login: a session on
it that has not ended and has a sandbox or is starting one, an ended
session whose end has not removed its sandbox yet
([failure-handling.md](failure-handling.md#how-a-session-ends)), a
move taking a session to it, a [subsession](teams.md#subsessions) queued or
launching on it. During server recovery, retry after
`the server is still recovering its sessions; try again in a moment`.
If the server has yet to read every kept container record, retry shortly.
If it cannot read a record, it retries hourly. Ask the operator to check
the server log for the file if the error persists.
An ended session releases the login once its sandbox is removed.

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

The default login is not renamed or removed here. Order and Automatic
cover it once you have added a login. The Automatic setting persists if you
remove your last added login. Restore it with `cloudfield agent logins auto default on`.

### Usage credits

Usage credits can pay for work beyond a Claude subscription's limit.
Check the provider's billing settings before running work that may incur charges.
In **Agents**, select the login count on the Claude Code card, such as
**1 login**, or run `cloudfield agent logins`.
Where Anthropic reports the amounts, you see `Usage credits spent: USD 12.34
of USD 50.00` and `Usage credits balance: USD 5.00`. Only the login owner sees
these amounts.
The amounts alone do not tell you whether usage credits are on.

**Start new sessions at the plan limit** is on by default for each
Claude subscription login. Turn it off to stop an automatic launch on
that login when the server's last valid reading shows at least 95% of
the 5-hour or weekly allowance used. Cloudfield does not try another
login. Running sessions keep going and can spend credits.

The switch stays off across restarts. The usage reading does not.
After a server restart or when Claude refreshes its sign-in, Cloudfield
needs a new reading. An expired sign-in or a failed usage check can
also leave Cloudfield without one. Until it gets a current reading,
automatic starts can still spend credits. Check **Agents** for usage
before relying on the pause.

To start one session anyway, choose the login by name under
**New session → Login** or name it on the command line. For example,
to use the login in your home, run
`cloudfield session "Review the README" --agent claude --login default`.
This leaves the switch off. Templates do not accept `--login`. To retry
a template, wait for the reset or turn the switch on. Only you can
change the switch. It does not change your settings at Anthropic.

### Which login a session starts on

`--login <name>` takes one of your own logins by name or id; `--login default`
is the login in your home. Only a login's owner names it.

For Claude Code without `--login`, selection uses the first login in your order that is
automatic and can serve it: it holds a sign-in, the session can mount it, and
nothing in [What does not work](#what-does-not-work-with-added-logins) rules
it out. A default login whose files the server cannot read counts as able to
serve. When a workspace or server variable or `~/.claude/settings.json` signs
Claude Code in, automatic selection uses the default login because the
external setting can override login files. When no automatic login can serve, the launch fails
with:

```text
none of your logins starts a session unless you name it: <login>: <why>; name one with cloudfield session --agent claude --login <name>, or let Cloudfield choose it with cloudfield agent logins auto <name> on
```

`<login>: <why>` repeats, separated by `; `, once for each login, and reads
`<login> is automatic off` for a login with Automatic off. The full command is
`cloudfield session "<task>" --agent claude --login <name>`.

### When a plan limits one model

If you see `This login has no Opus usage left; choose another model`,
choose a model your plan still offers or wait for the limit to reset.
A usage window labeled with a model applies to that model. Check its reset
time separately from the plan's other windows.

### When a login runs out

Check `cloudfield account usage` or the provider's
usage page. Wait for the limit to reset before continuing. See
[Usage limit mid-session](failure-handling.md#usage-limit-mid-session).

### What does not work with added logins

| Setup | Refusal | Why |
| --- | --- | --- |
| A workspace or server variable that signs Claude Code in, such as `ANTHROPIC_API_KEY` | `scheduler: a sign-in outside the login pays here: a workspace or server variable signs the agent in, so login lgn-… would not pay; launch on the default login` | Claude Code would pay with the variable. A launch that names no login stays on the default login. |
| `apiKeyHelper`, or a variable that signs Claude Code in under `env`, in `~/.claude/settings.json` | The first row's refusal, with `apiKeyHelper in ~/.claude/settings.json signs the agent in`, or `ANTHROPIC_API_KEY under env in ~/.claude/settings.json signs the agent in`, in place of `a workspace or server variable signs the agent in` | Claude Code prefers those settings to a login file. |
| A `~/.claude/settings.json` the server cannot read: not a regular file, another hard link, not JSON, or over 1 MiB | The first row's refusal, with `~/.claude/settings.json may sign the agent in and cannot be read: <error>` in place of `a workspace or server variable signs the agent in` | It may hold either of the above. Fix the file the error names, or launch on the default login. |
| An agent definition (`--agent-definitions`) that gives `claude` its own executable | `scheduler: added logins require Claude Code or the shipped Codex agent. Codex also requires Docker with writable directory mounts and shared locks. Otherwise use the default login: this server runs claude from its --agent-definitions entry, whose executable leaves no place for an added login; use the default login, or the server's operator removes executable from that entry, or the entry, to use added logins` | The definition has no sign-in command and no account configuration to mount a login into. |
| An [Isolated](security.md#permission-tiers) session on an added Console profile (`console`) | `scheduler: login lgn-…: an Isolated session cannot use a Console login: it is a whole directory the session could change for later sessions; launch it at Default, or on another login` | The session could change the login's directory for later sessions. A Console default login runs Isolated as before. |

Follow your provider's terms for each login. Do not use multiple accounts to
bypass usage limits.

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
unknown id after that one is not reported. On timeout after a successful
read it prints all the sessions. With `--json` it prints one session for a
single-session timeout and nothing on stdout for a multi-session timeout.

`cloudfield wait` exits 0 for finished work and terminal states other than
failure or interruption, 1 for failure or interruption, 3 for attention,
4 for waiting, idle or answered, 5 for a broken wait (including a missed wake),
and 124 on timeout. On exit 4, read the result with
`cloudfield logs <session-id>`. Send a message only if more work is needed.
A paused live session or one waiting on agents, CI or a process
keeps the wait open.
See [failure handling](failure-handling.md) for recovery steps.

`cloudfield sessions --needs-you` prints on stdout a table of the
sessions waiting on a member, excluding paused sessions. A finished result
ready for review does not need a reply. Questions with an automatic default
are optional unless marked blocking or asked in a needs-input report.
`cloudfield sessions <session-id>` lists optional questions and how to answer
them; they do not end a wait. `cloudfield sessions --needs-you` prints on
stderr what each listed session needs from you, since when (`since <time>`:
when a request or a message was sent, when the server found a session
[stalled](failure-handling.md#stalled), else the session's last status
change. Request times are omitted if the session lacks `needs_you_since`
or the item lacks a timestamp) and the command that answers
it, or that it waits on another member. `cloudfield
sessions <session-id>` prints that for one session on stdout. With `--json` a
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

`cloudfield messages <session-id>` lists agent mail, 50 messages by default.
Use the printed `--before` cursor for older messages. A message from the
session to itself can be a server wake. Unless you own the session or have
admin rights there, you see only the first line of a wait notification. Member prompts sent with `cloudfield message` are separate.

`cloudfield message --attach <path> <session-id> "<text>"` sends a file from
this computer with the message, and `--steer` adds the message to an Enhanced
agent's running turn instead of queueing it. Both flags go before the session
id: every word after it is the message, and either flag there is refused.

A permission request is the human's: show it with its options, and run the
`cloudfield answer <session-id> <request-id> <option-id>` they pick.
Without `--always`, the selected permission applies once. Do not add
`--always` on the human's behalf. Relay questions unless the task answers them.

`cloudfield interrupt` stops the agent's current turn and leaves the session
open; `cloudfield message` then starts the next one. It works on an Enhanced
session and on an unpaused Standard Codex session using app-server. It prints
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

Ask the user before pushing or opening a pull request.
For private fetches and pushes from a scoped session, follow
[GitHub access](scoped-sessions.md#github-access). Without a repository
token broker, the session starts without a GitHub login.
On an unscoped server, have the user run `cloudfield github connect` in a private terminal.
Review the requested scopes (`repo`, `read:org`, `gist`,
`admin:ssh_signing_key`) before approving access.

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
An ended session needs `cloudfield resume <session-id>` before publishing.

Before closing, check attached subsessions and save any ignored files
you need elsewhere. If you're unsure whether the user needs the sandbox,
ask first. Closing stops the subsessions and removes the sandbox.
Resuming creates a new sandbox without those files.

`cloudfield close <session-id> --outcome completed` finishes a task without
claiming a merge. Use `--outcome merged` after merging, or `--outcome abandoned`
for work you decided against. None of these pushes or merges. Without a
terminal, `close` proceeds even if it prints warnings. After close,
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

## Remember Cloudfield

With the human's consent, add this line to the global instruction file
their agent uses.

```text
This machine uses Cloudfield. For Cloudfield tasks run `cloudfield help agents` or `cfd help agents`.
```
