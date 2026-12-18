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
A message sent before the release is refused with the reason. An
environment terminal left running from before the restart is removed, with
what it had not saved to its image, and the next open starts a new one.
Defining an agent, or changing one's login paths, stops your running
terminal the same way before the definition is saved: it was made before
those paths were hidden. `cloudfield agent add` is refused, with the
reason, while that terminal cannot be stopped.

A session is not stopped for a definition. `cloudfield agent add` is
refused while a session or sign-in of another agent is open on your home
and may still read the new login path, such as one under `~/.local/lib`,
which every session reads. The refusal names the agent and the path. End
those sessions, asleep ones included, or choose another login path, then
add the agent again. A sign-in counts for ten minutes
after it ends. An agent whose login no open session reads is added beside
them.

## What a scoped session sees of the home

The session's home is a directory of its own that the server keeps with
the sandbox's files and removes with them. Only the session's user reads
it. From the member's home the server mounts only:

| Path | In the session |
| -- | -- |
| The running agent's login files and conversation folders | Read-write |
| The running agent's settings folder, `~/.local/bin`, `~/.local/lib` and the agent's install directory | Read-only |
| A copy of `~/.gitconfig`, made when the sandbox is planned | Read-only |
| Everything else in the home | Not mounted |

Another agent's login, `~/.ssh`, `~/.gnupg`, the `gh` login and other
dotfiles are not mounted, so nothing in the session can read them. That
holds for the login of every agent: the ones Cloudfield ships, the ones
the server defines and the ones you define
([Agents](agents.md)). The server lists the mounts itself, entry by entry
where a folder holds both kinds of file, mounts no symlink and follows
none on the way to a mount.

What follows from that:

- A global install, a dotfile edit and an agent's own "always allow" made
  in a session do not persist. Make them in the environment terminal.
- A file added to the top of the agent's settings folder while a session
  runs is not in that sandbox. The session's next sandbox has it.
- `~/.gitconfig` is left out when it has a `credential`, `http`, `url`,
  `include` or `includeIf` section, a URL with a password or a token the
  secret scanner finds, or is a symlink. The session then has no global
  git configuration. A change to the file reaches a session's next
  sandbox, not the running one.
- The agent's backups of the member's account file, such as
  `~/.claude/backups`, are left out: the session's account file is a copy
  of its own.
- A session runs on its member's own login. A launch on another member's
  shared account is refused.
