# Assistant grants and Pause

A member says, per workspace, what their Assistant may do without a card (a grant), sees the workspace's ceiling (the most any grant there may hold), and stops every grant they hold with Pause. There is no dashboard surface in this feature: it is the CLI only.

## Sub-features

- `grant-show` prints the workspace, the member's grant, the ceiling and Pause state with `cloudfield grant show`.
- `grant-set` writes a grant with `cloudfield grant set`; `--expires` takes an RFC3339 time or a duration.
- `grant-revoke` revokes it with `cloudfield grant revoke`.
- `grant-ceiling` prints the workspace ceiling with `cloudfield grant ceiling`; `--set` is for workspace admins.
- `grant-pause` stops and restores every grant with `cloudfield grant pause` and `cloudfield grant resume`.

## How to get to it (user POV)

- Terminal only: `cloudfield grant show|set|revoke|ceiling|pause|resume`. The command takes no host path and no outside address; it calls the server through the same control connection as `cloudfield status`.
- `--workspace` takes a workspace id or name; `show` and `ceiling` default to the only workspace, `set` and `revoke` require it.
- This release grants `observe` and `answer.questions`; any other capability is refused.

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md). No session and no Docker are needed. `<ws>` is `workspace_id` from the launch output or `state.json`.

- **Show.** `$H cli <run> -- cloudfield grant show --workspace <ws>` prints `workspace  <ws>`, `grant      none`, `ceiling    v0 (default) ...` and `pause      off`.
- **Set.** `$H cli <run> -- cloudfield grant set --workspace <ws> --allow answer.questions --expires 72h` prints `grant in <ws>: ...` with the capability and the expiry; `show` then prints the same grant line.
- **Refusal.** `... grant set --workspace <ws> --allow act.launch` exits 1 and prints `cloudfield: rpc error -32602: act.launch is not granted in this release; a grant may hold ...`; the exit code is in `[exit N]` of `cli-transcript.txt`.
- **Ceiling.** `... grant ceiling --workspace <ws>` prints `ceiling in <ws>: ...`.
- **Pause.** `... grant pause` prints `paused since <time>: every grant is stopped until cloudfield grant resume`; `show` then prints `pause      on since ...`; `... grant resume` prints `resumed: your grants apply again` (`not paused` when it was not).
- **Revoke.** `... grant revoke --workspace <ws>` prints `grant in <ws>: ...`; `show` then prints `grant      v2 revoked` (the next version, no capabilities).
- **Proof.** The calls are in `cli-transcript.txt`.

## Gotchas

- Code: `cmd/aether/grant.go` (CLI), `internal/sshd/grant.go` (server methods), `internal/grant/` (decisions). Rules: `docs/assistant.md`, "Grants and Pause".
- `grant set` sends the version it read; a grant changed in between is refused with `the grant is at version N, not M`.
- The server refuses set, revoke, ceiling changes and resume from the assistant or a connector; the CLI is the member's own call.
- The mock agent never exercises a grant: no session acts on it here.
