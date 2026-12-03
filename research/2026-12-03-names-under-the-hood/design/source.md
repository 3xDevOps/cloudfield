# Source and contributor names: migration design

Group `source` (inventory area `source-repo`). It covers names in the
repository that a contributor meets, or that only the build reads: the
`cmd/` directories, the other 48 paths with `aether` in them, Go and script
identifiers, the proto package, package names, CI and test names, asset
file names, the prompt delimiter, the synthetic ACP option ids, the unit
`Documentation=` URL, and `scripts/public-audit.sh` with the exceptions
pull request #1419 adds.

Sources: `inventory/source-repo.json` (25 records), `coverage.json`
(`uncovered_names`, 10 records, and `conflicts`, 34), what
`installed-system.json` and `release-history.json` say about these names,
`evidence/installed/`, the code on `main` at `204dfacdd`, `gh pr diff 1419`,
`gh pr list` and `gh api .../rules/branches/main` (read only, 2026-12-03),
and one scratch experiment in `/tmp` (git 2.43). Every file:line below was
opened on `main`.

Group keys used for "see group": `client`, `server-host`, `edge`,
`connectors`, `releases`, `sessions`, `desktop-phone-syncd`, `git`.

## How this group reads the classes

A contributor is a person. A name is class a here when a contributor types
it or sees it without opening the code that defines it: a directory in a
file listing or stack trace, a variable or image tag in `docs/testing.md`,
a fixture a spec author must write, a file name in a link. A name is class b
when a contributor meets it only while reading the source that defines and
uses it. Several class b names are still advised "rename", because nothing
outside one build reads them and the rename costs nothing but a diff; their
`stays_reason` says so.

## What the 3 a.m. case means for this group

None of these names is on a server, a laptop or a phone except two:

- the `Documentation=` line inside the installed `aether-server.service`
  and `aether.slice` (section 9), which is rewritten only with the unit
  text that group `server-host` owns;
- the `--- AETHER ATTACHMENTS ---` delimiter, which the server writes into
  each prompt that carries attachments (section 8).

Everything else changes source, CI or contributor tooling. An update that
fails half way, the update trial's rollback and a downgrade to `v0.10.0` run
release binaries whose names are fixed by explicit `-o` flags
(`Makefile:534-553`) and compiled-in constants, not by directory names, so
they behave exactly as today. The only runtime trace of a directory name is
the path printed in a panic's stack trace and in `go version -m <binary>`
(release builds use `-trimpath`, `Makefile:536,544,553`, so the path reads
`github.com/3xDevOps/cloudfield/cmd/aether/...`); nothing reads it
(`git grep ReadBuildInfo` finds nothing).

## 1. The `cmd/` source directories

Members: `cmd/aether` (151 files), `cmd/aether-server` (34), `cmd/aether-edge`
(24): 209 tracked paths, all `package main` Go files; nothing imports them
(`git grep '"github.com/3xDevOps/cloudfield/cmd'` finds nothing).

Class a. Met by everyone who reads the repository (`AGENTS.md:245-246`,
`CLAUDE.md:245-246`, `docs/testing.md:14,25,26,954,962,1507,1713`), runs
`go build ./cmd/aether`, or reads a panic. New names: `cmd/cloudfield`,
`cmd/cloudfield-server`, `cmd/cloudfield-edge`, the command names groups
`client`, `server-host` and `edge` design. Advice: rename. Group `edge`
listed `cmd/aether-edge` as "b, leave" (`edge.json`); by this brief's rule a
contributor is a person, so it moves with the other two.

What the directory decides, and what it does not:

| Reader | Effect of the rename |
| --- | --- |
| Release assets (`make release-binaries`, `Makefile:534-553`) | None: every output has an explicit `-o` (`aether-server-$os-$arch` etc.). The queue's `release-build (binaries, desktop, android)` job requires the 15 names (`.github/workflows/release-build.yml:1085-1099`) |
| Android CLI (`Makefile:478`) | None: explicit `-o .../libaether.so` |
| `make build` (`Makefile:211`) | Changes: `go build -o $(DIST)/ ./cmd/...` names each output after its directory, so `dist/aether` would become `dist/cloudfield`. The e2e harness reads `dist/aether-server` and `dist/aether` (`web/e2e/harness/paths.ts:29-30`), and `CONTRIBUTING.md:54-146` and `docs/testing.md:1125,1346` name them |
| `go build ./cmd/x` at the root, `go install` | Output named after the directory. No doc tells anyone to `go install` a `cmd/` package (`git grep 'go install'`) |
| Windows resource (`Makefile:518-529,569`; `.github/workflows/windows-install.yml:143,267`) | Paths change: the `.syso` must sit in the package directory |
| CI paths (`.github/unit-test-packages.env:6`; `ci-suite.yml:521-530,655`; `kvm.yml:117`; `promote-edge.yml:180`) | One edit each |
| Edge image (`images/edge/Dockerfile:22,34`, `Dockerfile.dockerignore:7`) | Paths change; the Dockerfile's SHA-256 is recorded in `packaging/edge/upgrade.json:9` and `release-edge` refuses a stale record (`internal/edge/cmd/release-edge/main.go:139-151`). Record the new hash with no manual step: the image's binary path is set by `-o /out/aether-edge`, not by the directory |
| Scripts (`scripts/ci-classify-areas.sh:36,91` and its test; `scripts/deploy.sh:85` and `deploy-test.sh:118`), `vm.mk:84`, `Makefile:384` | One edit each |
| Go tests that build a binary (15 files, e.g. `internal/server/restart_integration_test.go:151-152`, `internal/scheduler/acp_integration_test.go:41`, `internal/edge/edgetest/upgrade_test.go:499`, `internal/envname/readers_test.go:43`) | String edits |
| Comments naming the path: 11 Go comment lines outside `cmd/` (e.g. `internal/serverupdate/trial.go:224`), 3 web comments (`web/src/lib/dotenv.ts:1`), 1 inside `cmd/` (`cmd/aether-server/config.go:135`) | Text |

