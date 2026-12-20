# Review 03: the plan's claims checked against the code

Reviewer lens: every claim against the code. Plan:
`docs/plans/2026-12-03-names-under-the-hood.md` (4,061 lines). Main at
`204dfacdd`; tags `v0.8.7-beta.14`, `v0.8.7-beta.15`, `v0.8.7`, `v0.9.0`,
`v0.10.0`. Scratch scripts are under `/tmp/nuh/review-03/`.

## Findings

### 1. The guest kernel and pinned omp move to new default paths in R1 with no fallback, so hosts with the update check off lose VM and omp sessions

- Severity: must fix before building.
- Plan lines: 82 (table), 1604-1617 (`/usr/local/lib/aether`, `/usr/local/libexec/aether`), 1443 (R3 removal).
- Scenario: a VM-runtime server whose operator set `AETHER_NO_UPDATE_CHECK=1`
  (documented for servers at `docs/install.md:867` and `:1179`) updates by hand
  to R1. Step 1 at line 1607 says "R1: install at the new paths". Today the only
  automatic install at start is `ensureVMFiles`, and it returns early when
  the opt-out is set (`cmd/aether-server/vm.go:157-160`). It also starts the
  omp download (`go installOMPBroker()`, `vm.go:164`). The R1 binary's
  `DefaultVMKernel` (today `/usr/local/lib/aether/vmlinux`,
  `internal/server/vmruntime.go:18`) is the `vm-kernel` flag default
  (`cmd/aether-server/main.go:367`; `ServiceDefaults` does not store it,
  `internal/serversetup/unit.go:31-36`). So it names
  `/usr/local/lib/cloudfield/vmlinux`, which nothing put there. The next VM
  cold start finds no kernel. omp brokers refuse to start until
  `/usr/local/libexec/cloudfield/omp` exists (comment at `vm.go:154-156`). In
  R3 the old files are deleted as well, so a later manual `vm install` is the
  only way back. The "Half-finished" line ("A new path without its marker reads
  as not installed and is installed again") holds only when the opt-out is off.
- Evidence: `vm.go:157-160`, `vm.go:166-171`, `vmruntime.go:18`, `main.go:367`,
  `omp.go:21`.
- Smallest fix: in R1 the default path reads the new file and falls back to the
  old one when the new one is missing. Alternatively, the start step moves the
  local files (no network) whether or not the opt-out is set. R3 removes the
  old files only once the new ones exist.

### 2. `<id>.cloudfield` (R3) fails to resolve on laptops whose ssh block file was never rewritten

- Severity: must fix before building.
- Plan lines: 60, 226-233 (R3), 1164-1166, 1196-1221.
- Scenario: R1's only rewriter of `~/.ssh/aether_config` is
  `cloudfield update`, which per line 1166 "rewrites that block file". The file
  holds `Host *.aether` (`internal/cli/runssh.go:179-180`) and is otherwise
  written only by `ssh-config` (`InstallSSHConfig`, `runssh.go:166`). Neither
  installer runs `update` or `ssh-config`: grep of `scripts/install.sh` and
  `scripts/install.ps1` finds neither. Decision 12 (line 338) itself moves
  Windows installs by "rerunning `install.ps1`".

  Take a person who reaches R1 or later through `install.sh`, `install.ps1` or
  the older docs' `install -m 0755`. They have an R1+ CLI and an old-only
  block. In R3 the dashboard's Open in editor and its copy line show
  `ssh <id>.cloudfield`. ssh matches no `Host` block and prints "Could not
  resolve hostname". R3's justification at line 1206 ("readers are every
  stable laptop CLI") treats the binary as the reader, but OpenSSH reads the
  file.
- Smallest fix: R1's CLI rewrites an old-only block at any start, beside the
  config-directory migration (line 1099, `RemoveOld` at `cmd/aether/main.go:22`),
  not only in `update`. Also add "laptop updated by an installer" to the
  client upgrade test at line 941.

### 3. Owner decision 6 and "What we do not know" still carry the cost the writers corrected

- Severity: must fix before approval. These are owner-facing numbers.
- Plan lines: 301-303, 420, against 1848-1851.
- Scenario: the owner chooses decision 6 from the first page. It says
  "+11 files per release (369 MB ... plus the two edge binaries, not
  measured)". Line 420 says the release page lists 27 files. The releases
  section (line 1848) has the measured 400 MB and 29 files.
