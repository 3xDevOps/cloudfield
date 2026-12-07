# E2: how an environment becomes compact, with measurements

Research for the export design, 2026-12-03. Read-only: no product code was
changed, nothing was installed in the sandbox, and nothing left the server.
Measured in one session sandbox, as the session's own user. Tool names of the
member's own installs are withheld ("cloud CLI A/B", "one npm package"); sizes
and counts are real.

## Findings that change the design

1. **A saved image does not record what it derives from.** The server stores
   one string per member, the image tag (`internal/store/sqlite.go:781-783`),
   and one label on the image, the previous image
   (`internal/scheduler/environment_image.go:100-103`). No digest, no size, no
   standard-image reference. "What differs from the standard image" therefore
   needs a baseline the server must guess. In this sandbox the saved image
   derives from a standard image built 2026-10-04, eight weeks and four Go
   patch releases behind the server's current one. Diffed against the right
   baseline the difference is 3 packages and 0.99 GB; against the current
   standard image it is 3 added, 14 missing, 40 version changes and 2.0 GB.
2. **A package list sees one of the three tools the member installed.** The
   delta is 3 packages (42 bytes of text) plus one apt source (160 bytes) and
   one key (640 bytes). The other two tools (a vendor zip installer under
   `/usr/local`, 7,739 files, 278 MB; an `npm -g` package under the image's
   Node prefix, 10.8 MB) are owned by no package.
3. **Unowned files cannot be told apart without the baseline.** 30,319 files
   (1.54 GB) on the root filesystem have no dpkg owner. 22,571 of them (74%,
   1.25 GB) are not the member's: the standard image's own Go, Rust, Node, gh
   and uv (`images/standard/Dockerfile:37-99` installs all of them outside
   dpkg), package-manager state and generated files.
   And when a tree is detected as the member's, nothing says how to reinstall it.
4. **A file-level diff is not compact.** Changed and added files against the
   correct baseline: 34,227 files, 1.03 GB as tar, 254 MB as tar.gz.
5. **The member-written part of the home is tens of kilobytes.** The
   allow-listed text set under `cloudfield config push` rules is 852 files,
   8.7 MB (2.46 MB tar.gz). 832 of those files (7.9 MB) are vendored plugin
   trees and 3 (0.8 MB) are telemetry. Without them: 17 files, 29,663 bytes,
   11.5 KB as tar.gz. The whole home is 23.9 GiB.
6. **Claude Code's own memory files are left out by today's rules.** 86 files,
   224,834 bytes (95 KB tar.gz) under `~/.claude/projects/*/memory/`, and
   `projects/` is a runtime ignore (`internal/profile/scan.go:21-24`). An
   export that wants them needs its own rule.
7. **Replay machinery exists.** `cloudfield terminal exec` runs a command in
   the environment terminal (`cmd/aether/terminal.go:33,108`,
   `internal/scheduler/terminal_exec.go:46-66`) and `cloudfield env save`
   commits it (`internal/scheduler/environment_save.go:32-105`). A recipe is a
   script, an exec and a save. The exec has a 10 minute limit
   (`internal/protocol/protocol.go:121`).
8. **Replaying this environment costs 140 MB of downloads and about a
   minute** (estimate; downloads timed, install not run).

Recommendation: export a member-authored setup script that Cloudfield stores
and replays (candidate 6), with a generated draft from the detectable parts
(candidate 4) offered as a starting point, plus home configuration by allow
list (candidate 5). Do not export images or file diffs. Section C has the
table and what is lost.

## A. How a save works (code and docs)

### The save

- Entry: `cloudfield env save` calls `env.save`
  (`cmd/aether/env.go:40-51`); the result carries only the image tag
  (`internal/protocol/terminal.go:120-123`).
- `Scheduler.SaveEnvironment` (`internal/scheduler/environment_save.go:32-105`):
  takes the member's terminal lock (33-35); requires a live terminal, else
  `ErrTerminalNotRunning` (45-48); picks the previous image (53-68); commits
  the terminal to `aether/pending-member-<member id>:<random>` with the label
  `aether.previous-image` (69-73); checks it (78); tags it
  `aether/member-<member id>:<random>` (97); stores the tag on the member
  (100); sweeps older images (103).
- Docker runtime: `Docker.Commit` is `docker commit` with `CMD []`,
  `ENTRYPOINT []`, the base image's `USER` and the labels
  (`internal/runtime/docker_image.go:45-66`). The image stays in the server's
  Docker and is never pushed (`docs/environments.md:105-108`); `aether/`
  references are local only (`internal/runtime/docker_image.go:19-25`).
