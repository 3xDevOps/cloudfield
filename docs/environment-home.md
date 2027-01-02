# Member environment home
If you run agents, use your Cloudfield home to share tools and settings and check which sessions can change them.

Your home (`$HOME`) lives on the server. Your environment (your personal
installation sandbox) and ordinary Default and Root access sessions share
it. Each session has a separate checkout. A home edit can affect other
sessions immediately.

| Where | What changes reach your home |
| --- | --- |
| [Isolated session](security.md#permission-tiers) | Reads your home. Writes go to a temporary copy except that a single-file login can refresh in place. |
| [Scoped session](scoped-sessions.md) | Shares selected agent files. Default npm and Cargo installs use a [private directory](scoped-sessions.md#install-tools-for-one-sandbox) that disappears with the sandbox. |
| [Carried session](security.md#carried-sessions) | Uses a limited home and separate workspace caches. |
| [Assistant](assistant.md#first-use) | Uses a separate home and sign-in. |

## What persists

Home files survive stops, environment saves, resets and server restarts.

| In your home | What to check |
| --- | --- |
| Executables | Look in `~/.local/bin`. In a shared home, unless overridden, `NPM_CONFIG_PREFIX` and `CARGO_INSTALL_ROOT` point to `~/.local` for `npm install -g` and `cargo install`. If nvm refuses to switch, put `unset NPM_CONFIG_PREFIX` before its lines in `~/.bashrc`. |
| Agent files | Logins, settings, history and [configuration uploads](#upload-and-edit-configuration) persist. |
| [Environment recipe](environments.md#recipe) | `~/.cloudfield/environment.sh` rebuilds system tools when you run it. |
| GitHub | `~/.config/gh/hosts.yml` holds the login, `~/.ssh/cloudfield_signing.pub` the public key and `~/.gitconfig` your identity, signing settings and credential helper. The private key stays outside the home. |
| [Editor servers](terminal.md#editors) | SSH editors reuse `~/.vscode-server`, `~/.cursor-server` and `~/.zed_server`. |

Outside your home, [save environment packages](environments.md#save-the-environment)
for future sessions. Session installs disappear with the
[sandbox](failure-handling.md#what-stays-after-a-session-ends). Saving skips
`/tmp`. In a session VM it shares 16 GiB with nested Docker. For `No space left on device`, check `df -h /tmp` in the
session and clear temporary files you no longer need.

## Set up an agent

Use **Agents → Set up** and follow [agent setup](harnesses.md#set-up-an-agent).
Check for the agent in **New session**. No environment save is needed.

| If you need to | What to check |
| --- | --- |
| Find a missing agent | Check execute permission under `~/.local/bin`. Relative links and absolute links under `/root` or `/home/cloudfield` must resolve inside the home. With none available, look for **Set up an agent**. |
| Check updates | A launch can trigger a background [update](harnesses.md#updates-before-launch). The next check is due after six hours, or 15 minutes after failure. |
| Remove an agent | Packages, credentials and settings remain. On your computer, `cloudfield agent remove <name>` removes the launcher links. Check that the agent leaves the launch list. |
| Set up from your computer | Run `cloudfield agent add <name>`, then `cloudfield agent login <name>`. |

## Connect GitHub

Connect GitHub once so your sessions can push branches, open pull requests and sign
commits with your credentials. The GitHub connection is separate from your
agent's vendor login and your server sign-in.

**Check [who can steer your sessions](security.md#who-can-see-and-act-on-a-session)
before connecting.** A session with your shared home can use or replace your
GitHub login, push branches and register signing keys. A session with access
to the signing agent can sign commits as you.

On v0.14.0, use [the CLI](#from-the-cli). Only admins can start the
device flow on that release. Collaborators can [sign in manually](#manual-sign-in).

With a newer server and client, when you link a server after GitHub sign-in,
**Onboarding → Repository** checks your saved GitHub CLI login, even if your
Environment is stopped. For admins and collaborators without a login, it starts
the Environment and shows a one-time code. On a new server the code can take
several minutes, until [the standard image](environments.md#the-standard-image)
is ready. Approve within 15 minutes of the Environment starting. If the saved login fails or lacks
signing access, choose **Connect GitHub**. Choose **Copy code and open GitHub**,
check the account and approve GitHub CLI. Cloudfield sets up Git and signing.
Admins can then select **Add GitHub repository** to browse private repositories.

Before approving, choose **Continue without GitHub** to skip setup. This does
not [revoke access](security.md#github-credentials-and-signing-keys) you already approved.
[Scoped sessions](scoped-sessions.md#github-access) use repository-specific
access instead and skip personal setup.

To connect later, use **Onboarding → Agent → GitHub → Connect GitHub**. Admins
can also use **Settings → GitHub**. **Check connection** only reads the state.

### From the CLI

On **your computer**, run the following.

```sh
cloudfield github connect
```

The device flow starts a stopped Environment. A saved login with signing
access can finish setup without a code. If the login is missing or lacks
signing access, open the URL printed with the device code in your browser.
Check the scopes (`repo`, `read:org`, `gist`, `admin:ssh_signing_key`),
enter the code and approve. Check both output lines for your account and key.

```text
logged in to github.com as example-dev
signing key SHA256:... registered on GitHub
```

Cloudfield sets up the GitHub CLI (`gh`) credential helper, Git identity
and SSH signing (`gpg.format=ssh`, `commit.gpgsign=true`). It creates an
Ed25519 key if needed and registers the public key. Git uses the server’s
signing agent through `SSH_AUTH_SOCK`. You can reconnect safely.
`cloudfield member git` shows your identity. Use `--name` or `--email` to change it.

### GitHub errors

| What happens | Recovery |
| --- | --- |
| `github.oauth.start requires the admin role` | On v0.14.0, collaborators use [manual sign-in](#manual-sign-in). If you already signed in, check that the Environment is still running. |
| `scoped sessions cannot use personal GitHub logins` | Follow [GitHub access for scoped sessions](scoped-sessions.md#github-access). |
| `github: authorization expired after 15 minutes; connect again` | Repeat the command. A pending attempt shows the same code. Ctrl-C cancels. |
| Missing `ssh-keygen` | Install the OpenSSH client on the [server host](server-admin.md#server-prerequisites) before retrying. |
| `github: not logged in to github.com in the environment terminal; run cloudfield github connect: HTTP 401: Bad credentials` | Run `cloudfield github connect`. The line ends with gh's own reason. |
| `github: the gh login on github.com lacks the admin:ssh_signing_key scope; run gh auth refresh -h github.com -s admin:ssh_signing_key in the environment terminal` | Run the command it names. Nothing in the home was changed. |
| `github: gh ssh-key list on the account does not include the signing key Cloudfield generated for this member (SHA256:...); this is not about your own GitHub keys` | Run `cloudfield github connect` again. |
| `github: gh is not on PATH in the environment terminal` | See [No gh in the environment](#no-gh-in-the-environment). |
| `github: the gh in the environment terminal is too old to check the login: 2.81.0 is the oldest gh that answers auth status --json; ...` | See [No gh in the environment](#no-gh-in-the-environment). |

### Manual sign-in

Use these steps as a collaborator on v0.14.0 or if an earlier server
requires an admin for the device flow. The environment needs `gh` 2.81.0 or newer (the
standard image has one). In `cloudfield terminal`, run:

```sh
gh auth login --hostname github.com --git-protocol https --web \
  --scopes admin:ssh_signing_key
```

Press Enter when `gh` asks. Open the printed URL in your own browser and
enter the code, even if `gh` cannot open a browser. Wait for `gh` to finish
and leave the Environment terminal open. In another shell on your computer,
repeat `cloudfield github connect` and check both output lines.

## No gh in the environment

In **Environment**, check `command -v gh` and `gh --version`.

| Cause | Recovery |
| --- | --- |
| Saved image without a compatible `gh` | Install a current `gh` and save again. [Reset](environments.md#reset-to-standard) discards system changes. |
| Standard image without a compatible `gh` | Have an admin check the [configured image](environments.md#the-standard-image). |
| `~/.local/bin/gh` takes precedence | Replace it with 2.81.0 or newer. Reset leaves it in place. |

After an image change run `cloudfield terminal stop`, then `cloudfield terminal` on
**your computer**. Check `gh --version` again inside.

See [repository import](quickstart.md#4-start-a-session) and
[revocation](security.md#github-credentials-and-signing-keys).

## Upload and edit configuration

An upload changes your server home immediately. Sessions sharing it can
load instructions, hooks or tools you upload. Review them first.

1. On **your computer**, run `cloudfield config ls`. Choose your agent
   and find its directory marked `exists on this computer`. Check the
   exclusions. Choose one text file relative to that directory.
2. Replace `AGENT` with the agent name before the parentheses and `FILE`
   with the relative path in each command. Preview the upload first.
   Cloudfield sends paths for comparison without uploading file contents.

   ```sh
   cloudfield config push --dry-run AGENT "FILE"
   ```

   Look for `would create` or `would skip` beside the intended path.
3. Upload the same file and check the server copy.

   ```sh
   cloudfield config push AGENT "FILE"
   cloudfield config cat AGENT "FILE"
   ```

   Check the totals and compare the text with your local file. Reload
   the agent if needed. Push again after edits. Nothing watches or deletes
   local or remote files during a push.

| Option or result | What to do |
| --- | --- |
| `cloudfield config ls -r AGENT` | Check server paths recursively. Paths are relative to the agent directory. Use `.` for all files or name multiple paths on a push. |
| `--from` | `cloudfield config push AGENT "FILE" --from server.md` uploads one local file under the chosen name. |
| `refused` or `would refuse` | Other files can upload before a nonzero exit. Compare with `cat` above. `--overwrite` replaces **every** different file named. Preview first and check each `would replace`. |
| `left out` or `would leave out` | Push skips credentials, `*.pem`, `.env`, `.env.*`, runtime, history and cache paths, symlinks, special files and `.cloudfield-profile-ignore`. The local scanner excludes flagged content even with `gitleaks:allow`. Remove secrets before retrying. |
| `<size> bytes is over the 64 MiB upload limit; copy it onto the server from cloudfield terminal` | Copy a trusted file through `cloudfield terminal`. |
| `unconfirmed <path>` | Check with `cloudfield config ls -r AGENT` and repeat the push. |

### Edit from the dashboard

**Files → My files** lists your whole home including dotfiles. Push
exclusions do not filter this view. **Deletion has no trash.** Confirm
deletions and replacements only after checking the path.

| Task | Control and result |
| --- | --- |
| Upload or organize | Use the toolbar or drag desktop files and folders in. Use **…** or right-click to rename, move, copy paths, download folder ZIPs or delete. Drag rows into folders and use **Undo** to reverse a move. |
| Save text up to 64 MiB | **Save** or Ctrl/Cmd-S writes your draft. Reopen to check. No autosave. Binary and larger files are read-only. Failed saves keep drafts. **Save mine** overwrites a concurrent edit. **Discard mine** loses your draft. |
| Handle a lock icon | You cannot open, download, move, rename or edit [known credentials](security.md#agent-configuration-and-files). Files cannot delete or replace agent logins used by sessions. You can delete or upload over other locked files. [Encrypted export](privacy.md#sign-ins) carries only selected fields. Other names can expose secrets. |
| Switch location | A base-branch **Commit…** needs push permission and creates one unpushed commit. A session edit needs steering permission and changes its uncommitted checkout. See [file access](local-gateway.md#files-and-member-configuration). |

To delegate a push, use **Agents → Agent config files → Copy prompt**.
During setup, open **Agent config files** on the **Agent** step and
select **Copy prompt** or **Copy settings prompt**. Paste the prompt into
an agent on your computer. Review the [transfer plan](onboarding/agent-settings.md)
before approving uploads.

## Who holds a lock on a home file

On **your computer**, name one regular file relative to your home.
For example, if the file exists, run `cloudfield home locks history.db`.

```console
$ cloudfield home locks history.db
KIND   MODE   RANGE          HOLDER                        SESSION     STATE
fcntl  write  bytes 0-9      your session "Fix the login"  run-abc123  running
flock  write  whole file     Bob's session                 run-def456  paused
flock  read   whole file     your Environment terminal                 running
fcntl  read   bytes 124-124  unknown holder
$ cloudfield home locks notes.txt
no lock on notes.txt
```

| Result | Interpretation or recovery |
| --- | --- |
| `fcntl` or `flock` | Check the byte range or whole-file lock. Sessions sharing your home can block one another. VM guest locks, including VM terminal locks, are invisible here. |
| Named holder | Your session shows its title if present. Other sessions using your home or agent account show their member’s name. Closed sessions can show final status while still running. |
| `unknown holder` | Another member’s terminal, unrelated session, outside process, exited flock owner, container OFD lock or lookup limit. |
| `no lock` | Repeat the check. The kernel can miss even a continuous lock during a scan. |
| `"../x" is not a path inside the home` | Use a home-relative path on the same mount. |
| `locks cannot be told apart on this file system` | Btrfs and overlayfs are unsupported. |
| `home.locks needs a host kernel of Linux 5.14 or newer` | Check [server prerequisites](server-admin.md#server-prerequisites). |
| `could not read the host's locks; the server log has the cause` | Ask an admin to check the log. |

See [lock recovery](failure-handling.md#a-lock-in-your-home-does-not-come-free)
and the [home.locks method](local-gateway.md#files-and-member-configuration).

## Tool caches

Cloudfield keeps package caches outside your home. An image, workspace or
profile can override the defaults. Paths you set yourself escape cleanup.

| Variable | Default |
| --- | --- |
| `npm_config_cache` | `/cloudfield-cache/npm` |
| `PIP_CACHE_DIR` | `/cloudfield-cache/pip` |
| `UV_CACHE_DIR` | `/cloudfield-cache/uv` |
| `GOCACHE` | `/cloudfield-cache/go-build` |
| `GOMODCACHE` | `/cloudfield-cache/go-mod` |
| `BUN_INSTALL_CACHE_DIR` | `/cloudfield-cache/bun` |
| `YARN_CACHE_FOLDER` | `/cloudfield-cache/yarn` |
| `npm_config_store_dir` (pnpm) | `/cloudfield-cache/pnpm` |

| Pool | What gets removed |
| --- | --- |
| Active | Your sessions and environment terminals use separate pools. Carried sessions have one per workspace. Every hour above 20 GiB per member, Cloudfield trims the oldest Go build files across pools. Files with timestamps in the last two hours stay. Low disk removes all older Go build files. Other tools can keep you over budget. |
| Unused | The hourly sweep removes unused pools oldest first after seven days, above 4 GiB per pool or above 16 GiB combined. Before refusing work for lack of disk space, Cloudfield can remove any unused pool. Open sessions protect the pools they mount. |
| Session VM | Each running or sleeping VM holds its own 32 GiB layer over a shared copy. Every ten minutes, and near the [session limit](failure-handling.md#disk-limit-per-session), it counts what the session added for every tool. Above 8 GiB it deletes the session's own oldest Go build entries, not the ones it started with. When the whole disk is more than half full, it deletes the oldest of both. The same two-hour cutoff applies. Other tools' files count but stay, so they can keep a session over 8 GiB. |
| Shared VM copies | A final stop can replace the newest copy. The next boot may rebuild. Cloudfield keeps up to three 20 GiB copies per pool, the newest for seven unused days and older ones while VMs use them. Only one layer at a time survives shutdown for copying. See [VM cache rules](environments.md#sessions-in-virtual-machines). |

On a full disk, Go tests, vet, downloads and npm installs can fail with
`no space left on device`, Bun with `error: Fail extracting tarball from <package>`.
Go builds can run without caching. Check `df -h /cloudfield-cache` in the
affected session and clear disposable tool data there.
