# Start your first Cloudfield session

Already use a coding agent? Paste this into it.

```text
Install Cloudfield for me: follow
https://cloudfield.ai/install.md
Stop for sudo, disk choices,
sign-ins and the private claim link.
```

Install the Cloudfield server on each machine that runs sessions and the Cloudfield client on your computer.

## Before you start

- Server with Ubuntu 24.04 (x86-64), 8 GB RAM, sudo, curl and hardware virtualization (KVM). Cloud VMs need nested virtualization.
- Mac or Linux, curl and a browser.
- GitHub account, repository with a nonempty `README.md` and [your coding agent](../user-docs/harnesses.md).

## 1. Install the server

```sh
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --vm-server
```

Cloudfield’s sandboxes use XFS to start fast and stay small. For a real server, we recommend an empty spare disk (16 GiB minimum). When the installer asks whether to format it, check its name and size because **formatting erases the disk**. Without a spare, the installer offers to create one XFS file (46 GiB free), which works the same for trying Cloudfield.

On XFS with reflink, there’s no storage prompt. Wait for each prompt. Type `yes` to approve storage or missing packages. Enter alone stops installation. Cloudfield starts Docker.

Wait for `Done: the server is running.`

```sh
sudo cloudfield-server edge status
```

Repeat until `connection` starts with `connected since`.

## 2. Install the client on your computer

```sh
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --client --role none --bin-dir "$HOME/.local/bin"
"$HOME/.local/bin/cloudfield" gui
```

Keep it open.

## 3. Connect to the server

Click **Sign in with GitHub**. Enter the dashboard code in your browser. Click **Continue**, then **Confirm sign-in** if the codes match.

On the server, run

```sh
sudo cloudfield-server edge claim-code
```

**Keep the link private.** Whoever uses it first owns the server. Paste it into **Have a link to a server?** Click **Use link**, then **Claim**.

## 4. Start a session

Agents can use your connected GitHub account. Click **Add GitHub repository**, **Connect GitHub**, then **Copy code and open GitHub**. Enter the code and authorize GitHub CLI.

Select your repository → **Review repository**. If **Revision** matches your commit, click **Use repository**.

Choose your agent. Click **Set up**, install it, sign in and click **Continue**.

Under **First session**, select it. Paste this into **Task** and click **Launch**.

> Read README.md and quote its first line. Change nothing.

Check the reply against your README.

[Add another server](../user-docs/install.md#add-another-server) · [Troubleshoot](../user-docs/failure-handling.md)
