# Environment terminal and save

Each member has an environment: a sandbox of their own on the server, opened from Environment in the dashboard or with `cloudfield terminal`. The home directory persists and every session shares it; everything outside it reaches new sessions only after Save environment commits the sandbox as the member's image.

## Sub-features

- `env-open` starts the environment terminal on first open.
- `env-type` runs commands typed into the terminal.
- `env-save` saves the environment as the image new sessions start from.
- `env-actions` offers `Forward port`, `Stop environment…` and, once saved, `Reset to standard…`.
- `env-cli` does the same with `cloudfield terminal exec`, `cloudfield terminal status` and `cloudfield env save`.

## How to get to it (user POV)

- Desktop: `navigation "Main navigation"` > button `Environment` (exact), or `g` then `e`. On a narrow screen it sits under `More navigation`.
- The region `Environment terminal` shows `Your environment starts on first open` and button `Open` (exact) until started.
- Terminal: `cloudfield terminal` (interactive), `cloudfield terminal exec <command>...`, `cloudfield terminal status`, `cloudfield terminal stop`, `cloudfield env save`, `cloudfield env reset`.

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md). No environment has been opened yet on a fresh launch.

- **Open.** Click `Environment`, then in region `Environment terminal` button `Open`. A status `Starting your environment` shows, then hides (allow 60 s).
- **Type.** Click `.xterm-screen` in the region and `page.keyboard.type('echo verify-env > ~/marker.txt; cat ~/marker.txt\n')`. `.xterm-rows` contains `verify-env`. The page header reads `Installs here reach agents after you save.`
- **Save.** Click button `Save environment` (it reads `Saving…` while busy). The text `Saved - new sessions use this environment` shows within seconds. Menu button `Environment actions` now holds `Reset to standard…`. Second view: `rpc('terminal.status')` answers `running: true`, `image: 'busybox:1.36'` and `saved_image: 'aether/member-<member-id>:<tag>'`.
- **CLI.** `$H cli <run> -- cloudfield terminal exec sh -c 'uname -a'` prints the sandbox's `uname`; it starts the environment if it is stopped. `$H cli <run> -- cloudfield terminal status` prints `status	running`, `image	busybox:1.36` (or the saved image), `started` and `tabs	main`. `$H cli <run> -- cloudfield env save` prints `saved aether/member-<member-id>:<tag>` and `new sessions and terminals start from this environment`.
- **Second view.** `docker images --filter reference=aether/member-<member-id>` lists the saved image.
- **Proof.** `shot` the terminal with the typed output and the saved status; the CLI calls are in `cli-transcript.txt`.

## Gotchas

- The image is `busybox:1.36` here, and the terminal runs as `uid=1000(aether)`: `touch /usr/local/bin/verify-env` answers `touch: /usr/local/bin/verify-env: Permission denied`, and there is no package manager. So "install a tool, save, see it in a new session" cannot be shown on this instance; the save itself (status, `saved_image`, the Docker image) can. Report the new-session half as unverified with that reason.
- Files under `$HOME` persist without saving, so a marker in the home proves nothing about the save. `/tmp` is never saved.
- `Save environment` appears only while the terminal runs; saving pauses it for a few seconds.
- `cloudfield env save` with the terminal stopped fails with `environment terminal is not running`.
- No end-to-end spec clicks `Save environment`; the handles above come from `web/src/routes/environment/terminal-dock.tsx` and were driven on this skill's instance, as were the CLI commands.
- `cleanup` removes the `aether/member-<member-id>` images and the `aether-run-aether-terminal-<member-id>` container.
- Phone: this recipe was driven on desktop only, so a phone run is unverified until one covers it. Its key entry points are unreachable there (README, "Driving conventions"); a phone has the bottom bar `Main navigation` (`Needs you`, `Sessions`, `New session`, `Assistant`, `More pages`), not the desktop top bar.
