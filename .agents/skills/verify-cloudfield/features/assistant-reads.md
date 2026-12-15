# Assistant reads through a scripted Assistant

A member asks the Assistant something, and it calls Cloudfield tools on their behalf through its bridge (`cloudfield-server mcp --assistant`) and its tool socket. Here no model picks the calls. The scripted `acp-mock --assistant` runs each `call` and `raw` line of a prompt, so a proof exercises the bridge, the socket's gates, cards and server handlers with no agent sign-in.

## Sub-features

- `assistant-call` calls a bridge tool: `call <tool> <json>`.
- `assistant-raw` calls the tool socket directly, as an agent with a shell can: `raw <method> <json>`.
- `assistant-card` is a call that waits for its card, which is decided in the dashboard.

## How to get to it (user POV)

- The dashboard's Assistant panel: type a prompt and send it.
- In a drive, `rpc('assistant.prompt', { text, idempotency_key })` (`AssistantPromptParams`, `internal/protocol/assistant.go`) sends the same prompt, as setup only. `rpc('assistant.history', {})` is the second view of the reply.

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md), launched with `$H launch --scripted-assistant` (add `--second-member` for bob). The launch prints `assistant claude is the scripted acp-mock --assistant (AETHER_FAKE_ASSISTANT)`.
- The Assistant's agent is `claude`. No sign-in is asked for: the server skips the adapter install and the sign-in checks for it.

- **Call a tool.** The prompt `call aether_list_workspaces {}` replies `call aether_list_workspaces: ok`, then one line per content block: `- text: <text, at most 2 KiB>`, or `- image: <MIME type> <bytes> bytes sha256 <hex>`. A tool that answers with an error replies `call <tool>: error` and its blocks.
- **Call the socket.** `raw workspace.get {"workspace_id":"<ws>"}` replies `raw workspace.get: ok` and the result JSON, cut to 2 KiB. A method the Assistant may not call replies `raw <method>: error: method not found: <method>; allowed methods: ...`.
- **Several lines.** A prompt may hold several `call` and `raw` lines. They run in order, and the reply holds one block per line. Lines that start with neither word are ignored. A prompt with no such line gets the mock's usual replies (README.md, "The mock agent").
- **A card.** A call whose method needs the member's approval waits until its card is approved or declined in the dashboard, then replies with the result or the refusal.
- **Proof.** The reply text is in the Assistant panel and in `assistant.history`. Each `call` is also sent as a tool call titled `mcp__aether__<tool>`.

## Gotchas

- Code: `internal/acphost/acpmock/assistant.go` (the script), `internal/scheduler/assistant_host.go` (`AETHER_FAKE_ASSISTANT`), `cfv.ts` `launch`/`stack` (the copy into `<run>/data/assistant/<member-id>/install/claude/node_modules/.bin/`).
- Every turn ends by stopping the adapter, and the next one resumes the conversation in a new process. The scripted Assistant starts the bridge again on `session/new`, `session/resume` and `session/load`, so a tool call works in every turn.
- `raw` dials the socket named after `--socket` in the bridge's arguments, else `/run/aether-assistant/assistant.sock`, which is the assistant container's own.
- Side questions (`claude-agent-acp --cli`) are not served by this setup: only `acp-mock` is copied into the install.
- Not yet driven on an instance: the bridge, socket and reply format are covered by `go test ./internal/acphost/acpmock/` (`TestScriptedAssistant*`), and the switch by `TestFakeAssistantNeedsTheTestVariable` in `internal/scheduler`.
