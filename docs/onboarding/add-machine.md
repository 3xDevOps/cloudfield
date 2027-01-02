# Add a machine to Cloudfield

The main machine runs the server. The new machine runs sessions and connects
out to the main machine. Work only on machines the user identifies and
controls. Leave each **User** step to them in a private terminal or browser.
Never request, view, copy or save the join code or fingerprint.
Never run `cloudfield machine resume` or supply `--fingerprint`. Only the
user can approve a machine for sessions.

## 1. Check permission and recovery

Use the [verified client](onboard.md#1-check-the-client)
on the user's computer for all client commands.

**User** · On the intended dashboard, note **Settings → Remote access →
Server id** for the join in step 4. This ID works even when **Edge URL**
shows **Off**. Leave Edge off in that case. If Edge is on, compare the ID
with `server id` from `sudo cloudfield-server edge status` on the main
machine.

**User** · Privately check `cloudfield status` on your computer. Confirm
the `super_admin` role. If `link` includes a server ID, match it to the
dashboard ID. If it shows only an address, verify the host and port
against the main machine’s known address. Stop on a mismatch or if unsure.
[Check the command line](onboard.md#check-the-command-line)
before continuing.

**User** · The new machine’s administrator can read the logins of
sessions running there. Turning it on permits every member’s sessions by
default. Confirm that the user accepts this and has a backup of the stopped
main server. Use full data-directory copies for future backups. A joined
machine can prevent archive restoration.

**User** · Run `cloudfield machine list` privately. Share only the intended
machine's name and state. If it is already listed, do not make another
code. For `not turned on yet`, resume at step 5 with the original join
terminal. For an enabled machine, go to step 6. For any other state,
check the [machine guide](https://github.com/cloudfield-ai/cloudfield/blob/main/docs/machines.md#join-and-launch-reference)
before proceeding.

## 2. Check the main machine

**User** · Run `sudo cloudfield-server config show` privately. Confirm
`session-runtime` is `vm` and both `durable-commits` and `carry-git-work`
are `true`. If the settings differ, stop and follow
[Before you start](https://github.com/cloudfield-ai/cloudfield/blob/main/docs/machines.md#before-you-start)
with the user. Changing these settings requires a restart. Agree on when
to do it. Never restart the server on your own.

## 3. Check the new machine

Use an existing, approved connection or ask the user to perform the checks
locally. Keep connection details private.

- `uname -mr` must show x86-64 Linux 6.8 or newer.
- `test -c /dev/kvm && echo ready` must print `ready`. Check for systemd,
  root access and a synchronized clock with `timedatectl status`.
- **User** · Check `sudo ls -A /var/lib/cloudfield`. The directory must be
  absent or empty. Stop if it holds data or the result is uncertain.
- Check `findmnt -T /var/lib/cloudfield` or, for a missing directory,
  `findmnt -T /var/lib`. On XFS, check `sudo xfs_info MOUNTPOINT` for
  `reflink=1`. If the result is unclear, stop.
- **User** · Confirm the new machine can reach the main machine's SSH port.
  The new machine needs no inbound port.

**User** · If the filesystem lacks XFS with reflink, set aside an empty,
permanent spare disk. Without one, stop and choose another machine.
The join command in step 4 checks storage before using the code and
prints preparation steps if storage is unsuitable. Formatting erases
the whole disk. Before following those steps yourself, verify that the
disk is unused and explicitly confirm its device name and capacity.
Stop if unsure. Recheck the mount and `reflink=1` before retrying the join.
The agent must never format or mount a disk.

## 4. Join privately

**User** · Match the ID in **Settings → Remote access** to step 1. Open
**Settings → Machines → Add machine…**. Confirm the main machine's
address as reached from the new machine. Select **Make a join code**.
Run the displayed command privately on the new machine. Its
`--server --role none` flags install the server program for the join.
Keep both flags. `--server` alone or `--vm-server` sets up a separate server.
If the storage check fails, follow step 3 before retrying.

**User** · Enter the code when asked and give the machine a name.
Before answering `join? [y/N]`, compare the printed address with the one
you confirmed and the full server ID with the dashboard ID from step 1.
Answer no if either differs or you are unsure. Keep the terminal open
for step 5. The code works once. If it expires or is exposed, make a new
one. This replaces the previous code.

**User** · For an interrupted join, check `sudo cloudfield-server host status` on
the new machine and see the [join and launch reference](https://github.com/cloudfield-ai/cloudfield/blob/main/docs/machines.md#join-and-launch-reference).
Keep private output off chat.

## 5. Confirm identity and turn it on

**User** · Compare the fingerprint in the new machine's terminal with
**Fingerprint** under **Settings → Machines**. Only after an exact match,
turn **New sessions** on and confirm. If the fingerprints differ, leave
the machine off and investigate before trying again.

**User** · If the original terminal is gone, leave the machine off.
Only if you confirm it was never turned on and has zero sessions,
[remove that machine](https://github.com/cloudfield-ai/cloudfield/blob/main/docs/machines.md#remove-a-machine)
and repeat step 4 with a new code. Keep the new terminal open. Stop if
removal warns about sessions or data loss.

## 6. Check one session

**User** · Confirm `cloudfield status` still shows the server from step 1.
Check `cloudfield machine list` privately. Confirm the selected machine
is on and connected. Keep the output out of chat.

With permission, choose a single repository with a nonempty, non-sensitive
`README.md` and a signed-in agent. Substitute the approved names.

```sh
cloudfield session "Read README.md and quote its first line. Change nothing." --workspace REPOSITORY --agent AGENT --machine MACHINE --no-wait
```

Use the returned ID with `cloudfield wait SESSION --timeout 5m`.
On exit 3 have the user respond in the dashboard, then wait again. On exit
124 retry the wait twice at most. On exit 0 or 4 check the reply with
`cloudfield logs SESSION --limit 50`. Stop on other errors and report only
the non-sensitive details.

Verify the quoted line against `cloudfield files cat SESSION README.md`
and the machine name in `cloudfield sessions SESSION` or **Details**.
A session’s hostname belongs to its VM. Report success only if the reply
and the selected machine match.
