# Edge: migrations for the remaining `aether` names

Group `edge`. Sources: `inventory/edge.json` (54 records), `inventory/edge.gaps.json`
(7 missed records, 4 wrong claims), and what `release-history.json`,
`installed-system.json` and `coverage.json` say about the same names. Every
file:line below was read on `main` at `204dfacdd`; older behaviour was read
with `git show <tag>:<path>`. Nothing was run against a live host.

## Who meets these names

- **A self-hosting edge operator.** Two install routes, both in
  `docs/edge.md`: the **Compose route** (`packaging/edge/compose.yaml` in
  `/opt/aether-edge`, kept current by `aether-edge-update`, a copy of
  `scripts/edge-update.sh`) and the **systemd route** (the release binary at
  `/usr/local/bin/aether-edge`, `aether-edge.service`, updated by hand). A
  `docker run` example is a third, hand-managed variant of the Compose route.
- **The hosted edge the project runs** (`edge.cloudfield.ai`). It "follows
  `stable`, like any host left on the default" (`docs/edge.md:2094-2095`).
  Every change on its host waits for the owner.
- **Members and servers** never see an edge host name. They meet the edge's
  wire names only through a failure text, and its hostnames.

## Facts every design below relies on

1. **Installed updater copies never refresh.** An operator copies
   `scripts/edge-update.sh` "at the release tag you install"
   (`docs/edge.md:2099-2104`). The copy hard-codes `image=ghcr.io/3xdevops/aether-edge`,
   `service=aether-edge` and `backups=/var/lib/aether-edge/backups`
   (`scripts/edge-update.sh:18-20`, the same at `v0.8.7-beta.14`, `v0.8.7`,
   `v0.9.0`, `v0.10.0`). It runs `docker exec "$service" aether-edge ...`
   (`:330,339,345,568`) and `docker run ... "$image@$d" <subcommand>` through
   the image's `ENTRYPOINT` (`:211,229,272,281,647,687`). It runs these against
   **the running image, the new one, and the previous one on rollback**. So
   every new image must answer `aether-edge` by name inside the container,
   and the updater must keep calling `aether-edge`, because rollback targets
   are images that only have that name.
2. **The installed updater reads one stderr line by prefix.**
   `grep -q '^aether-edge: the running release: saved '` (`scripts/edge-update.sh:285`;
   `:275` at `v0.8.7`) prints a hint to delete a kept manifest that no longer
   verifies. A new prefix loses only that hint; `release-check` still fails and
   names the file.
3. **The data path inside the container is a contract.** Every published
   image has `VOLUME /var/lib/aether-edge` and defaults `--data` to it
   (`images/edge/Dockerfile:49`, `cmd/aether-edge/options.go:457-463`; the same
   default at `v0.5.2-alpha.4` and `v0.8.7-beta.14`). Every installed updater
   binds the host data there for `schema`, `backup` and `restore` with no
   `--data` (`scripts/edge-update.sh:201,211`) and records backup paths under it
   in its state file (`:567,668`).
4. **A missing or empty data directory makes a new edge identity.** The edge
   creates `edge_key` when the file is missing and `edge.db` holds no accounts
   or servers (`internal/edge/service/key.go:30-41`). In a half-moved data
   directory that is a silent new identity: every enrolled server then refuses
   the edge (`edge key changed`, `internal/edge/agent/agent.go:289`).
5. **The edge restarts on every update anyway.** An update is
   `docker compose up -d --wait` with a new digest (`scripts/edge-update.sh:448`).
   SIGTERM drains every server and closes within 20 seconds
   (`packaging/systemd/aether-edge.service`, comment above `TimeoutStopSec`).
   Relayed connections end at a restart (`docs/edge.md:613`); sessions on the
   servers keep running and clients dial again. A rename that costs one extra
   restart costs what a daily update costs.
6. **The release manifest does not tie the edge to an image path.**
   `release-check` compares digests only (`cmd/aether-edge/releasecheck.go:91,101`).
   `ImageRelease.Validate`, which checks `edge.image == EdgeImage` and the
   `images` key `aether-edge`, runs only when CI generates a manifest
   (`internal/selfupdate/cmd/release-manifest/main.go:145`), never in an installed
   binary. The collector's claim that installed binaries validate the
   `aether-edge` key is wrong.
7. **Release-check can hold an update for a manual step.** `packaging/edge/upgrade.json`
   carries `manual_steps`; a blocking one makes the updater exit 3 until the
   operator runs `aether-edge-update --manual-steps-done`
   (`scripts/edge-update.sh:614-637`). Changing `images/edge/Dockerfile`,
   `packaging/edge/aether-edge.env.example` or `packaging/systemd/aether-edge.service`
   changes their recorded hashes (`internal/edge/cmd/release-edge/main.go:27-31`),
   which forces the release to decide whether a step is needed. This is the one
   channel the project has to every auto-updated edge host.
8. **No test runs an old installed updater against a new image.**
   `TestEdgeUpgrade` (`make test-edge-upgrade`, `internal/edge/edgetest/upgrade_test.go`)
   builds the starting release in a worktree but runs **this tree's**
   `scripts/edge-update.sh` (`upgrade_test.go:590`) and this tree's
   `packaging/edge/compose.yaml` (`:348`). Every design below adds that case.
9. Server-side suites do not cover the edge: `AETHER_UPGRADE_FROM`
   (`internal/server/upgrade_release_integration_test.go`) and
   `AETHER_RESTART_FULL` (`internal/server/restart_integration_test.go`) update a
   server. They matter here only for the wire names, which this design leaves.

Release words used below: **N** is the first release that carries a step-1
pull request. **Step 2** ships once N is in a stable release. Stable today is
`v0.10.0`.

## Pull requests

Each pull request is counted once, under the row that owns it.

| PR | Step | What |
| --- | --- | --- |
| E1 | 1 | Image ships `/usr/local/bin/cloudfield-edge` and `/usr/local/bin/aether-edge`; `ENTRYPOINT` and `HEALTHCHECK` name `cloudfield-edge`; the binary names itself from `argv[0]` in usage, `version`, stderr and log prefixes; release builds both names |
| E2 | 1 | Releases publish `cloudfield-edge-linux-<arch>` beside `aether-edge-linux-<arch>` |
| E3 | 1 | `/metrics` writes every `aether_edge_*` series also as `cloudfield_edge_*`; docs name the new ones |
| E4 | 1 | `edge-update.sh`: both host layouts, both digest spellings, image path from the Compose file, both locks, adopting the old state directory, both stderr prefixes, a rollback guard for `CLOUDFIELD_EDGE_*` names |
| E5 | 1 | The edge refuses to create a new identity when the other data directory holds one; new keys get the comment `cloudfield edge`; new unit files under the new names (not yet documented) |
| E6 | 1 | `GET /v1/edge` answers without `Aether-Edge-Version` |
| E7 | 1 | Image published, attested, promoted and pruned at `ghcr.io/3xdevops/cloudfield-edge` as well; the manifest's `edge.image` names it |
| E8 | 1 | Backfill: copy every retained release digest and its attestations to the new path (a script the owner runs once) |
| E9 | 1 | Examples, errors and docs write `CLOUDFIELD_EDGE_*` and `CLOUDFIELD_EDGE_UPDATE_*` |
| E10 | 2 | Docs, packaging file names, nginx example, compose example and install steps switch to the new names; migration sections; a non-blocking manual step pointing at them; `scripts/public-audit.sh` extended to `packaging/systemd` and `images/edge` |
| E11 | later | Stop writing `aether_edge_*`, with a blocking manual step |
| E12 | any | Copy sweep of the 136 leftover lines (no migration) |

