# Install Cloudfield with the user

Set up one new server, connect the user's computer and start a session. Stop after the first reply.

Ask which machine runs sessions, which is the client and which coding agent the user wants. Confirm they have a GitHub repository with a nonempty `README.md`. Stop if the server already holds Cloudfield data.

Run commands only with permission on the named machine. Stop on a failed check. Give the user the failed step and a redacted error. Never request, view or store passwords, codes or claim links. Leave private steps to the user in a terminal or browser you cannot see.

## 1. Install the server

Use the server terminal or an SSH connection the user approves. If you cannot reach the server, give the user the checks to run there. Never ask for their SSH key.

```sh
uname -rm
cat /etc/os-release
ls -l /dev/kvm
free -h
df -h /var/lib
command -v sudo
command -v curl
```

Check for Ubuntu 24.04, `x86_64`, Linux 6.8 or newer, a KVM device and both commands. Check the `Mem:` total against the server’s 8 GB minimum. If the OS reports slightly less, confirm the provisioned RAM with the user. Cloud VMs need nested virtualization.

**Stop for sudo.** Ask the user to run this in an interactive server terminal. Never supply answers or add storage flags.

```sh
curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh | sh -s -- --vm-server
```

**Stop for storage.** Only the user can approve the choice. Device names and sizes vary. The scan can take minutes. The installer skips disks containing data.

- `Format /dev/sdb (128 GiB) for Cloudfield? [y/N]` is an example. Formatting erases the whole disk. Have the user verify the name and capacity of an empty spare disk (at least 16 GiB).
- `Reserve 100 GiB in /var/lib/cloudfield.xfs for Cloudfield? [y/N]` is an example. This creates one XFS file. The filesystem containing `/var/lib` needs at least 46 GiB free. The installer reserves up to 100 GiB and leaves at least 30 GiB free.
- If the data directory already uses XFS with reflink, expect no storage prompt.

**Stop for packages.** If packages are missing, the installer lists them and asks this before preparing the disk.

```text
Install the missing packages and start Docker for Cloudfield? [y/N]
```

Wait for each question. The installer discards early answers. At each prompt, the user types `yes` only if they agree. Pressing Enter alone or typing `no` stops installation without a fallback. Do not retry or choose another disk. After a refusal, expect `Run the installer again when you are ready to set up storage.`

Require `Done: the server is running.` A successful exit alone is insufficient.

- If the installer reports an already running server, stop. Do not restart it.
- If it says `Without a terminal`, have the user open an interactive terminal. Do not substitute unattended storage options.
- If it says the release `does not support --vm-server here`, stop. Do not switch to a different installation method.

**Stop for sudo.** Ask the user to run this privately on the server.

```sh
sudo cloudfield-server edge status
```

Continue only when the user confirms that `connection` begins with `connected since`. Do not ask for the full output.

## 2. Client

On the user's computer, run

```sh
uname -s
command -v curl
```

Continue only if the first command prints `Darwin` or `Linux` and the second finds `curl`. Install and check the client on that computer.

```sh
curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh | sh -s -- --client --role none --bin-dir "$HOME/.local/bin"
"$HOME/.local/bin/cloudfield" version
```

Check for a version and a successful exit. Ask the user to open the dashboard in a separate terminal and leave it running.

```sh
"$HOME/.local/bin/cloudfield" gui
```

## 3. Connection

**Stop for sign-in.** Ask the user to click **Sign in with GitHub** on the dashboard, review the terms in the browser and click **Sign in with GitHub** there. Have them enter the dashboard code and click **Continue**, then **Confirm sign-in** only if the codes match. Wait for the user to confirm they see **Your servers**.

**Stop for the claim link.** The first person to use it owns the server. Have the user run this privately on the server. Never run it yourself or view the output.

```sh
sudo cloudfield-server edge claim-code
```

The link expires after 30 minutes. If it expires before the server is claimed, have the user rerun the command privately. Ask the user to paste the link directly into **Have a link to a server?** in their dashboard, then click **Use link** and **Claim**. Ask them to check the connection in a second client terminal.

```sh
"$HOME/.local/bin/cloudfield" status
```

Continue only when they confirm a server version beside `server` and their role beside `member`. Stop if the member is marked `pending`.

## 4. First session

**Stop for GitHub access.** Explain that connecting GitHub lets agents use the user's account. Have them choose **Add GitHub repository**, **Connect GitHub**, then **Copy code and open GitHub**. They enter the code and authorize GitHub CLI privately.

Have them select their test repository and click **Review repository**. Stop if **Revision** differs from the expected GitHub commit. Otherwise have them click **Use repository**.

**Stop for agent sign-in.** Have the user choose their agent, click **Set up** and choose **Standard**. Have them follow the installation instructions and sign in privately. Use **Check** and then **Done** when shown. Wait for the agent list to reappear. Have them click **Continue**. If they see **Skip for now**, stop and check whether the agent installed.

In **First session**, have them select the same agent, paste the following into **Task** and click **Launch**.

> Read README.md and quote its first line. Change nothing.

Ask the user whether the reply matches the first line. Report success only if they confirm. Otherwise report where the attempt stopped.
