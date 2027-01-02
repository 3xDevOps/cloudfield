# Contributing to Cloudfield

How to build Cloudfield from source, run your build beside an installed release,
test it, put it on a test server, and get it merged. Cloudfield has a Linux
server (`cloudfield-server`) that runs coding agents in containers, a client CLI
(`cloudfield`) for Linux, macOS and Windows, and a web dashboard built into both
binaries. See the [glossary](docs/README.md#concepts) for terms such as
member, environment and harness.

If a test, CI job or packaging tool names a missing contributor file
under `docs/`, look for the same path under [engineering/](engineering/README.md).
For example, `docs/testing.md` moved to [engineering/testing.md](engineering/testing.md).
The [connector listings](engineering/README.md#maintain-listings-and-examples)
and their policy drafts moved there too.

## Before your first pull request

Anyone can open an issue. To contribute code or documentation:

1. [Open an issue](https://github.com/cloudfield-ai/cloudfield/issues/new)
   explaining what you want to change and why. Use your own words and
   keep it to one screen. For security problems, [email us instead](#security).
2. Wait for a maintainer to approve your issue. A bot will confirm that
   you're a verified contributor. You can then open pull requests without
   repeating these steps. If a bot closed your pull request, ask a maintainer
   to reopen it or submit a new one.

We automatically close pull requests from unverified contributors, not
their issues. Maintainers and trusted bots are exempt.

**For maintainers:** Any new issue reply from a person with write access
or higher that contains `lgtm` verifies the issue author. Case and word
boundaries don't matter: even `not LGTM` counts. Comments on pull requests
don't count. The first approval creates the `contributor-approvals` branch
from `main`'s initial list. To revoke verification, remove the account's
line from `.github/APPROVED_CONTRIBUTORS` on that branch. The first column
is the GitHub account ID. The username and, for new approvals, the issue
number follow it.

For immediate closure on public repositories, allow `pull_request_target`
and `schedule` in an [Actions event policy](https://docs.github.com/en/actions/how-tos/administer/control-workflow-execution)
scoped to `.github/workflows/pr-gate.yml`. The scheduled check catches
missed pull requests twice an hour.

```mermaid
flowchart LR
  A[Change code] --> B[make build]
  B --> C[Test locally]
  C --> D[Run or deploy the dev build]
  D -->|works| E[Open a pull request]
  D -->|broken| A
  E --> F[CI]
  F -->|red| A
  F -->|review and checks pass| G[Merge queue]
  G --> H[main]
  H -->|green push CI| I[Nightly candidate]
```

## Toolchain

| Tool | Version | Used for |
| --- | --- | --- |
| Go | 1.26 (`go.mod` pins toolchain go1.26.11) | Server, CLI, edge |
| GNU make | any recent | Builds and checks |
| Bun | 1.3.14 (`web/.bun-version`) | Dashboard dependencies and tests |
| Node.js | 22+ (22.12+ for the desktop shell, 22.13+ for `make test-native-hooks`; 22.22.2+ on 22.x, 24.15+ on 24.x or 26+ for the dashboard component tests) | Dashboard build and dev server, desktop shell |
| git | recent | Builds, integration tests |
| Docker | recent | Integration and end-to-end suites, the server's runtime, the Android build |
| ShellCheck | on PATH | `make lint-workflows` |
| OpenSSL 3 | 3.x | `make test-scripts`; on macOS, `brew install openssl@3` and put its `bin` first on `PATH` |

`make build` compiles the Go binaries with `CGO_ENABLED=0`. Serving the
embedded dashboard needs neither Node.js nor Bun.

## Build from source

```sh
git clone https://github.com/cloudfield-ai/cloudfield
cd cloudfield
make build
```

`make build` builds the dashboard into `web/dist` (Bun installs the
dependencies, Node runs the Next build), then the Go binaries for the
active Go target. The examples below use Linux paths.

| File | What it is |
| --- | --- |
| `dist/cloudfield` | The client CLI (add `.exe` on Windows), which serves the dashboard with `./dist/cloudfield gui` |
| `dist/cloudfield-server` | The server, released for Linux. It serves the dashboard on its tailnet web port |
| `dist/cloudfield-edge` | The edge relay ([docs/edge.md](docs/edge.md)), released for Linux |

`web/embed.go` embeds `web/dist` when Go compiles, so rebuild the binaries
after a dashboard change. If the embedded output lacks the dashboard,
page requests can return HTTP 503 with
`dashboard not built: this server binary embeds no web/dist`.

By default the Makefile sets the version from `git describe --tags --always --dirty`:

```console
$ ./dist/cloudfield version
cloudfield v0.7.1-beta.1-12-gabc1234-dirty (abc1234)
```

That is 12 commits past the example tag `v0.7.1-beta.1`, at commit `abc1234`,
with uncommitted changes. The SSH version gate ranks it above that tag
and below the next higher version. Update checks rank this source build
(build 0) below every numbered release, even its base tag if numbered.
Without a reachable tag the default
is an abbreviated hash
(run `git fetch --tags`), and a plain `go build` reports `dev`. Neither compares
with a release, so update checks and version gates never count them as
behind.

`make release-binaries` builds the ten release binaries into `dist/`: server
and edge for Linux, the CLI for Linux, macOS and Windows, each on amd64 and
arm64. `SERVER_PLATFORMS`, `EDGE_PLATFORMS` and `CLI_PLATFORMS` pick the
targets, for example `make release-binaries SERVER_PLATFORMS=linux/arm64
EDGE_PLATFORMS= CLI_PLATFORMS=` for one server binary.

## Run a development build

Call `./dist/cloudfield` by path. Building it leaves an installed `cfd`
outside `dist/` untouched.

With the same settings both use the same link config
(`~/.config/cloudfield/config.json` on Linux without `XDG_CONFIG_HOME`,
`~/Library/Application Support/cloudfield/config.json` on macOS,
`%AppData%\cloudfield\config.json` on Windows), the edge device key beside
it and, by default, `~/.ssh/known_hosts`. To select a separate directory, set
`CLOUDFIELD_CONFIG_DIR` before starting the client. `./dist/cloudfield link`
changes the saved links. An open app checks for changes on subsequent
requests. Each `cfd gui`, including the desktop app's, binds a free port
on 127.0.0.1 unless you choose one with `--port`. A busy port on Linux can give
`cloudfield: localgw: listen: listen tcp 127.0.0.1:8080: bind: address already in use`.

To give the dev CLI its own device key and links on Linux or macOS, point
`HOME` and `CLOUDFIELD_CONFIG_DIR` at a fresh directory for every dev CLI
command, sign in to the edge, and link the server by its id (set `server_id` from the list)
([docs/teams.md](docs/teams.md#join-the-server)):

```sh
devhome=$(mktemp -d)
HOME=$devhome CLOUDFIELD_CONFIG_DIR=$devhome ./dist/cloudfield login
HOME=$devhome CLOUDFIELD_CONFIG_DIR=$devhome ./dist/cloudfield servers
HOME=$devhome CLOUDFIELD_CONFIG_DIR=$devhome ./dist/cloudfield link --from-edge "${server_id:?set server_id from the list}"
HOME=$devhome CLOUDFIELD_CONFIG_DIR=$devhome ./dist/cloudfield gui
```

Device keys identify devices. To test as a second member, sign in with
a different invited GitHub account that belongs to that member.

> [!WARNING]
> `cfd gui` can check for updates and the dashboard can offer one
> ([update prompts](engineering/dashboard-frontend.md#update-prompts)).
> Accepting it or running `./dist/cloudfield update` can replace the dev CLI,
> a Linux server beside it and the installed desktop app. On a host with
> a root server unit the CLI can hand off to the server updater instead.
> Set `CLOUDFIELD_NO_UPDATE_CHECK=1` to disable background release checks.

### The desktop app

`./dist/cloudfield gui build --source` replaces your installed desktop app, builds it from
source, and ties it to the absolute path of `dist/cloudfield`. If `dist/` is then
deleted or moved, the app stops with `The CLI that installed this app is no
longer executable at <path>`. Run `cfd gui build` with the released CLI to
go back. To try the shell on the dev CLI without touching the installed app:

```sh
cd desktop && npm ci && CLOUDFIELD_BIN="$PWD/../dist/cloudfield" npm start
```

### The dashboard with hot reload

Run Next's dev server against a local gateway
([details](engineering/dashboard-frontend.md#runtime-boundary-and-commands)):

```sh
./dist/cloudfield gui --port 8080 --url          # terminal 1: prints a URL with ?token=
cd web && CLOUDFIELD_DASHBOARD=http://127.0.0.1:8080 \
  bun run dev -- --port 3000 --hostname 127.0.0.1   # terminal 2
```

Keep the token private. Open `http://127.0.0.1:3000/?token=<token>` with the token from terminal 1;
it works until that `cfd gui` exits. Edits in `web/src` reload in the
browser. Rebuild and restart the affected Go process after gateway or server changes.

The deployment below needs Linux, Docker and systemd. See
[Deploy a development build to a test server](#deploy-a-development-build-to-a-test-server).

## Test your change

Pull request CI selects checks by path. Before opening a pull request, run those
that cover what you changed, narrowed to your own tests (`go test -run`)
where you can:

| Command | Catches |
| --- | --- |
| `make fmt-check` | Go files gofmt would change |
| `make vet` | Local vet pass including the `edgeupgrade` and `kvm` checks and `wire/`. CI uses lint and vet-client |
| `make lint` | golangci-lint findings, then `make vet-client`: `go vet` of the client and its tests for Windows and macOS; both under `go.mod`'s toolchain (no install needed) |
| `make lint-workflows` | Workflow mistakes (actionlint, with ShellCheck on embedded scripts) |
| `make test` | Go unit tests, with the race detector |
| `make test-scripts` | Installer, deploy, release and CI script tests, including a real nginx check when available |
| `make public-audit` | Selected private paths and patterns, old names, missing guide index entries and the `user-docs/` checks (Python 3) |
| `cd web && bun run typecheck && bun run test` | Dashboard type errors and component tests (`bun install --frozen-lockfile` first) |

`make fmt-check` uses the `gofmt` from the Go toolchain pinned in `go.mod`.

The merge queue runs the integration and dashboard end-to-end suites, so
you need not run them before you open a pull request. Run one locally to
reproduce or debug a failure: `make test-integration` (real Docker and git)
for server work that touches containers, git or storage, and
`make test-e2e` for dashboard flows. No job before `main` runs the
Assistant eval, the Session prompt eval, `make android` or the edge image,
so run the one your change touches.
[engineering/testing.md](engineering/testing.md#which-suite-to-run) maps each kind of
change (Go, dashboard, scripts, desktop, Android, edge) to its suite.

Pull request CI runs `changes`, `audit` and `CI gate` even for root Markdown
alone. `scripts/ci-classify-areas.sh` selects Go and dashboard jobs.
For example, `docs/agents.md`, `docs/harnesses.md` and `docs/install.md`
trigger Go checks.
The merge queue runs those and the integration and dashboard end-to-end
suites on every change before it reaches `main` (`gh workflow run
ci-ready.yml --ref <branch>` runs the latter on a branch before then),
and the push to `main` runs the rest (arm64, the edge image, Windows, the release build)
([How CI runs the suites](engineering/testing.md#how-ci-runs-the-suites)). Inside a
Cloudfield session, isolate the test shell from inherited session variables
([how](engineering/testing.md#running-the-docker-suites-inside-a-session)).

## Deploy a development build to a test server

`make deploy` puts your server build on a Linux machine with systemd and
Docker. It skips tests and CI.

```sh
DEPLOY_HOST=user@host make deploy   # over SSH
make deploy                         # this machine
```

1. It builds the dashboard and cross-compiles `cloudfield-server` for the
   target (amd64 or arm64).
2. It installs it as `/usr/local/bin/cloudfield-server`, with one SSH
   multiplexed connection on remote deploys and one privileged command.
3. It installs and enables `packaging/systemd/cloudfield-server.service` only if
   the target has no `cloudfield-server` unit. Without an
   `/etc/cloudfield/server.conf` it then writes one that sets
   `session-runtime` to `docker`, because it prepares no host for VMs. It installs
   `packaging/systemd/cloudfield.slice` every time.
4. It restarts the service, checks `systemctl is-active` and checks the
   installed binary's `version` output. An inactive unit gives
   `deploy: cloudfield-server is not running after restart; check journalctl -u cloudfield-server`.

The script does not install the CLI, change an existing server configuration or pull
Docker images. Starting the server can change its data. The default
standard image in `ghcr.io/cloudfield-ai/cloudfield-standard` uses the tag the build
descends from. For example, the tag component is `v0.7.1-beta.1` for
`v0.7.1-beta.1-12-gabc1234`, or `latest` without a release tag. If the build
version does not exactly match a release tag, the Browser tab defaults to `cloudfield/browser:test`, which the server never pulls, and
fails with `runtime: image cloudfield/browser:test is built locally and is
missing from the daemon` until you run `make browser-image` on the target
or set `tag` to a published release and run
`sudo cfd-server config set browser-image ghcr.io/cloudfield-ai/cloudfield-browser:"${tag:?set tag}"`
and restart. The server tries to link `cfd-server` beside its binary when systemd
starts it; where `cfd-server` is not found, type `cloudfield-server`, the same
command.

### On a server that runs a release

> [!WARNING]
> Deploy development builds to a separate test server. A server your team
> uses may not be able to go back to a release afterwards.

Starting a development build can advance the schema without a deploy backup.
Migrations (`internal/store/migrate.go`) never run backwards. If your
branch adds one beyond the release schema, that release refuses to start:

```text
store: database schema version N is newer than this binary supports (M)
```

Migrations are tracked by number only. If yours later ships in a different
form, a release will not apply it again.

The SSH version gate compares build and hotfix when both sides carry
builds. Otherwise it compares versions against the server's base tag.
An older client can still query server info and update status. Other
gated requests fail with RPC error `-32005`.
The refusal includes the client and server versions and update instructions
for that client. Use `cloudfield update` on the client machine.

A server stamped `dev` or a bare hash imposes no version floor. The rule works the
other way too: a release server refuses a dev CLI built from an older
release.

`sudo cfd-server update` follows the server's release channel and can
replace the server and the CLI beside it. A source build with build number
zero never schedules its own update. Full checks normally run every six
hours, with additional pointer checks every five minutes on a chosen
channel with automatic updates on. Set `CLOUDFIELD_NO_UPDATE_CHECK=1` in
`/etc/cloudfield/cloudfield-server.env` and restart the service to disable
background checks.

Before deploying, record the installed release and keep a backup outside
the data directory. Choose one method.

- With a read-only storage snapshot, [back up a running server](docs/server-recovery.md#back-up-a-running-server).
  Keep the archive, its trusted digest and the highest controller epoch.
- Otherwise, [back up a stopped server](docs/server-recovery.md#back-up-a-stopped-server).
  Keep the whole set together.

### Test the latest main

A nightly release is a `main` commit with green push CI, normally the newest eligible
one when its run started ([Nightlies](#nightlies)), published and signed
like any release. A server on the `nightly` channel can install it. The
CLI and desktop app follow the default linked server when available.

```sh
sudo cfd-server update --channel nightly --yes
sudo cfd-server update
```

For a `main` commit that is not in a nightly yet, build it yourself:

```sh
git fetch --tags origin
git switch --detach origin/main
make build                          # or: DEPLOY_HOST=user@host make deploy
```

Successful uploads in push CI retain `binaries-go` (Linux and macOS)
and `binaries-go-windows` for seven days. These CI artifacts lack the
release signature and checksum list. Set `run_id` to the listed run ID.

```sh
gh run list --workflow ci.yml --event push --branch main --commit "$(git rev-parse origin/main)" --limit 1
gh run download "${run_id:?set run_id}" --name binaries-go --dir cloudfield-main
```

## Go back to a release

If your branch added no migration, choose the release your build descends
from or a newer one. A source build has build number 0, so the updater
can accept an older numbered release. On the server, set `tag` and run

```sh
sudo cfd-server update --version "${tag:?set tag}"
```

The updater verifies the signature, keeps the previous binary at its path with `.prev`
appended, attempts rollback on a failed start and refuses an older schema.

```text
refusing to downgrade: this database is at schema N and <tag> only knows schema M; it could not open it
```

To downgrade from a numbered release, a super admin sets `tag` to the
older release **on the client** and runs
`cfd server update --version "${tag:?set tag}" --allow-downgrade`.
The same database check applies.

If the release cannot read the migrated database, stop the service and
preserve the current data separately. Restoring loses changes since the
backup. The development binary can migrate a restored database again.

1. Before restoring, reinstall the pre-deploy server binary at the path
   the service uses. With [the installer](scripts/install.sh), choose
   `--server --role none --version <tag>` for the recorded release.
   Leave the service stopped. Check the installed binary's version.
2. For a snapshot archive, [restore into a new directory](docs/server-recovery.md#restore-into-a-new-directory).
   For a stopped-server copy, [restore the whole set at its original path](docs/server-recovery.md#back-up-a-stopped-server).
   Only the snapshot archive works with `cfd-server restore`.
3. Start only one controller. Check the server ID and a known conversation.
   Reapply member removals, device revocations and other access changes
   made since the backup before reopening access.

Building in `dist/` leaves a separate installed CLI in place. If you ran
`./dist/cloudfield gui build --source`, run `cfd gui build` to tie the desktop app to
the release again. `make clean` deletes `dist/`.

## Desktop shell

`desktop/` is an Electron window around `cfd gui`. It bundles no CLI: it
checks `CLOUDFIELD_BIN`, the installer binding,
`cloudfield` on `PATH` and default install locations in that order.
An invalid explicit path or binding stops startup. `cfd gui build` can
install a prebuilt app on Linux, macOS and Windows when available.
Source builds use `desktop/embed.go`
([docs/client-install.md](docs/client-install.md#desktop-app)), so a new
file the shell needs at run time goes in both `desktop/embed.go` and the
`files` list in `desktop/electron-builder.yml`. `make test-scripts` runs its
tests (`cd desktop && node --test`). To build an installer for this machine:

```sh
cd desktop && npm ci && npm run dist   # into desktop/dist/
```

<details>
<summary>Installers for other platforms</summary>

From `desktop/`, use `npm run dist -- --linux` on Linux for AppImage and
deb, `npm run dist -- --win` on Windows for NSIS or
`npm run dist -- --mac` on macOS for dmg and zip. Treat these as test
builds. The macOS target specifies an ad hoc signature.

</details>

The desktop app's icons are the Cloudfield logo set's files from
`public/cloudfield/png/` of the website checkout, in
`desktop/build/icons/`: `favicon-16.png`, `favicon-32.png` and
`favicon-48.png` as `16x16.png`, `32x32.png` and `48x48.png`, and
`app-icon-256.png`, `app-icon-512.png` and `app-icon-1024.png` as
`256x256.png`, `512x512.png` and `1024x1024.png`. The set has no 64 or 128 px
file, so `64x64.png` and `128x128.png` are `cloudfield-app-icon.svg` rendered
at those sizes the way the website's `scripts/cloudfield-logo/render.mjs`
renders its PNGs (Chromium through Playwright, transparent background).
`desktop/build/icon.ico` holds those six sizes from 16 to 256 px:

```sh
python3 -c 'from PIL import Image; d = "desktop/build/icons/"; f = [Image.open(f"{d}{s}x{s}.png") for s in (16, 32, 48, 64, 128, 256)]; f[-1].save("desktop/build/icon.ico", sizes=[i.size for i in f], append_images=f[:-1])'
```

After the set changes, copy, render and build them again. The Play feature
graphic is `web/public/cloudfield-logo-small.svg` on the dark `--canvas`;
[android/listing/README.md](android/listing/README.md#feature-graphic) has
the setup and the command that render it again.

The dashboard's icons, favicons and logo are the Cloudfield logo set's files,
copied unchanged from `public/cloudfield/` of the website checkout:
`web/public/cloudfield-mark.svg`, `cloudfield-mark-for-light-backgrounds.svg`,
`cloudfield-logo-small.svg` and `cloudfield-favicon.svg` from the folder
itself, and
`web/public/icons/` from its `png/` folder (`icon-192.png`, `icon-512.png`,
`maskable-*.png` as `icon-maskable-*.png`, `apple-icon-180.png` as
`apple-touch-icon.png`, and `favicon-16.png`, `favicon-32.png`,
`favicon-48.png`). After the set changes, copy them again under these names.
The Edge's pages embed their own copies of `cloudfield-logo-small.svg`,
`cloudfield-mark.svg`,
`cloudfield-favicon.svg`, `icons/favicon-32.png` and
`icons/apple-touch-icon.png` in `internal/edge/service/templates/images/`;
copy those again too. `TestAssetCopiesMatchTheirSources` fails until they
match. The connector consent page embeds `internal/connector/cloudfield-logo-small.svg`;
copy `web/public/cloudfield-logo-small.svg` there for `TestConsentLogoIsTheDashboardsFile`.

The Android app's launcher and notification icons are VectorDrawables in
`android/app/src/main/res/drawable/`, generated from the Cloudfield logo set in
the website repository (`public/cloudfield/`). After
the set changes, run `python3 scripts/android-icons.py <checkout>/public/cloudfield`
and commit what it writes. The launcher's background colour is
`ic_launcher_background` in `android/app/src/main/res/values/colors.xml`.

## Android shell

`android/` is a Kotlin WebView app that loads a server's dashboard or, in
Cloudfield Edge mode, the local gateway of the `cloudfield` CLI it carries
([docs/install.md](docs/install.md#android-app)). It builds in containers
pinned by digest, so it needs Docker, make, git and host tools including `unzip` and `cmp`,
but no host Android SDK:

```sh
make android         # run tests and build the release APK and app bundle
make android-debug   # build a debug APK without tests
```

Install the debug APK with `adb install -r dist/cloudfield-android-debug.apk`.
The release APK and bundle use `ai.cloudfield.android` from
`android/app/build.gradle.kts`. Unsigned filenames include `-unsigned`.
The APK is the `github` flavor, which installs its own updates
(`AppUpdate.kt`). The bundle is the `play` flavor. It lacks the install
permission, because Google Play forbids apps that update themselves.

`make android` builds the dashboard first, then writes the CLI to
`android/app/src/main/jniLibs/<abi>/libcloudfield.so`. A debug or unsigned APK
cannot replace a release signed with a different key. Open `android/` in
Android Studio. A change to what the app stores or sends also changes
the Play listing in `android/listing/` and [docs/privacy.md](docs/privacy.md).

<details>
<summary>Signing, version codes and pinned dependencies</summary>

With signing variables set, `make android` writes `dist/cloudfield-android.apk`
and `dist/cloudfield-android.aab`. The build checks the APK ID and compares
the APK and bundle signatures with the keystore certificate. Keep the
keystore outside the checkout. To create a throwaway keystore, run

```sh
keytool -genkeypair -storetype PKCS12 -keyalg RSA -keysize 2048 -validity 10950 \
  -keystore /path/outside/the/checkout/throwaway.p12 -alias throwaway
```

For a local test, use the environment variables in the
[Makefile](Makefile) under `ANDROID_SIGNING`. Set the keystore path,
the alias `throwaway`, and both passwords, then run `make android`.
Use the same key and store password for this PKCS12 keystore.
Signed builds require a valid release version. `scripts/android-version-code.sh`
derives the code from the tag or, for a positive `RELEASE_BUILD` on the
make command line, uses `100000000 + RELEASE_BUILD * 100 + RELEASE_HOTFIX`.
A nightly and its promotions share a code. A local unsigned build without
a valid tag or build arguments falls back to 1.

`ANDROID_IMAGE` in the `Makefile` (a Cirrus Labs image)
moves together with `compileSdk` and `buildToolsVersion` in
`android/app/build.gradle.kts`.

`android/gradle/verification-metadata.xml` records SHA-256 checksums for resolved
artifacts. After changing `android/gradle/libs.versions.toml`, regenerate it
from a cold cache, then run `make android` and `make android-debug` with
`ANDROID_GRADLE_HOME` set to an empty directory:

```sh
# Start in a clean checkout without Gradle build or cache directories.
GRADLE=$(mktemp -d) && docker run --rm -u "$(id -u):$(id -g)" \
  -v "$PWD/android":/src -w /src -v "$GRADLE":/gradle \
  -e HOME=/gradle -e GRADLE_USER_HOME=/gradle \
  ghcr.io/cirruslabs/android-sdk@sha256:f9b3ea9ed2b5fc9522adae82c7b4622ab7aa54207ef532c8e615a347dca08f31 \
  ./gradlew --write-verification-metadata sha256 \
    test assembleGithubRelease bundlePlayRelease assembleGithubDebug
```

</details>

## Edge image

`images/edge/Dockerfile` builds the edge's container image. CI builds and
smoke-tests it on amd64 and arm64 on every push to `main`. [engineering/testing.md](engineering/testing.md#the-edge-image)
has the local check and how to force the CI jobs on a branch.

## Commits and pull requests

Commit messages, pull request titles and code style follow
[AGENTS.md](AGENTS.md#commits). For any change a user sees, update the
[reader guides](docs/README.md) in the same pull request. Link new guides
from the index with paths relative to `docs/`, such as `install.md`.
Cloudfield embeds the Markdown files at the top of `docs/`. Run
`make public-audit` to check for unlisted guides.
Put new engineering notes, designs and contributor guides in
[engineering/](engineering/README.md), outside the product. Update
existing references at the paths in that index. Both directories are
public.

An agent working inside a Cloudfield session ends
every pull request description with `Opened from Cloudfield session <session id>`, using
the `run_id` that `cloudfield-internal status` reports, so the server can find the
pull request for that session.

A pull request description follows `.github/pull_request_template.md`: the
goal in one sentence, `What it looks like` for a change to what a person
sees, `Found on the way` for faults outside the goal that are the same on `main`, and one
table line per review round
([AGENTS.md](AGENTS.md#pull-request-descriptions)). What counts as a review
finding, when review rounds end, and which changes get a security pass are in
the merge gate
([AGENTS.md](AGENTS.md#working-in-parallel-as-a-cloudfield-agent)).

AI tools are welcome under the [AI contributions policy](AI_POLICY.md): you
own what you submit, you add `This PR was made with the help of <name of
tool>.` to the pull request description, and you never list an AI tool as a
commit or pull request co-author.

## Security

Do not report a security problem in a public issue or pull request, and
never put live credentials in a report.
Email <team@cloudfield.ai> instead.

## Releases

Cloudfield ships on three release channels, `nightly`, `beta` and `stable`.
When enabled, `nightly.yml` looks for a green `main` commit
among the last 30 first-parent commits by default. An admin promotes a
nightly to beta and a beta to stable with
`promote.yml`; a promotion rebuilds the same commit under the new tag and
keeps its build number. A fix to a released line goes out as a hotfix tag on
a `release/X.Y` branch. Each channel's newest release is named by a signed
pointer, and releases order by signed build number and then hotfix. The admin steps that
must exist first are listed in order under
[Set up releases](#set-up-releases).

### Tag a release

The one-time release of `v0.8.7` used direct beta tags on `main`.
The workflow still accepts other valid main-path
tags as build 0. Channel pointers do not advance for them and Promote
rejects them as sources. Use nightly and Promote for new releases.

The tag workflow routes a final `vMAJOR.MINOR.0` or an alpha, beta
or rc tag with a numeric suffix to `main` and a final tag with a positive
patch number to `release/MAJOR.MINOR` ([Hotfixes](#hotfixes)).
It refuses pushed `-nightly.N` tags. A `main` tag's
exact commit needs a successful `CI` run from a push to `main`; a pull
request run, a merge queue run or another commit's run does not count on
its own. The latest matching push attempt must have succeeded. Push CI
can reuse the latest queue result for that commit if the run succeeded,
its `CI gate` passed, comparison is complete and no cache inputs changed.
It still runs `changes`, `audit`, deferred jobs and `CI gate`. Otherwise the full suite
runs, with VM selection by path
([How CI runs the suites](engineering/testing.md#how-ci-runs-the-suites)).
If you rerun the queue workflow after the push, rerun the entire push
workflow with `gh run rerun <run-id>`. The check reads the push run.
Rerunning only failed jobs is insufficient.

Push tags one at a time. GitHub starts no workflow for a push with more
than three tags. Do not create the GitHub release yourself.
`.github/workflows/release.yml` checks the pusher and triggering actor
for repository admin access, checks for the release signing key,
validates the tag and CI, then calls `.github/workflows/release-build.yml`.
That builds the release binaries, the Linux, macOS and Windows
desktop zips, the signed Android app, the guest kernel for session VMs and
the browser, edge and standard images from the tag's commit, and runs the
edge upgrade qualification and a Defender scan. Its `release` job
uses the signing key. It checks out the `main` commit that
`release-policy` read, checks that the Go binaries record the tag's commit,
signs the assets with that checkout's `release-manifest` and uploads them
to a draft with its `scripts/publish-release.sh`. After
checking the draft against the signed manifest it publishes a normal
release unless the signed channel is `nightly` or `beta`. Those channels
use GitHub prereleases and signed pointers. Channel-aware clients
can use those pointers. Latest
goes to the published stable release with the highest
signed build and hotfix, above every release from before channels, which
carry no build. Among those, the highest version wins.

Besides the binaries, the guest kernel (`cloudfield-vmlinux-x86_64`) and its
`cloudfield-vmlinux-x86_64-source.tar`, the desktop zips, the Android
APK and AAB and `cloudfield-notices.txt`, a release carries `checksums.txt` and a manifest signed with Ed25519
(`cloudfield-release.json` and `.sig`) that both update commands verify, and the
installer too when OpenSSL 3 is present. Images carry Sigstore build
attestations. Windows and macOS binaries are not code-signed.

A failed run can leave images, tags or a draft. Check which steps
completed before `gh run rerun <run-id> --failed`. Use a new tag to
correct a complete published release.

### Distributing source and licenses

Keep the release tag's complete source (including build and installation
scripts, patches and lockfiles) freely downloadable wherever you offer the
binaries. GitHub's **Source code** archives cover the checkout, **not**
Linux or external dependencies. Mirror the matching kernel source archive
with the binary; [building and recovering kernel source](engineering/testing.md#the-guest-kernel)
explains what to verify, including for older tags. Do not promote a commit
that predates source packaging without backporting the packaging changes.

Before distributing a build or pushing a release tag:

- Check `cloudfield-notices.txt` against the linked Go modules and the
  dashboard's installed production dependencies. Run `make dashboard` then
  `make release-notices` locally. Supply missing dashboard licenses and
  review Go license warnings, bundled
  code, patches and nested notices against upstream; package-level discovery
  alone cannot establish which files reach the browser or their terms. Keep
  `/third-party-notices.txt` with the dashboard and its embedded copies.
- Check the APK and AAB's `assets/cloudfield-notices.txt`, the resolved
  Android release runtime classpaths and their AAR/JAR notices, including
  AndroidX and UnifiedPush. Verify each Windows zip retains the Cloudfield,
  Electron and Chromium terms. Check the exact Chromium, Electron and media
  library builds for any additional notice, source or relinking requirements.
- For each architecture and image digest, inventory the actual layers, not
  just the Dockerfile. In the standard and browser images compare
  `/usr/share/doc/cloudfield/packages.tsv` (binary name/version and source
  name/version) with package copyright files. Include separately installed
  toolchains, browsers and npm packages, and check the edge base image too.
  Preserve upstream notices and obtain matching source packages, patches,
  build scripts and any required installation information for components
  requiring source delivery. Provide those alongside the affected downloads
  with clear instructions from the registry or store listing. A version
  inventory, an upstream URL or the Linux guest archive does not do that.

Resolve missing rights, notices or corresponding source **before** distribution;
retain the exact materials and test anonymous access for each delivery channel,
including mirrors. Do not publish signing keys, local caches or credentials.

### Promote

An admin promotes a published nightly to beta, or a published beta to
stable, with `.github/workflows/promote.yml` on `main`:

```sh
gh workflow run promote.yml -f from=v0.9.0-nightly.12 -f to=beta
```

It takes the commit and build from the source's signed manifest, requires
green push CI for that commit and requires a (build, hotfix) pair above the channel's
pointer. A second beta of the same nightly fails this check.
Promote calls `release-build.yml`, whose `release` job creates the
annotated tag (`vX.Y.Z-beta.N` or `vX.Y.Z`, with a `build:` line) once
every asset is built. `-f version=X.Y.Z` names another version, at least
the current nightly base. A failed run is re-run with `gh run rerun
<run-id> --failed`. A new dispatch can reuse a matching unpublished tag
for the same commit, version and build.

A published nightly needs no minimum run time before promotion to beta.
Every Promote run still needs approval from a required reviewer of the
`release` environment. Set `run_id` to the workflow run ID
and read the approval comments.

```sh
gh api repos/cloudfield-ai/cloudfield/actions/runs/"$run_id"/approvals --jq '.[] | .state, .comment'
```

Promote runs only from `main`, and refuses a dispatcher or re-runner who is
not a repository admin. Use an authorized administrator's session.
`from` is a nightly or beta tag, or the full SHA of
one; `to` is `beta` or `stable`.

The first stable promotion used `first-pointer` to create `stable.json`
and `beta.json` for `v0.8.7`. The workflow rejects this option once
either pointer exists.

When Promote advances the beta pointer it requests a move of `cloudfield-edge:beta` through `promote-edge.yml`
(`:stable` moves by hand, as the Edge releases note below says).

### Nightlies

`.github/workflows/nightly.yml` needs `NIGHTLY_ENABLED=true`. Scheduled
starts at :13 and :43, the 04:07 UTC pruning schedule and successful push
CI on `main` trigger planning. The planner searches up to 30 first-parent
commits by default. It skips a repeat of the newest nightly and normally
skips builds within 50 minutes of publication. An admin dispatch
(`gh workflow run nightly.yml`) can bypass the wait. `release-build.yml` tags
it `vX.Y.Z-nightly.N` with the next build number. `X.Y.Z` is the last stable
with its minor bumped, or the core of a higher beta (after `v0.8.7`,
`v0.9.0-nightly.1`). The `release` job in the `nightly` environment signs it
with the nightly signing key and moves `nightly.json`. `promote-edge.yml`
then moves `cloudfield-edge:nightly`. A run that finds a nightly tag its failed
predecessor left without a release checks its commit again. Automatic
retries normally wait an hour from the later of tag creation and the
latest failed run's start. An admin dispatch can bypass this wait too.

The original scheduling estimate allowed about ten minutes for publication
and roughly one build per hour with new green commits. Actual start times
depend on workflow delivery and queueing. A
`workflow_run` start uses the default branch workflow. Its `policy`
job admits a `workflow_run` trigger only for a passed `push` run of `CI` on this repository's
`main`: never a pull request, a fork or the merge queue.

A planner that sees an unfinished `promote.yml` run skips building, even for
a manual dispatch (`reason=a Promote run holds the channels group until it ends:
<run URL>`). Promote holds the `channels` group through its approvals,
and a nightly queued behind it would hold the `nightly` group, stopping
every later nightly until the Promote is decided. Once it has ended, runs
plan as usual.

Before the release build, the `signing-key` job builds the planner and
checks the nightly key against `nightlyKeys`. An untrusted key stops
the run before release assets are built or tagged.

With `NIGHTLY_PRUNE_ENABLED` also `true`, the 04:07 UTC job prunes the release
and eligible image versions of each nightly at least 3 days old, keeping its git tag
(`keep_hours` in `scripts/nightly-prune.sh`). It protects the pointer target, builds at or above it, every
nightly above `stable.json`'s build, every nightly a published beta or
stable was promoted from (the same build and commit in its signed
manifest), and a nightly whose image a channel tag (`nightly`, `beta`,
`stable` or `latest`) still carries. A
beta or stable whose manifest cannot be read and verified keeps every
nightly published before it. It prunes nothing while `nightly.json` or
`stable.json` cannot be read and verified. This lists what it would
delete, and deletes nothing (`gh` needs the `read:packages` scope):

```sh
go build -o /tmp/nightly-plan ./scripts/nightly-plan
GITHUB_REPOSITORY=cloudfield-ai/cloudfield NIGHTLY_PLAN=/tmp/nightly-plan sh scripts/nightly-prune.sh --dry-run
```

Switch builds on and off with the repository variables:

```sh
gh variable set NIGHTLY_ENABLED --body true --repo cloudfield-ai/cloudfield          # builds
gh variable set NIGHTLY_PRUNE_ENABLED --body true --repo cloudfield-ai/cloudfield    # pruning too, after a dry run looks right
gh variable delete NIGHTLY_PRUNE_ENABLED --repo cloudfield-ai/cloudfield             # stops pruning only
gh variable delete NIGHTLY_ENABLED --repo cloudfield-ai/cloudfield                   # stops everything, pruning included
```

Changing a variable does not cancel an active run. Only the exact value `true` turns either
variable on. An organization variable of the same name may reach this
repository. Check scope with `gh variable list --org cloudfield-ai` before
assuming deletion disabled the jobs.

Nightly's build and Promote share the `channels` concurrency group, and
the workflows assume one pending run per group. A nightly queued behind a
running Promote can displace a pending Promote, and the other way
round. A Promote cancelled while pending tags and publishes nothing; dispatch it again.

### Pointers

A workflow that moves a channel pointer (`<channel>.json` on the
`channels` prerelease) keeps the pair it signed as the `pointer-<channel>`
artifact for 90 days. If an upload leaves half a pair, restore that
artifact with the `gh run download ... && gh release upload channels
--clobber ...` command the failed run prints. Once the artifact has expired
there is no workflow path to re-sign a pointer: `first-pointer` takes only the
migration's `v0.8.7-beta.N` and refuses once a pointer exists, and
`nightly.yml` has no such input. Re-signing needs a code change. Never sign one
below what installs have seen: they refuse a lower pointer.

### Hotfixes

A hotfix fixes one line of stable releases without the rest of `main`.
The line's base is its stable release with hotfix 0, usually `vX.Y.0`; for
0.8 the migration specifies `v0.8.7` as build 1. Merge the fix to `main`
first. Cut `release/X.Y` from the base commit if it does not exist
(`git push origin 'v0.9.0^{commit}:refs/heads/release/0.9'`), and
cherry-pick the fix into it in a pull request. Each push to `release/X.Y`
runs the full `CI` suite. When it is green, tag the branch head `vX.Y.Z`,
one above the line's newest release, and check it from a `main` checkout
before pushing:

```sh
git tag -a v0.9.1 -m v0.9.1 origin/release/0.9
sh scripts/release-ci-check.sh --branch release/0.9 cloudfield-ai/cloudfield "$(git rev-parse 'v0.9.1^{commit}')" &&
git push origin v0.9.1
```

`release.yml` then runs `scripts/release-hotfix.sh` from `main`. It reads
the signed manifest of the published `vX.Y.(Z-1)`, which must be a stable
release with a build; its hotfix count leads back to the base, whose
manifest must be stable on the same build with hotfix 0. `stable.json` and
`beta.json` must verify too. It refuses the tag unless its commit is the
head of `release/X.Y`, contains `vX.Y.(Z-1)` and differs from it, and the
branch's only merge base with `main` is the base commit, so the branch
does not descend from a later `main` commit. The release is stable, with the base's
build and the next hotfix count. A line whose base is from before channels
has no build and cannot take a hotfix. After publishing, the signer moves
`beta.json` and then `stable.json`, each only when the hotfix is above it;
in that order beta never falls below stable, even if the second move
fails. A hotfix on a line older than `stable.json` moves neither, and only
installs that ask for that tag get it. Once a nightly carries the fix,
promote it to beta too, because beta can sit at a build above the hotfix
that lacks the fix. A hotfix never moves `cloudfield-edge:beta`: that tag
follows at the next Promote to beta. A hotfix waits for the `channels`
concurrency group that every pointer writer shares. GitHub keeps one
pending run per group, so a pending hotfix can be cancelled when another
writer queues; re-run it with `gh run rerun <run-id>`.

A push to the branch runs the branch's `ci.yml`, and the tag runs its
`release.yml` and `release-build.yml`. A line whose base commit predates
hotfix support needs those workflow files from `main` cherry-picked onto
its branch first. Because the tag runs the branch's own workflow files with
the signing key, no check in `main`'s scripts can guard them: the tag's
`release.yml` decides what runs. Until the protections below exist, reading
the branch is essential, so before tagging read
`git log -p v0.9.0..origin/release/0.9 -- .github scripts`.

Before the first hotfix, a repository admin sets up three protections:

1. Protect `release/*` branches. This example grants organization admins
   a bypass for all its rules. Confirm the Actions integration ID first.

   ```sh
   gh api -X POST repos/cloudfield-ai/cloudfield/rulesets --input - <<'JSON'
   {"name": "Release branches", "target": "branch", "enforcement": "active",
    "conditions": {"ref_name": {"include": ["refs/heads/release/*"], "exclude": []}},
    "bypass_actors": [{"actor_id": null, "actor_type": "OrganizationAdmin", "bypass_mode": "always"}],
    "rules": [{"type": "creation"}, {"type": "deletion"}, {"type": "non_fast_forward"},
      {"type": "pull_request", "parameters": {"required_approving_review_count": 1,
        "dismiss_stale_reviews_on_push": true, "require_last_push_approval": true,
        "require_code_owner_review": false, "required_review_thread_resolution": false}},
      {"type": "required_status_checks", "parameters": {"do_not_enforce_on_create": true,
        "strict_required_status_checks_policy": false,
        "required_status_checks": [{"context": "CI gate", "integration_id": 15368}]}}]}
   JSON
   ```

2. Protect `v*` tags. The example grants organization admins and the
   Actions integration bypass rights for creation, updates and deletion.
   Check the integration ID and repository admin access before applying it.

   ```sh
   gh api -X POST repos/cloudfield-ai/cloudfield/rulesets --input - <<'JSON'
   {"name": "Release tags", "target": "tag", "enforcement": "active",
    "conditions": {"ref_name": {"include": ["refs/tags/v*"], "exclude": []}},
    "bypass_actors": [{"actor_id": null, "actor_type": "OrganizationAdmin", "bypass_mode": "always"},
      {"actor_id": 15368, "actor_type": "Integration", "bypass_mode": "always"}],
    "rules": [{"type": "creation"}, {"type": "update"}, {"type": "deletion"}]}
   JSON
   ```

3. Required reviewers on the `release` environment: **Settings →
   Environments → release → Required reviewers**, add the maintainers who
   release, and under **Deployment branches and tags** allow only tags
   `v*` and the branch `main`.

### Set up releases

For a new release setup, check existing state before each step. Skip
completed setup and migration steps. Creating `channels` publishes a
prerelease and can create its tag.

1. **No stray variables.** `gh variable list --org cloudfield-ai` and `gh variable
   list --repo cloudfield-ai/cloudfield` must show no `NIGHTLY_ENABLED` or
   `NIGHTLY_PRUNE_ENABLED`. Check inherited variables before enabling
   workflows to avoid running jobs against unprotected environments.
2. **The `release` environment.** **Settings → Environments → release**:
   under **Deployment branches and tags** allow only the tag rule `v*` and
   the branch `main` (Promote runs on `main`), and add the maintainers who
   release as **Required reviewers**. Put the signing secret named in
   [release.yml](.github/workflows/release.yml) in this environment
   and remove any repository copy after verifying the environment setup. Inspect
   `gh api repos/cloudfield-ai/cloudfield/environments/release`. A null
   `deployment_branch_policy` allows any branch or tag to use the key.
   Verify the restrictions before granting access. The Android job needs
   four repository secrets, `ANDROID_KEYSTORE_B64` (the Base64-encoded keystore),
   `ANDROID_KEYSTORE_PASSWORD`, `ANDROID_KEY_ALIAS` and `ANDROID_KEY_PASSWORD`.
   Protect the signing key needed for compatible direct APK updates.
3. **The `edge-promotion` environment**, limited to the branch `main`, with
   no required reviewers, so nightly edge promotion runs unattended.
   Configure it before the first run.
4. **The `channels` prerelease** holds the pointers. Latest skips it and
   channel clients read its pointers. Its tag starts no release.

   ```sh
   gh release create channels --prerelease --title channels --notes 'Signed channel pointers.' --target main
   ```

5. **Rulesets for hotfixes**, before the first one: `release/*` branches and
   `v*` tags, with the commands under [Hotfixes](#hotfixes). If a `v*` tag
   ruleset exists, GitHub Actions must be allowed to create tags, or the
   signer's tag step is refused and nothing is published. The tag ruleset
   must also let a repository admin push a tag, because `release.yml` checks
   for a repository admin. The example grants organization admins a
   bypass. Verify the release maintainer's role in **Settings → Rules**
   and grant the required bypass separately if necessary.
6. **The nightly key pair.** `internal/selfupdate/keys.go` already
   contains a public key in `nightlyKeys`. Generate replacement Ed25519 keys
   offline ([Release signing](docs/security.md#release-signing)). Merge
   a new public key in a reviewed pull request and distribute trust to
   clients before switching keys. The nightly `signing-key` job checks
   the key against the planner built from `main`.
7. **Historical migration procedure.** Only before the initial pointers,
   ship the channel-aware updater as `v0.8.7-beta.N` and use `first-pointer`
   ([Promote](#promote)) for `v0.8.7`, build 1, and the initial
   `stable.json` and `beta.json`. Build-zero servers need a manual update.
   A super admin can run `cfd server update`. Automatic installation on
   numbered releases also depends on channel, capability and update
   settings. `CLOUDFIELD_NO_UPDATE_CHECK=1` disables background checks.
8. **The nightly environment and pruning**, before you switch nightlies on:
   - **Settings → Environments → New environment**, named `nightly`:
     deployment branches limited to `main`, no required reviewers, and the
     signing secret named in [nightly.yml](.github/workflows/nightly.yml).
     Check that this secret matches a key in `nightlyKeys`.
     Keep the release signing key out of this
     environment. Never store either signing key at repository level.
   - For pruning, grant this repository **Admin** under **Package settings →
     Manage Actions access** for `cloudfield-browser`, `cloudfield-edge`,
     and `cloudfield-standard`. The prune fails if it cannot list versions
     of any of the three packages. A package deletion failure leaves the
     release for a retry.
   - If the anonymous pull fails,
     check visibility on `cloudfield-browser` and `cloudfield-standard`.
     Make the intended public packages readable before rerunning the job.
     Images may already exist even though the GitHub release is blocked.
9. **Switch nightlies on** when `stable.json` and `beta.json` exist, with
   `gh variable set NIGHTLY_ENABLED` ([Nightlies](#nightlies)). Run the prune dry run, then set
   `NIGHTLY_PRUNE_ENABLED`. Turn them off with `gh variable delete`.
10. **Point the project's own server at nightly:** `sudo cfd-server update
   --channel nightly --yes` on it.

<details>
<summary>Edge releases and the signing key</summary>

`packaging/edge/upgrade.json` records what an edge upgrade needs:
`min_upgrade_from`, the `manual_steps` an operator must take, and the edge
store schema, compatibility floor, protocol and file hashes. Update it
for changes to the schema, protocol, `CLOUDFIELD_EDGE_*` settings, image
or unit. `go test ./internal/edge/cmd/release-edge` checks metadata
and hashes of the recorded files. Review settings and manual steps by
hand. Never remove a step. For new boundaries use the first beta or
stable release carrying the change. The record retains its historical
`v0.5.2-alpha.4` minimum. The check rejects nightly boundaries.

A release that becomes Latest moves `ghcr.io/cloudfield-ai/cloudfield-edge:latest`.
Promote moves `:beta` whenever it moves `beta.json`, on a stable
promotion too, and `nightly.yml` moves `:nightly`. Configure production
edges to follow `:stable`. Only an admin can move it. After 24 hours,
set `tag` to the published tag and `digest` to the
[image index digest](docs/edge.md#promoting-an-edge-release-to-stable)
(`sha256:` and 64 hex digits). Run

```sh
gh workflow run promote-edge.yml --ref main -f tag="${tag:?set tag}" -f digest="${digest:?set digest}"
```

For an earlier promotion, set `reason` and add `-f soak_override_reason="$reason"`.
Review [the workflow checks](.github/workflows/promote-edge.yml) first.

Limit `edge-promotion` to `main` ([Set up releases](#set-up-releases)).
Keep the Android signing key available for direct APK updates.

</details>