In all, 79 lines in 42 files outside the moved directories name the paths
(`git grep -E 'cmd/aether(-server|-edge)?\b'`, excluding `docs/plans`,
which holds 55 more lines of history and is left as written).

Migration:

1. Old and new: there is no "both". One squash-merged pull request moves the
   three directories with `git mv` and changes nothing inside them, so every
   file is a 100% rename and git follows it in every merge and rebase. The
   same pull request edits the 79 reference lines, the `upgrade.json` hash,
   and pins `make build` to today's file names
   (`-o $(DIST)/aether-server ./cmd/cloudfield-server` and so on), so
   `dist/` names keep matching the installed real files. The groups that
   rename the real files change these `-o` values in their own pull
   requests. It also adds the three old paths to
   `legacy_path_pattern` (`scripts/public-audit.sh:56`), as was done for the
   earlier brand's `cmd/` paths, so a stale branch cannot bring a directory
   back. The comment at `cmd/aether-server/config.go:135` changes in the copy
   sweep, keeping the move a pure rename.
2. Live server update: nothing. Binary names, bytes other than embedded
   paths, and behaviour are unchanged.
3. Downgrade and trial rollback: unaffected (binaries named by `-o` and by
   compiled-in constants). A hotfix cut from a commit before the move still
   builds: `release-build.yml` checks out `inputs.commit` (`:196` and
   10 more steps) and runs that commit's `make` targets; it names no `cmd/`
   path itself. `promote-edge.yml` always checks out `main` (`:78-80`) and
   builds `./cmd/aether-edge` at `:180`, so its edit ships with the move.
4. Half-finished: a squash merge is atomic on `main`. On a contributor's
   branch, a rebase stops on files the branch added inside an old
   directory (below). If that contributor resolves it by keeping the old
   path, the directory comes back with one file; the path ban in step 1
   fails `make public-audit` and the `audit` job. Undo is `git revert` of
   the one commit, another pure rename.
