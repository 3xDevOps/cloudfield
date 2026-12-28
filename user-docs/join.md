# Join your team
If a teammate invited you, use their private link to open the shared project.

You need the GitHub account they invited. Your team runs the server.
Keep the whole link private. It connects you directly to that server.

## Open the dashboard

On your Mac or Linux computer, install the client in your home directory.

```sh
curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh | sh -s -- --client --role none --bin-dir "$HOME/.local/bin"
```

Look for `Nothing else was set up on this machine.` Then start the dashboard.

```sh
"$HOME/.local/bin/cloudfield" gui
```

Keep the terminal open. Check that your browser shows **Sign in with GitHub**.

## Accept the invitation

1. Click **Sign in with GitHub**. Confirm the code with the invited
   account. Check the login Cloudfield shows.
2. Under **Have a link to a server?**, paste the whole link and click
   **Use link**. Check the server marked **Invited** against your invitation.

## Find your project

1. Click **Join**. Look for **Your workspaces**. Each workspace groups
   a repository, its starting branch and your team's tasks.
2. Click **Use** beside your project. Check the name and branch beside
   **In use**, then click **Continue** to set up your agent.

## If you can't join

An unused invitation expires after seven days. Ask for a new link.
If you joined but the project is missing, give the workspace owner your
GitHub login and the project name. Click **Check again** after they grant
access. A viewer can read work. Ask a super admin for **Collaborator**
to start tasks.

[Install on Windows](../docs/install.md#windows-install-script) ·
[Connect your coding agent](harnesses.md) ·
[Invitation errors](../docs/teams.md#invitation-details)