Total: 11 pull requests with a migration, plus the copy sweep. E7 and E8
touch release workflows; building them is ordinary work, running E8 and the
first promotion to the new path is the owner's.

---

## A1. The edge command `aether-edge`

Members: the binary name in the image (`images/edge/Dockerfile:34,44,51-52`),
on systemd hosts (`/usr/local/bin/aether-edge`, `docs/edge.md:1024,2041`), its
usage text (`cmd/aether-edge/main.go:91-95`), the stderr prefix `aether-edge:`
(`main.go:66,78,85`, `admin.go:92`), the log prefix `aether-edge: serving`
and others (`main.go:190-259`, `relay.go:180`), the `version` line
(`data.go:46`), the flag-set names in usage errors, and the hints that print
`sudo -u aether-edge aether-edge servers list` (`owner_unix.go:24`) and
`docker exec <container> aether-edge servers list` (`admin.go:152`).
Class **a**: the operator types it (`docs/edge.md:1726,2008-2009,2309-2319`) and
reads it on every error and in `journalctl -u aether-edge`.

Migration:

1. **Both names.** From E1 every image has both names in `/usr/local/bin`,
   one a symlink made in the build stage and copied as part of a directory, so
   distroless needs no shell. `ENTRYPOINT` and `HEALTHCHECK` name
   `cloudfield-edge`. The binary prints the name it was started as, so
   `docker exec <c> aether-edge ...` still says `aether-edge:` and an
   untouched host's journal is unchanged until its operator changes the unit.
   Docs write `cloudfield-edge` from E10. The old name is never removed from
   the image: every installed updater and every rollback target needs it
   (fact 1). On systemd hosts the real file stays `/usr/local/bin/aether-edge`
   and `cloudfield-edge` is a link to it, as for `aether-server` (plan,
   decision 3): an operator who downgrades by following an old tag's docs
   (`sudo install ... /usr/local/bin/aether-edge`) replaces the real file and
   the link follows. With the real file under the new name that install
   would replace the link with a file and leave the unit running the newer
   binary, a downgrade that silently did not happen.
2. **Update on a live edge.** Compose route: the updater switches the digest
   as on any day (fact 5). The container now shows `cloudfield-edge serve` in
   `docker ps`. An installed old updater keeps working: its `docker exec ...
   aether-edge` finds the second name, its `docker run` goes through the new
   `ENTRYPOINT`. Systemd route: nothing changes until the operator installs
   the new binary and link.
3. **Downgrade and rollback.** `aether-edge-update --rollback` and the
   automatic rollback run the previous image, which has only `aether-edge`;
   the updater always calls `aether-edge` inside containers (E4 keeps that,
   with a comment saying why). The old image's `HEALTHCHECK` is its own.
4. **Half-finished.** Nothing on a host moves: an image has both names or is
   an old image. On a systemd host, a missing link means only that
   `cloudfield-edge` is not found; `sudo ln -s aether-edge /usr/local/bin/cloudfield-edge`
   finishes it.
5. **By hand.** Systemd route only, once per host, after installing a release
   at N or later:
   `sudo ln -sf aether-edge /usr/local/bin/cloudfield-edge`.
6. **Hard-coded old name.** Cron backups (`docker exec aether-edge aether-edge backup -`,
   `docs/edge.md:2009`), aliases and monitoring that exec the binary keep
   working: the second name covers them. Log rules that match the prefix
   `aether-edge:` keep matching on hosts whose unit or exec still uses the old
   name, and stop matching in `docker logs` once the image's entrypoint is the
   new name. That is the one visible break; the release note says it.
   An installed updater loses the hint of fact 2 when the running image is N
   or later.
7. **Tests.** `scripts/edge-image-smoke.sh` (run by `release-build.yml:377` and
   `edge-image.yml:76`): both names run `version --json` and `healthcheck`, and
   the symlink survived the copy (not known today whether BuildKit keeps it; if
   not, E1 copies the file twice). `TestEdgeUpgrade`: add a pass that updates
   with the **starting release's** `scripts/edge-update.sh` from its worktree
   to this tree's image, and rolls back with it (fact 8).
   `scripts/edge-update-test.sh` (`make test-scripts`): the hint fires on
   both prefixes.
8. **Cost and risk.** 1 PR (E1). **Medium**: a move with a fallback that is
   kept forever.
9. **Moves with** A2 (asset name), A6 (unit `ExecStart`), A11 (key comment, in E5).
10. **Release step 2.** E1 ships first; docs switch in E10 once N is stable,
    so a doc reader on an older edge is not told a name their image lacks.
11. **Release note:** "The edge command is now `cloudfield-edge`; `aether-edge`
    stays as a second name in every image. Logs from the container say
    `cloudfield-edge:`."

## A2. Release files `aether-edge-linux-<arch>`

Class **a**: the release page and the install commands
(`docs/edge.md:1021-1024,2041`). No program reads them by name: no Go code
and no script in the repository downloads an `aether-edge-` asset (`git grep`
over `cmd`, `internal`, `scripts`); the updater moves images, not files. So
decision 6's reason ("an old updater cannot learn new names") does not apply
to these two files.

1. **Both names.** From E2 each release publishes
   `cloudfield-edge-linux-amd64` and `-arm64` beside the old two, the same
   bytes, both in `checksums.txt` and the manifest's asset list (extra assets
   are harmless to every reader, `internal/selfupdate/manifest.go:307-313`).
   Docs name the new file from E10. Old tags keep their files forever.
   When the old name stops being published is the owner's (below).
2. **Live update.** Nothing runs differently; the systemd route has no
   updater.
3. **Downgrade.** An old tag has only the old name; its own docs say so.
4. **Half-finished.** A release missing one name fails
   `release-build.yml`'s "Require all fifteen release assets" step, which E2
   extends to seventeen.
5. **By hand.** Nothing.
6. **Hard-coded.** A provisioning script that downloads
   `<tag>/aether-edge-linux-<arch>` keeps working while the old name is
   published, and breaks at the first tag without it.
7. **Tests.** The asset-list step in `release-build.yml`; no host test needed.
8. **Cost and risk.** 1 PR (E2). **Low**.
9. **Moves with** A1.
10. **Release step 1.**
11. **Release note:** "Releases also publish the edge as
    `cloudfield-edge-linux-<arch>`."

**Owner decision.** How long the old two files are published. Options: (a)
until the owner names a date, as for `onaether.dev` (pick: two files per
release costs only their upload and checksum time); (b) for two stable
releases, then dropped with a release-note line; (c) never published under
the new name (decision 6 as written). This overlaps group `releases-updater`,
which owns the other thirteen release files.

## A3. The image path `ghcr.io/3xdevops/aether-edge`

Members: the path (`scripts/edge-update.sh:18`, `packaging/edge/compose.yaml:10`,
`compose.relay.yaml:10`, `internal/selfupdate/manifest.go:126`,
`.github/workflows/release-build.yml:349,427-463,502-552`,
`promote-edge.yml:47`, `scripts/nightly-prune.sh:30`), the label
`org.opencontainers.image.title=aether-edge` (`Dockerfile:40`,
`release-build.yml:353`), the `edge.image` field `release-check` prints
(`releasecheck.go:168`). Class **a**: `docker ps`, `docker images`, the
operator's `compose.yaml`, the package page. Other people's installed
software reads it: every installed updater pulls `$image:$channel` and
`$image@<digest>` from this exact path (fact 1), forever.

