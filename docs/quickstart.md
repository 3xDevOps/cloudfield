# Start your first Cloudfield session

> **Does your team already have a Cloudfield server installation?** Skip this guide and [join your team](../user-docs/join.md).

If you prefer to set up Cloudfield with your coding agent, paste this into it (optional)

```text
Install Cloudfield for me: follow
https://cloudfield.ai/install.md
Stop for sudo, storage, packages,
sign-ins and the private claim link.
```

## Before you start
- You need:
    - A generic Linux server (x86-64, Linux 6.8 or newer, Ubuntu/Debian preferred, >32GB RAM recommended), sudo, curl and hardware virtualization (KVM), XFS filesystem preferred. Installing inside virtual machines will require nested virtualization.
    - Your computer, which will be used to control agents running on your remote Cloudfield server. Windows, Mac or Linux are all supported.
    - GitHub account, a repository with at least 1 commit to run agents against, and [your coding agent(s)](../user-docs/harnesses.md) that will run on Cloudfield.

## 1. Install the server

On the remote server (local or SSH), run the installer

```sh
curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh | sh -s -- --server
```

Use an empty spare disk (16 GiB minimum, >200GB recommended) to set up the XFS filesystem. If your filesystem is not XFS, the installer will install everything within a contained XFS file instead (46 GiB free).

Scans can take minutes and skip nonempty disks.

If asked with the following, approve with `yes`. Enter stops installation.

- **Storage**. Check name and size. **Formatting erases the disk.**
- **Missing packages**. Installation starts Docker.

After `Done: the server is running.`, run

```sh
sudo cloudfield-server edge status
```

Repeat until `connection` starts with `connected since`.

## 2. Install the client ADE on your computer

**Mac or Linux** (terminal with curl):

```sh
curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install-app.sh | sh
```

**Windows** (PowerShell):

```powershell
powershell -ExecutionPolicy Bypass -c "irm https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.ps1 | iex"
```

## 3. Connect to the server

If Cloudfield didn’t open, start it from your applications or the Windows Start menu.

Click **Sign in with GitHub** in both dashboard and browser. Enter the dashboard code. Click **Continue**, then **Confirm sign-in** if the codes match. Your GitHub account is used to route the private connection between your server and your client.

On the remote server, run

```sh
sudo cloudfield-server edge claim-code
```

**Keep this link private.** Whoever uses it first owns the server. Expired after 30 minutes? Rerun the command.

Paste it into **Have a link to a server?** Click **Use link**, then **Claim**.

## 4. Start a session

Agents will use your GitHub CLI to work on the repositories of your choosing. Click **Add GitHub repository**, **Connect GitHub**, then **Copy code and open GitHub**. Enter the code and authorize GitHub CLI, which is installed in your home VM by default.

Select your repository. Click **Review repository**, then **Use repository** if **Revision** matches your commit.

Choose your agent. For most agents, you have the option to choose between **Standard** mode and **Enhanced (ACP)** mode.
- Standard mode runs your agents using their CLI/TUI. The native terminal experience.
- Enhanced mode uses the Agent Client Protocol (ACP) to run your agents in a feature-rich chat interface. **We suggest using Enhanced ACP mode over native CLI as ACP has the most compatibility with our multiplayer and cross-sandbox coordination features.**

Install and sign in. For some agents, simply log into the agent's CLI as you normally would in a local terminal to save agent credentials in the home VM.

Under **First session**, select your agent. Give it any task, and click **Launch**. That's it!

[Add another server](../user-docs/install.md#add-another-server) · [Troubleshoot](../user-docs/failure-handling.md)