5. By hand, for each open branch that touches the directories:

   ```sh
   git fetch origin
   git -c merge.directoryRenames=true rebase origin/main
   ```

   Scratch experiment (git 2.43, `/tmp`): with main renaming `cmd/aether` to
   `cmd/cloudfield`, a branch that edited `cmd/aether/f1.go` and added
   `cmd/aether/new.go` rebased with default settings to `CONFLICT (file
   location): cmd/aether/new.go added ... inside a directory that was renamed
   ... suggesting it should perhaps be moved to cmd/cloudfield/new.go`; the
   edit itself followed the rename. With `-c merge.directoryRenames=true`
   the rebase finished with both files under `cmd/cloudfield`. A plain
   `git merge origin/main` stops the same way; `git add cmd/cloudfield/new.go`
   resolves it.

   Open pull requests today: 38 (`gh pr list --state open --limit 200 --json
   number -q length`), 32 of them drafts. Seven change files in the three
   directories: #1499, #1495, #1491, #1477, #1472, #1471, #1304; six of them
   change at least one file with no deleted lines, which may be a new file
   that will need the step above (`gh` does not report adds). Five change
   files that name the paths and may conflict on those lines: #1494, #1437,
   #1304, #384, #262. GitHub's own mergeability check is expected to show
   the "file location" case as a conflict; not verified on GitHub.

   Merge queue: land the move with the queue empty, as the module path move
   did (#1026; rename plan "Phase 4"). An entry behind it that adds a file in
   an old directory cannot be merged into the group and is expected to
   leave the queue; an entry that adds a new text reference to `./cmd/aether`
   merges cleanly and fails its group's build, costing one full-suite run.
   Post the two rebase lines above on the seven pull requests, as was done
   for #1026 (#1128, #1129, #1131, #1133).
6. Hard-coded old name: a contributor's own scripts, IDE run configurations
   and shell history with `./cmd/aether` fail with Go's
   `directory not found`. No alias exists for a Go package path. A
   `go install github.com/3xDevOps/cloudfield/cmd/aether@latest` stops
   resolving once `@latest` is a tag with the move (undocumented; older tags
   keep working). No installed software follows the directory.
7. Tests: the pull request's CI and the merge queue's full suite, which
   builds every binary from the new paths: `build-and-test`, `lint`
   (`make vet-client` builds `./cmd/...` for Windows and macOS), `release-build
   (binaries, desktop, android)` (all 15 asset names), `windows-install`
   (`scripts/update-smoke.ps1`, old and new CLI built from the checkout),
   `kvm`, the integration shards (which build `./cmd/aether-server` by
   path) and `make test-e2e` (fails if `dist/aether` or `dist/aether-server`
   is missing). Locally also `make test-scripts` (classify and deploy
   tests), `make test-edge-upgrade` (copies `cmd/aether-edge` by path), and
   the two upgrade suites unchanged, to show behaviour did not move:
   `AETHER_UPGRADE_FROM=<v0.10.0 aether-server-linux-amd64> make
   test-integration` (`TestIntegrationUpgradeFromReleaseMidTurn`,
   `internal/server/upgrade_release_integration_test.go`) and
   `AETHER_RESTART_FULL=1 make test-integration` (`docs/testing.md:412`).
   Add: `go version -m dist/aether-linux-amd64` before and after shows only
   the `path` line changed.
8. Cost: 1 pull request (`refactor: move cmd/aether* to cmd/cloudfield*`),
   209 renames and about 85 edited lines. Risk **medium**: no fallback is
   possible and seven open pull requests must rebase, though nothing a user
   installed changes.
9. Moves with: nothing at the same time. It must not share a pull request
   with the binary renames (one commit, one type). It should land **before**
   the binary-rename pull requests of `client`, `server-host` and `edge`, so
   those edit `cmd/cloudfield*` files and change the `make build` `-o` names
   once; there is no technical dependency in either direction. If #1419
   merges first, its exception path `cmd/aether/gui_build\.go` changes in
   the move; otherwise #1419 rebases.
10. Release step 1: ships first and alone; it needs no release.
11. Release note: none for users; contributors: "The commands' source moved
    to `cmd/cloudfield`, `cmd/cloudfield-server` and `cmd/cloudfield-edge`;
    `make build` output names are unchanged."

**Owner decision.** Rename the directories (pick) or leave them. Leaving
costs nothing now and keeps `aether` in every contributor's file listing,
in `go build` output names and in stack traces for good. Renaming costs one
empty-queue window and a rebase on seven open pull requests.

## 2. Contributor and CI test variables

Members (82 names that only tests, CI and contributor tooling read; none is
read by non-test product code): the 28 a contributor types from
`docs/testing.md` (`AETHER_UPGRADE_FROM`, `AETHER_RESTART_FULL`,
`AETHER_ACP_IMAGE`, `AETHER_BROWSER_TEST_IMAGE`,
`AETHER_NESTED_DOCKER_TEST_IMAGE`, `AETHER_SMOKE_IMAGE_<NAME>[_NOLOGIN]`,
`AETHER_TEST_KERNEL`, `AETHER_TEST_IMAGE`, `AETHER_VM_TEST_DIR`,
`_KERNEL`, `_SERVER`, `_DAEMON_RELOAD`, `AETHER_E2E_STANDARD_IMAGE`,
`AETHER_E2E_GIT_SOURCE_URL`, `AETHER_E2E_GITHUB_PUBLISH`, `_TOKEN`,
`_BASE_REPOSITORY`, `_HEAD_REPOSITORY`, `_BASE_BRANCH`,
`AETHER_ASSISTANT_EVAL_*`), the ones CI and the harness set
(`AETHER_AGENTS_IMAGE` at `Makefile:289`, `AETHER_TEST_KERNEL/IMAGE` at
`vm.mk:86`, `AETHER_VM_TEST_DAEMON_RELOAD` at `kvm.yml:126`,
`AETHER_E2E_GITHUB_ROOT/ADDR/IMAGE/SERVER` at
`web/e2e/harness/server.ts:133-136`, read by
`internal/server/github_integration_test.go:549-612`), and test-process
markers no person sets (`AETHER_TEST_CHOWN_FD_CHILD`,
`AETHER_GUI_BUILD_HELPER`, `AETHER_VM_TEST_HOG_NOW`, ...). They appear on 257
lines in 68 files.

Class a for the typed ones (`docs/testing.md` has 55 `AETHER_` lines,
e.g. `:319,359,412,429,449-454`); the markers are b and move with them.
Advice: rename to `CLOUDFIELD_*`. Readers call `os.Getenv` directly
(`internal/vmimage/kvm_test.go:40`, `internal/harness/acp_integration_test.go:24`,
`internal/server/restart_integration_test.go:45`), and the envname check
skips test files (`internal/envname/readers_test.go:47-53`).

The danger is a silent skip: at least 22 test sites skip when their
variable is unset (for example `internal/harness/acp_integration_test.go:26`,
`internal/server/upgrade_release_integration_test.go:37`,
`internal/server/restart_integration_test.go:370,393`,
`internal/runtime/vm/kvm_integration_test.go:43`,
`web/e2e/remote-development-git/github.spec.ts:34`). A workflow or a shell
that still sets the old name stays green and tests nothing.

Migration:

1. One pull request renames every reader, setter (`Makefile`, `vm.mk`,
   `.github/workflows/ci-suite.yml`, `kvm.yml`, `web/e2e/harness/server.ts`)
   and doc line together; a workflow always runs from the same commit as the
   tests it calls. The readers of the 28 typed names go through one small
   helper (Go, plus one in `web/e2e/harness`) that reads the `CLOUDFIELD_`
   name and **fails** the test, not skips it, when the `AETHER_` twin is set:
   `AETHER_UPGRADE_FROM is now CLOUDFIELD_UPGRADE_FROM`. The old name is
   never read as a value. `CLOUDFIELD_E2E_PORT_BASE` already moved with no
   fallback (`web/playwright.config.ts:18`, `web/e2e/harness/process.ts:15`).
   The refusal is removed with the final audit (section 13).
2. Live server: nothing.
3. Downgrade: nothing. A hotfix branch cut before the change keeps its own
   old names in its own workflows.
4. Half-finished: one squash commit; none.
5. By hand: contributors rename the variables in their shell profile,
   direnv or scripts; the refusal names each one.
6. Hard-coded: a contributor's script with the old name fails loudly with
   the new name in the message.
7. Tests: the pull request's CI and the queue's integration, `kvm` and e2e
   jobs must run the same number of tests as before; compare the skip
   counts in the job logs of the last `main` run and the pull request's
   ready run. Add a test of the helper (old set: fails; new set: value).
8. Cost: 1 pull request, shared with sections 3 to 5
   (`test: rename contributor test variables, tags and labels`). Risk
   **low**.
9. Moves with sections 3, 4, 5.
10. Release step 1.
11. Release note: none for users; contributors: "Test variables are
    `CLOUDFIELD_*`; a test refuses the old `AETHER_*` name."

**Owner decision.** Hard switch with a refusal (pick), or read both through
`internal/envname` (`envname.Getenv("AETHER_X")` reads `CLOUDFIELD_X`
first) with no end date. The second reuses an existing helper and keeps old
shell history working, but every reader keeps the literal `AETHER_` name in
source, for no installed reader.

## 3. Local test image tags

Members: `aether-standard:ci` (`ci-suite.yml:190,252,298,450,459`;
`web/e2e/onboarding-github.spec.ts:14` and three more specs as the default),
`aether-standard:local` (`docs/testing.md:449,487,608,662`),
`aether-smoke:ci` (`ci-suite.yml:216,256-258,314,318-320`),
`aether-smoke:local` (`docs/testing.md:450-454`), `aether-edge:ci`
(`.github/workflows/edge-image.yml:71,76`). The `aether/` prefixed tags
(`aether/browser:test`, `aether/agents:test`) are group `sessions`'s
(local-image prefix rule).

Class a: a contributor types them (`docs/testing.md:449-452,1360,1792`) and
sees them in `docker images`. Advice: rename to `cloudfield-standard:ci`
and so on. No product code treats a tag without a slash specially; the
images are always built locally before use.

Migration: renamed in the section 2 pull request with the variables that
carry them. A contributor's image built under the old tag is not found
under the new one: the test that needs it fails with Docker's
`No such image`, and the contributor rebuilds with the command in
`docs/testing.md`. Old local images are removed with
`docker image rm aether-standard:local aether-smoke:local`. CI runners build
fresh each run. Nothing on a server; no downgrade effect. Tests: the queue's
image smoke and e2e jobs. Cost 0 extra pull requests. Risk **low**. Step 1.
Release note: none.

## 4. Test container label `aether.test`

Members: `aether.test=<test name>` on containers started by integration
tests (`internal/runtime/docker_integration_test.go:29,629` and five more
files listed in `coverage.json`). Class a: `docs/testing.md:256-257` tells a
contributor to clean up with `docker ps -a --filter label=aether.test`. No
product code reads it.

Group `sessions` folded this label into its "Docker labels, leave" family
because product labels must stay on saved images. That reason does not
apply: no image is ever saved from a test container. Advice: rename to
`cloudfield.test` in the section 2 pull request; `docs/testing.md` shows the
new filter and, once, the old one for containers left from before:
`docker ps -aq --filter label=aether.test | xargs -r docker rm -f`. Cost 0
extra. Risk **low**. Step 1. Release note: none.

## 5. Scratch names tests and CI create

Members: `/tmp/aether-e2e-*` (`web/e2e/harness/paths.ts:48`, named at
`docs/testing.md:1221`), `aether-script:<turn>;`
(`internal/server/mockmodel_integration_test.go:64`, named at
`docs/testing.md:510`), `aether-e2e-ports` (`web/e2e/harness/process.ts:22`),
`aether-e2e-browser-app-<run id>` (`web/e2e/development-browser/fixture.ts:43`),
`aether-kvm.XXXXXX` (`vm.mk:83`), `aether-storetest-`
(`internal/store/storetest/storetest.go:21`), `aether-defender-*`
(`scripts/windows-defender.ps1:30,31,224`), `aether-new.exe` / `aether-old.exe`
(`.github/workflows/windows-install.yml:271,305`). `aether-install.ps1` is
group `client`'s.

Class a for the two names `docs/testing.md` shows; the rest are b (each
created and read by one script). Advice: rename in the section 2 pull
request. `aether-old.exe`/`aether-new.exe` stand for the Windows CLI file,
whose name group `client` keeps (`aether.exe`, "alias and stop"); rename
them only if that changes. Cost 0 extra. Risk **low**. Step 1.

## 6. The Playwright fixture `aether`

Members: the fixture at `web/e2e/fixtures.ts:203`, destructured as
`{ aether }` in 100 spec and helper files with 561 `aether.` uses, and
`aether.server.restart()` in `docs/testing.md:1175`.

Class a: every spec author types it. Advice: rename to `cloudfield`.

Migration: one mechanical pull request. Nine open pull requests change
files under `web/e2e/` (#1474, #1472, #1470, #1468, #1430, #1262, #1240,
#1239, #1190); after they rebase, a spec still using `{ aether }` fails
`bun run typecheck` (the dashboard tsconfig includes `e2e`), which the
`dashboard` job runs on every pull request, so nothing passes silently. No
alias fixture is kept. Tests: `bun run typecheck` and the queue's e2e
shards. Cost 1 pull request (`test(dashboard): rename the e2e fixture to
cloudfield`). Risk **low**. Step 1. Release note: none.

## 7. `AETHER_DASHBOARD` fallback of the dashboard dev server

Member: `web/dev-server.mjs:21` reads `CLOUDFIELD_DASHBOARD`, else
`AETHER_DASHBOARD`; `:24` throws `AETHER_DASHBOARD must use http or https`
even when the new name was set. The docs already name only the new
variable (`docs/dashboard-frontend.md:73`, `CONTRIBUTING.md:147`).

Class a (a contributor reads the error). Advice: fix copy: the error names
`CLOUDFIELD_DASHBOARD`, and the fallback is dropped, since no installed
program sets it. In the copy-sweep pull request. Risk **low**. Step 1.

## 8. Prompt delimiter `--- AETHER ATTACHMENTS ---`

Members: `internal/domain/prompt.go:34-35` (`--- AETHER ATTACHMENTS ---`,
`--- END AETHER ATTACHMENTS ---`), asserted in
`internal/collab/collab_test.go:1542` and `internal/scheduler/acp_test.go:1541`.

Class a: the server types it into the agent's terminal or prompt with every
image attachment, so a person reading the session sees it. Nothing parses
it back (`git grep -i 'AETHER ATTACHMENTS'` finds only these three files).
Group `sessions` lists it as leftover text; this design agrees.

Migration: change both lines to `--- CLOUDFIELD ATTACHMENTS ---` and
`--- END CLOUDFIELD ATTACHMENTS ---` in the copy sweep. A live session gets
the new text on its next prompt with an attachment after the update; its
stored history keeps the old text, which nothing reads. A rollback writes
the old text again. No migration of stored data. Tests: the two unit tests.
Cost 0 extra (copy sweep). Risk **low**. Step 1. Release note: none.

## 9. `Documentation=` URL naming `3xDevOps/Aether`

Members: `internal/serversetup/unit.go:45,105` and the shipped copies
`packaging/systemd/aether-server.service:3`, `aether.slice:3`, plus the four
edge units' line 3 (`aether-edge.service`, `aether-edge-update.service`,
`.timer`, `aether-edge-update-recover.service`). Installed text seen in the
throwaway-container install (`evidence/installed/server-install-in-container.txt:69`).

Class a: `systemctl status aether-server` prints it. GitHub redirects it to
`3xDevOps/cloudfield` (`release-history.json` record 44).

The server compares the installed unit and slice byte for byte with its
embedded text (`cmd/aether-server/main.go:625-645`) and, on a difference,
logs `the installed systemd unit differs from this release's; apply it
with: sudo aether-server install --sysbox=false && sudo systemctl
daemon-reload && sudo systemctl restart aether-server`. Changing the URL
alone would print that on every host and ask every operator to restart the
server for a link.

Advice: rename, inside the pull requests that rewrite the unit text
anyway: group `server-host`'s unit rename (its new text already points
`Documentation=` at `3xDevOps/cloudfield`, `server-host.md` "New unit text")
and group `edge`'s unit text change (edge units are hashed in
`packaging/edge/upgrade.json:11`). Migration, rollback, half-finished state,
manual steps and tests are theirs. Cost 0 here. Risk **low**. Release step 3
for the server unit (with `server-host`), the edge's own step for edge units.
Rejected alternative: change it now and let `UnitOutdated` accept the
previous text as current. New installs would get the new link and existing
hosts would keep the old one until the unit is rewritten anyway; it adds a
second accepted text for one URL.

