# Contributing to Cloudfield

How to build Cloudfield from source, run your build beside an installed release,
test it, put it on a test server, and get it merged. Cloudfield has a Linux
server (`cloudfield-server`) that runs coding agents in containers, a client CLI
(`cloudfield`) for Linux, macOS and Windows, and a web dashboard built into both
binaries. Terms such as session, workspace and environment are explained in the
[glossary](docs/README.md#concepts).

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
  F -->|green| G[Merge queue]
  G --> H[main]
  H -->|maintainer pushes a tag| I[Release]
```

## Toolchain

| Tool | Version | Used for |
| --- | --- | --- |
| Go | 1.26 (`go.mod` pins toolchain go1.26.11) | Server, CLI, edge |
| GNU make | any recent | Builds and checks |
| Bun | 1.3+ (`web/.bun-version`) | Dashboard dependencies and tests |
| Node.js | 22+ (22.12+ for the desktop shell, 22.13+ for `make test-native-hooks`; 22.22.2+, 24.15+ or 26+ for the dashboard component tests) | Dashboard build and dev server, desktop shell |
| git | recent | Builds, integration tests |
| Docker | recent | Integration and end-to-end suites, the server's runtime, the Android build |
| ShellCheck | any | `make lint-workflows` |
| OpenSSL 3 | 3.x | `make test-scripts`; on macOS, `brew install openssl@3` and put its `bin` first on `PATH` |

The binaries are pure Go (`CGO_ENABLED=0`) and need no Node.js or Bun at run
time.

## Build from source

```sh
git clone https://github.com/cloudfield-ai/cloudfield
cd cloudfield
make build
```

`make build` builds the dashboard into `web/dist` (Bun installs the
dependencies, Node runs the Next build), then the Go binaries for the
machine you are on:

| File | What it is |
| --- | --- |
| `dist/cloudfield` | The client CLI, which serves the dashboard with `cfd gui` |
| `dist/cloudfield-server` | The server, Linux only. It serves the dashboard on its tailnet web port |
| `dist/cloudfield-edge` | The edge relay ([docs/edge.md](docs/edge.md)), Linux only |

`web/embed.go` embeds `web/dist` when Go compiles, so rebuild the binaries
after a dashboard change. A binary compiled without `make dashboard` answers
every page with `dashboard not built: this server binary embeds no web/dist`.

Every build is stamped with `git describe --tags --always --dirty`:

```console
$ ./dist/cloudfield version
cloudfield v0.7.1-beta.1-12-gabc1234-dirty (abc1234)
```

That is 12 commits past the release `v0.7.1-beta.1`, at commit `abc1234`,
with uncommitted changes. Cloudfield ranks it above that release and below the
next one. A checkout without tags stamps a bare commit hash (run
`git fetch --tags`), and a plain `go build` reports `dev`. Neither compares
with a release, so update checks and version gates never count them as
behind.

`make release-binaries` builds the ten release binaries into `dist/`: server
and edge for Linux, the CLI for Linux, macOS and Windows, each on amd64 and
arm64. `SERVER_PLATFORMS`, `EDGE_PLATFORMS` and `CLI_PLATFORMS` pick the
targets, for example `make release-binaries SERVER_PLATFORMS=linux/arm64
EDGE_PLATFORMS= CLI_PLATFORMS=` for one server binary.

## Run a development build

`./dist/cloudfield` does not replace the `cfd` on your `PATH`. Call it by its
path; `cfd` keeps meaning the installed release.

The two share everything a client stores: the link config
(`~/.config/cloudfield/config.json` on Linux,
`~/Library/Application Support/cloudfield/config.json` on macOS,
`%AppData%\cloudfield\config.json` on Windows), the edge device key beside it
and `~/.ssh/known_hosts`. So `./dist/cloudfield link` changes what the installed
CLI and a running desktop app connect to. Ports do not clash: every
`cfd gui`, the desktop app's included, binds a free port on 127.0.0.1
unless you pass `--port`, and a taken `--port` fails with
`cloudfield: localgw: listen: listen tcp 127.0.0.1:8080: bind: address already in use`.

To give the dev CLI its own device key and links on Linux or macOS, point
`HOME` and `CLOUDFIELD_CONFIG_DIR` at an empty directory for every dev CLI
command, sign in to the edge, and link the server by its id
([docs/teams.md](docs/teams.md#join-the-server)):

```sh
devhome=$(mktemp -d)
HOME=$devhome CLOUDFIELD_CONFIG_DIR=$devhome ./dist/cloudfield login
HOME=$devhome CLOUDFIELD_CONFIG_DIR=$devhome ./dist/cloudfield servers
HOME=$devhome CLOUDFIELD_CONFIG_DIR=$devhome ./dist/cloudfield link --from-edge <server id>
HOME=$devhome CLOUDFIELD_CONFIG_DIR=$devhome ./dist/cloudfield gui
```

A new device key is not a new person: the same GitHub account reaches the
same member from every device. For a second person, sign in with a different
invited GitHub account.

> [!WARNING]
> `cfd gui` checks for a newer release when it starts, and the dashboard
> offers it ([update prompts](engineering/dashboard-frontend.md#update-prompts)).
> Accepting it, or running `./dist/cloudfield update`, replaces `dist/cloudfield`
> (and `dist/cloudfield-server` on Linux) with the release and rebuilds an
> installed desktop app against it. `CLOUDFIELD_NO_UPDATE_CHECK=1` turns the
> checks off.

### The desktop app

`./dist/cloudfield gui build` replaces your installed desktop app, builds it from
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

Open `http://127.0.0.1:3000/?token=<token>` with the token from terminal 1;
it works until that `cfd gui` exits. Edits in `web/src` reload in the
browser. Gateway or server changes need `make build` and a restart.

The server needs Linux, Docker and systemd; see
[Deploy a development build to a test server](#deploy-a-development-build-to-a-test-server).

## Test your change

Pull request CI runs these. Before you open a pull request, run the ones
that cover what you changed, narrowed to your own tests (`go test -run`)
where you can:

| Command | Catches |
| --- | --- |
| `make fmt-check` | Go files gofmt would change |
| `make vet` | `go vet` findings |
| `make lint` | golangci-lint findings, then `make vet-client`: `go vet` of the client and its tests for Windows and macOS; both under `go.mod`'s toolchain (no install needed) |
| `make lint-workflows` | Workflow mistakes (actionlint, with ShellCheck on embedded scripts) |
| `make test` | Go unit tests, with the race detector |
| `make test-scripts` | Installer, deploy, release and CI script tests, with every outside command stubbed |
| `make public-audit` | Private data, obsolete product names and missing guide links |
| `cd web && bun run typecheck && bun run test` | Dashboard type errors and component tests (`bun install --frozen-lockfile` first) |

`make fmt-check` uses the `gofmt` on your `PATH`, and a Go newer than the
pinned toolchain can flag files CI accepts. Check with the pinned one:
`"$(GOTOOLCHAIN=go1.26.11 go env GOROOT)/bin/gofmt" -l .`

The merge queue runs the integration and dashboard end-to-end suites, so
you need not run them before you open a pull request. Run one locally to
reproduce or debug a failure: `make test-integration` (real Docker and git)
for server work that touches containers, git or storage, and
`make test-e2e` for dashboard flows. No job before `main` runs the
Assistant eval, the Session prompt eval, `make android` or the edge image,
so run the one your change touches.
[engineering/testing.md](engineering/testing.md#which-suite-to-run) maps each kind of
change (Go, dashboard, scripts, desktop, Android, edge) to its suite.

CI on a pull request runs only the fast jobs, and one that changes only
`docs/` or root-level `*.md` files runs the public audit and nothing else.
The merge queue runs those and the integration and dashboard end-to-end
suites on every change before it reaches `main` (`gh workflow run
ci-ready.yml --ref <branch>` runs the latter on a branch before then),
and the push to `main` runs the rest (arm64, the edge image, Windows, the release build)
([How CI runs the suites](engineering/testing.md#how-ci-runs-the-suites)). Inside a
Cloudfield session, unset its `CLOUDFIELD_*` variables before testing, or some
tests fail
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
   connection and at most one `sudo` password prompt.
3. It installs and enables `packaging/systemd/cloudfield-server.service` only if
   the target has no `cloudfield-server` unit, and installs
   `packaging/systemd/cloudfield.slice` every time.
4. It restarts the service and checks the new version is running, or fails
   with `deploy: cloudfield-server is not running after restart; check
   journalctl -u cloudfield-server`.

It leaves alone the `cloudfield` CLI on the target, `/etc/cloudfield/`, the data
directory (`/var/lib/cloudfield` by default) and Docker images. Environments
without a saved image start from the standard image of the release the build
descends from (`ghcr.io/cloudfield-ai/cloudfield-standard:v0.7.1-beta.1` for
`v0.7.1-beta.1-12-gabc1234`), or `:latest` without a release tag. A session's
Browser tab needs `cloudfield/browser:test`, which the server never pulls, and
fails with `runtime: image cloudfield/browser:test is built locally and is
missing from the daemon` until you run `make browser-image` on the target or
`sudo cfd-server config set browser-image ghcr.io/cloudfield-ai/cloudfield-browser:<tag>`
and restart. The server links `cfd-server` beside its binary when systemd
starts it; where `cfd-server` is not found, type `cloudfield-server`, the same
command.

### On a server that runs a release

> [!WARNING]
> Deploy development builds to a separate test server. A server your team
> uses may not be able to go back to a release afterwards.

The database moves forward when the dev build starts, with no backup.
Migrations (`internal/store/migrate.go`) never run backwards, so if your
branch adds one, the release then refuses to start:

```text
store: database schema version N is newer than this binary supports (M)
```

Migrations are tracked by number only. If yours later ships in a different
form, a release will not apply it again.

The server accepts clients at or past the release it descends from. An older
client is refused with:

```text
rpc error -32005: this client is <client> and the server runs <server>; update this client first: run `cloudfield update` (desktop or Android: Update in the app; an Android app without it: install the latest cloudfield-android.apk), then retry
```

A server stamped `dev` or a bare hash refuses no client. The rule works the
other way too: a release server refuses a dev CLI built from an older
release.

Once a newer release exists, `sudo cfd-server update` and the dashboard's
server update prompt offer it, and installing it replaces your dev build and
the `cloudfield` beside it. Nothing installs on its own: the server only checks,
about every six hours. Add `CLOUDFIELD_NO_UPDATE_CHECK=1` to
`/etc/cloudfield/cloudfield-server.env` to stop the check.

If the server has data you want to keep, copy its data directory while it is
stopped, then deploy:

```sh
sudo cfd-server config show              # the data-dir row
sudo systemctl stop cloudfield-server
backup=/var/lib/cloudfield.bak-$(date +%Y%m%d-%H%M%S)
sudo cp -a /var/lib/cloudfield "$backup"
echo "$backup"
```

Note the printed path. You need it to restore this copy.

### Test the latest main

A nightly release is a `main` commit with green push CI, normally the newest
one when its run started ([Nightlies](#nightlies)), published and signed
like any release. A server on the `nightly` channel installs it, and the
CLI and desktop app follow their default linked server
([docs/install.md](docs/install.md#release-channel)):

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

CI also keeps the binaries of each push to `main` for seven days, as
`binaries-go` (Linux and macOS) and `binaries-go-windows`; the push run of
the commit `main` points at has them once its `release-build` job ends,
about ten minutes after the merge. They are unsigned, come with no
checksums, and nothing installs them for you:

```sh
gh run list --workflow ci.yml --event push --branch main --commit "$(git rev-parse origin/main)" --limit 1
gh run download <run-id> --name binaries-go --dir cloudfield-main
```

## Go back to a release

On the server, if your branch added no migration:

```sh
sudo cfd-server update --version <tag>
```

`<tag>` is the release your build descends from or a newer one. The update
checks the release's signature, keeps the old binary as
`/usr/local/bin/cloudfield-server.prev`, rolls back a start that fails, and
refuses a database the release cannot open:

```text
refusing to downgrade: this database is at schema N and <tag> only knows schema M; it could not open it
```

An older release needs `cfd server update --version <tag>
--allow-downgrade` from an admin's client, with the same database check.

If your branch added a migration, restore your copy, then install the
release. Without a copy, no release can open that database. Replace
`<backup-dir>` with the path the backup printed.

```sh
sudo systemctl stop cloudfield-server
sudo rm -rf /var/lib/cloudfield && sudo cp -a <backup-dir> /var/lib/cloudfield
curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh \
  | sh -s -- --server --role none --version <tag>
sudo systemctl start cloudfield-server
```

On a client the installed CLI was never replaced. If you ran
`./dist/cloudfield gui build`, run `cfd gui build` to tie the desktop app to
the release again. `make clean` deletes `dist/`.

## Desktop shell

`desktop/` is an Electron window around `cfd gui`. It bundles no CLI: it
starts the one named by `CLOUDFIELD_BIN`, else the one recorded by the
`cfd gui build` that installed it, else `cloudfield` on `PATH`. Users install
it with `cfd gui build`, which unpacks the sources embedded by
`desktop/embed.go` ([docs/install.md](docs/install.md#desktop-app)), so a new
file the shell needs at run time goes in both `desktop/embed.go` and the
`files` list in `desktop/electron-builder.yml`. `make test-scripts` runs its
tests (`cd desktop && node --test`). To build an installer for this machine:

```sh
cd desktop && npm ci && npm run dist   # into desktop/dist/
```

<details>
<summary>Installers for other platforms</summary>

| Artifact | On Linux | On macOS | On Windows |
| --- | --- | --- | --- |
| Linux `.AppImage`, `.deb` | `npm run dist -- --linux` | Docker image | Docker image |
| Windows `.exe` (NSIS) | Docker image | native tooling | `npm run dist -- --win` |
| macOS `.zip` | `npm run dist -- --mac zip` | `npm run dist -- --mac` | Docker image |
| macOS `.dmg` | macOS only | `npm run dist -- --mac` | macOS only |

The Docker image is electron-builder's Wine image. Run it as your own user
with a writable cache, or it leaves root-owned files in `dist/`:

```sh
mkdir -p ~/.cache/cloudfield-desktop-build
docker run --rm --user "$(id -u):$(id -g)" -e HOME=/home/builder \
  -v "$PWD:/project" \
  -v "$HOME/.cache/cloudfield-desktop-build:/home/builder" \
  electronuserland/builder:wine \
  npx electron-builder --win --publish never
```

Cross-built Windows and macOS artifacts are unsigned: SmartScreen and
Gatekeeper warn, and auto-update refuses them. Treat them as test builds.

</details>

The desktop app's icons are the Cloudfield logo set's files from
`public/cloudfield/png/` of `cloudfield-ai/cloudfield-web`, in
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
copied unchanged from `public/cloudfield/` of `cloudfield-ai/cloudfield-web`:
`web/public/cloudfield-mark.svg`, `cloudfield-mark-for-light-backgrounds.svg`,
`cloudfield-logo-small.svg` and `cloudfield-favicon.svg` from the folder
itself, and
`web/public/icons/` from its `png/` folder (`icon-192.png`, `icon-512.png`,
`maskable-*.png` as `icon-maskable-*.png`, `apple-icon-180.png` as
`apple-touch-icon.png`, and `favicon-16.png`, `favicon-32.png`,
`favicon-48.png`). After the set changes, copy them again under these names.
The Edge's pages embed their own copies of `cloudfield-logo-small.svg`,
`cloudfield-favicon.svg`, `icons/favicon-32.png` and
`icons/apple-touch-icon.png` in `internal/edge/service/templates/images/`;
copy those again too. `TestAssetCopiesMatchTheirSources` fails until they
match. The connector consent page embeds `internal/connector/cloudfield-logo-small.svg`;
copy `web/public/cloudfield-logo-small.svg` there for `TestConsentLogoIsTheDashboardsFile`.

The Android app's launcher and notification icons are VectorDrawables in
`android/app/src/main/res/drawable/`, generated from the Cloudfield logo set in
the website repository (`public/cloudfield/` of `cloudfield-ai/cloudfield-web`). After
the set changes, run `python3 scripts/android-icons.py <checkout>/public/cloudfield`
and commit what it writes. The launcher's background colour is
`ic_launcher_background` in `android/app/src/main/res/values/colors.xml`.

## Android shell

`android/` is a Kotlin WebView app that loads a server's dashboard or, in
Cloudfield Edge mode, the local gateway of the `cloudfield` CLI it carries
([docs/install.md](docs/install.md#android-app)). It builds in containers
pinned by digest, so it needs Docker and no Android SDK:

```sh
make android         # JUnit tests, then dist/cloudfield-android-unsigned.apk
                     # and dist/cloudfield-android-unsigned.aab
make android-debug   # dist/cloudfield-android-debug.apk, without the tests
adb install -r dist/cloudfield-android-debug.apk
```

The release APK, app bundle and debug APK use `ai.cloudfield.android`.

`make android` first builds the dashboard and the CLI into
`android/app/src/main/jniLibs/<abi>/libcloudfield.so`. A debug or unsigned APK
and a release never install over each other. Android Studio opens
`android/` directly. A change to what the app stores or sends also changes
the Play listing in `android/listing/` and [docs/privacy.md](docs/privacy.md).

<details>
<summary>Signing, version codes and pinned dependencies</summary>

With signing variables set, `make android` writes `dist/cloudfield-android.apk`
and `dist/cloudfield-android.aab`. It checks the APK's package ID and verifies
both artifacts against the keystore's certificate. Keep the keystore outside
the checkout.

```sh
keytool -genkeypair -keyalg RSA -keysize 2048 -validity 10950 \
  -keystore /path/outside/the/checkout/throwaway.jks -alias throwaway
ANDROID_KEYSTORE_FILE=/path/outside/the/checkout/throwaway.jks \
ANDROID_KEYSTORE_PASSWORD=... ANDROID_KEY_ALIAS=throwaway ANDROID_KEY_PASSWORD=... \
  make android
```

`keytool` defaults to 90 days, and Google Play refuses an upload key that
expires before 22 October 2033. A PKCS12 keystore has one password, so
`ANDROID_KEY_PASSWORD` equals `ANDROID_KEYSTORE_PASSWORD`. A signed build
needs a release tag: `scripts/android-version-code.sh` derives the
versionCode from it, or, when `RELEASE_BUILD` or `RELEASE_HOTFIX` is set
on the make command line, from those as
`100000000 + RELEASE_BUILD * 100 + RELEASE_HOTFIX`, so every release
outranks the one before. An untagged or dirty tree builds versionCode 1.

`ANDROID_IMAGE` in the `Makefile` (a Cirrus Labs image, published unsigned)
moves together with `compileSdk` and `buildToolsVersion` in
`android/app/build.gradle.kts`.

`android/gradle/verification-metadata.xml` pins a sha256 for every
dependency. After changing `android/gradle/libs.versions.toml`, regenerate it
from a cold cache, then run `make android` and `make android-debug` with
`ANDROID_GRADLE_HOME` set to an empty directory:

```sh
rm -rf android/build android/app/build android/.gradle
GRADLE=$(mktemp -d) && docker run --rm -u "$(id -u):$(id -g)" \
  -v "$PWD/android":/src -w /src -v "$GRADLE":/gradle \
  -e HOME=/gradle -e GRADLE_USER_HOME=/gradle \
  ghcr.io/cirruslabs/android-sdk@sha256:f9b3ea9ed2b5fc9522adae82c7b4622ab7aa54207ef532c8e615a347dca08f31 \
  ./gradlew --write-verification-metadata sha256 \
    test assembleRelease bundleRelease assembleDebug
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
from the index with a relative link such as `[Install](install.md)`.
Cloudfield embeds the Markdown files at the top of `docs/`. Run
`make public-audit` to check for unlisted guides.
Put new engineering notes, designs and contributor guides in
[engineering/](engineering/README.md), outside the product. Update
existing references at the paths in that index. Both directories are
public.

An agent working inside a Cloudfield session ends
every pull request description with `Opened from Cloudfield session <session id>`, using
the `run_id` that `cloudfield-internal status` reports, so the server records the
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

Cloudfield ships on three release channels, `nightly`, `beta` and `stable`
([install.md](docs/install.md#release-channel) describes them for
operators). `nightly.yml` builds a nightly from the newest `main` commit with
green CI. An admin promotes a nightly to beta and a beta to stable with
`promote.yml`; a promotion rebuilds the same commit under the new tag and
keeps its build number. A fix to a released line goes out as a hotfix tag on
a `release/X.Y` branch. Each channel's newest release is named by a signed
pointer, and releases order by their signed build number, not their tag
([security.md](docs/security.md#release-channels)). The admin steps that
must exist first are listed in order under
[Set up releases](#set-up-releases).

### Tag a release

Pushing a tag from `main` is the path for the migration's `v0.8.7-beta.N`
only. After the migration, releases come from nightly and Promote, because a
`main` tag publishes a build-0 release that no channel-aware install takes
and Promote refuses as a source. `vX.Y.Z` with Z of 1 or more is the hotfix
path ([Hotfixes](#hotfixes)).

Maintainers release by pushing a tag: `vMAJOR.MINOR.0`, or a version with
`-alpha.N`, `-beta.N` or `-rc.N`, on a `main` commit, or a hotfix
`vMAJOR.MINOR.PATCH` (patch 1 or more) on a `release/MAJOR.MINOR` commit
([Hotfixes](#hotfixes)). A `-nightly.N` tag is refused. A `main` tag's
exact commit needs a successful `CI` run from a push to `main`; a pull
request run, a merge queue run or another commit's session does not count on
its own. That push session runs the full suite, except that it runs only `audit` and the jobs the merge queue leaves to it, linking
the queue session, when the newest merge queue session of the same commit
succeeded ([How CI runs the suites](engineering/testing.md#how-ci-runs-the-suites)).
If you re-run that queue session after the push, re-run the whole push
session too (`gh run rerun <run-id>`, not `--failed`): the check reads
only the push session. From a `main` checkout with `gh` and
`jq`:

```sh
git tag -a v0.8.7-beta.1 -m v0.8.7-beta.1 <commit>
sh scripts/release-ci-check.sh cloudfield-ai/cloudfield "$(git rev-parse 'v0.8.7-beta.1^{commit}')" &&
git push origin v0.8.7-beta.1
```

Push tags one at a time: GitHub starts no workflow when more than three are
pushed at once. Do not create the GitHub release yourself.
`.github/workflows/release.yml` runs only when the tag's pusher is a
repository admin and the release signing secret is set, and calls
`.github/workflows/release-build.yml`. That builds every binary, the Windows
desktop zips, the signed Android app, the guest kernel for session VMs and
the browser, edge and standard images from the tag's commit, and runs the
edge upgrade qualification and a Defender scan. Its `release` job alone
holds the signing key: it checks out the `main` commit that
`release-policy` read, checks that the Go binaries record the tag's commit,
signs the assets with that checkout's `release-manifest` and uploads them
to a draft with its `scripts/publish-release.sh`. After
checking them against the signed manifest it publishes a normal release,
not a GitHub prerelease, because the installers and update checks read
`/releases/latest`, which skips prereleases. Only a release whose signed
manifest names the `nightly` or `beta` channel is published as a
prerelease. Latest goes to the published stable release with the highest
signed build and hotfix, above every release from before channels, which
carry no build; among those, the highest version wins.

Besides the binaries, the guest kernel (`cloudfield-vmlinux-x86_64`) and its
`cloudfield-vmlinux-x86_64-source.tar`, the Windows desktop zips, the Android
APK and AAB and `cloudfield-notices.txt`, a release carries `checksums.txt` and a manifest signed with Ed25519
(`cloudfield-release.json` and `.sig`) that both update commands verify, and the
installer too when OpenSSL 3 is present. Images carry Sigstore build
attestations. Windows and macOS binaries are not code-signed.

A failure before publishing leaves at most a draft: fix the cause and run
`gh run rerun <run-id> --failed`. Published assets are never replaced, so a
bad published release needs a new tag.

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
green push CI for that commit, refuses a build not above the channel's
pointer (so a second beta of the same nightly is refused: the edge image
tag would refuse the same build), and calls `release-build.yml`, whose `release` job creates the
annotated tag (`vX.Y.Z-beta.N` or `vX.Y.Z`, with a `build:` line) once
every asset is built. `-f version=X.Y.Z` names another version, at least
the current nightly base. A failed run is re-run with `gh run rerun
<run-id> --failed`; a new dispatch of the same commit reuses a tag it
left without a release.

A published nightly needs no minimum run time before promotion to beta.
Every Promote run still needs approval from a required reviewer of the
`release` environment. Read a run's approval comments with:

```sh
gh api repos/cloudfield-ai/cloudfield/actions/runs/<run-id>/approvals --jq '.[] | .state, .comment'
```

Promote runs only from `main`, and refuses a dispatcher or re-runner who is
not a repository admin. An agent promotes by running that command on an
admin's GitHub login. `from` is a nightly or beta tag, or the full SHA of
one; `to` is `beta` or `stable`.

The migration's first stable is the one run that takes a release from before
channels. It promotes the `v0.8.7-beta.N` that shipped the channel-aware
updater to `v0.8.7`, signs it as build 1, and writes the first
`stable.json` and `beta.json`. It refuses once either pointer exists:

```sh
gh workflow run promote.yml -f from=v0.8.7-beta.<N> -f to=stable -f first-pointer=true
```

Promote then moves `cloudfield-edge:beta` through `promote-edge.yml`
(`:stable` moves by hand, as the Edge releases note below says).

### Nightlies

`.github/workflows/nightly.yml` builds nightlies, and does nothing until an
admin sets the repository variable `NIGHTLY_ENABLED` to `true`. Every 30
minutes (at :13 and :43), and whenever push CI on `main` passes, it takes
the newest `main` commit with green push CI, waits until
50 minutes after the last nightly was published unless an admin ran
`gh workflow run nightly.yml` ("build now"), and has `release-build.yml` tag
it `vX.Y.Z-nightly.N` with the next build number. `X.Y.Z` is the last stable
with its minor bumped, or the core of a higher beta (after `v0.8.7`,
`v0.9.0-nightly.1`). The `release` job in the `nightly` environment signs it
with the nightly signing key and moves `nightly.json`; `promote-edge.yml`
then moves `cloudfield-edge:nightly`. A run that finds a nightly tag its failed
predecessor left without a release builds that tag again, but not
before an hour has passed since the later of the tag and the newest failed
`nightly.yml` run.

A build publishes about 10 minutes after its run starts, and the next
nightly starts with the first run 50 minutes or more after that, so a
nightly starts about once an hour while new green commits arrive, never
much closer than an hour after the last. GitHub delays and drops
scheduled runs under load; the start on a passed push CI does not depend
on the schedule, so a merge still starts a plan, which builds once the
50-minute wait has passed or leaves the commit to the next start. A
`workflow_run` start runs `nightly.yml` as it is on `main`, and its `policy`
job skips every run but a passed `push` run of `CI` on this repository's
`main`: never a pull request, a fork or the merge queue.

A run, "build now" included, builds nothing while a `promote.yml` run has
not ended (`reason=a Promote run holds the channels group until it ends:
<run URL>`): a Promote holds the `channels` group through its approvals,
and a nightly queued behind it would hold the `nightly` group, stopping
every later nightly until the Promote is decided. Once it has ended, runs
plan as usual.

Before it builds, the `signing-key` job refuses a nightly key `main` does not
trust, so a missing public key in `nightlyKeys` fails the run before
anything is built or tagged.

With `NIGHTLY_PRUNE_ENABLED` also `true`, it deletes once a day (04:07 UTC) the release
and images, never the git tag, of each nightly older than 3 days
(`keep_hours` in `scripts/nightly-prune.sh`), except the newest, every
nightly above `stable.json`'s build, every nightly a published beta or
stable was promoted from (the same build and commit in its signed
manifest), and a nightly whose image a channel tag (`nightly`, `beta`,
`stable` or `latest`) still carries, which keeps its release and images. A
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

A run already in progress finishes. Only the exact value `true` turns either
variable on. An organization variable of the same name also reaches this
repository; check with `gh variable list --org cloudfield-ai` that neither exists
there.

Nightly's build and Promote share the `channels` concurrency group, and
GitHub keeps one pending run per group: a nightly build waiting behind a
running Promote cancels a second Promote waiting there, and the other way
round. A cancelled Promote tags and publishes nothing; dispatch it again.

### Pointers

A workflow that moves a channel pointer (`<channel>.json` on the
`channels` prerelease) keeps the pair it signed as the `pointer-<channel>`
artifact for 90 days. If an upload leaves half a pair, restore that
artifact with the `gh run download ... && gh release upload channels
--clobber ...` command the failed run prints. Once the artifact has expired
there is no workflow path to re-sign a pointer: `first-pointer` takes only the
migration's `v0.8.7-beta.N` and refuses once a pointer exists, and
`nightly.yml` has no such input. It needs a code change first. Never sign one
below what installs have seen: they refuse a lower pointer.

### Hotfixes

A hotfix fixes one line of stable releases without the rest of `main`.
The line's base is its stable release with hotfix 0, usually `vX.Y.0`; for
0.8 it is `v0.8.7`, the first stable with a build. Merge the fix to `main`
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
carries nothing newer from `main`. The release is stable, with the base's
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
the branch is the only guard, so before tagging read
`git log -p v0.9.0..origin/release/0.9 -- .github scripts`.

Before the first hotfix, a repository admin sets up three protections:

1. A ruleset for `release/*` like `main`'s, where only admins may create
   branches:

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

2. A ruleset for `v*` tags that lets only admins and GitHub Actions
   (`integration_id` 15368, which Promote and nightly builds tag through)
   create, move or delete them:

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

Releases need these admin steps. Do them in order; nothing below publishes,
tags or prunes until a step says so. Each of 1 to 5 is one-time.

1. **No stray variables.** `gh variable list --org cloudfield-ai` and `gh variable
   list --repo cloudfield-ai/cloudfield` must show no `NIGHTLY_ENABLED` or
   `NIGHTLY_PRUNE_ENABLED`. `nightly.yml` is on `main`, so an organization
   variable set to `true` would start nightly runs as soon as the pointers
   exist, and the first run would create an unprotected `nightly` environment.
2. **The `release` environment.** **Settings → Environments → release**:
   under **Deployment branches and tags** allow only the tag rule `v*` and
   the branch `main` (Promote runs on `main`), and add the maintainers who
   release as **Required reviewers**. Put the release signing secret named
   in `.github/workflows/release.yml` here
   and delete any repository secret of that name. Check what exists with
   `gh api repos/cloudfield-ai/cloudfield/environments/release`: a null
   `deployment_branch_policy` means any branch or tag may use the key. The
   Android job reads `ANDROID_KEYSTORE_B64`, `ANDROID_KEYSTORE_PASSWORD`,
   `ANDROID_KEY_ALIAS` and `ANDROID_KEY_PASSWORD` as repository secrets;
   losing that keystore means no release can update an installed app again.
3. **The `edge-promotion` environment**, limited to the branch `main`, with
   no required reviewers, or every nightly would wait on a person. The first
   run creates it unprotected otherwise.
4. **The `channels` prerelease** that holds the pointers. Latest and the
   installers never pick it, and its tag starts no release:

   ```sh
   gh release create channels --prerelease --title channels --notes 'Signed channel pointers.' --target main
   ```

5. **Rulesets for hotfixes**, before the first one: `release/*` branches and
   `v*` tags, with the commands under [Hotfixes](#hotfixes). If a `v*` tag
   ruleset exists, GitHub Actions must be allowed to create tags, or the
   signer's tag step is refused and nothing is published. The tag ruleset
   must also let a repository admin push a tag, because `release.yml` checks
   for a repository admin: GitHub's `OrganizationAdmin` bypass covers
   organization owners only, so add **Repository admin** to the ruleset's
   bypass list in **Settings → Rules** (the REST docs name no role id for
   it).
6. **The nightly key pair**, before the migration's tag. Generate an ed25519
   key pair offline ([Release signing](docs/security.md#release-signing) says
   the formats), and merge the public key into `nightlyKeys` in
   `internal/selfupdate/keys.go` in a reviewed pull request. Then
   `v0.8.7-beta.N` and `v0.8.7` carry it. After the migration a `main` tag
   publishes build 0, which channel-aware installs are never offered, and an
   install whose `nightlyKeys` is empty refuses `nightly.json`; only a hotfix,
   or a beta and stable promoted from a nightly built after the key merged,
   can deliver it. The repository has no key
   generation command: a maintainer generates the pair offline. The gate
   before the first nightly is `main`'s `keys.go`: the `signing-key` job fails when `main` does
   not trust the nightly key. If the migration already happened without the
   key, use one of those two ways.
7. **The migration**, once. Ship the channel-aware updater as
   `v0.8.7-beta.N` the old way (the tag flow above), which becomes Latest and
   reaches every install. Then promote it with `first-pointer`
   ([Promote](#promote)). It becomes `v0.8.7`, build 1, with the first
   `stable.json` and `beta.json`. A server still on `v0.8.7-beta.N` has no
   signed build, so it shows the update but waits for a super admin's
   `cfd server update`; from `v0.8.7` on it applies updates itself, and
   `CLOUDFIELD_NO_UPDATE_CHECK=1` stops that.
8. **The nightly environment and pruning**, before you switch nightlies on:
   - **Settings → Environments → New environment**, named `nightly`:
     deployment branches limited to `main`, no required reviewers, and the
     nightly signing secret named in `.github/workflows/nightly.yml`.
     Keep the release signing secret out of this environment and keep
     both secrets out of repository-level settings.
   - For pruning, give this repository the **Admin** role under
     **Package settings → Manage Actions access** for `cloudfield-browser`,
     `cloudfield-edge` and `cloudfield-standard`. The prune fails if it
     cannot list versions of any of the three packages.
   - GitHub creates a new package private. The
     release stops at its anonymous pull of `cloudfield-browser` or
     `cloudfield-standard` until you set **Package settings → Change
     visibility → Public** on it. Nothing is published before that step
     passes, so set it and rerun the failed job.
9. **Switch nightlies on** when `stable.json` and `beta.json` exist, with
   `gh variable set NIGHTLY_ENABLED` ([Nightlies](#nightlies)). The first
   nightly is `v0.9.0-nightly.1`, build 2. Run the prune dry run, then set
   `NIGHTLY_PRUNE_ENABLED`. Turn them off with `gh variable delete`.
10. **Point the project's own server at nightly:** `sudo cfd-server update
   --channel nightly --yes` on it.

<details>
<summary>Edge releases and the signing key</summary>

`packaging/edge/upgrade.json` records what an edge upgrade needs:
`min_upgrade_from`, the `manual_steps` an operator must take, and the edge
store schema, protocol and file hashes. A pull request that adds an edge
migration, protocol version or `CLOUDFIELD_EDGE_*` variable, or changes the edge
image or unit, updates it; `go test ./internal/edge/cmd/release-edge` fails
until it does. Never remove a step. `min_upgrade_from` and each step's `since`
name a beta or stable release, never a `-nightly.N` tag: an edge orders itself
against them by their signed build, and nightlies are pruned.

A release that becomes Latest moves `ghcr.io/cloudfield-ai/cloudfield-edge:latest`.
Promote moves `:beta` whenever it moves `beta.json`, on a stable
promotion too, and `nightly.yml` moves `:nightly`. Production edges follow
`:stable`, which only an admin's `promote-edge.yml` run moves, at least 24
hours after the release; [edge.md](docs/edge.md#promoting-an-edge-release-to-stable)
has the command, the soak override and the refusals.

Limit `edge-promotion` to `main` ([Set up releases](#set-up-releases)).
Losing the Android keystore means no release can update an installed app
again.

</details>
