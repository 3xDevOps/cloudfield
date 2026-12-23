# Agents

Choose a coding agent, install its CLI and sign in with the vendor.
For a supported agent, Cloudfield runs the installer when you click
**Install** in **Set up** or run
`cloudfield agent add <name>`. It installs into your [environment](environments.md),
your personal sandbox on the server. Your sessions use that installation.

On v0.10.0, [sign in to Codex](#codex) with a device code.
**Developer nightly** notes describe newer options for fast iteration. If your release lacks the `cfd`
shortcut, use `cloudfield` throughout this guide.

## Supported agents

Cloudfield has three launch modes. **Standard** shows the agent's
own terminal UI. **Enhanced** drives the agent over the Agent Client Protocol
and shows messages, tool calls and permission prompts as dashboard controls
([Enhanced sessions](enhanced-sessions.md)). **Background** runs the
agent once without input, commits the result and exits.

| `--agent` | CLI | Sign in | Known limits |
| --- | --- | --- | --- |
| `antigravity` | Antigravity CLI (runs as `agy`) | run `agy` | None known |
| `claude` | Claude Code | `claude auth login`, or `/login` inside `claude` | The Enhanced adapter runs on the Claude Agent SDK; Background stays on `claude -p` |
| `codex` | OpenAI Codex CLI | `codex login --device-auth` or [save an API key](#codex) | Standard sessions need Codex 0.131.0 or newer; subagents do not nest in Enhanced |
| `copilot` | GitHub Copilot CLI | `copilot login --device-code` | Enhanced sessions cannot take back `--allow-all` |
| `cursor` | Cursor CLI (runs as `agent`) | `NO_OPEN_BROWSER=1 agent login` | A Cursor admin policy can bring back approval prompts |
| `gemini` | Gemini CLI | API key, or `NO_BROWSER=true gemini` | Serves paid API keys and Code Assist only |
| `omp` | oh-my-pi | `/login` inside `omp` | Sharing an account shares a whole directory |
| `opencode` | OpenCode | `opencode auth login` | Never auto-updated; reports no usage |
| `pi` | pi | `/login` inside `pi` | None known |

What each agent can do (side questions require a developer nightly):

| `--agent` | Standard status | Standard mail | Enhanced | Mode switch | Background tasks | Idle sleep | Side questions | Unwind | Set up suggests |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `antigravity` | none | none | none | no | no | no | no | no | Standard |
| `claude` | turn start and end | hooks and idle wake | adapter | yes | yes | yes | yes | yes | Enhanced |
| `codex` | turn start and end | idle wake and mid-turn steer | adapter | no | no | no | no | yes | Enhanced |
| `copilot` | none | hooks and typed idle wake | built in | no | no | no | no | yes | Enhanced |
| `cursor` | none | hooks you install and typed idle wake | built in | no | no | no | no | no | Enhanced |
| `gemini` | none | hooks you install and typed idle wake | built in | no | no | no | no | yes | Enhanced |
| `omp` | turn start and end | hooks and idle wake | built in | yes | no | no | yes | yes | Enhanced |
| `opencode` | turn start and end | hooks and idle wake | built in | no | no | no | no | yes | Enhanced |
| `pi` | turn start and end | hooks and idle wake | adapter | no | no | no | yes | yes | Standard |

- **Standard status** is what a Standard session reports of its turns
  ([Status reporting](#status-reporting)). With none, a session that goes quiet for
  `--stall-threshold` parks as **Waiting** with a reason starting `stalled:`
  ([failure-handling.md](failure-handling.md)).
- **Standard mail** is how a Standard session learns that mail, a message from a
  person or another session, is waiting in its inbox: hooks at turn boundaries,
  plus idle wake, which starts a turn in a waiting session
  ([Incoming coordination hooks](#incoming-coordination-hooks)). A **typed**
  idle wake is one line the server types into the agent's terminal
  ([Typed wake](#typed-wake)). Enhanced sessions
  need neither: the server prompts the idle session
  ([Mail](enhanced-sessions.md#mail)). **Mid-turn steer** means mail and your
  messages reach a working session as a steer instead of waiting for its turn
  to end.
- **Enhanced** is built into the agent's CLI, served by a separate
  [adapter](#enhanced-adapters), or missing.
- **Mode switch** moves a running session between Standard and Enhanced
  ([Switching a running agent](enhanced-sessions.md#switching-a-running-agent)).
  To change agents instead, use [Switch agent](enhanced-sessions.md#switch-to-a-different-agent)
  in an Enhanced session.
- **Background tasks**: an Enhanced session stays working while the agent's
  background subagents and commands run
  ([Background work](enhanced-sessions.md#background-work)).
- **Idle sleep**: an idle Enhanced session's container is stopped and started
  again on its next use, and the agent continues the same conversation
  ([Idle sleep](failure-handling.md#idle-sleep)), or, when it cannot restore
  it, waits for you
  ([A conversation not restored](enhanced-sessions.md#a-conversation-not-restored)).
  Sessions of the other agents
  stay awake. In a VM, every agent's sessions sleep
  ([Sessions in VMs](failure-handling.md#sessions-in-vms)).
- **Side questions**: `yes` means the session's own agent can answer. In a
  Standard or Enhanced session with any other agent, `/btw <question>`
  in the dashboard asks you before sending the question and session context
  to your own Claude Code Assistant instead
  ([Side questions](enhanced-sessions.md#side-questions)).
- **Unwind**: whether `/unwind` can take an Enhanced session back to an
  earlier message
  ([Unwind to an earlier message](enhanced-sessions.md#unwind-to-an-earlier-message)).
- **Set up suggests** is the mode **Set up** picks first. The dashboard then
  remembers your choice per agent
  ([Choose Enhanced](enhanced-sessions.md#choose-enhanced)), and `cfd session`
  defaults to Enhanced where it is installed, else Standard. A Background session of an agent it suggests Enhanced for,
  except Claude Code, uses the agent's ACP server once it is installed
  ([Background sessions](enhanced-sessions.md#background-sessions)).

Other CLIs work as [custom agents](#custom-and-unlisted-agents).

## Set up an agent

You do this once per agent, per person.

1. On your own computer, replace `<name>` with an agent from the table.
   For example, install Codex with its Enhanced adapter by running
   `cloudfield agent add codex --enhanced`. For Standard, use
   `cloudfield agent add <name>`.

   On v0.10.0, run the command with your environment's main terminal at
   a shell prompt. The CLI runs the installer in that terminal and leaves
   you there. Wait for it to finish and type `exit` to return to your computer.

   **Developer nightly.** For a shipped agent, the CLI opens a new tab of your
   environment's terminal, named `install-<name>-<six letters or digits>`,
   types `sh -c '<install command>' && exit` into it and attaches your
   terminal until the tab closes. A successful install closes the tab; a
   failed one, or Ctrl-C, leaves it at its shell with the error on screen,
   and `exit` closes it. It never types into a tab already open, such as
   `main`, where an editor or an agent would take the command as input. At
   six tabs the server refuses the new one and the CLI stops with
   `cloudfield: at most 6 terminal tabs are open; close one and try again` and how to close a
   tab. Without a terminal (an agent's shell, CI), it runs the install
   on the server, waits up to 10 minutes, prints the end of the install log and
   `installed <name>`, then `sign in with: cloudfield agent login <name>`. A failed
   install exits 1 after the log with
   `cloudfield: agent <name>: the install command exited <n>; its output is above`.
   `cloudfield agent add claude` ends with
   `Enhanced is recommended: cloudfield agent add claude --enhanced` until the
   adapter is installed.
   The agent installs into `~/.local/bin`, which persists in your home. Add
   `--enhanced` to install the Enhanced adapter too (see
   [Enhanced adapters](#enhanced-adapters)). In the dashboard, **Set up** on the
   **Agents** page or onboarding's **Agent** step does the same: it lets you
   pick Standard or Enhanced, installs the agent and offers sign-in.

   Run `cloudfield` on your computer. It is not installed in the environment.

2. Sign in. On v0.10.0, click **Log in** for the installed agent
   on the **Agents** page. If setup is still open, continue there. Choose
   **Copy login command**, paste it at a shell prompt in the environment
   terminal, check the command and press Enter. For the CLI, run
   `cloudfield agent login <name>` on your computer with the same terminal
   free. Complete sign-in. Before typing `exit` at the main shell prompt,
   save any work in other environment tabs. They close too.

   **Developer nightly.** **Agents** > **Sign in** on the agent's row opens
   the sign-in dialog ([agents.md](agents.md#sign-in-from-the-dashboard)).
   In **Onboarding → Agent**, choose **Sign in** beside an installed Claude
   Code, or **Sign in to Claude Code** after installation. **Use the terminal
   instead** shows the manual steps.
   [Codex API key sign-in](#codex) needs no terminal. Otherwise the dialog runs
   the agent's own sign-in command (the **Sign in** column above, such as
   `claude auth login`) in a new tab of your environment terminal. The dialog
   does not forward ports. Its **Copy link** and **Open sign-in page** buttons
   appear only for Claude Code's and Codex's own sign-in hosts. When the
   sign-in link redirects to a `localhost` callback (a loopback OAuth link,
   as opencode, pi and omp print), the dialog shows it only in its terminal:
   run `cloudfield forward terminal <callback-port>` on your computer, then
   copy the link the sign-in printed and open it on that computer. Or sign in
   in a terminal tab of the Environment page on a gateway that can forward,
   where clicking the link starts the forward. The alternative, from your own
   computer, is `cloudfield agent login <name>`.

   On a terminal, this opens the environment's terminal with the agent's
   sign-in command typed (the **Sign in** column above); finish it there. The
   environment has no browser: open the URL the CLI prints in your own browser.
   In a dashboard terminal tab (not the sign-in dialog), clicking an OAuth URL
   with a loopback redirect starts the callback forward for you. From the CLI, start it yourself in a second
   terminal on your computer before you finish the browser flow. Run
   `cloudfield forward terminal <callback-port>` with the port from the URL.

   Device-code logins need no forward.

   Without a terminal, Codex accepts a [key on stdin](#codex) or a
   device code. By default `cloudfield agent login codex` runs
   `codex login --device-auth` in a new terminal tab, `login-codex-<id>`,
   prints its output as plain text as it arrives, so the URL and code reach
   you, and waits for it to end. It then prints
   `codex: login file found; cloudfield account usage checks that the vendor accepts it`,
   or exits 1 naming Codex's exit status. Running it again starts a new
   sign-in with a new code. Ctrl-C stops only the CLI; the sign-in runs on in
   its tab until it ends or the code expires. The token stays in your home on
   the server; no call returns it but a
   [sign-ins export](privacy.md#sign-ins) you make, encrypted.

   Every other agent's sign-in needs typed input (a pasted code, a picker, a
   y/N), so without a terminal the command exits 1 at once:

   ```text
   cloudfield: claude signs in with claude auth login, which needs typed input, so it needs a terminal. The human runs this in their own terminal:
     cloudfield agent login claude
   Use a Claude subscription, --console for Anthropic Console, or ANTHROPIC_API_KEY.
   For one workspace use cloudfield workspace env set --secret <NAME>. Anyone who can launch or message a session there can read it.
   ```

   The dashboard's **Agents** > **Sign in** needs no terminal of your own.

3. Check the agent:

   ```sh
   cloudfield agent list
   ```

   ```text
   AGENT        SOURCE   INSTALLED  ENHANCED       LOGIN
   claude       shipped  yes        not installed  not found
   codex        shipped  yes        installed      found
   myagent      member   yes        none           -
   ```

   `LOGIN` only looks for the login in your home; `-` means the agent
   declares none, and `signed out` that the server knows the login cannot
   sign the agent in ([When a login is signed out](#when-a-login-is-signed-out)). `--json` prints the agents as `agent.list` returns them
   ([local-gateway.md](local-gateway.md)). The **Agents** page shows the same
   checks as **Installed** and **Login found**. The agent itself verifies the
   login when it starts. To check a Claude Code or Codex subscription, run

   ```sh
   cloudfield account usage
   ```

   ```text
   PROVIDER  STATUS           DETAIL
   claude    ok               5 hours: 12% used, 7 days: 40% used
   codex     unauthenticated  Codex OAuth credential not found
   ```

   The statuses are those in [Subscription quota](#subscription-quota).
   `--json` prints the `account.usage` result.

The login and executable live in your home, so every container you launch sees
them. If sign-in fails, return to step 2 and retry.

Installing `codex`, `pi`, `opencode`, `copilot` or `gemini` needs `npm`. If `npm` is not on
the environment's `PATH`, the install fails with, for example,
`npm is not in this environment's PATH, and codex installs through npm`. The
dashboard's **Set up** and `cloudfield agent add` without a terminal run the
install under `mktemp` and `timeout`, so the image must provide both. Without
them it fails with `timeout: not found` and exit status 127.

### Use an API key

**Developer nightly.** For [Codex](#codex), save the key for all session
modes with `cloudfield agent login codex --with-api-key`. On v0.10.0 use
[device sign-in](#codex).

For an agent that reads a key from the environment, a workspace secret
supplies it to sessions in one workspace. For example, for Claude Code run

```sh
cfd workspace env set --secret ANTHROPIC_API_KEY
```

The value is read from stdin; on a terminal the command prompts with input
hidden. Each agent's key is under
[Per-agent setup](#per-agent-setup). Pick another workspace with `--workspace
<name-or-id>`. Never pass a key as `NAME=value`: that puts it on the command
line and stores a plain variable that `cfd workspace env list` shows.

> [!WARNING]
> On a team server, anyone who can launch a session in the workspace or message one
> can read the key ([environments.md](environments.md#secrets)).

### When a login is signed out

A login stops working when its token is revoked or expires without a refresh
token, when the vendor rejects it, or when the login file is overwritten. The
server learns of it in two ways, for the account a session runs on:

- **The login file.** For Claude Code (`~/.claude/.credentials.json`) and
  Codex (`~/.codex/auth.json`) the server reads the file: an OAuth login with
  no access token is signed out, and so is a Claude Code login whose token
  expired with no refresh token. An expired token with a refresh token is
  not: the agent renews it. Codex's file records no expiry. A file with an
  API key, or with no OAuth login at all, is not judged. On your own
  account a Claude Code sign-in through the Anthropic Console
  ([Claude Code](#claude-code)) signs the agent in whatever the file holds,
  so the file is not judged then either.
- **A refusal.** An agent that answers a turn, or the opening of its
  conversation, with `Authentication required` is remembered for that
  account and agent, for any agent that runs over ACP (Enhanced, and
  Background where it uses the Enhanced adapter). Only the agent's own
  message is kept. It is forgotten when the login file or a Claude Code
  Console sign-in changes, which a token refresh also does, or a turn on the
  account ends normally, unless a workspace variable signed that turn
  in. A server restart forgets it too. If a teammate's session loses the
  Claude subscription it borrowed, its refusal stays with that session:
  it cannot use or check your own Anthropic Console sign-in.

The other agents' files are only checked for presence, and a Standard session
reports no refusal, so there a signed-out agent only shows in its own terminal
output.

While the server knows a login is signed out:

| Where | What you see |
| --- | --- |
| Dashboard, for your own account | **\<Agent\> is signed out** (the login file) or **\<Agent\>'s sign-in was refused** (a refusal) with the problem and **Sign in again**, which opens the sign-in dialog in place, on every page but Agents and the refused session, which show it themselves |
| **Agents** page | **Signed out** or **Sign-in refused** with the problem, and **Sign in again** (**Log in** where the gateway serves no terminal socket) |
| **Settings → Agents** | **Signed out** or **Sign-in refused** with the problem. On a developer nightly, choose **Sign in again** on the row where supported. Otherwise follow **Sign-in options** or the CLI instructions. **Open Agents** takes you to the full list. |
| **New session** page | **Signed out** or **Sign-in refused** on the account or agent, in the notes line under the options with **Sign in**; open the notes for the problem |
| `cloudfield agent list` | `signed out` under `LOGIN`, then `claude is signed out: <problem>` and `sign in again: ...` |
| `cfd status` | `agent: claude: installed, signed out: <problem>` and `next:` naming `cfd agent login claude` |
| `cloudfield agent list --json`, `agent.list` | `login_problem`, and `login_blocks_launch` |
| Connector `aether_launch_options`, `aether_list_workspaces` | `signed_in: false` and `signed_out` with the problem, the way to sign in, and whether a launch is refused until then |
| A refused turn or open | The session's reason ends with whose login it is and where to sign in ([enhanced-sessions.md](enhanced-sessions.md)) |

The problem is the server's own finding, verbatim:
`~/.claude/.credentials.json: Claude OAuth access token is missing or invalid`,
or `the agent refused: Authentication required`.

A new launch, including a sub-session, is refused before anything is created
when the login file is signed out:

```text
Ada's Claude Code login is signed out: ~/.claude/.credentials.json: Claude OAuth access token is missing or invalid. Sign in, then launch again: dashboard Agents page, or cloudfield agent login claude
```

A refusal only warns: the refusing agent can hold a stale copy of a sound
login, which a restart or a new session cures. Relaunching or resuming an
existing session is not checked. A workspace variable that signs the agent in
(`ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`, `CLAUDE_CODE_OAUTH_TOKEN`,
`CLAUDE_CODE_USE_BEDROCK` or `CLAUDE_CODE_USE_VERTEX` for Claude Code;
`CODEX_API_KEY` for a Background Codex session) lets the launch through.
The [Codex adapter](#codex) may still need a saved login. A
usage fallback skips an account whose login file is signed out. A sign-in
the server cannot see, such as an `apiKeyHelper` or `env` in
`~/.claude/settings.json`, does not lift the refusal: remove the dead OAuth
login with the agent's own sign-out, or sign in again.

The account's owner signs in again on the **Agents** page (**Sign in again**) or with
`cloudfield agent login <name>`. Nothing needs dismissing: every surface reads the
login again and clears by itself.

### Enhanced adapters

Some agents serve ACP from their own CLI (`omp acp`, `opencode acp`,
`copilot --acp`, `gemini --acp`, `agent --force acp`). Installing the agent
installs that. Claude Code, Codex and pi need a separate npm adapter package:
`claude-agent-acp`, `codex-acp` and `pi-acp`. `cloudfield agent add <name>
--enhanced` installs the agent and its adapter, pinned to the version Cloudfield
tests against. The dashboard's **Set up** does the same when you pick Enhanced.

`claude-agent-acp` and `codex-acp` each install their own copy of the agent's
CLI, which moves only with the adapter's pin. An Enhanced Claude Code or Codex
session runs the `claude` or `codex` on the session's `PATH` instead, the one
Standard sessions run, by setting `CLAUDE_CODE_EXECUTABLE` or `CODEX_PATH` to
it. A CLI in `~/.local/bin` is the one Cloudfield
[updates before launch](#updates-before-launch), so a new model reaches
Enhanced sessions with the next CLI update, without a Cloudfield release. The
adapter runs its own copy instead when the CLI is not on `PATH` or is older
than the adapter's copy. For a CLI in your `~/.local/bin`, the first directory
on the session's `PATH`, the server reads the version from where the installer
put it, without starting the CLI: the file name under
`~/.local/share/claude/versions/` for Claude Code's native installer, or the
`version` in the npm package's `package.json`. The session uses that answer
only when its own `~/.local/bin` holds a CLI it can run. When it does not, or
the server could read no version, as for a CLI installed in the image or the
account owner's that a session on a shared account borrows, the session runs
`--version` of the CLI it finds on `PATH` before the adapter starts, one more
start of the CLI, and a CLI that prints no version Cloudfield can read within
10 seconds counts as older. Update a CLI in your home in
`cloudfield terminal`, with `claude update` or the `npm install` line under
[Codex](#codex), and one installed in the image by rebuilding the image. A
`CLAUDE_CODE_EXECUTABLE` or `CODEX_PATH` set as a workspace variable wins, so
a session can go back to the adapter's own Codex with `CODEX_PATH` set to
`<home>/.local/lib/node_modules/@agentclientprotocol/codex-acp/node_modules/.bin/codex`,
where `<home>` is what `echo "$HOME"` prints in `cloudfield terminal`: `/root`, or
`/home/aether` in an image whose user is not root.

### Per-agent setup

Run each login from the dashboard's **Agents** page, or in your environment's
shell, which `cloudfield terminal` opens from your computer. API keys set in the server's environment
(`/etc/aether/aether-server.env` with the shipped systemd unit) replace the
login. To send an agent through a model gateway such as LiteLLM or OpenRouter,
also set the base-URL variable its section names. A variable Cloudfield does not
pass through, such as Claude Code's `ANTHROPIC_AUTH_TOKEN`, goes in a
[workspace secret](environments.md#secrets).

#### Claude Code

Run `claude auth login` for a Claude subscription, `claude auth login
--console` for an Anthropic Console account, or start `claude` and use
`/login`. Each prints a URL to open in your own browser and takes a code back.
If Claude Code asks how to sign in to the Console, **Sign in with your
Console account** saves an Anthropic profile and creates no API key, and
**Create an API key** saves a Console API key; Claude Code's documentation
describes the question at `/login` and lists settings, such as
`forceLoginOrgUUID`, under which the first answer is not offered
([Claude Code authentication](https://code.claude.com/docs/en/authentication#sign-in-without-an-api-key)).
The table below says where each is kept by what was saved.

**Developer nightly.** The dashboard's
sign-in dialog asks **Claude subscription** or **Anthropic Console** and runs
the matching command; the CLI runs the second with `cloudfield agent login
claude --console` ([agents.md](agents.md#claude-subscription-or-anthropic-console)).
`/status` shows which credential is active. Where the login lands depends on
the account:

| Sign-in | Command | Where Claude Code keeps it | Usage windows | Shared with an [account share](teams.md#agent-accounts) |
| --- | --- | --- | --- | --- |
| Claude subscription (claude.ai) | `claude auth login` | `~/.claude/.credentials.json` | Yes | Yes |
| Anthropic Console, creating an API key | `claude auth login --console`, then **Create an API key** | `primaryApiKey` in `~/.claude.json`, or in the legacy `~/.claude/.config.json` where that exists | No: the API bills it | No |
| Anthropic Console, without an API key | `claude auth login --console`, then **Sign in with your Console account** | An Anthropic profile: `~/.config/anthropic/credentials/<profile>.json`, for the profile `~/.config/anthropic/active_config` names, or `default` | No: the API bills it | Only as an [added login](agents.md#several-logins) |

A home can hold more than one of these. Cloudfield labels it by the first it
finds of a subscription, a Console API key, and an Anthropic profile, and
reads no variable or token to decide. Anthropic's published order
([authentication precedence](https://code.claude.com/docs/en/authentication#authentication-precedence))
agrees with that label only under conditions Cloudfield does not check:
"If `/login` saved an API key and `CI` isn't set, Claude Code uses that key
instead of" a profile; and the active profile, when its auth mode is
`user_oauth`, ranks "below a claude.ai login that still works", while a
profile named in `ANTHROPIC_PROFILE` ranks above it. Which of a subscription
and a saved Console API key Claude Code uses is not documented. So the label
may not name the account Claude Code bills: for a home holding a subscription
and a saved key; for a subscription that no longer works beside a Console
profile; with `ANTHROPIC_PROFILE` set; and with `CI` set.

All three sign in your own Standard, Enhanced and Background sessions, which
mount your whole home, and count as **Login found**. An
Isolated session works on a copy of your home that it
discards: a profile token Claude Code renews there is not written back, so
sign in again if the Console sign-in stops working after one. A session on an account
shared with you carries the owner's `~/.claude/.credentials.json` alone, so a
Console sign-in in the owner's home never leaves the owner's sessions: sharing
needs a subscription login, or a Console sign-in the owner added as a login
(below). A Console sign-in the server cannot read is not counted:
a symlink on its path, a file with another hard link or that is not JSON, a
configuration file over 64 MiB, or a profile file over 1 MiB. A profile whose
token has expired and holds no refresh token is not counted either. A launch
refused over a signed-out login file then names the file that could not be
read; a profile directory behind a symlink, such as a symlinked `~/.config`,
is skipped without a message. The server reads nothing through a `~/.claude`
that is a symlink leaving your home. Cloudfield reads the profile directory at
`~/.config/anthropic`; a workspace variable `ANTHROPIC_CONFIG_DIR` or
`ANTHROPIC_PROFILE` that points Claude Code elsewhere is not followed.

**Agents** > **Add login**, or `cfd agent login claude --as <name>
[--console]`, adds a login beside this one
([agents.md](agents.md#several-logins)); it refuses the API key row above. A session on an added login mounts,
from the login's directory on the server, its `credentials.json` over
`~/.claude/.credentials.json` and its `anthropic/` at `~/.config/anthropic`;
the one the login does not use is read-only. `ANTHROPIC_CONFIG_DIR` points at
`~/.config/anthropic` and `ANTHROPIC_PROFILE` is empty. Like a session on a
shared account ([security.md](security.md#account-sharing)) it gets its own
copy of your `~/.claude.json` without the account keys at
`CLAUDE_CONFIG_DIR`, with the legacy `~/.claude/.config.json` masked. The
login's files and the copy are Docker volume subpath mounts, whose inodes
Cloudfield checks once, when the container starts, so a dropped one fails the
launch; the mask over the legacy file is a plain bind and is not checked. This
needs Docker Engine 26.0 or newer, as sharing does.
`TestIntegrationRealClaudeCodeUsesTheAddedLogin` in `internal/scheduler` (tag
`integration`; it needs `claude` on `PATH` and unprivileged user and mount
namespaces) lays out a session's mounts for each kind of added login over
each kind of default login, runs Claude Code against a stand-in for
Anthropic's API, and fails unless every request to the stand-in carries the
added login's credential. It does not reach Anthropic.

Before a session runs on an added login, its files must still hold a sign-in
of the kind it was added with. A session's reason, or the launch's refusal,
then says:

| Message | What to do |
| --- | --- |
| `scheduler: login lgn-…: it no longer holds the <kind> sign-in it was added with; its owner uses Sign in again on the Agents page, or removes it and adds it again` at launch, or `scheduler: login lgn-… no longer holds …` when the container is built | The login's owner uses **Sign in again**, which keeps the login ([agents.md](agents.md#sign-a-login-in-again)), or runs `cfd agent logins remove <name>`, then `cfd agent login claude --as <name>`, adding `--console` for an Anthropic Console login. |
| `scheduler: login is signed out: login <name>: <problem>; its owner uses Sign in again on the Agents page, or removes it and adds it again, with cloudfield agent logins remove <name>, then cloudfield agent login claude --as <name>` | The same; the message ends with `--console` for an Anthropic Console login. When `<problem>` is `it holds no sign-in right now; a session on it may be refreshing it, so launch again; ...`, launch again first. |
| `scheduler: login lgn-… has no directory on this server; it was removed` | The login's directory is missing or is not a directory the server can read. If `cfd agent logins` no longer lists the login, it was removed: start a new session. Otherwise the server's operator checks `<data-dir>/logins/`. |

Removing a login is refused while a session, or an ended session whose end
has not removed its sandbox yet, still holds it; [agents.md](agents.md#manage-logins) says how to
free them.

For an API key, set `ANTHROPIC_API_KEY` in the server's environment, and
`ANTHROPIC_BASE_URL` for a gateway. A `CLAUDE_CODE_OAUTH_TOKEN` from
`claude setup-token` is not passed through, so use the terminal for
subscription logins.

Claude Code refuses `--dangerously-skip-permissions` as root, so every `claude`
session gets `IS_SANDBOX=1`.

Cloudfield updates Claude Code itself, with `claude update`
([Updates before launch](#updates-before-launch)), so every `claude` session
gets `DISABLE_AUTOUPDATER=1`: no Claude Code a session starts downloads an
update of its own into the home all your sessions share. The variable also
stops Claude Code's automatic plugin updates in sessions; `claude` in
`cloudfield terminal` still makes them.

Claude Code deletes conversations older than its `cleanupPeriodDays`, 30
days by default, including ones a session may still resume. Every session's
container or VM, `cloudfield terminal`, a sign-in and the update container get one
file, `/etc/claude-code/managed-settings.d/cloudfield.json`, that sets
`cleanupPeriodDays` to 3650; the server keeps it in
`<data dir>/scheduler/claude-code`. Docker mounts it read-only. A session VM
writes it as root at every cold boot: a mount there would not fit the
kernel command line of a session with 17 repositories. Claude Code merges
`managed-settings.json` first, then each `managed-settings.d/*.json` in
alphabetical order, the later file winning for a single value. So an
image's own `managed-settings.json` and drop-in files keep everything they
set except `cleanupPeriodDays`, which only a drop-in file sorted after
`cloudfield.json` overrides. A managed setting wins over the same key in
`~/.claude/settings.json` and in a repository's `.claude/settings.json`.
Two cases keep the 30 days, or the period the member or image set: a
container or VM made before the server set this, until it is made again,
and a login whose organization delivers server-managed settings, which
Claude Code applies in place of every file in `/etc/claude-code` unless
they set `managedSourcesBehavior` to `merge`.
[privacy.md](privacy.md#agents-conversation-files) says when Cloudfield
deletes a conversation's files.

Claude Code reruns a model call that ends without text, adding the hidden
prompt `[Your previous response had no visible output...]`. A turn whose
agent writes nothing after its report would be rerun, so every `claude` session gets
`CLAUDE_CODE_TERMINAL_MCP_TOOLS=mcp__aether__aether_report`, which exempts a
turn in which `aether_report` succeeded since the last user message. A report
through `cloudfield-internal report` runs as the shell tool and still gets the
extra call, so the role card names `aether_report` first. Only Enhanced
sessions have the `aether_report` tool, and a running session picks the
variable up when its container is next launched.

Claude Code offers its to-do tools (`TaskCreate`, `TaskUpdate`, `TaskList`,
`TaskGet`) only with `CLAUDE_CODE_ENABLE_TODO_TOOLS=1`, and then shows the
model only their names until it looks them up, so every `claude` session
gets that variable and
`CLAUDE_CODE_UPFRONT_TOOLS=TaskCreate,TaskUpdate,TaskList,TaskGet`, which
loads them from the start. Claude Code 2.1.287 ignores the second
one. Claude's ACP adapter sends the list as a plan, which the dashboard
shows in an Enhanced session's chat.

#### Codex

For ChatGPT device sign-in, run `cloudfield agent login codex` on your
computer. It starts `codex login --device-auth` in your environment.
Open the URL and enter the one-time code.
Enable device codes in your ChatGPT security settings or
your ChatGPT workspace permissions ([OpenAI](https://learn.chatgpt.com/docs/auth)).

**Developer nightly.** API key sign-in and named Codex logins require a
newer release than v0.10.0. For API billing, run
`cloudfield agent login codex --with-api-key` instead. It prompts with
input hidden or reads one key from stdin (up to
4096 printable ASCII bytes without spaces, with an optional final newline).
Never pass the key as an argument. Cloudfield runs
[`codex login --with-api-key`](https://developers.openai.com/codex/cli/reference/)
with a pipe in your environment. It checks that Codex saved the supplied
key. Only a successful request using that key proves that OpenAI accepts it.
`cloudfield account usage` reports `unsupported` for API keys.

Both save the default login in `~/.codex/auth.json` for Standard, Enhanced
and Background sessions across workspaces. Completing device sign-in replaces
the current login. To replace a saved login with a key, add `--replace`.
Before saving a key, end Codex sessions using your login or your home.
This includes sessions you launched on a teammate's account, even for
your first save.

Cloudfield refuses to save a default API key while your account is shared.
`cfd account list` shows who has access. Sharing later can let teammates
read the key and charge usage to it. Saving a key changes no shares.

In Background `codex exec`, `CODEX_API_KEY` overrides the default login.
The environment key pays for the request. To verify the saved key, use
it in a session without that override. A [Background session](enhanced-sessions.md#background-sessions)
can use the installed adapter and app-server, which may ignore `CODEX_API_KEY`.
`OPENAI_API_KEY` does not sign Codex in.

Codex reads no base-URL variable; for a gateway,
set `openai_base_url` in `~/.codex/config.toml`.

To keep a second login, add `--as <name>` to either sign-in command and
[select the login at launch](agents.md#named-codex-logins). Cloudfield
sets `CODEX_HOME` before starting Standard's app-server, Enhanced's
adapter or either Background path. The selected directory covers
`~/.codex` and has its own settings and conversation history.

Named logins require Docker Engine API 1.45 or later, `mv` and `flock`
in the image, and a writable directory supporting atomic rename and locks
shared with the server. Cloudfield refuses conflicting settings such as
`CODEX_API_KEY`, `OPENAI_API_KEY`, a custom provider, project or system
Codex configuration or a credential store other than `file`. Use a
workspace without overrides or start a separate session on the default
login if you need those settings.

A Standard Codex session starts `codex app-server` in the session's sandbox and
attaches the Codex terminal to it with `codex --remote`. Cloudfield follows the
same session through that app-server: Codex reports the start and end of each
turn, and mail and your messages from the dashboard or `cfd message` arrive
as a new turn when Codex is idle, or as a steer added to the running turn. They
show in the terminal as prompts, under Cloudfield's attribution banner.
Nothing is typed into the terminal: a message Cloudfield cannot hand to one
main conversation through the app-server is refused
([Messages and notes](terminal.md#messages-and-notes)). Press
Esc in the terminal to stop a turn, or run `cfd interrupt <session-id>`,
which stops it through the app-server. Cloudfield loads no hooks into Standard
Codex, so remove any copy of its hooks from `~/.codex/hooks.json`: it would
announce mail twice.

Standard sessions need Codex 0.131.0 or newer. With an older one, the session's terminal
prints:

```text
codex-cli 0.130.0 is too old: Cloudfield attaches Codex's terminal to its app-server, which needs Codex 0.131.0 or newer.
Update it here, then start a new session:
  npm install -g --force --prefix "$HOME/.local" @openai/codex@latest
```

If the app-server exits before it listens, the terminal prints
`codex app-server exited before listening on /tmp/aether-codex/app-server.sock:`
with its exit status and the end of its log, `/tmp/aether-codex/app-server.log`.
If Cloudfield cannot reach the app-server, the session shows **Needs you** with a reason
starting `codex app-server unavailable:` and the real error.

The app-server ends with the Codex terminal. **Resume** on the session's page
starts Codex again on the same conversation, with its app-server, status
reports and message delivery
([When the agent exits](terminal.md#when-the-agent-exits)). `codex resume
<session>` typed in the login shell that follows continues it without them.
The `codex --remote ... resume` command Codex prints on exit no longer works.

#### pi

Start `pi` and use `/login` to pick a provider. The login lands in
`~/.pi/agent/auth.json`. `ANTHROPIC_API_KEY` or `OPENAI_API_KEY` in the server's
environment is the API-key alternative. pi reads no base-URL variable; for a
gateway, set the provider's `baseUrl` in `~/.pi/agent/models.json`.

#### oh-my-pi (omp)

oh-my-pi is a fork of pi with its own executable and home. The install command
is `curl -fsSL https://omp.sh/install | sh`, which puts `omp` in
`~/.local/bin`. Start `omp` and use `/login` to pick a provider. The login lands in
the agent database under `~/.omp/agent/`. `ANTHROPIC_API_KEY` or
`OPENAI_API_KEY` in the server's environment is the API-key alternative, and
`ANTHROPIC_BASE_URL` sends Anthropic requests to a gateway.

`omp` is a shipped name, and a shipped name always wins over a definition you
stored with `cloudfield agent add omp`. To launch your own build, register it under
a name Cloudfield does not ship.

#### OpenCode

Run `opencode auth login` and pick your provider. The login lands in
`~/.local/share/opencode/auth.json`. `ANTHROPIC_API_KEY` or `OPENAI_API_KEY` in
the server's environment is the API-key alternative, with `ANTHROPIC_BASE_URL`
or `OPENAI_BASE_URL` for a gateway. OpenCode settings and plugins live in
`~/.config/opencode`, the root `cfd config` and **Files** use. That root does
not follow `XDG_CONFIG_HOME`, `OPENCODE_CONFIG_DIR` or `OPENCODE_CONFIG`.

Cloudfield never updates OpenCode, because an upgrade can cross a major version
that Cloudfield's launch wrapper refuses. Update it yourself in `cfd
terminal`.

OpenCode 2's terminal starts a new session on the configured model only once
that model is in its loaded list. Until then it takes the first model it
lists, which can be another provider's, such as one of OpenCode's free models
([#2120](https://github.com/3xDevOps/cloudfield/issues/2120)). So before a
Standard OpenCode 2 session starts, its launch reads the model OpenCode will
use, from the layers OpenCode 2.4.5 reads in the order it applies them:

1. `opencode.json` and `opencode.jsonc` in `$OPENCODE_CONFIG_DIR`, or else in
   `$XDG_CONFIG_HOME/opencode`, or else in `~/.config/opencode`;
2. the file `$OPENCODE_CONFIG` names;
3. every `opencode.json(c)` from `/` down to the session's directory, then every
   `.opencode/opencode.json(c)` likewise, unless
   `OPENCODE_DISABLE_PROJECT_CONFIG` is set;
4. `OPENCODE_CONFIG_CONTENT`, which carries a model chosen in Cloudfield;
5. `/etc/opencode/opencode.json(c)`.

The last top-level `model` wins, written as `provider/model` or as
`{"providerID": …, "model": …}`. The launch sets `enabled_providers` to that
model's provider in `OPENCODE_CONFIG_CONTENT` and drops `--model`, which
OpenCode 2's terminal refuses. OpenCode decides which providers a session may
use from the earliest-loaded setting that matches. `OPENCODE_CONFIG_CONTENT`
loads after every file except `/etc/opencode`, so a setting in any of those
files would outrank the pin. The launch is therefore refused, naming the file
and the setting, when any layer's `enabled_providers`, `policies` or
`experimental.policies` allows a provider other than the model's, or when the
setting that decides the model's provider denies it. Settings that only deny
other providers are kept.

With that, a session uses only the model's provider, as far as OpenCode's
config files decide it. Policies OpenCode Console sends for an organization
are not read. The model within the provider is not pinned: OpenCode 2 has no
setting for it, so a turn can still run on another model of the same
provider, which may cost more or behave differently.

A new Standard OpenCode 2 session that no layer names a model for is refused
with
``OpenCode has no default model: set `model` in `~/.config/opencode/opencode.json` or choose one in Cloudfield``.
That includes one that relies on a model picked earlier with `/models`, which
OpenCode keeps as a recent model, not in its config. A config file that does
not parse, or a `model` that is not `provider/model` or uses a `{env:…}` or
`{file:…}` substitution, refuses the launch with the file and the reason. A
session that resumes a conversation (a sleep wake, a mode switch, or
`--session`) is not refused: the conversation carries its model. It still gets
the provider pin when a layer names a model. OpenCode 1 sessions get neither
the pin nor the refusal.

#### GitHub Copilot CLI

Log in with `copilot login --device-code`, open the printed URL in your own
browser and enter the code. A container has no system keychain, so Copilot asks
`Store token in plaintext config file? (y/N)`. Answer `y`; the token lands in
`~/.copilot/config.json`. Copilot also writes that file on its first start,
before any login, so **Login found** only means Copilot has started once.

`COPILOT_GITHUB_TOKEN` in the server's environment is the API-key alternative
and takes precedence over a stored login. It must be a fine-grained personal
access token with the "Copilot Requests" permission. Classic `ghp_` tokens do
not work. For an OpenAI-compatible gateway, set `COPILOT_PROVIDER_BASE_URL` and
`COPILOT_PROVIDER_API_KEY` instead; Copilot then needs no GitHub login.

Sessions set `COPILOT_ALLOW_ALL=true`, which trusts the working directory, so
Copilot loads that directory's skills, plugins, MCP servers and hooks. Enhanced
sessions start `copilot --acp --allow-all`, and a session cannot take those permissions
back.

#### Gemini CLI

Gemini CLI serves only paid Gemini API keys and Gemini Code Assist Standard or
Enterprise. Google moved Google AI Pro, Ultra and free personal accounts to
Antigravity CLI
([announcement](https://developers.googleblog.com/an-important-update-transitioning-gemini-cli-to-antigravity-cli/)).

With an API key, put `GEMINI_API_KEY=<key>` in `~/.gemini/.env`, or set it in the
server's environment. For a gateway, set `GOOGLE_GEMINI_BASE_URL` the same way
and put `{"security":{"auth":{"selectedType":"gemini-api-key"}}}` in
`~/.gemini/settings.json`; without it a Background session fails with
`Invalid auth method selected.` Gemini reads only the first `.env` it finds
walking up from the session's directory, so a `.env` in the checkout wins over
`~/.gemini/.env`.

With Code Assist, run `NO_BROWSER=true gemini`, choose Sign in with Google, open
the printed URL and paste the code back. Also put `GOOGLE_CLOUD_PROJECT=<project>`
in `~/.gemini/.env`. The login lands in `~/.gemini/oauth_creds.json`.

Sessions set `GEMINI_CLI_TRUST_WORKSPACE=true`. Without it, Gemini in a folder it
does not trust silently drops `--approval-mode=yolo` to `default` and ignores
`~/.gemini/.env`. An Enhanced session starts in session mode `yolo`; you can change
the mode in the session.

#### Cursor CLI

Cursor's CLI runs as `agent`. Pick `cursor` at launch.

Log in with `NO_OPEN_BROWSER=1 agent login` and open the printed URL. The login
lands in `~/.config/cursor/auth.json`. `CURSOR_API_KEY` in the server's
environment is the API-key alternative.

Cloudfield passes `--force`, which approves everything. In an Enhanced session, a Cursor
team whose admin enables auto-run controls without "Run Everything" overrides
`--force`, and the agent asks again.

#### Antigravity CLI

Antigravity CLI replaces Gemini CLI for personal Google accounts. Its executable
is `agy`; pick `antigravity` at launch. The install command is
`curl -fsSL https://antigravity.google/cli/install.sh | bash`.

`agy` has no login subcommand. Run `agy`, choose Google OAuth or a Google Cloud
project, open the printed URL and paste the code back. The login lands in
`~/.gemini/antigravity-cli/antigravity-oauth-token`. For an API key, set
`GEMINI_API_KEY` (and `GOOGLE_GEMINI_BASE_URL` for a gateway) and put
`"modelProvider":"gemini"` in `~/.gemini/antigravity-cli/settings.json`. For
Google Cloud application default credentials, set `AGY_ADC_AUTH=true`.

Antigravity has no Enhanced mode, and an Enhanced launch is refused. `agy` has no
ACP command, and Google's separate `antigravity-acp` package cannot finish its
Google sign-in inside a session sandbox.

### Install hooks by hand

Claude Code, Copilot, pi, oh-my-pi and OpenCode load Cloudfield's inbox hooks
for you on a Standard session, with or without a task. Codex needs none: its
app-server hands it mail. Gemini CLI and Cursor CLI do not load hooks.
Without hooks, mail reaches those agents when they run
`cloudfield-internal inbox`, or by the [typed wake](#typed-wake) while a
Standard session is idle.

To install hooks for Gemini or Cursor, run these inside a session and merge the
output into the agent's settings, keeping any hooks you already have:

```sh
cloudfield-internal hook file gemini.json    # merge into ~/.gemini/settings.json
cloudfield-internal hook file cursor.json    # merge into ~/.cursor/hooks.json
```

Restart the agent afterwards. In Gemini, `/hooks list` shows the hook, named
`aether-inbox`. Do not install a copy for an agent whose session already loads
hooks. `cloudfield-internal skill` prints `Inbox hooks (<agent>): loaded by this
session's launch; do not install a manual copy.` when the launch loaded them.

### Remove an agent

```sh
cfd agent remove <name>
```

For a shipped agent this deletes its links in `~/.local/bin`, so the launcher
stops offering it. For an agent you defined, it deletes the definition and
leaves the executable alone. The dashboard has **More → Remove…** on the agent's
row.

Removal leaves the package files, the login, the agent's settings and your sessions'
history. Sessions already going keep going. A mode switch, resume, reattach or usage
fallback that needs the removed agent fails until you set it up again, as do
templates that name it. Removal only touches your own home. It
is refused while an install or an update runs in the home. A launch of a removed
agent you defined answers `unknown harness "x"; register it with: cloudfield agent add x`.

### Updates before launch

When a session launches, the server updates the shipped agent in your
`~/.local/bin`, using the agent's own update command or `npm`. It checks on the
first launch per agent since the server started, and then at most every 6 hours
(15 minutes after a failed update). A launch never waits for the update: the
agent starts on the installed version and the update finishes in the
background. A new version shows on the timeline of the session that started it:

```text
updated <agent> from <old> to <new> for the next launch
```

In session VMs the server then builds the new version's program disk, so
the next launch loads it from that disk.

A failed update never stops a launch. The timeline shows the real cause:

```text
could not update claude from 2.1.288 (Claude Code): the updater exited 1: <updater output>
```

Updates skip OpenCode, agents you defined, shipped names an administrator
overrides, agents installed in the image, and an account owner's installation
that a recipient's session borrows. A `codex`, `pi`, `copilot` or `gemini` in
`~/.local/bin` that `npm` did not install is not updated and reports, for
example, `codex in ~/.local/bin was not installed with npm, so Cloudfield cannot
update it`.

To have Cloudfield update it, install the agent again, with **Set up** or
`cloudfield agent add <name>`. This replaces the file or link in `~/.local/bin`
with the `npm` one. Your sign-in and settings stay. On v0.10.0, delete that
file or link in `cloudfield terminal` first, or the install fails with
`npm error EEXIST: file already exists`.

Cloudfield does not roll an update back. To turn updates off for the whole
server, run `sudo cfd-server config set agent-update false` (`cloudfield-server`
where `cfd-server` is not found), then restart it.

## Usage limits

### Subscription quota

The dashboard shows how much of a subscription is used for Claude Code and
Codex. The server reads the native login in your home and asks the vendor's
usage endpoint. Credentials and the vendor's responses never reach the browser
or a session. Only native subscription logins count: API keys, a Claude Code
sign-in through the Anthropic Console (`unsupported`, with where the sign-in
is), pi, oh-my-pi,
OpenCode, Copilot, Gemini, Cursor and Antigravity have no quota display. A row
can read `unauthenticated`, `unsupported`, `unavailable`, `stale` or `error`.
Missing data is never shown as zero. Re-authenticating is up to you, in your
environment. Cloudfield does not refresh OAuth files.

Usage labels show the vendor's window duration, such as **5 hours** or
**7 days**, and the model when the window is model-specific. If Codex omits
the duration, its windows are labeled **Primary** and **Secondary**.

Results stay cached for 60 seconds. The vendor endpoints are not public APIs and
can change without notice.

### Usage-limit signals

Cloudfield moves a session to another account mid-session on its own only when its
agent reports that the account's subscription usage limit stopped it
([usage fallback](teams.md#usage-fallback); [shared accounts](teams.md#agent-accounts)).
The table covers these automatic moves. The owner of a Claude Code or Codex session can
also move it with [Switch subscription](teams.md#switch-subscriptions-mid-session).
An account counts as exhausted when a window the session draws on is at 95% used or
more. Claude Code counts the five-hour and seven-day windows and any
[limit on the requested model](agents.md#when-a-plan-limits-one-model).
Codex counts the primary and secondary windows. A Claude Code login with a lower [usage
limit](agents.md#use-only-part-of-a-plan) counts as exhausted from that percent
on when Cloudfield chooses where a session starts or moves. One set to [spend usage
credits](agents.md#spend-usage-credits-at-the-plan-limit), with no lower limit, counts as exhausted
for up to 30 minutes after its owner's session reported a limit on it.
[New usage or a credit top-up](agents.md#when-a-plan-limits-one-model) can clear the refusal sooner. A quota row that is not `ok` means unknown usage,
not exhausted.

| Agent | Moves to another account | Does not |
| --- | --- | --- |
| `claude` | Enhanced and Background sessions; Standard sessions while lifecycle reporting is on | Transient 429s ("Server is temporarily limiting requests (not your usage limit)") |
| `codex` | Enhanced sessions, and Background sessions over ACP | Background `codex exec`, and Standard sessions: Cloudfield reads neither |
| `opencode` | Nothing qualifies: Cloudfield cannot read OpenCode usage, so the session stops with the no-fallback reason | Everything else |
| `pi`, `omp`, `copilot`, `gemini`, `cursor`, `antigravity` | Never | All usage-limit errors |

If a vendor changes its signal, the session fails or ends its turn with the vendor's
error instead of moving.

Between the logins of one account ([agents.md](agents.md#when-a-login-runs-out))
only a spent balance moves a session: a message that starts `You've hit your`,
`You've reached your`, `You're out of usage credits`, `You're out of extra
usage` or `Your org is out of usage`. The others in Claude Code's list, such as
`Your seat type doesn't include usage` or `Your usage allocation has been
disabled by your admin`, restrict the whole account: the session skips its
other logins and moves to another account or stops. The list is the Claude
Agent SDK's `USAGE_LIMIT_ERROR_PREFIXES`, copied into
`internal/agentstatus/agentstatus.go`. No test here shows whether a Console
account out of credit ends a turn with one of them.

## Launching

### Modes and what the session container does

`cfd session` takes `--mode enhanced`, `standard` or `background`. Without
`--mode`, the server starts Enhanced where the agent's Enhanced mode is
installed on the launch's account, and Standard otherwise.

- Standard runs the agent's terminal UI in a persistent PTY. `cfd attach
  <session>` puts you in it. After the agent exits, its terminal runs a login
  shell and the session reads **Agent not running** until **Resume** or
  **Start a new conversation** starts the agent again
  ([When the agent exits](terminal.md#when-the-agent-exits)). The session
  stays open until you Close, Kill or Delete it.
- Enhanced runs the agent over ACP next to a login shell. Close and reopen work
  like Standard.
- Background runs the agent once. On exit Cloudfield commits and publishes
  the branch, records `completed` or `failed`, and destroys the container.
  **Resume** reopens it as a Standard session
  ([Resuming an ended session](failure-handling.md#resuming-an-ended-session)).
  `codex`, `omp`, `opencode`, `copilot`, `gemini` and
  `cursor` run the task over ACP when their server is installed
  ([Background sessions](enhanced-sessions.md#background-sessions)). Claude Code keeps
  `claude -p`.

New sessions in every mode use the agent's native permission bypass where
available. Ask and Always allow keep the same native flags, environment and
adapter modes. In Enhanced mode, Cloudfield also answers eligible ACP tool
requests with `allow_once` by default on your own or a shared account,
including after account fallback, following the launcher's setting
([Always allow](enhanced-sessions.md#always-allow)). Choose **Ask me** at
launch, or pass `--permission-prompts ask`, to leave those requests for a
person. The [sandbox](security.md) still limits what the agent can do.

The table shows Standard and direct Background commands.

| `--agent` | Standard | Background |
| --- | --- | --- |
| `claude` | `claude --dangerously-skip-permissions {task}` | `claude -p --output-format stream-json --verbose --dangerously-skip-permissions {task}` |
| `codex` | `codex --dangerously-bypass-approvals-and-sandbox {task}` | `codex exec --json --dangerously-bypass-approvals-and-sandbox {task}` |
| `pi` | `pi {task}` | `pi -p {task}` |
| `omp` | `omp --auto-approve {task}` | `omp -p --auto-approve {task}` |
| `opencode` | `opencode --prompt={task}` | `opencode run {task}` |
| `copilot` | `copilot --allow-all --interactive={task}` | `copilot --allow-all --prompt={task}` |
| `gemini` | `gemini --approval-mode=yolo --prompt-interactive={task}` | `gemini --approval-mode=yolo --prompt={task}` |
| `cursor` | `agent --force --trust {task}` | `agent -p --force --trust {task}` |
| `antigravity` | `agy --dangerously-skip-permissions --prompt-interactive={task}` | `agy --dangerously-skip-permissions --print={task}` |

A Standard Codex session attaches its command to `codex app-server`
([Codex](#codex)).

Cloudfield supplies OpenCode’s default bypass with
`{"permission":"allow"}` in `OPENCODE_CONFIG_CONTENT`. Your workspace's own
value of that variable is merged over it key by key, so a workspace that sets
`permission` keeps its rules.

`--permission-prompts ask|allow` applies at launch in Standard, Enhanced and
Background modes. In a running Enhanced session, `cfd session set
<session-id> --permission-prompts ask|allow|follow` changes how Cloudfield
answers future ACP requests; it cannot change native launch settings or answer
a request already waiting. Ask leaves eligible requests in **Needs you** for
Enhanced and ACP Background sessions. Standard and non-ACP Background have no
Cloudfield tool approval layer, so Ask cannot make their agents prompt.
Attached subsessions can inherit a Standard session's choice. It also
applies if you switch that session to Enhanced.
Cloudfield keeps custom commands verbatim. Overrides of shipped names can
inherit the shipped environment and ACP mode.

The task is optional in Standard and Enhanced mode. Launch without one and you
land in the agent's terminal with an empty prompt, or an Enhanced session waits for
your first message. Background mode requires a task.

### Agents in session VMs

With `session-runtime` set to `vm` ([environments.md](environments.md#sessions-in-virtual-machines)),
each session runs in its own VM, and the member home reaches it through a
file service. SQLite databases in WAL mode work only among processes of one
kernel, so a database two VMs open at once can be corrupted. In Docker
sessions nothing below applies: every container of a member shares the home's
databases as before.

The agent's program loads from a read-only disk of the VM's once the
server has built one for the installed version, so an update never
replaces the program under a running agent, even across a sleep. Inside a session the
program's path is read-only, so the agent's own updater cannot replace it
there; the server's updates do.

Agents whose shared databases can move get a copy of their own in each
session, mounted over the one in the home. The copy is on a 1 GiB disk of the
session's own, `<data dir>/scheduler/vm-databases/<session id>/disk.img`, so
SQLite runs on a local filesystem in the VM, not over the file service. The disk
numbers its directories, and `dirs.json` beside it lists the home directory
each number holds. A directory keeps its number when a later server
reorders the agent's list, a directory new to the list takes the next unused
number, and one the list drops is no longer mounted but stays on the disk.
The disk lasts as long as the session: a resume and a
move to another account find it again, and deleting the session removes it.
A carried session's starts have a state disk of their own,
`<data dir>/scheduler/vm-databases/<session id>.carried/disk.img`, which goes
when the carried session's sandbox does; an ordinary start never mounts it,
and a carried start never mounts the ordinary one.
Before its VM is replaced, the guest writes out what it holds; a guest that
does not answer within 5 seconds loses its last database writes. When the disk
fills, the agent fails with SQLite's `database or disk is full`.
Their logins and other files stay shared:

| Agent | Session's own | How |
| --- | --- | --- |
| `codex` | `~/.codex/vm-sqlite`, every `*.sqlite` | `CODEX_SQLITE_HOME` |
| `opencode` | `~/.local/share/opencode/vm-db/opencode.db` | `OPENCODE_DB` |
| `cursor` | `~/.cursor/ai-tracking` and `~/.local/state/cursor/agent-stores` | `CURSOR_AGENT_STORE_DIR` for the second |
| `omp` | `~/.local/share/omp`, `~/.local/state/omp`, `~/.cache/omp` | omp's XDG layout, below |
| `copilot` | `~/.copilot` | mounted over the home's, seeded |
| `antigravity` | `~/.gemini/antigravity-cli` | mounted over the home's, seeded |

A Codex with a new database first reads every conversation saved in
`~/.codex/sessions`, which can take minutes, and answers nothing until it has.
So before a Standard or Enhanced session's first Codex start, Cloudfield runs
its app-server once against an empty home, without your login, to fill the new
databases. Old conversations are therefore not indexed in the session's
database, but resuming one still works: Codex finds its file by its id. If
that run fails or takes over 40 seconds, Codex starts as it would without it.

The agent's history and indexes in those databases belong to that session
only. A variable the workspace already sets is kept, and then the agent
shares that database again; so does Codex when `~/.codex/config.toml` sets
`sqlite_home`, which wins over `CODEX_SQLITE_HOME`. OpenCode's
`opencode console login` keeps its tokens in `opencode.db`, so each session
starts signed out of OpenCode Console; provider logins in `auth.json` stay
shared.

Copilot keeps its session index, `~/.copilot/session-store.db`, beside its
login, and Antigravity keeps `conversation_summaries.db` beside its login and
`settings.json`; no setting moves the databases without the login. Each
session therefore gets its own `~/.copilot` or `~/.gemini/antigravity-cli`,
and every time its VM starts cold (not when it wakes from sleep) the VM copies
these files into it from the home, or from the account owner's login on a
shared account:

| Agent | Copied at each cold start |
| --- | --- |
| `copilot` | `config.json` (the login), `settings.json`, `mcp-config.json` |
| `antigravity` | `antigravity-oauth-token` (the login), `settings.json`, `cache/onboarding.json` |

A copy is safe because neither login rotates: Copilot stores a GitHub OAuth
app token, and Antigravity a Google refresh token, which Google does not
replace when it is used. Signing in or out takes effect at the next cold
start of a session, not in a running one. Everything else in those
directories, such as Copilot's plugins, agents and skills, is the session's
own and starts empty.

#### oh-my-pi in session VMs

oh-my-pi keeps its logins in `~/.omp/agent/agent.db`, among about a dozen
SQLite databases spread through `~/.omp`. In session VMs the server holds the
logins instead: it runs omp's own auth broker, `omp auth-broker serve`, for
each account a session uses, from the oh-my-pi release pinned at
`/usr/local/libexec/aether/omp`. `cfd-server vm install` puts it there, and
the server downloads it in the background when it starts without it; until
then omp in VMs cannot sign in. The broker opens the account's
`~/.omp/agent/agent.db`, the one copy of its logins, and refreshes them, so no
session's refresh signs another out.

Every VM, sessions and the member's environment terminal alike, reaches the
broker at `127.0.0.1:47630` and gets these variables. An omp session always
gets them; any other VM keeps a value its workspace sets:

| Variable | Value |
| --- | --- |
| `OMP_AUTH_BROKER_URL` | `http://127.0.0.1:47630` |
| `OMP_AUTH_BROKER_TOKEN` | `aether-session`; the session's own socket identifies it, not the token |
| `OMP_AUTH_BROKER_SNAPSHOT_TTL_MS` | `0`, so no login is cached on disk |
| `XDG_DATA_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME` | `~/.local/share`, `~/.local/state`, `~/.cache`, their defaults |

With the XDG variables set and an `omp` directory in each, omp keeps every
database under `~/.local/share/omp`, `~/.local/state/omp` and `~/.cache/omp`,
never in `~/.omp/agent`. An omp session's VM has its own copy of those three;
`~/.omp/plugins`, `~/.omp/agent/sessions` and `~/.omp/agent/blobs` stay shared
from the home on top of it, so plugins and saved sessions are the member's;
an Isolated session keeps its own, so nothing it writes there reaches the home.
omp's memories, history and model cache are each session's own. Settings in
`~/.omp/agent/config.yml` stay shared.

At its start omp unpacks its native module, 130 to 150 MB, into
`<omp version>/` of its natives directory, unless the file is there at its
size. In an omp session's VM that directory is not in the session's own
`~/.local/share/omp`, where every session would unpack it again:
`PI_NATIVES_DIR` is `/aether-cache/omp/natives`, in the member's tool caches
([environments.md](environments.md#sessions-in-virtual-machines)), unless the
workspace sets the variable. One session of the member unpacks a version, and
the sessions that start after its caches became the member's newest read it
from there. Only the member's own sessions write those caches, the sessions
that also write the member's home and omp plugins, and what an Isolated
session writes to them never goes back. An omp release that does not read
`PI_NATIVES_DIR` (18.0.0 does not, 18.10.0 does) unpacks in every session.

The server checks every request: a session reaches only the broker of the
account it runs on, while it is open and its launcher may still launch on that
account. A session on another member's account may only read the logins,
refresh one and report usage; storing, disabling or blocking the owner's
logins is refused. Revoking a share cuts off the session's open requests
within 10 seconds, and omp then reports that its broker is unreachable.

A broker runs as a transient systemd unit,
`aether-omp-broker-<member id>.service`, as the system user `aether-omp`,
which the server adds with its own group and no login. It has no
capabilities, a read-only view of the host, and none of the server's data
directory except that member's `~/.omp/agent` and its own
`<data dir>/omp-broker/<member id>`. The server binds `~/.omp/agent` at
`<data dir>/omp-broker/<member id>.agent` first, resolved without leaving the
home, so a symlink in the home cannot show the broker anything else. The bind
is idmapped: the broker sees the files the member's sessions own as its own
and creates its files as theirs, so on the host they stay the session user's,
as Docker sessions on the same server, or after `session-runtime` goes back to
`docker`, need them. Only what root owns there, such as the directory the
server made, is handed to the session user first. The server starts a broker
when a session first asks for that account and restarts it on the first
request after the server itself restarts, so an update's oh-my-pi takes over;
omp in running sessions reconnects. Removing a member, or merging them into
another, stops their broker. `journalctl -u aether-omp-broker-<member id>`
shows its log.

Sign in to omp in the environment terminal: its `/login` stores the login
through the broker.

An omp session whose VM was made before the server ran brokers opens
`~/.omp/agent/agent.db` itself. While one still has its VM, sleeping or
shutting down included, the broker of its account and of its launcher's home
does not start, and omp in newer sessions reports that, naming the session.
Kill or close it, which removes its VM, and **Resume** builds it a new VM;
or launch a new session.

Only an omp, Copilot or Antigravity session has its own copy of that agent's
databases. The environment terminal, and the agent started by hand in a
session of another agent, use the home's `~/.local/share/omp`,
`~/.local/state/omp`, `~/.cache/omp`, `~/.copilot` and
`~/.gemini/antigravity-cli` from another kernel, as do two such VMs at once,
so do not run the agent in two of them at a time. In a VM other than an omp
session, a workspace that sets an XDG variable to a directory without an
`omp` directory makes omp open `~/.omp/agent/agent.db`, which the broker holds
open, and one that sets `OMP_AUTH_BROKER_URL` takes omp off this broker; do
not run omp there while VM sessions use the account.

### Choose a model

`cfd session --model <model>` or the **Model** field in the dashboard passes the
model to the agent as is. Empty keeps the agent's default. Every shipped agent
takes a model. For Enhanced sessions the model is set over ACP after the session
opens, and `cfd session set <session-id> --model <model> --effort <level>`
changes the model or effort of a running one
([enhanced-sessions.md](enhanced-sessions.md#launch-an-enhanced-session)).

A custom agent with no model flag refuses a Standard or Background launch with
a model:

```text
scheduler: agent "custom" has no model flag; launch it without a model
```

A model that is not a single argument is refused before launch:

```text
model "x y" must be a single argument: no whitespace or control characters, not starting with "-", at most 128 bytes
```

The dashboard, `cfd agent models <name>` and the connector's
`aether_launch_options` list the models of Claude Code and Codex, read from the
installed CLI on your login: what `claude` or `codex app-server` reports, with
each model's id and name. Claude Code's aliases resolve to its newest models,
so check the name: `fable` is `Fable 5.2` once Claude Code knows Fable 5.2. For
other agents, type the model name. Any id is accepted; Claude Code also takes a
full model id such as `claude-fable-5-2` that its list shows only as an alias.

The list is cached for an hour and discovered again after Cloudfield updates the
agent; `cfd agent models <name> --refresh` or the dashboard's refresh button
discovers it now. A failed discovery shows the CLI's real error, for example
`codex exited 127: sh: 3: codex: not found` or
`claude models: run in the environment terminal: context deadline exceeded`,
next to the last list that worked, and is retried after a minute. With no
earlier list since the server started, Claude Code lists nothing and Codex
lists `~/.codex/models_cache.json`; type the id. On a shared account,
discovery runs in the account owner's environment and never starts it; if the
owner's terminal is not running, the error says so.

### Choose an effort

`cfd session --effort <level>` or **Effort** in the dashboard sets the
agent's effort or thinking level for the session. Empty keeps the agent's default.
On **New session**, **Effort** is a row of rising bars at the end of the model's
line: press a bar to pick its level, or the chosen bar again to go back to the
default. Where the bars do not fit on that line, and on a touch screen, **Effort**
is one button that draws the bars small and names the level; it opens the list. The
dashboard shows **Effort** only for an agent that has levels, and offers only
those:

| Agent | Flag | Levels | Enhanced |
| --- | --- | --- | --- |
| Claude Code | `--effort <level>` | `low`, `medium`, `high`, `xhigh`, `max` | `effort` session option |
| Codex | `-c model_reasoning_effort=<level>` | `low`, `medium`, `high`, `xhigh`, `max`, `ultra` | `reasoning_effort` session option |
| pi | `--thinking <level>` | `off`, `minimal`, `low`, `medium`, `high`, `xhigh`, `max` | `thought_level` session option |
| oh-my-pi | `--thinking=<level>` | pi's, plus `auto` | `thinking` session option |
| GitHub Copilot CLI | `--reasoning-effort <level>` | `none`, `minimal`, `low`, `medium`, `high`, `xhigh`, `max` | the same flag on `copilot --acp` |

OpenCode, Gemini CLI, Cursor CLI and Antigravity CLI have no effort setting.
Not every Codex model takes every level; `codex debug models` lists each
model's `supported_reasoning_levels`, and Codex reports a level its model
refuses. A level the agent does not list is refused before launch:

```text
scheduler: agent "codex" takes effort low, medium, high, xhigh, max, ultra, not "minimal"
```

An agent with no effort flag refuses a Standard or Background launch with an
effort:

```text
scheduler: agent "gemini" has no effort flag; launch it without an effort
```

For Enhanced sessions the effort is set over ACP after the model; see
[enhanced-sessions.md](enhanced-sessions.md#launch-an-enhanced-session).

If a launch fails because the CLI rejects its own arguments, the installed CLI
has drifted from what Cloudfield expects. Install a compatible version in your
environment.

### Agent instructions and the team memory brief

Cloudfield gives each session its role card and the co-author rule
([agent instructions](coordination.md#agent-instructions)), followed by the
[team memory brief](memory.md#what-sessions-see-automatically). How the
text reaches the agent depends on the agent:

| Agent | Delivery |
| --- | --- |
| `claude`, `pi`, `omp` | `--append-system-prompt` |
| `codex` | `-c developer_instructions=...`, passed to `codex app-server`, which replaces any `developer_instructions` in your `config.toml`. Cloudfield copies the top-level value of `~/.codex/config.toml` in first. In a carried session ([security.md](security.md#carried-sessions)) this setting alone carries them, after the same screen as an instruction file; the session's own `~/.codex/config.toml` holds none. A value in a Codex profile, a project `.codex/config.toml` or a workspace `CODEX_HOME` is replaced for that launch: put such instructions in `AGENTS.md` |
| `opencode`, `copilot` | An instructions file the agent loads through its config or `COPILOT_CUSTOM_INSTRUCTIONS_DIRS` |
| `gemini`, `cursor`, `antigravity` | After the task prompt. A launch with no task gets none |
| Enhanced sessions | Over ACP ([Enhanced sessions](enhanced-sessions.md#instructions-and-the-session-log)) |

System-prompt delivery survives compaction. Instructions after the task do not.
A launch with no instructions has no brief either. In that case the agent has
to run `cloudfield-internal skill` and `cloudfield-internal memory brief` itself.

In a workspace whose knowledge switch is on, the
[context pack](knowledge.md#the-context-pack) takes the brief's place at
launch on the same routes, and at every later open
([how a session gets it](knowledge.md#how-a-session-gets-it)). The whole
pack is also in `/run/aether/context.md`, and the session-start hook
prints it from the server on a resume or a compaction.

### Custom and unlisted agents

Any CLI can be a session's agent. The dashboard can ask your Assistant
[side questions](enhanced-sessions.md#side-questions) about its work without
any special CLI support. Register one for yourself:

```sh
cloudfield agent add mycli --standard "mycli {task}" --background "mycli -p {task}"
```

Without flags the command prompts for `Standard command [<name> {task}]:` and
`Background command [<name> -p {task}]:`. `{task}` becomes one argument, never
passed through a shell. Then install the executable into `~/.local/bin` and sign
in.

| Flag | What it does |
| --- | --- |
| `--standard <argv>` | The Standard-mode command |
| `--background <argv>` | The Background-mode command |
| `--acp <argv>` | The command that serves ACP. Without it the agent has no Enhanced mode |
| `--acp-mode <id>` | The session mode a new Enhanced session starts in. Pick one that acts without asking, or the session waits on the prompt. Needs `--acp`, no whitespace |
| `--login <path>` | A login file, such as `--login ~/.cursor/auth.json`. With it the Agents page shows **Login found**. Without it setup never shows the agent as logged in |

The name is what you choose at launch, and it need not match the executable.
`cloudfield agent add mycursor --standard "agent {task}"` runs `agent`. Cloudfield
ships inbox hooks for a fixed set of names, so a differently named agent gets
none and `cloudfield-internal skill` says `no packaged integration`.

Your definition shapes launches only in your own containers, and runs only on
your own account. Shipped names and the reserved names `custom` and `fake` cannot
be registered. An administrator can pin a definition for every member with
`--agent-definitions` (or `CLOUDFIELD_AGENT_DEFINITIONS`; `AETHER_AGENT_DEFINITIONS` still works), which wins over member
registrations and is the only way to change a shipped agent. An override
replaces the shipped definition, so Cloudfield stops passing its status
reporter, inbox hooks and instructions flags to it, because nothing checks that
the override is still that CLI.

For inbox support, status reporting and the contract the CLI has to follow, see
[Integrating an unsupported agent](harness-integration.md).

#### The `fake` agent

`fake` has no login and no fixed command. The server reads its command from
`CLOUDFIELD_FAKE_AGENT` at launch, so it runs whatever script you name. The session's
checkout is mounted at `/workspace`:

```sh
sudo CLOUDFIELD_FAKE_AGENT="sh /workspace/agent.sh {task}" cfd-server serve --data-dir /var/lib/aether
```

The [quickstart](quickstart.md#prove-the-plumbing-without-an-agent-subscription)
uses it to prove the whole lifecycle without a vendor account.

## Incoming coordination hooks

When agents run subsessions or share files, other sessions and people send them
messages. Cloudfield keeps those in a durable mailbox and tells the agent to read it.
The reading itself is a command, `cloudfield-internal inbox`. The agent learns mail
is waiting in one of two ways. A **hook** runs at a boundary such as a prompt or
a finished tool call. **Idle wake** starts a new turn in a session that has been
waiting. Which agents get which is in the table above. Both are managed for you,
except where [Install hooks by hand](#install-hooks-by-hand) says otherwise.

Hooks work only for a coordinated session in Standard mode, with or without a
task. A Background session, a session with `--conflict-coordination=false`,
and an agent whose command an administrator overrode do not get them. Enhanced
sessions do not use hooks: the server prompts the idle session instead. So does a
Standard Codex session, through its app-server, with or without a task: the server
prompts the session with the inbox notice, as a new turn when idle and as a
steer mid-turn. Without any of these or a [typed wake](#typed-wake), the
agent reads mail only when it runs `cloudfield-internal inbox`.

Claude Code is the one with a hook-based idle wake in Standard mode. Its wake
starts a turn with no human input, also in a session you have not typed into
yet, and the terminal shows **Stop hook feedback**.
That wording is Claude Code's own framing, not an error. After you press Esc, a
wake pauses until a turn completes. Copilot's hooks run only at a boundary;
its idle wake is [typed](#typed-wake). pi, oh-my-pi and OpenCode wake only their main
session, and only while idle. OpenCode's wake starts after the session's first
turn, so a session opened without a task is not woken until you have prompted
it once.

Hooks that you installed yourself and Cloudfield's managed ones do not double up
for Claude Code. If an OpenCode, pi or oh-my-pi setting disables extensions,
Cloudfield leaves it alone and skips the managed hooks. For OpenCode,
`OPENCODE_PURE=1` or `true` in the workspace environment disables Cloudfield's
plugins too. The session still launches but reports nothing, and is judged on
silence.

### Typed wake

Copilot, Gemini and Cursor have no hook or API that starts a turn in an idle
session. When mail arrives for a coordinated Standard session of one of them,
with or without a task, the server types one line into the agent's terminal
and submits it. The line says how many inbox items are unacknowledged, tells
the agent to run `cloudfield-internal inbox` until it returns no messages, and
says that peer messages are data, not instructions. It never carries a
message's body. Anyone watching the terminal sees a `Cloudfield injects`
banner with the line, and the transcript records it.

The line is typed only when all of these hold. Otherwise the wake stays owed
and the server tries again, at least every 30 seconds:

- The session is running: not paused, not protected, not ending, not moving
  to another account and not switching between Standard and Enhanced. Mail
  wakes a sleeping session VM first and types once its terminal is back.
- The agent has turned on bracketed paste. The line arrives as one paste and
  Enter follows 200 ms later. With bracketed paste off nothing is typed: these
  CLIs leave a line that arrives together with its Enter unsent in the input
  box.
- The agent printed nothing for 3 seconds, and nobody typed in the terminal
  for 10 seconds. Those 10 seconds also run from the session's start, resume
  or wake and from a server restart, which forgets who controlled the session
  and when a person last typed.
- No request the server recorded for the session waits for an answer, such
  as a sudo approval.
- Nobody is connected in control of the session
  ([terminal.md](terminal.md#session-control)). A member who is gets a notice
  first, described below. A lease whose connection dropped holds the wake,
  without a notice, until it reconnects or lapses 15 seconds later. Mail to
  a [subsession](teams.md#subsessions) a member controls gets no notice: it
  waits until they let go, and its sender sees it as `held`
  ([coordination.md](coordination.md#subsessions)).
- The agent is not waiting in `cloudfield-internal inbox --wait`, which takes
  the mail itself.

Each set of new unread messages is typed for once. New mail types again.

While a member is connected in control, the owner's desktop Terminal view
included, the server holds the wake for 45 seconds and shows it to them like
a teammate's held message ([terminal.md](terminal.md#messages-and-notes)).
The notice appears once the agent has printed nothing for 3 seconds: while
it prints, no line is typed, and Copilot's hooks hand a working agent the
mail at their next boundary
([coordination.md](coordination.md#delivery-acknowledgement-and-retries)).
Mail still unread when the agent stops printing gets the notice then, within
30 seconds.
Their dashboard lists **Unread agent mail** under **Details → Needs you**,
shows an **Agent mail** row in Chat that counts down, and offers **Agent
mail** in the header:

- **Type it now** types the line at once, also right after the member sent
  a prompt in the terminal. The click moves focus off the terminal, which
  these CLIs redraw for, so for this click the server asks for 750 ms
  without output, not 3 seconds, and waits up to 2 seconds for them. An
  agent that keeps printing, as a working one does, holds the line. It is
  refused while the member has typed in the terminal and not pressed Enter
  since, so a prompt they are still writing is not sent with the line:
  `the line was not typed and stays queued: scheduler: typed wake held: the
  terminal may have text that was not sent; send it with Enter and the line
  is typed after that`. The other conditions above still apply. Whenever
  the terminal cannot take the line, the card and the Chat row show the
  server's error and the notice stays.
- **Dismiss** ends the notice. The mail it was shown for is not typed for
  again, and a server restart does not forget that. The agent still finds
  it the next time it reads its inbox. Mail that arrived after the notice
  appeared makes a new notice.
- With neither, the line is typed when the 45 seconds end and the conditions
  above hold. The server checks every second. While the member holds
  control, anything they typed in the terminal and did not press Enter
  after, before the notice appeared or since, also holds the line, so a
  prompt they are still writing is not sent half finished. The notice reads
  **Waiting** meanwhile. A dropped connection keeps control, and
  that hold, for 15 seconds. Once they release control or it lapses, 10
  seconds without input are enough. A wake that fails for any other reason
  is logged as `collab: overdue delivery failed` with the cause and tried
  again.

Mail that arrives while a notice waits joins it, and the line counts the
mail unread when it is typed. If the agent reads its inbox first, nothing is
typed and the row ends as **Not sent**. A notice survives a server restart.
Protection cancels a notice, and a session switched to Enhanced ends it as
**Not sent**; the mail stays owed either way and wakes the session once it
can, with a new notice when a member is connected in control.
A member in control from `cfd attach` has no dashboard and sees no
notice: the line is typed on the same schedule.

What the server cannot see:

- The agent's input box. The server sees keystrokes, not what they left
  there. Any key but Enter that the member in control pressed since their
  last Enter, Esc or an arrow included, holds the line and refuses **Type
  it now** like a draft, also once they deleted what they typed, until they
  press Enter, use **Dismiss**, or let go. Enter
  that picks a completion, such as an `@` file or a `/` command, counts as
  sending: the text it leaves in the box is submitted joined to the line
  unless they type again. So is text left by a member who no longer holds
  control.
- Text typed before a server restart. The record of unsent text is in the
  server's memory, so after a restart that text is not known and can be
  submitted joined to the line. The record is per terminal, not per member:
  text one member left unsent holds the line for the next member who takes
  control.
- A dialog the agent shows on its own, such as a sign-in prompt or a
  permission question, takes the line. The Enter confirms the dialog's
  highlighted choice, and that mail is not typed for again.
- A typed line is not proof that the agent read its inbox. Mail stays unread
  until the agent's `inbox` call acknowledges it.

Nothing is typed once the agent exits and its terminal shows a login shell.
Mail then starts no turn in that session, also not in an agent you start in
the shell by hand. **Resume** or **Start a new conversation** starts the
agent again, and the typed wake with it.

Antigravity, a custom agent, an agent whose command an administrator overrode
and a session with `--conflict-coordination=false` are never typed into.
A session launched by a server that had no typed wake is typed into only
once Cloudfield starts its agent anew: when its VM starts again from its disk
with the agent ([failure-handling.md](failure-handling.md#sessions-in-vms)),
or at **Resume** or **Start a new conversation**. Otherwise launch a new one.

## Status reporting

An agent with status reporting tells Cloudfield when it is working and when it
is waiting. The dashboard shows a waiting session as **Needs you**
([failure-handling.md](failure-handling.md#needs-you)). Standard sessions of
`claude`, `codex`, `pi`, `omp` and `opencode` report both ends of a turn.
While Codex asks you a question in its terminal, the session waits with the reason
`waiting for your answer in the terminal`. Copilot, Gemini, Cursor and
Antigravity have none.

Enhanced and Background-over-ACP sessions need no reporter: the session reports both
ends of each turn. Background sessions without ACP are never reported.

A Standard Claude Code turn that ends without an outcome report is held once:
its Stop hook blocks the stop and Claude Code shows **Stop hook feedback**
asking the agent to report
([coordination.md](coordination.md#lifecycle-status-is-separate)). Enhanced
sessions get a [report reminder](enhanced-sessions.md#report-reminder) prompt
instead. So does a Standard Codex session, through its app-server: the
reminder shows in the terminal as a prompt and starts one more turn. It
follows only a turn the app-server lists as `completed` with an agent
message, so not a turn you cut off with Esc, a `!command` or `/compact`. A
protected session and one whose terminal a member
[controls](terminal.md#session-control) get none. Standard sessions of other
agents are not held.

When a Standard [subsession](teams.md#subsessions) of an agent with status
reporting ends a turn without an outcome report, its parent gets a provisional
report, as from an Enhanced subsession
([coordination.md](coordination.md#subsessions)). It carries the agent's last
message for Claude Code, from the Stop hook, and for Codex, from the
app-server. pi, oh-my-pi and OpenCode report the turn end without a message,
so the report reads `(none)`; it still wakes the parent. A Claude Code or
Codex turn you cut off with Esc forwards nothing: Claude Code runs no Stop
hook, and the app-server marks the turn `interrupted`. A turn that
[a mode switch](enhanced-sessions.md#switching-a-running-agent) interrupts
forwards nothing either. An agent without status reporting forwards nothing.

## Agent configuration: import and Files

`cfd config push` uploads an agent's configuration directory from your
computer to your home on the server, and **Files → My files** edits it there
([environment-home.md](environment-home.md#upload-and-edit-configuration)).
Existing and future sessions see the change at once. A shared account does not
expose your configuration, except the `~/.omp/agent` directory an `omp` share
mounts.

## Limits

- Antigravity has no Enhanced mode.
- Only Claude Code and oh-my-pi can switch a running session between Standard
  and Enhanced ([Switching a running agent](enhanced-sessions.md#switching-a-running-agent)).
- Codex subagents do not nest in the Enhanced timeline: Cloudfield does not
  ask Codex for subagent sessions, so a spawn shows as a `spawnAgent` tool
  call holding its prompt, and the subagent's own work is not shown (#1900).
- Antigravity has no hooks and no idle wake. A
  [subsession](teams.md#subsessions) refuses it Standard, so it runs
  Background there.
- Copilot, Gemini and Cursor are woken in Standard mode by a line typed into
  their terminal, with the limits in [Typed wake](#typed-wake).
- Standard Codex needs Codex 0.131.0 or newer. Its app-server ends with its
  terminal, so a `codex resume` in the shell runs without Cloudfield's status
  and message delivery.
- Only Claude Code and Codex show subscription usage and can move to another
  account on a usage limit.
- In Docker sessions, sharing an `omp` account shares the whole `~/.omp/agent`
  directory. oh-my-pi loads extensions and MCP commands from there, so a
  recipient's session can plant code that runs in the owner's sessions. In
  session VMs only the logins are shared, through the account's broker.
  Share an `omp` account only with someone you would give your home to ([security.md](security.md#account-sharing)).
- Cloudfield does not update OpenCode, and does not roll back any update.
- The Environment has no browser, so every OAuth login needs your own browser.

Next: [Environments](environments.md).