## 10. Logo files and the Play feature graphic

Members: `web/public/aether-mark.png` (the old mark; read only by
`scripts/make-icons.py:21`; Vite copies `public/` into the embedded
dashboard, so it is also served at `/aether-mark.png`, linked from nowhere),
`scripts/make-icons.py:37` `FEATURE_WORDMARK = "aether"`, the output
`android/listing/feature-graphic.png`, and
`android/app/src/main/res/drawable/ic_stat_aether.xml` (drawn from the
Cloudfield logo set by `scripts/android-icons.py:179-184`; only its file
name is old).

Class a for the feature graphic: it shows the old mark and the word
`aether` to anyone who sees the Play listing (not yet published,
`android/listing/README.md:59`). The PNG's file name and `ic_stat_aether`
are b (section 18 covers `ic_stat_aether`).

Migration: point `make-icons.py` at a Cloudfield mark PNG from the logo set
(`web/public/icons/icon-512.png` exists; whether it suits the banner is a
design call), set the wordmark to `cloudfield`, regenerate
`feature-graphic.png`, delete `aether-mark.png`, and drop the three #1419
exception lines (`scripts/make-icons.py` x2, `CONTRIBUTING.md`) and the
on-main `android/listing/README.md` "The Aether mark and wordmark" one.
Nothing installed reads any of it. Cost 1 pull request. Risk **low**.
Release step 1 (before the listing is published).

