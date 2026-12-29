# Assistant grants and Pause

A member says, per workspace, what their Assistant may do without a card (a grant), sees the workspace's ceiling (the most any grant there may hold), and stops every grant they hold with Pause. This recipe uses the CLI. Assistant settings can show grants.

## Sub-features

- `grant-show` prints the workspace, the member's grant, the ceiling and Pause state with `cloudfield grant show`.
- `grant-set` writes a grant with `cloudfield grant set`; `--expires` takes an RFC3339 time or a duration.
- `grant-revoke` revokes it with `cloudfield grant revoke`.
- `grant-ceiling` prints the workspace ceiling with `cloudfield grant ceiling`; `--set` is for workspace admins.
- `grant-pause` stops and restores every grant with `cloudfield grant pause` and `cloudfield grant resume`.
- `adopt` brings a session handed to the member under their grants with `cloudfield adopt <session-id>`.

## How to get to it (user POV)

- Terminal: `cloudfield grant show|set|revoke|ceiling|pause|resume` and `cloudfield adopt <session-id>`. The command takes no host path and no outside address; it calls the server through the same control connection as `cloudfield status`.
- `--workspace` takes a workspace id or name; `show` and `ceiling` default to the only workspace, `set` and `revoke` require it.
- This release grants `observe` and `answer.questions`; any other capability is refused.

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md). Launch needs Docker. Only adoption needs a session. `<ws>` is the ID printed for `project` at launch (`workspace.id` in `state.json`).

- **Show.** `$H cli <run> -- cloudfield grant show --workspace <ws>` prints `workspace  <ws>`, `grant      none`, `ceiling    v0 (default) ...` and `my pause   off`.
- **Set.** `$H cli <run> -- cloudfield grant set --workspace <ws> --allow answer.questions --expires 72h` prints `grant in <ws>: ...` with the capability and the expiry; `show` then prints the same grant description after `grant`.
- **Refusal.** `... grant set --workspace <ws> --allow act.launch` exits 1 and prints `cloudfield: rpc error -32602: act.launch is not granted in this release; a grant may hold ...`; the exit code is in `[exit N]` of `cli-transcript.txt`.
- **Ceiling.** `... grant ceiling --workspace <ws>` prints `ceiling in <ws>: ...`.
- **Pause.** `... grant pause` prints `paused since <time>: every grant is stopped until cloudfield grant resume`; `show` then prints `my pause   on since ...`; `... grant resume` prints `resumed: your grants apply again` (`not paused` when it was not).
- **Revoke.** `... grant revoke --workspace <ws>` prints `grant in <ws>: ...`; `show` then prints `grant      v2 revoked` (the next version, no capabilities).
- **Adopt.** Needs a run launched with `--second-member` and a session of alice's. In a drive script, `rpc('run.handoff', { run_id, to_member_id: bob.member_id })` gives it to bob. `$H cli <run> --as bob -- cloudfield adopt <run-id>` then prints `session <run-id> adopted: your grants now reach it`. `... --as alice -- cloudfield adopt <run-id>` on the same session exits 1 with `run.adopt: session <run-id> is not yours; only its owner can adopt it`. Only the owner adopts, so the handoff must come first. `--second-member` makes bob, and `rpc` reaches `run.handoff` (SKILL.md).
- **Proof.** The calls are in `cli-transcript.txt`.

## Gotchas

- Code: `cmd/cloudfield/grant.go` (CLI), `internal/sshd/grant.go` (server methods), `internal/grant/` (decisions). Rules: `docs/assistant.md`, "Grants and Pause".
- `grant set` sends the version it read; a grant changed in between is refused with `the grant is at version N, not M`.
- Set, ceiling changes and resume require the member's own call. Connectors cannot revoke. With `assistant-actions` enabled the Assistant can revoke the version shown on an approved card.
- The mock agent never exercises a grant: no session acts on it here.
