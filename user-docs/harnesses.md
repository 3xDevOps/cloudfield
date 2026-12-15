# Connect a coding agent

Start with an agent you already use. Cloudfield runs it on the server.
Even if you’ve signed in on your laptop, you’ll need to sign in on the
server once.

## Pick how you want to work

Open **Agents**. Click **Set up** beside the agent’s name.

- **Enhanced** shows messages and tool calls in the dashboard. Choose
  this for the [Quickstart](quickstart.md).
- **Standard** puts you in the agent’s own terminal. Choose it if you
  rely on commands you usually type there.

You can only choose Enhanced for agents that support it.
[Compare supported agents](../docs/harnesses.md#supported-agents).

## Sign in with Codex

With **Enhanced** selected, click **Install Codex**. When the terminal
opens, click **Copy login command**. Paste the command at the prompt
and press Enter.

```sh
codex login --device-auth
```

Open the printed address in your browser. Check that you’re signed in
to the right account and enter the code there. If the sign-in fails,
check that device code login is allowed in ChatGPT.

Click **Check again**. Look for **Installed**, **Enhanced installed**
and **Login found**. Click **Done**.

Cloudfield found a login file. To check that the account works,
[start a session](sessions.md) and ask the agent to describe the project.

## Who pays for usage?

Your agent provider handles billing. A subscription and an API key can
have different limits. Check which account you’re using before starting
a large task.

[Understand usage](../docs/insights.md#understand-usage)
