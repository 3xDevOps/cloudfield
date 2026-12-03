# Trial (ii) results: the cases that need no sign-in

Design: `trials/02-mcp-deny-rules.md` (the version on pull request 1526's
branch). Decision 8 was settled today as "keep the names `aether`", so this is
evidence for the record, not a gate. Run on 2026-12-03.

## What ran

- Cloudfield build: a detached worktree of `a87e09407`, `make build`,
  `dist/aether version` printing `aether v0.11.0-nightly.6-71-ga87e09407 (a87e09407)`.
- Private instance from `.agents/skills/verify-cloudfield/control-cloudfield launch`
  (one server, one gateway, member and workspace `project`, scripted ACP agent
  `mock`), driven with `control-cloudfield cli <run> -- cloudfield ...`, removed
  with `control-cloudfield cleanup`. Docker 29.1.3 with `runc`, started with
  `sudo dockerd` in the sandbox.
- No sign-in, no agent login, no token, no live server. The scripts stayed in the
  run's scratch directory, not in the repository.
- Stand-ins that differ from the design's test server: the session image is
  `busybox:1.36`, not the published standard image; the build is `main`-based
  (`a87e09407`), not the tag `v0.11.0-nightly.5`; the workspace is a local
  repository with `README.md` only.

## A0.1 Session files and environment, no sign-in

Question: Q5, Q10 baseline. Command (as in the design, workspace `project`):

```sh
cloudfield session 'run: echo HOME=$HOME; id; ls -la $HOME/.claude /workspace/.claude /etc/claude-code 2>&1; env | cut -d= -f1 | sort' --agent mock --mode enhanced --workspace project
cloudfield wait <session-id> --timeout 2m
cloudfield logs <session-id> --limit 500
```

Observed, trimmed (the reply, line breaks added):

```
HOME=/root
uid=1000(aether) gid=1000(aether) groups=1000(aether)
ls: /workspace/.claude: No such file or directory
ls: /etc/claude-code: No such file or directory
/root/.claude: .claude.json (0 bytes)  .credentials.json (0 bytes)
```

Environment variable names, sorted (names only): `AETHER_ACCOUNT_MEMBER_ID
AETHER_CACHE_DIR AETHER_ENHANCED AETHER_HARNESS AETHER_RUN_ID
AETHER_WORKSPACE_ID BUN_INSTALL_CACHE_DIR CARGO_INSTALL_ROOT
CLOUDFIELD_BACKGROUND CLOUDFIELD_ENHANCED CLOUDFIELD_HARNESS
CLOUDFIELD_IDLE_WAKE CLOUDFIELD_MANAGED_HOOKS CLOUDFIELD_ROLE_CARD
CLOUDFIELD_RUN_ID CLOUDFIELD_SUBSESSION GIT_AUTHOR_EMAIL GIT_AUTHOR_NAME
GIT_COMMITTER_EMAIL GIT_COMMITTER_NAME GIT_CONFIG_COUNT GIT_CONFIG_KEY_0
GIT_CONFIG_VALUE_0 GOCACHE GOMODCACHE HOME HOSTNAME NO_BROWSER
NPM_CONFIG_PREFIX PATH PIP_CACHE_DIR PWD SHLVL SSH_AUTH_SOCK TERM
UV_CACHE_DIR YARN_CACHE_FOLDER npm_config_cache npm_config_store_dir`.

Answer:

- `$HOME` is `/root` while the process runs as uid 1000 (`aether`); the home's
  `.claude/` exists in the container, so `~/.claude/settings.json` is a place a
  settings file can be.
- `/workspace/.claude` is absent when the workspace commits none, so the
  checkout files the design lists are present only if the repository has them.
- `/etc/claude-code` does not exist in `busybox:1.36`. Whether it exists in the
  published standard image is not answered here: the run used the stand-in
  image.
- The session environment carries both `AETHER_*` and `CLOUDFIELD_*` names,
  including `CLOUDFIELD_ROLE_CARD`. The design's section 3 names
  `AETHER_ROLE_CARD` as the one variable of the bridge's `Env`; this run saw
  only the session's own environment, not the bridge's (that is A13).

## A0.2 The bridge's served list, no sign-in

Question: tool names, the "before" list for B1. Command, from the design with
the pipe kept open for 4 seconds and the output reduced to tool names:

```sh
cloudfield session 'run: (printf "%s\n" "<initialize>" "<notifications/initialized>" "<tools/list>"; sleep 4) | /opt/aether/aether-server mcp 2>&1 | grep "\"id\":2" | grep -o "\"name\":\"[a-z_]*\"" | sort | tr "\n" " "' --agent mock --mode enhanced --workspace project
```

(`<initialize>` is the design's `initialize` request with protocol version
`2025-06-18`; the
file with the exact prompt was not kept.)

First attempt, the design's command unchanged (input ends at once):

```
aether-server: mcpbridge: server is closing: EOF
```

