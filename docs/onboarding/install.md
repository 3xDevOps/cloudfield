# Install Cloudfield with the user

Use the role in the user's prompt. If it is unclear, ask first, “Were
you invited to a server, are you connecting to one you already use, or
are you setting up your own?”

- **Invited or already a member** · Follow [client setup and onboarding](onboard.md)
  and stop reading this page. Skip server installation and owner claim.
- **Existing server** · If already claimed, resume
  [onboarding](onboard.md). If still unclaimed,
  go straight to **Connection** below.
- **New server** · Confirm which computer runs sessions and which one
  the user works on. Check that the user controls the server. If it holds
  Cloudfield data, stop. Do not reinstall or reset it.

Run commands only with permission on the intended machine. At each
**User** step, explain what the user must do privately and wait for
confirmation. Never request, view or save passwords, codes or private links.
Stop on a failed check. Report the exact error with private details removed.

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

**User** · Run this in an interactive server terminal. Never supply answers or add storage flags.

```sh
curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh | sh -s -- --vm-server
```

**User** · Only the user can approve the choice. Device names and sizes vary. The scan can take minutes. The installer skips disks containing data.

- `Format /dev/sdb (128 GiB) for Cloudfield? [y/N]` is an example. Formatting erases the whole disk. Require explicit confirmation naming the empty spare disk and its capacity (at least 16 GiB). Stop if the disk is temporary, in use or uncertain. Never choose it for the user.
- `Reserve 100 GiB in /var/lib/cloudfield.xfs for Cloudfield? [y/N]` is an example. This creates one XFS file. The filesystem containing `/var/lib` needs at least 46 GiB free. The installer reserves up to 100 GiB and leaves at least 30 GiB free.
- If the data directory already uses XFS with reflink, expect no storage prompt.

**User** · If packages are missing, the installer lists them and asks this before preparing the disk.

```text
Install the missing packages and start Docker for Cloudfield? [y/N]
```

Wait for each question. The installer discards early answers. At each prompt, the user types `yes` only if they agree. Pressing Enter alone or typing `no` stops installation without a fallback. Do not retry or choose another disk. After a refusal, expect `Run the installer again when you are ready to set up storage.`

Require `Done: the server is running.` A successful exit alone is insufficient.

- If the installer reports an already running server, stop. Do not restart it.
- If it says `Without a terminal`, have the user open an interactive terminal. Do not substitute unattended storage options.
- If it says the release `does not support --vm-server here`, stop. Do not switch to a different installation method.

**User** · Run this privately on the server.

```sh
sudo cloudfield-server edge status
```

Continue only when the user confirms that `connection` begins with `connected since`. Do not ask for the full output.

## 2. Connection

Follow [Check the client](onboard.md#1-check-the-client)
on the user's computer. Use the verified executable for each command.

**User** · Open the app or run `cloudfield gui` in a separate private
terminal and leave it running. Keep its output out of chat. If the
dashboard already shows another server, choose **Settings → This computer →
Link another server**. Sign in with GitHub if prompted. Confirm the account
and any matching code before continuing.

**User** · On the running, unclaimed server, use a private terminal to run
`sudo cloudfield-server edge claim-code`. The first person to use the link
owns the server. Never share it with an agent. Use only the link just
printed on the intended server. Paste it into **Have a link to a server?**
and select **Use link**. Check the GitHub account shown beside **Your new
server**. Select **Claim** only if it is the intended owner. If the link
expires after 30 minutes, check that the server is still unclaimed before
making another.

**User** · In a second terminal, [check the command line](onboard.md#check-the-command-line).
Compare the ID beside `link` in `cloudfield status` with `server id` from
`sudo cloudfield-server edge status` on the intended server. Confirm the
`member` line ends with `super_admin`. Stop if it says `pending` or the
account, ID or role differs.

## 3. First session

Continue with [Choose the repository](onboard.md#3-choose-the-repository).
Reuse existing setup and check the first reply in the dashboard.
