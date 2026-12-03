# Client names: migration design

Group: the client CLI on a laptop, its files in the person's home, the
installers' client side, and the sync daemon's service names. Line numbers
are on `main` at `204dfacdd` and were checked by reading the file. Tags were
read with `git show <tag>:<path>`.

## What the 3 a.m. case means for this group

The client names live on laptops, not on the server. A server update
restarts nothing on a laptop. Three things still cross from the server to a
laptop, and each design below says what happens to it:

- The dashboard is embedded in both binaries (`web/embed.go:6`, served
  through `internal/webgate/gateway.go:76` by `internal/localgw` and
  `internal/servergw`). A browser reaching a server gets the server's copy,
  so a new server can show a link or command to a laptop whose CLI is older.
- A server refuses a client older than its floor with a message the old
  client prints verbatim (`internal/sshd/clientgate.go:78`,
  `internal/protocol/protocol.go:224-241`).
- The server's member-home import skips `.aether-profile-ignore` by name
  (`internal/memberhome/config.go:305,619,1042`).

A server whose update trial rolls back goes back to the old dashboard and
old texts; every design below keeps the old names accepted, so a rollback
shows the old name and nothing breaks.

On a laptop, a CLI update is already all-or-nothing per binary
(`internal/selfupdate/update.go:136-150`). Every migration below runs after
the binary swap, at a later start of the new CLI, is idempotent, and every
state between two of its steps works for the old and the new release. A
client is downgraded only by hand (`cloudfield update --version <tag>`,
release-history `release-facts`); there is no automatic client rollback.

Release facts used below, checked at the tags: every released updater
resolves its own path through symlinks before replacing it
(`internal/selfupdate/update.go:154` on main, `:153` at `v0.8.7-beta.14`);
the `cloudfield` link and Windows `cloudfield.cmd` exist from
`v0.8.7-beta.15` (`internal/selfupdate/links.go`); the CLI reads a
`cloudfield` config directory from `v0.8.7` (`internal/cli/config.go:223`,
absent at `v0.8.7-beta.14`); `RunHostID`, `aether-daemon` and the
self-resolving updater are the same at `v0.8.7-beta.14`, `v0.8.7`,
`v0.9.0` and `v0.10.0`.

Order of sections: class a first, then b, then leftover text, then records
that belong to other groups.

## 1. The binary path written into config files

Members: the `ProxyCommand` path in `~/.ssh/aether_config`
(`internal/cli/runssh.go:128`), `core.sshCommand` in edge-linked clones
(`internal/cli/edgessh.go:84-91`), the sync daemon unit's
`ExecStart`/`ProgramArguments`/`Command` (`internal/localops/daemon.go:27`).
Class a: `ps` shows the daemon and the ProxyCommand as `aether`,
`git config core.sshCommand` and the ssh file print the path.

Today `selfPath` names the binary by the PATH entry `aether` when it is the
same file (`internal/cli/edgessh.go:95-104`), and the daemon unit uses
`os.Executable()` directly, which on Linux is the resolved real file
`aether` (`internal/localops/daemon.go:27`). So every persisted path says
`aether`.

1. `selfPath` looks up `cloudfield` first, then `aether`, and keeps the
   first that is the same file as `os.Executable()`. `InstallDaemonUnit`
   uses `selfPath`. `aetherEdgeSSH` (`internal/localops/link.go:260-270`)
   also recognises base names `cloudfield` and `cloudfield.exe`, so the CLI
   keeps updating its own earlier value. New values name `cloudfield`;
   values already written keep `aether` and keep working, because
   `aether` stays on every host (as the file or as a link, sections 2-3).
   They are rewritten only when the command that wrote them runs again
   (`ssh-config`, `link --repo`, `daemon install`), or by `cloudfield update`
   rewriting the CLI's own ssh block file (section 8) and migrating the
   daemon unit (section 9).
2. Live server: nothing on the server. A running daemon keeps its process.
3. Downgrade: the `cloudfield` link survives on disk and points at whatever
   file the older updater writes (it writes the resolved real file), so a
   value naming `cloudfield` runs the older release. An older
   `aetherEdgeSSH` does not recognise `…/cloudfield edge-ssh` and prints
   "core.sshCommand is already …; aether left it unchanged"
   (`internal/localops/link.go:242`); the value still works.
4. Half-finished: each file is written by its own writer in one step;
   nothing spans two files.
5. By hand: nothing. To refresh old values now: `cloudfield ssh-config`,
   `cloudfield link --repo <clone>`, `cloudfield daemon install --repo <clone>`.
6. Hard-coded: none known reads these values back. A person who deletes the
   `cloudfield` link breaks the new values; `cloudfield update` recreates it
   (`cmd/aether/update.go:407`).
7. Tests: `internal/cli` (`edgessh_test.go`, `runssh_test.go`) and
   `internal/localops` daemon tests assert the `cloudfield` path when the
   link exists and the `aether` path when it does not.
8. Cost: 1 pull request (selfPath, daemon unit, recogniser). Risk: low.
9. Moves with: section 2 (ship before or with it), section 3 on Windows.
10. Release step 1: alone.
11. Release note: "Files Cloudfield writes (your ssh config, a clone's
    core.sshCommand, the sync daemon's service) now name the `cloudfield`
    command."

## 2. The real CLI file `aether` on Linux and macOS

Members: `~/.local/bin/aether`, `/usr/local/bin/aether`, the `cloudfield`
link beside it (`internal/selfupdate/links.go:22`), the macOS
administrator dialog "Cloudfield wants to replace %s with aether %s"
(`internal/selfupdate/update.go:246`). Class a: `ls -l`, `which -a`,
`readlink`, the dialog.

The rename plan kept the real file `aether` on every host because an old
updater writes companion binaries at `filepath.Join(dir, name)`. That
hazard is real for the server pair (`aether-server` beside `aether`). For
the CLI's own file it is not: every release resolves its own path through
symlinks first (`internal/selfupdate/update.go:154`; `:153` at
`v0.8.7-beta.14`), so an older updater writes whatever real file it was
started from.