The `initialize` result printed (`"capabilities":{"logging":{},"tools":{"listChanged":true}}`,
`instructions` the session's role text), but the bridge closed on EOF before
it answered `tools/list`. The design said to record this; the second attempt
keeps stdin open.

Observed, second attempt:

```
"name":"aether_ask" "name":"aether_inbox" "name":"aether_memory_add"
"name":"aether_memory_search" "name":"aether_reply" "name":"aether_report"
"name":"aether_send" "name":"aether_status" "name":"aether_subsession_cancel"
"name":"aether_subsession_options" "name":"aether_subsession_start"
"name":"aether_subsessions"
```

Answer: the bridge serves 12 tools, all `aether_*`, the same 12 the design's
section 3 lists. The bridge sits at `/opt/aether/aether-server` (mode
`-r-xr-xr-x`, root) in the container. `tools/list` is answered only if the
client does not close stdin first (the design's single-pipe command needs a
sleep or a held-open input).

## X1 and X2: how Claude Code reads deny rules, no API call (added; not a design case)

Questions: Q3 (rule syntax accepted), Q6 (a rule that names a tool that does
not exist). Installed `claude` 2.1.335 (the sandbox's copy, not the 2.1.287 the
adapter pins), run with `env -i`, an empty `HOME` that holds only a
`settings.json` written for the check, and no login: `claude -p` ends with `Not logged in`
and sends no authenticated request. The scripts
(`claude-probe.sh`, `claude-control.sh`) were not kept.

X1, rules that name MCP tools no server provides. `~/.claude/settings.json`:

```json
{"permissions":{"deny":["mcp__aether__aether_memory_add","mcp__aether__*","mcp__aether","mcp__*__aether_memory_add","mcp__cloudfield__memory_add","mcp__aether__memory_add"],"ask":["mcp__cloudfield__status"]}}
```

```sh
claude --version                       # 2.1.335 (Claude Code)
claude -p "say hi" --debug-file out.log   # output: Not logged in · Please run /login ; exit 1
```

Debug log, relevant lines:

```
Applying permission update: Adding 6 deny rule(s) to destination 'userSettings': ["mcp__aether__aether_memory_add","mcp__aether__*","mcp__aether","mcp__*__aether_memory_add","mcp__cloudfield__memory_add","mcp__aether__memory_add"]
Applying permission update: Adding 1 ask rule(s) to destination 'userSettings': ["mcp__cloudfield__status"]
```

`grep -ci "matches no"` on the log prints `0`. Nothing about the rules is
written to the output.

X2, control, to show the check can fire. Settings:
`{"permissions":{"deny":["Bsh","mcp__aether__aether_memory_add(x)"]}}`.
Output of `claude -p "say hi"`:

```
Permission deny rule "Bsh" matches no known tool — check for typos.
These settings entries were skipped; the rest of each source is in effect:
  <home>/.claude/settings.json (permissions.deny): Invalid permission rule "mcp__aether__aether_memory_add(x)" was skipped: MCP rules do not support patterns in parentheses. Use "mcp__aether__aether_memory_add" without parentheses. ...
```

Answer:

- Claude Code 2.1.335 loads all six deny forms in X1 (full tool name, `server__*`,
  bare server, a `mcp__*__tool` glob, and twins for a server and tools that
  do not exist) and one ask rule without a warning or an error; the user
  settings file was loaded at startup and its rules applied as permission
  updates to `userSettings`.
- The "matches no known tool" warning exists and fires for a built-in name
  that is wrong (`Bsh`), but it did not fire for an `mcp__` rule whose server
  is not loaded. So at startup a rule for `mcp__cloudfield__*` beside
  `mcp__aether__*` is not reported as a typo. This is the startup check only,
  in print mode, with no MCP server configured. It does not show what a
  session with the bridge loaded does (A11), and it does not show whether a
  rule blocks a call (A2 to A7).
- A parameter-scoped MCP rule (`mcp__...(x)`) is skipped with a printed
  message that names the file and the rule, as the permissions page says.

## Cases not run

Counts follow the design: Part A has 25 cases (A6 once with two variants,
A13 once with four), Part B has 21. Two Part A cases ran; X1 and X2 are extra
and are not counted.

| Cases | Count | The one thing they need |
| --- | --- | --- |
| A1, A2, A3, A4, A4b, A5, A6, A7, A8, A9, A10, A11, A11b, A12a, A13 (variants a, b) | 15 | a signed-in Claude Code (an agent that evaluates the rules and calls the bridge) on the session server |
| A12b, A18 (and A13 variant c) | 2 (A13c is counted under A13 above) | a signed-in Codex |
| A19 (and A13 variant d) | 1 | a signed-in opencode |
| A20 | 1 | a signed-in Gemini CLI |
| A14, A15 | 2 | a claude.ai account and a self-hosted test edge (A14 also a signed-in Claude Code in the environment terminal) |
| A16, A17 | 2 | a ChatGPT account (developer mode) and a self-hosted test edge; A17 also a second connector in the same accounts |
| B1 to B20 (21 rows with B2b) | 21 | a branch build that serves the new names, which does not exist; decision 8 now keeps the names, so these have no build to wait for |

Part A not run: 23 of 25.

A12a also needs a person at the dashboard (mode switch and "Agent's own
rule"); A15 to A17 need a person in the claude.ai and ChatGPT settings pages.