- A [carried session](security.md#carried-sessions) keeps its carried home, which
  holds less: the agent's login and install, and a git configuration the
  server writes.
- An agent whose login folder also holds another agent's login is refused,
  with the path, and so is an agent defined with a login path that is
  another agent's login or one of the credential paths in the table
  below. The server never falls back to the whole home.
- GitHub Copilot CLI does not start: its login is a GitHub login, which a
  scoped session never holds.
- Claude Code signed in only with the Anthropic Console, which it keeps in
  `~/.config/anthropic` or its account file and not in its login file,
  does not start on that sign-in. The error names the way out:
  `cloudfield agent login claude --as <name> --console` adds the Console
  sign-in as a login of its own. A login file that holds no token, or one
  that has expired and cannot be renewed, counts as no login file here.
- Only an omp session reaches the member's omp logins.
- A session does not start while a login it does not get has a second
  hard link, or is a symlink to a file or folder the session mounts. The
  error names the path; remove the extra link.
- An Isolated session keeps its conversations in its own home, which goes
  with its sandbox, and reads a login that is a folder without writing it.

A sign-in gets the agent's program and the login it creates, and nothing
else of the home: no copy of the member's `~/.claude.json` either. Its own
home is removed when the sign-in ends.

The terminal holds no login, so `cloudfield agent login claude` and
`cloudfield agent login codex` sign the default login in in a sandbox of
their own, as `--as` signs in an added one. The sandbox holds the agent's
program and no login. When the sign-in command ends and its sandbox is
gone, the server writes the login it saved into the member's home: the
login file, and for Claude Code the account keys of `~/.claude.json`. The
login is replaced only if its file still reads as it did when the sign-in
started; a symlink or a file with a second hard link is refused. A sign-in
that saved nothing leaves the login unchanged.

- `--console` is refused for the default login. Add the Anthropic Console
  sign-in as a login of its own:
  `cloudfield agent login claude --as <name> --console`.
- Every other agent's sign-in runs in the terminal, which holds no login
  here, so `cloudfield agent login <name>` is refused for it:
  `scoped_sign_in: This server supports sign-in only for Claude Code and
  Codex.` Claude Code or Codex run from a `--agent-definitions` entry is
  refused with that reason.
- `cloudfield agent login codex --with-api-key` is refused: the key would
  pass through the terminal.
- The dashboard starts no sign-in of a default login and sends no default
  API key. It shows the CLI command with a copy button, or the reason
  the agent is refused. On **Agents**, an agent that is refused has **See
  why** in place of **Sign in**, and is counted as needing attention, not
  sign-in. The dashboard shows the command too, and attaches to nothing,
  while a sign-in of the default login that the CLI started is running.

The environment terminal keeps the home writable, so installs and dotfile
edits persist. These paths are hidden from it:

| Hidden from the terminal | Paths under the home |
| -- | -- |
| Agent logins | The login files of every agent, the ones the server or you define included, `.claude.json`, `.claude/.config.json`, `.claude/backups`, `.config/anthropic` |
| Keys | `.ssh`, `.gnupg` |
| Git and forges | `.config/gh/hosts.yml`, `.git-credentials`, `.config/git/credentials`, `.git-credential-cache/socket`, `.cache/git/credential/socket`, `.netrc`, `_netrc`, `.copilot/config.json`, `.config/glab-cli`, `.config/hub` |
| Git configuration | `.gitconfig` and `.config/git/config` when the file has a `credential`, `http`, `url`, `include` or `includeIf` section, a URL with a password or a token the secret scanner finds; and every file under the home that one of them includes |
| Registries | `.docker/config.json`, `.npmrc`, `.yarnrc.yml`, `.pypirc`, `.cargo/credentials.toml`, `.cargo/credentials`, `.gem/credentials` |
| Clouds | `.aws`, `.azure`, `.config/gcloud`, `.kube/config`, `.terraform.d/credentials.tfrc.json` |
| Cloudfield | `.config/cloudfield`, `.config/aether` |

The server's file service hides them, not the terminal's machine: a hidden
path reads as absent there, whether or not the home holds it, and cannot
be created. A folder that leads to one, such as `~/.config` or `~/.docker`,
cannot be renamed, removed or replaced by a symlink in the terminal
(`Device or resource busy`); the files beside the hidden path are written
as usual.

Hiding works by name, so the terminal does not open, and the error names
the path, when a hidden path could be read under another name:

- the path, or a folder leading to it, is a symlink;
- a hidden file, or a file in a hidden folder, has a second hard link;
- a hidden folder holds more than 50000 files, or the git configuration
  includes more than 32 files.

Replace the symlink with the file or remove the extra link, then open the
terminal again.

Nothing else is hidden: a secret kept in another file of the home is
readable in the terminal. Each shell says what it reaches when it starts:

```
While this terminal is open, the machine it runs on can read and change your home files. Your agent logins and the credential files Cloudfield knows of are hidden from it. Other secrets in your home are not.
```

## What happens to a sleeping session

An idle session VM is paused in memory, as before. After
`--vm-unload-after` (default `1h`) the server stops the VM and keeps its
disks, instead of saving its memory to disk. The timeline says so. The next
message boots the VM from its disks: files are as they were, the agent
resumes its conversation, and processes that ran in the VM are gone.

A VM stays paused in memory past that mark where a stop would lose
something:

- its agent cannot resume a conversation, or has recorded none to resume;
- a request in the session waits for a person's answer.

A failed wake and a server restart also stop or pause the VM. Only the
memory guard still writes memory to disk, when the host is short of memory
([Recover from memory pressure](failure-handling.md#recover-from-memory-pressure)).

An operator's compute pause and `prepare-reboot`
([Operator-managed servers](install.md#operator-managed-servers)) save
nothing either. Each stops the VM of an idle session and keeps its disks,
with a timeline note. A session whose agent is working, or whose VM would
stay paused past its stop mark, is not stopped:

- a compute pause pauses its VM in memory, and a turn in flight carries on
  at its next wake. The stop mark leaves a VM paused mid-turn as it is;
- `prepare-reboot` is refused, as a reboot would lose that VM, and the
  server takes starts again. Let the turn end and answer the request, or
  end the session, then prepare the reboot again.

A session the operator holds
([Hold one session](install.md#hold-one-session)) is not stopped by its
stop mark or by a compute pause while the hold lasts: its VM stays paused
in memory. `prepare-reboot` is refused with the hold's reason; release the
hold or end the session, then prepare the reboot again. The stop mark
applies again once the hold is released.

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
- removes it when the session's VM stops, whatever stopped it, and asks
  for a new one before the VM starts again. A VM paused in memory keeps
  its token, which is replaced before the VM runs again if it has 20
  minutes or less to live;
- keeps no other copy and has no fallback. When the broker refuses, the
  session has no GitHub credential and its timeline shows the broker's
  answer. A renewal that fails removes the token, says so on the timeline
  once, and is tried again while the session is awake.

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

With a token broker, empty its six settings first: the server does not
start with a broker and no scoped sessions.

```sh
for key in broker ca cert key team-certificate key-certificate; do
  sudo cfd-server config set "repository-token-$key" ""
done
sudo cfd-server config set scoped-sessions false
sudo systemctl restart cloudfield-server
```
