# Quickstart

Run Cloudfield on Linux, with each agent in its own virtual machine. Ask Codex for one README edit and review it.

**Invited by a teammate?** Start with [Join your team](join.md).

## Before you start

- A **GitHub account**. You and every teammate sign in with one.
- An x64 server with Ubuntu Server 24.04, sudo, Git, `ssh-keygen` and [Docker Engine](https://docs.docker.com/engine/install/ubuntu/) running, not the snap. 8 GB of memory. A cloud server needs nested virtualization.
- An **empty disk** in that server for XFS, 100 GB or more. [Only one disk?](../docs/install.md#make-the-data-disk)
- A Mac or Linux computer with a browser. Both machines need `curl`.
- A GitHub test project with a `README.md` and some code.
- Codex access with device code login enabled in ChatGPT.

Check the server for virtualization.

```sh
ls /dev/kvm && uname -rm
```

Look for `/dev/kvm`, a kernel of 6.8 or newer and `x86_64`. Anything else? [Fix that first](failure-handling.md#virtual-machines-wont-start).

These steps cover v0.11.0.

## Prepare the data disk

On the server, find the empty disk with `lsblk -f`: no partitions under it, nothing under `FSTYPE`. Put its name in place of `sdX`. **This erases the disk.**

```sh
DISK=/dev/sdX
sudo apt-get install -y xfsprogs &&
sudo mkfs.xfs "$DISK" &&
sudo mkdir -p /var/lib/cloudfield &&
echo "UUID=$(sudo blkid -s UUID -o value "$DISK") /var/lib/cloudfield xfs defaults 0 0" | sudo tee -a /etc/fstab &&
sudo systemctl daemon-reload &&
sudo mount /var/lib/cloudfield &&
sudo chmod 700 /var/lib/cloudfield
```

Run `findmnt /var/lib/cloudfield`. Go on when it says `xfs`.

## 1. Start Cloudfield on the server

```sh
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --server --role none
sudo cloudfield-server install --session-runtime vm
```

Look for `Done: the server is set up`. If it stops with an error, [look it up](failure-handling.md#virtual-machines-wont-start). Start the service.

```sh
sudo systemctl daemon-reload && sudo systemctl enable --now cloudfield-server
sudo cloudfield-server edge status
```

Look for `connected since`. On `never connected`, run the last command again. Then print your claim link.

```sh
sudo cloudfield-server edge claim-code
```

**Keep the link private.** Whoever uses it first owns the server.

## 2. Connect from your computer

Run this **on your computer**. It opens the dashboard. Leave the terminal running.

```sh
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --client --role none --bin-dir "$HOME/.local/bin"
"$HOME/.local/bin/cloudfield" gui
```

1. Click **Sign in with GitHub**. Confirm the code in your browser.
2. Paste the whole claim link into **Have a link to a server?** and click **Use link**.
3. Beside **Your new server**, click **Claim**.

The link lasts 30 minutes. To get a new one, run the last server command again.

## 3. Pick a repository

Click **Add GitHub repository** → **Connect GitHub** → **Copy code and open GitHub**. Enter the code and authorize GitHub CLI. This lets your agents use your GitHub account.

Choose your test project. Check the branch and **Publish changes to**.

Click **Review repository**. If **Revision** matches the commit you want on GitHub, click **Use repository**.

## 4. Sign in to Codex

Beside **Codex**, click **Set up**. Choose **Enhanced** to chat with Codex in the dashboard. Click **Install Codex**.

Click **ChatGPT device code** → **Start device sign-in**. Open the address it prints and enter the code.

Click **Done**. Look for **Installed**, **Enhanced installed** and **Login found**. Click **Done** again, then **Continue**.

## 5. Ask for one edit

A **session** gives Codex its own virtual machine and branch. In **First session**, choose **Codex** and **Enhanced**. Paste this into **Task** and click **Launch**.

> Add one bullet at the end of README.md. Link to a source file a new teammate should read first. In one sentence, explain what they’ll learn there. Use a relative link. Change nothing else. Don’t commit or push.

## 6. Review the change

When you see **Finished**, choose **Review later**. Open **Changes**. Is `README.md` the only file that changed? In **Files**, open the file the link points to. Does the file do what Codex says?

In **Changes**, hover over the added line and click **+**. Write “Name one function to look at and why.” Click **Comment**, then **Send to agent**. Check the revised line.

Keep the session open. To share your reviewed edit, follow [Review and publish](review.md).