- VM runtime (`session-runtime vm`): `Runtime.Commit` routes a VM to
  `engine.commit` (`internal/runtime/vm/images.go:130-135`). It freezes the
  guest's root filesystem, copies the root disk with
  `cp --reflink=auto --sparse=always`, thaws, and hands the copy to the image
  store (`internal/runtime/vm/commit.go:26-98`; freeze in
  `docs/vm-guest.md:729-739`). The terminal's root disk is a qcow2 overlay over
  a raw base (`internal/vmimage/store.go:198-246`). `SaveBase` flattens it:
  copy the base, `qemu-img commit` the overlay's clusters into the copy, store
  the result as a new raw base with id `local:<hex>`
  (`internal/vmimage/store.go:287-338`, id at 81 and 579). Saved images live
  in `<data dir>/vm/images`, not Docker (`docs/environments.md:557-571`).

### What the server records about a saved image

| Fact | Docker runtime | VM runtime |
| --- | --- | --- |
| Tag | `members.image` (`internal/store/sqlite.go:781-783`, `internal/domain/domain.go:754`) | same column; `tags.json` maps the tag to a base id (`internal/vmimage/store.go:184-196,568`) |
| Digest | not stored by Cloudfield; Docker has an image id | `local:<hex>`, random, not a content digest (`internal/vmimage/store.go:81,317`) |
| Parent / standard image it derives from | not stored. Docker keeps the layer chain | not stored. `image.json` holds id and image config only (`internal/vmimage/store.go:103-106,480-503`) |
| Previous image | label `aether.previous-image` (`internal/scheduler/environment_image.go:100-123`) | same label in the stored config (`internal/vmimage/store.go:311-316`) |
| Size | not stored | not stored; every root disk is a sparse 64 GiB file (`internal/vmimage/store.go:31-33`) |

### Is the diff against the standard image obtainable server-side?

- Docker: in principle yes. A commit adds one layer on top of the image the
  container was created from, so a saved image's layers are the standard
  image's layers plus one per save. Nothing in the repository reads them: no
  call to `ContainerDiff` or `ImageHistory` exists (`grep -rn
  "ContainerDiff\|ImageHistory" --include=*.go .` returns nothing). `SaveImage`
  (`docker save`, `internal/runtime/docker_image.go:94-101`) and `ExportImage`
  (flattened tar, 126-160) exist. Not run here: this sandbox has no Docker.
- VM: no file-level diff exists. The live terminal's qcow2 overlay holds the
  blocks changed since the base it was created from, which after a save and a
  recreate is the saved image, not the standard one. A saved base is a full
  raw ext4 disk. A diff means mounting two disks and comparing trees. Section
  B did the equivalent by hand.
- Either way the server must first know which standard image to compare
  with, and it does not (finding 1).

### Checks a save runs

`checkSavedImage` (`internal/scheduler/environment_image.go:33-44`), bounded by
`EnvSaveCheckTimeout`, 10 minutes (`internal/protocol/protocol.go:114-115`):

- Docker: export the image through a never-started container and fail on any
  entry owned by a uid or gid above 65535
  (`internal/scheduler/environment_image.go:71-98`; `docs/environments.md:141-173`).
- VM: boot the image in an offline VM and run `/bin/sh -c "exit 0"` as the
  terminal's user (`internal/runtime/vm/images.go:93-128`).

A failed check removes the pending image and leaves the saved one
(`internal/scheduler/environment_save.go:82-96`).

### Where the standard image reference comes from

`DefaultStandardImage = "ghcr.io/3xdevops/aether-standard:" +
releaseImageTag(version.Version)` (`internal/server/server.go:62,74-85`): a
release build uses its own release tag, any other build `latest`. An admin
overrides it with `--standard-image` (`docs/environments.md:39-41,67-74`). The
VM store pulls it anonymously from the registry
(`internal/vmimage/source.go:22-37`) and ids it by config digest
(`internal/vmimage/store.go:161-180`).

### Can existing machinery apply a recipe?

- **Environment terminal, once:** yes. `terminal.exec` runs one command in the
  caller's own terminal, starting it if needed, with stdout, stderr and exit
  code returned and a 10 minute limit
  (`internal/scheduler/terminal_exec.go:46-66`,
  `internal/protocol/protocol.go:73-75,121`). Then `env.save`. `sudo` there
  needs no password (`docs/environments.md:35-37`).
