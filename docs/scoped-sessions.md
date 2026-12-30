# Scoped sessions
If you administer a machine shared by people who don’t trust each other, limit each session to selected home files and keep the member’s GitHub login out of it.

A session runs one task in a sandbox. Normally it mounts the member’s
[home](environment-home.md). With `scoped-sessions`, each new sandbox gets
its own home. An ordinary idle stop keeps disks and drops running processes.
[Memory pressure](failure-handling.md#recover-from-memory-pressure) can
still put memory on disk.

## Enable scoped sessions

1. On the **server host**, run `sudo cloudfield-server config show`. Check for
   `session-runtime` set to `vm` and `vm-unload-after` above zero (default
   `1h`). Without [VM sessions](environments.md#sessions-in-virtual-machines)
   launches fail. A zero timeout prevents startup with this option.

2. Have members [save their environments](environments.md#save-the-environment)
   first. Cloudfield removes old environment terminals and loses unsaved
   changes. Existing full-home sessions keep that access until they sleep.
   Cloudfield releases their sandboxes then, keeping sessions and committed
   work. It refuses messages that would wake an old sandbox. Send the
   message again after release to start a scoped one.

3. On the **server host**, enable the option (off by default).

   ```sh
   sudo cloudfield-server config set scoped-sessions true
   sudo systemctl restart cloudfield-server
   sleep 10
   systemctl is-active cloudfield-server
   sudo journalctl -u cloudfield-server -n 30 --no-pager
   ```

   Check for `active` and read the latest log entries for startup errors.
   The service can appear active before setup finishes. Open **Environment**
   in the dashboard. Each new shell should show this warning.

   ```text
   While this terminal is open, the machine it runs on can read and change your home files. Your agent logins and the credential files Cloudfield knows of are hidden from it. Other secrets in your home are not.
   ```

## Check it

In a **new session’s terminal**, inspect names without printing credentials.

```sh
ls -a ~
test ! -e ~/.ssh && echo 'No .ssh directory'
gh auth status
```

Expect the agent’s files, `.local` and possibly `.gitconfig`. Check for
`No .ssh directory`. Expect no GitHub login unless you configure a
[repository token broker](#github-access). With a broker, check for its
account and look for token errors in the session timeline.

## What a scoped session sees of the home

Cloudfield removes the private home (mode `0700`) with the sandbox.
It mounts only the following paths from the member’s home. It selects
individual entries in mixed directories and follows no symlinks.

| Path | Access and persistence |
| --- | --- |
| Selected agent’s login files and conversation folders | Read-write. Isolated sessions keep conversations locally and read directory logins without writing. Only omp sessions reach the omp login broker. |
| Agent settings, install directory, `~/.local/bin`, `~/.local/lib` | Read-only. New top-level settings files appear in the next sandbox. Make persistent installs, dotfile changes and agent permission choices in **Environment**. |
| `~/.gitconfig` | Read-only copy at sandbox creation. Cloudfield omits links, unreadable files and sensitive configurations listed below. |
| Agent account settings | The session has its own copy. It gets no account backups such as `~/.claude/backups`. |
| Other logins, `~/.ssh`, `~/.gnupg`, GitHub credentials and remaining dotfiles | Absent. This covers shipped, server-defined and member-defined agents. |

[Carried sessions](security.md#carried-sessions) keep their more limited
home and server-written Git configuration.

### Install tools for one sandbox

In a new scoped session, `npm install -g` and `cargo install` default to
`~/.cloudfield-tools` in the private home. Cloudfield adds a number if an
agent uses that directory. The image, workspace or agent profile can
override each [install prefix](environment-home.md#what-persists).

Cloudfield appends the private prefix’s `bin` directory to `PATH`. Check
`command -v TOOL` with the executable’s name. If an earlier program wins,
run the new one by its full path. Removing the sandbox removes these tools.
For a lasting install, use [Environment](environments.md#install-tools-in-your-environment).

### Sign in

On **Agents**, choose your coding agent. Copy the `cloudfield agent login`
command shown for it. On **your computer**, run that command and complete
sign-in. Check that the agent offers **Run**. If you see **See why**,
check the restrictions below. The dashboard never attaches to a default
sign-in or submits a default API key here.

| Case | Result or recovery |
| --- | --- |
| Default Claude Code or Codex | A temporary sandbox sees the program and the login it creates, without the member’s account file. After cleanup the server saves the login and Claude account keys in `~/.claude.json` for Claude. It keeps the old login if nothing was saved, refuses links and checks the old file is unchanged. |
| Anthropic Console | A Console sign-in in account settings or `~/.config/anthropic` alone cannot start Claude. An empty or unrenewable expired login also fails. Use `cloudfield agent login claude --as work --console`. The default login refuses `--console`. |
| Codex API key | `cloudfield agent login codex --with-api-key` is refused because it would pass the key through the terminal. |
| Other agents | `scoped_sign_in: This server supports sign-in only for Claude Code and Codex.` Use the built-in definitions. Overrides in `--agent-definitions` cannot use this flow. GitHub Copilot CLI cannot launch because its login is a GitHub login. |
| A separate machine runs the sign-in sandbox for the server | `scoped_sign_in: This server supports sign-in only for the default Claude Code login, with a Claude subscription.` |

### Environment terminal

The machine running your terminal can change your home and read secrets
outside these paths. Cloudfield’s file service makes hidden paths appear
absent and prevents creation. You can edit neighboring files.

| Hidden from the terminal | Paths under the home |
| -- | -- |
| Agent logins | The login files of every agent, the ones the server or you define included, `.claude.json`, `.claude/.config.json`, `.claude/backups`, `.config/anthropic` |
| Keys | `.ssh`, `.gnupg` |
| Git and forges | `.config/gh/hosts.yml`, `.git-credentials`, `.config/git/credentials`, `.git-credential-cache/socket`, `.cache/git/credential/socket`, `.netrc`, `_netrc`, `.copilot/config.json`, `.config/glab-cli`, `.config/hub` |
| Git configuration | `.gitconfig` and `.config/git/config` when the file has a `credential`, `http`, `url`, `include` or `includeIf` section, a URL with a password or a token the secret scanner finds; and every file under the home that one of them includes |
| Registries | `.docker/config.json`, `.npmrc`, `.yarnrc.yml`, `.pypirc`, `.cargo/credentials.toml`, `.cargo/credentials`, `.gem/credentials` |
| Clouds | `.aws`, `.azure`, `.config/gcloud`, `.kube/config`, `.terraform.d/credentials.tfrc.json` |
| Cloudfield | `.config/cloudfield` |

### Resolve a refused change

| Symptom | Action |
| --- | --- |
| `Device or resource busy` | Keep the parent of a hidden path in place. You cannot rename, remove or replace it with a symlink. |
| Terminal refuses a path | Replace symlinks in the path with real files or directories and remove extra hard links to hidden files. Check for hidden folders over 50,000 entries or Git configuration with over 32 includes. Reopen the terminal. |
| Session refuses a login path | Separate overlapping login, credential and conversation paths. Remove extra hard links to excluded logins or symlinks pointing into mounted paths. Cloudfield never falls back to mounting the whole home. |
| `cloudfield agent add` refuses an agent or changed paths | Save first. A definition change stops and replaces the terminal that could see the new path. If it cannot stop, retry after stopping it. End other agents’ sessions (even sleeping ones) or sign-ins that can read the path, or choose another path. Allow ten minutes after sign-in ends. |

## What happens to a sleeping session

| Event | Effect on the VM |
| --- | --- |
| Idle | Pauses in memory. After `--vm-unload-after`, Cloudfield stops it and records the stop on the timeline. The next message boots from disk and resumes the conversation. Files survive. Processes end. |
| No resumable conversation or a request awaits a person | Stays paused in memory past the timeout. |
| Failed wake or server restart | Stops or pauses the VM. Only the memory guard can still save memory to disk. |
| [Operator compute pause](server-admin.md#operator-managed-servers) | Stops idle VMs and records it. Pauses active turns and VMs that cannot safely stop in memory. A paused turn survives the timeout and continues on wake. |
| [Operator hold](server-admin.md#hold-one-session) | Keeps the VM paused in memory through timeouts and compute pauses. The timeout applies again after release. |
| `prepare-reboot` | Stops idle VMs with disks intact and a timeline entry. If a turn, hold or unsafe stop blocks reboot, the server accepts starts again. Finish the turn, answer the request, release the hold or end the session before retrying. |

## GitHub access

A personal login with `cloudfield github connect` cannot supply credentials to scoped sessions.

Without a broker, a scoped session gets no member Git credentials for
private fetches or pushes. Cloudfield clears these workspace values and
other values it recognizes as GitHub, GitLab or Bitbucket tokens. The
timeline names cleared variables without showing their contents.

| Variables | Session value |
| --- | --- |
| `GH_TOKEN`, `GITHUB_TOKEN`, `GH_ENTERPRISE_TOKEN`, `GITHUB_ENTERPRISE_TOKEN`, `GH_HOST`, `XDG_CONFIG_HOME`, `GIT_ASKPASS`, `SSH_ASKPASS` | Empty |
| `GH_CONFIG_DIR`, `GIT_CONFIG_GLOBAL`, `SSH_AUTH_SOCK` | Cloudfield controls these paths. It uses `~/.gitconfig`, the [signing agent](security.md#github-credentials-and-signing-keys) when configured and the broker directory when applicable. |

### Configure a repository token broker

You operate this HTTPS service. Issue a token restricted to the requested
github.com repository. The session can read and use that token. Extra
repositories get none.

| Broker contract | Value |
| --- | --- |
| Request | `POST /v1/repository-token` with `{"repository":"owner/name"}` |
| Success | HTTP 200 with `token` and RFC 3339 `expires_at`. The remaining lifetime must be positive and at most 3600 seconds. |
| Failure | 403 for denial or 503 for unavailability. Cloudfield follows no redirects. |
| Authentication | TLS 1.3 with only the configured authorities and a client certificate. Two signed documents bind its key to the team in `Cloudfield-Team-Certificate` and `Cloudfield-Key-Certificate`. Each file holds one line. |

On the **server host**, substitute your URL and paths. All six settings
require scoped sessions and each other. An incomplete configuration
prevents startup.

```sh
sudo cloudfield-server config set repository-token-broker https://broker.example.com
sudo cloudfield-server config set repository-token-ca /etc/cloudfield/broker-ca.pem
sudo cloudfield-server config set repository-token-cert /etc/cloudfield/controller.pem
sudo cloudfield-server config set repository-token-key /etc/cloudfield/controller.key
sudo cloudfield-server config set repository-token-team-certificate /etc/cloudfield/team-certificate
sudo cloudfield-server config set repository-token-key-certificate /etc/cloudfield/key-certificate
sudo systemctl restart cloudfield-server
sleep 10
systemctl is-active cloudfield-server
sudo journalctl -u cloudfield-server -n 30 --no-pager
```

Check for `active` and read the latest logs for missing broker settings.
[Check a new session](#check-it) in a GitHub workspace.
Cloudfield reloads the certificate and key per connection and documents
per request. Both `gh` and Git’s credential store use
`/run/repository-token`.

| Event | Token lifetime |
| --- | --- |
| Awake | Renews 20 minutes before expiry. A refusal leaves no credential. A failed renewal removes the token, adds one timeline notice and retries while awake. |
| Paused in memory | Keeps the token. Before resume, Cloudfield replaces it if 20 minutes or less remain. |
| Stopped | Removes the token. Cloudfield keeps no fallback copy and requests a new one before restart. |

## Turn scoped sessions off

New ordinary sandboxes regain access to the member’s home and GitHub
login. Existing sandboxes keep their mounts until release. Clear broker
settings first. On the **server host**, run the following.

```sh
for key in broker ca cert key team-certificate key-certificate; do
  sudo cloudfield-server config set "repository-token-$key" ""
done
sudo cloudfield-server config set scoped-sessions false
sudo systemctl restart cloudfield-server
sleep 10
systemctl is-active cloudfield-server
sudo journalctl -u cloudfield-server -n 30 --no-pager
sudo cloudfield-server config show
```

Check for `active`, no startup errors in the latest log entries and
`scoped-sessions` set to `false`. Confirm that you can open a new session.
