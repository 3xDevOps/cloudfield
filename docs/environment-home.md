# Member environment home

Your home (`$HOME`) lives on your team's server. By default, your [environment](environments.md)
and your Default and Root access sessions share it. A change to a file there
can affect your other sessions immediately. Each session has its own checkout.

An [Isolated session](security.md#permission-tiers) can read your home.
It writes changes to a temporary copy that goes away with the sandbox.
A login stored in a single file can still refresh in place.

The [Assistant](assistant.md#first-use) has a separate home and sign-in.

Where `cfd` is not found or is another program, type `cloudfield`
([Command names](install.md#command-names)).

## What persists

The home survives every stop, save, reset and server restart:

- Executables in `~/.local/bin`. `npm install -g` and `cargo install` write to
  `~/.local` because Cloudfield sets `NPM_CONFIG_PREFIX` and
  `CARGO_INSTALL_ROOT` to it, unless the image, workspace or profile sets them.
  [Scoped sessions](scoped-sessions.md#install-tools-for-one-sandbox) default
  to a private directory that disappears with the sandbox.
  nvm refuses to switch versions while `NPM_CONFIG_PREFIX` is set, so put `unset
  NPM_CONFIG_PREFIX` before nvm's lines in `~/.bashrc` if you use it.
- Agent logins and other files the agent writes.
- Agent configuration, uploaded with `cfd config push` or edited in
  **Files**.
- Your environment recipe, `~/.cloudfield/environment.sh`: the setup script that
  rebuilds what you installed outside the home
  ([environments.md](environments.md#recipe)).
- The GitHub login in `~/.config/gh/hosts.yml`, the public signing key
  `~/.ssh/cloudfield_signing.pub`, and `~/.gitconfig` (git identity, gh's
  credential helper, signing settings). The private signing key stays on the
  server, outside the home
  ([security.md](security.md#github-credentials-and-signing-keys)).
- The remote server an editor installs when it attaches over SSH
  (`~/.vscode-server`, `~/.cursor-server`, `~/.zed_server`), so it downloads
  once ([terminal.md](terminal.md#editors)).

For system packages installed outside your home in the environment,
choose [Save environment](environments.md#save-the-environment) to use them
in future sessions. Packages installed in a session disappear when the
server [removes its sandbox](failure-handling.md#what-stays-after-a-session-ends).

Treat `/tmp` as scratch space. **Save environment** skips it. In a session
VM, `/tmp` shares a disk with nested Docker. If a write fails with
`No space left on device`, clear temporary files you no longer need.
This disk holds 16 GiB. A session VM made on v0.10.0 keeps its 32 GiB disk.

## Tool caches

Package caches live outside the home, at `/cloudfield-cache`, so they never fill
it and Cloudfield can clean them. These variables default there unless the
image, workspace or profile sets them:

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

Your sessions share one cache pool, and your Environment terminals another.
A [carried session](security.md#carried-sessions) uses a third, one per
workspace, which no other sandbox mounts. Each pool counts in your total
and follows the rules below.

You do not need to clean them. Every hour, while a member's caches hold more
than 20 GiB, Cloudfield deletes their least recently used Go build cache
(`go-build`) files until the member is back under. It deletes no other
tool's files from a cache in use, so those can keep a member over 20 GiB.
Files used in the last hour stay, so running builds keep their files, and a
member who builds more than 20 GiB in 2 hours stays over until those files
age. When disk space runs low, every older Go build file goes.

A session in a virtual machine
([environments.md](environments.md#sessions-in-virtual-machines)) keeps its
caches on a disk of its own that holds at most 32 GiB, which the rule above
does not reach. Its VM has its own: every 10 minutes, while that disk is more
than half full, it deletes the least recently used Go build cache files until
the disk is back to half, again sparing those used in the last hour, and
down to 8 GiB once the session's sandbox nears or reaches its
[disk limit](failure-handling.md#disk-limit-per-session). Deleting
a file that came with the member's caches makes room on the session's disk
but frees no disk space on the server. Once other tools' caches fill more
than half the disk, the session keeps only the Go build files it used in the
last 2 hours. On a full cache disk, or at the disk limit, `go test`,
`go vet`, a module download and `npm install` fail with
`no space left on device`, `bun add` fails with
`error: Fail extracting tarball from <package>`, and `go build` works without
caching.

Caches no session or environment is using are removed whole, oldest first, hourly
and before refusing work for disk pressure: after 7 days unused, above 4 GiB
per pool, or once all caches together pass 16 GiB. Other tools' caches break
when single files disappear, so they shrink only this way. A pool is in use
only while a session that mounts it is open: an ordinary session keeps your
sessions' pool, a carried one its workspace's carried pool. A cache path
you set yourself is never cleaned. Logins, CLIs and keys stay in the home.

A session in a VM writes that disk as its own copy-on-write layer over a
copy of the member's caches, which the member's VM sessions share. The layer
is removed when its VM stops. The session's caches can first become the
member's newest copy, which the server writes in the background, one copy at
a time on the whole server: only the layer being copied outlasts its VM, in
`<data dir>/vm/images/tmp` beside the copy, until that copy is written. The
session's next start begins from the member's newest copy, not always its
own, and may download and build again. The server keeps at most three copies per member,
each at most 20 GiB: the newest, until no VM has used it for 7 days, and two
older while VMs that started from them have not stopped. While other VMs read
all three, a stopping session's caches are dropped and the newest copy stays. A
member's VM sessions share at most 60 GiB of copies, and each session whose
VM runs or sleeps holds its own layer besides.
[environments.md](environments.md#sessions-in-virtual-machines) lists every
case in which a session's caches do not become the newest copy.

## Set up an agent

[harnesses.md](harnesses.md#set-up-an-agent) has the steps: **Set up** on the
**Agents** page, or `cfd agent add <name>` and `cfd agent login <name>` on
your computer. The agent, its login and its settings land in your home, so you
do not save the environment afterwards.

The launch form offers an agent only when its executable is in your
`~/.local/bin`. Cloudfield follows relative symlinks, and absolute ones under
`/root` or `/home/cloudfield`, that stay inside your home. Broken links, links
outside the home and files without execute permission do not count. With none
installed, the form offers **Set up an agent**.

Cloudfield updates a shipped agent in `~/.local/bin` in the background when a session
launches, at most every 6 hours
([harnesses.md](harnesses.md#updates-before-launch)). `cfd agent remove
<name>` deletes only its `~/.local/bin` links. Packages, login and settings stay
([harnesses.md](harnesses.md#remove-an-agent)).

## Connect GitHub

Connect GitHub once so your sessions can push branches, open pull requests and sign
commits with your credentials. The GitHub connection is separate from your
agent's vendor login and your server sign-in.

When you open, claim or join a server from the dashboard after GitHub sign-in,
**Onboarding → Repository** checks your saved GitHub CLI login, even if your
Environment is stopped. For admins and collaborators without a login, it starts
the Environment and shows a one-time code. Choose **Copy code and open GitHub**,
check the account and approve GitHub CLI. Cloudfield sets up Git and signing.
Admins can then select **Add GitHub repository** to browse private repositories.

Before approving, choose **Continue without GitHub** to skip setup. This does
not [revoke access](security.md#github-credentials-and-signing-keys) you already approved.
[Scoped sessions](scoped-sessions.md#github-access) use repository-specific
access instead and skip personal setup.
To connect later, use **Onboarding → Agent → GitHub → Connect GitHub**. Admins
can also use **Settings → GitHub**. **Check connection** only reads the state.

### From the CLI

Run, on your computer:

```sh
cloudfield github connect
```

```text
logged in to github.com as octocat
signing key SHA256:2E3v9x... registered on GitHub
```

If your environment has no `gh` login, its login lacks the
`admin:ssh_signing_key` scope, or the environment is stopped, an admin's or collaborator's
`cfd github connect` runs the dashboard's device flow first and prints:

```text
url: https://github.com/login/device
code: ABCD-1234
scopes: repo, read:org, gist, admin:ssh_signing_key
expires: 2026-10-25T06:30:00Z
open the URL in your browser and enter the code; waiting for approval...
```

Open the URL in your own browser and enter the code. The command waits for the
approval, then prints the two lines above. The scopes are gh's own defaults
plus `admin:ssh_signing_key`, which lets Cloudfield register your signing key.
After 15 minutes the code expires and the command fails with
`github: authorization expired after 15 minutes; connect again`. Ctrl-C cancels
the authorization. Running the command again while a code is pending shows the
same code.

On older servers, a collaborator who gets `github.oauth.start requires the admin role`
logs in by hand instead. The environment needs `gh` 2.81.0 or newer (the
standard image has one). In `cfd terminal`, run:

```sh
gh auth login --hostname github.com --git-protocol https --web \
  --scopes admin:ssh_signing_key
```

gh prints a one-time code and a URL; finish in a browser on your own machine.
gh may say it could not open a browser. That is expected in a container. Then
run `cfd github connect` again.

This command, and the admin dashboard flow, confirm the `gh` login, write gh's
credential helper and your identity into `~/.gitconfig`, create an ed25519
signing key on the server if you have none, write its public half to
[your home](#what-persists), turn on commit signing (`gpg.format=ssh`,
`commit.gpgsign=true`), and register the public key on your account. git in
your sessions and environment signs through the server's signing agent at
`SSH_AUTH_SOCK`. It is safe to run again. `cfd member git` keeps the
identity in `~/.gitconfig` in step with your name and address.

> [!WARNING]
> Container root in every session you launch can read and replace the GitHub
> credential and sign with your key, and the token can register a signing key
> of its own on your account. Read
> [security.md](security.md#github-credentials-and-signing-keys) before
> connecting an account whose reach is wider than this workspace.

### GitHub errors

| Error | Fix |
| --- | --- |
| `github: not logged in to github.com in the environment terminal; run cloudfield github connect: HTTP 401: Bad credentials` | Run `cfd github connect`. The line ends with gh's own reason. |
| `github: the gh login on github.com lacks the admin:ssh_signing_key scope; run gh auth refresh -h github.com -s admin:ssh_signing_key in the environment terminal` | Run the command it names. Nothing in the home was changed. |
| `github: gh ssh-key list on the account does not include the signing key Cloudfield generated for this member (SHA256:...); this is not about your own GitHub keys` | Run `cfd github connect` again. |
| `github: gh is not on PATH in the environment terminal; ask a server admin to run cloudfield server update, then run cloudfield terminal stop and open the terminal again: ...` | See [No gh in the environment](#no-gh-in-the-environment). |
| `github: the gh in the environment terminal is too old to check the login: 2.81.0 is the oldest gh that answers auth status --json; ...` | See [No gh in the environment](#no-gh-in-the-environment). |

A missing `ssh-keygen` on the server host refuses the command before
anything is generated. Install the OpenSSH client there
([install.md](install.md#server-prerequisites)).

## No gh in the environment

Three kinds of environment can lack a usable `gh`:

- A saved environment from before the standard image shipped `gh`. Install gh
  in the terminal and save again, or run `cfd env reset`.
- A standard image without `gh`. Only an admin can move it, by updating the
  server (`cfd server update`, [install.md](install.md#upgrading)). The
  refusal names the exact command for the server's image.
- A `gh` you installed into `~/.local/bin`. It comes first on `PATH` and the
  home survives every image, so remove it with `rm ~/.local/bin/gh` or replace
  it with 2.81.0 or newer.

After either image fix, run `cfd terminal stop` and open the terminal
again, because your environment keeps the image it started from.

## Upload and edit configuration

An agent's configuration (settings, `CLAUDE.md`, commands, skills, hooks, MCP
configuration) lives in a directory such as `~/.claude`, and sessions read the same
path in your home. Open **Agents → Agent config files → Copy prompt**.
During setup, open **Agent config files** on the **Agent** step and
select **Copy prompt**, or use **Copy settings prompt** if shown.
Paste the prompt into a coding agent on the computer with your files.
Review the [transfer plan](onboarding/agent-settings.md) before approving
any uploads. That agent uses
`cfd config`, which you can also run yourself:

```sh
cfd config ls                                # each agent, its directory, what is always left out
cfd config ls [-r] <agent> [path]            # what the server has
cfd config cat <agent> <path>                # print one server text file
cfd config push [--dry-run] [--overwrite] <agent> <path>...
cfd config push [--dry-run] [--overwrite] <agent> <path> --from <file>
```

A path is a file or directory inside the agent's directory, relative to it,
and `.` is the whole directory. `--from` uploads `<file>` as `<path>`, for a
copy you edited for the server. `--dry-run` sends nothing and prints the same
lines with `would create`, `would skip`, `would refuse`, `would replace` and
`would leave out`.

A push prints one line per file, then a total:

```text
left out .credentials.json: credential
left out history.jsonl: runtime or history path
left out skills/linked: symlink, not followed
left out skills/deploy/notes.md: secret detected at 0:27 (generic-api-key)
created CLAUDE.md
skipped commands/review.md: identical on the server
refused settings.json: the server has a different file (1108 bytes, 40769 here); --overwrite replaces it
created 1, replaced 0, skipped 1 identical, refused 1, left out 4 in ~/.claude (42 bytes uploaded)
```

- Credential files, `*.pem`, `.env`, `.env.*`, runtime and history paths
  (sessions, caches, plugin caches), symlinks, special files and
  `.cloudfield-profile-ignore` are never read. `cfd config ls` lists each
  agent's credential and runtime paths.
- A file the secret scanner flags is left out on your computer, so its bytes
  never leave it. There is no override, and a `gitleaks:allow` comment in the
  file does not exempt it.
- A file over 64 MiB is left out with `<size> bytes is over the 64 MiB upload
  limit; copy it onto the server from cloudfield terminal`.
- A file the server has with different content is refused and the server's
  copy stays. `--overwrite` replaces it, and applies to every path in the
  command, so name only the files you mean to replace.
- A push deletes nothing and is safe to repeat.

A push with a refused file uploads the rest, then exits non-zero:

```text
cloudfield: refused 1: the server has a different file at each of those paths; read it with cloudfield config cat claude <path>, then push with --overwrite to replace it
```

If the server stops answering mid-push, the files it may not have are printed
as `unconfirmed <path>`, and the error ends with `cloudfield config ls -r <agent>
shows what the server has`. A server older than the CLI fails with `the server
is older than this CLI, and an admin updates it with cloudfield server update`.

The upload writes your own home, so your environment and active sessions see it at
once. The agent may need to reload. Nothing watches the local directory: push
again after you change it.

In the dashboard, pick **My files** in the location picker at the top of
**Files**. It shows your whole home, dotfiles included. The toolbar creates,
uploads and downloads; each row's **…** menu (or right click) also renames,
moves, copies the path, downloads a folder as a zip and deletes. Drag rows
onto a folder to move them, and **Undo** in the toast puts them back. Drag
files or folders from your desktop to upload them. Deleting and replacing ask
first, and there is no trash.

- Nothing is filtered in **Files**. The upload exclusions apply to `cfd
  config push` only.
- Credential files show a lock and cannot be opened, edited, downloaded,
  renamed or moved: agent logins such as `~/.claude/.credentials.json`,
  `~/.ssh` except `*.pub`, `~/.config/gh/hosts.yml`, `~/.git-credentials`,
  `~/.netrc`, `*.pem` and `.env*`. You can delete or upload over one.
  Only `cfd export --logins` carries named fields of some of them off
  the server, encrypted ([privacy.md](privacy.md#sign-ins)).
- Text files up to 64 MiB open in the editor. Binary and larger files are
  read-only. Save with **Save** or Ctrl/Cmd-S. There is no autosave. A failed
  save keeps your draft. When the file changed on disk, **Save mine** saves
  your draft over it and **Discard mine** discards the draft.

The same picker opens a workspace's base branch or a live session's checkout.
Saving a base-branch file there is **Commit…** (one commit to the branch, not
pushed) and needs permission to push. Saving a live session's file edits its
uncommitted checkout and needs permission to steer the session
([local-gateway.md](local-gateway.md#files-and-member-configuration)).

## Who holds a lock on a home file

Agents take `flock` and `fcntl` locks on files in the home, such as a SQLite
database or a `*.lock` file. Every session that mounts your home shares them,
so an agent can wait on a lock another session holds. `cfd home locks
<path>` lists the locks on one regular file, the path relative to your home,
and who holds each:

```console
$ cfd home locks .claude/history.db
KIND   MODE   RANGE          HOLDER                        SESSION     STATE
fcntl  write  bytes 0-9      your session "Fix the login"  run-abc123  running
flock  write  whole file     Bob's session                 run-def456  paused
flock  read   whole file     your Environment terminal                 running
fcntl  read   bytes 124-124  unknown holder
$ cfd home locks notes.txt
no lock on notes.txt
```

- `RANGE` is the locked bytes; a `flock` always covers the whole file.
- A session is named only when it is yours, mounts your home, or runs on your
  agent account: your own by its title (none for a session without one),
  another member's by that member's name. `STATE` is the session's state,
  such as `running` or `paused`; a closed session shows its final status even
  while its sandbox still runs. Your Environment terminal's is `running`.
- `unknown holder` is a lock the server cannot name, with only its kind, mode
  and range: another member's Environment terminal, a session not related to
  you, a process outside every session, a `flock` whose taker has exited, an
  OFD lock (`F_OFD_SETLK`) a container session holds, or a lock the server
  could not read within its limits.
- `no lock` means none was seen. The kernel does not list locks as one
  snapshot, so a lock held throughout can be missed: ask again.
- A session in a virtual machine holds its locks only inside its VM, and so
  does the Environment terminal on a server whose sessions run in VMs: none
  of their locks is listed until VMs take host locks.

The server's refusals are printed as they are, for example:

```text
cloudfield: rpc error -32001: "../x" is not a path inside the home
cloudfield: rpc error -32001: .claude/history.db is on Btrfs: locks cannot be told apart on this file system
cloudfield: rpc error -32001: home.locks needs a host kernel of Linux 5.14 or newer; this host runs Linux <release>
cloudfield: rpc error -32603: could not read the host's locks; the server log has the cause
```

A file on another mount than the home, or on Btrfs or overlayfs, is refused.
A host kernel older than Linux 5.14 cannot name lock holders
([install.md](install.md#server-prerequisites)). The last line needs an
admin, who reads the cause in the server log.
[local-gateway.md](local-gateway.md#files-and-member-configuration) documents
the `home.locks` method behind the command. When a lock does not come free,
see [failure-handling.md](failure-handling.md#a-lock-in-your-home-does-not-come-free).