- **Workspace setup script, every launch:** it runs as `/bin/sh -ec` in each
  new session as the session's user, with no time limit, and a non-zero exit
  fails the launch (`docs/environments.md:630-667`,
  `internal/runtime/runtime.go:259-267`). It is per workspace, edited by an
  admin (`docs/environments.md:619-622`), at most 64 KiB
  (`internal/protocol/environment.go:12`), and does not apply to the
  environment terminal (`docs/environments.md:93-95`). It is the wrong home
  for a member's recipe: it belongs to the workspace, and it would reinstall
  on every launch.

## B. Measurements in this sandbox

### Which image is this?

The session runs in a VM (`session-runtime vm`): `/` is `/dev/vdb` ext4, the
kernel is `6.18.63-aether`, and `/proc/cmdline` carries `aether.mount=` and
`aether.checkout=` arguments. The root filesystem is the session owner's
**saved image**, not the standard image:

- `go version` prints `go1.27.0`; `images/standard/Dockerfile:5` pins 1.27.4.
- `/var/log/apt/history.log` has three eras: the Ubuntu base (2026-09-17), one
  `apt-get install` whose package list is `images/standard/Dockerfile:16-34`
  without the three Docker packages (2026-10-04), and two later installs
  that the Dockerfile does not have.
- `dpkg` has no `docker.io`, `docker-buildx` or `docker-compose-v2`
  (`docs/environments.md:277-279` describes this case).
- Two tool trees outside the home exist that the Dockerfile does not create.

The base standard image was found by listing the build date of every release
tag on the public registry (`scripts/E2/04-tag-dates.sh`): the tags
`v0.5.3-alpha.2` to `v0.7.0-alpha.6` were built 2026-10-04T06:43Z. That is an
inference from dates, not a recorded fact.

### 1. Root filesystem and standard image

`sudo du -sxk` (`scripts/E2/06-rootfs.sh`):

| Path | KiB |
| --- | --- |
| `/` | 2,721,532 |
| `/usr` | 1,959,064 |
| `/var` | 71,768 |
| `/etc` | 1,508 |

Standard image, read anonymously from `ghcr.io` with `curl`
(`scripts/E2/03-registry.sh`, `05-layers.sh`; no Docker, skopeo or crane here,
and no credential was used):

| Image | Built | Layers | Compressed bytes | Files | File bytes | Packages (manual) |
| --- | --- | --- | --- | --- | --- | --- |
| `:latest` = `v0.10.0` (index `sha256:43daf60a…`) | 2026-11-29T04:23Z | 8 | 697,483,113 | 31,702 | 2,044,206,883 | 227 (107) |
| `v0.7.0-alpha.6`, this image's base | 2026-10-04T06:43Z | 8 | 552,552,441 | 31,359 | 1,624,863,718 | 213 (104) |
| this sandbox | n/a | n/a | n/a | 65,269 | 2,606,525,278 | 216 (107) |

`:latest` layers are 2,087,251,968 bytes uncompressed. Each image took under
10 seconds to download here.

Difference between this root filesystem and each image
(`scripts/E2/diff_image.py`; a file counts as changed when its size or
minute-resolution mtime differs):

| | vs its real base (2026-10-04) | vs `:latest` |
| --- | --- | --- |
| Packages added here | 3 | 3 |
| Packages missing here | 0 | 14 |
| Package versions that differ | 6 | 40 |
| Files added | 34,005 (977,278,439 B) | 33,993 (977,272,412 B) |
| Files changed | 222 (8,714,354 B) | 21,770 (1,067,700,199 B) |
| Files in the image, not here | 90 (22,557 B) | 421 (418,404,072 B) |

Against the real base, the added and changed bytes are:

| Bytes | Files | What |
| --- | --- | --- |
| about 626 MB | about 26,000 | cloud CLI A, an apt package from a third-party repository |
| about 278 MB | 7,739 | cloud CLI B, from its vendor's zip installer; no package owns it |
| 10,759,337 | 6 | one `npm -g` package in the image's Node prefix (`/usr/local/share/fnm/...`), plus 3 symlinks in `/usr/local/bin` |
| 56,108,487 | 23 | `/var/lib/apt` (package lists) |
| 8,840,763 | 49 | `/var/lib/dpkg`, `/var/cache/debconf` |
| 6,146,868 | 211 | everything else but logs: 6 upgraded packages, CA certificates, logs, and files Cloudfield writes at each boot (`/etc/passwd`, `/etc/hosts`, `/etc/hostname`, `/etc/resolv.conf`, `/etc/sudoers.d/aether`) |

