# Back up or restore Cloudfield

Server administrators can protect session data and restore a failed server.
Before [uninstalling the server](uninstall.md#server),
[back it up](#back-up-a-running-server) and verify the backup.

## What lives in the data directory

Back up your Cloudfield server to recover sessions and keep its identity.
Use `/var/lib/cloudfield` unless you set a different `data-dir`.

> [!WARNING]
> A backup can expose every member's agent logins, GitHub tokens, Linear
> keys, signing keys, workspace secrets, mirror deploy keys, Slack tokens
> and agent API keys. Anyone with the recovery key and encrypted files
> can read the saved disks. Restrict access and use encrypted storage
> before copying anything. Never attach a backup to an issue.
> [Credential protection](security.md#github-credentials-and-signing-keys)

### Back up a stopped server

On the Linux host, use a private backup volume. You need access as root.
If you can't stop the service, [back up a running server](#back-up-a-running-server).

1. Run `systemctl cat cloudfield-server`. Check `ExecStart` for
   `--data-dir` and `--config`. Otherwise check `data-dir` in the
   [active configuration](server-admin.md#server-options).
   Substitute your data directory throughout. Run
   `sudo ls -l /var/lib/cloudfield/cloudfield.db /var/lib/cloudfield/ssh/host_ed25519_key`.
   If either file is missing, [stop and recover it](#if-files-are-missing).
   `edge status` can create a new key. If you use the edge, record the
   server ID from `sudo cfd-server edge status`. Append any `--config`
   and `--data-dir` overrides from the service.
2. Save work and let writes finish. Stopping the service disconnects
   clients. Containers and VMs can keep writing files. Ensure those
   writes have stopped before copying. Run `sudo systemctl stop cloudfield-server`.
   Check that `systemctl is-active cloudfield-server` prints `inactive`.
   A live SQLite database can have committed transactions only in its
   write-ahead log (`-wal`).
3. On the encrypted volume mounted at `/mnt/backup`, use a fresh
   directory. This GNU tar example follows the data-directory link,
   preserves sparse disks and includes caches and VM disks. Allow room
   for the whole tree. Check the source and target mounts with
   `findmnt -T /var/lib/cloudfield` and `findmnt -T /mnt/backup` first.

   ```sh
   sudo mkdir -m 700 /mnt/backup/stopped &&
     sudo tar --sparse -cf /mnt/backup/stopped/data.tar -C /var/lib/cloudfield . &&
     sudo tar -tf /mnt/backup/stopped/data.tar
   ```

   Check the listing against the [persistent files](#persistent-files),
   including the database, any `-wal` file and the host key. If the
   database link points outside the tree, save its target and log too.
   When restoring a backup, keep the latest `preference-tombstones`.
   If you see `file changed as we read it`, stop the remaining writes
   and repeat with a fresh directory.
4. Separately save `/etc/cloudfield/server.conf`, `/etc/cloudfield/cloudfield-server.env`
   (agent API keys) and any
   custom `--config` file. Check the copies against the originals.
   [Save Docker images](#back-up-saved-docker-images) if members use them.
5. To resume service on this host, run `sudo systemctl start cloudfield-server`.
   Check that `systemctl is-active cloudfield-server` prints `active` and
   `cfd status` on a linked computer shows the expected server.

To recover, stop the service and restore this backup as a set at the
original path. Preserve ownership, permissions, links and sparse files
(`cp --sparse=always` for disk copies). Don't mix servers' files.
Before you start the server, decide whether to [keep old
finished sessions' agent state](#keep-finished-sessions-from-an-old-backup).
Check the original ID and a known conversation before reopening access.
The `restore` command below expects an archive from `backup`.

For one member's [sign-ins](privacy.md#sign-ins), use `cfd export --logins`
on their computer, then `cfd import --logins <file.age>` while linked to
the new server. Check the Claude Code logins. Sign in to Codex and GitHub again.

### Persistent files

Paths are relative to `data-dir`. Back up each entry you use.
Watch disk use. Session recordings and diff history can last until you
delete the session.

| Path | What you recover |
| --- | --- |
| `cloudfield.db` | SQLite members, workspaces (shared repositories), sessions and history. Preserve the database, its write-ahead log and any links to the real file. |
| `controller-epoch`, `preference-tombstones` | The recovery generation and the record of deleted preferences. Restoring stale preferences can undo deletions. |
| `ssh/host_ed25519_key` | The SSH host key pinned by clients. It determines the server ID. |
| `edge/`, `push/vapid_key.pem` | The pinned edge key, owner and claim state, and the Web Push key tied to device subscriptions. |
| `slack/`, `connector/hmac.key` | Slack's `app-token` and `bot-token`, and the key for signing MCP connector consent forms. |
| `connections/`, `connection-images` | Assistant connection credentials and image records. |
| `repos/` | A bare Git repository per workspace. Keep each session's `saved/<run-id>.git` inside it for saved branches and Git work preserved by `carry-git-work`. |
| `checkouts/<run-id>.diffsnap/` | Diff history. Keep the repository for the fork point. If `checkouts/<run-id>/` exists, keep it too. It holds a worktree or VM checkout disk. A live diff's `checked-objects/` depends on checkout objects. |
| `transcripts/` | Terminal recordings and Enhanced conversations. A default sign-in's `login-…` Environment terminal recording disappears when the tab ends. [Agent logins](privacy.md#agent-logins) |
| `homes/<member>/` | Persistent home, installed agents, default logins, uploaded configuration and GitHub token. |
| `logins/<member-id>/<agent>/<login-id>/` | Added Claude Code and named Codex logins. Keep the whole parent directory. A renewed Claude Code VM login can use `<login-id>.current` to select `<login-id>.gen-<sign-in-id>/`. |
| `signing-keys/`, `linear/<member-id>.key` | Private commit signing and personal [Linear keys](linear.md#where-the-key-is-stored). Containers don't mount them. If lost, members run `cfd github connect` again and save new Linear keys. |
| `workspace-secrets/`, `trigger-keys/` | Plaintext variables, and the keys and signing secrets of [web request triggers](web-requests.md). Keep these and Linear keys readable only by the server user. Without `trigger-keys/` every trigger refuses requests until you set it again. |
| `mirrors/`, `merged/` | Per-workspace deploy keys and `known_hosts` (mirror settings live in SQLite), plus homes and signing keys from [merged members](teams.md#link-or-merge-sign-ins). |
| `evidence/`, `assistant/` | Evidence transcripts and captures (30 days by default). Each [Assistant](assistant.md) has a conversation in `<member>/items.jsonl` and a home with its login and resume files. |
| `scheduler/vm-databases/`, `artifacts/`, `artifact.key` | Session state disks, encrypted recovery points and their local key. An ended session's go [90 days after its last use](failure-handling.md#stored-agent-state-expires). Keep the key on the controlling server and in its protected backup. |
| `vm/images/tags.json`, `vm/images/bases/local-*/` | Saved VM environments. Copy these sparse disks together. |

#### Session recovery points

On VM servers with `carry-git-work` and `durable-commits` enabled, restore
the database, `artifacts/` and `artifact.key` together. These recover
agent databases and [parked checkouts](failure-handling.md#a-parked-checkout).
Removing a carried sandbox discards its separate scratch disk.

| Symptom | Recovery |
| --- | --- |
| `artifact: restore artifact.key with the artifacts directory` | Restore the matching key. A replacement can't decrypt existing files. |
| No local session state directory | Cloudfield tries the newest recovery point, then the preceding one. If neither verifies, the session stays stopped. Check for `scheduler: restore session state disk`. |
| `scheduler: missing disk.img in <path>` | Stop the server, move the named directory aside intact, start the server and retry the session. Confirm the conversation opens. |
| Disk use persists after session deletion or [expiry](failure-handling.md#stored-agent-state-expires) | Both drop recovery records. Shared blocks stay. An unused block is removed once two scans at least 24 hours apart find it unused. Existing backups retain their copies. |

#### Back up saved Docker images

Docker keeps member images outside `data-dir`. A VM host can also need
a Docker image to build its first base disk. Record `uname -m` with the backup. Restore images only on a matching CPU architecture.

1. For the backup, use a private encrypted directory and a new
   filename. Check that the list contains the expected tags before saving.

   ```sh
   sudo docker images --filter 'reference=cloudfield/member-*' --format '{{.Repository}}:{{.Tag}}'
   ```

   If the list is empty, skip the archive. Otherwise check that `tar`
   lists the archive without errors.

   ```sh
   sudo docker save -o member-images.tar $(sudo docker images --filter 'reference=cloudfield/member-*' --format '{{.Repository}}:{{.Tag}}') &&
     sudo tar -tf member-images.tar
   ```

2. To restore from the encrypted backup, run
   `sudo docker load -i member-images.tar`. Repeat the image listing
   and compare the tags.

If a session or terminal fails with `scheduler: saved environment image
"cloudfield/member-<member-id>:<name>" is missing from the runtime`, load
the missing image. If you can't, including across architectures,
**resetting destroys the Environment sandbox, unsaved changes and saved
images. Your home stays.** Each affected member runs `cfd env reset` on
their computer and checks for `environment reset to the standard image`.
[Reset to standard](environments.md#reset-to-standard)

### Back up a running server

On Linux with GNU tar, use an atomic storage snapshot of the entire data
directory. A read-only view of the live volume still changes. Without
snapshot support, [stop the server first](#back-up-a-stopped-server).

**The archive contains plaintext credentials.** Use a private encrypted
volume and a new output filename. Keep the configuration, environment
file and saved Docker images separately as for a stopped server.

1. Mount the snapshot read-only. With its data directory at
   `/mnt/snapshot`, check `findmnt -no SOURCE,OPTIONS -T /mnt/snapshot`
   for the snapshot source and `ro`. Keep all included files on that mount.
2. On the host, enable `backup` for this command. Both `backup` and
   `restore` are off by default.

   ```sh
   sudo env CLOUDFIELD_BACKUP=1 cfd-server backup \
     --snapshot /mnt/snapshot --output /mnt/backup/server.tar
   ```

3. Compare the printed digest with `sudo sha256sum /mnt/backup/server.tar`.
   Keep the matching SHA-256 separately in a trusted place. Encrypt the
   archive before moving it off the volume.

| Coverage or error | What to check |
| --- | --- |
| Included | Database and write-ahead log, repositories, diff history, homes, conversations, sessions you paused, VM session state disks, artifacts and key, saved VM environments and identity files from one snapshot. |
| Omitted | Running sandboxes, live checkouts, work that hasn't reached the server and individual VMs' runtime disks and saved memory. Sockets are skipped, as are named pipes and devices in homes, Assistant files, transcripts and logins. |
| `is writable: mount an atomic snapshot read-only` or `cannot verify a single snapshot mount` | Correct the mount layout and check it with `findmnt`. |
| `park the kept checkout before taking a backup` | [Resume the session and save its work](failure-handling.md#a-kept-checkout). Take a fresh snapshot and retry. |

### Restore into a new directory

Check [joined machines](machines.md) before you rely on a backup. Restore
refuses an archive with an enrolled host or a remote session.

On the replacement Linux host, use only a private archive you created.
**A second live copy can act as the same server.** Stop the source and
prevent it from restarting before takeover. For a drill, isolate the
new machine from the network and use `--drill` instead of `--source-off`.
Neither flag stops or isolates anything. Never promote a drill copy.

For VM sessions, choose an absent directory on XFS with reflink.
A mount at `/var/lib/cloudfield` does not cover `/var/lib/recovered`.
Substitute your target throughout.

1. Check `sudo ls -ld /var/lib/recovered` for
   `No such file or directory`. Allow room beside it for a private archive
   copy and the expanded data. Check `df -h /var/lib`.
2. Set `digest` to the trusted SHA-256. Set `epoch` to the highest
   controller epoch (restore generation) recorded since the backup, or
   `0` for the first restore. Run the following on the replacement host.

   ```sh
   sudo env CLOUDFIELD_BACKUP=1 cfd-server restore \
     --input /mnt/backup/server.tar --sha256 "${digest:?}" \
     --data-dir /var/lib/recovered --epoch-floor "${epoch:?}" --source-off
   ```

3. Save the printed epoch for the next restore, even from an older
   backup. It exceeds the higher of the archived and supplied values by
   one. Check `sudo cat /var/lib/recovered/controller-epoch` for that
   number. Restore starts no services.
4. Restore configuration, saved images and the latest available
   `preference-tombstones`. For the shipped unit, set the recovered path.

   ```sh
   sudo cfd-server config set data-dir /var/lib/recovered --config /etc/cloudfield/server.conf
   ```

   Check for `data-dir = /var/lib/recovered`. Confirm the unit has no
   override and the path meets the [VM requirements](server-admin.md#hosts-for-vm-sessions)
   if applicable. First decide whether to
   [keep old finished sessions' agent state](#keep-finished-sessions-from-an-old-backup).
   Keep the replacement isolated. Run
   `sudo systemctl start cloudfield-server` and check
   `systemctl is-active cloudfield-server` for `active`.
   Reapply member removals and credential changes since the snapshot
   before letting anyone reconnect.
5. Check `server id` with `sudo cfd-server edge status` against the
   original if you use the edge. Open a known conversation. Review recent
   work before continuing a turn that might already have run.

| Result | Next action |
| --- | --- |
| `backup SHA-256 mismatch` or a host key or database error | Keep the original archive and data directory intact. Restore checks the private copy before publishing the target. Check the trusted digest and backup source. |
| `restore requires worker reconciliation: an enrolled host or a remote session is in this backup` | Stop. Resolve enrolled hosts and remote placements before taking another backup. |
| Open session | Resume in a new sandbox. Sessions you paused stay paused. Saved branches and carried Git work use the restored workspace's objects, so the original tree can stay offline. |
| `the backup was taken before checkout finished. Start a new session.` | A checkout lacked a branch. Start a new session. A Background session without a resumable conversation also returns interrupted. |

#### Keep finished sessions from an old backup

At startup the server [removes the agent state](failure-handling.md#stored-agent-state-expires)
of finished sessions last used over 90 days ago, counted from today and
not from the backup. In a backup older than that, this is every finished
session. To keep the restored state, turn expiry off before the first start.

```sh
sudo cfd-server config set finished-state-expire-after 0 --config /etc/cloudfield/server.conf
```

Check for `finished-state-expire-after = 0`. Start the server and resume
the sessions you need. Then set the option back to `2160h` and restart.

### If files are missing

| Missing or local state | Consequence and recovery |
| --- | --- |
| `ssh/` | If startup generates a new key, the edge sees a new server. [Claim and link again](edge.md#server-id-and-claiming). For `knownhosts: key mismatch`, verify the change first. Only then use the printed `ssh-keygen -R ... -f ...` and link again. |
| `edge/` | Cloudfield pins the next edge key and lacks an owner. A super admin uses **Connect my GitHub account**, or run `sudo cfd-server edge claim-code --admin <member-id>` and have that admin open the link. [Check the connection](edge.md#checking-the-connection) |
| `push/`, `slack/` | After a new push key, turn notifications off and on per device. The bot stays off until you run `sudo cfd-server slack setup` and restart. |
| `connector/` | An open form says `This form was not issued by this server. Start the connection again from your MCP client.` |
| `scheduler/`, `coord/`, `sign/`, `runtime/`, `omp-broker/` | Supervision records, coordination and signing sockets, the mounted CLI and VM login broker homes are local to the host. Keep the VM databases listed above. |
| `sleep-clock` | The next start reads and removes the quiet-period start recorded for [server sleep](server-sleep.md) through `lifecycle-socket`. |
| `home-caches/`, `scratch/`, `dictation/` | Package caches and container `/tmp` are disposable. Reinstall speech recognition with `sudo cfd-server dictation install` and `--gpu` if previously used. |
| `vm/<key>/`, `vm/images/` | Individual VM disks, logs, saved memory, downloaded base images and caches can be omitted from a portable backup. Keep saved environments. Branches and history survive, processes don't. |

For untrusted agents, mount the data directory `nosuid,nodev`
([security](security.md)). Keep the full socket path under `coord/`
within 107 bytes. Otherwise launch fails with
`coord: socket path <path> is <n> bytes, over the 107-byte limit: use a shorter state directory`.

## Uninstalling

Follow the [uninstall guide](uninstall.md) for the components you installed.

<a name="client"></a>
<a name="windows-client"></a>
<a name="linked-repositories"></a>

- [Disconnect the client](uninstall.md#client), including
  [linked repositories](uninstall.md#linked-repositories), before removing
  the app on [Linux or macOS](uninstall.md#linux-or-macos) or
  [Windows](uninstall.md#windows-client).

<a name="server"></a>
<a name="data-to-keep"></a>
<a name="optional-docker-cleanup"></a>

- [Check which data to keep](uninstall.md#data-to-keep) before
  [removing the server](uninstall.md#server) or
  [cleaning up Docker resources](uninstall.md#optional-docker-cleanup).

## Limits

- The server requires Linux. Setup supports Sysbox on Ubuntu and Debian.
- Release CLI and server binaries and local desktop builds lack publisher
  code signatures. See [Windows Defender and SmartScreen](client-install.md#windows-defender-and-smartscreen).
  The Windows installer skips the release signature check. The shell
  installer needs OpenSSL 3 or later to check it.
- Get the [Android APK](client-install.md#android-app) from the release. Notifications
  require a [UnifiedPush distributor](networking.md#in-the-android-app).
  Android has no port forwarding. Join and claim links require **Cloudfield Edge**.
- The Linux launcher runs Electron with `--no-sandbox`. The dashboard
  has no Node.js access.

## Troubleshooting

| Error or symptom | Recovery |
| --- | --- |
| `runtime: docker engine API "1.44" cannot mount a path beneath a member home; that needs API 1.45 (Docker Engine 26.0) or newer` | Use Docker Engine 26.0 or later. Unset `DOCKER_API_VERSION` in the server environment if it pins an older API. |
| `the token is still valid` | Logout kept the token. Retry when the edge is reachable or revoke the device on its **Devices** page. |
| `the edge did not confirm the sign-out` | Logout deleted only the local token. Revoke the device on the **Devices** page even if `cfd status` shows no sign-in. |
| `knownhosts: key mismatch` | Stop. Verify the replacement key independently with the administrator. Only then run the `ssh-keygen -R` commands in the error for each affected address and link again. For example, `ssh-keygen -R '[<server-host>]:2222'` edits `~/.ssh/known_hosts` (`%USERPROFILE%\.ssh\known_hosts` on Windows). For an ID link, use `cfd link <server-id>` with the verified new ID. |

### Cloudfield is missing from the Windows Start Menu

On Windows, check the app and repair its shortcut. A CLI-only install
(`-Role none` or a manual copy) adds no shortcut.

1. In PowerShell, check the app and the Start Menu folder. Windows can
   redirect this folder.

   ```powershell
   $link = Join-Path ([Environment]::GetFolderPath('Programs')) 'Cloudfield.lnk'
   Test-Path -LiteralPath "$env:LOCALAPPDATA\Programs\Cloudfield Desktop\cloudfield-desktop.exe"
   if (Test-Path -LiteralPath $link) { (New-Object -ComObject WScript.Shell).CreateShortcut($link).TargetPath }
   ```

2. Expect `True` and the desktop executable's path. If either is missing
   or the shortcut targets the CLI, check **Protection history** for a
   [Defender alert](client-install.md#windows-defender-and-smartscreen). If clear, close
   Cloudfield and run `cfd gui build`.
3. Check the `launcher <path>` line and repeat step 1. If it still fails,
   report the CLI version and path, build output, shortcut target and
   Windows version.
