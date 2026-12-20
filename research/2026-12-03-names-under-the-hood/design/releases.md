# Releases and updaters: migration design

Group: what is published and what updaters fetch. Sources: the inventory files
`releases-updater.json`, `releases-updater.gaps.json`, `release-history.json`,
what `installed-system.json` and `coverage.json` say about these names, the
code on `main` (`204dfacdd`), older code read with `git show <tag>:<path>`,
and read-only `gh release view` / `gh run view` against
`3xDevOps/cloudfield` on 2026-12-03.

"R1" below is the first release built with the changes of step 1. "B" is the
last release that still publishes the old file names. "Floor" is the first
release after B.

Group keys used for "see group": the brief names only `edge`. For the others
this file uses the inventory area names: `client-user`, `server-data`,
`sessions-containers`, `desktop-phone-syncd`, `git`, `connectors-listings`.

## Corrections to the inventory, checked in the code

These change the design, so they come first.

1. **An installed updater accepts extra manifest entries and keys.** The
   collector wrote that parsing rejects unknown keys. It does not:
   `canonicalKeys` refuses only a repeated key or a key spelled in another
   case, and its comment says "Unknown keys pass, so a later release may add
   fields" (`internal/selfupdate/manifest.go:333-365`). `json.Unmarshal`
   ignores unknown fields. At `v0.8.7-beta.14` there is no key check at all
   (`git show v0.8.7-beta.14:internal/selfupdate/manifest.go`, VerifyManifest
   at :262-296). The `assets` map is checked entry by entry only for a valid
   SHA-256 and a positive size (`manifest.go:307-314`, same at the old tag).
   So a manifest that lists both name sets is valid for every installed
   updater.
2. **No installed program checks the `images` keys.** The collector wrote that
   `VerifyManifest`'s `ImageRelease.Validate` requires the three keys. That
   check runs only in the release tools
   (`internal/selfupdate/cmd/release-manifest/main.go:145`,
   `internal/edge/cmd/release-edge/main.go:82`). The edge's
   `release-check` runs `m.Edge.Validate(tag)` (`cmd/aether-edge/releasecheck.go:199`),
   which does not compare the image name (`manifest.go:157-183`). Same at
   `v0.8.7`, `v0.9.0`, `v0.10.0` (`git grep ImageRelease <tag>`).
3. **A missing manifest is silent only on the Latest path.** The plan says a
   renamed manifest "fails silently". That holds for `LatestManifestFrom`
   (`manifest.go:229-239`) and the checker that turns `ErrNoRelease` into "up
   to date" (`internal/selfupdate/check.go:318`). An install that follows a
   channel pointer (every server and CLI from `v0.8.7` on) gets an error
   instead: `channel pointer stable.json names <tag>: release <tag> has no
   signed aether-release.json (...)` (`internal/selfupdate/pointer.go:204-207`),
   which the server shows in Settings -> Updates
   (`internal/serverupdate/check.go:209-215`). Loud, but its wording ("it
   predates signed releases") is wrong for that case.
4. **Clients install their server's release, not the channel's.** The CLI
   installs the linked server's tag ("installing <tag> to match the server",
   `cmd/aether/update.go:85-92`, present since `v0.7.0-alpha.16`, commit
   `27ccb87ca`). The Android app opens `<server tag>/aether-android.apk`
   (`android/app/src/main/kotlin/io/aether/android/UpdateTarget.kt:62`, tag
   from `UpdateCheck.kt:80`). A server refuses every client older than its
   own release (`internal/sshd/clientgate.go:52-54,74-78`). So a client
   crosses to the server's release at its first connection after each server
   update.
5. **Two release files have only same-version readers.** The CLI downloads
   the desktop zip for its own `version.Version` (`cmd/aether/gui_build.go:176`),
   and `aether-server vm install` the kernel for its own version
   (`cmd/aether-server/vm.go:86-87,166-167`,
   `internal/serversetup/vmhost.go:196-205`). No older binary ever asks a
   newer release for them.
6. `<user cache>/aether/update` is made on macOS only (gaps file, verified at
   `internal/selfupdate/update.go:32,55-57,164-176`). Group `client-user`.

## Release files (the 15 assets)

`aether-linux-{amd64,arm64}`, `aether-darwin-{amd64,arm64}`,
`aether-windows-{amd64,arm64}.exe`, `aether-server-linux-{amd64,arm64}`,
`aether-edge-linux-{amd64,arm64}`, `aether-desktop-windows-{amd64,arm64}.zip`,
`aether-android.apk`, `aether-android.aab`, `aether-vmlinux-x86_64`.
Built by `make release-binaries` (`Makefile:515-560`), `make android`
(`Makefile:192-193`), `make kernel` (`vm.mk:52-68`) and the desktop zip action
(`.github/actions/desktop-windows-zip/action.yml:196`); the build refuses a
missing or extra file (`.github/workflows/release-build.yml:1085-1120`).

**Class a.** A person sees them on the release page, in download URLs, in
`checksums.txt`, and types them in `docs/install.md:366-399` (manual
install) and `docs/edge.md:1021-1024`.

