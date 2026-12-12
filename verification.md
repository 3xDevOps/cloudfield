# Cloudfield permission prompts · private verification

The verification used the real Cloudfield CLI, gateway, server, dashboard and Docker sessions at [`e97fe591e`](https://github.com/3xDevOps/cloudfield/commit/e97fe591e01844fdfb22d80c1b574bd7764ff134). The [before pictures](proof/before-settings-desktop.png) use [`c99c11f69`](https://github.com/3xDevOps/cloudfield/commit/c99c11f69bb8aac870a40586f2e47ae2ae081b8a) on main. Both runs used `verify-cloudfield` with two made-up members, Alice (shown as admin) and Bob.

A scripted ACP mock stood in for the Claude Code adapter and oh-my-pi. A shell stand-in for Claude Code recorded whether it received the native bypass flag in Standard and direct Background. No vendor service or real account participated. The mock reports simulated tool results, including `npm test`. The sudo request went through Cloudfield’s real Default-tier approval flow inside the test container.

## Enhanced in the dashboard

Some headers show “Reply with exactly the word pong…” because the [mock session list](https://github.com/3xDevOps/cloudfield/blob/e97fe591e01844fdfb22d80c1b574bd7764ff134/internal/acphost/acpmock/fixtures/claude.json#L457) supplies a fixed title. Details shows the launch task. The driver matched each session by the ID returned from launch.

The browser drove New session in dark mode at 1280 × 720 and 412 × 839. After each launch the driver checked the session record against the selected account and compared the visible response with Needs you.

| New session | Input | Observed result at both widths | Desktop | Phone |
| --- | --- | --- | --- | --- |
| Alice, unchanged default | `ask permission` | `permission: allow` without a click. No pending tool request. | [Result](proof/allow-desktop.png) | [Result](proof/allow-phone.png) |
| Bob using Alice’s shared account | `ask permission` | Same one-time answer without a click. The session attributed the default to Bob as launcher. | [Result](proof/shared-desktop.png) | [Result](proof/shared-phone.png) |
| Bob on the same account, **Ask me** for this session | `ask permission` | A permission card waited. Selecting **Reject** returned `permission: reject`. | [Card](proof/shared-ask-desktop.png) | [Card](proof/shared-ask-phone.png) |
| Alice, **Answer tool requests automatically** off, then reload | `ask permission` | The saved setting was `ask`. A permission card waited. **Reject** returned `permission: reject`. | [Card](proof/ask-desktop.png) | [Card](proof/ask-phone.png) |
| Alice, unchanged default, Default tier | `run sudo id -u 2>&1` | Cloudfield waited for a person. **Deny** returned “denied this command”. | [Request](proof/sudo-desktop.png) · [Denied](proof/denied-desktop.png) | [Request](proof/sudo-phone.png) · [Denied](proof/denied-phone.png) |

On the phone, Bob launched **after** Alice saved Ask. Alice’s account was still shared. Bob got his own automatic default until he chose Ask for the next session.

In an extra desktop check, the driver scrolled the permission card with the mouse wheel and checked that [the full scope of both choices](proof/scrolled-desktop.png) was visible before rejecting the request.

### Session record excerpts

The driver summarized the following fields from `run.get`. Here `own` compares the account and launching member, `allow` records the source of the automatic answer setting and `off` records a session override.

```text
desktop own  {"mode": "acp", "policy": "allow", "allow": "default", "own": true, "permission": "default"}
desktop shared  {"mode": "acp", "policy": "allow", "allow": "default", "own": false, "permission": "default"}
desktop shared-ask  {"mode": "acp", "policy": "ask", "off": "session", "own": false, "permission": "default"}
desktop ask  {"mode": "acp", "policy": "ask", "own": true, "permission": "default"}
phone own  {"mode": "acp", "policy": "allow", "allow": "default", "own": true, "permission": "default"}
phone shared  {"mode": "acp", "policy": "allow", "allow": "default", "own": false, "permission": "default"}
phone shared-ask  {"mode": "acp", "policy": "ask", "off": "session", "own": false, "permission": "default"}
phone ask  {"mode": "acp", "policy": "ask", "own": true, "permission": "default"}

```

## Standard and direct Background

Each launch omitted the permission option. The driver read the argument receipt from the stand-in’s `mock-launch.txt` in each new checkout using `files.read`. An earlier Standard run produced an empty terminal log. Reading the receipt checks the flag independently of log capture.

```text
$ cloudfield session "Review the invoice example in standard" --agent claude --mode standard --no-wait
session run-2527j7k1d2 running
run.get  mode=tui  prompt_policy=allow
files.read  Scripted mock Standard, native bypass flag --dangerously-skip-permissions

$ cloudfield session "Review the invoice example in background" --agent claude --mode background --no-wait
session run-17q430fpdw running
run.get  mode=headless  prompt_policy=allow
files.read  Scripted mock Background, native bypass flag --dangerously-skip-permissions

$ cloudfield session "Review the invoice example in standard" --agent claude --mode standard --no-wait
session run-yeww2nefw5 running
run.get  mode=tui  prompt_policy=ask
files.read  Scripted mock Standard, native bypass flag --dangerously-skip-permissions

$ cloudfield session "Review the invoice example in background" --agent claude --mode background --no-wait
session run-7az51ej5g0 running
run.get  mode=headless  prompt_policy=ask
files.read  Scripted mock Background, native bypass flag --dangerously-skip-permissions

```

## Background with an adapter

The first run completed with no human answer. After Alice saved Ask, the second run appeared in Needs you until the driver chose Reject through the CLI. These CLI excerpts restore shell quoting and replace the disposable request ID with `<request>`.

```text
$ cloudfield session "Round invoice totals to cents and keep the tests passing." --agent omp --mode background --no-wait
session run-kqdm8yadvr running
run.get  mode=headless  acp=true  prompt_policy=allow
$ cloudfield logs run-kqdm8yadvr
tool completed: npm test (exit 0)
request answered: npm test

$ cloudfield session "Round invoice totals to cents and keep the tests passing." --agent omp --mode background --no-wait
session run-9xaxfmvb70 running
run.get  mode=headless  acp=true  prompt_policy=ask
$ cloudfield sessions run-9xaxfmvb70
status     Needs you
pending    permission <request>
run-9xaxfmvb70 permission <request>: npm test
$ cloudfield answer run-9xaxfmvb70 <request> reject
session run-9xaxfmvb70 permission <request>: answered reject (Reject)
$ cloudfield logs run-9xaxfmvb70
tool failed: npm test
request answered: npm test
assistant: The edit is in, but the tests were not run.

```

## Scope

The browser exercised a deliberately selected shared account. Account fallback in both directions was checked separately by `TestRunAutoAllowDefaultCoversSharedAccountsAndFallback`. The browser did not simulate a vendor outage. The launch matrix in the pull request describes other agents from source and focused tests.
