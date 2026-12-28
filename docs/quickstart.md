# Start your first Cloudfield session

Paste into your coding agent (optional)

```text
Install Cloudfield for me: follow
https://cloudfield.ai/install.md
Stop for sudo, storage, packages,
sign-ins and the private claim link.
```

Install the server on each machine running sessions and the client on your computer.

## Before you start

- Ubuntu 24.04 server (x86-64), 8 GB RAM, sudo, curl and hardware virtualization (KVM). VMs need nested virtualization.
- Mac or Linux, curl and a browser.
- GitHub account, repository with a nonempty `README.md` and [your coding agent](../user-docs/harnesses.md).

## 1. Install the server

In a server terminal (local or SSH), run

```sh
curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh | sh -s -- --vm-server
```

XFS keeps Cloudfield sandboxes small and fast to start. We recommend an empty spare disk for real servers (16 GiB minimum). The installer asks whether to format it. Without one, it offers to create one XFS file (46 GiB free) for testing.

Scans can take minutes. Nonempty disks are skipped.

If asked, approve with `yes`. Enter stops installation.

1. **Storage**. Check name and size. **Formatting erases the disk.**
2. **Missing packages**. Installation starts Docker.

After `Done: the server is running.`, run

```sh
sudo cloudfield-server edge status
```

Repeat until `connection` starts with `connected since`.

## 2. Install the client on your computer

```sh
curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh | sh -s -- --client --role none --bin-dir "$HOME/.local/bin"
"$HOME/.local/bin/cloudfield" gui
```

Leave it open.

## 3. Connect to the server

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

Choose your agent. Select **Set up**, then **Standard**. Install and sign in. Use **Check**, then **Done** when shown. Back on the list, click **Continue**.

Under **First session**, select it. Paste into **Task** and click **Launch**.

> Read README.md and quote its first line. Change nothing.

Check the quoted line.

[Add another server](../user-docs/install.md#add-another-server) · [Troubleshoot](../user-docs/failure-handling.md)
