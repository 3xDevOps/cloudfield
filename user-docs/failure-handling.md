# Troubleshooting

Find the message you see below. If you’ve already connected, run this
in a second terminal on your computer to check the server, your role
and the next step.

```sh
"$HOME/.local/bin/cloudfield" status
```

That path matches the Mac and Linux [Quickstart](../docs/quickstart.md).
If you installed the desktop app, use `cloudfield status` from your
terminal instead.

## Virtual machines won’t start

Each session runs in its own virtual machine. The server’s installer
stops at the first thing it can’t use.

**`session VMs need KVM: open /dev/kvm: no such file or directory`** means
virtualization is off or missing. So does an error from `ls /dev/kvm`.
On your own hardware, turn on Intel VT-x or AMD-V in the firmware
settings. On a cloud server, turn on nested virtualization or pick a
machine type that offers it.

**`session VMs need Linux 6.8 or newer`** means the kernel is too old.
Install Ubuntu Server 24.04 from its server image, which comes with 6.8.

**`session VMs need an x86-64 host`** means the server has an Arm
processor. Use an x64 server.

**`session VMs need the data directory on XFS with reflink`** means
`/var/lib/aether` isn’t on an XFS disk yet. On a new server,
[prepare the data disk](../docs/quickstart.md#1-install-the-server). If the server
already holds your work,
[move it to an XFS disk](../docs/install.md#moving-the-data-directory-to-xfs).
Formatting a disk erases it.

**`Docker does not answer`**, or an error that names `docker.service`, means
Docker Engine isn’t running or is the snap version.
[Install Docker Engine](https://docs.docker.com/engine/install/ubuntu/), then
start the service again.

**Any other error**, such as a failed download or `apt-get` step: wait a
minute, then run the same command again. Repeating it is safe.

After a fix, repeat the [check in the Quickstart](../docs/quickstart.md#before-you-start).
Then run `sudo cloudfield-server install --session-runtime vm` again.
[See which AWS servers work](../docs/install.md#hosts-for-vm-sessions).

## Updating from v0.10.0

An old server doesn’t take v0.11.0 by itself. Read
[what changes and what to do first](../docs/install.md#upgrading-from-v0100).
You can’t go back afterwards, so make a backup.

## The dashboard won’t connect

**`not linked`** means this computer still needs a server. Use your
[invitation](join.md) or [claim your own server](../docs/quickstart.md#3-connect-to-the-server).

**`this server signs people in with GitHub`** means it no longer takes SSH
keys or invite codes. Run `cloudfield login`. If you still can’t get in, ask
an admin to link your GitHub account to your membership.

**`disconnected since`** appears in the relay status on the server.
If you run that server, read the reason on the same line. Check the
service log and try the status check again.

```sh
sudo journalctl -u aether-server -n 50 --no-pager
sudo cloudfield-server edge status
```

Wait for `connected since` before claiming the server. If the claim link
expires, run `sudo cloudfield-server edge claim-code` on the unclaimed server.

## The project is missing

Check the workspace names in the status output. Each workspace holds
one repository and its tasks. If yours is missing, ask the person who
invited you to grant access to that workspace.

## Codex won’t start

**`installed, no login found`** means Cloudfield can see Codex but can’t
find its sign-in. [Sign in on the server](../docs/quickstart.md#4-start-a-session).
Check that device code login is enabled in ChatGPT.

**Launch failed** appears with the server’s error. Keep that exact message.
If it mentions disk space or memory, ask the server owner to check
[available resources](../docs/install.md#server-prerequisites).

## Still stuck?

[Look up the error](../docs/failure-handling.md) or
[ask for help](../docs/failure-handling.md#support). Remove private links,
codes and credentials before sharing logs.

Report security issues privately to
[team@cloudfield.ai](mailto:team@cloudfield.ai).
