# Connect a coding agent

Start with an agent you already use. Cloudfield runs it on the server.
Even if you’ve signed in on your laptop, you’ll need to sign in on the
server once.

## Pick how you want to work

Open **Agents**. Click **Set up** beside the agent’s name.

- **Enhanced** shows messages and tool calls in the dashboard. Choose
  this for the [Quickstart](../docs/quickstart.md).
- **Standard** puts you in the agent’s own terminal. Choose it if you
  rely on commands you usually type there.

You can only choose Enhanced for agents that support it.
[Compare supported agents](../docs/harnesses.md#supported-agents).

## Sign in with Codex

With **Enhanced** selected, click **Install Codex**. Then click
**ChatGPT device code** → **Start device sign-in**.

Open the printed address in your browser. Check that you’re signed in
to the right account and enter the code there. If the sign-in fails,
check that device code login is allowed in ChatGPT.

Click **Done**. Look for **Installed**, **Enhanced installed** and
**Login found**. Click **Done** again.

Cloudfield found a login file. To check that the account works,
[start a session](sessions.md) and ask the agent to describe the project.

## Who pays for usage?

Sign in with your own provider account. Your provider handles billing.
A subscription and an API key can have different limits. Check which login
you’re using before starting a large task. If you hit a limit, Cloudfield
doesn’t automatically switch logins. A teammate who can steer your session
can incur charges on your account.

[Understand usage](../docs/insights.md#understand-usage)
