# Back up, restore or remove Cloudfield

Server administrators can protect session data and restore a failed server.
Before removing a server, [back it up](#back-up-a-running-server) and verify the backup.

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
| `workspace-secrets/` | Plaintext variables. Keep these and Linear keys readable only by the server user. |
| `mirrors/`, `merged/` | Per-workspace deploy keys and `known_hosts` (mirror settings live in SQLite), plus homes and signing keys from [merged members](teams.md#link-or-merge-sign-ins). |
| `evidence/`, `assistant/` | Evidence transcripts and captures (30 days by default). Each [Assistant](assistant.md) has a conversation in `<member>/items.jsonl` and a home with its login and resume files. |
| `scheduler/vm-databases/`, `artifacts/`, `artifact.key` | Session state disks, encrypted recovery points and their local key. Keep the key on the controlling server and in its protected backup. |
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
| Disk use persists after session deletion | Deletion drops recovery records. Shared blocks stay. An unused block must be over 30 days old and unused in two scans at least 24 hours apart. Existing backups retain their copies. |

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
   if applicable. Keep the replacement isolated. Run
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

### Recover a host key set aside during restore

If startup says `refusing to start: a start would make a new host key`,
stop the server. Check `systemctl cat cloudfield-server` for the active
`--config` and `--data-dir` and check the configuration file it uses.
Keep the original backup and both trees intact.

Use the block below only for a complete database restore to
`/var/lib/cloudfield` missing just `ssh/host_ed25519_key`. Confirm the
restored database belongs to this server. Compare the original key's
fingerprint with a trusted record from before the restore. If both
set-aside directories exist, neither their order in the error nor file
times identify the right key. Check each candidate with
`sudo ssh-keygen -lf /var/lib/cloudfield.before-restore/ssh/host_ed25519_key`,
substituting `/var/lib/cloudfield/.before-restore` for the other directory.

If the database is absent, extraction stopped early, a directory is a
dangling link, or other state such as `edge/`, `push/` or `slack/` is
missing, leave the server stopped. [Restore a complete backup](#restore-into-a-new-directory).
Copying only the key could let startup create an empty database.

Use the verified set-aside directory as the first path after `sh` on
the copy line. The second is the active data directory.

```sh
unit=$(systemctl show -p Id --value cloudfield-server) &&
sudo systemctl stop "$unit" &&
  sudo sh -ec '
    test -s "$2/cloudfield.db"
    test ! -L "$2/ssh"
    test ! -e "$2/ssh/host_ed25519_key"
    test ! -L "$2/ssh/host_ed25519_key"
    test -s "$1/ssh/host_ed25519_key"
    test ! -L "$1/ssh/host_ed25519_key"
    mkdir -p -m 700 "$2/ssh"
    cp -a "$1/ssh/host_ed25519_key" "$2/ssh/"
  ' sh /var/lib/cloudfield.before-restore /var/lib/cloudfield &&
  sudo systemctl start "$unit"
```

Check `systemctl is-active cloudfield-server` for `active` and verify a
known workspace from an already linked client. Stop on a key mismatch.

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

Uninstall Cloudfield by hand. If removing both components, start with
the [client](#client). [Keep your data](#data-to-keep). Skip components
you never installed. Remove only
what you can identify.

### Server

As the Linux administrator, save everyone's work before retiring the
server. Everyone loses access. Containers and virtual machines (VMs)
can keep running.

1. Run `systemctl cat cloudfield-server`. Check the executable, `--config`
   and any `--data-dir` override. Verify the configured data directory
   and any mount, then [back up the server](#back-up-a-running-server).
2. If the server uses an edge, leaving that relay clears the owner,
   claim code and `edge-url`. Edge devices lose direct access within
   24 hours of their last edge connection. Use the config path from step 1
   and repeat any `--data-dir` or `--edge-url` override from the service.

   ```sh
   sudo cfd-server edge leave --config /etc/cloudfield/server.conf
   ```

   Keep the printed commands to reconnect and reclaim the server.
   Even after `left <url>`, check the edge's **Servers** page.
   If the server remains, its owner can choose **Remove**.
3. Stop and disable the actual service. Its displayed name can be an alias.
   Run `systemctl show -p Id --value cloudfield-server`. Substitute that
   service name for `<unit>` in `sudo systemctl disable --now <unit>`.
   Check that `systemctl is-active <unit>` reports `inactive`.
4. List surviving sessions with `sudo docker ps -a` and
   `systemctl list-units --all --type=service`.

   - Containers — Check `sudo docker inspect <id>` for this server's mounts
     and the `cloudfield.managed` label set to `true`. Stop each verified
     running container with `sudo docker stop <id>`.
   - VMs — Check each `cloudfield-vm-` service with `systemctl status <unit>`.
     Run `sudo systemctl stop <unit>` only for this server's VMs.

   Repeat both listings. No sessions should still be running.
5. Check for `/etc/systemd/system/cloudfield-data.service`. If the
   installer created it, run `sudo cloudfield-server remove-data-mount`
   before deleting the server binary.

   - **File.** Type `yes` only to delete `/var/lib/cloudfield.xfs`
     **and all server data inside it**. Declining keeps the file and mount.
   - **Separate disk.** The command unmounts it and preserves its contents.

   Stop if you decline or removal fails. For a busy mount, close shells
   and stop processes using `/var/lib/cloudfield`, then retry the command.
   Successful removal deletes the mount service. Leave storage you mounted
   yourself in place.
6. Run `ls -l /usr/local/bin/cloudfield-server /usr/local/bin/cfd-server`.
   If `cfd-server` links to this binary, run `sudo rm /usr/local/bin/cfd-server`.
   Check `systemctl cat cloudfield.slice` and the paths from step 1.
   Use the following commands only for matching files. Remove installer
   links only if they point to those files.

   ```sh
   sudo rm /etc/systemd/system/cloudfield-server.service /etc/systemd/system/cloudfield.slice
   sudo systemctl daemon-reload
   sudo rm /usr/local/bin/cloudfield-server
   ```

   Check that `systemctl show -p LoadState --value <unit>` reports
   `not-found` for the service from step 3.

On VM hosts, remove `/usr/local/bin/cloud-hypervisor`,
`/usr/local/lib/cloudfield/vmlinux` and the adjacent `vmlinux.release`
only if installed exclusively for this server. VM firewall rules and
IP forwarding can remain until reboot.

### Client

Disconnect this computer and remove the client. Deleting files cannot
revoke device tokens.

1. Quit the app and stop foreground sync. Run `cfd status`. Note the
   `config` path, `repo` entries and `github` addresses.
2. Stop the optional sync daemon before changing Git. Verify its
   service runs this CLI's `daemon run`.

   | System | Stop and remove the daemon |
   | --- | --- |
   | Linux | Run `systemctl --user disable --now cloudfield-daemon`, then `rm ~/.config/systemd/user/cloudfield-daemon.service` and `systemctl --user daemon-reload`. |
   | macOS | Run `launchctl unload -w ~/Library/LaunchAgents/com.cloudfield.daemon.plist`, then `rm ~/Library/LaunchAgents/com.cloudfield.daemon.plist`. |
   | Windows PowerShell | Run `schtasks /End /TN cloudfield-daemon` if running, then `schtasks /Delete /TN cloudfield-daemon /F` and `Remove-Item -LiteralPath "$env:USERPROFILE\cloudfield-daemon.xml"`. |

3. [Disconnect linked clones](#linked-repositories) while signed in.
4. Run `cfd logout` for one edge or `cfd logout --edge <url>` for each
   address. Check for `signed out of`. [Resolve warnings](#troubleshooting)
   before continuing. Check that `cfd status` shows `github` as `not signed in`.
5. On Windows, [finish the removal](#windows-client). On Linux or macOS,
   move the app and launcher to the trash.

   - Linux uses `~/.local/share/cloudfield/desktop` and
     `~/.local/share/applications/cloudfield-desktop.desktop`. If you set
     an absolute `XDG_DATA_HOME`, use it in place of `~/.local/share`.
   - On macOS, look for `Cloudfield.app` in `/Applications` or `~/Applications`.

6. Run `ls -l ~/.local/bin/cloudfield ~/.local/bin/cfd`. If `cfd` links
   to this CLI, run `rm ~/.local/bin/cfd`. Remove the verified binary with
   `rm ~/.local/bin/cloudfield`. Substitute your `--bin-dir` if different.
   Use `sudo` for `/usr/local/bin`. In a new terminal, `command -v cloudfield`
   and `command -v cfd` should no longer find this installation.

### Windows client

After [signing out](#client), remove the Windows app and CLI.

1. Run only the [PowerShell check](#cloudfield-is-missing-from-the-windows-start-menu).
   If the shortcut targets this app, run `Remove-Item -LiteralPath $link`.
   To stop `cloudfield://` links opening it, remove
   `HKEY_CURRENT_USER\Software\Classes\cloudfield` in Registry Editor
   only if its command launches this app.
2. Move `%LOCALAPPDATA%\Programs\Cloudfield Desktop` to the Recycle Bin.
3. Run `Get-Command cloudfield,cfd -All`. In `%LOCALAPPDATA%\Programs\Cloudfield`
   or your `-BinDir`, remove the verified `cloudfield.exe` and its `.old`
   and numbered `.old` copies. Remove `cloudfield.cmd` or `cfd.cmd` only
   if it contains just `@"%~dp0cloudfield.exe" %*`.
4. In **Environment Variables → User variables → Path**, remove the CLI
   directory only if unused. Repeat `Get-Command cloudfield,cfd -All`
   in a new terminal. Neither should resolve to this installation.

### Linked repositories

Disconnect each clone linked by `cfd link --repo` or `cfd workspace import`.
Removing a remote deletes its remote-tracking branches.

1. Run `git remote -v` and `git branch -avv`. Verify fetch and push URLs.
   Save commits held only on the server. Check `*.cloudfield-conflict`
   files beside originals for edits saved when `cfd sync --live` paused.
2. If your base branch tracks Cloudfield, restore its usual upstream
   first or `git push` can fail. For `main` with an existing `origin/main`,
   run `git branch --set-upstream-to=origin/main main`.
3. Substitute the verified name in `git remote remove cloudfield`.
   Check `git config --local --get core.sshCommand`. If it runs this
   CLI's `edge-ssh` and no remote needs it, run
   `git config --local --unset core.sshCommand`.
4. Repeat both checks from step 1. Verify the remaining remotes and
   upstreams. A [branch prefix](coordination.md#name-the-session-branch)
   alone cannot tell you which branches are safe to delete.

## Data to keep

Keep these files private and encrypt backups.

- **Server** — Preserve `data-dir` (default `/var/lib/cloudfield`) with
  Git history, logins, VM logs, database and SSH host key. Keep
  `/etc/cloudfield/server.conf`, `/etc/cloudfield/cloudfield-server.env`
  and custom files. Restore the original paths and mounts before restarting.
  A new host key changes the server ID. The server normally removes its
  temporary `cloudfield-patch-` directories after each patch.
- **Client** — Keep `config.json`, `edge-device-key` and `edge-tokens.json`
  together. Logout keeps the key and links. The default folders are
  `cloudfield` for the CLI and `cloudfield-desktop` for app settings under
  `~/.config` on Linux, `~/Library/Application Support` on macOS or
  `%APPDATA%` on Windows. Keep `.ssh/id_ed25519` for other tools.
  Cloudfield links don't need it.
- **Builds** — Leave shared Electron and electron-builder caches alone.
  `cfd gui build` uses `cloudfield/desktop-build` under `~/.cache`,
  `~/Library/Caches` or `%LOCALAPPDATA%` unless you override the cache
  or pass `--build-dir`.
- **Git** — To discard a saved session branch after disconnecting, first
  verify it appears in `git branch --merged main`. Substitute your base branch.
  Run `git branch -d -- <branch>` by name. If Git refuses, keep it.

### Optional Docker cleanup

After uninstalling, server administrators can release unused Docker
resources. Removing a container loses its writable layer.

1. After saving the work, run `sudo docker rm <id>` only for a stopped
   container you verified [above](#server).
2. Run `sudo docker volume ls` and `sudo docker volume inspect <name>`.
   Verify that the unused `cloudfield-home-` volume binds a home or
   login directory on this server. Then `sudo docker volume rm <name>`
   removes the binding and leaves the files on disk.
3. Repeat the listings to check removal. Follow your Docker retention
   policy for the standard image and saved member images.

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