**Owner decision.** Regenerate now from the Cloudfield logo set (pick), or
wait for the owner's own art and leave the graphic as is until then.

## 11. Runbook file name `docs/plans/2026-11-27-retire-onaether-runbook.md`

Class a: its one inbound link prints the path as link text
(`docs/edge-retire.md:1137`). The name is the old domain `onaether.dev`, the
runbook's subject. Advice: rename to
`docs/plans/2026-11-27-retire-old-edge-addresses-runbook.md` and fix the
one link, in the copy sweep. A GitHub blob URL to the old path stops
working (GitHub does not redirect renamed files). Risk **low**. Step 1.

## 12. The website repository `3xDevOps/aether-web`

Members: `CONTRIBUTING.md:372,392,409`, `docs/dashboard-frontend.md:229`,
`scripts/android-icons.py:5` (`<aether-web checkout>`). The repository is
private (`gh repo view 3xDevOps/aether-web`), so only maintainers clone it.

Class a for maintainers. Advice: rename the repository; GitHub redirects
clones and URLs of a renamed repository (rename plan "Compatibility",
"Release repository"). Then one pull request here changes the five lines.
The rename itself is a repository setting: the owner's action, not a
builder's. Not known: whether the website's deployment follows a
repository rename (look at the deployment's Git connection before
renaming). The rename plan leaves this to "the website's plan" (Phase 4).
Cost 1 pull request plus the owner's rename. Risk **low**. Release step
later: waits for the owner's repository rename.

**Owner decision.** Rename `aether-web` to `cloudfield-web` (pick) or leave
it.

## 13. `scripts/public-audit.sh`: the exceptions and the end state

Today the audit fails on the capitalised word `Aether` in docs, dashboard
source, edge templates, connector packages and listings
(`scripts/public-audit.sh:68-90`) and bans some paths (`:56`). Pull request
#1419 (draft, head `d01e7f5d8`) extends the word check to `cmd`,
`internal`, `desktop`, `android/app/src/main`, `scripts`, `images`,
`packaging/systemd`, `web/dev-server.mjs`, `Makefile` and root Markdown,
and lists each name that stays. Lowercase `aether` is not checked anywhere.

Class a (contributors read its failures). Advice: rename in the sense of
enforcing the end state: each group's pull request deletes the exception
lines its rename makes untrue, and one final pull request adds a lowercase
check over the same trees with an explicit list of the names this plan
keeps (class b and c rows of every group), plus the old `cmd/` paths in
`legacy_path_pattern` (section 1). Cost 1 pull request at the end. Risk
**low**. Release step later: after the other groups' renames merge.

The 16 exception families #1419 adds, and who removes each:

