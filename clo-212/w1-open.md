# W1 status and open points

Pull request #2784, draft. Last pushed head `5ee4dac8f`. Updated 2026-12-16 06:20Z.

This file states the rules W1 adds and the steps left before it is marked
ready. Detail that does not belong in a public file goes to the liaison by
message.

## Rules added since the last push (local, not pushed yet)

With `assistant-sandbox` on:

1. Every thread Codex starts in the Assistant's container runs under the
   same settings as the conversation. Each start writes them to
   `/etc/codex/config.toml` and `/etc/codex/requirements.toml`, a read-only
   mount only the server writes. With the option off both files are removed.
2. Every model request of the Assistant runs on the session's model with the
   session's options. The server titles each new session itself
   (`Cloudfield Assistant`) before its first prompt: over ACP for Codex, in
   the session's stored record for Claude Code.
3. Codex's question tool is off.
4. A Codex request lists only Cloudfield's tools, `tool_search` and Codex's
   three MCP resource reads. Cloudfield's bridge serves no resources.
5. No analytics request leaves the container.

Server options:

6. The server refuses to start with `assistant-wake` and `assistant-memory`
   both on: `assistant-wake and assistant-memory cannot both be on yet: set
   assistant-wake=false or assistant-memory=false`.

7. The server refuses to start with `assistant-wake` and `assistant-actions`
   both on: `assistant-wake and assistant-actions cannot both be on yet: set
   assistant-wake=false or assistant-actions=false`. Test
   `TestServerRefusesWakeWithActions`. Removed in W2 once that pair has run.
8. A sandboxed Codex model is written to the catalog with no experimental
   tools. `TestIntegrationAssistantCodexCodeModeReachesOnlyCloudfield` runs
   on four pinned models, one per tool shape.
9. The session title is in the part of the record the adapter reads, the
   record must be a regular file, and a turn the Assistant starts on its own
   is titled like a conversation. A restored Codex session is titled again.
10. `my_memory.write`, `my_memory.retire` and `assistant.present` leave an
    audit row, written before the call and finished after, through the same
    wrapper as remember and forget. The row holds no written text. Test
    `TestTheServicesOwnWritesAreAudited`, one subtest per method.

Merged with main through #2804. Migrations follow main's last. Daily
actions' 49 tool-socket methods are in W1's level table; the door refuses
all of them in a turn the Assistant starts on its own, and that turn's tool
list holds no action behind `assistant-actions`
(`TestAssistantSetOffersNothingBehindActions`).

Merged with main through M1 (#2748): M1's five tool-socket methods are in
W1's level table; a turn the Assistant starts on its own has no rule for
them and loads no `MEMORY.md`.

## Tests

| Test | State |
|---|---|
| `TestIntegrationAssistantTurnHasOnlyCloudfieldTools` (claude, codex) | pass 3 of 3, `-race` |
| `TestIntegrationAssistantEveryModelRequestKeepsTheRules` (claude, codex) | pass 3 of 3, `-race` |
| `TestIntegrationWakeTurnHasNoShellTool` | pass 3 of 3, `-race` |
| `TestIntegrationAssistantCodexRunsNoCommand` | pass 3 of 3, `-race` |
| `TestServerRefusesWakeWithMemory` | pass |
| `TestAOneOffLoadsNoMemoryFile` | pass |
| Codex on its default model: exact set its `exec` reaches, each built-in asserted to do nothing, one Cloudfield read that works | being written |
| Bridge serves no resources and no resource templates | being written |
| Claude Code: every request on the session's model | being written with rule 2 |

Each "none contains" check over model requests first requires one decoded
request that carries the turn's prompt.

These tests need `AETHER_ACP_IMAGE`. The workflow change that names them for
the merge queue is with the liaison as a patch.

## Rulings recorded

- Claude Code title: written by the server into the session's stored
  record; one sentence in the docs on the test that guards it.
- Codex's three MCP resource reads: accepted by exact name with the
  no-resources tests.
- Default-model test: required before ready.
- W2 requirements that block `assistant-wake` and `assistant-memory` being
  on together, each with a named test, to be written into `design-w.md`:
  memory writes go through W1's audit wrapper (first in W2); memory tools
  use W1's level resolver; the memory flush runs when W1 replaces a
  conversation. The last of them removes rule 6.

## Open

- `TestAssistantWriteCallsHaveAuditRows` calls the server's method handlers
  directly. The Assistant service, not those handlers, answers the three
  methods of rule 10, as it answers remember and forget, so the test leaves
  all five to `TestTheServicesOwnWritesAreAudited`. Making the first test
  cover them needs server handlers for them, a routing change. Liaison to
  rule.

- The list of methods a self-started turn is offered includes the two
  memory reads, which the door has no rule for. The Codex reader of the
  merge decides whether the list or the test that fills it changes.

## Steps left, in order

1. Default-model, resource and Claude Code title tests pass.
2. Lead reads the "runs no command" test.
3. Opus security pass on the sandbox changes.
4. Merge main (done through #2804; re-check before ready).
5. Codex reader on the merge resolution: placements, options off equals
   main, no assertion lost.
6. `AETHER_ACP_IMAGE` and agents-image tests on the final head; counts to
   the liaison.
7. One push, `CI gate` green, ready, queue.

No time estimate until step 1 passes.
