# Connect a coding agent
Choose the coding agent you use and sign in so it can run sessions on your server.

Cloudfield includes setup for Antigravity CLI, Claude Code, Codex, Cursor CLI, Gemini CLI, GitHub Copilot CLI, oh-my-pi, OpenCode and pi. You can also [add your own agent](../docs/harnesses.md#custom-and-unlisted-agents).

## Pick how you want to work

1. In **Set up an agent**, choose your agent and click **Set up**. After onboarding, open **Agents** to do this.
2. Pick **Standard** to use the agent’s terminal. **Enhanced**, where available, shows messages and tool calls in the dashboard.
3. Click the button labeled **Install** followed by your agent’s name. Wait for **Installed**.

## Sign in on the server

1. Follow the sign-in instructions on the setup screen. A login on your laptop doesn’t sign you in on the server.
2. Complete the provider’s prompts yourself. Keep sign-in codes and keys private.
3. If you signed in but setup doesn’t show it, click **Check again**. Then click **Done**. Back on the agent list, click **Continue** during setup.
4. [Start a session](sessions.md). Ask your agent to quote the first line of your README. Compare its reply with the file.

If the agent won’t start, [check its sign-in steps](../docs/harnesses.md#supported-agents) and [look up the error](failure-handling.md#your-agent-wont-start).

## Who pays for usage?

Sign in with your own provider account. Your provider handles billing.
A subscription and an API key can have different limits. Check which login
you’re using before starting a large task. If you hit a limit, Cloudfield
doesn’t automatically switch logins. A teammate who can steer your session
can incur charges on your account.

[Understand usage](../docs/insights.md#understand-usage)
