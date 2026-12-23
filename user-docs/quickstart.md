# Quickstart

Run Cloudfield on Linux, with each agent in its own virtual machine. Ask Codex for one README edit and review it in your browser.

**Invited by a teammate?** Start with [Join your team](join.md).

## Before you start

- A fresh x64 server with Ubuntu Server 24.04, sudo, Git, `ssh-keygen` and [Docker Engine](https://docs.docker.com/engine/install/ubuntu/) running, not the snap. A cloud server needs nested virtualization. Allow 8 GB of memory and 20 GiB of free disk.
- A Mac or Linux computer with a browser. Both machines need `curl`.
- A GitHub test project with a `README.md` and some code.
- Codex access with device code login enabled in ChatGPT.

Check the server for virtualization.

```sh
ls /dev/kvm && uname -rm
```

Look for `/dev/kvm`, a kernel from 6.8 to 6.14 and `x86_64`. Anything else? [Fix that first](failure-handling.md#virtual-machines-wont-start).

These steps cover v0.10.0.

## 1. Start Cloudfield on the server

Run this on the server.

```sh
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --role server
```

Accept the SSH address and data directory. Answer **no** to Tailscale if asked. Choose **2** to require device approval. Press Enter at **Write it**. Answer **no** to Docker inside sessions. Virtual machines include it.

**Keep the claim link private.** Whoever uses it first owns the server.

Skip the steps setup prints. Turn on virtual machines.

```sh
sudo cloudfield-server config set session-runtime vm
sudo cloudfield-server vm install
```

Wait for the `installing Cloud Hypervisor` line to end with `done in`. If it stops with an error, [look it up](failure-handling.md#virtual-machines-wont-start).

Start the service.

```sh
sudo systemctl daemon-reload && sudo systemctl enable aether-server
sudo systemctl restart aether-server
sudo cloudfield-server edge status
```

Look for `connected since`. On `never connected`, run the last command again. If it says `disconnected since`, read the reason.

## 2. Connect from your computer

Run this **on your computer**. It opens the dashboard in your browser. Leave the terminal running.

```sh
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --client --role none --bin-dir "$HOME/.local/bin"
"$HOME/.local/bin/cloudfield" gui
```

1. Choose **Cloudfield relay** → **Sign in with GitHub**. Confirm the code in your browser.
2. Paste the whole claim link into **Claim or invite link**. Click **Claim and link**.
3. When you see **Connected**, click **Continue**.

Link expired after 30 minutes? Run `sudo cloudfield-server edge claim-code` on the server.

## 3. Pick a repository

Click **Add GitHub repository** → **Connect GitHub** → **Copy code and open GitHub**. Enter the code and authorize GitHub CLI. This lets your agents use your GitHub account.

Choose your test project. Check the branch and **Publish changes to**.

Click **Review repository**. If **Revision** matches the commit you want on GitHub, click **Use repository**.

## 4. Sign in to Codex

Beside **Codex**, click **Set up**. Choose **Enhanced** to chat with Codex in the dashboard. Click **Install Codex**.

Click **Copy login command**. Paste it into the terminal **inside the dashboard** and press Enter. Open the address it prints and enter the code.

Click **Check again**. Look for **Installed**, **Enhanced installed** and **Login found**. Click **Done**, then **Continue**.

## 5. Ask for one edit

A **session** gives Codex its own virtual machine and branch. In **First session**, choose **Codex** and **Enhanced**. Paste this into **Task** and click **Launch**.

> Add one bullet at the end of README.md. Link to a source file a new teammate should read first. In one sentence, explain what they’ll learn there. Use a relative link. Change nothing else. Don’t commit or push.

## 6. Review the change

If **Mark complete?** appears, choose **Review later**. Open **Changes**. Is `README.md` the only file that changed? In **Files**, open the file the link points to. Does the file do what Codex says?

In **Changes**, hover over the added line and click **+**. Write “Name one function to look at and why.” Click **Comment**, then **Send to agent**. Check the revised line.

Keep the session open. To share your reviewed edit, follow [Review and publish](review.md).
