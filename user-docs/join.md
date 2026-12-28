# Join your team

Use the private invitation link your teammate sent you. You need the
client on your computer and the **GitHub account** they invited. Your team
already runs the server.

## Open the dashboard

On a Mac or Linux computer, run these commands in a terminal. Keep it
open while you work in the browser.

```sh
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --client --role none --bin-dir "$HOME/.local/bin"
"$HOME/.local/bin/cloudfield" gui
```

On Windows, [install the desktop app](../docs/install.md#windows-install-script)
and open it.

## Accept the invitation

1. Click **Sign in with GitHub**. Confirm the code using the account your
   teammate invited.
2. Paste the entire link into **Have a link to a server?** and click
   **Use link**.
3. Beside the server marked **Invited**, click **Join**.

## Find your project

A **workspace** groups a repository, its starting branch and the tasks
people run there. Under **Your workspaces**, click **Use** beside your
project, then **Continue**.

Missing the project? Send the admin its name and your GitHub login.
Ask for access to that workspace. A viewer can read work. To start a
task, ask for the collaborator role.

Ready to try an edit? [Choose your agent](../docs/quickstart.md#4-start-a-session)
and follow the remaining steps with a project your team uses for practice.