### Who reads which name, from which release

| Files | Reader | Which release it asks | Can learn a new name |
| --- | --- | --- | --- |
| 6 CLI binaries | every installed CLI updater: asset = `"aether"` + `-GOOS-GOARCH[.exe]` (`internal/selfupdate/update.go:130-132,178-195`) | its server's tag, else its channel pointer, else Latest | no |
| 6 CLI binaries + `aether-android.apk` | an installed server's preflight refuses a release lacking any (`internal/serverupdate/preflight.go:26-31`) | its channel pointer, or Latest before `v0.8.7` | no |
| 2 server binaries, and the CLI beside them | the server updater (`internal/serverupdate/apply.go:384`) and a CLI on a server host (companion `aether-server`) | as above | no |
| `aether-android.apk` | every installed release-signed Android app (all of them: no Play listing yet, `docs/install.md:463`) | its server's tag | no |
| 2 desktop zips | the CLI of the same release (`gui_build.go:176,283-291`; `internal/localops/desktop_prebuilt.go:40`) | its own version | not needed |
| kernel | the server of the same release (`vmhost.go:22,196-205`) | its own version | not needed |
| `.aab` | the owner, by hand, for Play (`android/listing/README.md:49`) | any | yes |
| 2 edge binaries | a person following `docs/edge.md:1021-1024,2041` | any | yes, loudly if not |
| all | `install.sh`, `install.ps1` (fetched fresh from `main`), and saved copies of them | Latest, falling back to the newest complete release among the newest 100 (`scripts/install.sh:655-688`) | `main` yes, saved copies no |

So nine files must keep their old names while any installed updater that
knows only the old names may still ask for them: the six CLI binaries, the two
server binaries and the APK. The other six can change name in one release.

### Can the signed manifest map new names, so only old updaters need old files?

Yes, without a schema change. The `assets` map already names every file
(`manifest.go:69`), installed updaters accept extra entries (correction 1),
and an updater can pick the file by what the map lists: the new name when
present, else the old. An old updater keeps finding its old name. A new
updater needs no old file, and still installs, downgrades to or rolls back to
any older release, because those manifests list only old names.

What the manifest cannot do is avoid the copy. An installed updater builds the
URL from the name (`AssetURL`, `manifest.go:186-192`) and checks size and
SHA-256 of what it gets (`manifest.go:517-546`); GitHub has no asset alias. So
each old name is a full second upload of the same bytes.

### What both names cost per release (measured on `v0.10.0`)

- Files: today 18 (15 + manifest + signature + `checksums.txt`), 667 MB in
  total (`gh release view v0.10.0 --json assets`, sizes summed: 666,763,816
  bytes). With copies of the nine: 27 files, +369 MB (+55%): CLI binaries
  213 MB, server binaries 122 MB, APK 34 MB.
- Signing: none extra. One signature covers the manifest bytes
  (`manifest.go:400-410`); the manifest grows by nine entries, about 1.5 KB.
  `checksums.txt` grows by nine lines.
- Verification: `scripts/publish-release.sh` uploads every file
  (`:249`), downloads the draft back and checks it (`:256-259`), then
  downloads the published files and checks them again (`:266`): three passes
  over the bytes, so about 1.1 GB more transfer per release. The "Publish the
  GitHub release" step took 47 s for the 18 files of `v0.11.0-nightly.5`
  (run 47016408105, `gh run view --json jobs`); scaled by bytes, about 26 s
  more. One sample; not measured with copies.
- Storage: nightlies are deleted by `scripts/nightly-prune.sh`; stable and
  beta releases are kept for good (plan, phase 4 conditions).
- Every release run pays it: nightly, beta and stable all go through
  `release-build.yml` (`nightly.yml:159`, `release.yml:152`, `promote.yml:174`).

### What a person sees on the release page

Today: 18 files under Assets, all `aether-*` but `checksums.txt`, plus the two
"Source code" archives GitHub adds. While both names are published: the 15
`cloudfield-*` files, the nine `aether-*` copies, the manifest pair and
`checksums.txt`, 27 files. After the floor: 15 `cloudfield-*` files,
`checksums.txt`, and `aether-release.json` with its `.sig` unless the owner
chooses to rename those (next section). The order GitHub lists them in, and
whether a long list collapses, is not known: look at the first nightly that
publishes both sets.

### Is a floor possible now that channels exist?

Partly, and it is worth having:

- **Servers can be stepped.** A server from `v0.8.7` on follows
  `channels/<channel>.json` (`pointer.go:46-48`). If R1 and later read a
  second set of pointer files, the old set can be left pointing at B for good.
  An old server then updates to B, and B, which knows the new names and the
  new pointers, updates on. Pointer bytes carry no file name, so the first
  run of R1 can publish byte copies of the three current pointers under the
  new names; the high-water marks are per channel, not per file, so they
  carry over (`pointer.go:187-200`).
- **Clients are not stepped by pointers**: they follow their server's tag
  (correction 4). But the server's refusal reaches every older client at its
  next connection after each server update. So every client in use crosses
  R1 within one server update after R1 reaches its server, while the old
  names are still published.