| # | Exception (file: phrase) | Removed by |
| --- | --- | --- |
| 1 | `internal/edge/proto/api.go`, `connector.go`, `notice.go`: `"Aether-Edge-Version"`, `-Client-Addr`, `-Relay-Origin`, `-Regional-Relay`, `-Regional-Pass`, `-Browser`, `-Retiring` | `edge` advises leave (wire headers): stays |
| 2 | `scripts/edge-update.sh`: `'Aether-Edge-Version: 1'` | `edge`: stays |
| 3 | `images/browser/server.mjs`, `internal/browser/client.go`: `X-Aether-Metadata`; `internal/webgate/history.go`: `X-Aether-Truncated-Before` | `sessions` keeps `X-Aether-Metadata` (stays); `X-Aether-Truncated-Before` no group covered: this file, section 19, removes it |
| 4 | `internal/cli/dial.go`, `internal/sshd/clientgate.go`: `"SSH-2.0-Aether "` | `edge` (class c): stays |
| 5 | `internal/github/github.go`: `"User-Agent", "Aether"` | no group covered: this file, section 19, removes it |
| 6 | `cmd/aether/gui_build.go`, `internal/localops/desktop.go`, `desktop/main.js`, `scripts/install.ps1`: `Programs\Aether` | `client` (renames the install directory; the lines that find the old one stay as a legacy lookup) |
| 7 | `internal/localops/desktop.go`: `const legacyProductName = "Aether"` | `desktop-phone-syncd`: stays while the old desktop app is retired |
| 8 | `scripts/install.ps1`: `@('Aether', 'Cloudfield'` | `client` / `desktop-phone-syncd`: stays while old folders are removed |
| 9 | `internal/localops/desktop.go`: `"StartupWMClass=Aether\n"` | `desktop-phone-syncd` |
| 10 | `internal/coordhooks/omp.ts`, `pi.ts`: `Aether mailbox: ` | `sessions` (hook files in member homes) |
| 11 | `internal/coordhooks/opencode-v1.js`, `opencode-v2.js`: `Aether: do not co-load`, `Aether mailbox wake was cancelled` | `sessions` |
| 12 | `internal/serversetup/unit.go`, `packaging/systemd/aether-server.service`, `aether.slice`: `Description=Aether ...`, `Documentation=https://github.com/3xDevOps/Aether/...` | `server-host` (unit rewrite; section 9) |
| 13 | the four edge units' `Description=`/`Documentation=` and `images/edge/Dockerfile` description and source labels | `edge` |
| 14 | `AndroidManifest.xml`, `res/values(-night)/themes.xml`: `Theme.Aether` | `desktop-phone-syncd`; a resource id read only by the build, so a free rename in one APK |
| 15 | `scripts/make-icons.py`: `from the Aether mark and wordmark`, `still shows the Aether name` | this file, section 10 |
| 16 | `CONTRIBUTING.md`: `graphic still shows the Aether mark and name` | this file, section 10 |

The six exceptions already on `main` (`scripts/public-audit.sh:71-76`):
`web/src/store/session-rows.ts:80` (recognises the old wake prompt in
stored history; `sessions`, stays as a reader of old data); `web/src/index.css`
and `docs/styles.md` symbol font families (this file, section 17, removes
them); `android/listing/README.md` listing images (`desktop-phone-syncd` and
section 10); `docs/edge.md` header names (`edge`, stays); `docs/install.md`
old desktop app and install directory (`client`, `desktop-phone-syncd`).

## 14. Leftover text

Fixed by the ordinary copy sweep, no migration. Lines counted on `main`:

- CI step names with old commands: `.github/workflows/ci-suite.yml:656,669`
  (`aether gui build`), `kvm.yml:115` (`aether-server vm install`): 3.
  Step names that name kept things are accurate and stay
  (`release-build.yml:295,517,939` image names; `windows-install.yml:188,300`
  `aether.exe`). No workflow file, job id, artifact name or cache key
  contains `aether`; the only required check is `CI gate`
  (`gh api repos/3xDevOps/cloudfield/rules/branches/main`).
- `cmd/aether-server/config.go:135` comment: 1.
- Sections 7, 8, 11 above: 4.
- `docs/plans/`: 55 lines naming the `cmd/` paths. They are dated records
  and are left as written (the audit already skips `docs/plans`).

## Class b

### 15. Identifiers inside one program

Members: Go `AetherRemoteURL` (`internal/localops/push.go:136`),
`AetherPushURLs` (`:155`), `AetherOnly` (`internal/assistant/connector.go:39`;
an in-process struct field, read at `internal/sshd/assistant_ask.go:149,181`,
never JSON-encoded), `AssistantAskWaitingInAether`
(`internal/protocol/assistant_ask.go:37`; its value already says
Cloudfield), `aetherEdgeSSH` (`internal/localops/link.go:260`),
`aetherBannerPrefix` (`internal/sshd/clientgate.go:20`; the value stays),
`aetherLiteral` (`internal/envname/readers_test.go:300`), 11 test function
names (`TestAetherRemoteURLReportsWhereTheRepoPoints` and others); JS
`locateAether` (`desktop/main.js:105`), `aetherTool`
(`web/src/lib/assistant-actions.ts:103`), type `AetherDesktop`
(`web/src/components/shell/window-bar.tsx:16`); PowerShell
`Open-AetherDesktop` (`scripts/install.ps1:983`). No Go package or package
directory contains `aether` (`git grep '^package .*aether'`).

Advice: rename, free. Seen only by reading the code. One pull request
(`refactor: drop the old name from identifiers and build-only names`) with
sections 16-18. Risk none. Step 1.

### 16. `aether-dashboard` (`web/package.json:2`, `web/bun.lock:6`)

Private, never published (`web/package.json:3`). Advice: rename to
`cloudfield-dashboard`, editing both files together or
`bun install --frozen-lockfile` fails. Seen by opening `web/package.json`.
In the section 15 pull request.

### 17. Symbol font families `Aether Symbols`, `Aether Nerd Symbols`

`web/src/index.css:71,78,85,383-385`, `docs/styles.md:43-44,49,51`.
Declaration and every use are in one file. Seen in browser developer tools.
Advice: rename to `Cloudfield Symbols` / `Cloudfield Nerd Symbols` and drop
four audit exceptions. In the section 15 pull request.

### 18. Build-only file and resource names

