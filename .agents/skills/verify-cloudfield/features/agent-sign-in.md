# Agent sign-in

A member signs an agent in from the dashboard's sign-in dialog, or from the CLI. Claude Code can keep added logins, further sign-ins stored on the server beside the default one in the member's home; an added login's sign-in runs in a container of its own and ends as a subscription login, a Console login billed per use, or nothing added. The instance's Claude Code is a stand-in, `stand-ins/claude`, that writes made-up logins in the shape the server reads.

## Sub-features

- `sign-in-add` adds a login that ends as a subscription (`sub-`) or Console (`console-`) login, from **Agents**, **Add login** or from `cloudfield agent login claude --as <name>`.
- `sign-in-refused` ends with a Console API key saved (`apikey-`) or nothing saved (`none-`): the server adds nothing and says why.
- `sign-in-again` signs an added login in again in place, from its row on **Agents**: the login keeps its id, name and place.
- `sign-in-default` signs the default login in from **Agents**, **Sign in** on the Claude Code row, in a new tab of the Environment terminal.
- `sign-in-cancel` ends a running sign-in with **Cancel sign-in** or `agent.login.cancel`; `agent.login.list` shows `sign_in` until it ends.
- `sign-in-return` closes the dialog on a running sign-in and returns to it from **Agents**.

## How to get to it (user POV)

- **Agents**, **Add login**: dialog "Add a Claude Code login" with steps Name, Sign in, Done. **Name** is a textbox, **Use for shares** a switch, **Start sign-in** starts it. The Sign in step shows the link the stand-in printed with **Open sign-in page** and **Copy link**, the textbox **Paste code** with **Send**, and **Cancel sign-in** and **Close**. **Done** shows the login's facts and its **Automatic** and **Use for shares** switches.
- **Agents**, **Sign in again to `<login>`** on an added login's row: dialog "Sign in to `<login>` again" with steps Sign in, Done and **Start sign-in**; it ends "Signed in again".
- **Agents**, **Sign in to Claude Code** on the agent's row: dialog "Sign in to Claude Code" that runs `claude auth login` in a new Environment terminal tab named `login-claude-<6 characters>`. Done reads "Login found" or the login's facts.
- A running sign-in shows on **Agents** as "Sign-in for `<login>` is still running" with **Return to the sign-in** and **Cancel sign-in**.
- The launch dialog's **Login** field, **Add login…**, opens the same dialog and picks the new login. A signed-out login or agent shows **Sign in to `<login>` again** or **Sign in again** in the launch dialog, the signed-out band and a failed session. The stand-in has no way to sign a login out, so report these entry points `unreached(...)`.
- Terminal: `cloudfield agent login claude --as <name>` opens the sign-in on a terminal, prints a `https://claude.ai/oauth/authorize?...` link and the prompt `Paste code here if prompted > `, and ends with `added login <name>: ...` or `cloudfield: rpc error -32603: <reason>`. Without a terminal it only prints the command to run.
- Gateway: `agent.login.list`, `agent.login.cancel` and the other `agent.login.*` methods, as `POST /api/v1/<method>` (a drive's `rpc`).

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md). `launch` installs the stand-in as `~/.local/bin/claude` in the member's home, so Claude Code counts as installed. Added logins need no session and no mock agent. The dashboard's gateway is `cloudfield gui`, which serves the terminal socket the dialog needs.