As an archive (`tar` of the 34,227 paths, streamed to `wc -c`, nothing
written): 1,025,955,840 bytes; `gzip -6`: 253,918,194 bytes.

### 2. Recipe candidates

| Candidate | Measured | Coverage |
| --- | --- | --- |
| (i) `dpkg-query -W` names here | 216 lines, 2,440 B (with versions 6,366 B) | whole package set |
| (i) `apt-mark showmanual` here | 107 lines, 1,116 B | |
| (i) manual packages not manual in the base | 3 names, 42 B | cloud CLI A and two helpers it needed |
| (ii) extra apt sources | 1 file, 160 B (`/etc/apt/sources.list.d/`) | the repository of cloud CLI A |
| (ii) extra keys | 1 file, 640 B (`/etc/apt/keyrings/`); `/usr/share/keyrings` holds only Ubuntu's 5 | |
| (ii) apt configuration | 1 file, 27 B: `APT::Sandbox::User "root";` | a workaround, not a preference |
| (iii) files no package owns | 30,319 files, 1,540,008,485 B; packages own 34,949 files, 1,066,508,258 B | see below |
| (iv) changed conffiles | 0 of 102 (`sudo dpkg --verify`: 3,515 lines, all `missing`, all documentation the minimized Ubuntu base leaves out) | |
| (v) global tool lists | see below | |

Unowned files by tree (`scripts/E2/unowned.py`):

| Bytes | Files | Tree | Whose |
| --- | --- | --- | --- |
| 604,637,704 | 155 | `/usr/local/rustup` | standard image |
| about 278 MB | 7,739 | cloud CLI B | member |
| 243,893,388 | 15,636 | `/usr/local/go` | standard image |
| 211,915,099 | 4,806 | `/usr/local/share` (fnm, Node) | standard image, except 10.8 MB / 6 files |
| 99,393,631 | 17 | `/usr/local/bin` | standard image, except 3 symlinks |
| 56,108,487 | 23 | `/var/lib/apt` | package manager state |
| 21,113,618 | 15 | `/usr/local/cargo` | standard image |
| 11,736,914 | 956 | `/var/lib/dpkg` | package manager state |
| 10,913,937 | 573 | `/usr/lib/python3.12` (`__pycache__`) | generated |

The member's share of the unowned files is 7,748 files and 288,750,209 bytes:
26% of the files and 19% of the bytes. A scan that reports "unowned" without
a baseline listing is three quarters false positives by file count. With the
baseline it is exact, but obtaining the baseline meant inferring the tag and
downloading 553 MB.

Global tool state (`scripts/E2/07-tools.sh`):

| Tool | Count | Lives in |
| --- | --- | --- |
| `npm ls -g` with the session's prefix (`NPM_CONFIG_PREFIX=/root/.local`, `docs/environment-home.md:19-21`) | 1, the agent's ACP adapter, which Cloudfield manages | home |
| `npm ls -g` with the image's own prefix | 1 beyond npm and corepack | image; invisible to the session's own `npm ls -g` |
| pip | `No module named pip`; system `dist-packages` 0; no `~/.local/lib/python3*` | |
| pipx | not installed | |
| `cargo install --list` | 0 | |
| rustup | 1 toolchain, 3 components, 1 target | image (standard) |
| Go | `GOBIN=/root/go/bin`: 7 binaries, 98,265,399 B | home |
| fnm | 1 Node version | image (standard) |
| `uv tool list` | 0; system Python only | |

`/var/log/apt/history.log` (26,406 B) holds the exact `apt-get` command lines
with dates, which is how the three eras above were told apart. It is the best
automatic evidence of what a member typed, and it survives a save because a
commit captures the container's whole layer
(`docs/plans/2026-09-04-member-environment-image.md:327-329`). It records only
apt.

### 3. The home