`packaging/windows/aether.manifest` (file name; `Makefile:107`,
`windows-install.yml:139,261`) and its assembly identity `io.aether.client`
(`:3`, asserted by `scripts/update-smoke.ps1:416`): seen by opening the exe
in a resource viewer. `ic_stat_aether` (`Notifications.kt:164`,
`scripts/android-icons.py:184`): seen only in the APK's resources. Advice:
rename both in the section 15 pull request; an installed exe or APK keeps
its own copy. `InternalName`/`OriginalFilename` `aether.exe`
(`packaging/windows/versioninfo.json:15-16`) must match the real file name:
see group `client`.

### 19. `X-Aether-Truncated-Before` and the GitHub `User-Agent: Aether`

`internal/webgate/history.go:119` sets the header; nothing in the
repository reads it (`git grep -i truncated-before`: that line and its
test). `internal/github/github.go:274` sends `User-Agent: Aether` to GitHub's
API. Seen with `curl -i` on the history download, or by GitHub. Neither was
covered by another group. Advice: rename to `X-Cloudfield-Truncated-Before`
and `Cloudfield`; drops two #1419 exceptions. Not known: whether GitHub
shows the user agent to organisation admins in an audit log (check an audit
log entry of an API call). One pull request (`fix(server): stop sending the
old name to GitHub and in the history header`). Risk **low**. Step 1.

### 20. `aether.guest.v1` (proto package) — leave

`internal/guest/guestpb/{git,guest,home}.proto:6/6/8`; 18 full method names
in `guest_grpc.pb.go`. The method name is the wire contract between server
and the PID 1 helper in a VM; a rename is a `Protocol` bump
(`internal/guest/client.go:27`), and every saved VM with an older helper
then needs a cold start (agrees with `sessions`, `release-history.json`
record 40). Seen by capturing the vsock gRPC traffic.

### 21. Synthetic ACP option ids `_aether_model`, `_aether_mode` — leave

`internal/acphost/options.go:156` builds them; `:130` recognises them by
prefix in a previously rendered option list it adopts, so an older
rendering carries the old id. Seen in the session's option frames with
developer tools. Agrees with `sessions`.

### 22. Android Kotlin source tree `io/aether/android` — leave

35 paths (21 main, 14 test), `package io.aether.android`, Gradle
`namespace` (`android/app/build.gradle.kts:43`). The manifest names
components relative to the namespace (`AndroidManifest.xml:46,95,103,113`,
`.MainActivity` etc.) and `res/xml/shortcuts.xml:14` names
`io.aether.android.SetupActivity`; a package rename changes every
component's class name, which launchers and pinned shortcuts store, so the
old names would have to come back as `activity-alias` entries in the
manifest for good. Seen with `adb shell dumpsys package io.aether.android`.
Rejected: rename with aliases (1 pull request; the old names stay in the
manifest anyway). The application id itself: group `desktop-phone-syncd`.

### 23. `.gitignore` entries

`/aether`, `/aether-server`, `/aether-edge` (`.gitignore:33-35`) ignore
`go build` output at the root, named after the directory: replaced by the
`cloudfield*` names in the section 1 pull request (#1420 adds `/cloudfield`
and `/cloudfield-server`). `/aether.db*`, `/aether-data/` (`:71-72`) move
with group `server-host`'s database rename. Seen by reading `.gitignore`.

### 24. Test fixtures that carry old names — leave

683 test files and data (source-repo record). Several exist to prove old
names still work (`internal/coordhooks/testdata/old-name.golden`,
`internal/selfupdate/repo_test.go:37-45`). Each changes with the name it
tests, in that name's pull request; no mass rename. Seen by reading tests.

### 25. Go module path

`github.com/3xDevOps/cloudfield` (`go.mod:1`), done in #1026. Nothing to do.

## Records that belong to other groups

| Record | Group |
| --- | --- |
| `window.aetherDesktop`, `window.AetherAndroid`, manifest keys `aetherCliVersion`/`aetherCliPath`, `AetherPushService`, `libaether.so`, `Theme.Aether` | `desktop-phone-syncd` (cross-version contracts between an installed app and a served dashboard, or Android components) |
| `aether-desktop` package, executable, launcher and data directory | `desktop-phone-syncd` |
| `io.aether.desktop`, `io.aether.android` application ids | `desktop-phone-syncd` |
| Windows `InternalName`/`OriginalFilename` `aether.exe` | `client` |
| `packaging/systemd/aether-server.service`, `aether.slice` (file names and text) | `server-host` |
| `packaging/systemd/aether-edge*.{service,timer}`, `packaging/edge/*.env.example`, `packaging/nginx/aether-edge.conf.example`, compose names, edge image labels and source label, promotion predicate type, attestation signer | `edge` |
| `ghcr.io/3xdevops/aether-{standard,browser,edge}` | `releases` (with `sessions`, `edge`) |
| Release asset names | `releases` |
| Secret names `AETHER_RELEASE_SIGNING_KEY`, `AETHER_NIGHTLY_SIGNING_KEY` | `releases` |
| Kernel `-aether`, `aether@aether`, `~/.cache/aether/kernel` | `sessions` |
| Browser image paths and headers (`/opt/aether-browser`, `X-Aether-Metadata`, ...) | `sessions` |
| `aether/browser:test`, `aether/agents:test` | `sessions` (local image prefix) |
| `/etc/sysctl.d/90-aether-inotify.conf` | `server-host` |
| `aether_*` tool names the dashboard still recognises | `connectors` |
| #1420 `second-name-hint` in the `aether` config directory; `%TEMP%\aether-install.ps1` | `client` |

## The 34 class conflicts in `coverage.json`

Each line: which facet each area meant. None is a disagreement about one
facet except 7, 10, 12, 17.

1. `aether-run`: client-user.gaps meant `aether-overlay` (mutagen label,
   temp dir, b); the other three meant Docker container names
   `aether-run-<id>` seen in `docker ps` (a). Different names, shared atom.
