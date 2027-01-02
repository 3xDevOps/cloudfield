# Uninstall Cloudfield

To remove both the client and the server, uninstall the client first.
Save any work you need and check [which files to keep](#data-to-keep).
Skip components you never installed. Remove only what you can identify.

- [Computer: Linux, macOS or Windows](#client)
- [Android: revoke the phone and uninstall the app](privacy.md#clear-a-phone)
- [Linux server](#server)

Uninstalling the app does not [delete your edge account](privacy.md#delete-your-cloudfield-edge-account).

## Client

Disconnect this computer before removing the desktop app and command-line
client (CLI). Deleting files cannot revoke device tokens.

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
   address. Check for `signed out of`. [Resolve warnings](server-recovery.md#troubleshooting)
   before continuing. Check that `cfd status` shows `github` as `not signed in`.
5. Finish with the steps for [Linux or macOS](#linux-or-macos) or
   [Windows](#windows-client).

### Linux or macOS

1. Move the app and launcher to the trash.

   - Linux uses `~/.local/share/cloudfield/desktop` and
     `~/.local/share/applications/cloudfield-desktop.desktop`. If you set
     an absolute `XDG_DATA_HOME`, use it in place of `~/.local/share`.
   - On macOS, look for `Cloudfield.app` in `/Applications` or `~/Applications`.

2. Run `ls -l ~/.local/bin/cloudfield ~/.local/bin/cfd`. If `cfd` links
   to this CLI, run `rm ~/.local/bin/cfd`. Remove the verified binary with
   `rm ~/.local/bin/cloudfield`. Substitute your `--bin-dir` if different.
   Use `sudo` for `/usr/local/bin`. In a new terminal, `command -v cloudfield`
   and `command -v cfd` should no longer find this installation.

### Windows client

After [signing out](#client), remove the Windows app and CLI.

1. Run only the [PowerShell check](server-recovery.md#cloudfield-is-missing-from-the-windows-start-menu).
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

## Server

As the Linux administrator, save everyone's work before retiring the
server. Everyone loses access. Containers and virtual machines (VMs)
can keep running.

1. Run `systemctl cat cloudfield-server`. Check the executable, `--config`
   and any `--data-dir` override. Verify the configured data directory
   and any mount, then [back up the server](server-recovery.md#back-up-a-running-server)
   and verify the backup.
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

   - **Containers:** Check `sudo docker inspect <id>` for this server's mounts
     and the `cloudfield.managed` label set to `true`. Stop each verified
     running container with `sudo docker stop <id>`.
   - **VMs:** Check each `cloudfield-vm-` service with `systemctl status <unit>`.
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

## Data to keep

Keep these files private and encrypt backups.

- **Server:** Preserve `data-dir` (default `/var/lib/cloudfield`) with
  Git history, logins, VM logs, database and SSH host key. Keep
  `/etc/cloudfield/server.conf`, `/etc/cloudfield/cloudfield-server.env`
  and custom files. Restore the original paths and mounts before restarting.
  A new host key changes the server ID. The server normally removes its
  temporary `cloudfield-patch-` directories after each patch.
- **Client:** Keep `config.json`, `edge-device-key` and `edge-tokens.json`
  together. Logout keeps the key and links. The default folders are
  `cloudfield` for the CLI and `cloudfield-desktop` for app settings under
  `~/.config` on Linux, `~/Library/Application Support` on macOS or
  `%APPDATA%` on Windows. Keep `.ssh/id_ed25519` for other tools.
  Cloudfield links don't need it.
- **Builds:** Leave shared Electron and electron-builder caches alone.
  `cfd gui build` uses `cloudfield/desktop-build` under `~/.cache`,
  `~/Library/Caches` or `%LOCALAPPDATA%` unless you override the cache
  or pass `--build-dir`.
- **Git:** To discard a saved session branch after disconnecting, first
  verify it appears in `git branch --merged main`. Substitute your base branch.
  Run `git branch -d -- <branch>` by name. If Git refuses, keep it.
