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

## Found while writing them, not yet in the plan

Writing the designs turned up points where the plan's text is wrong or
incomplete. The plan was not edited, because it is with the owner; each is
to be applied when the plan is next opened.

From scratch runs in `/tmp` (GNU tar 1.35, `umount`, `renameat2`, `ps`):

- **`umount` under live sessions.** The plan's mount-point steps assume
  `umount` fails while sessions hold files. In a scratch run it succeeded in
  the parent mount namespace while a child namespace held a file through a
  bind mount. Cases M1 and M2 decide what that does to the by-hand steps.
- **Restoring only the documented backup list.** The plan's restore steps
  fail for an archive that holds only the list `docs/install.md` gives:
  `tar` stops with `Cannot mkdir: File exists` on the dangling link. Case F2.
- **A backup taken after the move by the old paths** stores the `aether.db`
  link, not the database. The plan's "What breaks" for backup scripts must
  say so. Case F2.
- **Process name.** A process started through a link shows the link's name,
  so `ps` shows `cloudfield-serv` only once `ExecStart` names
  `cloudfield-server`. Decision 5's sentence "under either" is true for
  option (b) but not for a host whose unit still runs `aether-server`.
- **Micro VM cases reach one systemd version only.** Session VMs need a
  kernel newer than the stock ones of the distributions that carry systemd
  249 and 252 (not checked here), so "a VM woken after the move on all
  three versions" cannot be run as the plan lists it.

From public documentation read on 2026-12-03 (to be confirmed by the run):

- **Deny rules in bypass mode.** Claude Code's documentation says deny rules
  block in every mode, `bypassPermissions` included. The plan lists this as
  not known; if the run confirms it, the plan's protection has what it
  rests on.
- **Ask rules under Always allow.** An ask rule still prompts, and a run
  with Always allow answers that prompt with allow, so an ask rule stops
  nothing there, before or after the rename.
- **A third rule form.** A claude.ai connector reaches Claude Code as
  `mcp__claude_ai_<server>__<tool>`. The plan's by-hand step and release
  notes give two forms and must give this one too.
- **Always allow is not in `v0.10.0`.** Part A of the MCP trial therefore
  targets `v0.11.0-nightly.5`; the cases marked for `v0.10.0` give the same
  answer on stable.
