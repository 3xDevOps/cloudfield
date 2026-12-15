# Quickstart

Run Cloudfield on Linux. Ask Codex to add a link to your README for a new teammate. Review the edit in your browser.

**Invited by a teammate?** Start with [Join your team](join.md).

## Before you start

- A fresh Linux server (x64 or arm64) with sudo, systemd, Docker Engine running, Git and `ssh-keygen`. Allow at least 2.5 GiB of available memory and 6 GiB of free disk, plus room for Docker images.
- A Mac or Linux computer with a browser. Both machines need `curl` and either `sha256sum` or `shasum`.
- A GitHub test project with a `README.md` and some code.
- Codex access with device code login enabled in ChatGPT.

These steps cover v0.10.0. The first download can take a few minutes. [Trouble connecting?](failure-handling.md)

## 1. Start Cloudfield on the server

Run this on the server.

```sh
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --role server
```

Accept the SSH address and data directory. Answer **no** to Tailscale if asked. Both machines connect out to Cloudfield’s relay.

Choose **2** to require device approval. Claiming the server approves your computer. Press Enter at **Write it**. Answer **no** to Docker inside sessions.

**Keep the claim link private.** Whoever uses it first owns the server.

Start the service. Its name is still `aether-server`.

```sh
sudo systemctl daemon-reload && sudo systemctl enable --now aether-server
sudo cloudfield-server edge status
```

Look for `connected since` on the `connection` line. If it says `disconnected since`, check the reason there and retry the status command.

## 2. Connect from your computer

Open a new terminal **on your computer**. The second command opens the dashboard in your browser. Leave the terminal running.

```sh
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --client --role none --bin-dir "$HOME/.local/bin"
"$HOME/.local/bin/cloudfield" gui
```

1. Choose **Cloudfield relay** → **Sign in with GitHub**. Confirm the code in your browser.
2. Paste the whole claim link into **Claim or invite link**. Click **Claim and link**.
3. When you see **Connected**, click **Continue**.

Link expired after 30 minutes? Run `sudo cloudfield-server edge claim-code` on the server.

## 3. Pick a repository

Click **Add GitHub repository** → **Connect GitHub** → **Copy code and open GitHub**. Enter the code and authorize GitHub CLI. Your first sign-in identified you. This one lets your agents access repositories through your GitHub account.

Choose your test project. Check the branch and **Publish changes to**. Importing doesn’t push changes.

Click **Review repository**. If **Revision** matches the commit you want on GitHub, click **Use repository**.

Your **workspace** groups this repository, its starting branch and your tasks.

## 4. Sign in to Codex

Beside **Codex**, click **Set up**. Choose **Enhanced** so you can chat with Codex in the dashboard. Click **Install Codex**.

Click **Copy login command**. Paste `codex login --device-auth` into the terminal **inside the dashboard** and press Enter. Open the address it prints and enter the code.

Click **Check again**. Look for **Installed**, **Enhanced installed** and **Login found**. Click **Done**, then **Continue**.

## 5. Ask for one edit

A **session** gives Codex its own branch on the server. In **First session**, choose **Codex** and **Enhanced**. Paste this into **Task** and click **Launch**.

> Add one bullet at the end of README.md. Link to a source file a new teammate should read first. In one sentence, explain what they’ll learn there. Use a relative link. Change nothing else. Don’t commit or push.

## 6. Review the change

If **Mark complete?** appears, choose **Review later**. Open **Changes**. Is `README.md` the only file that changed? In **Files**, open the file the link points to. Does the file do what Codex says?

Want more detail? In **Changes**, hover over the added line and click **+**. Write “Name one function I should look at and say why.” Click **Comment**, then **Send to agent**. Check the revised line.

Keep the session open. To share your reviewed edit, follow [Review and publish](review.md).
