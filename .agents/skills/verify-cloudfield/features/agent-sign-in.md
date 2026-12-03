# Agent sign-in

A member adds a login of Claude Code (a second sign-in kept on the server, beside the default one in their home) by signing in inside a container of its own. The sign-in ends as a subscription login, a Console login billed per use, or nothing added. The instance's Claude Code is a stand-in, `stand-ins/claude`, that writes made-up logins in the shape the server reads.

## Sub-features

- `sign-in-add` adds a login that ends as a subscription (`sub-`) or Console (`console-`) login, from `cloudfield agent login claude --as <name>`.
- `sign-in-refused` ends with a Console API key saved (`apikey-`) or nothing saved (`none-`): the server adds nothing and says why.
- `sign-in-cancel` ends a running sign-in with `agent.login.cancel`; `agent.login.list` shows `sign_in` until it ends.
- Dashboard: pull request 4 adds the dialog; this file gains its entry points then.

## How to get to it (user POV)

- Terminal: `cloudfield agent login claude --as <name>` opens the sign-in on a terminal, prints a `https://claude.ai/oauth/authorize?...` link and the prompt `Paste code here if prompted > `, and ends with `added login <name>: ...` or `cloudfield: rpc error -32603: <reason>`. Without a terminal it only prints the command to run.
- Gateway: `agent.login.list`, `agent.login.cancel` and the other `agent.login.*` methods, as `POST /api/v1/<method>` (a drive's `rpc`).

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md). `launch` installs the stand-in as `~/.local/bin/claude` in the member's home, so Claude Code counts as installed. Added logins need no session and no mock agent.

- **Pick the ending by the pasted code.** The word before the first `-` picks it, the rest names the account (`sub-alice` is `alice@example.com`, organisation `Test Org`); a second sign-in on the same account is refused as already added, so give each a new name after the dash. `sub-` writes `.credentials.json` and `.claude.json` (plan `max`); `console-` writes the Anthropic profile files and `.claude.json`; `apikey-` writes `.claude.json` with `primaryApiKey`; any other code writes nothing, prints `Login failed: that code was not accepted.` and exits 1 (the real command's behaviour is unknown).
- **Add from the CLI.** `$H cli <run> --send sub-alice -- cloudfield agent login claude --as work` runs on a terminal and types `sub-alice` and Enter at the first prompt ending in `> `. It ends `added login work: subscription, plan max, alice@example.com, organisation Test Org`; `console-bob` ends `console, bob@example.com, organisation Test Org, billed per use` and `Use for shares is off, because ...`.
- **Refusals.** `apikey-carol` ends `rpc error -32603: the sign-in saved an Anthropic Console API key, which Cloudfield does not keep as an added login: ...; nothing was added`, `none-dave` ends `rpc error -32603: the sign-in ended before Claude Code saved a login; nothing was added`. Both exit 1.
- **Second view.** `rpc('agent.login.list', { agent: 'claude' })` answers `logins` with `kind`, `plan`, `email`, `organization_name`, `per_use`, `shared`, `automatic`, `problem` per login (`default` first), and `sign_in` (`login_id`, `name`, `ends_at`) while one runs. A refused sign-in adds no login.
- **Cancel.** Start `$H cli <run> --pty -- cloudfield agent login claude --as work` in the background and leave it at the prompt; `rpc('agent.login.list', { agent: 'claude' })` has `sign_in`; `rpc('agent.login.cancel', { agent: 'claude', login_id: <sign_in.login_id> })` answers `{}` after about 5 s; the list has no `sign_in`, and the waiting CLI ends `rpc error -32603: the sign-in was cancelled; nothing was added`.
- **Proof.** The CLI calls are in `cli-transcript.txt`; the list after each ending and the cancel steps are in the drives' `steps.log`.

## Gotchas

- `cli` runs `cloudfield agent` only for `login` and `logins`, and only with `--pty` or `--send` is it on a terminal (through `script`); `--send` types once, at the first output ending in `> `.
- The stand-in proves what the server does with the files, not Claude Code: whether the real `claude auth login` exits on Ctrl-C, echoes the pasted code or exits non-zero with nothing saved is not known, and no real sign-in, browser or Anthropic account is involved.
- The stand-in writes its files in place because a login's files are bind-mounted into the sign-in container; a rename over them fails.
- The sign-in container runs the instance's `busybox:1.36`, so the stand-in is POSIX `sh` using only busybox tools.