- **Installs from before channels** (`v0.8.7-beta.14` and older) follow
  GitHub's Latest. Holding Latest at B would show an old release as Latest on
  the page; rejected.
- **What is left behind at the floor** is only what was not used during the
  window: a server with updates off, a laptop or phone not opened. Each fails
  loudly (below) and is fixed with one or two commands.

There is no telemetry. The one measure available is GitHub's per-asset
`downloadCount` (`gh release view <tag> --json assets`): the old-name copies
on the newest dual stable release are fetched only by updaters that know only
old names, once CI fetches only new names.

**Owner decision 1: when the old names stop.** (a) Never: both names on every
release for good; nothing breaks; +9 files and +369 MB per release, and the
page shows `aether-*` forever. (b) A floor: stop after R1 or later has been
the stable pointer's release for at least 90 days and the old-name download
counts of the newest dual stable release have not grown for 30 days; old
pointers frozen at B. (c) No copies at all: every installed updater stops at
R1. **Pick: (b).** The owner may change the 90 and 30 days.

### Migration

1. **Both accepted, which written.** R1 publishes the 15 files as
   `cloudfield-linux-amd64` ... `cloudfield-vmlinux-x86_64` (the edge pair
   follows the edge command name, see "Moves with"), plus byte copies of the
   nine old-name files listed above; the manifest and `checksums.txt` list
   both. Every reader in R1 picks the new name when the release's manifest
   lists it, else the old one: `selfupdate.updateBinaries` (asset name no
   longer equal to the destination file name, which stays `aether` /
   `aether-server`), `Check.Asset` (`check.go:80,316`), the server preflight
   (either name satisfies each client asset), `DesktopAssetName`,
   `KernelAsset`, `install.sh`, `install.ps1`. The Android app picks
   `cloudfield-android.apk` for a tag at or above R1, else the old name (it
   reads no manifest). R1 also reads a second pointer set; the release run
   writes both sets. Old names stop being written at the floor (owner
   decision 1). They are read for good, because new updaters must still
   install older releases.
2. **Live server.** An automatic update at 3 a.m. from `v0.10.0` to R1 runs
   `v0.10.0`'s updater, which fetches `aether-server-linux-amd64` and
   `aether-linux-amd64` from R1; they are there, so this is today's update.
   Nothing on disk changes name: the real files stay `aether` and
   `aether-server` (`internal/selfupdate/links.go:17-24`), sessions keep
   running through the restart, and `swap.json` records paths, not asset
   names (`internal/serverupdate/trial.go:44-60`). Clients linked to it are
   refused until they update; their old updaters fetch the old copies from R1.
3. **Downgrade and rollback.** The trial's rollback renames `<path>.prev`
   back (`trial.go:157-176`) and downloads nothing. A manual downgrade by R1
   or later to an older tag reads that tag's manifest, finds only old names,
   and uses them. The database schema still blocks most server downgrades
   (`internal/serverupdate/preflight.go:114-119`). A CLI moved back below R1
   with `--version` updates again only while old names are published; after
   the floor it gets the loud error in step 5.
4. **Half-finished.** Downloads are all verified before any binary is
   replaced (`update.go:141-150` comment and code), so a failed download of a
   new-name file leaves the install as it was. A release run that uploads only
   some copies fails `publish-release.sh`'s check against the manifest and
   stays a draft; no pointer moves. A floor release whose old pointers were
   not frozen at B: re-run `scripts/publish-pointer.sh` from the pointer
   artifact of B's run (`release-build.yml:1186-1196` keeps it 90 days).
5. **By hand.** Nothing while both names are published. After the floor, for
   an install that missed the window:
   - server from `v0.8.7` on: nothing, it steps through B by itself.
   - server from before `v0.8.7`: Settings -> Updates or
     `sudo aether-server update` reports `release preflight failed` or
     `release <tag> does not publish aether-server-linux-amd64`. Run
     `sudo aether-server update --version <B> && sudo cloudfield-server update`
     (`--version` exists at `v0.8.7-beta.14`: `cmd/aether-server/update.go:54`
     at that tag).
   - CLI: refused by its server with a message that names, for a client
     older than R1, `cloudfield update --version <B> && cloudfield update`
     (or `aether update ...` for a client from before `v0.8.7-beta.15`, see
     "Update command text"). The floor release carries that text.
   - Android app older than R1: its Update button opens a GitHub 404. Open
     `https://github.com/3xDevOps/cloudfield/releases/latest` on the phone and
     install `cloudfield-android.apk`.
6. **Hard-coded old names.** Scripts that `curl .../releases/download/<tag>/aether-linux-amd64`
   or pin `aether-edge-linux-<arch>`: work for every tag published before
   the floor, 404 for later tags; the six renamed-at-once files 404 from R1.
   A saved old `install.sh` skips a release that lacks its names and installs
   the newest complete one among the newest 100 (`install.sh:661-688`), which
   is B while B is that recent. No alias exists for a GitHub asset.
