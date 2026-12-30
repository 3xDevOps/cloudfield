# Adding an agent or an adapter

An **agent profile** tells Cloudfield how to launch an agent CLI.
An optional **headless adapter** turns structured output into typed
events and reports completed turns. Without one, a non-ACP session can
still record terminal output and diffs.

Read [harnesses.md](../docs/harnesses.md) first for what already ships.

---

## Part 1: the agent profile

Start with a `profiles` entry in `internal/harness/harness.go`. Check
`Profile` for other fields, including capabilities and model arguments.

| Field | What to put there |
| --- | --- |
| `Name` | The value users pass to `--agent`. Match the map key. |
| `TUIArgs` | Argv for the interactive TUI. Use `TaskPlaceholder` (`{task}`) where the prompt goes. |
| `HeadlessArgs` | Argv for the non-interactive mode. Same placeholder. |
| `EnvPassthrough` | Environment variables copied from the server process into session sandboxes when set. Limit these to provider credentials and gateway URLs. |
| `Env` | Fixed environment variables the CLI needs to start at all or to run under Cloudfield, applied after the workspace's own so a workspace cannot break the launch: `claude` sets `IS_SANDBOX=1`, and `DISABLE_AUTOUPDATER=1` because the server updates the CLI. Not for configuration a member chooses. |
| `ACPMode` | The session mode a new Enhanced session starts in: the adapter's mode that acts without asking (`bypassPermissions` for Claude Code). Empty keeps the agent's default. |
| `PermissionEnv` | Defaults that turn the agent's permission prompts off in every launch mode, for an agent with no flag for it. OpenCode's `OPENCODE_CONFIG_CONTENT` is merged key by key with the workspace's value. |
| `CredentialPaths` | Home-relative files or directories holding native login state, strictly below the member's home. Name the login file itself when the CLI keeps it separately from configuration. |
| `InstallPaths` | Home-relative directories the member's `~/.local/bin` launcher links into, outside `~/.local/bin` and `~/.local/lib`; `claude` names `.local/share/claude`, where its native installer puts the versions it links to. Leave empty for an npm install (under `~/.local/lib`) or a single binary in `~/.local/bin`. |
| `UpdateScript` | Optional. The command that updates the CLI in `~/.local/bin` when a session launches ([harnesses.md](../docs/harnesses.md#updates-before-launch)). Make it a cheap no-op when the CLI is current, and update only the program. A launch can start the CLI while the update runs, so swap the new version in atomically. |
| `AccountConfig` | Where the CLI caches the signed-in account. Name the home-relative JSON `File`, its account-specific `Keys`, the `Env` variable and home-relative `Dir` for a separate configuration, and any `Legacy` file the CLI reads first. Claude Code uses `.claude.json`, `CLAUDE_CONFIG_DIR`, `.claude` and `.claude/.config.json`. |
| `LocalRoot` | Home-relative configuration root, the same path on the member's computer and in the member home. `cfd config push` uploads from it, the **Files** editor edits it, and the explicit `profile` CLI commands read it. Empty means the agent has no configuration root. |
| `DenyNames` | Credential/token/keychain names, matched case-insensitively in every path component. `config.roots.credential_names` combines these with shared denials so `cfd config push` leaves them out before reading them. The server and manual profile path enforce the same names; `*.pem`, `.env`, and `.env.*` are always denied. |
| `InstructionArgs`, `InstructionEnv`, `InstructionsFile` | How a non-ACP launch appends the session's [agent instructions](../docs/coordination.md#agent-instructions) to the agent's system prompt. `InstructionArgs` takes `{instructions}` (the raw text) or `{instructions_quoted}` (a JSON-quoted string, for Codex's `-c developer_instructions=`). `InstructionEnv` is for an agent with no flag for it, and makes the agent load a file. Write `{cloudfield}` for the [session directory](../docs/coordination.md), which the launch replaces with `/run/cloudfield`, mounted read-only. Name the file in `InstructionsFile`; with `InstructionEnv` alone it is never written. OpenCode sets `OPENCODE_CONFIG_CONTENT` to `{"instructions":["{cloudfield}/instructions.md"]}` and `InstructionsFile` to `instructions.md`. Copilot loads every `*.instructions.md` in a directory, so it sets `COPILOT_CUSTOM_INSTRUCTIONS_DIRS` to `{cloudfield}` and `InstructionsFile` to `cloudfield.instructions.md`. With neither `InstructionArgs` nor `InstructionEnv`, a nonempty task can carry instructions. |

Rules that are easy to get wrong:

- **Bypass native tool permission prompts in every mode.** Set the
  native flag in `TUIArgs`, `HeadlessArgs`, `ResumeArgs`, `HeadlessResumeArgs`
  and native `ACPArgs` where supported, or use `ACPMode` or `PermissionEnv`.
  Keep these settings for **Ask me** too. That choice leaves eligible ACP
  requests for a person unless [timed approvals](../docs/enhanced-sessions.md#allow-tools-for-a-limited-time)
  or an [automatic approval](../docs/enhanced-sessions.md#always-allow) setting allows them.
  List the new agent’s bypass in
  `TestEveryShippedAgentRunsWithoutPermissionPrompts`.
- **`LocalRoot` names native configuration, not login storage.** OpenCode uses
  `.config/opencode` for configuration and `.local/share/opencode/auth.json`
  for its login. Registry roots are home-relative defaults, not
  environment-expanded paths; native configuration overrides do not relocate
  `cfd config` or manual profile commands.
- **`CredentialPaths` and `DenyNames` are two different lists.** The first says
  where the CLI stores the member's login; the second says what `cfd config push`
  and explicit profile commands must never *upload*. A credential file usually
  appears in both.
- **Review files before upload.** `cfd config push` filters credential
  paths, runtime files and recognized secrets. It skips identical files
  and refuses to replace different content without `--overwrite`.
  The scanner cannot detect every secret.
- **Configuration changes the shared member HOME.** `cfd config push` and
  the **Files** editor write the authenticated member's persistent home,
  visible to that member's active and future sessions. No daemon watches
  `LocalRoot` or automatically synchronizes configuration.
- **Directory size does not truncate uploads.** `cfd config push` sends the
  named files in bounded requests. Runtime and credential policy applies
  before the 64 MiB per-file size check. Excluded directories can be reported as a unit; a larger
  file can be installed or downloaded in the persistent home through
  `cfd terminal`. A failed request reports confirmed and unknown outcomes
  and is not retried automatically.
- **File metadata is limited.** New files get the local permission bits
  (`0644` for zero mode, including Windows); overwrites retain existing remote modes. Symlinks
  are not uploaded.
- **Profile snapshots are optional history, not the HOME.** `cfd config push`
  and Files edits do not create CLI snapshots. A session's snapshot pin records
  provenance, not an isolated writable copy. Manual profile push and rollback
  overlay snapshot files into the same shared HOME; absent paths are not
  deleted, so rollback is not an exact-tree restore.
- **Instructions go in the system prompt.** Use the vendor's documented
  mechanism for appending to it, never one that replaces the built-in
  prompt. Check behavior across compaction. `cloudfield-internal skill`
  fetches assignment details from the session socket.

- **An argv override must stay verbatim.** The scheduler drops the shipped
  instruction and status wiring when a definition replaces a shipped
  agent, because nothing checks that the override is still that CLI.

Then add coverage in `internal/harness/harness_test.go` alongside the existing
table-driven cases, and a row in the tables in
[harnesses.md](../docs/harnesses.md) - a change that makes a doc wrong is not finished
until the doc is fixed.

Check the scheduler's launch plan, including argv, mounts, session
user and instruction and status assets. Run the registry checks for
model support and permission prompts.

---

## Part 2: the adapter

Only worth writing when the agent has a **structured output mode** - a
newline-delimited machine-readable stream, like Claude Code's
`--output-format stream-json`. Adapters only ever see non-ACP headless sessions.

The interface, from `internal/adapter/adapter.go`, is two methods:

```go
type Adapter interface {
    ConsumeLine(line string) []events.Payload
    TakeResult() (string, bool)
}
```

Register a constructor in the `adapters` map keyed by agent name, and the
`Manager` does the rest: it watches the bus for headless sessions entering
`running`, taps the session's PTY output, normalizes it into lines, feeds them to
your adapter, and publishes whatever payloads come back under the session's
workspace and session IDs. After each line it calls `TakeResult`. Return
the completed turn's text once with `true`, or `("", false)` when there is
no new result. A usage limit does not complete a turn.

### The four rules

1. **Never return an error.** There is no error in the signature and that is
   deliberate. A line that does not parse is not a failure - it is ordinary PTY
   output that happened to flow past. Return `nil` and move on.
2. **Expect terminal noise.** Headless sessions still go through a TTY, so output
   arrives with CRLF endings, interleaved escape sequences, and arbitrary chunk
   boundaries. `LineNormalizer` scrubs that before your adapter sees it, but do
   not assume a line is JSON: check the first byte before unmarshalling, the
   way `internal/adapter/claude.go` does.
3. **Stay stateless if you can.** A fresh adapter is constructed per attachment. If
   you must correlate records - a tool result to its call - carry the agent's
   own IDs on the payload (`ToolUseID`) instead of keeping a map.
4. **Summarize, do not transcribe.** `Detail` is a short human-readable line
   for the timeline. The Claude adapter keeps up to 256 bytes on a UTF-8
   boundary and appends `...` when it truncates.

### What to emit

Most adapter output is `events.AgentEventPayload`:

| `Kind` | Meaning | Fields that matter |
| --- | --- | --- |
| `AgentToolCall` | The agent invoked a tool | `Tool`, `ToolUseID`, `Detail` |
| `AgentToolResult` | A tool invocation finished | `ToolUseID`, `IsError` |
| `AgentSubagent` | The agent spawned a subagent | `Tool`, `ToolUseID`, `Detail` |
| `AgentSession` | The agent's own session ID, surfaced on the timeline | `HarnessSessionID` |

Token usage is **not** an agent event: report it as `events.RunCostPayload` so
it reaches the cost rollups and workspace budgets. An agent that reports no
usage leaves its sessions marked unmetered, which `cfd cost` and `cfd budget`
both say out loud.

Emit the native conversation ID in the `HarnessSessionID` field of `events.AgentEventPayload` with kind
`AgentSession`. The manager also passes it to the scheduler, which can
record a valid ID for the current account and use it to resume the
conversation. It is distinct from the Cloudfield session ID.

### Testing

Replay representative streams. `internal/adapter/testdata/` includes:

- `claude_clean.jsonl` and `claude_tty.jsonl` for clean and noisy output.
- `claude_rate_limited.jsonl` and `claude_usage_limit.jsonl` for limits.

Assert payloads and one-shot result delivery without a live agent.
See `TestClaudeTakeResult` and `TestManagerHandsOverTheResultWhileThePTYStaysOpen`.

---

## Where the seam ends

The registry is a map and adapters are one file each, on purpose. If a change
needs a plugin loader, a config file, or a new interface, it is probably not an
adapter change. Keep broader changes aligned with the public architecture and
protocol documentation before building them.
