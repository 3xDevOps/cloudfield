# Start your first Cloudfield session

Paste into your coding agent (optional)

```text
Install Cloudfield for me: follow
https://cloudfield.ai/install.md
Stop for sudo, storage, packages,
sign-ins and the private claim link.
```

## Before you start

- Ubuntu 24.04 server (x86-64), 8 GB RAM, sudo, curl and hardware virtualization (KVM). VMs need nested virtualization.
- Windows, Mac or Linux with a browser.
- GitHub account, repository with a nonempty `README.md` and [your coding agent](../user-docs/harnesses.md).

## 1. Install the server

On the Ubuntu server (local or SSH), run

```sh
curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh | sh -s -- --vm-server
```

Use an empty spare disk (16 GiB minimum) for XFS. Without an eligible disk, the installer offers an XFS file for testing (46 GiB free).

Scans can take minutes and skip nonempty disks.

If asked, approve with `yes`. Enter stops installation.

1. **Storage**. Check name and size. **Formatting erases the disk.**
2. **Missing packages**. Installation starts Docker.

After `Done: the server is running.`, run

```sh
sudo cloudfield-server edge status
```

Repeat until `connection` starts with `connected since`.

## 2. Install the client on your computer

**Mac or Linux** (terminal with curl):

```sh
curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install-app.sh | sh
```

**Windows** (PowerShell):

```powershell
Invoke-WebRequest -UseBasicParsing -Uri https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.ps1 -OutFile "$env:TEMP\cloudfield-install.ps1"
```

Review the file, then run it.

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File "$env:TEMP\cloudfield-install.ps1"
```

## 3. Connect to the server

If Cloudfield didn’t open, start it from your applications or the Windows Start menu.

Click **Sign in with GitHub** in both dashboard and browser. Enter the dashboard code. Click **Continue**, then **Confirm sign-in** if the codes match.

On the server, run

```sh
sudo cloudfield-server edge claim-code
```

**Keep this link private.** Whoever uses it first owns the server. Expired after 30 minutes? Rerun the command.

Paste it into **Have a link to a server?** Click **Use link**, then **Claim**.

## 4. Start a session

Agents can use your GitHub account. Click **Add GitHub repository**, **Connect GitHub**, then **Copy code and open GitHub**. Enter the code and authorize GitHub CLI.

Select your repository. Click **Review repository**, then **Use repository** if **Revision** matches your commit.

Choose your agent. Select **Set up**, then **Standard**. Install and sign in. Click **Check**, then **Done** when shown. Click **Continue**.

Under **First session**, select your agent. Paste into **Task** and click **Launch**.

> Read README.md and quote its first line. Change nothing.

Check the quoted line.

[Add another server](../user-docs/install.md#add-another-server) · [Troubleshoot](../user-docs/failure-handling.md)