7. **Tests.** `internal/selfupdate` tests with `releasetest` serving three
   releases: old names only, both, new only; the updater must pick new, fall
   back to old, and name the missing file. `internal/serverupdate`
   `preflight_test.go`: either name satisfies. `UpdateTargetTest.kt`.
   `scripts/publish-release-test.sh`, `scripts/nightly-prune-test.sh` (never
   prune the release a frozen pointer names), `scripts/install-test.sh`,
   `scripts/install-test.ps1`, `scripts/update-smoke.ps1` (run by
   `.github/workflows/windows-install.yml:304`; give its fake release both
   sets). Add: a check after the first dual nightly that the published stable
   CLI and server, installed with `install.sh --version v0.10.0` in a scratch
   VM, update to it with `--version <nightly>`. That is the only test of
   installed updaters against a real signed release; the release key cannot
   sign a fake one. `AETHER_UPGRADE_FROM`
   (`internal/server/upgrade_release_integration_test.go:24-47`) does not run
   the release's own update path, and the restart acceptance suite
   (`AETHER_RESTART_FULL`, `docs/testing.md` "Restart acceptance") is
   unaffected: no name a session uses changes.
8. **Cost: 7 pull requests. Risk: high** (other people's installed software
   must follow, and after the floor an unattended install must be fixed by
   hand).
   1. `feat(selfupdate)`: pick each release file's name from the signed manifest.
   2. `feat(android)`: download `cloudfield-android.apk` from releases that publish it.
   3. `build(release)`: publish `cloudfield-*` files and old-name copies of the nine.
   4. `feat(selfupdate)`: follow a second set of channel pointers, written beside the first.
   5. `feat(install)`: install whichever names a release publishes (install.sh, install.ps1).
   6. `docs`: name the new files (install.md, edge.md, README, CONTRIBUTING, Android listing README).
   7. `build(release)!`: stop publishing the old names, freeze the old pointers at B, and name the two-step update in the server's refusal of clients older than R1.
