# Prepare your tools
If you run agents on Cloudfield, install the PostgreSQL client once and check that new sessions can use it.

Your environment is your personal place on the server to install tools.
This example uses the standard Ubuntu image, the starting copy of the
system that Cloudfield gives you.

## Install the client

In the dashboard, open **Environment**. In **its terminal**, run these
commands in order. Stop if either package command reports an error.

```sh
sudo apt-get update
sudo apt-get install -y postgresql-client
psql --version
```

Keep the version printed by `psql` for comparison.

## Save it for new tasks

Saving replaces your previous starting image. It can briefly pause the
terminal. Existing sessions keep their tools.

1. Leave the terminal open. Select **Save environment**. Wait for
   `Saved - new sessions use this environment`.
2. [Start a new session](sessions.md), an agent task with its own
   checkout. Ask the agent to run `psql --version`. Check that the version
   matches yours.

## What carries over?

| Where you put a file | When your sessions see it |
| --- | --- |
| Your shared home directory, including agent logins | As soon as you write it. |
| System directories in **Environment** | New sessions see saved changes. |
| `/tmp` | Saving skips temporary files. |

If installation fails, fix the first package error and repeat the commands
before saving. If a new session cannot find `psql`, check the version
again in **Environment**, [check the save](../docs/environments.md#saved-image-checks)
and start a fresh session.

For a tool that only one project needs, use a
[workspace setup script](../docs/environments.md#workspace-environment).