- Evidence: `gh release view v0.10.0 --json assets`:
  - The nine updater files (six CLI, two server, APK) are 368.9 MB.
  - `aether-edge-linux-amd64` plus `aether-edge-linux-arm64` are 30.6 MB.
  - Eleven copies are 385.8 MB in decimal units. The plan rounds to 400 MB,
    which is acceptable.
  - Files: 15 new + 11 copies + manifest + `.sig` + `checksums.txt` = 29.
- Fix: line 302-303 becomes "(about 400 MB measured on `v0.10.0`: nine updater
  files 369 MB, edge pair 31 MB)". Line 420 becomes "29 files". The known
  corrections are confirmed.

### 4. Two R3 pull requests' worth of work counted as one; the host-file removal rides in a container PR

- Severity: minor.
- Plan lines: 82, 1443, 1607, 1614.
- Confirmed as the writers reported. "R3: old files removed, in the same PR
  that drops `/run/aether`". That one PR changes container mounts (scheduler)
  and deletes host install files (server setup). That is two scopes and two
  failure modes in one commit, against CLAUDE.md's "One commit, one type". It
  also hides one R3 PR from the R3 count of 3.
- Fix: count it as its own R3 PR (R3 becomes 4, full B 107), or say why one is
  enough.

### 5. The join-button timing contradicts itself on the first page

- Severity: minor.
- Plan lines: 241-242, against 343-345 (decision 14) and 2959-2961 (detail
  step 3).
- Line 241 says the join page button changes "when the hosted edge runs R1's
  edge". Decision 14 and the apps detail say R2's edge. Only R2's PR 2 makes
  the edge emit `cloudfield://join` (line 2956). An R1 edge has no new button.
  The header line at 2491 does change with R1's edge.
- Fix: line 241-242: "the `docs/edge.md` header line changes when the hosted
  edge runs R1's edge, the join page button when it runs R2's".

### 6. `names.json` and `names.md` disagree with the first page on two rows

- Severity: minor. The first page sends the owner to `names.md` for "the full
  data".
- Plan lines: 21-26, 58, 91, 1131, 1960.
- `names.json`:
  - "Client variables a person sets" has advice `fix copy`.
  - "installer variables and --help" has advice `rename`.
- The table and both detail sections say *alias and stop*. Under the plan's own
  definitions these mean different things (line 27-30).
- Fix: set both records' `advice` to `alias and stop` in the source the merge
  script reads, and rerun `python3 -I merge.py`.

### 7. The plan does not say which 2026-11-15 decisions it overturns, beyond 3 and 5

- Severity: minor (a builder reading both plans meets direct conflicts).
- Plan lines: 191-201 and 3199 name decisions 3 and 5 only.
- `docs/plans/2026-11-15-cloudfield-rename.md` still records the following as
  decided:
  - Decision 2 (line 561-566): "The edge command stays `aether-edge` ... the
    updater script on every edge host calls it by that name". This plan renames
    it (row 94).
  - Decision 6 (606-614): release files and images stay. Rows 87 and 90 rename
    them.
  - Decision 8 (625-633): MCP server and tool names stay. Row 105 renames them.
  - Decision 9 (635-639): VM names stay. Rows 77, 80 and 81 rename them.
  - The bullets of "What stays `aether`" (139-171):
    - data paths, `aether.slice`
    - container and network names, the local image prefix
    - the git remote, in-container paths
    - the sync daemon names, the edge names and metrics

  Each conflict is resolved by the owner's 2026-12-03 statement, but the new
  plan never says so.