1. **Both paths.** From E7 every release pushes the same index to both paths
   (same bytes, same digest), attests it at both subject names, and
   `promote-edge.yml` moves the channel tag and writes the promotion
   attestation at both; `nightly-prune.sh` prunes both. E8 copies every
   retained release digest and its attestations to the new path once
   (`crane copy`, `cosign copy`), so a rollback target exists there.
   E4 makes the updater take the path from the operator's Compose file
   (`.services[$service].image` up to `@`) instead of a constant, and verify
   promotions at that path. The new compose example names the new path
   (E10). The old path keeps receiving every release and promotion for as
   long as an installed updater may pull it: there is no way to learn that
   none is left, so that is until the owner names a date.
2. **Live update.** An untouched host keeps pulling the old path; same
   digest, same container. A host whose operator switched `compose.yaml`
   (only with an updater from N, see A4) pulls the new path.
3. **Downgrade and rollback.** The previous digest must exist at the path
   the Compose file names. E8 puts every retained digest there; a digest
   older than the retained ones is not pullable at the new path, and the
   updater fails the rollback with `docker pull ... failed` before changing
   anything (`scripts/edge-update.sh:296`, the same `die` path). The release
   note says: switch the Compose file's image line only while the previous
   release is one E8 copied.
4. **Half-finished.** A release pushed to one path only: E7 makes the push
   and attest jobs one job per path in the same workflow run, and
   `release-build.yml` already refuses to publish with a failed job
   (`needs:` list at `:1005`). A promotion that moved one tag only:
   `promote-edge.yml` checks both tags at the end and fails the run; rerun it.
5. **By hand.** The owner runs E8 once and confirms the new package is
   public and linked to the repository (the workflow already warns for the
   old one, `release-build.yml:552`).
6. **Hard-coded.** Registry mirrors, allow-lists, Watchtower-style updaters
   and Kubernetes manifests that name the old path keep working while it is
   published.
7. **Tests.** `TestEdgeUpgrade` pushes to a local registry
   (`upgrade_test.go:158,472`): add a second repository in that registry and
   a pass with the Compose file naming it. `scripts/edge-attestation-test.sh`
   and `scripts/edge-update-test.sh` with stubbed `cosign` (`testdata/upgrade/cosign`):
   verification at either path.
8. **Cost and risk.** 2 PRs (E7, E8). **High**: every promotion does twice the
   registry work forever, and other people's installed updaters must keep
   finding the old path.
9. **Moves with** A4 (the updater must read the path from the Compose file
   before any Compose file names the new one).
10. **Release step 3.** E7 and E8 ship at N; the compose example switches in
    E10, after N is stable, and hosts switch by hand after that.
11. **Release note:** "The edge image is also published as
    `ghcr.io/3xdevops/cloudfield-edge`; the old path keeps receiving every
    release."

**Owner decision.** Options: (a) dual publication with no end date (pick:
the only way `docker ps` stops showing `aether-edge` on hosts that switch,
without stranding hosts that do not); (b) leave the path, so every edge host
shows `aether-edge` in `docker ps` forever, at no cost. Rejected: moving to
the new path only, which strands every installed updater on its last
release with no message, since `docker pull $image:$channel` keeps
succeeding on a tag that no longer moves.

## A4. The Compose host layout

Members: the Compose service and `container_name` `aether-edge`
(`packaging/edge/compose.yaml:9,11`, `compose.relay.yaml:9,11`), the
directory `/opt/aether-edge` and with it the Compose project name
(`scripts/edge-update.sh:86`, `docs/edge.md:1624,2108`), the `.env` line
`AETHER_EDGE_DIGEST` with no twin (`scripts/edge-update.sh:189,191,440,443`,
`compose.yaml:10`), the Traefik router and service `aether-edge`
(`compose.yaml:50-53`), and in the `docker run` example the container name,
the volume `aether-edge-data` and the upstream `http://aether-edge:8443`
(`docs/edge.md:1064-1078`). Class **a**: `docker ps`, `cd /opt/aether-edge`,
the Traefik dashboard, `sudoedit .env`.

1. **Both layouts.** E4 makes the updater find the layout instead of
   assuming it: the Compose directory is `/opt/cloudfield-edge` when it
   exists, else `/opt/aether-edge` (the existing settings
   `CLOUDFIELD_EDGE_UPDATE_COMPOSE_DIR` and `_DIGEST_FILE` still win); the
   service is `cloudfield-edge` when the Compose file has one, else
   `aether-edge`; the digest line is read as `CLOUDFIELD_EDGE_DIGEST=` or
   `AETHER_EDGE_DIGEST=` and written back in the spelling the file already
   has (both when both are there). New installs get the new layout from E10.
   Existing hosts keep the old layout forever unless their operator moves it
   (step 5). The updater reads both for as long as it exists.
2. **Live update.** None of this changes on an update: the layout is the
   operator's file. Moving it is one planned restart (fact 5) that the
   operator chooses the time of.
3. **Downgrade and rollback.** The images do not care about the container or
   directory name. The updater on the host must be N or later once the
   layout moved: an older copy hard-codes `service=aether-edge` and stops
   with `docker compose config` errors, changing nothing. An old copy
   reinstalled by mistake is refused loudly, never silently.
4. **Half-finished.** The move stops the container first, so a power loss
   leaves either the old directory with a stopped container (`docker compose up -d --wait aether-edge`
   in `/opt/aether-edge` brings it back) or the new directory before
   `up` (run the last step). Data stays in `./data` inside whichever
   directory exists, so no step can leave the edge without its key.
5. **By hand** (after installing the updater from N, see A5), on the edge
   host:

   ```sh
   sudo systemctl stop aether-edge-update.timer
   systemctl is-active aether-edge-update.service   # wait until: inactive
   cd /opt/aether-edge && sudo docker compose stop aether-edge && sudo docker compose rm -f aether-edge
   cd / && sudo mv /opt/aether-edge /opt/cloudfield-edge && cd /opt/cloudfield-edge
   sudo sed -i 's/^AETHER_EDGE_DIGEST=/CLOUDFIELD_EDGE_DIGEST=/' .env
   sudoedit compose.yaml   # service and container_name cloudfield-edge; ${CLOUDFIELD_EDGE_DIGEST:?...}; traefik.http.routers.cloudfield-edge.* and services.cloudfield-edge.*
   sudo docker compose up -d --wait cloudfield-edge
   sudo cloudfield-edge-update --check
   sudo systemctl start cloudfield-edge-update.timer   # or aether-edge-update.timer if A5 is not done yet
   ```

   To also switch the image path (A3), change the `image:` line too and
   first `sudo docker pull ghcr.io/3xdevops/cloudfield-edge@<digest>` with the
   digest in `.env`; `pull_policy: never` refuses to start an image that is
   not present under that name (`compose.yaml:12`).
   A `docker run` host: `docker rm -f aether-edge`, then the new
   `docker run --name cloudfield-edge --network-alias aether-edge ...` keeps a
   proxy that dials `http://aether-edge:8443` working until it is edited.
   The volume `aether-edge-data` keeps its name: a Docker volume cannot be
   renamed in place, and copying the edge's key and database for a name is
   not worth the risk. New installs use `cloudfield-edge-data` (E10).
6. **Hard-coded.** Traefik middlewares that reference `aether-edge@docker`,
   proxies that dial `aether-edge:8443`, log shippers and uptime checks that
   filter on the container name, cron lines with `docker exec aether-edge`:
   all keep working on an unmoved host, and the operator edits them during
   the move. Nothing aliases a Compose container name except
   `--network-alias`/`aliases:` for DNS.
