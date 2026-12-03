# Trial designs

The plan puts a trial first for two migrations whose steps did not converge
in review ("Two migrations that need a trial before their steps are
approved"). These are the designs of those trials, down to commands, so the
first pull request of each can start once the owner approves. Neither was
run. Nothing here changes the plan.

| File | Trial | Cases |
| --- | --- | --- |
| [01-systemd-harness.md](01-systemd-harness.md) | The server host move: what runs against `v0.10.0` with no new code | 22 |
| [02-mcp-deny-rules.md](02-mcp-deny-rules.md) | The MCP rename and deny rules: Part A runs today, Part B needs a branch build | 24 + 20 |

The nine corrections found while writing these designs were applied to the
plan on 2026-12-03.