- Fix: one paragraph under "Status": "Supersedes decisions 2 (edge command),
  3, 5, 6, 8, 9 and the 'What stays aether' list of the 2026-11-15 plan, except
  the names this plan marks leave." Then add a one-line pointer at the top of
  the old plan when it is next edited.

### 8. The documented uninstall leaves a moved server's data, config and binary in place

- Severity: minor.
- Plan lines: 547-559 (What breaks), 466 (PR 5 "Docs for the moved layout").
- Scenario: after `migrate-names`, an operator runs the uninstall block in
  `docs/install.md:1406-1419`:
  - `sudo rm -rf /var/lib/aether /etc/aether` removes only the two links.
  - `sudo rm -f /usr/local/bin/aether-server` removes the link.
  - The `readlink` test on the next line no longer matches, so the real
    `cloudfield-server` stays.

  The data directory (database, member homes with agent logins) stays on disk,
  and the operator believes it is gone. Saved copies of today's runbook do the
  same after PR 5.
- Fix: add the uninstall block to PR 5's docs list and to "What breaks"
  (`rm -rf` on a link removes the link).

### 9. Class b names that our docs tell a person to type or look at

- Severity: minor. Each needs a class a "leave" reason instead of "no person
  sees it".
- `/tmp/aether-patch-*` (names.json "Temporary and internal file names", class
  b): typed in the uninstall block, `docs/install.md:1419`.
- `refs/aether/sessions/<run-id>` (class b): `docs/failure-handling.md:1905`
  points an admin at it. The record's own `how_to_see_it` says so.
- Dashboard storage keys `aether.launch-draft.v1`, `aether.preferences.undone`
  (class b): named to the reader in the privacy policy, `docs/privacy.md:54`
  and `:585`.
- `io.aether.android` is also named in `docs/privacy.md:7` and
  `docs/notices.md:3`. Neither is in the Android row's members or its docs PR
  (line 3189-3190). The Play listing links the privacy policy.

### 10. Wrong references and one wrong release

- Severity: minor. The full list is in the table at the end.
- `README.md:134` and `README.md:125-141` should be
  `android/listing/README.md`. The root README has no Play or verification
  text at those lines.
- Line 113 and line 3247 say `RetireLegacyDesktop` shipped in `v0.9.0`. It is
  in `v0.8.7`: `git tag --contains ff1548d46` (#980) gives `v0.8.7` first, and
  `git show v0.8.7:cmd/aether/gui.go` calls it at line 134.
- `migrate.go:2928` (4 places) is the text of the error. The refusal is returned
  at `internal/store/migrate.go:2959`.
- Line 136 says "8 of them `main` only". The table's `(main)` rows sum to 7:
  installer 1, listing 1, mark 1, caches 1, `cmd/` 1, test variables 2. No
  `release` field in `names.json` marks `main`, so the eighth cannot be found.

## Checked and sound

**Totals and counts**

- The table's PR column sums to 102, as stated. A naive parse gives 98
  because the Android row's empty Core cell looks like a group header.
- Core rows sum to 39. With the two copy-sweep PRs the total is 41.
- `names.json`:
  - 197 records: a 103, b 73, leftover 14, c 6, mechanism 1.
  - PRs 106: R1 85, R2 14, R3 3, outside 4.
  - Core 41: 32 / 7 / 2.
- 21 class a records are advised leave, alias or fix copy. 53 non-core class a
  records are advised rename, 67 with the others.
- There are 81 table rows.
- 110 - 5 + 1 = 106.

**Dates and release facts**

- Release dates match the tagger dates: `v0.8.7` 2026-11-17, `v0.9.0`
  2026-11-25, `v0.10.0` 2026-11-29.
- APK download counts: 9 on `v0.10.0` and 6 on `v0.9.0`.

**"The order" and "Decision 3 ... checked"**

- `selfupdate.Beside` is at `links.go:29-32` on all three stables.
- `self, err := filepath.EvalSymlinks(self)` is at `update.go:154` on all three
  and at `:153` on `v0.8.7-beta.14`.
- Known correction confirmed: `apply.go:267,287` are correct for the three tags
  the sentence names, while main has them at 364 and 384. Better to write
  "at those tags".
- `v0.8.7-beta.14:internal/selfupdate/update.go` line 183 writes the companion
  as `filepath.Join(dir, name)`.
- #981 (`8be6a2b7a`) is in `-beta.15` and not in `-beta.14`.
- `commitWhenServing` is at `cmd/aether-server/main.go:501,521`.
- `cmd/aether/update.go:91` installs the server's tag.
- `clientgate.go:65-78` refuses any client older than the server.
- Known correction: preflight's schema comparison is at 117-119 (114-116 read
  the schema). It is unconditional on `--allow-downgrade`.

