# Run sessions on more machines

Sessions normally run on the machine your Cloudfield server is installed on,
the **main server**. You can join more machines to it. Each new session then
starts on the machine with the most room. The dashboard, your repositories
and your team stay on the main server.

**Developer nightly only.** This requires a newer build than v0.10.0.

A joined machine must run Linux with KVM; laptops, macOS and Windows come
later. It connects out to the main server over SSH, so it needs no open port.

> The root user of a joined machine can read the logins of the sessions it
> runs. Join only machines you control.

## Before you start

On the main server, sessions must run in VMs (`session-runtime` is `vm`), and
these two [options](install.md#server-options) must be on. Without them every
session stays on the main server. `durable-commits` writes each change to disk
before it is reported as saved. `carry-git-work` keeps stashes and unfinished
git work when a session's VM is replaced.

```sh
sudo cfd-server config set durable-commits true
sudo cfd-server config set carry-git-work true
sudo systemctl restart aether-server
```

The new machine needs:

- x86-64 and Linux 6.8 or newer with `/dev/kvm`: VT-x or AMD-V turned on in
  the firmware, or a cloud machine that is bare metal or has nested
  virtualization;
- systemd, root, and a clock set by a time service;
- `/var/lib/aether` on XFS made with `reflink=1`.

The join checks KVM and the disk before it uses the code, and prints the
commands that fix either. You also need the super admin role in Cloudfield.
The new machine must reach the main server's SSH port, 2222 unless you set `addr`.
Over a tailnet it must be a [tagged node](networking.md#joined-machines-on-a-tailnet).

## Add a machine

1. Open **Settings > Machines**, press **Add machine…**, then **Make a join
   code**. Or run this on your computer:

   ```sh
   cfd machine add --address server.example:2222
   ```

   `--address` is the main server's address as the new machine reaches it.
   Without it, the command uses the address your computer uses. The code
   works once, for 30 minutes and 5 attempts. A new code replaces it.

2. Run the command it shows on the new machine, and paste the code when it
   asks. It also asks for the machine's name, with its hostname as the
   default. The command installs `cloudfield-server` and the packages it
   needs, joins the machine and starts `aether-host.service`. It ends with
   the machine's fingerprint, `SHA256:...`.

3. In **Settings > Machines**, open the new machine and set **New sessions**
   to **On**. Compare the fingerprint it shows with that one, and confirm if
   they match. If they differ, remove the machine there. Or run:

   ```sh
   cfd machine resume <machine>
   ```

If the join is interrupted, or says that the server did not answer, run
`sudo cfd-server host join` with the same address again. It finishes the join
and asks for no other code. A machine belongs to one main server: it joins
another only after the first one removed it.

If you have no dashboard, root on the main server can print a code with
`sudo cfd-server host join-code --address server.example:2222`.

## Check it

```sh
cfd machine list
```

```text
NAME   NEW SESSIONS  CONNECTION  SESSIONS  CPUS  MEMORY FREE         DISK FREE              ID
big-1  on            connected   0         192   701.3 of 755.0 GiB  2901.4 of 3000.0 GiB  host-2f8c1d7a90
```

Then start a session on it:

```sh
cfd session "print the hostname" --agent claude --machine big-1
```

The session shows `big-1` in the session list and in its Details. If the
machine is not connected, run `sudo cfd-server host status` on it. It
prints the link's state and the last error.

If a machine that is on takes no new session, `cfd machine list` and
**Settings > Machines** say why.

A joined machine installs each release the main server runs by itself. Its
sessions pause while it restarts.

## Choose where sessions run

You do not have to choose. The machine with the most free memory, CPU and
disk takes the next session, and the main server counts as one of them. A
session stays on the machine it started on. Sessions from before you joined a
machine stay on the main server.

| To | Do this |
| --- | --- |
| Start one session on one machine | Pick it beside the workspace in **New session**, or pass `--machine <name>`. `--machine server` is the main server |
| Use a machine only when a launch picks it | Set **New sessions** to **Only when picked** |
| Limit its sessions | Set **Session limit**; 0 is no limit |
| Keep a workspace off it | Untick the workspace under **Workspaces** |
| Keep your own sessions off it | Turn off **Run my sessions on this machine**. Sessions already there keep running |
| Rename it | Use **Name**, or `cfd machine rename <machine> <name>` |

## Drain a machine

Drain it before you restart it or take it away:

```sh
cfd machine drain big-1
```

Or set **New sessions** to **Off**. The machine takes no new session, and the
ones on it stay until they end. The page and `cfd machine list` show how many
are left. `cfd machine resume big-1` turns it on again.

## Remove a machine

```sh
cfd machine remove big-1
```

Or press **Remove…** in **Settings > Machines**. The main server saves each
session on the machine, then stops trusting the machine. Its sessions stop, and
each goes to its owner's Needs you, to
[start again on the main server](#start-a-session-again-on-the-main-server). If
a session cannot be saved, the removal stops and names it. You can then remove
the machine anyway, which gives that work up.

If a joined machine is a virtual machine that its host has paused and you
remove it meanwhile, its sessions can run there for up to about a minute after
the host resumes it. A machine that suspends itself is not affected.

Nothing on the machine is erased. Its old sessions stay stopped there. To use
the machine again, run `sudo cfd-server host status` on it: it prints the
command that deletes them, with any work that was not saved. Then join it with
a new code.

## When a machine goes away

If the main server hears nothing for 30 seconds, it shows the machine as
unreachable, and its sessions pause. They go on by themselves when the machine
is back. Cloudfield never decides that a machine is lost: only removing it
does.

The main server saves the work of each session on another machine every 10
minutes. A session on an unreachable machine shows when it was last saved.

### Start a session again on the main server

If the machine will not come back, remove it. Its sessions are then in their
owners' Needs you. Press **Start again** on one: it goes on on the main server
from its last save. For now it cannot go to another joined machine.

| Comes back | Is lost |
| --- | --- |
| Its files as last saved: commits, stashes, and changed and untracked files, which come back as a commit on the session's branch | File changes after that save |
| The agent's conversation, which can be newer than the files | Files Git ignores, such as `.env`, `node_modules` and build output |
| | Installed packages, `/tmp` and anything else outside the checkout |
| | Running processes |

If nothing was saved, the session starts from the last commit the main server
has, with a new conversation.

### After you restore the main server from a backup

`cfd-server backup` does not save the keys the main server uses for its
machines. After you restore a backup, or a full copy of the data directory,
remove each machine and join it again. The sessions that were on them do not
come back by themselves.

1. [Remove the machine](#remove-a-machine) on the restored server.
2. On the machine, delete its old sessions, with any work that was not saved:

   ```sh
   sudo cfd-server host discard-sessions
   ```

3. [Add the machine](#add-a-machine) with a new code. The join makes a new key.

## What stays on the main server

The dashboard, repositories, members' homes, Environments and the Assistant
stay on the main server. If it stops, sessions on every machine pause until it
is back.

For now these sessions also run there, and a launch that picks another machine
for one is refused with the reason:

- a session with more than one repository;
- a session with limited network access: workspace egress control or the
  Isolated permission;
- a session that starts from your saved Environment (`cfd env save`);
- a session with no CPU or memory limit;
- a subsession that runs beside its parent.

[Security](security.md#joined-machines) lists what a joined machine can and cannot do.
