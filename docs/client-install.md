# Install a Cloudfield client

Use this guide to connect a computer or phone to your Cloudfield server.
Choose your platform, install the client and check the connection.

- [Mac or Linux](#the-install-script)
- [Windows](#windows-install-script)
- [Desktop app](#desktop-app)
- [Android](#android-app)
- [Uninstall the client](uninstall.md)

The client command is `cloudfield` or `cfd`. On the server, use
`cloudfield-server` or `cfd-server`.

## The install script

For the Linux machine that runs your sessions, start with
[Install the server](quickstart.md#1-install-the-server).

On Linux or macOS 13 or newer, install the command-line client (CLI)
and [desktop app](#desktop-app). On Windows, use [PowerShell](#windows-install-script).

You need `curl` and either `sha256sum` or `shasum`. For signature checks,
put OpenSSL 3 or newer on `PATH`. Otherwise, including with LibreSSL, the
script warns and checks only hashes and sizes.

1. Run this as yourself. The installer skips the role question and installs
   or replaces the CLI in `~/.local/bin`.

   ```sh
   curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install-app.sh | sh
   ```

2. Open Cloudfield from your applications if needed. Sign in with GitHub.
3. For terminal commands, add `~/.local/bin` to your `PATH`.

To connect from the terminal, run `cloudfield login` and sign in with
GitHub. To claim your server, run `cloudfield link --claim <code>` with
the code from setup. For an invitation, run `cloudfield servers` and
[join the server](teams.md#join-the-server).

**Wrong version.** Put the new directory first on `PATH`. The suggested
`sudo rm -f` deletes the system copy in `/usr/local/bin` and its listed
links. Check who uses them before removing anything.

**App didn't open.** Check the last line even after `Done:` and exit
status 0. A failed build leaves the CLI installed and reports the build's
exit status. Fix the error above it and run `cloudfield gui build`.
If the launcher or temporary pipe failed, start the app yourself.
To use a browser, run `cloudfield gui`.

Automatic launch requires a desktop terminal, `CI` empty or unset and
a normal user session without root, `sudo`, `doas` or `pkexec`. Linux needs
`DISPLAY` or `WAYLAND_DISPLAY` (including X forwarding over SSH) and uses
`gio launch` or, if unavailable, `gtk-launch`. macOS uses `open` from a
graphical login, never over SSH.

### Script options

Replace `sh -s -- --client` with `sh` for the prompt `What is this machine?`.
Enter selects `server` on Linux without either display variable and `client`
on a Linux desktop or macOS. Without a terminal or preset answer, the
script uses `none`.

| Answer | Default install | Next action |
| --- | --- | --- |
| `client` | CLI in `~/.local/bin` | `cloudfield gui build` |
| `server` | Server and CLI in `/usr/local/bin` on Linux | `sudo cloudfield-server setup` |
| `none` | Both in `/usr/local/bin` on Linux, CLI only on macOS | Stop after installation |

System installs use `sudo` unless you're root. Without either, ordinary
downloads fall back to `~/.local/bin`. Server setup needs root.
`--server` on a new server requires root or sudo and installs in `/usr/local/bin`.

Pass flags after `sh -s --`. This installs just the CLI without `sudo`
and works after a failed password prompt.

```sh
curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh | sh -s -- --client --role none --bin-dir "$HOME/.local/bin"
```

| Flag | Environment variable | Effect |
| --- | --- | --- |
| `--version <tag>` | `CLOUDFIELD_VERSION` | Install exactly that tag, including a prerelease, or stop. |
| `--bin-dir <dir>` | `CLOUDFIELD_BIN_DIR` | Choose the install directory. VM servers require `/usr/local/bin`. |
| `--server` | | Without `--role` or `--bin-dir`, set up and start a new server on x86-64 Linux. Each session runs in its own VM. On an installed server, or with `--role` or `--bin-dir`, select just the server program and assume the `server` role. |
| `--vm-server` | | Run the new server setup even where a server is installed. Omit role and component flags and unset their variables. |
| `--data-storage` | | With `--server` on a new server or `--vm-server`, choose `auto`, `existing`, `file` or a whole disk such as `/dev/DISK`. See [storage choices](server-admin.md#make-the-data-disk). |
| `--data-file-size-gib N` | | Set a file size for `file` or `auto`. |
| `--client` | `CLOUDFIELD_COMPONENTS` | Select just the CLI and assume the `client` role unless set separately. The variable accepts `client`, `server` or `both`. |
| `--role <role>` | `CLOUDFIELD_ROLE` | Answer `client`, `server` or `none` in advance. |
| | `CLOUDFIELD_REPO` | Choose a GitHub fork in `owner/repo` form. |
| | `CLOUDFIELD_BASE_URL` | Fetch release files from an HTTPS mirror. |
| `--help` | | Print usage. |

Linux adds relative links for `cfd` and `cfd-server`. On macOS, releases
that support `cfd` add it at CLI startup. Occupied link names stay intact.
An `ln` warning leaves the install usable.

Use the printed command or the full path. Set `NO_COLOR=1` or `TERM=dumb`
to disable colors. When setup writes the server files, its steps appear
just before the quickstart link.

- If `sudo` needs a password with no terminal, the script exits 1. Rerun
  as root, with passwordless `sudo` or over `ssh -t <user>@<host>`.

### Release checks

Both installers try the latest release. If files are missing, they say
why and look for the newest complete older release. Pin a tag to prevent
fallback. They check each binary against `checksums.txt` and the SHA-256
and size in `cloudfield-release.json`.

With OpenSSL 3 or newer, the shell script verifies `cloudfield-release.json.sig`.
Stable and beta use the release key. The nightly key requires an explicit
`vX.Y.Z-nightly.N` tag and a signed manifest matching that tag and the
`nightly` channel. Without signature verification this restriction doesn't
apply.

Integrity checks finish before replacement. If you see `stopped while
replacing binaries`, check which files changed. The server goes first.
Fix the write error and rerun with the same tag.

## Windows install script

On Windows x64 or ARM64, install the CLI and desktop app for your account
with PowerShell 5.1 or 7. Windows runs only the client.

The script runs without prompts or administrator rights. It
[checks the download](#release-checks) without verifying the signature.
It installs `cloudfield.exe` in `%LOCALAPPDATA%\Programs\Cloudfield`, adds
that directory to your user `PATH` and runs `cloudfield gui build`.
Execution policy bypass affects only the new PowerShell process.
Defender settings stay unchanged.

1. Save the script and review it.

   ```powershell
   Invoke-WebRequest -UseBasicParsing -Uri https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.ps1 -OutFile "$env:TEMP\cloudfield-install.ps1"
   Get-Content "$env:TEMP\cloudfield-install.ps1"
   ```

2. Run the saved file.

   ```powershell
   powershell -NoProfile -ExecutionPolicy Bypass -File "$env:TEMP\cloudfield-install.ps1"
   ```

3. Open a **new** terminal so it sees the new `PATH`. Run
   `Get-Command cloudfield.exe` and `cloudfield.exe version`. Check the path
   and tag. Open **Start → Cloudfield** if it didn't open.

The script opens the shortcut only in an interactive, unelevated window
with no redirected input or output and `CI` empty or unset. If it fails,
read the last line. If the build failed, the CLI remains installed.
Close Cloudfield and retry the printed `gui build` command.
[Check a missing shortcut](server-recovery.md#cloudfield-is-missing-from-the-windows-start-menu).

The file accepts `-Version <tag>`, `-BinDir <dir>` and `-Role client`
(default) or `-Role none` (CLI only). Both forms read the [script variables](#script-options)
`CLOUDFIELD_VERSION`, `CLOUDFIELD_BIN_DIR`, `CLOUDFIELD_ROLE`,
`CLOUDFIELD_REPO` and `CLOUDFIELD_BASE_URL`.

### The Windows client

Your configuration, device key and tokens live in `%APPDATA%\cloudfield\`
by default. Keep that directory private.

The installer adds `cfd.cmd` beside the CLI. If that name is taken, it
leaves the file alone and warns you. To claim a server, use the code
with `cloudfield.exe link --claim <code>`.
For a full link or arguments containing `&`, `%` or `^`, call `cloudfield.exe`
directly. A `.cmd` wrapper can split the link or expand part of it.

### Windows Defender and SmartScreen

Windows binaries and local desktop builds lack Windows code signatures.
A matching checksum confirms file integrity only. Keep protection on.
Don't add exclusions or restore quarantined files.
If the installer cannot read the existing CLI to compare its checksum, it
downloads and verifies a fresh copy.

| What you see | What to do |
| --- | --- |
| Browser blocks the download or “Windows protected your PC” | Check the [SHA-256 hash](#manual-install) and follow your organization's policy. |
| The file disappears or you see “virus detected” | Find the detection name in **Windows Security → Virus & threat protection → Protection history**. |
| “Smart App Control blocked an app that may be unsafe” or `An Application Control policy has blocked this file` | Check **Windows Security → App & browser control → Smart App Control**. It requires signed or trusted apps. The installer can't bypass it. |

If the hash matches,
[submit the detected file to Microsoft](https://www.microsoft.com/en-us/wdsi/filesubmission)
as a software developer and open an issue with the detection name.

## Manual install

For a new client without an installer, download and check the CLI yourself.

1. Find your CPU with `uname -m` on Linux or macOS. In PowerShell, run
   `$env:PROCESSOR_ARCHITEW6432`, then `$env:PROCESSOR_ARCHITECTURE` if blank.
2. In an empty directory, save your file and `checksums.txt` from the
   [same release](https://github.com/cloudfield-ai/cloudfield/releases).
3. Open a terminal there. Follow the steps for your system. Stop on any
   mismatch and download both files again. To authenticate the release,
   [verify its signature](#verify-a-release-by-hand) before installation.

| System | x64 (`x86_64` or `AMD64`) | ARM64 (`aarch64` or `arm64`) |
| --- | --- | --- |
| Linux | `cloudfield-linux-amd64` | `cloudfield-linux-arm64` |
| macOS | `cloudfield-darwin-amd64` | `cloudfield-darwin-arm64` |
| Windows | `cloudfield-windows-amd64.exe` | `cloudfield-windows-arm64.exe` |

**Linux or macOS.** This checks the matching file and stops if the target
already exists, including a broken link.

```sh
(
  set -e
  case "$(uname -m)" in
    x86_64|amd64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    *) exit 1 ;;
  esac
  case "$(uname -s)" in
    Linux) file=cloudfield-linux-$arch ;;
    Darwin) file=cloudfield-darwin-$arch ;;
    *) exit 1 ;;
  esac
  sum=$(awk -v f="$file" '$2 == f {print $1}' checksums.txt)
  if command -v sha256sum >/dev/null; then
    printf '%s  %s\n' "$sum" "$file" | sha256sum -c -
  else
    printf '%s  %s\n' "$sum" "$file" | shasum -a 256 -c -
  fi
  target="$HOME/.local/bin/cloudfield"
  if [ -e "$target" ] || [ -L "$target" ]; then
    echo "$target already exists"
    exit 1
  fi
  mkdir -p "$HOME/.local/bin"
  install -m 0755 "$file" "$target"
)
```

Look for `OK` and no errors. Put `~/.local/bin` on `PATH` and check
`cloudfield version` against the release tag.

**Windows.** In PowerShell, change `amd64` to `arm64` on Arm. This checks
the hash, creates the CLI without overwriting a file and adds its directory
to your user `PATH`.

```powershell
& {
  $ErrorActionPreference = 'Stop'
  $file = 'cloudfield-windows-amd64.exe'
  $hash = (Get-FileHash -Algorithm SHA256 $file).Hash
  if ((Get-Content checksums.txt) -notcontains "$hash  $file") {
    throw "No matching SHA-256 for $file"
  }
  $dir = "$env:LOCALAPPDATA\Programs\Cloudfield"
  New-Item -ItemType Directory -Force -Path $dir
  [IO.File]::Copy((Resolve-Path $file).Path, "$dir\cloudfield.exe")
  $path = [Environment]::GetEnvironmentVariable('Path','User')
  [Environment]::SetEnvironmentVariable('Path', "$path;$dir", 'User')
}
```

In a new terminal check `cloudfield.exe version`. To add the desktop app,
run `cloudfield.exe gui build`.

For a Linux server, [check the host first](quickstart.md#1-install-the-server).
Verify `cloudfield-server-linux-<arch>` against its own checksum before
installing it as `/usr/local/bin/cloudfield-server`. Check
`cloudfield-server version` and continue to [First boot](server-admin.md#first-boot).

Other release files include `cloudfield-edge-linux-<arch>`,
`cloudfield-desktop-windows-<arch>.zip`, the [Android APK](#android-app)
and `cloudfield-android.aab`. Use `amd64` or `arm64` for `<arch>`.
The [edge image](edge.md#in-a-container) is
`ghcr.io/cloudfield-ai/cloudfield-edge:<tag>`. To compile the programs yourself,
see [Build from source](../CONTRIBUTING.md#build-from-source).

## Desktop app

The desktop app requires macOS 13 or newer on a Mac. On macOS 12, use
`cloudfield gui` to open the dashboard in your browser.

If you have the CLI, install or rebuild the dashboard in its own window.
The app starts `cloudfield gui` with your CLI's access. On Linux the
launcher runs Electron with `--no-sandbox`. The dashboard has no Node.js
access.

1. Close Cloudfield on Windows. Check `cloudfield version` on any system.
   The app records the path of the CLI that builds it and needs it to run.
2. Run `cloudfield gui build`. Check the `installed` path it prints.
3. Open **Cloudfield** and check that the dashboard loads.

| System | App | Open from |
| --- | --- | --- |
| Linux | `~/.local/share/cloudfield/desktop/` | Application menu via `~/.local/share/applications/cloudfield-desktop.desktop` |
| macOS | `/Applications/Cloudfield.app`, or `~/Applications/Cloudfield.app` if you can't write there | Applications or Spotlight |
| Windows | `%LOCALAPPDATA%\Programs\Cloudfield Desktop\` | Start menu |

On Linux an absolute `XDG_DATA_HOME` replaces `~/.local/share` in both paths.

The window opens within the usable screen area. In a narrow window the
navigation moves to the bottom, but the title bar stays at the top.
If a smaller window leaves too little room for content, the app reduces
magnification without going below 100%.
To reset app zoom, click outside any terminal and press `Ctrl+0` (`Cmd+0`
on macOS).

On Linux, the application menu starts Cloudfield natively on Wayland when
available, avoiding the extra scaling some desktops apply to X11 windows.
With the NVIDIA display driver loaded, the Wayland app paints page tiles
on the CPU to prevent repeated or missing text when scrolling. This leaves
GPU compositing available.
To use X11 instead, set `ELECTRON_OZONE_PLATFORM_HINT=x11` in your desktop
session and reopen Cloudfield.

If you see `cloudfield CLI not found`, restore the CLI at the path shown,
set `CLOUDFIELD_BIN` to its new path, or rerun `cloudfield gui build`.
For startup errors run `cloudfield gui` in a terminal. Windows hides the
app's console.

While open, the app notifies you about sessions that need you and messages
that mention you. It opens `cloudfield://run/<id>` and
[edge join and claim links](edge.md#the-dashboard).

Cloudfield downloads the release ZIP and checks its size and SHA-256 against
the signed manifest. On Windows, for a local ZIP, compare `Get-FileHash -Algorithm SHA256
<path>` with `checksums.txt` first. Only if they match, run
`cloudfield gui build --zip <path>`. This option checks only the ZIP layout.

Cloudfield builds from source for development builds, with `--source` or when
the manifest lists no ZIP. The first build downloads Electron. It uses
Node.js 22.12.0 or newer with npm on `PATH`, or caches a pinned Node.js 22.
Use `--build-dir <dir>` to change the build directory and `--json` for one
JSON line per phase.

## Android app

To open the dashboard full screen on your phone, install the release APK.

The app keeps your connection choice and server address in private storage.
In **Cloudfield Edge** mode it also keeps your device key and sign-in
tokens there. The app excludes this data from backups and device transfers.
Uninstalling or clearing storage deletes it. The next Edge sign-in registers
a new device. See [Privacy](privacy.md) and [Licences](notices.md).

1. On your phone, download `cloudfield-android.apk` from the
   [latest release](https://github.com/cloudfield-ai/cloudfield/releases/latest).
   Open it and allow your browser to install apps if Android asks.
2. Open Cloudfield. Choose **Cloudfield Edge** and tap **Sign in with GitHub**.
   Confirm the code in the browser with the account your server admits.
   The built-in CLI uses end-to-end SSH. The relay carries encrypted traffic.
3. Tap **Open** for your server or **Join** for an invitation. Ask the
   administrator for the ID from `sudo cloudfield-server edge status`.
   Only if it matches, tap **Trust and open** or **Trust and join**.
   Check that your server's dashboard opens.

Join and claim links require Edge mode. If you opened one too early,
choose **Cloudfield Edge** and tap the link again.
[Invitation links](teams.md#join-the-server) supply the server ID.

From another app, share text or a link to Cloudfield's **New session**.
The dashboard receives up to 8,000 characters as a draft task, starting
with the subject if missing from the text. Review it before sending. Nothing
starts until you send it. Back follows dashboard history, returns home
from a share, link or notification, then leaves the app from home.

### Update the app

When a release is out, the app shows a banner. Tap **Update**. The app
downloads the release and Android installs it over the old one. Your
settings and sign-in stay. The app closes to finish, so open it again.

The first time, Android asks you to allow Cloudfield to install apps, then to
confirm the update.

- Android 8 to 11 asks you to confirm every update.
- Android 12 and later normally doesn't ask again. After that first time, the
  app also installs the offered release by itself while the phone is idle on
  an unmetered network, such as Wi-Fi.
  It waits while the open dashboard holds unsent text, or comes from a server
  too old to say. To turn it on earlier or off, touch and hold the app icon,
  open **Connection** and use **Install updates automatically**.
- In **Cloudfield Edge** mode the app offers only your server's release, so
  it never gets ahead of the server. The dashboard shows the offer.

The app installs only the APK the release's signed manifest lists, and Android
refuses one signed with another key. Either way you keep the version you have. If an update fails, the banner shows Android's error. Tap **Update** to
retry, or install the APK from **Release notes** over the app.

Versions without the **Update** button open the APK in your browser. Install
it that way once. Don't uninstall the app first, which deletes its data.

### Notifications and signing

For phone alerts, install a
[UnifiedPush distributor](networking.md#in-the-android-app) such as ntfy.
Turn on **Settings → Notify this device when a session needs me** in
the dashboard. Allow notifications and tap **Send test notification**.

To check the release certificate, run
`apksigner verify --print-certs cloudfield-android.apk`. Its SHA-256 must be
`2d7e0777aa8a24ac0090dcdd4c620910c9ef13c7775b1576ed69230f1dd37c3a`.

## Client files and variables

On your computer, run `cfd status` to check the server link and locate
`config.json`. It holds the links `cfd link` saves and one clone per
workspace in `repos`. A workspace is a repository and its settings.

| Platform | Default file |
| --- | --- |
| Linux | `~/.config/cloudfield/config.json` or `$XDG_CONFIG_HOME/cloudfield/config.json` |
| macOS | `~/Library/Application Support/cloudfield/config.json` |
| Windows | `%AppData%\cloudfield\config.json` |

`CLOUDFIELD_CONFIG_DIR` overrides the platform directory. The CLI then uses
`$CLOUDFIELD_CONFIG_DIR/cloudfield/config.json`.

**Never share or commit these files beside `config.json`.**

- `edge-device-key` is the private key your first `cfd login` creates for
  edge connections.
- `edge-tokens.json` stores each edge's device token, sign-in details and
  last [regional relay](edge.md#regional-relays) failure time.

`cfd logout` revokes the token and deletes the local copy. Your key and
links stay. If the edge is unreachable, the token stays too. Retry logout.
If a retired address prevents revocation, logout deletes the local copy.
Follow the CLI's instructions to revoke the device on the Devices page.

| File or variable | Use |
| --- | --- |
| `~/.ssh/known_hosts` | Checks the SSH host key for address-based connections. A connection by server ID checks the key against that ID. |
| `~/.ssh/cloudfield_config` | [`cfd ssh-config`](terminal.md) writes the `<session>.cloudfield` host block and includes it from `~/.ssh/config`. |
| `~/.ssh/cloudfield_known_hosts` | `cfd ssh` records the verified server key under `cloudfield`. |
| `CLOUDFIELD_BIN` | Path to the CLI executable for the desktop app and `cfd gui build`. |

## The client-side sync daemon

If you use a local clone, the optional daemon fetches every server branch
as agents commit. On catch-up and branch changes, it updates
`refs/remotes/<remote>/` and uses `--prune` to remove stale tracking refs,
including old branch names. Local branches and working files stay intact.

The daemon probes the SSH connection every 30 seconds. If a probe goes
unanswered for 30 seconds, the daemon closes the connection and retries.

**It also pushes your local base branch** on first connection and when
it changes. The default is `main`. Use `--base <branch>` to change it.
A [source mirror](teams.md#source-mirror) rejects pushes to the mirrored
branch. Push upstream instead. The server fetches that branch read-only
and stores any deploy key under `mirrors/`.

1. Check the server and **all fetch and push URLs**. Replace
   `~/code/myproject` with your clone's path.

   ```sh
   cfd status
   git -C ~/code/myproject remote -v
   ```

   A wrong remote can publish your commits elsewhere. Use `cloudfield`
   only if every URL points to your workspace. Otherwise substitute a
   verified remote in `--remote` and the branch check, or stop.

2. Install the service for one clone. Reinstalling replaces its file.

   ```sh
   cfd daemon install --repo ~/code/myproject --remote cloudfield
   ```

3. Run the printed activation command. On Linux, start the service and
   check for `active (running)`.

   ```sh
   systemctl --user daemon-reload && systemctl --user enable --now cloudfield-daemon
   systemctl --user status cloudfield-daemon
   ```

   macOS uses the launchd agent `com.cloudfield.daemon`. On Windows the
   printed command registers the `cloudfield-daemon` Scheduled Task for
   logon. Run it in Command Prompt, then start the task with
   `schtasks /Run /TN cloudfield-daemon`.

4. Run `git -C ~/code/myproject branch -r`. Look for the server branches
   under `cloudfield/`.

To sync in the foreground, use
`cfd daemon run --repo ~/code/myproject --remote cloudfield` after step 1.

**Connection and remote selection**

- The daemon uses the linked server and its host key checks. To switch,
  pass `--server-id <id> --edge-url <edge>`. Git URLs stay unchanged.
- Without `--remote`, check the remote printed at startup before pushing.

## Verified releases

Cloudfield checks the Ed25519 signature in `cloudfield-release.json.sig`
against built-in keys. It checks the signed `cloudfield-release.json` for
the requested tag, then verifies each binary's size and SHA-256 before
replacing anything. A failed check leaves the binaries alone.
For [signed image digests](edge.md#verifying-an-image), check the same
manifest. See [release signing](security.md#release-signing).

### Verify a release by hand

On the download computer, use OpenSSL 3 and `jq`. Put the asset,
manifest and signature from one release in a fresh directory. Work there.
**Stop on any failure. Don't run the asset until every check passes.**

1. Replace `TAG` with the exact release tag you requested. This example
   checks the Linux x64 CLI. Keep the same shell for all three steps.

   ```sh
   tag='TAG'
   asset=cloudfield-linux-amd64
   case "$tag" in
     *-nightly.*) channel=nightly; key=Yh3xrJmdB5diD+Xx5TkFWbd3Uwk5fWBCZXSYBrlewYc= ;;
     *-beta.*) channel=beta ;;
     *) channel=stable ;;
   esac
   if [ "$channel" != nightly ]; then
     key=J+AIq6GUVbRtEQ1ORqKJe3uh9JhvZkEQJQtYpxKbxD8=
   fi
   printf '%s\n' '-----BEGIN PUBLIC KEY-----' "MCowBQYDK2VwAyEA$key" \
     '-----END PUBLIC KEY-----' > cloudfield-release.pub
   openssl pkey -pubin -in cloudfield-release.pub -noout -text
   ```

   Expect `ED25519 Public-Key`. The keys match `internal/selfupdate/keys.go`.
   Cloudfield is changing its release key. For a beta or stable release signed
   with the next one, replace the `key=J+AI...` value in the block with
   `qBaLDY6+CjWM7/ClE0Ij2dkkWKhLzcUoqPLWXf+Je0Y=` and run step 1 again.

2. Check the signature, then the signed tag, channel and byte count.
   Expect `Signature Verified Successfully` followed by `true`.

   ```sh
   openssl base64 -d -A -in cloudfield-release.json.sig -out cloudfield-release.sig.bin &&
     openssl pkeyutl -verify -pubin -inkey cloudfield-release.pub -rawin \
       -in cloudfield-release.json -sigfile cloudfield-release.sig.bin &&
     jq -e --arg tag "$tag" --arg channel "$channel" --arg asset "$asset" \
       --arg size "$(wc -c < "$asset")" \
       '.version == $tag and .channel == $channel and
        .assets[$asset].size == ($size | tonumber)' cloudfield-release.json
   ```

3. Compare the two SHA-256 values. They must match exactly. On macOS
   substitute `shasum -a 256 "$asset"` for the last line.

   ```sh
   jq -er --arg asset "$asset" '.assets[$asset].sha256' cloudfield-release.json
   sha256sum "$asset"
   ```