**Decision 8 numbers**

- I ran `go test ./internal/ops -run TestConnectorToolList -v`: today 35 tools,
  14,814 bytes.
- The plan's 14,492 (unprefixed) and 14,998 (`cloudfield_`) fit exactly: 35
  names plus 11 mentions in descriptions, at 7 and 11 bytes.
- 70 tools would break the 40-tool limit.

**Release costs**

- The 369 MB figure for the nine files is correct.
- Eleven copies are needed; desktop zips and the kernel have only
  same-version readers (`vm.go:87,167`; `gui_build.go:176`).

**Behavioural claims, each read or run**

1. The server finds containers by label (`docker.go:1018,1039`).
2. An empty `cloudfield` config directory unlinks the person (`hasDir`,
   `config.go:222-238`, then `ErrNotLinked` `:252`, `store.go:81`).
3. Daemon units omit `--remote` and `--user` at the default
   (`localops/daemon.go:46-51`).
4. `git remote rename` (git 2.43 scratch repo) moves:
   - the URL and `pushurl`
   - the default and a custom fetch refspec
   - `branch.*.remote`, `branch.*.pushRemote`, `remote.pushDefault`
   - `refs/remotes/*` and their reflogs

   It leaves `alias.*` alone and exits 3 when the name is taken.
5. MCP `Tool` has no alias field (go-sdk v1.7.0: `_meta`, annotations,
   description, inputSchema, name, outputSchema, title, icons).
6. Saved images carry the container's labels. `ExportImage` blanks
   `aether.creation-key` for that reason (`docker_image.go:134-142`).
7. Taps: `maxNets = 1<<14`, so `cloudfieldvme16383` and `cloudfield-vmproxy`
   are 18 bytes, over the 15-byte limit. The firewall matches by prefix
   (`network.go:183`).
8. `UnitOutdated` compares byte for byte (`unit.go:135-143`).
9. Installed updaters accept extra asset entries and unknown keys
   (`manifest.go:307-314,338`).
10. The old release's `Link` leaves a regular file at the second name
    (`ErrNameTaken`, `links.go:98-110`).
11. A pre-R1 CLI's `RunHostID` rejects `.cloudfield`: it strips only
    `.aether` (`runssh.go:35-40`).
12. Desktop and Android register both schemes from `v0.8.7`.
13. An old VM binary cold-boots on an unknown unit name
    (`vm/engine.go:395-408`).
14. Old servers download only their own version's kernel.

**Answers to two items in "What we do not know"**

- SQLite through a link: I ran a scratch program with `modernc.org/sqlite
  v1.58.0`, opening `aether/aether.db`, where both the directory and the file
  are links. The `-wal` and `-shm` files are created beside the real
  `cloudfield/cloudfield.db`. So `migrate-names` must look for
  `cloudfield.db-wal` after the move, not `aether.db-wal`.
- VM MCP bridge binary: in a VM, a `MountServerBinary` mount becomes the guest
  helper volume at the mount's own `ContainerPath`
  (`internal/runtime/vm/share.go:76-78`). A new target path therefore reaches
  VMs too, and this item can be closed by reading that code.

**Completeness**

