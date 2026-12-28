# Troubleshooting
If you’re setting up Cloudfield, fix the first error and start your first session.

If installation stopped, start with [Virtual machines won’t start](#virtual-machines-wont-start).

## Check your connection

1. On your **Mac or Linux computer**, open a second terminal beside the dashboard.

   ```sh
   "$HOME/.local/bin/cloudfield" status
   ```

   Check `server` for the version and `member` for your role.

2. Check for your [project](#the-project-is-missing) under `workspace`.
3. Check the `agent` line for your coding agent. [Launch your first session](../docs/quickstart.md). Compare the reply with the first line of your README.

The path above matches the [Quickstart](../docs/quickstart.md). With the desktop app, use `cloudfield status`.

## Virtual machines won’t start

On the **server**, match the virtual machine (VM) error.

| Error | What to do |
| --- | --- |
| `session VMs need KVM: open /dev/kvm: no such file or directory` | Enable Intel VT-x or AMD-V in the firmware. On a cloud VM, enable nested virtualization or choose a [host that supports it](../docs/install.md). |
| `session VMs need Linux 6.8 or newer` | Boot Linux 6.8 or newer with KVM support. |
| `--vm-server needs an x86-64 host` or `session VMs need an x86-64 host` | Use an x86-64 server. |
| `session VMs need the data directory on XFS with reflink` | If you see `no space left on device`, [free space](../docs/failure-handling.md#recover-from-disk-pressure). **Formatting erases the disk.** If it holds data, stop and [back up the server](../docs/install.md#make-the-data-disk). Verify the backup before proceeding. On a fresh machine, [retry the server setup](../docs/quickstart.md). |
| `Docker does not answer` or a `docker.service` error | Use Docker Engine. The Docker snap lacks the required `docker.service`. On a new server, [retry setup](../docs/quickstart.md) and approve missing packages if asked. Check that `sudo docker info` shows the server. |
| Download or `apt-get` failure | Fix the reported download or package error before retrying. |

On the server, run `ls /dev/kvm && uname -rm`. Look for `/dev/kvm`, Linux 6.8 or newer and `x86_64`. On a new server, [retry installation](../docs/quickstart.md). Check that the server is running before you connect.

## The dashboard won’t connect

| Message | What to do |
| --- | --- |
| `not linked` | [Join your team](join.md). For a new server, [claim it](../docs/quickstart.md). Check `server` again. |
| `this server signs people in with GitHub` | On your computer, run `"$HOME/.local/bin/cloudfield" login`, then `"$HOME/.local/bin/cloudfield" servers` to find your server. If it’s missing, ask a super admin to link your GitHub account. |

On the **server**, check the service log and the relay connection.

```sh
sudo journalctl -u cloudfield-server -n 50 --no-pager
sudo cloudfield-server edge status
```

If `connection` shows `disconnected since`, read the reason on that line. Wait for `connected since`. **The first person to claim the server owns it.** Keep the link private. If it expired and `owner` says `none`, run `sudo cloudfield-server edge claim-code` for a new link.

## The project is missing

A workspace groups a repository and its sessions. For your own server, [add the repository](../docs/quickstart.md). For a team server, ask the person who invited you for access. Repeat the status check until the workspace appears.

## Your agent won’t start

| Message | What to do |
| --- | --- |
| `installed, no login found` | [Sign in on the server](harnesses.md#sign-in-on-the-server), then check for `installed, login found`. |
| **Launch failed** | Keep the exact error. Ask the server owner to check [disk](../docs/failure-handling.md#recover-from-disk-pressure) or [memory](../docs/failure-handling.md#recover-from-memory-pressure) if named. |

## Still stuck?

[Look up the error](../docs/failure-handling.md) or [get help](../docs/failure-handling.md#support). Remove private links, codes and credentials before sharing logs. Report security issues privately to <team@cloudfield.ai>.
