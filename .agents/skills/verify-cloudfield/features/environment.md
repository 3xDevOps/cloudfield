# Environment terminal and save

Each member has an environment: a sandbox of their own on the server, opened from Environment in the dashboard or with `cloudfield terminal`. The home persists independently. Save environment commits image changes for new sessions.

## Sub-features

- `env-open` starts the environment terminal on first open.
- `env-type` runs commands typed into the terminal.
- `env-save` saves the environment as the image new sessions start from.
- `env-actions` offers `Stop…` on the page's toolbar, and `Forward port` and, once saved, `Reset to standard…` in its menu.
- `env-cli` does the same with `cloudfield terminal exec`, `cloudfield terminal status` and `cloudfield env save`.
- `env-home-locks` lists the locks on a file in the home and who holds them with `cloudfield home locks <path>`.

## How to get to it (user POV)

- Desktop: `navigation "Main navigation"` > button `Environment` (exact), or `g` then `e`.
- Phone: `navigation "Main navigation"` > button `More pages` opens dialog `More`; its button `Environment` (exact).
- The region `Environment terminal` shows `Your environment starts on first open` and button `Open` (exact) until started.
- Button `Stop…` while it runs opens an alert dialog with button `Stop environment`. Menu button `Environment actions`, shown when it has an item: `Forward port` while it runs on a gateway that can forward, `Reset to standard…` once an image is saved (also while stopped), which opens alert dialog `Reset to the standard image?` with button `Reset to standard`.
- Terminal: `cloudfield terminal` (interactive), `cloudfield terminal exec <command>...`, `cloudfield terminal status`, `cloudfield terminal stop`, `cloudfield env save`, `cloudfield env reset --yes`.

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md). No environment has been opened yet on a fresh launch.

- **Open.** Click `Environment`, then `Open` in the `Environment terminal` region. Wait for `Starting your environment` to disappear and `Save environment` to appear. On timeout, check `doctor` and `cloudfield terminal status`.
- **Type.** Click (phone: tap) `.xterm-screen` in the region and `page.keyboard.type('echo verify-env > ~/marker.txt; cat ~/marker.txt\n')`. `.xterm-rows` contains `verify-env`. While no image is saved, `Installs here reach agents after you save.` shows (in the page header on desktop).
- **Save.** Click button `Save environment` (a spinner takes its icon while busy). The status `Saved - new sessions use this environment` shows and the hint is gone. Menu button `Environment actions` now holds `Reset to standard…`. Second view: `rpc('terminal.status')` answers `running: true`, `image: 'busybox:1.36'` and `saved_image: 'cloudfield/member-<member-id>:<tag>'`.
- **CLI.** `$H cli <run> -- cloudfield terminal exec uname -a` prints the sandbox's `uname -a`; it starts the environment if it is stopped. `$H cli <run> -- cloudfield terminal status` prints `status	running`, `image	busybox:1.36`, `saved image	cloudfield/member-<member-id>:<tag>` once saved, `started` and `tabs	main`. `$H cli <run> -- cloudfield env save` prints `saved cloudfield/member-<member-id>:<tag>` and `new sessions and terminals start from this environment`.
- **Stop and reset.** `Stop…` > `Stop environment`: `terminal.status` answers `running: false`, `Stop…` is gone and the menu holds only `Reset to standard…`. `Environment actions` > `Reset to standard…` > `Reset to standard`: `saved_image` is gone and `cloudfield terminal status` prints only `status	stopped`. From the terminal: `$H cli <run> -- cloudfield env reset --yes` prints `environment reset to the standard image`.
- **Second view.** `docker images --filter reference=cloudfield/member-<member-id>` lists the saved image, and nothing after a reset.
- **Home locks.** Launch a session with `$H cli <run> -- cloudfield session "<task>" --agent mock --no-wait`, wait until the mock is idle and check that the test image provides `flock`. Then send it `run: touch ~/lockme ~/free; (flock -x ~/lockme sleep 300 >/dev/null 2>&1 &)` with `cloudfield message <run-id> '<text>'`. `cloudfield wait <run-id>` exits 4 when parked. Poll for the lock. `$H cli <run> -- cloudfield home locks lockme` prints a table whose row reads `flock  write  whole file  your session  <run-id>  <state>`; `home locks free` prints `no lock on free`; `home locks ../x` exits 1 with `cloudfield: rpc error -32001: "../x" is not a path inside the home`. The holder can include a quoted session title.
- **Proof.** `shot` the terminal with the typed output, the saved status, the stopped and the reset page; the CLI calls are in `cli-transcript.txt`.

## Gotchas

- The harness uses `busybox:1.36`. Check `id`, write access and available tools first. If unable to install a tool, mark that check unverified. To check the saved image, launch a new `mock` session before reset. Compare `Config.Image` and the image ID of its container with the saved tag and ID.
- Files under `$HOME` persist without saving, so a marker in the home proves nothing about the save. Avoid temporary mounts such as `/tmp` as evidence.
- `Save environment` appears only while the terminal runs.
- `cloudfield env save` with the terminal stopped exits 1 with ``cloudfield: rpc error -32002: terminal: environment terminal is not running; open it first: open it with `cloudfield terminal` (or the dashboard), check your changes are there, then save``.
- `cloudfield env reset` without `--yes` asks only on a terminal; through `$H cli` without a PTY it exits 1 with `cloudfield: --yes is required because cloudfield env reset destroys your Environment's sandbox, unsaved changes and saved image: cloudfield env reset --yes` (cmd/cloudfield/env.go).
- `cloudfield terminal exec` joins its arguments with spaces into one command line, as `ssh` does, so `terminal exec sh -c 'uname -a'` runs `sh -c uname -a` and the inner shell treats `-a` as its name.
- `g` then `e` does nothing until the dashboard has its capabilities (the `g` sequences bind only to pages the gateway serves, `web/src/components/shell/nav-shortcuts.ts`): wait for the `Environment` button before pressing them.
- Check the save control against `web/src/routes/environment/terminal-dock.tsx`. Record the result in both the dashboard and CLI.
- `cleanup` removes the `cloudfield/member-<member-id>` images and the `cloudfield-run-terminal-<member-id>` container (including the older container name).
- Phone: use `--viewport phone`, tap `.xterm-screen` before typing with `page.keyboard.type`. Exclude the keyboard shortcut `g` then `e` from touch-only proof.