- These names have a row or a `names.md` record:
  - `<id>.aether`, the kernel string, `aether-omp`, `*.aether-conflict`,
    `edge.aether.invalid`
  - `90-aether-inotify.conf`, `aether-push`, `x-scheme-handler/aether`,
    `StartupWMClass`
  - `aether-dictation-<owner>`, `aether-image-check-*` (container row members)
  - Windows process names, `HKCU\Software\Classes\aether`, `~/.aether`, logcat
    (Android internal)
  - `aether.ios-install-hint.dismissed`, `aether-mark.png`, the User-Agent,
    the Settings command copy (line 2887)
- The PWA manifest (`web/src/app/manifest.ts`) has no `aether`.
- `tokens.tsv`: no person-facing family without a row was found.
  `Write-Aether*` PowerShell function names stay internal.

**References**

- The extraction script resolved about 820 file:line references across all
  nine sections.
- I read the resolved line for every one and opened the source for about 70:
  the server-host, sessions, git and releases sections fully, and the edge,
  connectors and apps sections by sample. Apart from the table below, every
  line I checked holds what the plan says.

## Could not check

- systemd behaviour: no `systemctl` in this container. That includes whether
  `systemctl --user enable` of `cloudfield-daemon.service` with
  `Alias=aether-daemon.service` fails while the old real
  `aether-daemon.service` is still in `~/.config/systemd/user`. Line 1239-1241
  orders "enable and start new, remove old", and an alias path held by a real
  file may refuse. Add it to the systemd harness cases.
- GitHub page layout, GHCR visibility, signing key retitle: these need GitHub
  actions this review may not take.
- How an IDE or a connector client reacts to a renamed remote or renamed tools.

## Wrong references (for a mechanical fix)

| Plan line | Says | True |
| --- | --- | --- |
| 113 | `done (RetireLegacyDesktop, v0.9.0)`; "machines from before v0.9.0" | shipped in `v0.8.7` (#980, `ff1548d46`; `v0.8.7:cmd/aether/gui.go:134`) |
| 136 | "R1 85 (8 of them `main` only)" | the table's `(main)` rows sum to 7 |
| 179 | `internal/serverupdate/preflight.go:114-119` | comparison at `:117-119` (114-116 read the schema) |
| 180 | `internal/store/migrate.go:2928` | refusal returned at `internal/store/migrate.go:2959` (2928 is the message format) |
| 198 | `internal/serverupdate/apply.go:267,287` | right for `v0.8.7`, `v0.9.0`, `v0.10.0`; on main `:364,384`; say "at those tags" |
| 241-242 | join page button changes when the hosted edge runs R1's edge | R2's edge (decision 14, line 2959); only the header line follows R1's edge |
| 302-303 | "plus the two edge binaries, not measured" | edge pair measured 30.6 MB; eleven copies about 400 MB |
| 420 | "the release page lists 27 files" | 29 files (15 new + 11 copies + manifest + `.sig` + `checksums.txt`) |
| 478 | `internal/store/migrate.go:2928` | `:2959` |
| 625 | "Existing headers are the operator's and stay" | every `config set` rewrites the whole file with `Render`'s header (`cmd/aether-server/config.go:113`, `internal/serversetup/install.go:59-66`) |
| 1400 | `preflight.go:114-119`, `migrate.go:2928` | `:117-119`, `:2959` |
| 1443, 1614 | R3 host-file removal "rides in the `/run/aether` drop" | separate scope; count as its own PR or justify |
| 1789 | `preflight.go:114-119` | `:117-119` |
| 2710 | `internal/serverupdate/preflight.go:114-119` | `:117-119` |
| 2711 | `internal/store/migrate.go:2928` | `:2959` |
| 3128 | `README.md:134` | `android/listing/README.md:134` |
| 3135 | `README.md:125-141` | `android/listing/README.md:125-141` |
| 3247 | "shipped in `v0.9.0`" | shipped in `v0.8.7` |
| names.json | client variables `fix copy`, installer variables `rename` | `alias and stop`, as the table and lines 1131 and 1960 say |
