# Run sessions on more machines
As a Cloudfield super admin, join a Linux machine and verify that it runs an agent session.

The main machine runs Cloudfield Server. A joined machine connects out to
its SSH port (default `2222`, set by `addr`). It needs no inbound port.
You can run the client on Linux, macOS or Windows.

**Join only machines you control.** Root there can read the logins of
sessions it runs. Turning it on allows every member's sessions by default.
Before joining, [back up the stopped main server](server-recovery.md#back-up-a-stopped-server).
Use full data-directory copies for future backups. Even an ended session on a joined machine can
[block an archive restore](#after-you-restore-the-main-machine-from-a-backup).

## Before you start

On your computer, check that `cloudfield machine list` can reach the main machine.
On the **main machine**, check `sudo cloudfield-server config show` for
`session-runtime` set to `vm`. If needed, [enable session VMs](environments.md#sessions-in-virtual-machines)
first. Enable durable commits (write before acknowledging a save) and
recovery of stashes and unfinished Git work. Otherwise sessions stay here.

```sh
sudo cloudfield-server config set durable-commits true
sudo cloudfield-server config set carry-git-work true
sudo systemctl restart cloudfield-server
sleep 10
systemctl is-active cloudfield-server
sudo journalctl -u cloudfield-server -n 30 --no-pager
sudo cloudfield-server config show
```

Check for `active`, no startup errors in the latest log entries and both
options set to `true`. On your computer, run `cloudfield machine list`
again to confirm the server answers.

On the **new machine**, check these requirements before joining.

| Requirement | Check |
| --- | --- |
| x86-64 Linux 6.8 or newer with KVM | `uname -mr` and `test -c /dev/kvm && echo ready`. Enable VT-x or AMD-V, or use bare metal or nested virtualization. |
| Root, systemd, synchronized clock | `sudo id -u` prints `0`. Check synchronization in `timedatectl status`. |
| XFS with reflink for `/var/lib/cloudfield` | If the directory exists, run `findmnt -T /var/lib/cloudfield`. On XFS, check the mount point with `sudo xfs_info MOUNTPOINT` for `reflink=1`. |
| SSH route to the main machine | Use its reachable address below. On a tailnet use a [tagged node](networking.md#joined-machines-on-a-tailnet). |

**Do not run the main server installer on the new machine.** Before the
first join, run `sudo ls -A /var/lib/cloudfield`. Check that the directory
is absent or empty. If anything is listed, stop and check what uses it.

If `xfs_info` is missing, install `xfsprogs`. The join command checks KVM
and storage before using your code. If either check fails, follow the
printed steps and retry before the code expires. **Formatting erases the
disk.** Verify that the device is empty before formatting it.

## Add a machine

1. On **your computer**, substitute the main machine's address. A new
   code replaces the previous one. Keep it private. It works once, for
   30 minutes and up to five attempts.

   ```sh
   cloudfield machine add --address server.example:2222
   ```

   Expect an installer command and a join code.

2. On the **new machine**, run that command. It installs `cloudfield-server`
   and dependencies and starts `cloudfield-host.service`. Paste the code when
   asked. Choose a unique name such as `big-1` (default hostname).
   Keep the fingerprint printed after `this machine's key:`.

3. On **your computer**, compare the fingerprint in the prompt with the
   one you kept. Confirm only an exact match. If they differ, decline
   and [remove the machine](#remove-a-machine).

   ```sh
   cloudfield machine resume big-1
   cloudfield machine list
   ```

   Look for `big-1`, `on` and `connected`.

## Check it

On **your computer**, run `cloudfield agent list`. Replace `AGENT` with
the name of your coding agent. Check that `INSTALLED` says `yes`. Start
a test task from your workspace.

```sh
cloudfield session "print the hostname" --agent AGENT --machine big-1
```

Check the session list or **Details** for `big-1`. The joined machine
automatically installs the release running on the main machine. Sessions
can pause while the joined machine restarts.

## Choose where sessions run

Cloudfield estimates CPU and memory use after launch as percentages of
each machine's capacity. It takes the higher percentage for each machine
and picks the machine with the lowest result. Ties favor the main machine. Low disk, insufficient memory or a full session limit
can exclude a machine. Existing sessions stay where they started.

| Goal | In **Settings > Machines** unless stated |
| --- | --- |
| Choose once | Select beside the workspace in **New session**. On your computer use `--machine big-1` or `--machine server` for the main machine. |
| Require explicit selection | Set **New sessions** to **Only when picked**. |
| Cap sessions | Set **Session limit**. Zero removes the limit. |
| Exclude a workspace | Clear it under **Workspaces**. |
| Exclude your future sessions | Turn off **Run my sessions on this machine**. Existing sessions continue. |
| Rename | Edit **Name**. On your computer use `cloudfield machine rename big-1 build-box`. |

## Drain a machine

Before maintenance, stop new launches. Existing sessions continue.
On **your computer**, run the following.

```sh
cloudfield machine drain big-1
cloudfield machine list
```

Ask owners to save their work and end sessions, including idle ones.
Each session with a VM still on the machine counts. Repeat
`cloudfield machine list` until you see `off` and zero sessions.

After maintenance, run `cloudfield machine resume big-1` and check for `on` again.

## Remove a machine

Removal revokes trust. The main machine tries to save and stop remaining
sessions. Processes end and owners must restart from the last save.
Restore the [main machine settings](#before-you-start) first if sessions remain.
If the machine cannot confirm it stopped them, wait for reconnection or
power it off and ensure its old VMs can never resume. Pausing is insufficient.

On **your computer**, check the name and confirm removal.

```sh
cloudfield machine remove big-1
cloudfield machine list
```

Expect `removed big-1` and no row for it. Removal leaves the stopped
sessions on that machine. Check `sudo cloudfield-server host status` there before
[discarding them and rejoining](#after-you-restore-the-main-machine-from-a-backup).

| If removal stops | What to do |
| --- | --- |
| A save fails | Check the named session. Confirming again or using `--force` loses unsaved work. |
| The machine might still run | Only after permanent power-off of the old VMs, confirm with `--powered-off`. This does not accept data loss. |
| No interactive terminal | `--yes` skips the confirmation. |

## When a machine goes away

After 30 seconds without contact, the machine shows as unreachable.
Sessions pause and continue on reconnection. Only removal declares loss.
The main machine normally saves remote work every ten minutes. Check the
last save shown on the unreachable session before removing the machine.

### Start a session again on the main machine

After removal, the owner selects **Needs you → Start again**. Check the
timeline for omissions. Recovery runs only on the main machine.

| Restored | Lost |
| --- | --- |
| Commits, stashes, changed and untracked files in the last save | Later changes, ignored files such as `.env`, packages, `/tmp`, other files outside the checkout and processes |
| Conversation when saved with agent state | The agent may need a fresh conversation even when files return. |

Without a file save you get the main machine's last commit. Otherwise
Cloudfield commits recovered files on the session branch. If the branch
advanced, the newer tip stays. Preserve the separate commit at the Git
ref named in the timeline before deleting the session.

### After you restore the main machine from a backup

`cloudfield-server backup` omits machine trust files. Restore refuses an archive
that still records an enrolled machine or remote session with
`restore requires worker reconciliation: an enrolled host or a remote session is in this backup`.
Removing the machine leaves existing archives unchanged. Even a new
archive can contain an ended session's machine record. Stop the server,
wait for writes to finish and [copy the full data directory](server-recovery.md#back-up-a-stopped-server).
Protect that copy like a live server. It includes credentials.

After restoring a full data-directory copy, remove any old registration
on the main machine before rejoining. Sessions do not return automatically.
**Discarding old sessions deletes their unsaved work.** On the **joined
machine**, once you have preserved what you need, run the following.

```sh
sudo cloudfield-server host discard-sessions
sudo cloudfield-server host status
```

Check that no stopped sessions remain. [Join with a fresh code](#add-a-machine)
and verify the new fingerprint.

## What stays on the main machine

The dashboard, repositories, member homes, environments and Assistant stay
here. If it goes down, the dashboard stops and joined machines pause sessions.

These sessions need the main machine.

- Sessions with multiple repositories or an existing working branch
- Sessions in workspaces whose origins may contain credentials
- Sessions with restricted networks, including Isolated sessions
- Sessions without a CPU limit or a memory limit
- Subsessions running beside a parent

## Join and launch reference

| Problem or alternative | Action |
| --- | --- |
| Interrupted join | On the new machine repeat `sudo cloudfield-server host join server.example:2222` with the original address. A pending join resumes without another code. Remove it from its previous server before joining elsewhere. |
| Duplicate or reserved name | Use the ID from `cloudfield machine list`. Avoid `server`, `Main machine`, `Automatic` and machine IDs as names. |
| No connection | Run `sudo cloudfield-server host status` on the joined machine for link state and last error. |
| Connected but taking nothing | Check `cloudfield machine list` or **Settings > Machines** for the reason. Automatic placement skips machines awaiting your [saved environment](environments.md#save-the-environment). Retry a pinned launch or resume once it arrives. |
| Same address as your computer | Omit `--address` if the new machine can use that address. |
| Dashboard | Use **Settings > Machines → Add machine… → Make a join code**. Compare fingerprints before setting **New sessions** to **On**. **Off** drains. **Remove…** revokes trust. |
| Console | Root on the main machine can issue a code with `sudo cloudfield-server host join-code --address server.example:2222`. |

See [joined machine permissions](security.md#who-may-change-a-joined-machine).