- **Pick the ending by the pasted code.** The word before the first `-` picks it, the rest names the account (`sub-alice` is `alice@example.com`, organisation `Test Org`); a second sign-in on the same account is refused as already added, so give each a new name after the dash. `sub-` writes `.credentials.json` and `.claude.json` (plan `max`); `console-` writes the Anthropic profile files and `.claude.json`; `apikey-` writes `.claude.json` with `primaryApiKey`; any other code, `none-` included, writes nothing, prints `Login failed: that code was not accepted.` and exits 1.
- **Add from the dashboard.** In **Agents**, choose **Add login**, type a name in **Name**, choose **Start sign-in**, type the code in **Paste code** and choose **Send**. `sub-alice` ends "Added `<name>`" with the login's kind and plan, `alice@example.com` and `Test Org`. `console-bob` ends "Added `<name>`" with the **Billed per use** badge and **Use for shares** off. Check each from a second view (below).
- **Refusals in the dashboard.** `apikey-carol` ends "Not added: `<name>`" with the server's message, `the sign-in saved an Anthropic Console API key, which Cloudfield does not keep as an added login: ...; nothing was added`. `none-dave` ends "Not added: `<name>`" with `the sign-in ended before Claude Code saved a login; nothing was added`. Both show **Close**, and **Start again** where trying again can succeed. `agent.login.list` has no new login.
- **Sign in again in place.** Add `work` with `sub-alice`, then choose **Sign in again to work** on its row and **Start sign-in**, and send `sub-alice` again: "Signed in again: work", and the login keeps its id (`login_id` in `agent.login.list` is unchanged) and its place. Sending `sub-erin` instead (another account) ends "Not signed in again: work" with `this sign-in is erin@example.com in organisation Test Org, not alice@example.com in organisation Test Org, the account your login "work" holds, so it was not signed in again; add it as a new login`; the login's files are unchanged.
- **The default login.** Choose **Sign in to Claude Code** on the Claude Code row, send `sub-frank` in **Paste code**. The dialog runs the command in an Environment terminal tab `login-claude-<suffix>` and ends "Login found" or the facts of the default login; check `rpc('agent.list')` for `login_found` on `claude` and `rpc('agent.login.list', { agent: 'claude' })` for the `default` login. Only the `sub-` ending was planned for the default login; the other codes' effect on `login_found` is not checked here.
- **Cancel and return.** Start a sign-in and leave it at the prompt. **Cancel sign-in** ends it ("Cancelling…", then the dialog closes) and `agent.login.list` has no `sign_in`. Or choose **Close**: the dialog says "Close keeps it running" and **Agents** then shows "Sign-in for `<login>` is still running"; **Return to the sign-in** reopens the terminal, also after a reload.
- **CLI.** `$H cli <run> --send sub-alice -- cloudfield agent login claude --as work` runs on a terminal and types `sub-alice` and Enter at the first prompt ending in `> `. It ends `added login work: subscription, plan max, alice@example.com, organisation Test Org`; `console-bob` ends `console, bob@example.com, organisation Test Org, billed per use` and `Use for shares is off, because ...`. `apikey-carol` and `none-dave` end `rpc error -32603: ...` and exit 1 with the messages above.
- **Second view.** `rpc('agent.login.list', { agent: 'claude' })` answers `logins` with `kind`, `plan`, `email`, `organization_name`, `per_use`, `shared`, `automatic`, `problem` per login (`default` first), and `sign_in` (`login_id`, `name`, `ends_at`) while one runs. A refused sign-in adds no login.
- **Cancel from the CLI.** Start `$H cli <run> --pty -- cloudfield agent login claude --as work` in the background and leave it at the prompt; `rpc('agent.login.list', { agent: 'claude' })` has `sign_in`; `rpc('agent.login.cancel', { agent: 'claude', login_id: <sign_in.login_id> })` answers `{}` after about 5 s; the list has no `sign_in`, and the waiting CLI ends `rpc error -32603: the sign-in was cancelled; nothing was added`.
- **Proof.** Shoot the dialog at each step and the **Agents** page after it, desktop and phone; the CLI calls are in `cli-transcript.txt`; the list after each ending and the cancel steps are in the drives' `steps.log`.

## Gotchas

- `cli` runs `cloudfield agent` only for `login` and `logins`, and only with `--pty` or `--send` is it on a terminal (through `script`); `--send` types once, at the first output ending in `> `.
- The stand-in proves what the server and the dashboard do with the files, not Claude Code. It cannot show how a real `claude auth login` behaves: whether it exits on Ctrl-C (the default login's **Cancel sign-in** sends Ctrl-C to the tab), whether it echoes the pasted code, or which exit codes it returns when nothing is saved. It writes no real Console account record, so what Claude Code records for a real Console account is not shown. No real sign-in, browser or Anthropic account is involved, and session VMs are not exercised: the instance's sessions run in containers.
- The stand-in writes its files in place because a login's files are bind-mounted into the sign-in container; a rename over them fails.
- The sign-in container runs the instance's `busybox:1.36`, so the stand-in is POSIX `sh` using only busybox tools.
