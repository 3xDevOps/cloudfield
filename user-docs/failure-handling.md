# Troubleshooting

Find the message you see below. If you’ve already connected, run this
in a second terminal on your computer to check the server, your role
and the next step.

```sh
"$HOME/.local/bin/cloudfield" status
```

That path matches the Mac and Linux [Quickstart](quickstart.md).
If you installed the desktop app, use `cloudfield status` from your
terminal instead.

## Virtual machines won’t start

Each session runs in its own virtual machine. On the server,
`sudo cloudfield-server vm install` stops at the first thing it can’t use.

**`session VMs need KVM: open /dev/kvm: no such file or directory`** means
virtualization is off or missing. So does an error from `ls /dev/kvm`.
On your own hardware, turn on Intel VT-x or AMD-V in the firmware
settings. On a cloud server, turn on nested virtualization or pick a
machine type that offers it.

**`session VMs need Linux 6.8 or newer`** means the kernel is too old.
Install Ubuntu Server 24.04 from its server image, which comes with 6.8.

**`session VMs need an x86-64 host`** means the server has an Arm
processor. Use an x64 server.

Does `uname -r` show 6.15 or newer? A session on v0.10.0 can freeze there.
Start the server with a kernel from 6.8 to 6.14. Ubuntu’s cloud images often
come with a newer one. The packages `linux-aws-lts-24.04`,
`linux-azure-lts-24.04` and `linux-gcp-lts-24.04` stay on 6.8. Install the one
for your cloud, remove the newer kernel and restart. To free a frozen session,
find “guest kernel freezes” in
[the full manual](../docs/failure-handling.md#what-happens-when).

**Any other error**, such as a failed download or `apt-get` step: wait a
minute, then run `sudo cloudfield-server vm install` again. Repeating it is
safe.

After a fix, repeat the [check in the Quickstart](quickstart.md#before-you-start).
If you already installed the server, run `sudo cloudfield-server vm install`
again. Go on when it ends without an error.
[See which AWS servers work](https://github.com/3xDevOps/cloudfield/blob/v0.10.0/docs/install.md#hosts-for-vm-sessions).

Is your server older than this guide? Its sessions may still run without
virtual machines. Turn them on with the
[same two commands](quickstart.md#1-start-cloudfield-on-the-server), then run
`sudo systemctl restart aether-server`.

## The dashboard won’t connect

**`not linked`** means this computer still needs a server. Use your
[invitation](join.md) or [claim your own server](quickstart.md#2-connect-from-your-computer).

**`pending approval`** means an admin needs to approve your membership.
Send them your account name. Keep invitation links and device codes private.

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
find its sign-in. [Sign in on the server](quickstart.md#4-sign-in-to-codex).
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
