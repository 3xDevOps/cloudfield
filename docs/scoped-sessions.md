# Scoped sessions

A session normally mounts its member's whole home, keeps its memory on disk
while it sleeps, and uses the member's own GitHub login. On a machine that
people who do not trust each other share, each of those is more than a
session needs. `--scoped-sessions` gives every session less.

The option is off by default, and a server without it behaves as before. It
needs `session-runtime vm` and `vm-unload-after` above `0`
([server options](install.md)). With `vm-unload-after 0` the server refuses
to start, and without session VMs it refuses each launch, both with the
reason.

```sh
sudo cfd-server config set scoped-sessions true
sudo systemctl restart cloudfield-server
```

A sandbox built before the restart mounts the whole home. The server does
not wake it: it releases the sandbox once the session sleeps, keeping the
session and its committed work, and the next message starts a scoped one.
A message sent before the release is refused with the reason.

## What a scoped session sees of the home

The session's home is a directory of its own that the server keeps with
the sandbox's files and removes with them. Only the session's user reads
it. From the member's home the server mounts only:

| Path | In the session |
| -- | -- |
| The running agent's login files and conversation folders | Read-write |
| The running agent's settings folder, `~/.gitconfig`, `~/.local/bin`, `~/.local/lib` and the agent's install directory | Read-only |
| Everything else in the home | Not mounted |

Another agent's login, `~/.ssh`, `~/.gnupg`, the `gh` login and other
dotfiles are not mounted, so nothing in the session can read them. The
server lists the mounts itself, entry by entry where a folder holds both
kinds of file, and mounts no symlink.

What follows from that:

- A global install, a dotfile edit and an agent's own "always allow" made
  in a session do not persist. Make them in the environment terminal.
- A file added to the top of the agent's settings folder while a session
  runs is not in that sandbox. The session's next sandbox has it.
- `~/.gitconfig` is left out when it holds a credential, names a credential
  helper that is not git's own, includes a file the server cannot read, or
  is a symlink. The session then has no global git configuration.
- The agent's backups of the member's account file, such as
  `~/.claude/backups`, are left out: the session's account file is a copy
  of its own.
- A session runs on its member's own login. A launch on another member's
  shared account is refused.
- An agent whose login folder also holds another agent's login is refused,
  with the path. The server never falls back to the whole home.

A sign-in gets the agent's program and the login it creates, and nothing
else of the home: no copy of the member's `~/.claude.json` either. Its own
home is removed when the sign-in ends.

The environment terminal keeps the home writable, so installs and dotfile
edits persist. These paths are hidden from it:

| Hidden from the terminal | Paths under the home |
| -- | -- |
| Agent logins | Every agent's login file, `.claude.json`, `.claude/.config.json`, `.claude/backups` |
| Keys | `.ssh`, `.gnupg` |
| Git and forges | `.config/gh/hosts.yml`, `.git-credentials`, `.config/git/credentials`, `.netrc`, `_netrc`, `.config/glab-cli`, `.config/hub`, and a git configuration file that holds a credential |
| Registries | `.docker/config.json`, `.npmrc`, `.yarnrc.yml`, `.pypirc`, `.cargo/credentials.toml`, `.cargo/credentials`, `.gem/credentials` |
| Clouds | `.aws`, `.azure`, `.config/gcloud`, `.kube/config`, `.terraform.d/credentials.tfrc.json` |
| Cloudfield | `.config/cloudfield` |

Nothing else is hidden: a secret kept in another file of the home is
readable in the terminal. A git configuration file that includes a file
the server cannot read refuses the terminal, with the path. Each shell
says what it reaches when it starts:

```
While this terminal is open, the machine it runs on can read and change your home files. Your agent logins and the credential files Cloudfield knows of are hidden from it. Other secrets in your home are not.
```

## What happens to a sleeping session

An idle session VM is paused in memory, as before. After
`--vm-unload-after` (default `1h`) the server stops the VM and keeps its
disks, instead of saving its memory to disk. The timeline says so. The next
message boots the VM from its disks: files are as they were, the agent
resumes its conversation, and processes that ran in the VM are gone.

A VM stays paused in memory past that mark in two cases, where a stop
would lose something:

- its agent cannot resume a conversation;
- a request in the session waits for a person's answer.

A failed wake and a server restart also stop or pause the VM. Only the
memory guard still writes memory to disk, when the host is short of memory
([Recover from memory pressure](failure-handling.md#recover-from-memory-pressure)).

## GitHub access

A scoped session has no `gh` login and no git credential of its member.
A workspace variable that could hold one is set empty in it: `GH_TOKEN`,
`GITHUB_TOKEN`, `GH_ENTERPRISE_TOKEN`, `GITHUB_ENTERPRISE_TOKEN`, `GH_HOST`,
`XDG_CONFIG_HOME`, `GIT_ASKPASS`, `SSH_ASKPASS`, `SSH_AUTH_SOCK`, and any
other variable whose value is a GitHub, GitLab or Bitbucket token. The
timeline names the variables that held a value, never the values. The
server sets `GH_CONFIG_DIR` and `GIT_CONFIG_GLOBAL` itself, to the token
directory and to `~/.gitconfig`.
Without a token broker it cannot push to or fetch from a private GitHub
repository with its own tools.

A token broker is an HTTPS service you run that answers
`POST /v1/repository-token` with a GitHub token for one repository:

```
request:  {"repository":"owner/name"}
reply:    {"token":"...","expires_at":"2026-01-01T00:00:00Z"}
```

It answers `403` for a repository it does not give and `503` when it cannot
answer. The server connects over TLS 1.3, trusts only the authorities you
name, and presents its own certificate. Each request also carries two
signed documents that bind that certificate's key to its team, in the
headers `Cloudfield-Team-Certificate` and `Cloudfield-Key-Certificate`:

```sh
sudo cfd-server config set repository-token-broker https://broker.example.com
sudo cfd-server config set repository-token-ca /etc/cloudfield/broker-ca.pem
sudo cfd-server config set repository-token-cert /etc/cloudfield/controller.pem
sudo cfd-server config set repository-token-key /etc/cloudfield/controller.key
sudo cfd-server config set repository-token-team-certificate /etc/cloudfield/team-certificate
sudo cfd-server config set repository-token-key-certificate /etc/cloudfield/key-certificate
sudo systemctl restart cloudfield-server
```

All six go together and need `scoped-sessions`. The server refuses to
start otherwise. Each document file holds one line.

The certificate and key are read at each connection and the documents at
each request, so renewed ones are used without a restart.

For each session whose workspace is a github.com repository the server asks
for a token for that repository only, and the session reads it at
`/run/repository-token`: `gh` through `GH_CONFIG_DIR`, git through a
credential store. The server:

- refuses a token that is expired or has over 3600 seconds to live, and
  follows no redirect;
- replaces the token 20 minutes before it expires while the session is
  awake;
- removes it when the session's VM stops, and asks for a new one before
  the VM starts again. A VM paused in memory keeps its token, which is
  replaced before the VM runs again if it has 20 minutes or less to live;
- keeps no other copy and has no fallback. When the broker refuses, the
  session has no GitHub credential and its timeline shows the broker's
  answer.

A session with extra repositories gets a token for its workspace's
repository only.

## Check it

In a scoped session:

```sh
ls -a ~            # only the agent's folders, .gitconfig and .local
cat ~/.ssh/id_ed25519   # No such file or directory
gh auth status     # the token account, or not logged in without a broker
```

To go back, set `scoped-sessions` to `false` and restart the server. A
sandbox keeps the home it started with until it is released.
