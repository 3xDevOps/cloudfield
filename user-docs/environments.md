# Prepare your tools

Your environment is a personal place on the server to install tools.
You can save it so every new session starts with those tools ready.

This example installs the PostgreSQL client on Cloudfield’s standard
Ubuntu environment. It gives you the `psql` command without running a
database server.

## Install the client

Open **Environment** in the dashboard. Run these commands in its terminal.

```sh
sudo apt-get update
sudo apt-get install -y postgresql-client
psql --version
```

Look for the PostgreSQL version. If installation failed, read the first
package error before saving anything.

## Save it for new tasks

Click **Save environment**. Wait for `Saved - new sessions use this environment`.
The terminal may pause while Cloudfield saves a copy on your server.

[Start a new session](sessions.md). Ask the agent to run `psql --version`
and compare the result with yours. Sessions that were already running
keep their original tools.

## What carries over?

- Files under your home directory, including agent sign-ins, are available
  to your sessions without saving.
- System packages reach new sessions after you save. A save replaces
  your previous starting point.
- Files in `/tmp` are temporary. Saving skips them.

If only one project needs a tool, consider a
[workspace setup script](../docs/environments.md#workspace-environment)
instead. It runs when you start tasks in that project.
