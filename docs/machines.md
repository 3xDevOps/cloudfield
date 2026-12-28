# Run sessions on more machines
As a Cloudfield super admin, join a Linux machine and verify that it runs an agent session.

The main machine runs Cloudfield Server. A joined machine connects out to
its SSH port (default `2222`, set by `addr`). It needs no inbound port.
You can run the client on Linux, macOS or Windows.

**Join only machines you control.** Root there can read the logins of
sessions it runs. Turning it on allows every member's sessions by default.
Check the [backup restriction](#after-you-restore-the-main-machine-from-a-backup)
before enrolling it.

## Before you start

On your computer, check that `cfd machine list` can reach the main machine.
On the **main machine**, check `sudo cfd-server config show` for
`session-runtime` set to `vm`. If needed, [enable session VMs](environments.md#sessions-in-virtual-machines)
first. Enable durable commits (write before acknowledging a save) and
recovery of stashes and unfinished Git work. Otherwise sessions stay here.

```sh
sudo cfd-server config set durable-commits true
sudo cfd-server config set carry-git-work true
sudo systemctl restart cloudfield-server
systemctl is-active cloudfield-server
sudo cfd-server config show
```

Expect `active` and both options set to `true`.

On the **new machine**, check these requirements before joining.

| Requirement | Check |
| --- | --- |
| x86-64 Linux 6.8 or newer with KVM | `uname -mr` and `test -c /dev/kvm && echo ready`. Enable VT-x or AMD-V, or use bare metal or nested virtualization. |
| Root, systemd, synchronized clock | `sudo id -u` prints `0`. Check synchronization in `timedatectl status`. |
| XFS with reflink for `/var/lib/cloudfield` | Check the backing mount with `xfs_info` for `reflink=1`. Join checks disk and KVM before consuming the code. |
| SSH route to the main machine | Use its reachable address below. On a tailnet use a [tagged node](networking.md#joined-machines-on-a-tailnet). |

## Add a machine

1. On **your computer**, substitute the main machine's address. A new
   code replaces the previous one. Keep it private. It works once, for
   30 minutes and up to five attempts.

   ```sh
   cfd machine add --address server.example:2222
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
   cfd machine resume big-1
   cfd machine list
   ```

   Look for `big-1`, `on` and `connected`.

## Check it

In Bash on **your computer**, run `cfd agent list`. Choose your coding
agent from the `AGENT` column. Check that `INSTALLED` says `yes`. From
your workspace, start a test task.

```sh
read -r -p 'Agent name: ' agent
cfd session "print the hostname" --agent "$agent" --machine big-1
```

Check the session list or **Details** for `big-1`. Sessions pause while
the joined machine restarts.

## Choose where sessions run

Automatic placement compares projected CPU and memory use as fractions
of capacity. The lowest of the machines' higher fractions wins. Ties favor
the main machine. Low disk, insufficient memory or a full session limit
can exclude a machine. Existing sessions stay where they started.

| Goal | In **Settings > Machines** unless stated |
| --- | --- |
| Choose once | Select beside the workspace in **New session**. On your computer use `--machine big-1` or `--machine server` for the main machine. |
| Require explicit selection | Set **New sessions** to **Only when picked**. |
| Cap sessions | Set **Session limit**. Zero removes the limit. |
| Exclude a workspace | Clear it under **Workspaces**. |
| Exclude your future sessions | Turn off **Run my sessions on this machine**. Existing sessions continue. |
| Rename | Edit **Name**. On your computer use `cfd machine rename big-1 build-box`. |

## Drain a machine

Before maintenance, stop new launches. Existing sessions continue.
On **your computer**, run the following and wait for `off` and zero sessions.

```sh
cfd machine drain big-1
cfd machine list
```

After maintenance, run `cfd machine resume big-1` and check for `on` again.

## Remove a machine

Removal revokes trust. The main machine tries to save and stop remaining
sessions. Processes end and owners must restart from the last save.
Restore the [main machine settings](#before-you-start) first if sessions remain.
If the machine cannot confirm it stopped them, wait for reconnection or
power it off and ensure its old VMs can never resume. Pausing is insufficient.

On **your computer**, check the name and confirm removal.

```sh
cfd machine remove big-1
cfd machine list
```

Expect `removed big-1` and no row for it. Removal leaves the stopped
sessions on that machine. Check `sudo cfd-server host status` there before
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

`cfd-server backup` omits machine trust files. Restore refuses an archive
that still records an enrolled machine or remote session with
`restore requires worker reconciliation: an enrolled host or a remote session is in this backup`.
Use a backup without those records. Removing a machine now cannot change
an existing archive.

After restoring a full data-directory copy, remove any old registration
on the main machine before rejoining. Sessions do not return automatically.
**Discarding old sessions deletes their unsaved work.** On the **joined
machine**, once you have preserved what you need, run the following.

```sh
sudo cfd-server host discard-sessions
sudo cfd-server host status
```

Check that no stopped sessions remain. [Join with a fresh code](#add-a-machine)
and verify the new fingerprint.

## What stays on the main machine

The dashboard, repositories, member homes, environments and Assistant stay
here. If it goes down, the dashboard stops and joined machines pause sessions.
Multi-repository sessions, restricted networks (including Isolated), launches
without CPU or memory limits, existing working branches, potentially
credential-bearing origins and subsessions running beside a parent require
the main machine.

## Join and launch reference

| Problem or alternative | Action |
| --- | --- |
| Interrupted join | On the new machine repeat `sudo cfd-server host join server.example:2222` with the original address. A pending join resumes without another code. Remove it from its previous server before joining elsewhere. |
| Duplicate or reserved name | Use the ID from `cfd machine list`. Avoid `server`, `Main machine`, `Automatic` and machine IDs as names. |
| No connection | Run `sudo cfd-server host status` on the joined machine for link state and last error. |
| Connected but taking nothing | Check `cfd machine list` or **Settings > Machines** for the reason. Automatic placement skips machines awaiting your [saved environment](environments.md#save-the-environment). Retry a pinned launch or resume once it arrives. |
| Same address as your computer | Omit `--address` if the new machine can use that address. |
| Dashboard | Use **Settings > Machines → Add machine… → Make a join code**. Compare fingerprints before setting **New sessions** to **On**. **Off** drains. **Remove…** revokes trust. |
| Console | Root on the main machine can issue a code with `sudo cfd-server host join-code --address server.example:2222`. |

See [joined machine permissions](security.md#who-may-change-a-joined-machine).
