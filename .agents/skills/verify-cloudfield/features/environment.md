# Environment terminal and save

Each member has an environment: a sandbox of their own on the server, opened from Environment in the dashboard or with `cloudfield terminal`. The home directory persists and every session shares it; everything outside it reaches new sessions only after Save environment commits the sandbox as the member's image.

## Sub-features

- `env-open` starts the environment terminal on first open.
- `env-type` runs commands typed into the terminal.
- `env-save` saves the environment as the image new sessions start from.
- `env-actions` offers `Stop…` on the page's toolbar, and `Forward port` and, once saved, `Reset to standard…` in its menu.
- `env-cli` does the same with `cloudfield terminal exec`, `cloudfield terminal status` and `cloudfield env save`.
- `env-home-locks` lists the locks on a file in the home and who holds them with `cloudfield home locks <path>`.

## How to get to it (user POV)

- Desktop: `navigation "Main navigation"` > button `Environment` (exact), or `g` then `e`. On a narrow screen it sits under `More navigation`.
- Phone: `navigation "Main navigation"` > button `More pages` opens dialog `More`; its button `Environment` (exact).
- The region `Environment terminal` shows `Your environment starts on first open` and button `Open` (exact) until started.
- Button `Stop…` while it runs opens an alert dialog with button `Stop environment`. Menu button `Environment actions`, shown when it has an item: `Forward port` while it runs on a gateway that can forward, `Reset to standard…` once an image is saved (also while stopped), which opens alert dialog `Reset to the standard image?` with button `Reset to standard`.
- Terminal: `cloudfield terminal` (interactive), `cloudfield terminal exec <command>...`, `cloudfield terminal status`, `cloudfield terminal stop`, `cloudfield env save`, `cloudfield env reset --yes`.

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md). No environment has been opened yet on a fresh launch.

- **Open.** Click `Environment`, then in region `Environment terminal` button `Open`. A status `Starting your environment` shows, then hides and `Save environment` shows: 2.8 s on a phone and 26 s on desktop in the maintenance pass. At load average 8.5 to 9.4 on 8 CPUs (doctor before and after), with seven earlier sessions still open, one desktop open showed no `Save environment` within the drive's 60 s, and `cloudfield terminal status` then printed `status	stopped`; after those sessions were closed, the retry took 26 s. So allow 3 minutes.
- **Type.** Click (phone: tap) `.xterm-screen` in the region and `page.keyboard.type('echo verify-env > ~/marker.txt; cat ~/marker.txt\n')`. `.xterm-rows` contains `verify-env`. While no image is saved, `Installs here reach agents after you save.` shows (in the page header on desktop).
- **Save.** Click button `Save environment` (a spinner takes its icon while busy). The status `Saved - new sessions use this environment` shows (3 to 34 s in the maintenance pass) and the hint is gone. Menu button `Environment actions` now holds `Reset to standard…`. Second view: `rpc('terminal.status')` answers `running: true`, `image: 'busybox:1.36'` and `saved_image: 'cloudfield/member-<member-id>:<tag>'`.
- **CLI.** `$H cli <run> -- cloudfield terminal exec uname -a` prints the sandbox's `uname -a`; it starts the environment if it is stopped. `$H cli <run> -- cloudfield terminal status` prints `status	running`, `image	busybox:1.36`, `saved image	cloudfield/member-<member-id>:<tag>` once saved, `started` and `tabs	main`. `$H cli <run> -- cloudfield env save` prints `saved cloudfield/member-<member-id>:<tag>` and `new sessions and terminals start from this environment`.
- **Stop and reset.** `Stop…` > `Stop environment`: `terminal.status` answers `running: false`, `Stop…` is gone and the menu holds only `Reset to standard…`. `Environment actions` > `Reset to standard…` > `Reset to standard`: `saved_image` is gone and `cloudfield terminal status` prints only `status	stopped`. From the terminal: `$H cli <run> -- cloudfield env reset --yes` prints `environment reset to the standard image`.
- **Second view.** `docker images --filter reference=cloudfield/member-<member-id>` lists the saved image, and nothing after a reset.
- **Home locks.** Launch a session with `$H cli <run> -- cloudfield session "<task>" --agent mock --no-wait`, then send it `run: touch ~/lockme ~/free; (flock -x ~/lockme sleep 300 >/dev/null 2>&1 &)` with `cloudfield message <run-id>` and `cloudfield wait <run-id>`. `$H cli <run> -- cloudfield home locks lockme` prints a table whose row reads `flock  write  whole file  your session  <run-id>  <state>`; `home locks free` prints `no lock on free`; `home locks ../x` exits 1 with `cloudfield: rpc error -32001: "../x" is not a path inside the home`. A session launched from the CLI on the mock has no title, so the holder reads `your session`.
- **Proof.** `shot` the terminal with the typed output, the saved status, the stopped and the reset page; the CLI calls are in `cli-transcript.txt`.

## Gotchas

- The image is `busybox:1.36` here, and the terminal runs as `uid=1000(cloudfield)`: `touch /usr/local/bin/verify-env` answers `touch: /usr/local/bin/verify-env: Permission denied`, and there is no package manager. So "install a tool, save, see it in a new session" cannot be shown on this instance: report the tool half as unverified with that reason. The save itself (status, `saved_image`, the Docker image) can, and so can the image a new session gets: in a spot check, after `cloudfield env save` and before a reset, `cloudfield session "<task>" --agent mock --no-wait` started container `cloudfield-run-<run-id>` whose `sudo docker inspect` showed `Config.Image` `cloudfield/member-<member-id>:<tag>` and the saved image's id, not `busybox:1.36`'s. New sessions are now named `cloudfield-run-<run-id>`.
- Files under `$HOME` persist without saving, so a marker in the home proves nothing about the save. `/tmp` is never saved.
- `Save environment` appears only while the terminal runs; saving pauses it for a few seconds.
- `cloudfield env save` with the terminal stopped exits 1 with ``cloudfield: rpc error -32002: terminal: environment terminal is not running; open it first: open it with `cloudfield terminal` (or the dashboard), check your changes are there, then save``.
- `cloudfield env reset` without `--yes` asks only on a terminal; through `$H cli` it exits 1 with `cloudfield: --yes is required because cloudfield env reset destroys your Environment's sandbox, unsaved changes and saved image: cloudfield env reset --yes` (cmd/cloudfield/env.go).
- `cloudfield terminal exec` joins its arguments with spaces into one command line, as `ssh` does, so `terminal exec sh -c 'uname -a'` runs `sh -c uname -a` and prints only `Linux`.
- `g` then `e` does nothing until the dashboard has its capabilities (the `g` sequences bind only to pages the gateway serves, `web/src/components/shell/nav-shortcuts.ts`): wait for the `Environment` button before pressing them.
- No end-to-end spec clicks `Save environment`; the handles above come from `web/src/routes/environment/terminal-dock.tsx` and were driven on this skill's instance, as were the CLI commands.
- `cleanup` removes the `cloudfield/member-<member-id>` images and the `cloudfield-run-terminal-<member-id>` container (or `cloudfield-run-cloudfield-terminal-<member-id>` from an older server).
- Phone: every bullet above was driven at `--viewport phone` with taps, typing included (`page.keyboard.type` after tapping `.xterm-screen`). `g` then `e` is unreachable there (README, "Driving conventions").
