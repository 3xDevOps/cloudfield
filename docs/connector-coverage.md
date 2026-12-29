# What a connector can do

A [remote connector](connectors.md) is how a client outside a session, such as
Claude or ChatGPT, calls Cloudfield tools as you. A session is an agent working
on a task. This page compares each `cfd` command with the connector's tools, so
you know when your agent needs the command line.

A connector lists only the tools of its [scopes](connectors.md#scopes): `read`,
`write` (**Launch and message**) and `control` (**Stop and approve**). The
server also refuses other calls from a connector, whatever your role.

In the tables, tool names leave out the `cloudfield_` prefix and commands leave
out `cfd`.

## Run a session through the connector

| Step | Tool | Scope |
| --- | --- | --- |
| Choose a workspace and agent | `launch_options` | `read` |
| Start the session | `launch_session` | `write` |
| Follow it | `get_session`, `changes` | `read` |
| Answer it | `needs_attention`, then `answer` or `decide_approval` | `write`; `control` for a permission request |
| Review its work | `session_changes`, `session_history` | `read` |
| Push the reviewed commits | `publish_session` | `control` |
| Open and merge the pull request | `pr_create`, `pr_status`, `pr_merge` | `control`; `read` for `pr_status` |

`pr_create` needs a pushed branch. Call `publish_session` first. It pushes
without force and opens no pull request.

## Offered

| Command | Tools | Scope |
| --- | --- | --- |
| `handoff` | `handoff_session` | `control` |
| `kill` | `stop_session` with no `outcome` | `control` |
| `session switch` | `switch_session_mode` | `control` |
| `pause` | `pause_session` | `write` |
| `archive`, `unarchive`, `protect`, `unprotect` | `session_lifecycle` | `write` |
| `memory ls`, `memory search`, `memory show` | `memory_search` | `read` |
| `memory unpin` | `memory_pin` | `write` |
| `workspace list` | `list_workspaces` | `read` |

## Offered in part

| Command | Tools | Use the command line for |
| --- | --- | --- |
| `session` | `launch_session` (`write`) | `--effort`, `--login`, `--machine`, `--no-wait`, `--from`, `--continue-branch`, `--from-workspace`, `--pr`, `--cached-base` |
| `sessions` | `list_sessions`, `get_session` (`read`) | `--archived`, and lists longer than 100 |
| `subsessions` | `get_session` (`read`) lists a session's subsessions | Turning subsessions on or off |
| `message` | `message_session` (`write`) | `--attach` |
| `answer` | `answer` (`write`), `decide_approval` (`control`) | Questions with pictures, in a group or marked `in_person`: a person answers those on a signed-in device |
| `resume`, `reopen` | `resume_session` (`write`) | `--login`, `--on-its-own` |
| `close` | `stop_session` with `outcome` (`control`), `mark_reviewed` (`write`) | `--outcome completed` unless the session's reported success awaits review |
| `changes` | `changes` (`read`) | `--follow`: call again with `next_cursor` |
| `timeline` | `changes` (`read`) | The full history, `--member`, `--type` and `--jsonl` |
| `messages` | `changes` with `kinds` set to messages (`read`) | Reading a whole thread |
| `logs` | `session_history` (`read`) | `--follow`, `--console` |
| `wait` | `watch` (`write`), `get_session` (`read`) | Blocking until the session finishes or needs you |
| `publish` | `publish_session` and `pr_create` (`control`) | Updating an open pull request: `pr_create` returns it unchanged |
| `memory add`, `memory pin` | `memory_add`, `memory_pin` (`write`) | `--me` |
| `account` | `launch_options` (`read`) shows your usage | The account list and `--json` |
| `agent list`, `agent models` | `list_workspaces`, `launch_options` (`read`) | `--refresh` |
| `template list` | `launch_options` with `workspace_id` (`read`) | The full list when `templates_total` says there are more |

Some tools have no command: `search`, `fetch`, `read_request`,
`activity_summary`, `session_changes`, `pr_status`, `pr_merge`, `overlaps`,
`watches`, `watch`, `unwatch`, `ask_assistant` and `decide_assistant_card`.

## Command line only

### Session work with no connector tool

An agent that runs sessions may want these. Use the command line.

| Command | What it does |
| --- | --- |
| `republish` | Publish the kept branches of a session that has no sandbox |
| `interrupt` | Stop the current turn |
| `free` | Free a session's sandbox and keep the session open |
| `session set`, `session conversation`, `session lift` | Change a running session's settings or conversation |
| `memory brief`, `knowledge` | Read the brief and rules sessions follow |
| `files` | Read workspace and session files. `session_changes` shows a session's diff |
| `who` | Show who is online |
| `cost`, `budget` | Report spend and set caps |
| `schedule`, `template save`, `template delete` | Change what launches on its own |

### Kept on the command line

| Commands | Why |
| --- | --- |
| `link`, `unlink`, `login`, `logout`, `edge`, `servers`, `status`, `version`, `update`, `gui`, `daemon` | They set up or run Cloudfield on your computer |
| `attach`, `terminal`, `ssh`, `ssh-config`, `edge-ssh`, `forward`, `pull`, `sync` | They need your computer's terminal, ports or files |
| `agent login`, `agent logins`, `github`, `slack`, `mcp`, `device` | They manage sign-ins and access, including the connector's own |
| `agent add`, `agent remove`, `env`, `config`, `profile`, `home`, `export`, `import` | They change or copy your Environment, the sandbox where you install tools and sign agents in, and its files |
| `member`, `invite`, `grant`, `adopt`, `machine`, `server`, `audit` | They decide who may do what, or run the server |
| `workspace init`, `workspace add`, `workspace import`, `workspace delete`, `workspace access`, `workspace grant`, `workspace revoke`, `workspace owner`, `workspace settings`, `workspace origin`, `workspace env`, `workspace mirror` | They configure a workspace, its access and its secrets |
| `delete`, `discard`, `memory rm` | They destroy data for good |

## Give a helper agent the connector

A helper agent is one your agent starts for part of its task. Cloudfield sees
the connector, not which agent in your client made a call. A helper that uses
it has your connector's scopes, shares its write rate limit and appears under
its ID in `cfd audit --connector <connector-id>`. Whether a helper gets the
tools is up to the client.

### Claude Code subagents

A subagent inherits the main conversation's MCP tools unless its definition
narrows them
([Claude Code: subagent tools](https://code.claude.com/docs/en/sub-agents#available-tools)):

- If the definition has a `tools` list, add `mcp__<server>__*` to it, where
  `<server>` is the name in your tool names: `cloudfield` after
  `claude mcp add … cloudfield`.
- Remove any `disallowedTools` entry that matches the server.
- Check your organization's managed MCP settings.

A connector added on claude.ai loads in Claude Code only when you sign in with
a claude.ai subscription, not an API key or `claude setup-token`
([Claude Code: claude.ai connectors](https://code.claude.com/docs/en/mcp#use-mcp-servers-from-claude-ai)).

### A separate Claude Code process

A helper started as its own `claude` process reads its own configuration. On
the same computer and user account, add the server for every directory:

```sh
claude mcp add --scope user --transport http cloudfield <url>
claude mcp login cloudfield
```

`<url>` is the one `cfd mcp` prints. On another computer or user account, sign
in there. Never copy token or configuration files that hold a sign-in.

For other clients, follow the client's rules for giving a helper an MCP server.

### Cloudfield subsessions

A subsession is a separate session with its own sandbox and identity.
Cloudfield gives it [session tools](mcp-bridge.md), not your connector.

### Check a helper's access

1. Ask the helper to call `cloudfield_list_workspaces`. It changes nothing.
2. If the main agent has the tool and the helper does not, fix the client
   settings above.
3. If both lack `cloudfield_launch_session` or `cloudfield_stop_session`, the
   connector lacks the scope. Run `cfd mcp` to see its scopes, then
   [change them](connectors.md#scopes).
4. If both lack every tool, reconnect the server in the client.
