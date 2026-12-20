# Join your team

Use the private invitation link your teammate sent you. You only need the
client on your computer. Your team already runs the server.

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

1. In **Connect**, choose **Cloudfield relay**.
2. Paste the entire link into **Have an invitation or claim link?** and
   click **Open link**.
3. Click **Sign in with GitHub**. Confirm the code using the account your
   teammate invited. Check the server and account, then click **Join**.
4. If the page asks for device approval, leave it open. Ask the admin to
   check your device in **Needs you**. The page retries automatically.
5. When you see **Connected**, click **Continue**.

## Find your project

A **workspace** groups a repository, its starting branch and the tasks
people run there. Under **Your workspaces**, click **Use** beside your
project, then **Continue**.

Missing the project? Send the admin its name and your GitHub login.
Ask for access to that workspace. A viewer can read work. To start a
task, ask for the collaborator role.

Ready to try an edit? [Sign in to Codex](quickstart.md#4-sign-in-to-codex)
and follow the remaining steps with a project your team uses for practice.