Only this home's top-level entries were measured, each with `timeout 120 du
-sxk`. None timed out. `.cache` took 80 seconds, so its files were not
counted.

| Class | Size | Notes |
| --- | --- | --- |
| Whole home | 25,090,480 KiB (23.9 GiB), 54 top-level entries, 104,701 files outside `.cache` | |
| Caches (`~/.cache`) | 14,274,924 KiB | 7.8 GB of it one Go build cache |
| Agent transcripts (`~/.claude/projects`) | 3,090,464 KiB | runtime ignore |
| SDKs and build-tool state | 4,592,368 KiB | downloaded |
| Agent programs and tools (`~/.local/share`) | 1,749,276 KiB | Cloudfield reinstalls shipped agents (`docs/environment-home.md:124-128`) |
| `~/.local/bin` | 6 entries: 4 symlinks, 2 files, 50,938,442 B | binaries; reinstall |
| `~/.local/lib` | 1 npm package, mounted from a program disk | managed |
| Scratch at the top level (archives, unpacked packages, notes) | about 420,000 KiB in 21 entries | junk |
| Credential files and directories | sizes only, never opened: agent login files, the GitHub login, shell history, cloud CLI and container tool directories, key directories | never exported |
| Configuration by allow list | 852 text files, 8,709,447 B | below |

Configuration by allow list (`scripts/E2/home_config.py`): every regular text
file under the agent directories `~/.claude`, `~/.codex`, `~/.pi`, `~/.omp`,
`~/.config/opencode` (`internal/harness/harness.go:498,529,555,591,613`) that
`cloudfield config push` would not leave out, plus a fixed dotfile list.
`cloudfield config ls` could not be run (`aether: not linked; run aether link
<host:port>, ...`), so the rules were taken from the code. Excluded patterns:

- Credential basenames in any path component, case-insensitive:
  `.credentials.json`, `credentials.json`, `credentials`, `.claude.json`,
  `auth.json`, `keychain`, `token.json`, `tokens.json`, `oauth.json`,
  `agent.db`, `agent.db-wal`, `agent.db-shm`, `*.pem`, `.env`, `.env.*`
  (`internal/profile/profile.go:53-57,590-610`), plus each agent's own names
  (`internal/harness/harness.go:499,530,556,593,614`).
- Runtime and history paths per agent (`internal/profile/scan.go:20-63`). For
  Claude Code: `projects/`, `shell-snapshots/`, `statsig/`, `todos/`,
  `file-history/`, `history.jsonl`, `daemon/`, `transcripts/`, `sessions/`,
  `session-env/`, `cache/`, `backups/`, `plugins/cache/`,
  `plugins/marketplaces/`, `plugins/synced/`, `skills/synced/`.
- Symlinks, special files, files over 64 MiB, `.aether-profile-ignore`
  (`cmd/aether/config.go:202,305-316`).
- Not applied here: the secret scanner (`internal/profile/scan.go:105-118`).
  A real export must run it.

Result:

| Set | Files | Bytes | tar | tar.gz -9 | tar.xz -6 |
| --- | --- | --- | --- | --- | --- |
| Allow list as `config push` defines it | 852 | 8,709,447 | 10,209,280 | 2,463,593 | 1,091,904 |
| Same without `~/.claude/plugins` (832 files, 7,879,778 B) and `~/.claude/telemetry` (3 files, 800,006 B) | 17 | 29,663 | 51,200 | 11,537 | 10,900 |

The archives were streamed to `wc -c` and never written. `zstd` is not
installed here, so tar.zst was not measured. Dotfiles present from the list:
`~/.gitconfig` (1,114 B), `~/.config/gh/config.yml` (1,661 B),
`~/.ssh/aether_signing.pub` (103 B); no `.bashrc` or `.profile`.

Two gaps in today's rules show up: `telemetry/` is runtime state that the
ignores do not name, and installed plugin trees outside `plugins/cache/`
dominate the set. Both are outside this research's scope to fix.

Claude Code's own memory: `~/.claude/projects/*/memory/*.md` is 86 files,
224,834 bytes, in 2 project directories (smallest 126, median 1,719, largest
42,018 bytes); 94,971 bytes as tar.gz. `~/.claude/CLAUDE.md` is absent;
`~/.claude/settings.json` is 279 bytes; member-written skills are 2 files,
14,448 bytes (the other 684 files, 12.5 MB, are under `skills/synced/`).

### 4. Replay cost

apt works in this sandbox with the workaround file above in place; without it
was not tested. As a non-root user apt printed `rm: cannot remove
'/var/cache/apt/archives/partial/*.deb': Permission denied` and continued.
Nothing was installed.

| Step | Measured |
| --- | --- |
| `apt-get update` into a scratch list directory | 34.4 MB, 3.1 s |
| `apt-get --simulate install --reinstall` of the 3 packages | 1.5 s |
| `apt-get install --reinstall --download-only` into `/tmp` | 58.1 MB, 1.6 s |
| `dpkg-deb -x` of cloud CLI A into `/tmp` | about 26,000 files, 2.8 s (unpack only; maintainer scripts not run) |
| Download of cloud CLI B's installer zip to `/dev/null` | about 80 MB, 0.6 s |
| Download of the npm package's tarball to `/dev/null` | 2,031,238 B, 2.5 s |

Total download 140.3 MB. Estimated replay on this host: under a minute, then
the save itself. A slow link or a larger recipe changes that; the 10 minute
`terminal.exec` limit is the bound that matters.

### 5. What a recipe for this environment weighs

Package delta 42 B, apt source 160 B, key 640 B (binary; about 860 B as
base64), one `npm -g` name, and two or three member-written lines for the zip
installer: about 1.2 KB. With the trimmed home configuration (11.5 KB
compressed) and Claude Code's memory files (95 KB compressed) the whole
environment part of an export is about 110 KB. Not built; the sum of the
measured parts.

## C. The candidates compared

| # | Representation | Bytes (this environment) | What a person would miss | Replay time | How it fails over time | Replay runs as | Product code |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 1 | Full saved image (`docker save`) | not measured (no Docker). At least 697 MB + 254 MB compressed; 2.6 GiB on disk | nothing outside the home | minutes to load; no network | never rots, but freezes an old base (here 8 weeks stale) and its junk (`docs/plans/2026-09-04-member-environment-image.md:327-329`) | nothing runs; the image is trusted whole, including setuid files and `/etc/sudoers.d` | Docker: `SaveImage` exists (`internal/runtime/docker_image.go:94-101`), a load and tag path does not. VM: a saved base is a raw disk, and no export to an image exists |
| 2 | File-level diff vs the standard image | 1,025,955,840 B tar; 253,918,194 B tar.gz | nothing, if the baseline is right | seconds to unpack | applied over a newer standard image it overwrites newer libraries with older ones (6 packages here) and leaves dpkg's database inconsistent | files written as root, unreviewable (34,227 paths) | new: baseline detection, tree compare for VM bases, apply. Nothing reusable |
| 3 | Reference by tag or id | about 80 B | everything, on any other server | none | gone on reset (`docs/environments.md:200-205`), on the next two saves (`docs/environments.md:112-118`), or when an operator removes it (216-225) | n/a | none; only records what `members.image` already holds |
| 4 | Detected recipe: package delta, apt sources, global tool lists | about 1.2 KB | whatever detection missed: here cloud CLI B (278 MB) has no reinstall command; hand edits outside packages | about a minute here | package names stay, versions do not; third-party repositories and keys change; needs the right baseline or it reports 14 missing and 40 changed packages | uid 1000 with passwordless sudo in the member's own environment (`docs/environments.md:35-37`), with their home and logins mounted | new: detection (dpkg, apt sources, `npm -g` under both prefixes, baseline lookup). Replay reuses `ExecTerminal` and `SaveEnvironment` |
| 5 | Home configuration by allow list | 8.7 MB as defined today; 29,663 B trimmed (11.5 KB tar.gz) | logins (by design), caches, SDKs, binaries in `~/.local/bin` and `~/go/bin`, transcripts, shell history | none; files are written | paths an agent renames; settings that name tools the recipe did not install | nothing runs at import, but hooks, MCP servers and skills in it run later as the member | reuse `walkConfig`, `configPolicyReason` (`cmd/aether/config.go:305-330`), `ConfigIgnores`, `ScanFiles` (`internal/profile/scan.go:83-118`), and the server's config write path behind `config push` |
| 6 | Member-authored setup script, stored and replayed | whatever the member writes; 64 KiB is the existing cap for the workspace script (`internal/protocol/environment.go:12`) | only what the member did not write down | same as 4 | `curl | sh` installers change; the member fixes the script, as with a Dockerfile | same as 4. The member wrote it, or reads it before importing | smallest: one stored text per member, `ExecTerminal` (`internal/scheduler/terminal_exec.go:46-66`), `SaveEnvironment` (`internal/scheduler/environment_save.go:32-105`) |

### How reliable is automatic detection?

Measured here, with one member and three installs:

- **Packages:** exact with the right baseline (3 of 3), wrong with any other
  (14 false "missing", 40 false "changed" against `:latest`). The baseline is
  not recorded anywhere. `apt-mark showmanual` alone lists 107 packages, 104
  of them the base's.
- **Third-party apt source and key:** detected (1 of 1), 800 bytes.
- **Files outside packages:** 30,319 unowned files, 74% of them the standard
  image's own. With the baseline listing the member's 7,748 are found
  exactly, but only as paths. For the npm package a second `npm ls -g` under
  the image's prefix gives a name; for the zip-installed tool nothing does.
- **Changed configuration under `/etc`:** 0 conffiles changed. The 24
  `/etc` files outside `/etc/ssl/certs` that differ are the apt source, key
  and configuration, the certificate list, account files (`passwd`, `group`,
  `shadow`, `subuid` and their backups) and files Cloudfield itself writes at
  boot.

So detection gives a correct draft for apt and a list of "trees I cannot
explain" for the rest. It cannot be the export by itself: one of three tools
here, 278 MB, would silently not come back.

### Recommendation

Combine 6, 4 as a draft, and 5:

1. **The environment in an export is a setup script the member owns**
   (candidate 6): readable, a few hundred bytes to a few kilobytes, replayed
   with the existing exec and save over whatever standard image the target
   server has. That also ends the stale base: this member's image would move
   from the 2026-10-04 base to the current one.
2. **Cloudfield offers a generated draft** (candidate 4) the member edits:
   package delta when the baseline is known, extra apt sources and keys,
   `npm -g` names from both prefixes, and each unexplained tree as a comment
   with its path and size. Recording the standard image reference at save time
   (one more label beside `aether.previous-image`) would make the baseline a
   fact; that is a product change for the design to decide.
3. **Home configuration by allow list** (candidate 5), with the `config push`
   exclusions and the secret scanner, and with vendored plugin trees and
   telemetry left out so it stays in the tens of kilobytes.
4. **Record the saved image's tag** (candidate 3) as information only.

Deliberately lost: the saved image itself and exact package versions; any
file outside the home that the script does not recreate; caches (14.6 GB
here), SDKs and build-tool state (4.6 GB), binaries in `~/.local/bin` and
`~/go/bin`, agent programs, transcripts (3.1 GB), shell history; every login,
token and key.

Security of replay: the script runs as the importing member in their own
environment, where `sudo` needs no password and the home with their GitHub
login and agent logins is mounted, and the environment terminal is not behind
egress control (`docs/environments.md:739-741`). A script from another person
can therefore read and send those logins. Import must show the script and
have the member start it; an admin importing for a member runs it with that
member's logins, which the design must rule on.

## Not measured, not verified

- `docker save` size and `docker history` / `docker diff` output: no Docker in
  this sandbox, and the server's Docker was not touched.
- tar.zst sizes: `zstd` is not installed.
- A real install or a real save: simulation and downloads only.
- apt without the `APT::Sandbox::User` workaround.
- How long third-party repositories keep old package versions.
- The secret scanner's verdict on the allow-listed files.
- Other members' environments: one member, one saved image. The shape (a few
  installs by three different routes) may not generalize.
- Whether the base tag is `v0.7.0-alpha.6` or an earlier tag with the same
  build date: 14 release tags share it (5 at 553,417,249 compressed bytes, 9
  at 552,552,441).

## Commands

Scripts are in `scripts/E2/`. Those that name the member's tools or paths
stayed in `/tmp` and are described above.

```sh
sh scripts/E2/03-registry.sh /tmp/e2-registry latest      # manifest, layers, config
sh scripts/E2/04-tag-dates.sh /tmp/e2-registry            # build date per release tag
sh scripts/E2/05-layers.sh /tmp/e2-registry <tag>         # layer listing, dpkg status
sh scripts/E2/06-rootfs.sh /tmp/e2-out                    # du, package lists, unowned, dpkg --verify
sudo python3 -I scripts/E2/diff_image.py /tmp/e2-registry/listing-<tag>.txt /tmp/e2-registry/dpkg-<tag> <label>
sh scripts/E2/07-tools.sh                                 # global tool state
python3 -I scripts/E2/home_config.py /root /tmp/e2-out/allow-files.bin
sh scripts/E2/09-compress.sh /tmp/e2-out/allow-files.bin  # streams, writes no archive
```

The scratch data under `/tmp` (layers, downloaded packages, file lists) was
deleted after the run.