**Owner decision**: overturn decision 3 for client-only hosts.
Options: (a) swap: real file `cloudfield`, `aether` a link to it, on hosts
with no `aether-server` beside the CLI; (b) alias and stop: keep the real
file `aether`, rely on section 1 so nothing written says `aether`.
Pick: (a). Without the swap, `aether` can never leave a laptop, because
deleting it deletes the program; with it, the old name is a link the
person can delete. Cost of (b): `aether` stays the real file in every
install with no end date.

1. Install and update make the real file `cloudfield` and `aether` a
   relative link to it. Old name: a link with no end date unless the owner
   names one. Excluded: a directory that holds `aether-server` (a server
   host; the server group's layout) and a directory this user cannot write
   (`/usr/local/bin` without root), where `cloudfield update` prints the
   command in step 5 once. `scripts/install.sh` (fetched fresh) writes the
   new layout on new installs and reruns.
   Swap steps, each leaving both names working:
   a. hard-link `aether` to `.cloudfield.swap-<random>` in the same
      directory;
   b. rename it over `cloudfield` (replaces the link with the same inode);
   c. create the symlink `.aether.swap-<random>` -> `cloudfield`;
   d. rename it over `aether`.
2. Live server: not applied to server hosts.
3. Downgrade: `cloudfield update --version <older>` runs the new updater,
   which writes the older bytes into the real file `cloudfield`; `aether`
   still links to it. The older release's later `update` resolves itself
   to `cloudfield` and writes it. Its `Link` finds a regular file at
   `cloudfield`, returns `ErrNameTaken` and leaves it (`links.go:59,100-109`
   at `v0.10.0`). Installed desktop apps look up `aether` on PATH and in
   the default paths (`desktop/main.js:79-83,127`); the link answers.
4. Half-finished: after b, both names are hard links to one file and both
   work; the next start of a new CLI finishes c and d. `cloudfield update`
   finishes a pending swap before it updates, because an update in the
   hard-link state would replace only one name. If an older updater runs in
   that state (only after a downgrade), the two names diverge; the new CLI
   at start finds two regular files with different inodes and prints the
   commands in step 5.
5. By hand, root-owned directory: rerun the installer,
   `curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --client`,
   or `sudo ln -f /usr/local/bin/aether /usr/local/bin/cloudfield && sudo ln -sfn cloudfield /usr/local/bin/aether`.
6. Hard-coded: scripts calling `…/aether` keep working through the link.
   Breaks: an `install.sh` taken from an older tag, or the manual install
   in older docs (`install -m 0755 aether-linux-amd64 ~/.local/bin/aether`,
   docs/install.md:381-399 today), replaces the link with a file and leaves
   `cloudfield` at the newer version; the start check in step 4 reports it.
   Plausible, not verified: AppArmor, SELinux or EDR rules keyed on the
   path `…/aether` stop matching, because the kernel executes the resolved
   file.
7. Tests: `make test-scripts` (`scripts/install-test.sh`) for the new
   layout and a rerun over the old one; `internal/selfupdate` link tests for
   each swap state. Add a client upgrade test: download a released CLI the
   way `AETHER_UPGRADE_FROM` is downloaded for
   `TestIntegrationUpgradeFromReleaseMidTurn`
   (`internal/server/upgrade_release_integration_test.go:34`, docs/testing.md
   :359,429), update it to this build through a fake release, assert the
   layout, then `update --version` back and forward again. No macOS CI leg
   for this is known; whether one exists is not known (check
   `.github/workflows/ci-suite.yml`).
8. Cost: 2 pull requests (swap in the CLI; `install.sh` layout). Risk:
   medium.
9. Moves with: section 1 first; the server group decides server hosts.
10. Release step 1: an older release finds `aether` as a link and needs
    nothing new. Ship after section 1.
11. Release note: "On Linux and macOS the program file is now `cloudfield`;
    `aether` is a link to it and still works."

## 3. Windows: `aether.exe`, `cloudfield.cmd`, `aether.exe.old*`

Class a: Task Manager shows `aether.exe`; docs/install.md:45 tells Windows
users to type `aether` for any argument with `&`, `%` or `^`, because
`cloudfield.cmd` (`internal/selfupdate/links.go:133`) goes through
`cmd.exe`. Claim and join links carry `&`.

Advice: alias and stop. `aether.exe` stays the real file; add
`cloudfield.exe`. Why not swap as on Linux: a per-user install cannot
create symlinks, and older releases' `Link` only writes `cloudfield.cmd`,
so `aether.exe` must stay what old updaters, the Scheduled Task, the
installed desktop app (`desktop/main.js:79`) and older persisted paths run.
Rejected: a real `cloudfield.exe` with `aether.exe` as a copy; an older
updater started as `aether` replaces only `aether.exe` and `cloudfield.exe`
silently stays newer.

1. `cloudfield.exe` is an NTFS hard link to `aether.exe`, made by
   `install.ps1`, by `Link` (`cloudfield update`, also when up to date) and
   at start. A binary started as `cloudfield.exe` whose sibling `aether.exe`
   is not the same file runs that `aether.exe` with its arguments and exits
   with its status; this check is the first thing `main` does. The updater
   moves `cloudfield.exe` aside with `aether.exe` (both may be running) and
   relinks after the commit; `RemoveOld` removes `cloudfield.exe.old*` too.
   `cloudfield.cmd` stays: PATHEXT runs `.exe` before `.cmd`, and older
   releases write it. Where hard links fail (FAT, exFAT, some network
   drives) only `cloudfield.cmd` exists, as today.
2. Live server: none.
3. Downgrade: the older updater swaps only `aether.exe`; `cloudfield.exe`
   keeps the newer file and forwards to the older `aether.exe`. The next
   new updater relinks.
4. Half-finished: one call creates the link; either it exists and is right,
   or only the `.cmd` exists.
5. By hand: nothing.
6. Hard-coded: AppLocker, WDAC or Smart App Control path rules for
   `aether.exe` do not cover `cloudfield.exe` (plausible, not verified);
   such a person types `aether` or adds the rule.
7. Tests: `scripts/install-test.ps1`, `scripts/install-smoke.ps1`,
   `scripts/update-smoke.ps1` (the `windows-install` workflow, docs/testing.md
   :1525-1569). Add: `cloudfield.exe` exists and is the same file; an
   argument holding `&` and `%` reaches the CLI unchanged; after an update
   from `-PublishedCli` and a downgrade back to it, `cloudfield` forwards.
8. Cost: 1 pull request. Risk: medium.
9. Moves with: section 1 (`selfPath` then names `cloudfield.exe`),
   section 4.
10. Release step 1.
11. Release note: "Windows: `cloudfield.exe` now sits beside `aether.exe`,
    so links with `&` work when you type `cloudfield`."

## 4. `%LOCALAPPDATA%\Programs\Aether` and its PATH entry

Class a: Explorer, the PATH entry in the Environment Variables dialog,
`Get-Command cloudfield`. Defaults at `scripts/install.ps1:1193`,
`internal/localops/desktop.go:619`, `desktop/main.js:79`.

**Owner decision**: existing installs. Options: (a) `install.ps1` moves an
existing directory when rerun; (b) only new installs use the new
directory. Pick: (a); (b) leaves every current Windows install on the old
name for good.

1. Readers first: `DesktopFindsCLI` and the desktop shell look in
   `Programs\Cloudfield` and `Programs\Aether` (the shell is the desktop
   group's change). Then `install.ps1` defaults to
   `%LOCALAPPDATA%\Programs\Cloudfield`. On a rerun that finds
   `Programs\Aether\aether.exe` and no process running from it (it already
   refuses otherwise, `scripts/install.ps1:743-785`), it moves the
   directory, creates a junction `Programs\Aether` -> `Programs\Cloudfield`
   (`New-Item -ItemType Junction`, no administrator needed), and replaces
   the PATH entry in `HKCU\Environment` (the existing `Update-AetherPath`,
   `:1015-1070`). The junction keeps the Scheduled Task, ssh ProxyCommand,
   `core.sshCommand`, the desktop app's recorded path and Start Menu
   shortcuts working; it stays with no end date. `cloudfield update` never
   moves the directory: it runs from it. A custom `-BinDir` is not moved.
2. Live server: none.
3. Downgrade: an older CLI started through either path updates the file it
   was started from. Whether Go's `filepath.EvalSymlinks` resolves a
   junction is not known (Go 1.23 changed mount-point handling on Windows);
   either answer writes the same file, but it must be tested.
4. Half-finished: moved, no junction: old persisted paths fail until the
   script runs again; a rerun that finds `Programs\Cloudfield` and no
   `Programs\Aether` creates the junction first. Move refused (a file in
   use): nothing changed, and the script names the process (existing text).
5. By hand, if the junction could not be made:
   `New-Item -ItemType Junction -Path "$env:LOCALAPPDATA\Programs\Aether" -Target "$env:LOCALAPPDATA\Programs\Cloudfield"`.
6. Hard-coded: antivirus or AppLocker rules keyed on `Programs\Aether`
   (plausible, not verified); docs/install.md:391,1474,1490,1555 name the
   path.
7. Tests: `install-test.ps1` and `update-smoke.ps1`: rerun the installer over
   an old layout with the daemon task registered; check PATH, junction,
   task start, `gui build`.
8. Cost: 2 pull requests (readers in CLI and shell; `install.ps1`). Risk:
   medium.
9. Moves with: section 3, section 9 (task path), section 11 (Windows caches
   under `%LOCALAPPDATA%\aether`), desktop group (`desktop/main.js:79`).
10. Release step 2: `install.ps1` installs the newest stable release, so its
    switch waits until that release looks in both directories.
11. Release note: "Windows: the CLI now installs to
    `%LOCALAPPDATA%\Programs\Cloudfield`; rerunning the installer moves an
    existing install and leaves the old path working."

## 5. The CLI config directory `aether`

Members: `~/.config/aether` (or `$XDG_CONFIG_HOME`), `~/Library/Application
Support/aether`, `%AppData%\aether`, `$CLOUDFIELD_CONFIG_DIR/aether`; files
`config.json`, `edge-device-key`, `edge-tokens.json`, `edge.lock`
(`internal/edge/client/store.go:24-33`), `update.json`
(`internal/cli/followchecker.go:50`). Class a: `cloudfield status` prints
the path (`cmd/aether/status.go:105`), docs/install.md:763,1441,1451.

Verified finding: `Path` uses `cloudfield` whenever a directory of that
exact name exists (`internal/cli/config.go:222-226`) and nothing creates
it, so an empty `cloudfield` directory makes the CLI read
`cloudfield/config.json`, which is missing: `not linked`
(`config.go:252`), and `no device key … sign in with: aether login`
(`store.go:81`). A sign-in then makes a second device key. A migration
must move the files, never only create the directory.

**Owner decision**: keep the `aether` link after the move. Options: keep
with no end date; keep until a named date; do not create it. Pick: keep with
no end date; only CLIs up to `v0.8.7-beta.14` need it, but it costs one
directory entry.

1. At the start of every new CLI run (beside `selfupdate.RemoveOld()`,
   `cmd/aether/main.go:22`), in the config root:
   - `aether` a directory, no `cloudfield`: rename `aether` to `cloudfield`,
     then create `aether` as a symlink to `cloudfield` (Windows: a
     junction; if it cannot be made, rename back and stay on the old
     layout).
   - `cloudfield` an empty directory, `aether` a directory: remove the empty
     one (`os.Remove` fails on a non-empty directory), then as above.
   - `cloudfield` a directory, `aether` missing or a dangling link: create
     the link.
   - both directories, both non-empty: change nothing; `cloudfield status`
     prints both paths, says `cloudfield` is used, and gives the command in
     step 5.
   Written: only `cloudfield`. The old name is read only through the link.
   `localLinkReset` (`internal/localgw/link_reset.go:23`) removes the
   directory and the link.
2. Live server: none. On a laptop, a running gateway or daemon from
   `v0.8.7` or later computes `Path` on each call and finds `cloudfield`;
   older processes follow the link. `edge.lock` is the same file under both
   names, so locking holds. On Windows a rename fails while a file inside is
   open; the migration retries at the next start.
3. Downgrade: `v0.8.7` to `v0.10.0` read `cloudfield` (verified at each
   tag); `v0.8.7-beta.14` and older follow the `aether` link. Reset link in
   a `v0.10.0` dashboard removes `cloudfield` and leaves a dangling `aether`
   link, which the new CLI removes. Reset in `v0.8.7-beta.14` removes only
   the link, so a newer CLI is still linked afterwards.
4. Half-finished: renamed, no link: CLIs from `v0.8.7` work, older ones
   say "not linked" until the next new CLI run makes the link. The rename
   itself is atomic.
5. By hand, both directories: inspect them, then
   `mv ~/.config/aether ~/.config/aether.unused` and run any `cloudfield`
   command.
6. Hard-coded: `docs/edge-retire.md:337-346` (shell snippet naming both
   directories). Backups with `rsync` or `tar` that name `~/.config/aether`
   now save a link, not the device key: the release note says so. A
   dotfile manager that made `~/.config/aether` a symlink: the rename moves
   the symlink, and both names still reach the files.
7. Tests: `internal/cli` `config_test.go` (each state above, plus the empty
   directory), the `localgw` link-reset test, the client upgrade test from
   section 2 running the released CLI against the moved directory. The
   dashboard end-to-end harness sets `AETHER_CONFIG_DIR`
   (`web/e2e/harness/gateway.ts:42`) and keeps working.
8. Cost: 1 pull request. Risk: medium (a move of the device key, with the
   old name kept as a link).
9. Moves with: docs/install.md:763 and the uninstall blocks; the Android
   app's bundled CLI keeps its directory at `files/.config/aether`
   (`android/app/src/main/AndroidManifest.xml:12`) and would move with this
   code: the desktop-phone group confirms the APK needs nothing else (its
   backup rules exclude the whole file domain,
   `android/app/src/main/res/xml/data_extraction_rules.xml`).
10. Release step 1: alone.
11. Release note: "The CLI's settings moved to `~/.config/cloudfield` (macOS:
    `~/Library/Application Support/cloudfield`, Windows:
    `%AppData%\cloudfield`); `aether` is left as a link. Backups that named
    the old directory must name the new one."

## 6. Client variables a person sets

Members: `AETHER_CONFIG_DIR`, `AETHER_BIN`, `AETHER_NO_UPDATE_CHECK`, and
the installer's `AETHER_VERSION`, `AETHER_BIN_DIR`, `AETHER_COMPONENTS`,
`AETHER_ROLE`, `AETHER_REPO`, `AETHER_BASE_URL`. Class a: typed in front of
the installer, printed in `install.sh --help` (`scripts/install.sh:11-17`),
`Get-Help install.ps1` (`scripts/install.ps1:20-31`), in
`release checks are off: AETHER_NO_UPDATE_CHECK is set`
(`cmd/aether/update.go:470`) and `AETHER_BIN "…" is not an installed
executable` (`cmd/aether/gui_build.go:153`).

Every reader already takes `CLOUDFIELD_<NAME>` first (`internal/envname`,
`scripts/install.sh:30-36`, `install.ps1` `Get-AetherEnv`). Advice: fix the
copy.

1. Readers: both names, for good. Help, usage, error text and docs name
   `CLOUDFIELD_<NAME>`; a message about a set variable names the one that
   was set. `install.ps1` keeps setting `AETHER_BIN` around `gui build`
   (`scripts/install.ps1:881-922`) because an installed older desktop app
   reads only that name.
2. Live server: the server reads `AETHER_NO_UPDATE_CHECK` from its env file;
   that is the server group's.
3. Downgrade: a CLI up to `v0.8.7-beta.14` reads only `AETHER_<NAME>`
   (`envname` arrived at `v0.8.7-beta.15`).
4. Half-finished: text only.
5. By hand: nothing; rename variables in your own profile when you like.
6. Hard-coded: scripts that set `AETHER_*` keep working.
7. Tests: `scripts/install-test.sh` (help text), `install-test.ps1`;
   `cmd/aether` update tests for the opt-out text.
8. Cost: 1 pull request. Risk: low.
9. Moves with: docs/install.md:48,770,867,1179, CONTRIBUTING.md, docs/testing.md.
10. Release step 1.
11. Release note: "Help and messages now name `CLOUDFIELD_*` variables; the
    `AETHER_*` names still work."

## 7. ssh files: `~/.ssh/aether_config`, the Include line, `~/.ssh/aether_known_hosts`, `HostKeyAlias aether`

Class a: `cloudfield ssh-config` prints "wrote ~/.ssh/aether_config"
(evidence/installed/client-ssh-config-run.txt), the Include sits at the top
of the person's `~/.ssh/config` with the comment
`… (aether ssh-config)` (`internal/cli/runssh.go:201`), ssh's host-key
errors name the known-hosts file. The alias is seen only inside those files.

Constraint found in the code: the binary that `ProxyCommand` runs writes the
host key (`TrustRunHostKey`, `runssh.go:245-251`, called from
`cmd/aether/ssh.go:111`) under the alias and file it was compiled with,
while ssh checks the alias and file the config names. If they differ, a
host key not yet trusted fails strict checking.

**Owner decision**: when the person's `~/.ssh/config` is edited. Options:
(a) only when they run `cloudfield ssh-config`; (b) also during
`cloudfield update`. Pick: (a), as today; `cloudfield update` rewrites only
the block file the CLI owns and prints `cloudfield ssh-config` once while
the old Include is in use.

1. Step 1 (accept): `TrustRunHostKey` writes one line naming both aliases
   (`cloudfield,aether <key>`) into `aether_known_hosts` and
   `cloudfield_known_hosts`. Step 2 (switch): `ssh-config` writes
   `~/.ssh/cloudfield_config` (`Host *.cloudfield *.aether`,
   `HostKeyAlias cloudfield`, `UserKnownHostsFile` naming both files),
   rewrites `aether_config` to a comment and
   `Include "<home>/.ssh/cloudfield_config"`, and in `~/.ssh/config`
   replaces exactly the two lines it wrote earlier with the new comment and
   Include. An Include the person moved or edited is left alone; it now
   reaches the new block through the rewritten `aether_config`. Old files are
   never deleted; the owner can name a date.
2. Live server: none. Sessions keep their host key (the server's).
3. Downgrade to the step-1 release: it writes both aliases, and its own
   `ssh-config` prepends its old Include (its exact line is missing), so
   both blocks work. Downgrade to `v0.10.0` after step 2: a server key not
   yet trusted fails with "Host key verification failed", because that
   binary writes only alias `aether`. Fix: run `aether ssh-config` with the
   older CLI; its Include goes first.
4. Half-finished: each file is replaced by rename (`replaceFile`,
   `runssh.go:216-238`). Order: new block file, then `aether_config`, then
   `~/.ssh/config`. Any prefix of that order leaves the old Include working.
5. By hand: `cloudfield ssh-config` once after step 2 (prompted).
6. Hard-coded: a `~/.ssh/config` that is a symlink into a dotfile repository
   is written through (as today); a dotfile tool that regenerates
   `~/.ssh/config` brings back the old Include, which still works through
   the rewritten `aether_config`.
7. Tests: `internal/cli/runssh_test.go`, `cmd/aether/ssh_test.go`. Add an
   end-to-end check with real OpenSSH and no server: `ssh -G <id>.aether`
   and `ssh -G <id>.cloudfield` against each layout (old Include only, new
   only, both, shimmed `aether_config`), asserting ProxyCommand,
   HostKeyAlias and UserKnownHostsFile. No test runs OpenSSH against these
   files today (`git grep 'ssh -G'` finds none in client tests).
8. Cost: 2 pull requests (accept; switch). Risk: medium (edits the
   person's ssh config, as `ssh-config` already does).
9. Moves with: section 8 (same files), section 1 (ProxyCommand path).
10. Release step 2.
11. Release note: "`cloudfield ssh-config` now writes
    `~/.ssh/cloudfield_config`; the old file includes it, so existing setups
    keep working."

## 8. The session host suffix `<session-id>.aether`

Class a: people type `ssh <id>.aether`, pick it in VS Code, Cursor and Zed
(docs/terminal.md:283-329), copy it from the dashboard
(`web/src/routes/run/open-in-editor.tsx:23,84`). Defined at
`internal/cli/runssh.go:26`; the desktop shell lets only links ending in
`.aether/workspace` out (`desktop/main.js:520`).

A host name lives as long as its session, so saved editor hosts age out on
their own. The risk is a new name shown to a laptop that does not resolve
it yet.

1. Step 1 (accept): `RunHostID` strips either suffix; the block file's Host
   line carries both patterns; the desktop allow-list accepts both (desktop
   group). `cloudfield update` rewrites the CLI's own block file so every
   updated laptop has both patterns without the person running anything.
   Step 3 (switch): `RunHostSuffix` becomes `.cloudfield`; the dashboard
   (`runHost`), `ssh-config` output (`cmd/aether/ssh.go:131`) and docs show
   it. `.aether` is accepted for good.
2. Live server: a dashboard from an updated server shows `.cloudfield`.
   It must not before step 1 is in a stable release, or a laptop with an
   older CLI gets "Could not resolve hostname <id>.cloudfield" and an older
   desktop shell silently refuses the editor link. A server that rolls back
   shows `.aether` again, still matched.
3. Downgrade: a CLI from before step 1 rejects `<id>.cloudfield`:
   "does not name a session" (`runssh.go:35-40`).
4. Half-finished: none; each piece is one constant or pattern.
5. By hand: `cloudfield ssh-config` if the dashboard's host does not
   resolve (the dialog already says so, `open-in-editor.tsx:86-88`).
6. Hard-coded: scripts and editor workspaces that store `<id>.aether` keep
   working while the session lives.
7. Tests: `runssh_test.go` (both suffixes), the dashboard unit test of
   `runHost`, `desktop` `node --test` (run by `make test-scripts`) for the
   allow-list, and the `ssh -G` check from section 7.
8. Cost: 2 pull requests (desktop allow-list, desktop group; emit in
   dashboard and CLI). The CLI accept is in section 7's first pull request.
   Risk: medium.
9. Moves with: section 7, `desktop/main.js:520`,
   `web/src/routes/run/open-in-editor.tsx`, docs/terminal.md and
   docs/security.md:988-1015.
10. Release step 3.
11. Release note: "Sessions are now `<session-id>.cloudfield` in ssh and
    editors; `.aether` still works."

## 9. Sync daemon service names: `aether-daemon`, `com.aether.daemon`, the Scheduled Task

Members: `~/.config/systemd/user/aether-daemon.service`, launchd label and
`~/Library/LaunchAgents/com.aether.daemon.plist`, Task Scheduler
`aether-daemon` with `%USERPROFILE%\aether-daemon.xml`
(`internal/syncd/service.go:9,66-68,87,99-101,148-150`), a second copy of
the task name (`internal/localops/desktop_handoff.go:35`), a placeholder
binary name for the path (`internal/localops/daemon.go:99`),
`scripts/install.ps1:771-783`. Class a: `cloudfield daemon install` prints
`systemctl --user … enable --now aether-daemon` (`cmd/aether/daemon.go:146`);
docs tell people to type the names (docs/install.md:782-786,1252-1254,
1436-1438,1468-1470; docs/edge-retire.md:482-484).

Installed units embed the binary path and omit `--remote` and `--user` when
they are `aether` (`internal/localops/daemon.go:46-50`; defaults at
`cmd/aether/daemon.go:57,59`). A unit carries no state file
(desktop-phone-syncd record). One unit per user.

**Owner decision**: (1) the macOS label. Options `ai.cloudfield.daemon`
(reverse of `cloudfield.ai`), `io.cloudfield.daemon` (matches the app ids'
`io.` prefix). Pick `ai.cloudfield.daemon`. (2) Migrate installed units
during `cloudfield update` or only print commands. Pick migrate: two units
for one repository mean two daemons pushing it, and the CLI gets the order
right where a person may not.

1. Step 1 (accept): `DaemonStatus` and `InstalledDaemonArgs` look for the new
   file, then the old; the Windows hand-off ends and starts whichever task
   exists; `install.ps1` names both tasks in its message. Step 2 (switch):
   new units are `cloudfield-daemon.service` with `Alias=aether-daemon.service`
   in `[Install]`, `ai.cloudfield.daemon`, and task `cloudfield-daemon`.
   `cloudfield update` and `cloudfield daemon install` migrate an old unit:
   read its arguments, re-render them with the new binary path (section 1)
   and with `--user` and `--remote` written out, then
   - Linux: write the new file; if the old unit is enabled:
     `systemctl --user disable --now aether-daemon`, remove the old file,
     `systemctl --user daemon-reload`,
     `systemctl --user enable --now cloudfield-daemon` (which creates the
     alias link, so `systemctl --user restart aether-daemon` keeps working);
   - macOS: `launchctl unload -w ~/Library/LaunchAgents/com.aether.daemon.plist`,
     remove it, write the new plist,
     `launchctl load -w ~/Library/LaunchAgents/ai.cloudfield.daemon.plist`;
   - Windows: `schtasks /End /TN aether-daemon`,
     `schtasks /Delete /TN aether-daemon /F`, write
     `%USERPROFILE%\cloudfield-daemon.xml`,
     `schtasks /Create /TN cloudfield-daemon /XML "%USERPROFILE%\cloudfield-daemon.xml"`,
     `schtasks /Run /TN cloudfield-daemon`, remove `aether-daemon.xml`.
   A unit that was written but never enabled is renamed and stays off.
   Never from `daemon run`, which runs inside the unit.
2. Live server: none. The daemon stops for seconds while the unit is
   replaced; it pushes on the next branch event.
3. Downgrade to the step-1 release: it knows both names. Downgrade to
   `v0.10.0`: Linux finds the alias link at the old path and reports the
   unit installed; macOS and Windows report none, and the dashboard offers
   Install, which would add a second unit. The release note warns. The
   older Windows hand-off ends only `aether-daemon`, so the daemon keeps
   running the old file until the next sign-in.
4. Half-finished: order is new file, stop and disable old, enable and start
   new, remove old file. Stopped between the second and third: no daemon
   runs until the next `cloudfield update` or `daemon install`, which finds
   the new file not enabled and the old gone, and finishes.
5. By hand: where `systemctl --user` has no session bus (an ssh login
   without lingering) or `launchctl` refuses, the CLI prints the commands
   above and changes nothing more.
6. Hard-coded: `systemctl --user … aether-daemon` works through the alias;
   whether `journalctl --user -u aether-daemon` follows an alias is not
   known (test with systemd). Breaks: `launchctl kickstart -k
   gui/$(id -u)/com.aether.daemon`, `schtasks /Run /TN aether-daemon`,
   monitoring keyed on the names. No alias exists for launchd or Task
   Scheduler.
7. Tests: `internal/syncd` and `internal/localops` (`daemon_unit.go` parse of
   both names); a test with stub `systemctl`, `launchctl` and `schtasks` on
   PATH that records the calls and their order, in the style of
   `scripts/install-test.sh`; `scripts/update-smoke.ps1` already registers
   a stand-in `aether-daemon` task (`:60,301-333`): after the update the
   task is `cloudfield-daemon` and running, and after a downgrade to
   `-PublishedCli` the hand-off still works.
8. Cost: 2 pull requests (accept; switch and migrate). Risk: medium.
9. Moves with: section 1 (binary path), section 4 (Windows path), the git
   group's remote and SSH user defaults (units must spell them out before
   any default changes).
10. Release step 2.
11. Release note: "The sync daemon's service is now `cloudfield-daemon`
    (macOS: `ai.cloudfield.daemon`); `cloudfield update` moves an installed
    one. On Linux `aether-daemon` still names it."

## 10. Sync conflict twins `*.aether-conflict`

Class a: written into the person's own project, named in the error
"local versions preserved as *.aether-conflict"
(`internal/overlay/conflict.go:21,45`), docs/install.md:1518.

1. New twins end in `.cloudfield-conflict`; the sync ignores both patterns
   (`internal/overlay/overlay.go:157`) for good, because old twins stay in
   people's trees until they delete them.
2. Live server: the ignore lives in the CLI's sync configuration; the server
   is not involved.
3. Downgrade: an older CLI does not ignore `.cloudfield-conflict` and would
   sync a twin into the session's checkout as a normal file.
4. Half-finished: none.
5. By hand: nothing; delete twins after resolving, as today.
6. Hard-coded: a `.gitignore` line `*.aether-conflict` does not cover new
   twins.
7. Tests: `internal/overlay` tests.
8. Cost: 1 pull request. Risk: low.
9. Moves with: nothing.
10. Release step 1.
11. Release note: "Sync conflict copies are now `*.cloudfield-conflict`."

## 11. Cache directories `aether`

Members: `<cache>/aether/update` (`internal/selfupdate/update.go:319`),
`<cache>/aether/node` (`internal/localops/node.go:79`),
`<cache>/aether/desktop-build` (`internal/localops/desktop.go:136`);
`<cache>` is `~/.cache`, `~/Library/Caches` or `%LOCALAPPDATA%`. Class a:
`du`, the uninstall docs (docs/install.md:1448), the lock error text.

1. New CLIs use `<cache>/cloudfield/...`. After its first successful
   desktop build in the new directory, the CLI removes the old one; an
   older CLI recreates its own if it ever runs. `install.ps1`'s list of
   directories `-BinDir` may not be inside (`scripts/install.ps1:1200-1201`)
   names both.
2. Live server: none.
3. Downgrade: an older CLI uses its own directory and redownloads.
4. Half-finished: a cache; any state is rebuilt.
5. By hand: nothing.
6. Hard-coded: cache cleaners and backup excludes for `~/.cache/aether`.
   Two CLI versions building at once no longer share `.build-lock`; they
   build in different directories.
7. Tests: `internal/localops` desktop build tests; `install-test.ps1` for the
   blocked list.
8. Cost: 1 pull request. Risk: low. The first desktop build after the
   update downloads Node and packages again.
9. Moves with: section 4 on Windows.
10. Release step 1.
11. Release note: "Caches moved to `~/.cache/cloudfield`; the first desktop
    build after this update downloads again."

## 12. `.aether-profile-ignore`

Class a: a person creates the file by hand in an agent's config folder;
`cloudfield config ls` names it (`cmd/aether/config.go:202,310`);
docs/environment-home.md:279.

The CLI applies its patterns (`internal/cli/profile/ignore.go:11`,
`walk.go:156,216`); the server only skips the file itself
(`internal/memberhome/config.go:305,619,1042`). The risk is a person who
names the file `.cloudfield-profile-ignore` and then pushes with a CLI that
reads only the old name: the files it lists are uploaded.

1. Step 1: the CLI reads both names and applies the union of their
   patterns; the server skips both names (server group). The file is never
   renamed for the person. Step 3: `config ls` text and docs name
   `.cloudfield-profile-ignore`. Both names read for good.
2. Live server: a server before step 1 imports a `.cloudfield-profile-ignore`
   as a normal profile file (its content is patterns, not secrets).
3. Downgrade: an older CLI ignores the new name (the risk above). That is
   why the text waits for step 3.
4. Half-finished: none.
5. By hand: nothing; renaming the file is optional.
6. Hard-coded: dotfile repositories holding the old name keep working.
7. Tests: `internal/cli/profile` walk tests; `internal/memberhome` config
   import tests.
8. Cost: 2 pull requests (accept in CLI and server; text). Risk: medium (a
   privacy file).
9. Moves with: the server group's member-home import.
10. Release step 3.
11. Release note: "The profile ignore file may now be named
    `.cloudfield-profile-ignore`; the old name still works."

## 13. `aether-login-exit`

Class a: `agent login` types `<command>; echo aether-login-exit $?; exit`
into the session terminal (`cmd/aether/agent_login.go:22,177`); the person
sees it in the sign-in tab.

1. Rename to `cloudfield-login-exit`. The same CLI process writes and reads
   the marker (`followLogin`, `agent_login.go:176-182`); `--attach` does not
   read it. No compatibility needed.
2-6. Nothing on the server, nothing by hand, no state.
7. Tests: `cmd/aether` agent login tests.
8. Cost: inside the copy pull request of section 15. Risk: low.
9. Moves with: nothing.
10. Release step 1.
11. Release note: none needed.

## 14. The update command an upgrade-required refusal names

Members: `protocol.UpdateCommand = "aether update"`
(`internal/protocol/protocol.go:206`), the refusal text
"this aether is %s … run `%s`" (`:238-240`), sent by the server to a client
below its floor (`internal/sshd/clientgate.go:65-78`); the CLI's own next
step (`cmd/aether/status.go:178`); the CLI's match on server text
`"aether server update"` (`cmd/aether/register.go:84`). Class a: a person
reads and runs the command. Readers: old clients print the message
verbatim (`protocol.go:224-226`); no reader of the `Command` data field was
found (`git grep min_client_version`: `web/src/components/update-gate.tsx`
and the Android `GateCheck.kt` read other fields).

Trap: the refused client is old by definition. `cloudfield` exists only
from `v0.8.7-beta.15`; a refused `v0.8.7-beta.14` told to run
`cloudfield update` gets "command not found".

1. The server names `cloudfield update` when the client's banner version is
   `v0.8.7-beta.15` or newer and `aether update` otherwise, including the
   no-version case (`legacyClientVersion`, `clientgate.go:25,72`). The text
   says "this client". The CLI prints `cloudfield update`. `register.go`
   matches both `aether server update` and `cloudfield server update` before
   the server group changes that wording (`internal/scheduler/github.go:442`,
   `internal/localgw/update.go:242`).
2. Live server: after a server update, old clients still get a command that
   exists on them. A rolled-back server sends the old text.
3. Downgrade: an older CLI talking to a newer server that says
   `cloudfield server update` does not match it and adds its own hint; the
   message is longer, not wrong.
4. Half-finished: none.
5. By hand: nothing.
6. Hard-coded: scripts that grep "aether update" in refusals (not known to
   exist).
7. Tests: `internal/sshd` client gate tests for each version class;
   `cmd/aether` register tests for both strings.
8. Cost: 1 pull request. Risk: low.
9. Moves with: the server group's "aether server update" texts.
10. Release step 1, and the CLI side ships no later than the server text.
11. Release note: none needed.

## 15. Leftover text: CLI output

Fixed by the copy sweep; no migration. Counted on `main` with
`git grep -E '"[^"]*\baether\b[^"]*"|\x60[^\x60]*\baether\b[^\x60]*\x60'`
over non-test files, comment lines dropped: 359 lines in
`cmd/aether` (235), `internal/localops` (51), `internal/cli` (23),
`internal/selfupdate` (19), `internal/localgw` (18), `internal/syncd` (7),
`internal/overlay` (5), `internal/macinstall` (1). The count includes the
name constants designed above. Seen most: the error prefix
`aether:` (`cmd/aether/main.go:27`), `aether <version>` from
`cloudfield version` (`:72`), `ErrNotLinked` (`internal/cli/config.go:252`),
`aether daemon: syncing` (`cmd/aether/daemon.go:109`),
`rerun \`aether sync\`` (`internal/overlay/conflict.go:45`),
`sudo aether update` (`cmd/aether/update.go:462`), the macOS dialog
(`internal/selfupdate/update.go:246`), and the dashboard's
`aether ssh-config` (`web/src/routes/run/open-in-editor.tsx:88`).

Program readers checked: the Windows start check runs `version` and reads
only the exit status (`internal/selfupdate/selfupdate.go:223-228`);
`scripts/update-smoke.ps1:552-553` matches the version number, not the word;
`scripts/install-test.sh:645` asserts `^aether install:` and changes with
section 16; `register.go:84` is section 14. Printed commands must name a
command the reader has: the CLI's own output may say `cloudfield` because
`Link` creates it on every update and prints the `ln -s` line when it cannot.

Docs lines that name this group's names (excluding `docs/plans/`): 84, in
docs/install.md (29), docs/terminal.md (14), CONTRIBUTING.md (7),
docs/dashboard-frontend.md (6), docs/security.md (5), docs/testing.md (5),
docs/edge-retire.md (4), docs/local-gateway.md (4), and 8 more files with
1-2 each. They change with each migration above.

## 16. Leftover text: installer output

`aether install: <message>` (`scripts/install.sh:57,62`), the header
comment "Aether installer" (`:2`), `install.ps1` output
`aether install: windows/…` (`scripts/install.ps1:1219`) and messages
naming `aether` (46 quoted-string lines in `install.ps1`, 22 output lines
in `install.sh`). Both scripts are fetched from `main` on every run, so a
fix reaches everyone at once. `scripts/install-test.sh:645` changes with it.

## 17. Leftover text: `%TEMP%\aether-install.ps1`

docs/install.md:291-292 downloads the installer to that name. Doc text
only; nothing reads the file name.

## Class b: why each stays

- Internal variables `AETHER_SHELL_EXE`, `AETHER_SHELL_QUITS_ON_76` (set by
  the desktop shell for its child, `desktop/main.js:173`),
  `AETHER_PACKAGED`, `AETHER_RESOLV_CONF` (set by the Android app,
  `Gateway.kt:64-65`), `AETHER_KEEP_OLD` (set by the old binary for the new
  one, `internal/selfupdate/selfupdate.go:216-224`), installer test seams
  `AETHER_TTY`, `AETHER_UNIT_PATH`, `AETHER_SYSTEM_BIN_DIR`
  (`scripts/install.sh:48-50`), and `AETHER_LATEST_URL`, `AETHER_API_URL`,
  `AETHER_INSTALL_UNSET` (`scripts/install.ps1:1067,1151,1153`). Each is set
  by one program for another, and the setter is often an installed older
  app or binary. To see one: read the child process's environment
  (`/proc/<pid>/environ`) or the scripts.
- Temporary and set-aside names: `.aether-update-probe-*`,
  `.aether.update.XXXXXX`, `.aether.update-*` and `.aether-server.update-*`
  (built from the file name), `.aether-staging-*`, `.aether-old-*`,
  `.aether-probe-*`, `.aether-retired-*`, `.aether-desktop-*.zip`,
  `.aether-ssh-config-*`, `.aether-install-*` (install.ps1), and the live
  sync's `aether-overlay-*` temp directory, `aether-overlay` label and
  `aether-run` fake host (`internal/overlay/overlay.go:69,114,160`). Each
  exists for the length of one operation, and cleanup globs would have to
  match both prefixes forever to rename them. To see one: list the
  directory (with hidden files) after an interrupted update or a killed
  `cloudfield sync --live`; on Windows, dot names are not hidden.

## Records that belong to other groups

Listed in `client.json` with "see group …", not designed here: git remote
`aether`, the SSH user `aether`, `edge.aether.invalid` and the daemon's
`--remote`/`--user` defaults (git); the desktop launcher, `aether-desktop`,
`aether-cli.json`, the legacy desktop names and the `aether://` scheme
(desktop-phone); `AETHER_RELEASE_SIGNING_KEY` and release file names
(releases-updater); the `SSH-2.0-Aether` banner (edge); `aether-server` as
the client sees it (server-data); `cmd/aether` and Go identifiers
(source-repo).

## Pull requests in order

Step 1, each alone: (1) persisted paths name `cloudfield`; (2) config
directory move; (3) Windows `cloudfield.exe`; (4) variable copy; (5) ssh
accept: both aliases and both suffixes; (6) daemon accept both names;
(7) conflict suffix; (8) cache directories; (9) profile-ignore accept, CLI
and server; (10) refusal command by client version; (11) copy sweep with
the login marker and installer output; (12) Linux and macOS file swap in
the CLI; (13) `install.sh` layout. Desktop group: shell looks in both
Windows directories and allows both suffixes.
Step 2: (14) ssh switch; (15) daemon switch and migration;
(16) `install.ps1` directory move.
Step 3: (17) emit `.cloudfield`; (18) profile-ignore text.
Total: 18 in this group plus 2 in the desktop-phone group, 20 as counted in
`client.json`.

## Not known

- Whether `journalctl --user -u <alias>` follows a systemd alias.
- Whether Go's `filepath.EvalSymlinks` resolves a Windows junction in the
  Go version this repository builds with, and what `os.Executable` returns
  through one. Found out with a test in the `windows-install` workflow.
- Whether a macOS CI job runs the installer tests.
- External scripts that parse CLI output: none found in this repository.
