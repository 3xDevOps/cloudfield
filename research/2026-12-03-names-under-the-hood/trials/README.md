# Trials

The plan puts a trial first for two migrations whose steps did not converge
in review ("Two migrations that need a trial before their steps are
approved"), and a third for the CLI binary swap. These are the designs of
those trials, down to commands, and the results of the runs so far.

| Trial | Design | State | Results |
| --- | --- | --- | --- |
| The server host move against `v0.10.0` (22 cases) | [01-systemd-harness.md](01-systemd-harness.md) | Ran 2026-12-03 on systemd 249, 252 and 255; no case sent decision 2 to (c); the results contradict the plan's server-host steps, whose corrections are written with the harness (server-host PR 4). Guest preservation in V1 and V3 is unverified. Not run: Sysbox on 252, V cases on 249 and 252, the dashboard Relaunch, parts of M5 and F2, and every case that needs new code | [results-01-systemd.md](results-01-systemd.md), scripts in [scripts-01/](scripts-01/) |
| The MCP rename and deny rules (25 + 21 cases) | [02-mcp-deny-rules.md](02-mcp-deny-rules.md) | Decision 8 keeps the names; A0.1 and A0.2 ran 2026-12-03 as evidence, plus two no-login checks of how Claude Code loads rules. The other 23 Part A cases and Part B are not run | [results-02-mcp.md](results-02-mcp.md) |
| The CLI binary swap, rows CLI-2 and CLI-3 (10 cases) | [03-cli-swap.md](03-cli-swap.md) | Design stub, not run; the rows wait for it | - |

The nine corrections found while writing the designs were applied to the
plan on 2026-12-03. The pull request that added the results applied those
outside the server host (the laptop daemon move);
the server-host corrections are written with the harness, not on paper
review (decision of 2026-12-03). The results replace host names,
addresses, run and resource ids, and key material with placeholders such as
`<host>`, `<run>`, `<group>` and `<key A>`.