2. `ssh/aether_known_hosts`: client-user meant the known-hosts file only ssh
   reads (b); release-history grouped it with the `Include` line and `.aether`
   host suffix a person types (a).
3. `edge.aether.invalid`: client-user and edge.gaps meant the host a person
   sees in `git remote -v` (a); git meant it is written into existing clones'
   remotes (c, a reader facet).
4. `aether-desktop`: client-user, desktop-phone-syncd and source-repo meant
   the executable, launcher and data directory a person sees (a);
   releases-updater.gaps meant the process names `install.ps1` looks up (b).
5. `AETHER_BIN`: client-user meant the value programs set (desktop shell,
   `install.ps1`, b); desktop-phone-syncd meant a contributor pointing the
   desktop app at a CLI (a).
6. `AETHER_NO_UPDATE_CHECK`: client-user meant a person silencing the CLI
   (a); installed-system meant the server process environment (b).
7. `AETHER_RELEASE_SIGNING_KEY`: both b; client-user said its reader cannot
   follow, releases-updater that the workflows can (they can, after an admin
   re-creates the secret).
8. `aether-release.json.sig`: edge.gaps meant the name on the release page
   (a); client-user and releases-updater meant the compiled-in name old
   updaters fetch (c).
9. `aether-release.json`: same split as 8.
10. `SSH-2.0-Aether`: client-user and edge call it c (every server version
    matches it), release-history b (no person sees it); both agree nobody
    sees it.
11. `aether-server`: client-user, connectors.gaps, edge, installed-system and
    server-data meant the command in printed text and `ps` (a);
    release-history and releases-updater meant the real file updaters write
    by compiled-in name (c); source-repo's hit is the `.gitignore` entry for
    root build output (b), another thing.
12. `AETHER_NATIVE_HOOK_OWNER`: connectors.gaps meant hand-copied plugins in
    member homes that read it (none can follow); sessions meant the
    server-side setters (can follow).
13. `/run/aether-signing`: connectors.gaps and sessions meant the
    `SSH_AUTH_SOCK` path an agent prints in a session (a); installed-system
    meant the mount only programs use (b).
14. `aether-edge`: different names sharing the atom: stderr prefix,
    credentials directory, binary, compose and Unix names, labels (a);
    manifest image key (c); `Aether-Edge-*` headers (b).
15. `mcp__aether__aether_report`: connectors meant the environment value only
    Claude Code reads (b); sessions meant the tool name stored in approvals
    and transcripts (c).
16. `aether-dashboard`: desktop-phone-syncd's record bundles the package name
    with `aether-mark.png`, whose picture a person sees (a); source-repo meant
    the package name alone (b).
17. `aether-invite-code` (SSH extensions): edge meant permission extensions
    both of whose ends are ours (b, can follow); sessions.gaps meant the
    subsystem names older clients speak (c).
18. `3xdevops/aether`: edge, release-history and releases-updater meant
    verification strings (predicate type, signer identity, old binaries'
    `Repo`; c); release-history and source-repo also meant display URLs
    (install one-liner, `Documentation=`; a).
19. `refs/aether`: git meant refs inside data directories (b);
    release-history meant them as seen with `git for-each-ref` in a run
    checkout, grouped with config keys (a).
20. `aether.branch`: git meant config only programs read (b);
    installed-system meant `git config -l` in a run checkout (a).
21. `aether-prepared`: git meant the branch name (b); sessions meant that
    prepared VM disks already carry it (c).
22. `aether-server.service`: installed-system, releases-updater and
    server-data meant what `systemctl` shows (a); release-history meant the
    name an old binary restarts after a rollback (c).
23. `aether.slice`: a for `systemd-cgls` and `systemctl edit`; c because
    running containers' cgroup parent is fixed at creation.
24. `/var/lib/aether`: installed-system meant the persisted `StateDirectory`
    and absolute paths (c); release-history and server-data meant what
    operators see and back up (a).
25. `aether.db`: installed-system meant only the server reads it (b);
    server-data meant operators back it up by name (a).
26. `aether-agents` networks: installed-system and sessions meant
    `docker network ls` (a); release-history meant program readers (b).
27. `aether-home-<hash>` volume: installed-system b (programs only);
    sessions c (renaming moves member homes).
28. `ghcr.io/3xdevops/aether-standard`: releases-updater meant
    `docker images` (a); sessions meant old servers pull by name (c).
29. `/run/aether`: installed-system b; sessions c (hook files in homes call
    paths under it).
30. `/opt/aether/aether-server`: installed-system b; sessions c (containers
    already made have it).
31. `/usr/local/bin/aether-internal`: installed-system and sessions meant the
    command agents type (a); release-history meant hook files that call it by
    path (c).
32. `AETHER_CACHE_DIR`: installed-system meant `/aether-cache` an agent sees
    (a); sessions meant the variable only programs read (b).
33. `/usr/local/lib/aether/vmlinux`: server-data meant the path old binaries
    read (c); sessions meant the `--vm-kernel` default an operator types (a).
34. `ghcr.io/3xdevops/aether-browser`: same split as 28.

## Pull requests, in order

1. `refactor: move cmd/aether* to cmd/cloudfield*` (section 1), empty-queue
   window.
2. `test: rename contributor test variables, tags and labels` (2-5).
3. `test(dashboard): rename the e2e fixture to cloudfield` (6).
4. `refactor: drop the old name from identifiers and build-only names`
   (15-18).
5. `fix(server): stop sending the old name to GitHub and in the history
   header` (19).
6. Copy sweep share (7, 8, 11, 14): counted in the shared sweep, 0 here.
7. Feature graphic (10), after the owner decision.
8. `docs: name the renamed website repository` (12), after the owner's
   repository rename.
9. Final audit (13), after every group's renames.

Total 8 pull requests owned here. Section 9 rides in `server-host`'s and
`edge`'s pull requests.