7. **Tests.** `scripts/edge-update-test.sh`: each layout, each digest
   spelling, a file with both. `TestEdgeUpgrade`: run once with the old
   layout and once with the new one (`upgrade_test.go:344-356` writes the
   Compose file; it gains a variant).
8. **Cost and risk.** 1 PR (E10, the docs and packaging switch shared by
   A1-A9; the updater change is E4 under A5). **Medium**.
9. **Moves with** A5 (same script), A3 (the image line), A9 (packaging).
10. **Release step 2.** Docs show the new layout only after N is stable;
    existing hosts move whenever their operator wants.
11. **Release note:** "New edges install to `/opt/cloudfield-edge` with the
    service `cloudfield-edge`; existing edges keep working as they are, and
    docs/edge.md shows how to move."

**Owner decision.** How existing hosts move. Options: (a) documented steps,
opt-in (pick: the Compose file, proxy and monitoring are the operator's and
differ per host; a script cannot edit them safely); (b) an updater mode that
rewrites the Compose file; (c) no move offered, new names for new installs
only, so `docker ps` on every existing host says `aether-edge`.

## A5. The updater's own names

Members: the command `aether-edge-update` at `/usr/local/sbin/aether-edge-update`,
its usage text (`scripts/edge-update.sh:8-11,37-39`), the units
`aether-edge-update.service`, `.timer`, `aether-edge-update-recover.service`
(`packaging/systemd/`), the config `/etc/aether-edge-update.env`
(`edge-update.sh:76`), the state directory `/var/lib/aether-edge-update`
(`:84`, the unit's `StateDirectory=`), its timer drop-in
`/etc/systemd/system/aether-edge-update.timer.d/` (`docs/edge.md:2162-2163`),
and the in-container mount point `/run/aether-edge-update/releases`
(`:280-283`). Class **a**: `sudo aether-edge-update --rollback`,
`journalctl -u aether-edge-update`, `systemctl list-timers`, recovery steps
that delete `/var/lib/aether-edge-update/state` (`docs/edge.md:2209-2212`).
The collector called the state directory b; the recovery docs make it a.

1. **Both names.** E4: the script's defaults become the new names with the
   old as fallback: config `/etc/cloudfield-edge-update.env` if it exists,
   else the old file; state `/var/lib/cloudfield-edge-update` if it holds
   state, else the old directory. When both state directories exist the
   script takes **both** lock files before anything else, so an old timer and
   a new timer left enabled together can never run two updates at once (an
   old copy takes only the old lock, which the new one also holds). When the
   new directory has no `state`, `current`, `previous` or `failed` and the old
   one does, the script moves them, with `releases/`, `from.json` and
   `to.json`, under both locks, one `mv` per file, but only when the old
   `state` is `idle`, `held` or absent. In `switching`, `rolling-back` or
   `broken` it stops with: `the old state directory /var/lib/aether-edge-update
   is in state <s>; finish it first: sudo CLOUDFIELD_EDGE_UPDATE_STATE=/var/lib/aether-edge-update cloudfield-edge-update --recover`.
   The mount point inside the helper container is renamed freely: it is
   passed as a flag to `release-check`, which every image takes at any path.
   New unit files `cloudfield-edge-update.service`, `.timer`,
   `cloudfield-edge-update-recover.service` ship in E5 with
   `StateDirectory=cloudfield-edge-update`; the docs install them from E10.
   The old command name stays as a symlink to the new file on every host
   that moves, so old units, cron lines and `sudo aether-edge-update --check`
   keep working.
2. **Live update.** The updater is not the edge; replacing it touches no
   running container. A run that is in progress keeps the file it started
   with (the shell has it open).
3. **Downgrade and rollback.** `--rollback` reads `previous` from whichever
   directory holds the state. An operator who reinstalls an old copy after
   moving gets an old copy that reads only the old directory, which now has
   no state: it acts as on a fresh host (no `previous`, so `--rollback` says
   `no previous release recorded`), changing nothing.
4. **Half-finished.** A power loss mid-adoption leaves some files in each
   directory; the next run sees state in the new directory, and the remaining
   old files (`failed`, kept manifests) are adopted on the next run because
   the check is per file name, not per directory. A switch interrupted by
   the reboot is recovered by whichever recover unit is enabled, since the
   script finds the state where it is.
5. **By hand** (on the edge host, after installing the script from N):

   ```sh
   src=https://raw.githubusercontent.com/3xDevOps/cloudfield/<release-tag>
   curl -fsSL -o edge-update.sh "$src/scripts/edge-update.sh"
   sudo install -m 0755 edge-update.sh /usr/local/sbin/cloudfield-edge-update
   sudo ln -sf cloudfield-edge-update /usr/local/sbin/aether-edge-update
   sudo cloudfield-edge-update --check
   ```

   That alone keeps the old units and file names working. To move the names:

   ```sh
   sudo systemctl disable --now aether-edge-update.timer aether-edge-update-recover.service
   systemctl is-active aether-edge-update.service   # wait until: inactive
   sudo rm /etc/systemd/system/aether-edge-update.service /etc/systemd/system/aether-edge-update.timer /etc/systemd/system/aether-edge-update-recover.service
   [ ! -d /etc/systemd/system/aether-edge-update.timer.d ] || sudo mv /etc/systemd/system/aether-edge-update.timer.d /etc/systemd/system/cloudfield-edge-update.timer.d
   sudo mv /etc/aether-edge-update.env /etc/cloudfield-edge-update.env
   for u in cloudfield-edge-update.service cloudfield-edge-update.timer cloudfield-edge-update-recover.service; do sudo curl -fsSL -o /etc/systemd/system/$u "$src/packaging/systemd/$u"; done
   sudo systemctl daemon-reload
   sudo systemctl enable --now cloudfield-edge-update.timer cloudfield-edge-update-recover.service
   sudo cloudfield-edge-update --check   # adopts /var/lib/aether-edge-update
   ```

6. **Hard-coded.** `OnFailure=` drop-ins on `aether-edge-update.service`
   (the unit's own comment invites them, `packaging/systemd/aether-edge-update.service:6-7`)
   do not follow a renamed unit; the operator moves the `.d` directory. The
   symlink covers cron and Ansible lines that call the old path. Monitoring
   on `systemctl is-failed aether-edge-update` stops seeing runs once the
   units are renamed. Not known: whether systemd reads drop-ins named after an
   alias; the steps move the directory instead of relying on it.
7. **Tests.** `scripts/edge-update-test.sh`: two state directories, both
   locks held, adoption in each allowed state, refusal in `switching`,
   `rolling-back` and `broken`, a partial adoption finished by the next run.
   `TestEdgeUpgrade`: a pass that starts with the starting release's updater
   and state, installs this tree's under the new names, and rolls back.
8. **Cost and risk.** 1 PR (E4; its unit files ride in E5). **High**: it
   moves the state a rollback depends on, on other people's hosts.
9. **Moves with** A4.
10. **Release step 2.** E4 at N; docs and unit names switch in E10.
11. **Release note:** "The edge updater is now `cloudfield-edge-update`; an
    updater from this release also runs under its old name and picks up the
    old state directory by itself."

## A6. The systemd host layout

Members: `aether-edge.service` (`packaging/systemd/aether-edge.service`), its
user and group `aether-edge` (`:23-24`, `docs/edge.md:1028`), `/etc/aether-edge/`
with `aether-edge.env` and `github-client-secret` (`:12,20`), the host data
directory `/var/lib/aether-edge` (`StateDirectory=aether-edge`, `:32`), the
credentials directory `/run/credentials/aether-edge.service/` that an
operator writes into `AETHER_EDGE_ORIGIN_PAIRS` (`docs/edge.md:1185`), drop-ins
from `sudo systemctl edit aether-edge` (`docs/edge.md:1001-1002,1195-1199`), and
the docs-only backup directory `/var/backups/aether-edge` (`docs/edge.md:2007-2008`).
Class **a**: `systemctl status aether-edge`, `ls -l /var/lib/aether-edge`,
`sudoedit /etc/aether-edge/aether-edge.env`.

1. **Both names.** E5 ships `cloudfield-edge.service`: `ExecStart=/usr/local/bin/cloudfield-edge serve`,
   `EnvironmentFile=/etc/cloudfield-edge/cloudfield-edge.env`,
   `User=`/`Group=cloudfield-edge`, `StateDirectory=cloudfield-edge`,
   `Environment=AETHER_EDGE_DATA=/var/lib/cloudfield-edge` under the old
   variable name, because every release's binary reads that name and
   defaults to `/var/lib/aether-edge` otherwise (fact 3), and
   `[Install] Alias=aether-edge.service`, so `systemctl restart aether-edge`
   in old docs and runbooks reaches the new unit. The binary's own default
   never changes. E5 also makes `serve` refuse to create a new identity in a
   data directory when the other of `/var/lib/aether-edge` and
   `/var/lib/cloudfield-edge` holds an `edge_key`, naming both paths: that
   closes fact 4 for any half-finished move. New installs get the new
   layout (E10). Existing hosts keep the old one until moved, forever if the
   operator never moves.
2. **Live update.** Nothing changes until the operator moves. The move is one
   stop and start.
3. **Downgrade.** After a move, an old tag's steps (`sudo install ... /usr/local/bin/aether-edge`,
   `sudo systemctl restart aether-edge`) reach the new unit through the alias
   and the real file (A1); the old binary reads `AETHER_EDGE_DATA` and finds
   the moved data. A binary before `v0.8.7` reads only `AETHER_EDGE_*`: keep
   the env file's names as `AETHER_EDGE_*` while such a downgrade is possible
   (A7).
4. **Half-finished.** The steps remove the old unit file before moving any
   data, so nothing can start the old unit and let `StateDirectory=`
   create an empty `/var/lib/aether-edge`. Any stop in between leaves the
   edge stopped and says so in `systemctl status`; running the remaining
   steps finishes it. Undo: the same steps backwards with the backup made in
   step one. If a binary at N or later is started against an empty directory
   while the other holds the key, it refuses (E5).
5. **By hand** (on the edge host, binary at N or later):

   ```sh
   sudo -u aether-edge aether-edge backup /var/lib/aether-edge/backups/
   sudo systemctl disable --now aether-edge
   sudo mv /etc/systemd/system/aether-edge.service /root/aether-edge.service.orig
   [ ! -d /etc/systemd/system/aether-edge.service.d ] || sudo mv /etc/systemd/system/aether-edge.service.d /etc/systemd/system/cloudfield-edge.service.d
   sudo mv /var/lib/aether-edge /var/lib/cloudfield-edge
   sudo mv /etc/aether-edge /etc/cloudfield-edge
   sudo mv /etc/cloudfield-edge/aether-edge.env /etc/cloudfield-edge/cloudfield-edge.env
   sudo usermod --login cloudfield-edge --home /var/lib/cloudfield-edge aether-edge
   sudo groupmod --new-name cloudfield-edge aether-edge
   sudo ln -sf aether-edge /usr/local/bin/cloudfield-edge
   sudo curl -fsSL -o /etc/systemd/system/cloudfield-edge.service "https://raw.githubusercontent.com/3xDevOps/cloudfield/<release-tag>/packaging/systemd/cloudfield-edge.service"
   sudo grep -rn 'aether-edge' /etc/cloudfield-edge /etc/systemd/system/cloudfield-edge.service.d   # edit each path it prints
   sudo systemctl daemon-reload
   sudo systemctl enable --now cloudfield-edge
   ```

   The grep finds `/run/credentials/aether-edge.service/...` in
   `AETHER_EDGE_ORIGIN_PAIRS` and `/etc/aether-edge/...` in
   `LoadCredential=` drop-ins; the credentials directory follows the unit's
   primary name, which the alias does not change. `usermod` and `groupmod`
   keep the uid and gid, so file ownership needs no change.
6. **Hard-coded.** Backup scripts of `/var/lib/aether-edge` and
   `/etc/aether-edge`, sudoers rules naming the user, and monitoring of unit
   `aether-edge` break after a move; the alias covers `systemctl` calls by
   the old name only. The release note says so.
7. **Tests.** There is no systemd-route test today. E5 adds a Go test for the
   identity guard (`cmd/aether-edge/serve_test.go` starts `serve` on temp
   directories) and `systemd-analyze verify` of the new unit to
   `make test-scripts`, as `docs/edge.md:1854` does by hand.
8. **Cost and risk.** 1 PR (E5). **High**: the move renames the directory
   that holds the edge's key and every account.
9. **Moves with** A1 (`ExecStart` names the link), A7 (env names).
10. **Release step 2.** E5 at N; docs in E10.
11. **Release note:** "New systemd installs of the edge use
    `cloudfield-edge.service`, `/etc/cloudfield-edge` and
    `/var/lib/cloudfield-edge`; `systemctl ... aether-edge` still reaches the
    unit, and docs/edge.md shows how to move an existing host."

Same owner decision as A4 (documented, opt-in).

## A7. Settings variables `AETHER_EDGE_*` and `AETHER_EDGE_UPDATE_*`

Members: the 22 `serve` and `relay` settings (`cmd/aether-edge/options.go:76-120,201,460,490`,
`relay.go:70-84`) and the 9 updater settings (`scripts/edge-update.sh:76-91`).
Class **a**: operators type them in env files, Compose `environment:`, and
read them in errors (`options.go:162-163,267,516,533-534`, `relay.go:112,126`).
Both names are already read: the edge through `internal/envname` since
`v0.8.7` (`options.go:575-611`), the updater since its `v0.8.7` copy
(`release-history.json`, record 34). Only the docs, examples and errors still
write the old names (`packaging/edge/aether-edge.env.example`,
`compose.yaml:18-38`, `docs/edge.md:1154-1173`).

1. **Both names.** Read both forever (plan: "Never"). Written: E9 switches
   examples, errors and docs to `CLOUDFIELD_EDGE_*` now, because the rule in
   the plan's compatibility table ("until the release that reads both names
   is the oldest a rollback can reach") is met for every host whose
   `previous` release is `v0.8.7` or later. E4 adds the guard for the hosts
   where it is not: `--rollback` refuses when the previous release is below
   `v0.8.7` and the Compose service sets any `CLOUDFIELD_EDGE_*` name,
   because that image reads only `AETHER_EDGE_*` and would start without its
   origins, as `origin_pairs` already does for pairs (`edge-update.sh:677-698`).
2. **Live update.** No effect: names are read at start.
3. **Downgrade.** Covered by the guard (Compose) and by A6 step 3 (systemd).
   The automatic rollback goes to the release that ran just before, which
   ran with the same file, so it is safe.
4. **Half-finished.** An env file with some names in each spelling works:
   each setting is resolved on its own, `CLOUDFIELD_` winning when non-empty
   (`internal/envname/envname.go`).
5. **By hand.** Optional:
   `sudo sed -i 's/^AETHER_EDGE_/CLOUDFIELD_EDGE_/' /etc/aether-edge/aether-edge.env`
   once `cat /var/lib/aether-edge-update/previous` names `v0.8.7` or later
   (Compose route: edit `compose.yaml`). An updater copy before `v0.8.7`
   reads only `AETHER_EDGE_UPDATE_*`; renaming its file first stops it with
   `AETHER_EDGE_UPDATE_RELAY_URL is not set` (`edge-update.sh:756-757`).
6. **Hard-coded.** The unit sets `AETHER_EDGE_GITHUB_CLIENT_SECRET_FILE`
   (`aether-edge.service:21`); a `CLOUDFIELD_` spelling of it in the env file
   silently wins over the unit's (known, `envname.go:5-6`). The new unit
   (E5) keeps the old spelling for this one line for the same reason as
   `AETHER_EDGE_DATA`.
7. **Tests.** `cmd/aether-edge/options_test.go` covers both names already;
   `scripts/edge-update-test.sh` gains the rollback guard.
8. **Cost and risk.** 1 PR (E9; the guard is in E4). **Low**.
9. **Moves with** nothing.
10. **Release step 1.**
11. **Release note:** "Edge settings are documented as `CLOUDFIELD_EDGE_*`;
    `AETHER_EDGE_*` keeps working."

## A8. Metrics `aether_edge_*`

Members: the 19 names (`cmd/aether-edge/metrics.go:295-399`, `relay.go:200-212`;
`aether_edge_splices`, `_relayed_bytes_total`, `_draining` and
`_refusals_total` are written by both `serve` and `relay`). Class **a**:
`docs/edge.md:1886-1892` tells operators to alert on
`aether_edge_throttled`, `aether_edge_servers{state="claimed"}` and
`aether_edge_refusals_total`. No program of the project reads them: the edge
probes a regional relay's JSON at `/v1/relay`, not its metrics
(`internal/edge/relay/regionals.go:132-165`).

1. **Both names.** E3: every series is written twice, `aether_edge_<x>` and
   `cloudfield_edge_<x>`, same labels, same value, same `# HELP`. Docs name
   the new ones from E3, with one line saying the old ones are written
   until the release E11 names. E11 stops writing the old names and carries
   a **blocking** manual step in `upgrade.json`, so every auto-updated edge
   holds that update until its operator has moved alerts and dashboards and
   runs `sudo aether-edge-update --manual-steps-done`. A dropped series makes
   an alert go quiet without firing; the hold is the only way to tell
   self-hosters before that happens. Systemd hosts read it in the release
   notes.
2. **Live update.** Prometheus sees new series from the first scrape after
   the restart. Counters start at the edge's start in both spellings, as
   today.
3. **Downgrade.** A rollback to a release before E3 stops the new series;
   alerts written on the new names go quiet. Advice in the docs: during the
   window, alert on `max(aether_edge_x or cloudfield_edge_x)`-style
   expressions, or keep the old alerts until the host is past E3 for good.
   A rollback past E11 brings the old names back, which is harmless.
4. **Half-finished.** Nothing persists; a process writes both or one.
5. **By hand.** Rename `aether_edge_` to `cloudfield_edge_` in alert rules,
   recording rules and dashboards before E11.
6. **Hard-coded.** Every alert, recording rule and Grafana panel on the old
   names keeps working until E11.
7. **Tests.** `cmd/aether-edge/metrics_test.go`: each line in both
   spellings, identical values. E11: the blocking step is present
   (`internal/edge/cmd/release-edge` tests).
8. **Cost and risk.** 2 PRs (E3, E11). **Medium**.
   **Series cost:** exactly doubles the edge's own series during the window.
   Per edge that is 9 fixed series (`servers` ×2, `splices`, `mcp_waiting`,
   `relayed_bytes_total`, `egress_month_bytes`, `throttled`, `draining`,
   `github_errors_total`), plus one per protocol version seen (at most 7,
   `packaging/edge/upgrade.json`), one per refusal reason that occurred
   (a fixed set in the code: 13 literal reasons passed to `countRefusal` in
   `internal/edge/relay` plus the protocol's refusal kinds), one per address pair in
   `servers_by_origin` and `device_logins_total`, origins × protocols in
   `connector_requests_total`, 4 per regional relay plus 1 (at most 16
   relays), and origins × 4 kinds in `retired_requests_total`. A regional
   relay has 4 fixed series plus its refusals. On a given edge,
   `curl -s 127.0.0.1:9464/metrics | grep -c '^aether_edge_'` is the exact
   number of series added.
9. **Moves with** nothing.
10. **Release step 1** for E3; E11 is **later** (owner's date).
11. **Release note (E3):** "Edge metrics are also written as
    `cloudfield_edge_*`; move your alerts before the `aether_edge_*` names
    stop in a later release, which will hold automatic updates until you
    confirm."

**Owner decision.** Options: (a) both names for two stable releases after E3,
then E11 with a blocking step (pick); (b) both names with no end, so `/metrics`
says `aether_edge_` forever; (c) a hard switch, which silences every
operator's alerts on update day.

## A9. nginx example and packaging file names

Members: `packaging/nginx/aether-edge.conf.example` installed as
`/etc/nginx/conf.d/aether-edge.conf`, its `log_format aether_edge` and
variables `$aether_edge_connection`, `$aether_edge_logged_uri`
(`aether-edge.conf.example:1,9,17,22-23,32,52,60`; `docs/edge.md:966,971,1839-1841,2022`),
and the repository file names `packaging/edge/aether-edge.env.example`,
`aether-edge-update.env.example`, `packaging/systemd/aether-edge*`, which the
install steps curl by path (`docs/edge.md:1027,1030,1839`). Class **a**: the
operator types the paths and sees the file in `/etc/nginx/conf.d`. The
collector called the packaging names b; the curl lines make them a.

1. **Both names.** E10 adds the new files and keeps nothing of the old at
   `main`; every tag keeps the files it had, which is what a runbook pinned to
   a tag downloads. nginx names are local to the operator's nginx: no
   program of the project reads them. `release-edge`'s recorded file list
   (`internal/edge/cmd/release-edge/main.go:27-31`) and `upgrade.json`
   follow the renamed files.
2-4. Nothing runs differently on a host; an installed copy keeps working.
5. **By hand.** Optional, nothing breaks without it.
6. **Hard-coded.** Log shippers that parse the `aether_edge` format by name
   keep working until the operator renames it.
7. **Tests.** `scripts/edge-nginx-test.sh` (real nginx) and
   `internal/edge/edgetest/testdata/upgrade/nginx.conf` (copies the
   example's headers, its line 3) follow the rename.
8. **Cost and risk.** In E10, 0 extra. **Low**.
9. **Moves with** A4-A6.
10. **Release step 2.**
11. **Release note:** "The nginx example is now `cloudfield-edge.conf` with
    the log format `cloudfield_edge`; existing copies need no change."

## A10. `Aether-Edge-Version` in a documented curl

Class **a**: the docs give
`curl -sS -H 'Aether-Edge-Version: 1' https://<relay-host>/v1/edge`
(`docs/edge.md:1623,1864`, `packaging/edge/compose.relay.yaml:21`) and
`-H 'Aether-Edge-Version: 6' https://edge.cloudfield.ai/v1/edge`
(`docs/edge.md:107`); without it the answer is `400 missing or invalid
Aether-Edge-Version header` (`internal/edge/service/api.go:33-37`).

Advice: **fix what the person meets, keep the wire name.** Renaming the
header on the wire buys nothing a person sees once the docs stop typing it,
and every released client, server and installed updater sends only the old
name (`internal/edge/client/dial.go:107`, `edgeclient.go:299`,
`scripts/edge-update.sh:315`) and requires it in answers
(`edgeclient.go:231,242,266`).

1. E6: `GET /v1/edge` answers with no version header, because its answer does
   not depend on the version (`api.go:235-248`); every other route keeps
   requiring it. The edge keeps sending and accepting `Aether-Edge-Version`
   forever. Docs drop `-H` from the three curls once the edge they target
   has E6: the operator's own new edge from N; `docs/edge.md:107`, which
   targets the hosted edge, once the owner has updated it.
2. No restart effect beyond the update.
3. An older edge answers the header-less curl with the 400 above, which
   names what to add.
4. Nothing persists.
5. Nothing.
6. Probes that send the header keep working.
7. `internal/edge/service` test: `GET /v1/edge` with and without the header;
   `scripts/edge-image-smoke.sh:124` without it.
8. 1 PR (E6). **Low**.
9. Nothing.
10. **Release step 1**, docs line 107 **later** (hosted edge).
11. "`curl https://<relay-host>/v1/edge` no longer needs a header."

## A11. Comment `aether edge` in the edge's signing key file

`internal/edge/service/key.go:74` writes the comment into `edge_key`.
Class **a**, which the collector missed: the docs tell the operator to run
`sudo ssh-keygen -lf /var/lib/aether-edge/edge_key` (`docs/edge.md:1865-1866`),
and OpenSSH prints the comment of a private key file. Checked here with
OpenSSH 9.6 on a key without a `.pub`: the output ends `aether edge (ED25519)`.

1. E5 writes `cloudfield edge` into new keys. Existing keys keep theirs:
   `edge_key` is the edge's identity, pinned by every enrolled server, and
   rewriting it to change a comment risks the identity for a cosmetic gain.
   The comment is ignored when the key is read.
2-4. No effect; nothing moves.
5. Nothing.
6. Nothing reads the comment.
7. A unit test on `createKey`.
8. In E5, 0 extra. **Low**.
9. Nothing.
10. **Release step 1.**
11. "New edge keys carry the comment `cloudfield edge`."

**Owner decision.** Existing keys: (a) leave (pick); (b) document
`sudo ssh-keygen -c -C 'cloudfield edge' -f <data>/edge_key` after a backup,
which rewrites the key file.

## A12. Hosted hostnames `edge.onaether.dev`, `auth.onaether.dev`

Class **a** (`cloudfield-server edge status` prints the enrolled address;
connectors registered there). Already migrated by earlier work:
`edge.cloudfield.ai` is the default (`internal/edge/client/edgeclient.go:34`),
the hosted edge serves both pairs, `cloudfield-server edge move` exists,
and the retirement is planned in `docs/plans/2026-11-27-retire-onaether-runbook.md`
(retirement date `2026-12-15`, chosen by the owner on 2026-11-27; status
"not run" when written). `FormerURL` (`edgeclient.go:35`) stays so clients
resolve tokens stored at the old address. Remaining copy: the `onaether`
lines in `docs/edge.md`, `docs/edge-retire.md`, `docs/connectors.md`,
`docs/install.md`, `docs/privacy.md`, `docs/chatgpt-plugin.md`,
`docs/claude-connector.md` and `docs/legal/`, which describe servers still
on the old address and change when the runbook's last step runs.

No new pull request here. **Release step later**: waits for the owner's
retirement run. Release note: none beyond the runbook's.
`edge.cloudfield.ai` / `auth.cloudfield.ai` (edge.json record 53) is the
new name already; nothing to do.

## A13. `Aether-Edge-Browser` in a consent failure

A person meets the name only when the server refuses a connector sign-in
with `the edge sent no Aether-Edge-Browser to bind it to your browser`
(`internal/connector/authorize.go:232`), which happens when something between
the edge and the server dropped the header. Class **a** in that failure.

Advice: **leave.** The error must name the header a proxy dropped, or the
operator cannot find it (CLAUDE.md: show the real error). Renaming the wire
header is unsafe: an edge strips client-supplied copies only of the names it
knows (`internal/edge/relay/http.go:50`), so a server that also accepted a new
name behind an older self-hosted edge would take a browser binding forged by
the client. The same holds for `Aether-Edge-Client-Addr` and
`Aether-Edge-Relay-Origin`. Rejected alternative: send and read both names,
with the server reading the new name only from edges whose protocol
version guarantees stripping; cost: a protocol bump, a per-connection
switch in the server and a security review, for a name seen in one rare
error.

## A14. The data path inside the container, `/var/lib/aether-edge`

Members: `VOLUME /var/lib/aether-edge` (`Dockerfile:49`), the default of
`--data` (`options.go:463`), the Compose bind target
(`compose.yaml:44`, `compose.relay.yaml:27`), the updater's `run_on_data`,
`resolve_data` and `backups` (`edge-update.sh:20,201-211,668`), backup paths
in the updater's state file, and errors that print it
(`owner_unix.go:48`, `docs/edge.md:1104`). Class **a**: the operator writes it
once in `compose.yaml` and reads it in those errors.

Advice: **leave.** What breaks: an installed updater (never refreshed, fact 1)
runs `schema --json` from the **new** image with the data bound at
`/var/lib/aether-edge` and no `--data`. A new default would make that image
look at an empty directory, report it cannot read the database, and the
updater would then restore the pre-update backup over the live database
(`db_needs_restore` returns 0 on exit 1, `edge-update.sh:395-400`), losing
everything since. The only "accept both" is a default that depends on
which directory holds `edge.db`, which reopens fact 4. No fix reaches the
installed copies. Owner decision: (a) leave (pick); (b) change the default
and accept that an operator must update the updater before any image from
that release runs.

---

## Names that stay (class b and c)

| Name | Class | Why it stays | What a person would have to do to see it |
| --- | --- | --- | --- |
| `cmd/aether-edge` source directory | b | Only `go build`, the Dockerfile and workflows name it (`Dockerfile:22,34`, `Makefile:211,544`, `promote-edge.yml:180`); the binary's name comes from `-o` | Read the source tree |
| `images.aether-edge` key in `aether-release.json` | b | Read only by CI (`release-edge/main.go:86`, `release-manifest` via `ImageRelease.Validate`); no installed binary reads the `images` map | Download `aether-release.json` and read it |
| `Aether-Edge-Client-Addr`, `Aether-Edge-Relay-Origin` | b | Edge-to-server only; released servers read only these names, and a second name is forgeable through older edges (A13) | Capture traffic between edge and server |
| `Aether-Edge-Regional-Relay`, `Aether-Edge-Regional-Pass` | b | Released clients send and read only these (`client/dial.go:109,152-153`) | `curl -i` against `/v1/connect/<id>` |
| `Aether-Edge-Retiring` | b | Released clients read only this (`client/retiring.go:55`); a person sees the notice it causes, not the header | `curl -i` on a retiring pair (`docs/edge.md:1342`) |
| Cookies `__Host-aether_edge_session`, `_signin`, `_browser` | b | Renaming signs everyone out and drops in-flight sign-ins (`service/web.go:22-26`) | Browser developer tools, Cookies |
| `aether-edge-enroll-v1`, `-grant-v1`, `-connector-assertion-v1`, `-notices-v1`, `-regional-pass-v1` | c | Signatures exchanged with released servers and regional relays verify only under these (`proto/enroll.go:18`, `grant.go:38`, `connector.go:75`, `notice.go:26`, `regionalpass.go:18`) | Read the source |
| `aether-edge-browser-v1`, `aether-edge-csrf`, `aether-device-approval-v1`, `aether-connector-<purpose>-v1` | b | Hash or HMAC inputs computed and checked by one program; renamable, but nobody sees them (`connector.go:57`, `service/web.go:135`, `store/device.go:24`, `connector/connector.go:512`) | Read the source |
| `SSH-2.0-Aether <version>` client banner | c | A released server treats any other banner as a legacy client and refuses every subsystem but control (`internal/sshd/clientgate.go:20,41-47`); the client sends it before it can learn the server's version | Packet capture of a client connection; no log prints it |
| SSH subsystems `aether-control` … `aether-run-ssh` (10) | b | Released servers answer only these (`internal/sshd/session.go:96-127`) | `ssh -v` on a failed channel request, or packet capture |
| SSH permission extensions `aether-member-id` and 4 more | b | Never leave the server process (`internal/sshd/server.go:35-49`, `edge.go:25`) | Read the source |
| `aether-refusal/1` banner line | b | Sent only on the relayed path, which only the project's client dials, and every client since `v0.7.0-alpha.6` parses it (`proto/refused.go:55,261-265`). The collector called it a; no plain `ssh` reaches that path | A client older than `v0.7.0-alpha.6`, or a hand-written SSH client through the relay |
| `aether device key` comment in the client's `edge-device-key` | b | Comment only; docs never show the file | `ssh-keygen -lf ~/.config/aether/edge-device-key` |
| Promotion predicate type `https://github.com/3xDevOps/aether/edge-promotion/v1` | c | Every promotion ever made carries it, and installed updaters verify only it (`edge-update.sh:21,240`) | The cosign command `bootstrap` prints (`edge-update.sh:220`), `docs/edge.md:1137` |
| Signer identity `3xDevOps/(aether\|cloudfield)` | c | Already accepts the new name (`edge-update.sh:24`); the old one verifies promotions made before the repository rename, which a running or rollback digest may carry | A refused promotion's cosign error |

## Records designed by another group

| Record | Group | Edge-side fact for that group |
| --- | --- | --- |
| `<server id>.edge.aether.invalid` (edge.gaps) | see group git | Read only by the CLI (`internal/cli/edgessh.go:118-128`) |
| `aether://claim`, `aether://join` (edge.json 49) | see group apps | The edge's join page and claim links emit them (`proto/join.go:52`, `service/pages.go:232`) |
| SSH user `aether` (edge.json 43) | see group git | The collector's claim about relayed connections is wrong: those use `provider:subject`, claim and join users (edge.gaps wrong_claims); `aether` is the direct-link default and the git remote's user |
| `aether_*` MCP tool names (edge.gaps) | see group connectors-listings | The edge relays tool calls and reads no tool name; `docs/edge.md:896-897` names two tools and follows that group |
| `aether-release.json` and `.sig` (edge.gaps) | see group releases-updater | `release-check` downloads it by name when no kept copy exists, and the updater keeps copies as `<tag>.json` (`edge-update.sh:280`) |
| `aether:` CLI stderr prefix (edge.gaps, prefixes) | see group client-user | Printed by the CLI when it falls back to the edge (`internal/cli/edge.go:89,137`) |

## Leftover text (copy sweep, E12)

Lines in the edge area that say `aether` in prose or in a printed command of
another group's name, and name none of the families above. Counted with a
script over `cmd/aether-edge`, `internal/edge`, `images/edge`, `packaging/edge`,
`packaging/nginx`, `packaging/systemd/aether-edge*`, `docs/edge.md`,
`docs/edge-retire.md` and the edge scripts, tests and testdata excluded.
**136 lines**: 93 in docs, 43 in code and packaging. Many print
`aether-server` or `aether login`, which become `cloudfield-server` and
`cloudfield` once those groups' links are in stable.

- `docs/edge-retire.md` (47): 39, 40, 46, 47, 69, 83, 106, 109, 111, 119, 120, 124, 125, 129, 143, 145, 149, 159, 191, 206, 208, 216, 225, 251, 255, 257, 286, 301, 317, 322, 336, 340, 345, 370, 432, 482, 484, 507, 564, 581, 627, 633, 639, 640, 643, 652, 1137
- `docs/edge.md` (46): 66, 70, 81, 89, 97, 98, 102, 103, 117, 119, 121, 135, 162, 203, 262, 264, 268, 277, 304, 327, 329, 354, 370, 386, 387, 394, 443, 448, 450, 458, 460, 464, 535, 569, 586, 801, 867, 868, 883, 896, 897, 1601, 1602, 1875, 1880, 2016
- `images/edge/Dockerfile` (2): 41, 42 (description and source labels; new images only)
- `packaging/systemd/aether-edge.service`, `aether-edge-update.service`, `aether-edge-update.timer`, `aether-edge-update-recover.service` (2 each, 8): lines 2-3, `Description=Aether edge ...` and `Documentation=https://github.com/3xDevOps/Aether/...`. Changing `aether-edge.service` changes its recorded hash (fact 7); installed copies keep the old text until their operator moves (A5, A6)
- `internal/edge/agent/agent.go` 289; `claim.go` 57, 170; `session.go` 428, 447; `state.go` 375, 413, 723
- `internal/edge/client/edgeclient.go` 213, 351; `login.go` 112, 114, 141; `store.go` 81, 217, 220
- `internal/edge/proto/refused.go` 186, 187, 195, 206, 236
- `internal/edge/relay/http.go` 68, 177
- `internal/edge/service/account.go` 24; `pages.go` 130, 153; `universal.go` 329; `templates/account.html` 25, `choose.html` 8, `device.html` 3, `devices.html` 18, `join.html` 5, `servers.html` 20

Not counted: 22 Go comment lines in the same files (source only), and
`internal/edge/proto/join.go:60,88` (the `aether://` scheme, group apps).
`scripts/public-audit.sh` checks only `docs` and the templates for the word
`Aether` (`:66-81`); E10 adds `packaging/systemd` and `images/edge`.

## Corrections to the inventory

- `images.aether-edge` key: not validated by installed binaries (fact 6); b, not c.
- `aether-refusal/1`: b, not a (table above).
- `/var/lib/aether-edge-update` and the packaging file names: a, not b (A5, A9).
- `edge_key` comment: a, not b (A11).
- The installed updater reads the `aether-edge:` stderr prefix (fact 2); no record said so.
- `TestEdgeUpgrade` runs this tree's updater, not the starting release's (fact 8).
- coverage.json conflicts 9 (`SSH-2.0-Aether`: c here), 13 (`aether-edge`: one command family, A1, plus the image key, b) and 17 (`3xDevOps/aether`: predicate type and signer, both c) are settled as above.

## Not known

- Which self-hosted edges exist and which updater copy each runs. The
  repository cannot tell; that is why the old names and paths have no end
  date.
- Whether BuildKit keeps a symlink inside a copied directory in the
  distroless stage. `scripts/edge-image-smoke.sh` in E1 answers it.
- Whether systemd loads drop-ins named after an alias. Check on a test host
  with `systemctl cat cloudfield-edge-update.timer`; the steps do not rely on it.
- Whether GHCR stores the second package's layers once, and whether it links
  the new package to the repository by the source label. The package page
  after E7's first push answers both.
- Which route the hosted edge's host uses and how it is monitored; not
  inspected (no live host was touched). The owner decides when it moves
  (A3-A6, A8) and when `docs/edge.md:107` drops the header (A10).