9. **Moves with:** the manifest decision (next section), `checksums.txt`
   contents, the channel pointers (second set), the update command text (the
   floor's refusal text), the edge binary's command name (group `edge`): the
   two edge files are named `<edge command>-linux-<arch>`.
10. **Release step:** 1 to 6 ship in R1, first and alone (step 1); 7 waits
    for owner decision 1's conditions (later).
11. **Release note:** "Release files are now named `cloudfield-*`. Updaters
    already installed keep fetching the `aether-*` copies, which are published
    until <date>."

Rejected: publishing both names forever (owner decision 1a). It is the lowest
risk, but the page never stops saying `aether`, and every release carries 369
MB more.

## aether-release.json and aether-release.json.sig (and checksums.txt)

**Class a**: on the release page; in `install.sh` messages (`scripts/install.sh:412,418,426`)
and `aether update` errors (`manifest.go:286`); typed in
`docs/install.md:1325-1337`.

Readers by compiled-in name: every installed CLI and server updater
(`manifest.go:26,252,256`), every deployed edge image's `release-check`,
which fetches the target tag's manifest from the running image
(`cmd/aether-edge/main.go:54`, `scripts/edge-update.sh:263-281`), install
scripts, release tooling (`scripts/publish-release.sh:16,145,217-268`,
`promote-plan.sh`, `nightly-plan.sh`, `nightly-prune.sh:55`), and people
verifying by hand. The signature is over the bytes only, with no name in it
(`manifest.go:367-374`), so a copy under a second name verifies with the same
`.sig`.

**Advice: leave both names.** If the manifest were renamed, a copy would have
to stay under the old name until the floor, and after the floor:

- installs from before `v0.8.7` (Latest path) report "up to date" forever,
  with no message (correction 3); no fix can reach their code;
- installs from `v0.8.7` on report "release <tag> has no signed
  aether-release.json ... it predates signed releases", which is wrong;
- self-hosted edges whose running image predates R1 fail `release-check` and
  stop updating until an operator upgrades by hand, although the edge reads no
  release binary at all.

Kept, every install that missed the window fails with "release <tag> does not
publish aether-linux-amd64" (`manifest.go:205-207`), and edges never need to
cross anything. The cost is two `aether-*` names on every release page.

**Owner decision 2.** (a) Keep `aether-release.json` and `.sig` for good.
(b) Publish `cloudfield-release.json` and its `.sig` as byte copies from R1,
have R1 and later read the new name first and the old on a 404, and drop the
old pair at the floor: no `aether` on the page; the three failures above.
Costs one more pull request (selfupdate, edge release-check, install scripts
and release tools read either name). **Pick: (a).**

`checksums.txt` has no `aether` in its name and stays. Its lines name every
file, so it shows both sets during the window and only `cloudfield-*` after;
it needs nothing of its own. Release note for (a): none.

## Channel pointer files

`beta.json`, `nightly.json`, `stable.json` and their `.sig` on the `channels`
prerelease (`pointer.go:23,42,46-48`; verified with `gh release view
channels`). No `aether` in the names; the `channels` release is visible in the
release list. **Advice: leave**; they gain the second set described under
"Is a floor possible" (pull request 4 there), and the old set is frozen at B by
pull request 7. A frozen nightly pointer must not name a pruned release:
`nightly-prune` reads the pointers to decide what to keep
(`scripts/nightly-prune.sh:39-59`) and must read both sets.

## Manifest keys

`images` keys `aether-browser`, `aether-edge`, `aether-standard` and the value
`edge.image = ghcr.io/3xdevops/aether-edge` (`manifest.go:126,129,145`;
written by `release-edge` and `release-build.yml:987`). **Class b**: no
person meets them in operation; to see them, open `aether-release.json` from
the release page. No top-level key contains `aether` (v0.10.0 keys: schema,
channel, build, version, commit, published_at, notes_url, store_schema,
assets, images, edge).

**Advice: rename with the images.** The keys name image repositories; no
installed program checks them (correction 2), and `release-check` only
prints `edge.image` (`releasecheck.go:168`). So `cloudfield-standard` and
`cloudfield-browser` replace the two keys in the release that renames those
images, and `edge.image` follows the edge image (group `edge`). Change
`ImageNames`, `EdgeImage` and `release-build.yml:987` in the images pull
request. Risk none, no extra pull request.

## Registry images: ghcr.io/3xdevops/aether-standard and aether-browser

**Class a.** An operator sees them in `docker ps` (IMAGE column), `docker
images`, `cloudfield-server serve -h` (`--standard-image` default,
`cmd/aether-server/main.go:315`), `docs/install.md:605`,
`docs/environments.md:40`, and the organisation's Packages list.

Readers: each server pulls `<repo>:<its own version>`
(`internal/server/server.go:62,74`, `internal/server/browser_config.go:5,17`):
a same-version reader. Every release already changes the reference (the tag),
so a new repository name adds no new case to restart, rollback or reattach.
Two things do read the repository name across versions: the server's sweep of
unused tags, which lists only the default repositories
(`internal/scheduler/environment_save.go:248-286`), and anything outside the
product (registry mirrors, allow-lists, `FROM ...:latest`, an operator's
`standard-image` pin).

**Advice: rename** to `ghcr.io/3xdevops/cloudfield-standard` and
`ghcr.io/3xdevops/cloudfield-browser`.

1. **Both, which written.** From R1 the release pushes each image under both
   repositories with the same index digest, and attests both subject names
   (`release-build.yml:924-947` and the browser job). The R1 server pulls the
   new name for its version and sweeps unused tags in both repositories.
   Pushing the old name stops at the floor of owner decision 1; old tags are
   never deleted (plan: "Container images ... never deleted").
2. **Live server.** Sessions started before the update keep their containers
   on `aether-standard:<old>`; Docker refuses to remove an image a container
   uses, so the sweep keeps that tag until a later sweep
   (`environment_save.go:253-255`). New sessions pull `cloudfield-standard:<R1>`.
3. **Downgrade and rollback.** The old binary pulls `aether-standard:<old
   tag>`, which stays in the registry; it sweeps only the old repository, so
   `cloudfield-standard:<R1>` stays on disk until the next update.
4. **Half-finished.** The trial does not pull images, so a server could commit
   an update whose image it cannot pull. A new GitHub package may be private
   at first (not verified; the existing warning for `aether-edge`,
   `release-build.yml:551-552`, says an admin had to make it public). Before
   "Publish the GitHub release", the run must pull both new images
   anonymously and fail with the admin's steps if it cannot; then no server
   can see the release.
5. **By hand (owner, once, at the first nightly that pushes them):** for
   `cloudfield-standard` and `cloudfield-browser`, Package settings -> Change
   visibility to Public, and Manage Actions access as for the old packages
   (`CONTRIBUTING.md:847-848`).
6. **Hard-coded old name.** A `standard-image` pin keeps its tag and works.
   A mirror or allow-list keyed on `aether-*` refuses the R1 pull: new
   sessions fail to start until the operator adds the new name. A Dockerfile
   `FROM ghcr.io/3xdevops/aether-standard:latest` stops moving at the floor.
   The dual push covers only pulls of the old name.
7. **Tests.** `internal/scheduler` sweep tests: both repositories swept,
   in-use and pinned tags kept. The new pull gate in `release-build.yml` is
   tested by the first nightly. `make test-integration` and `make test-e2e`
   use local images; `vm.mk:53` (`KVM_IMAGE`) and `Makefile:52`
   (`AGENTS_BASE`) switch to the new name.
8. **Cost: 2 pull requests. Risk: medium.**
   1. `build(release)`: push and attest the standard and browser images under both names; refuse a release whose images are not public.
   2. `feat(server)`: pull the release's images as `cloudfield-*` and sweep both names.
9. **Moves with:** the manifest `images` keys; `scripts/nightly-prune.sh:30`
   prunes all four packages until the last old nightly is gone.
10. **Release step 1.** Pull request 1 lands first, so a server from before
    pull request 2 still finds its tag under the old name.
11. **Release note:** "Session images are now `ghcr.io/3xdevops/cloudfield-standard`
    and `cloudfield-browser`; allow them in any registry mirror."

## Registry image: ghcr.io/3xdevops/aether-edge

**Class a** for an edge operator: compose files
(`packaging/edge/compose.yaml:10`), `docker images`, `docs/edge.md`.
Readers that cannot follow: every edge host's installed updater pulls
`ghcr.io/3xdevops/aether-edge:<channel>` (`scripts/edge-update.sh:18,582`) and
operators' compose files pin `aether-edge@sha256:...`; both are on hosts we do
not control. A pin by digest works in another repository only if that
repository holds the same index, which a copy does.

**Advice: alias and stop, together with group `edge`.** Rename only when
group `edge` renames the edge's command, container and service. Then push
every tag and move every channel tag (`promote-edge.yml:269-274`) under both
names with no end date, because there is no way to know when the last host
has replaced its updater script. Cost: 1 pull request here
(`release-build.yml` edge jobs and `promote-edge.yml`: dual push, dual
attestation), plus group `edge`'s script and docs. Risk medium. Release step:
later (waits for group `edge`). Release note: "The edge image is also
published as `ghcr.io/3xdevops/cloudfield-edge`; the old name keeps
receiving every release." Rejected: renaming the image alone, which leaves
the container and service `aether-edge` beside it and gains nothing an
operator sees.

## Install scripts: variable names and --help

`AETHER_VERSION`, `AETHER_BIN_DIR`, `AETHER_COMPONENTS`, `AETHER_ROLE`,
`AETHER_REPO`, `AETHER_BASE_URL`. **Class a**: typed in front of `curl ... |
sh`, and printed by `sh install.sh --help` ("Environment equivalents:
AETHER_VERSION, ...", `scripts/install.sh:113-114`; header comment
`:11-16`) and `Get-Help install.ps1` (`scripts/install.ps1:22,27,32`). Both
names are already read, new first (`install.sh:31-36`,
`install.ps1:1118-1127`), and the scripts are fetched from `main` on every
run.

**Advice: rename.**

1. Help text and the header comment name `CLOUDFIELD_*` and say once that
   `AETHER_*` is still read. Both read for good: provisioning scripts that set
   the old names keep working.
2. Live server: nothing; the scripts run only when a person runs them.
3. Downgrade: `--version <old tag>` installs an old release whatever the
   variable names; unaffected.
4. Half-finished: not possible; copy only.
5. By hand: nothing.
6. Hard-coded `AETHER_VERSION=... curl ... | sh`: keeps working.
7. Tests: `scripts/install-test.sh`, `scripts/install-test.ps1`, already
   covering both names (`install-test.ps1:88`).
8. **Cost: 1 pull request**, `fix(install)`: name the `CLOUDFIELD_*`
   variables in the installers' help. **Risk: low.**
9. Moves with: the help lines naming commands (`install.sh:101-107`), which
   follow groups `client-user` and `server-data`'s command names.
10. Release step 1 (not tied to a release; `main` serves the scripts).
11. Release note: "The installers' help names `CLOUDFIELD_VERSION` and its
    siblings; the `AETHER_*` names still work."

## Windows names

- **`aether.exe.old`**: class a (the install folder after a Windows update;
  `docs/install.md:336`). It is `<real file>.old` (`internal/selfupdate/selfupdate.go:159`),
  and the next start of the same build removes it (`selfupdate.go:213-260`).
  **Advice: leave** while the real file is `aether.exe`, which plan decision 3
  keeps (group `client-user`): a different name for the aside copy would sit
  beside `aether.exe` anyway, and an older build after a downgrade would not
  clean it up. Moves with the real file name.
- **`OriginalFilename: aether.exe`** (`packaging/windows/versioninfo.json:16`):
  class a (Properties -> Details, "Original filename"). **Advice: leave**: it
  must name the real file; a resource that names another file than the one on
  disk is what "renamed binary" detections look for (plausible, not verified).
  Moves with the real file name (group `client-user`). `ProductName` and
  `FileDescription` already say Cloudfield (`versioninfo.json:13-14`).
- **`InternalName: aether`** (`versioninfo.json:15`) and the embedded
  manifest's `assemblyIdentity name="io.aether.client"`
  (`packaging/windows/aether.manifest:3`): class b, see the table below.
- **Process names `aether` and `aether-desktop` that `install.ps1` looks up**
  (`scripts/install.ps1:745,770`): class b, see the table below.

## Update command text

`protocol.UpdateCommand = "aether update"` (`internal/protocol/protocol.go:206`),
sent by the server inside the `-32005` refusal as `data.command` and inside
`message`, with "Android: install the latest aether-android.apk"
(`protocol.go:225-243`; built by the server at `internal/sshd/clientgate.go:78`
and by the CLI itself at `internal/cli/link.go:215`). Also printed by the
binary about itself: `cmd/aether/update.go:445-464` (`aether update`,
`sudo aether update`), `cmd/aether/status.go:178` (`next`),
`internal/selfupdate/update.go:355-357`, `internal/localgw/update.go:348`,
`internal/serverupdate/serverupdate.go:82`, and the dashboard's
`manualCommand()` (`web/src/store/updates.ts:260-262`). **Class a**: every
person on a client older than its server reads it; it is meant to be typed.

The command must exist on the client that reads it. `cloudfield` exists beside
`aether` once a link-making updater or installer has run: the CLI updater from
`v0.8.7-beta.15` (`git show v0.8.7-beta.15:cmd/aether/update.go`, `:160,406`),
the installers from `v0.9.0-beta.3` (`c7f5357e9`, #1016), on Windows as
`cloudfield.cmd` (`links.go:34-76`). A client updated across that boundary by
an older updater has no link until its next `aether update`. Every client
prints the server's `message` verbatim, old ones included
(`internal/cli/channel.go:300-305`).

**Advice: rename, chosen by the client's version.**

1. The server sends `cloudfield update` to a client whose banner version is
   `v0.8.7-beta.15` or later, and `aether update` to an older or unversioned
   one, the only command it has. The Android clause becomes "Android: Update in
   the app". A binary printing a command about itself names `cloudfield` when
   `selfupdate.Beside(self, "cloudfield")` (`links.go:29-32`) finds the link,
   else `aether`; the local gateway passes its choice to the dashboard.
   From the floor release, a client older than R1 is told
   `cloudfield update --version <B> && cloudfield update` (or `aether ...`).
2. Live server: only refusals sent after the restart change; sessions see
   nothing.
3. Rollback: the old server sends `aether update` again, which works on every
   client, because the real file stays `aether`.
4. Half-finished: not possible; text only.
5. By hand: a client updated across `v0.8.7-beta.15` by an older updater that
   has not updated since prints `cloudfield: command not found`; that person
   has been typing `aether` all along, and `aether update` adds the link. One
   line in `docs/install.md`'s troubleshooting says so.
6. Hard-coded: a script that runs `data.command` gets `cloudfield update`
   where the link should exist; one that greps for `aether update` stops
   matching. The alias does not cover a grep.
7. Tests: `internal/protocol` and `internal/sshd` client-gate tests for a
   client below, at and above `v0.8.7-beta.15` and with no version;
   `cmd/aether` tests of `updateCommandIn` with and without the link; the
   dashboard test of the update gate. Samples in `CONTRIBUTING.md:245` and
   `docs/install.md:1284` change with it.
8. **Cost: 2 pull requests. Risk: low.**
   1. `fix(server)`: tell an outdated client the update command it has.
   2. `fix(cli)`: print `cloudfield update` where the `cloudfield` command exists.
9. Moves with: the release files' floor (pull request 7 there adds the
   two-step text); the `systemctl ... aether-server` half of
   `serverupdate.go:82,317` belongs to group `server-data`.
10. Release step 1.
11. Release note: "An outdated client is told to run `cloudfield update`;
    clients from before v0.8.7 still see `aether update`."

## Doc commands that name release files, and other leftover text

Changed by pull request 6 of the release files (they depend on the new
names): `docs/install.md:24,142,297,368-371,380-381,389,393,399,418,463,466,1336-1337`,
`README.md:67`, `docs/edge.md:1021,1024,2041`, `CONTRIBUTING.md:436,573`,
`android/listing/README.md:49`. `docs/testing.md:425-429` stays: it pins an
older release, whose files keep their old names for good.

Leftover text (copy sweep, no migration), 11 lines in 4 files:

- `"$env:TEMP\aether-install.ps1"`: `README.md:52-53`, `docs/install.md:291-292`,
  `docs/quickstart.md:45-46` (6).
- Scratch files of "Verify a release by hand": `aether-release.pub`,
  `aether-release.sig.bin`: `docs/install.md:1328,1333-1335` (4).
- `# Aether installer`: `scripts/install.sh:2` (1).

## Class b and c names in this group

| Name | Class | Why it stays | How a person could ever see it |
| --- | --- | --- | --- |
| `InternalName: aether`, `assemblyIdentity io.aether.client` | b | Nothing reads them; changing them is free but gains nothing a person sees | `(Get-Item aether.exe).VersionInfo` in PowerShell, or a resource viewer; Explorer's Details tab is believed not to show either (not verified on Windows) |
| Process names `aether`, `aether-desktop` in `install.ps1` | b | They must match the running exe names, which groups `client-user` and `desktop-phone-syncd` decide; if those change, `install.ps1` looks up both | Read `scripts/install.ps1:745,770` |
| Installer test seams `AETHER_TTY`, `AETHER_UNIT_PATH`, `AETHER_SYSTEM_BIN_DIR` (`install.sh:48-50`), `AETHER_LATEST_URL`, `AETHER_API_URL` (`install.ps1:1151,1153`), `AETHER_INSTALL_UNSET` (`install.ps1:1067`, deleted unset to broadcast a settings change) | b | Only `install-test.sh` / `install-test.ps1` set them; undocumented | Read the scripts |
| `AETHER_BIN` set by `install.ps1` for `gui build` (`install.ps1:881-922`) | b | Process-local; `install.ps1 -Version <tag>` may install a CLI from before `internal/envname`, which reads only `AETHER_BIN` | Process Explorer on the installer's child |
| `AETHER_KEEP_OLD` (`selfupdate.go:216,224,260`) | b | Set by the updater on its own child and read back through `envname` | Process Explorer during a Windows update |
| `.aether.update-*`, `.aether.install.<pid>`, `.aether-update-probe-*`, `.aether-install-<guid>[.tmp]` (`selfupdate.go:125`, `install.sh:697`, `update.go:350`, `install.ps1:803,1222`) | b | Removed by the run that made them; most derive from the real file name | `ls -a` of the binary directory or `%TEMP%` after a killed update or install (`install.sh:697,711` for the stage name); free to rename in the installer pull request |
| `update.json`, `update.json.lock` | b | No `aether` in the name; its directory is group `client-user`'s | n/a |
| Signature format and key lists (`keys.go:13-22`) | b | No name exists: bare keys, ed25519 over the bytes | The error "is not signed by a trusted release key" |
| `AETHER_RELEASE_SIGNING_KEY`, `AETHER_NIGHTLY_SIGNING_KEY` | b | Read only by CI; renaming means an admin re-creating secrets in two environments, for no user-visible gain | Repository Settings -> Environments, or the error at `release.yml:71` |
| Maintainer-only names: `aether-android.jks`, `aether/{browser,agents,edge}:test`, `aether-edge:ci`, `aether-standard:ci`/`:local`, `aether-smoke:*`, `dist/aether-android-{unsigned,debug}.apk` | b | Built and read inside CI or a contributor's checkout; nothing installed reads them | `make android`, `make browser-image`, `docs/testing.md` |
| Old repository name `3xDevOps/Aether` compiled into releases before `v0.8.7` (`git show a98ee79a5^:internal/selfupdate/selfupdate.go:28`), and the old install one-liner URL | c | Compiled into installed binaries and copied into other people's pages; GitHub's redirect keeps both working; the repository name must never be created again | `curl -sI https://github.com/3xDevOps/Aether/releases/latest` (301 to cloudfield) |

## Records in these files that belong to another group

From `releases-updater.json`: real files `aether`/`aether-server` and their
links (`client-user`, `server-data`); desktop zip internals
`aether-desktop.exe`, `aetherCliVersion` (`desktop-phone-syncd`);
`<binary>.prev`, `server-update/*`, `aether.db.pre-update` (`server-data`);
`<user cache>/aether/update` (`client-user`); `AETHER_NO_UPDATE_CHECK`,
`AETHER_PACKAGED` (`client-user`); `aether-server.service`, `aether.slice`,
unit text and `Documentation=` lines, the uninstall steps
(`server-data`); `%LOCALAPPDATA%\Programs\Aether` and the other Windows
folders (`client-user`); Scheduled Task `aether-daemon`
(`desktop-phone-syncd`); `aether-edge-update` and its units, paths and
`AETHER_EDGE_UPDATE_*`, `AETHER_EDGE_DIGEST`, `packaging/edge/upgrade.json`,
the promotion predicate type, the signer identity `3xDevOps/aether`, the edge
image's OCI labels, entrypoint and volume (`edge`).

From `release-history.json`: records 1-7 (`server-data`; 7 also
`client-user`), 9-14 (`sessions-containers`), 16-17 (`client-user`,
`server-data`, `sessions-containers` for their own variables), 18-20
(`client-user`), 21-23 (`git`), 24-25 (`desktop-phone-syncd`), 26-27
(`connectors-listings`), 28 (`sessions-containers`), 29
(`desktop-phone-syncd`; its `.aether-update-probe-*` is in the class b table
above), 30 (`sessions-containers`), 31-37 (`edge`), 38 (`client-user`), 39-40
(`sessions-containers`), 41-42 (`desktop-phone-syncd`), 43 (`edge`), 44
(`Documentation=` lines: `server-data`, `edge`; the old URL: class c above).
Record 0 holds release facts, not a name; this design relies on it.

From `installed-system.json`: record 11 is the images section above; 22
(kernel `6.18.63-aether`) is `sessions-containers`; 29 and 1 are
`client-user` and `server-data`.

From `coverage.json`: its conflicts on `aether-release.json`, `.sig`,
`ghcr.io/3xdevops/aether-standard`, `aether-browser` and
`aether_release_signing_key` are settled above. Not in any group's list that
I can see: the contributor variables `AETHER_UPGRADE_FROM`,
`AETHER_RESTART_FULL` and the other test variables in `uncovered_names`.

## Not known

- How GitHub orders and collapses a 27-file asset list: look at the first
  dual nightly's page.
- Whether a new GHCR package pushed by the release workflow starts private:
  the pull gate in the images pull request reports it.
- How many installs run each old version: no telemetry; the old-name download
  counts are the only measure, and only after CI stops fetching old names.
- Publish time with copies: one 47 s sample without them.
- Whether Windows Explorer shows `InternalName`: check Properties -> Details
  on a Windows machine.
