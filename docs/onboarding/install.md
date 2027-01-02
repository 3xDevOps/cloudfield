# Install Cloudfield with the user

You will set up two computers, in the same order as the user's own
[Quickstart](https://cloudfield.ai/docs/quickstart).

| Stage | Where | Done when |
| --- | --- | --- |
| 1. Install the server | The server, where agents run | `connection` starts with `connected since` |
| 2. Install the client | The user's computer, where they work | `cloudfield version` prints a version |
| 3. Connect to the server | The user's computer | `cloudfield status` shows this server and `super_admin` |
| 4. Start a session | The user's computer | The user sees the first reply |

Finish one stage before starting the next. Ask the user for one thing at a
time, and go on only when their answer covers it.

**Use only what these pages say.** Do not guess or recall a command, flag,
path, address, menu, service name or requirement. If a page does not cover
something, a command is refused, or output differs from what is described,
show the exact message and ask the user, unless the step says what to do.

Read each page in full before acting on it. If you cannot, for example because
your tool shortens it, run `curl -fsSL` on its address. If that fails too, stop
and tell the user. Relative links sit beside this page, such as
`https://cloudfield.ai/onboard.md`.

Use the role in the user's prompt. If it is unclear, ask first, “Were
you invited to a server, are you connecting to one you already use, or
are you setting up your own?”

- **Invited or already a member** · Follow [client setup and onboarding](onboard.md)
  and stop reading this page. Skip server installation and owner claim.
- **Existing server** · If already claimed, resume
  [onboarding](onboard.md). If still unclaimed,
  go straight to [stage 2](#2-install-the-client).
- **New server** · Confirm which computer runs sessions and which one
  the user works on. Check that the user controls the server.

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
test -d /run/systemd/system && echo systemd
command -v sudo
command -v curl
```

Stop if any of these is missing, and say which: `x86_64`, Linux 6.8 or newer, the `/dev/kvm` device, `systemd`, `sudo`, `curl`. A cloud VM without `/dev/kvm` needs nested virtualization turned on.

The server also needs room for its data. Any one of these is enough: 46 GiB free on `/var/lib`, an empty spare disk of at least 16 GiB, or `/var/lib/cloudfield` already on XFS with reflink. Stop if it has none.

These are recommendations. Tell the user when one is not met and let them decide:

- Ubuntu or Debian. The installer adds missing packages only with `apt-get`. Elsewhere the user installs them.
- More than 32 GB of RAM.
- An empty spare disk of more than 200 GB.

**User** · Run this on the server and say what it prints.

```sh
sudo ls -A /var/lib/cloudfield
```

Go on only if it prints nothing or `No such file or directory`. Anything else means the server already holds Cloudfield data. Stop, and do not reinstall or reset it.

**User** · Run this in an interactive server terminal. Never supply answers or add storage flags.

```sh
curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh | sh -s -- --server
```

**User** · Only the user can approve the choice. Device names and sizes vary. The scan can take minutes. The installer skips disks containing data.

- `Format /dev/sdb (128 GiB) for Cloudfield? [y/N]` is an example. Formatting erases the whole disk. Require explicit confirmation naming the empty spare disk and its capacity (at least 16 GiB). Stop if the disk is temporary, in use or uncertain. Never choose it for the user.
- `Reserve 100 GiB in /var/lib/cloudfield.xfs for Cloudfield? [y/N]` is an example. This creates one XFS file. The filesystem containing `/var/lib` needs at least 46 GiB free. The installer reserves up to 100 GiB and leaves at least 30 GiB free.
- If the data directory already uses XFS with reflink, expect no storage prompt.

**User** · If packages are missing, the installer lists them and asks this before preparing the disk.

```text
Install the missing packages and start Docker for Cloudfield? [y/N]
```

Without `apt-get` the installer still asks this. After `yes` it stops with `this host has no apt-get` and names the packages by their Debian names. Nothing has been formatted. The user installs their distribution's equivalents, then runs the same command again. If it still names `virtiofsd`, the program is not at `/usr/libexec/virtiofsd`, where the installer looks. Show the user that path and ask how they want to provide it.

Wait for each question. The installer discards early answers. At each prompt, the user types `yes` only if they agree. Pressing Enter alone or typing `no` stops installation without a fallback. Do not retry or choose another disk. After a refusal, expect `Run the installer again when you are ready to set up storage.`

Ask the user for the last line. Require `Done: the server is running.` A successful exit alone is insufficient.

- If the installer reports an already running server, stop. Do not restart it.
- If it says `Without a terminal`, have the user open an interactive terminal. Do not substitute unattended storage options.
- If it says the release `does not support --server here`, stop. Do not switch to a different installation method.

**User** · Run this privately on the server.

```sh
sudo cloudfield-server edge status
```

Repeat it until the user confirms that `connection` begins with `connected since`. Do not ask for the full output. If it still differs after a few minutes, stop and use [the relay checks](https://github.com/cloudfield-ai/cloudfield/blob/main/docs/edge.md#checking-the-connection).

## 2. Install the client

Follow [Check the client](onboard.md#1-check-the-client)
on the user's computer, then come back here. Use the verified executable for
each command.

## 3. Connect to the server

**User** · Open the app or run `cloudfield gui` in a separate private
terminal and leave it running. Keep its output out of chat. If the
dashboard already shows another server, choose **Settings → This computer →
Link another server**. Sign in with GitHub if prompted. Confirm the account
and any matching code before continuing.

**User** · If `cloudfield status` already shows this server and
`super_admin`, it is claimed, so skip this step. Otherwise, on the running,
unclaimed server, use a private terminal to run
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

## 4. Start a session

Continue with [Choose the repository](onboard.md#3-choose-the-repository).
Reuse existing setup and check the first reply in the dashboard.
