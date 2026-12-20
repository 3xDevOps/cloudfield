# Sessions: names inside and around a session

Group `sessions`. Inventory: `inventory/sessions-containers.json` (42 records),
`inventory/sessions-containers.gaps.json` (10 missed, 5 wrong claims), and what
`installed-system.json` (records 2, 8-10, 12-22, 28), `release-history.json`
(records 6, 9-14, 17, 27, 29, 30, 39, 40) and `coverage.json` (uncovered:
`aether.test` label, `--- AETHER ATTACHMENTS ---`, `_aether_model/_mode`)
say about the same names. Every file:line below was opened on `main` at
`204dfacdd`. "Old" means today's `aether` name, "new" the `cloudfield` one.

Counts (rows in `sessions.json`): 22 of class a (18 rename, 1 alias and
stop, 3 leave: Docker labels, `aether.slice`, VM tap and link names), 10 of
class b (one is the hostname record, which holds no aether name), 0 of
class c, 3 of leftover text, 5 records that belong to other groups. The
5 other-group rows keep their inventory class and are not counted above.
Section 14 is two rows (taps and link left, nft table renamed).

The renames cost 26 pull requests: 25 in the rows of `sessions.json`, plus
the switch gate below, which is no name and has no row.

## Corrections to the inventory

- `coauthors.go:35` *is* passed through `coordhooks.Named`
  (`internal/scheduler/coauthors.go:49`); the sessions record says it is not.
  A Docker container with `cloudfield-internal` already gets the new name in
  that sentence.
- `aether-home-<hash>` is a bind handle, not a data volume: driver `local`
  with `type=none,o=bind,device=<host path>`
  (`internal/runtime/docker.go:413-430`). Renaming it copies no data; the
  installed-system and sessions records both say data must be copied.
- The plan's claim about the image prefix holds only for a reader that does
  not know the new prefix. `LocalOnlyImage` (`internal/runtime/docker_image.go:19-25`)
  decides "never pull". The Docker runtime pulls only when create returns
  not-found (`internal/runtime/docker.go:176-182`), so a stored
  `cloudfield/member-<id>` reference that an old binary reads still works while
  the image is on the host. The VM runtime always resolves a non-local
  reference against a registry unless its base is cached
  (`internal/vmimage/source.go:23-27`): an old binary would fetch
  `docker.io/cloudfield/member-<id>` there. Who owns that Docker Hub
  namespace is not known (check `https://hub.docker.com/u/cloudfield`).
- The terminal fingerprint hashes the whole terminal `runtime.Spec` except
  image, name and keys (`internal/scheduler/terminal.go:336-343`). A changed
  mount, variable or command in that spec makes every member's kept terminal
  look changed, so `startOrCreateTerminal` destroys and recreates it at its
  next start (`terminal.go:351-375`), losing what the member changed in it and
  did not save. Variables set in `createContainer` are added after the
  fingerprint (`internal/scheduler/environment.go:459-473`) and do not count.
- A missing unit reads as stopped: `startLocked` cold-starts a VM whose unit
  `State` is inactive (`internal/runtime/vm/engine.go:391-408`). Nothing locks
  a VM's disks (no `flock` in `internal/runtime/vm` or `internal/vmimage`). A
  binary that looks for the wrong unit name boots a second VM on the disks of
  one still running.
- Saved environment images keep the `aether.*` labels of the container they
  were committed from, including `aether.creation-key`
  (`internal/runtime/docker_image.go:134-136` comment), and a container made
  from such an image inherits them unless the server writes the same key.

## The switch gate (shared by every host-side rename)

Several renames below create host objects that outlive the server process:
VM units, broker units, Docker networks, local image tags, the nft table.
An old binary that meets one of them by the new name cannot find it. Old
binaries come back three ways: the update trial's automatic rollback
(`internal/serverupdate/trial.go:157`, `:374`), a downgrade through
`cloudfield server update --version <tag> --allow-downgrade`, which the
running (new) binary performs after `preflight`
(`internal/serverupdate/preflight.go:102-120`), and a binary someone puts
in place by hand or with `install.sh --version`.

One pull request before any host-side rename:

1. **Write new host names only after the trial commits.** `commitWhenServing`
   commits once SSH is bound and the scheduler has recovered
   (`cmd/aether-server/main.go:501`, `:519-538`; `trial.go:396`). Until then the
   binary reads both names and writes old ones, so the automatic rollback
   (at most `maxTrialBoots = 2` starts or `trialDeadline = 5m`,
   `trial.go:26,30`) never meets a new name. A start that is not a trial
   writes new names at once.
2. **A schema migration is the floor.** Each release that starts writing a
   new host name carries a schema migration; if it has none, the switching
   pull request adds one that records the switch. `preflight` already refuses
   a release whose `store_schema` is below the database's, even with
   `--allow-downgrade` (`preflight.go:114-119`), and an old binary put in
   place by hand refuses to open a newer database (`internal/store/migrate.go:2928`).
   Every stable since `v0.8.7` moved the schema (113, 114, 120 per
   `release-history.json` record 0), so this blocks nothing that is not
   already blocked.
3. **Per-container generation.** The server decides per container which
   names it has, as `containerCLI` already does for the command
   (`internal/scheduler/coordination.go:320-341`): Docker by
   `Inspect().MountTargets`, a VM by its stored `record.Mounts`
   (`internal/runtime/vm/record.go:81`). Today VM sessions always get old
   text (`coordination.go:322-327`); the record makes that check possible.
4. **Add new-name mounts and variables after the fingerprint**, in
   `createContainer`, so the rename does not recreate kept terminals. If a
   change must enter the fingerprinted spec, batch every such change into one
   release and say so in its notes.

**Owner decision (downgrade floor).** (A) Use the schema rule as the floor
(pick: no new mechanism, also stops hand-installed binaries). (B) Add an
explicit "names floor" version to `preflight` and `install.sh` (stops only
the two update paths; decision 3 of the rename plan rejected a floor for the
binaries' layout, not for this). (C) No floor: a downgrade below a switch
can boot a VM twice on the same disks (VM units) or run two omp brokers for
one login (broker units).

Cost: 1 pull request. Risk: medium (it touches the update trial).
Test: `internal/serverupdate/trial_test.go` gets a case that the gate stays
closed until `Commit`; `TestIntegrationRestartWork`
(`internal/server/restart_work_integration_test.go:55`), which already stops
onto the first build "as a rollback does" (`docs/testing.md:323-327`), gets
a variant whose second build is killed before it commits.

## Tests every migration below reuses

- `TestIntegrationUpgradeFromReleaseMidTurn`
  (`internal/server/upgrade_release_integration_test.go:34`, runs with
  `AETHER_UPGRADE_FROM=<release binary>`, `docs/testing.md:345-360`,
  `:419-432`): add, after the update, a second session launched by this build,
  and assert the first session still has its old names and the second the new
  ones. Today it is run only from `v0.9.0-nightly.21` on Docker with `runc`;
  run it from `v0.10.0`, the current stable.
- A downgrade check in the same file: stop this build, start the
  `AETHER_UPGRADE_FROM` binary on the same data directory, expect the schema
  refusal text of `migrate.go:2928`.
- `TestIntegrationRestartAcceptance` and `TestIntegrationRestartScaling`
  (`AETHER_RESTART_FULL=1`, `docs/testing.md:316-321`, command at `:412`): run
  once on the release that switches.
- VM runtime: `make test-kvm` (`vm.mk:78`); `TestKVMSavesAVMAnOlderServerLeftPaused`
  (`internal/runtime/vm/kvm_takeover_test.go:21`) is the model for "a VM an
  older server left, found by the new one".
- Hook and plugin files: `make test-native-hooks` (`Makefile:346-347`).
- `make test-edge-upgrade` and `scripts/update-smoke*` do not touch these names
  (edge and Windows client).

---

## 1. The in-session command: `aether-internal`, its text and its processes

Members: `/usr/local/bin/aether-internal` (path, kept), `/usr/local/bin/cloudfield-internal`
(twin since `v0.8.7`), text in prompts and usage (`internal/scheduler/coauthors.go:30-35`,
`internal/coordcli/children.go:165`, `:190-202`, `internal/coordcli/cli.go:161-425`,
`internal/coordcli/memory.go:19-87`, `internal/coordhooks/guide.go:86-95`,
`:280-294`, `internal/mcpbridge/tools.go:178`), the hook JSON `hook file`
prints (`internal/coordhooks/claude.json:8`, `codex.json:8`, `copilot.json:7`,
`cursor.json:6`, `gemini.json:9`, `generic.sh:13`), and the server's own
execs, which show as `aether-internal` in `ps` (`acpkeeper.ServeArgv(coordtransport.CLIPath, …)`
at `internal/scheduler/acp_keeper.go:49`, `:205`; `internal/runtime/vm/exec.go:194`).

Class a: an agent types it from its role card, `ps` shows it, `ls /usr/local/bin`
shows both. Advice: rename everything we print and exec; keep the old path
mounted forever. The old path stays because hook copies already merged into
member homes call it (`internal/coordtransport/paths.go:26-29`) and are the
member's files. Rewriting them would edit agents' settings and invalidate
Codex hook trust hashes (`internal/coordcli/hook_install.go:199`, Codex:
"trust these exact definitions (repeat after changes)"). Rejected
alternative: rewrite hook files in homes; cost: one edit per member home per
agent, and every Codex user must re-trust.

1. Both names run one binary (`cmd/aether-server/main.go:63`). New: all text
   goes through `coordhooks.Named` with the per-container generation (gate
   item 3), VM sessions included; execs use `CloudfieldCLIPath` where the
   container has it; `hook file` prints `/usr/local/bin/cloudfield-internal`.
   Old: mounted in every container forever, read forever.
2. Update with live sessions: nothing restarts. Containers keep their
   mounts. Text the server sends into an old container (mode switch, wake)
   keeps the name that container has. Keepers already running keep their
   `aether-internal` argv until the session ends.
3. Rollback or downgrade: the old binary prints old text and execs the old
   path, which every container has. Nothing to undo.
4. Half-finished: no state; the change is in text and argv.
5. By hand: nothing.
6. Hard-coded setups: `Bash(aether-internal:*)` approvals in agent settings
   keep matching the old name but not the new one. An agent that now types
   `cloudfield-internal` meets one new approval prompt per member. Hook copies
   in homes keep working. A home hook copied from the new `hook file` output
   fails in a container made before `v0.8.7-beta.15`, which lacks the new
   path (`release-history.json` record 9).
7. Tests: `internal/coordhooks/guide_test.go` golden `old-name.golden` stays
   for the old-container case; add a VM case to the `containerCLI` tests; the
   restart suites already probe through "the staged CLI".
8. Cost 2 pull requests: (1) per-container text, including VM sessions and
   the usage strings; (2) server execs and `hook file` output. Risk low.
9. Moves with the gate's per-container check; MCP tool descriptions share
   the connectors group's description budget.
10. Release step 1.
11. Note: "Agents in new sessions are told `cloudfield-internal`;
    `aether-internal` keeps working everywhere."

## 2. The staged server binary `/opt/aether/aether-server`

Readers: the ACP MCP command (`internal/scheduler/acp_driver.go:635`,
`internal/assistant/assistant.go:564`), the status reporter
(`internal/agentstatus/agentstatus.go:102`, `claude-settings.json`), Codex
(`internal/codexapp/launch.go:52`, `:57`). `ps` in a session shows
`/opt/aether/aether-server mcp` (`evidence/installed/session-ps.txt`, this
session). Class a. Advice: rename with the old path kept mounted.
`docs/mcp-bridge.md:48-53` tells people to register `/opt/aether/aether-server`
in their own agent configuration, and those files live in member homes.

1. New containers also mount the staged binary at `/opt/cloudfield/cloudfield-server`
   (gate item 4). The server passes that path wherever the container has it
   (gate item 3). The old mount stays forever; `mounts.go` reserves
   `/opt/cloudfield` beside `/opt/aether` (`internal/runtime/mounts.go:14-22`, `:101-104`).
2. Live sessions keep their processes. `session/resume` and `session/load`
   pass the MCP command again (`docs/mcp-bridge.md:39-41`), so a resumed ACP
   session in an old container gets the old path.
3. Rollback: the old binary passes `/opt/aether/...`, which new containers
   also have.
4. Half-finished: none.
5. By hand: nothing.
6. Hand registrations keep working. A workspace mount targeting
   `/opt/cloudfield` becomes refused with `target … is reserved`; not known
   whether any exists.
7. Test: restart suites (their probes call the bridge); one unit test of the
   path choice.
8. 1 pull request. Risk low.
9. With 1 and 3 (same mount list).
10. Step 1.
11. "The session's MCP server runs from `/opt/cloudfield/cloudfield-server`."

## 3. The coordination directory `/run/aether`

Members: the mount (`internal/coordtransport/paths.go:8`), its socket and the
files the server writes in it (`co-authors`, `next-command`,
`claude-settings.json`, `status.ts`, `aether.ts`, `plugin.json`, captures).
Met in `ls /run`, `mount`, `ps` (the supervisor script names
`/run/aether/next-command`), the co-author instruction (`coauthors.go:25`,
`:30`), and the error `target "/run/aether" is reserved for aether`
(`mounts.go:104`). Class a. Advice: rename. New containers get the same host
directory at both paths, and the old path is dropped later.

1. Step 1: bind the coordination directory at `/run/cloudfield` too and
   reserve it (`mounts.go:101`). The server picks the path per container for
   `StatusLaunchArgs`, `InstructionLaunchArgs`, `PrepareNativeLaunch`
   (`coordination.go:160-179`, `launch.go:673`, `mode_switch.go:319`), the
   supervisor's `next-command` (`supervisor.go:22`, `:30`) and the co-author
   text. Step 3: stop the old mount in new containers.
2. One host directory serves both paths, so the server writes once. An old
   container's baked supervisor keeps reading `/run/aether/next-command`
   (`evidence/installed/session-ps.txt`).
3. Rollback: the old binary writes the same host directory and passes old
   paths; step-1 containers have them.
4. Half-finished: none (no data moves).
5. By hand: nothing.
6. An agent setting that allow-lists reads of `/run/aether/*` asks once
   more under the new path. omp launched by hand with `-e /run/aether`
   (`hook_install.go` omp note) fails after step 3 in a new container.
7. Tests: the restart suites; `internal/guest/helper/kvm_linux_test.go:146,162`
   mounts `/run/aether` in a VM and needs the second target.
8. 2 pull requests: the second mount at step 1, dropping the old one at step 3. Risk low,
   medium at step 3.
9. With 2 and 4.
10. Step 1; dropping the old mount waits for step 3.
11. "Session files live in `/run/cloudfield`."

**Owner decision.** Drop `/run/aether` from new containers at step 3
(pick: nothing of ours reads it in a container made after step 1) or keep
it mounted forever (a person still sees it in `ls /run`).

## 4. Other paths inside a session

Members: `/run/aether-signing` (`paths.go:18`, `SSH_AUTH_SOCK`,
`internal/scheduler/environment.go:375,379`), `/run/aether-assistant`
(`paths.go:15`), `/run/aether-acp` and `/run/aether-acp-command`
(`internal/acpkeeper/protocol.go:42`, `protect_linux.go:33`), `/run/aether-omp`
(`internal/scheduler/omp_broker.go:27`), `/var/log/aether-dockerd.log`
(`internal/runtime/docker.go:597-609`, `internal/guest/helper/boot_linux.go:21`),
`/tmp/aether-codex/` (`internal/codexapp/launch.go:30`), `/tmp/aether-supervisor`
(`supervisor.go:17`), `/tmp/.aether-setup-<hex>` (`docker.go:54`),
`$TMPDIR/aether-inbox-<run>-ack` (`internal/coordcli/inbox.go:25`, named in
`docs/coordination.md:284`), and the shell `$0` labels `aether-gate`,
`aether-run-supervisor`, `aether-state`, `aether-swap`, `aether-user`,
`aether-dir`, `aether-dockerd`, `aether-mount-check` (`docker.go:499,615`,
`supervisor.go:38,215,222`, `internal/runtime/docker_sudo.go:22`,
`internal/runtime/vm/engine.go:707,730`, `internal/runtime/docker_subpath.go:29`).

Class a: `ls /run`, `echo $SSH_AUTH_SOCK`, `ps` (the first process's argv
shows `/tmp/.aether-setup-…` and `aether-gate`, `evidence/installed/session-ps.txt`),
`docs/environments.md:278` tells people to read the dockerd log,
`docs/harnesses.md:432-433` prints the Codex socket path in an error. Advice:
rename, for new containers only.

1. Each name is read inside the same container by its own staged binary,
   or by the server through a record or exec. The keeper socket path is stored
   (`keeperRecord.Socket`, `acp_keeper.go:25-29`), so either binary reattaches.
   The supervisor state file is the one cross-version read: the server reads it
   by exec (`supervisor.go:215`) and passes it to the swap script (`:222`). New
   code reads `/tmp/cloudfield-supervisor`, falling back to the old file, in
   one shell line. New containers get a symlink `/var/log/aether-dockerd.log`
   pointing at the new log, so the documented command keeps working.
2. Live sessions keep the old names until they end.
3. Rollback: an old binary reads only `/tmp/aether-supervisor`. In a
   container made after the switch it sees no state and does not notice that
   the agent exited, until the session is closed. The gate keeps this outside
   the automatic rollback.
4. Half-finished: none.
5. By hand: nothing.
6. An `IdentityAgent /run/aether-signing/agent.sock` line in `~/.ssh/config`
   breaks in new containers; `SSH_AUTH_SOCK` covers everything that follows the
   variable. `docs/vm-guest.md:584` greps `/run/aether-acp/*/keeper.log`: the doc
   changes with it.
7. Tests: `TestIntegrationRestartWork` (it checks the supervisor across
   restart and rollback); the upgrade test above for the cross-version state
   file.
8. 2 pull requests: Docker side, and the VM helper side (`boot_linux.go`,
   keeper paths in a VM). Risk low; the supervisor fallback is the one read
   path.
9. With 3 (same container spec), behind gate item 4.
10. Step 1.
11. "New sessions use `/run/cloudfield-*` and `/var/log/cloudfield-dockerd.log`;
    the old log path still works."

## 5. `AETHER_*` variables the server sets in sessions

Members: `AETHER_RUN_ID`, `AETHER_ENHANCED`, `AETHER_MANAGED_HOOKS`,
`AETHER_BACKGROUND`, `AETHER_IDLE_WAKE`, `AETHER_ROLE_CARD`, `AETHER_HARNESS`,
`AETHER_SUBSESSION` (`paths.go:38-67`), `AETHER_WORKSPACE_ID`,
`AETHER_ACCOUNT_MEMBER_ID` (`internal/scheduler/scheduler.go:1266-1267`),
`AETHER_CACHE_DIR` (`environment.go:594`). `env` in a session prints them;
`docs/environments.md:649-650` tells setup scripts to use
`AETHER_RUN_ID` and `AETHER_WORKSPACE_ID`. Class a. Advice: alias and stop.
Set both names with the same value, document `CLOUDFIELD_*`, never stop
setting `AETHER_*`.

Why the old name stays set: setup scripts and agent tooling written from
`docs/environments.md:649` read `AETHER_*` and would get an empty value with
no error. The server reads `AETHER_ENHANCED` and `AETHER_RUN_ID` back from
stored container env and VM records (`internal/scheduler/sleep.go:702`,
`internal/runtime/vm/record.go:144`, `vm.go:107`); those keep working
unchanged because the old names stay. Rejected alternative: stop setting
`AETHER_*` at step 3. Cost: every person's script that reads them breaks
silently.

1. Today `createContainer` sets each `CLOUDFIELD_` twin empty
   (`environment.go:469-470`) so a workspace or image variable cannot stand in.
   New: it sets the twin to the server's value. That keeps the anti-spoof rule:
   the server's value wins over a workspace's. Readers take `CLOUDFIELD_`
   first (`internal/envname/envname.go:22-27`), in every staged binary since
   `v0.8.7-beta.15`. Add the three names without a twin to the set.
2. Containers already running keep their environment (empty twins). New
   containers get both.
3. Rollback: an old binary sets empty twins in new containers; readers fall
   back to `AETHER_*`.
4. None.
5. None.
6. A one-off override such as `AETHER_RUN_ID=x aether-internal …` stops
   winning, because `CLOUDFIELD_RUN_ID` is set and read first. Docs say to
   override with the `CLOUDFIELD_` name.
7. Tests: `internal/envname/readers_test.go`; the restart suites.
   `createContainer` runs after the fingerprint, so kept terminals are not
   recreated (`environment.go:459-463`).
8. 1 pull request. Risk low.
9. With 6 (`AETHER_CACHE_DIR` value).
10. Step 1.
11. "Sessions also set `CLOUDFIELD_RUN_ID` and the other `CLOUDFIELD_*`
    variables; the `AETHER_*` names stay."

## 6. The package cache `/aether-cache`

Members: the mount (`environment.go:310`), the tool variables pointing into
it (`environment.go:594-603`, `npm_config_cache` … `npm_config_store_dir`),
`internal/scheduler/harness_update.go:132,142`, `cache.go:371`, and the VM
cache disk mounted there. Met in `df -h` (this session: `/dev/vde … /aether-cache`),
`go env GOCACHE`, `docs/environment-home.md:51-64`. Class a. Advice: rename
with a symlink.

1. New containers mount the same host directory at `/cloudfield-cache` and
   set the variables to it. A symlink `/aether-cache -> /cloudfield-cache`
   made by the root setup script (`UserScript`, `internal/runtime/session.go`)
   keeps paths written into homes working, such as an `~/.npmrc` `cache=`
   line. The symlink is kept forever.
2. Live sessions keep the old mount. The host directory is the same, so the
   cache is shared.
3. Rollback: new containers made earlier keep both.
4. None.
5. None.
6. Tools that stored absolute paths in their own indexes rebuild once (Go
   build cache keys hold paths; not measured). Nested containers that
   bind-mount `/aether-cache` follow the symlink only if their runtime
   resolves it.
7. Tests: `make test-kvm` (the VM cache disk mount); a unit test of the env.
8. 1 pull request. Risk low.
9. With 5 (`AETHER_CACHE_DIR`).
10. Step 1.
11. "The package cache is at `/cloudfield-cache`; `/aether-cache` is a link
    to it."

## 7. Docker container and volume names

Members: prefix `aether-run-` (`internal/runtime/docker.go:31`, applied at
`:168`), the inner names `aether-terminal-`, `aether-login-`, `aether-assistant-`,
`aether-assistant-install-` (`internal/scheduler/terminal.go:57-58`,
`agent_logins.go:247`, `assistant_container.go:189,318`), which together give
`aether-run-aether-terminal-<member>`, `aether-dictation-<owner>`
(`docker_dictation.go:113`), `aether-image-check-<repo>` (`docker_image.go:119-123`),
and volume `aether-home-<hash>` (`docker.go:432-437`). Met in `docker ps`
and `docker volume ls` (`evidence/installed/docker-ps.txt`, `docker-volume-ls.txt`).
Class a. Advice: rename to `cloudfield-run-<name>` with the inner `aether-`
dropped (`cloudfield-run-terminal-<member>`), `cloudfield-dictation-<owner>`,
`cloudfield-image-check-<repo>` and `cloudfield-home-<hash>`.

1. Nothing finds a container by name except two exact-name paths: `Destroy`
   of a leftover image-check container (`docker_image.go:119-123`) and Docker's
   name uniqueness. Containers are found by label (`docker.go:1014-1047`) and
   dictation engines by label (`docker_dictation.go:162`). New code destroys a
   leftover under either name and removes either volume name
   (`RemoveSubpathVolume`, `docker.go:441-448`). Container names are not in the
   fingerprint (`terminal.go:337`).
2. Live containers keep their names until removed. `docker ps` shows both
   prefixes for as long as old ones live.
3. Rollback: the old binary creates old names and finds every container by
   label. A `cloudfield-image-check-*` left by a crash stays until the new
   binary returns. A `cloudfield-home-*` volume handle can leak; it holds no data.
4. None.
5. By hand: nothing.
6. Scripts and monitoring that match `aether-run-*` by name (cAdvisor regexes,
   `docker logs aether-run-…` aliases) miss new containers. No alias exists
   for Docker names.
7. Test: a runtime test that a terminal is created once when a stale
   old-named container with the same creation key exists (`FindByCreationKey`
   returns the first match, `docker.go:1033-1047`); `TestIntegrationRestartWork`.
8. 1 pull request. Risk low.
9. None.
10. Step 1.
11. "New containers are named `cloudfield-run-…`; running ones keep their
    names."

## 8. Docker labels `aether.*` (left, with a reason)

Members: `aether.managed`, `.setup-script`, `.setup-sentinel`, `.nested-docker`,
`.sudo`, `.secret-env`, `.creation-key`, `.fingerprint` (`docker.go:33-44`),
`aether.browser`, `aether.browser.run-container` (`docker_browser.go:20-21`),
`aether.dictation` (`docker_dictation.go:18`), `aether.previous-image`
(`internal/scheduler/environment_image.go:103`), and the contributor label
`aether.test` (`coverage.json`). Class a: `docs/install.md:682`, `:1406`, `:1410`
have operators type `--filter label=aether.managed=true`. Advice: leave.

What breaks if the server stopped writing them: a container made from a
saved environment image inherits that image's `aether.creation-key`. That key
belongs to the terminal the image was committed from
(`docker_image.go:134-136`). A reader that falls back to the old key would
then find the wrong container for that terminal, and so would any old binary.
So `aether.*` must be written on every container for as long as saved
images exist, which is forever. A twin `cloudfield.*` set would add a second
set to `docker inspect` without removing the first. Uninstall and monitoring
filters would also have to keep matching `aether.managed`, because
containers made before the twin never get it: Docker cannot add a label to a
created container. Rejected alternative: add `cloudfield.*` twins and switch
the documented filters. Cost: 1-2 pull requests, two label sets everywhere,
and documented uninstall lines that miss older containers.

**Owner decision.** Leave the labels (pick) or add twins for the typed
filters.

## 9. Docker networks `aether-agents` and `aether-egress`

Members: `docker_network.go:16`, `:22`; error text at `:55-60`; docs
`docs/security.md:128`, `docs/environments.md:752`. Met in `docker network ls`,
`docker inspect` (`evidence/installed/docker-inspect-misc.txt`) and an error
that tells the operator to run `docker network rm aether-agents`. Class a.
Advice: rename to `cloudfield-agents` and `cloudfield-egress`.

1. A container stays on the network it was created on. The egress proxy
   listens on one gateway, the egress network's (`internal/egress/proxy.go:104-128`).
   New: the proxy listens on the gateway of each egress network that exists.
   New containers go on the new networks (gate item 1). When no container is
   left on an old network, the server removes it at start: `docker network rm`
   refuses while it is in use.
2. Live sessions stay on the old networks and keep their proxy.
3. Rollback beyond the gate: the old proxy listens only on `aether-egress`,
   so new-network egress sessions lose outbound access. They fail closed: an
   internal network with no route out (`docker_network.go:18-21`). The
   schema floor keeps this out of reach.
4. Half-finished: both networks exist. Both are valid; nothing to undo.
5. By hand: an operator who made `aether-agents` with their own subnet or MTU
   (allowed, `docker_network.go:51-52`) keeps it. When `aether-agents` has
   non-default IPAM and `cloudfield-agents` does not exist, the server keeps
   using `aether-agents` and prints:
   `docker network create --driver bridge -o com.docker.network.bridge.enable_icc=false --subnet <subnet> cloudfield-agents`
   (pick a subnet that does not overlap the old one while both exist).
6. Firewall rules keyed on the network name or its bridge (docs/security.md)
   miss new containers. Bridge interface names come from network IDs, not
   names.
7. Tests: `internal/runtime/docker_network_integration_test.go` and
   `internal/egress/proxy_integration_test.go` get a case with one container on
   each network; `TestIntegrationRestartWork` with an egress session across
   the switch.
8. 2 pull requests: the proxy serves both gateways; then the switch. Risk
   medium (egress control is a security boundary).
9. Gate.
10. Step 1 (with the gate); the proxy change must merge first.
11. "New sessions use the `cloudfield-agents` and `cloudfield-egress` Docker
    networks."

**Owner decision.** Rename (pick) or leave. Leaving costs nothing; renaming
touches egress control.

## 10. Local image prefix `aether/`

Members: `aether/member-<id>`, `aether/pending-member-<id>`
(`internal/scheduler/environment_save.go:22-30`), the local-only rule
(`docker_image.go:19-25`, `docker.go:189`, `internal/vmimage/source.go:25`),
the source-build tags `aether/browser:test`, `aether/agents:test`,
`aether/edge:test` (`Makefile:40,51,56`, `internal/server/browser_config.go:15`,
`CONTRIBUTING.md:218-219`). Met in `docker images`. Class a. Advice: rename to
`cloudfield/`.

1. Accept both: `LocalOnlyImage`, `isMemberImage` (`environment_image.go:105-107`)
   and the sweeps (`environment_save.go:199-237`) take both prefixes. Write new:
   saves commit to `cloudfield/pending-member-…` and tag `cloudfield/member-…`
   (gate item 1). The member's stored image reference keeps the old tag until
   their next save; the old image is swept as today once nothing uses it.
   Old is read forever.
2. Running sessions keep the image they started from.
3. Rollback beyond the gate: an old binary does not treat a stored
   `cloudfield/member-…` as local. Docker sessions still start while the image
   is on the host. VM sessions fetch it from a registry unless the base is
   cached (`vmimage/source.go:23-27`, `store.go:137`). The schema floor keeps this
   out of reach.
4. Half-finished: a pending tag under either prefix; the sweep removes both.
5. By hand: nothing.
6. Image-pruning scripts that spare `aether/*` would delete `cloudfield/*`
   saved environments. A contributor's `BROWSER_IMAGE=aether/browser:test`
   still works (the prefix stays local).
7. Tests: the environment-save tests in `internal/scheduler`; `make test-kvm`
   for the VM base from Docker.
8. 1 pull request. Risk medium (a wrong rule pulls a member's image name from
   a registry).
9. Gate.
10. Step 1 (with the gate).
11. "Saved environments are tagged `cloudfield/member-…`; older saves keep
    their tag until the next save."

**Owner decision.** Retag existing saved images in place (a data move with
a database update) or let them age out (pick).

## 11. The session slice `aether.slice` (left, with a reason)

Members: `internal/runtime/docker_cgroup.go:15`, `/aether` for cgroupfs (`:40`),
`packaging/systemd/aether.slice`, VM units placed in it (`internal/runtime/vm/unit.go:35-45`),
the freezer path built from it (`internal/runtime/vm/freeze.go:38-41`). Met in
`systemctl status aether.slice`, `sudo systemctl edit aether.slice`
(`docs/install.md:652`), `/proc/<pid>/cgroup`. Class a. Advice: leave.

What concretely breaks with a rename:
- Live containers and VM units cannot change cgroup. While both slices have
  members, each gets `CPUWeight=50` beside `system.slice`'s 100
  (`packaging/systemd/aether.slice`). Sessions then take twice the share the
  slice was made to give them, for as long as an old terminal or session lives:
  days.
- Operators' drop-ins in `/etc/systemd/system/aether.slice.d/` stop applying
  to new sessions.
- The freeze that protects a host out of memory writes
  `<cgroup root>/aether.slice/<unit>/cgroup.freeze` (`freeze.go:38-41`). A new
  binary that composed only the new slice could not freeze old VMs.

A fix is reachable: halve weights during the overlap, copy drop-ins, read
each unit's `ControlGroup`. It changes CPU sharing on every host for days.
The cheaper alias (`cloudfield.slice` linked to `aether.slice`, as
`cloudfield-server.service` is) is likely not available. My recollection is
that systemd.unit(5) excludes slice units from aliasing, but that is not
checked (no man page here). Verify with
`ln -s aether.slice /etc/systemd/system/cloudfield.slice && systemctl daemon-reload && systemctl status cloudfield.slice`
on a test host. The `Description=Aether session containers` text is copy
(see Leftover text); `warnIfUnitOutdated` compares the file byte for byte
(`cmd/aether-server/main.go:621-645`), so a text change prompts every host
to reinstall it.

**Owner decision.** Leave (pick); alias if systemd allows; or rename with
weight halving (3 pull requests, high).

## 12. Micro VM units `aether-vm-<key>.service`

Members: `internal/runtime/vm/unit.go:30`, every kind (`<run id>`,
`terminal-`, `assistant-`, `assistant-install-`, `harness-update-`, `dictation-`:
`internal/runtime/vm/dictation.go:30`), the needrestart rule
(`internal/serversetup/needrestart.go:17-21`, written to
`/etc/needrestart/conf.d/cloudfield.conf` at `:34`), the freezer path
(`freeze.go:38-41`). Met in `systemctl list-units 'aether-vm-*'`, `journalctl -u`,
`docs/environments.md:365`, `docs/dictation.md:113`. Class a. Advice: rename to
`cloudfield-vm-<key>.service`. This is the riskiest rename here.

1. Accept both: the VM record gets a `unit` field (old binaries ignore unknown
   JSON fields). `State`, `Stop`, `Start` and `freezeFile` use the recorded name,
   or `aether-vm-<key>.service` when it is empty. `needrestart.go` writes
   `qr(^(aether|cloudfield)-vm-)`. Write new: VMs started after the gate opens
   record and use the new name. Old is read forever (records of old VMs).
2. Live VMs keep their units through the update (`unit.go:20-22`). The new
   server reattaches by the recorded or derived name.
3. Rollback beyond the gate: an old binary derives `aether-vm-<key>`. It sees
   a VM running under the new name as stopped and cold-boots a second VM on
   the same disks (`engine.go:391-408`). The disks are corrupted. It also
   rewrites the needrestart file without the new prefix, so the next package
   upgrade restarts new-named VMs and ends their sessions. Only the schema
   floor prevents both; this is why the gate decision matters.
4. Half-finished: a record that says new while the unit did not start reads as
   stopped, as today. `--collect` (`unit.go:35-45`) frees the name.
5. By hand: a host whose operator wrote the needrestart line by hand
   (`docs/install.md:164`) gets it rewritten by the server at start
   (`needrestart.go:34`); nothing more.
6. `journalctl -u 'aether-vm-*'` scripts and unit-name monitoring miss new
   VMs.
7. Tests: `make test-kvm`, with a takeover case modelled on
   `TestKVMSavesAVMAnOlderServerLeftPaused`: a VM left running under the old
   unit name is found, frozen, saved and stopped by the new build. Add a unit
   test that a record without `unit` maps to the old name, and a
   `needrestart_test.go` case for both prefixes.
8. 2 pull requests: accept both (record field, freeze path, needrestart),
   then the switch. Risk high: a mistake boots a VM twice on one disk set.
9. Gate; family 11 (the slice stays).
10. Step 2: accept-both in one release, the switch in a later one. The gate
    alone would allow step 1. A separate accept-both release means the code
    that finds VMs by recorded name is running in production before any
    record says new.
11. "Session VMs run in `cloudfield-vm-<key>.service`; VMs started before the
    update keep their unit."

## 13. The omp auth broker

Members: `aether-omp-broker-<id>.service` (`internal/ompbroker/broker.go:104`,
stopped by name at `:170` and before every start at `:251`), the system user
`aether-omp` (`internal/serversetup/omp.go:31`), and `OMP_AUTH_BROKER_TOKEN=aether-session`
(`internal/scheduler/omp_broker.go:73`, seen with `env`). Met in
`systemctl list-units`, the `USER` column of `ps` on the host, `getent passwd`.
Class a. Advice: rename the unit and the token value; leave the user.

1. Unit: `Stop` stops both names, and `start` stops both before it starts the
   new one (gate item 1). Token: any non-empty value works
   (`omp_broker.go:70-73` comment); set `cloudfield-session` in new sessions.
2. A running broker keeps its unit until the account's next broker start
   stops it by either name.
3. Rollback beyond the gate: an old binary stops only the old name, so a
   new-named broker keeps running beside the one it starts. Two brokers
   refresh one account's login. If the provider rotates refresh tokens, one
   of them can sign the member out (not verified for omp's providers).
4. Half-finished: two units after a crash between stop and start; the next
   start stops both.
5. None.
6. Unit-name monitoring.
7. Tests: `internal/ompbroker` unit tests with a fake `Units` that holds an
   old-named unit.
8. 1 pull request. Risk medium.
9. Gate.
10. Step 1 (with the gate).
11. "omp's auth broker runs as `cloudfield-omp-broker-<id>.service`."

**Owner decision (user `aether-omp`).** Leave (pick). Units run as a numeric
uid (`broker.go:268`), so the name only shows in `ps` and `getent`.
`usermod -l` refuses while the user has processes, and brokers run as long as
omp sessions do. An old binary after a downgrade would `useradd` a new
`aether-omp` with another uid (`omp.go:33-40`) and lose access to the files the
broker owns. Alternative: rename when no broker runs, behind the gate (1 pull
request, medium).

## 14. VM network names: taps, proxy link, nft table

Members: `aethervm<n>`, `aethervme<n>`, `aether-vmproxy`, table `inet aether_vm`
(`internal/runtime/vm/network.go:33-41`, template `:169-206`). Met in `ip link`,
`sudo nft list table inet aether_vm` (`docs/environments.md:514`). Class a
(operators).

Taps and the proxy link: leave. Interface names are at most 15 bytes.
`cloudfieldvme16383` is 18 and `cloudfield-vmproxy` is 18; no name with the
brand fits. The firewall tells egress-controlled VMs apart by tap name
(`network.go:33-35`). A binary that does not know a new prefix loads a table
that ignores those taps. Then egress-controlled VMs reach the internet
directly and cloud metadata addresses are not dropped (template `:169-206`).
Alternative: a short non-brand prefix such as `cfvm`. Decision 2 of the
rename plan rejected `cf` as ambiguous, and it carries the same rollback
hole.

Table: rename to `cloudfield_vm`.
1. The new binary loads `cloudfield_vm` with the same rules (tap prefixes
   unchanged) and deletes `aether_vm` in the same transaction.
2. Live VMs are covered at once: the rules match by tap name, which does not
   change.
3. Rollback beyond the gate: the old binary loads `aether_vm` and leaves
   `cloudfield_vm` in place. Both hold the same drops, but the stale table's
   DNS redirect points at the new binary's relay ports
   (`network.go:183-184`), so DNS in VMs fails until the next server start
   that knows both.
4. Half-finished: one `nft -f` transaction; either table exists, or both.
5. None.
6. Scripts running `nft list table inet aether_vm`.
7. `network_test.go` (template), `make test-kvm KVM_SHARD=` network tests
   (`kvm_network_test.go`).
8. 1 pull request. Risk medium.
9. Gate.
10. Step 1 (with the gate).
11. "The VM firewall table is `inet cloudfield_vm`."

**Owner decision.** Leave taps and link and rename the table (pick); leave
all; or a short prefix for all (no brand fits, rollback hole).

## 15. The guest kernel's version string `6.18.63-aether`

Members: `CONFIG_LOCALVERSION="-aether"` (`images/kernel/config-x86_64:6`),
`KBUILD_BUILD_USER=aether KBUILD_BUILD_HOST=aether` (`images/kernel/build.sh:29`,
shown by `/proc/version`), `work=/tmp/aether-kernel` (`build.sh:16`). Met in
`uname -r` in every VM session (this session: `6.18.63-aether`). Class a.
Advice: rename to `-cloudfield`.

1. The kernel is built with `allnoconfig` plus the miniconfig, so there are
   no modules and no `/lib/modules/<release>` to match. Nothing reads the
   string (`git grep` finds only the config line). The next built kernel
   carries the new suffix. The release asset name `aether-vmlinux-x86_64`
   belongs to the releases group.
2. Running VMs keep their kernel. A VM restored from a save keeps it until a
   cold start.
3. Rollback: the old binary installs its own kernel (`ensureVMFiles`,
   `cmd/aether-server/vm.go`); VMs cold-started then show `-aether` again.
4. None.
5. None.
6. Tools that branch on `uname -r` see the same numeric part.
7. `make kernel`, `make test-kvm`.
8. 1 pull request. Risk low.
9. None.
10. Step 1.
11. "Session VMs report kernel `6.18.63-cloudfield`."

## 16. Host install paths `/usr/local/lib/aether` and `/usr/local/libexec/aether`

Members: `DefaultVMKernel = /usr/local/lib/aether/vmlinux` and its `.release`
marker (`internal/server/vmruntime.go:18`), the pinned omp at
`/usr/local/libexec/aether/omp` (`internal/serversetup/omp.go:21`). Met in
`docs/install.md:142` and the removal line `docs/install.md:1417`. Class a.
Advice: rename to `/usr/local/lib/cloudfield` and `/usr/local/libexec/cloudfield`.

1. New binary installs at the new paths. `keepKernel` treats a `vm-kernel`
   other than the default as the operator's own and never updates it
   (`cmd/aether-server/vm.go:112-126`). So `vm-kernel` equal to the old
   default must count as the default too. Old files stay until step 3 removes
   them.
2. Running VMs have their kernel loaded; cold starts use the new path.
3. Rollback: the old binary finds its old path, with another release's
   marker, and installs its own kernel over the network as on any rollback
   today.
4. Half-finished: a new path without its marker reads as "not installed"
   and is installed again.
5. Uninstall: `sudo rm -rf /usr/local/lib/aether /usr/local/lib/cloudfield /usr/local/libexec/aether /usr/local/libexec/cloudfield`.
6. Configuration management that places a kernel at the old path keeps
   working only if it also sets `vm-kernel`.
7. `cmd/aether-server` vm tests; `make test-kvm`.
8. 1 pull request (removal at step 3 counted here). Risk low.
9. Family 13 (omp path).
10. Step 1; removing the old files at step 3.
11. "The guest kernel and pinned omp install under `/usr/local/lib/cloudfield`
    and `/usr/local/libexec/cloudfield`."

## 17. File system names inside a VM

Members: FUSE `aether-home`, type `fuse.aether` (`internal/guest/home/fs_linux.go:68`),
tmpfs `aether-share` (`internal/runtime/vm/monitor_linux.go:160`), ext4 labels
`aether-root`, `-helper`, `-checkout`, `-program`, `-cache`, `-data`
(`internal/vmimage/source.go:91`, `disk.go:69`, `prepared.go:142`, `programs.go:138`,
`cache.go:71`, `store.go:277`), the helper's `/run/aether-guest`
(`internal/guest/helper/root_linux.go:27`, `internal/guest/config.go:35`). Met in
`mount` and `df` in a VM session: in this session `aether-home on /root type
fuse.aether`, and `/run/aether-guest/{data,home,cache,programs,checkouts}`.
Class a. Advice: rename.

1. Nothing reads the labels (no `by-label`, `blkid` or `e2label` in `internal` or
   `cmd`). The FUSE name is set and read only by the helper. `/run/aether-guest`
   is the helper's own. `BrowserSocket` is served by the helper on vsock port
   2001 (`config.go:33-36`), so the server never names the path. New disks get
   new labels at `mkfs`. The helper of a cold-started VM uses the new names.
2. Running VMs and VMs restored from a save keep their helper and names.
   Cache and data disks keep their old label: labels are written at `mkfs` only.
3. Rollback: old binaries write old labels on disks they make; mixed labels
   are harmless.
4. None.
5. None.
6. A backup or `df -x fuse.aether` filter inside a session.
7. `make test-kvm` (helper and disk tests).
8. 1 pull request. Risk low.
9. None.
10. Step 1.
11. "Inside session VMs, mounts are named `cloudfield-*`."

## 18. Hook and plugin names in agents

Members: Gemini hook name `aether-inbox` (`internal/coordhooks/gemini.json:7`),
Copilot plugin name `aether-inbox` (`internal/harness/native.go:97`), OpenCode
plugin ids `aether-mailbox`, `aether-status` (`internal/harness/native_opencode.go:105-106`),
the managed extension file `aether.ts` that omp lists as
`extension-module:aether` (`native.go:77-86`), and the hand-install paths
`plugins/aether.js`, `plugins/aether-mailbox/index.js`, `extensions/aether.ts`,
`hooks/aether.json` (`internal/coordcli/hook_install.go:183-206`). Met in Gemini
`/hooks list` (`docs/harnesses.md:564-565`), Codex and Copilot hook lists, and
OpenCode load errors. Class a. Advice: rename what we write; recognize old
names forever.

1. Managed launches write `cloudfield.ts`, `cloudfield-inbox`, `cloudfield-mailbox`,
   `cloudfield-status`. The installer check (`hook_install.go:183-206`, `:282`, `:329`)
   looks for both file names and both disable entries. Docs give the new
   hand-install names.
2. Live sessions keep the plugin they loaded.
3. Rollback: old managed names come back for new launches; nothing persists.
4. None.
5. None.
6. A person who disabled the managed hook keeps their choice only if it
   follows the rename: `hooksConfig.disabled: [aether-inbox]` in Gemini, or
   `disabledExtensions: [extension-module:aether]` in omp
   (`hook_install.go:282`). The managed launch must treat an old-name disable
   as a disable of the new name. Otherwise the rename turns the hook back on
   against their setting. Hand copies under old file names keep loading.
   Duplicates between a hand copy and the managed copy are prevented by
   `AETHER_NATIVE_HOOK_OWNER` (`internal/coordhooks/pi.ts:31,56`), which
   stays (class b table).
7. `make test-native-hooks`; `hook_install` tests for both names.
8. 2 pull requests: honor old disables and recognize both names; then rename
   managed ids and docs. Risk medium.
9. Family 1 (the command those hooks run).
10. Step 1.
11. "Cloudfield's agent hooks are named `cloudfield-inbox` and
    `cloudfield-mailbox`; a disabled `aether-inbox` stays disabled."

## 19. Home path `/home/aether`, user `aether` and `/etc/sudoers.d/aether`

Members: `HomeDir` (`internal/harness/harness.go:919-926`), the path checks
(`:216-217`, `:929-939`), and `UserScript`. It adds `aether:x:<uid>:<gid>`
and group `aether` when the image has no entry for the uid, and
`/etc/sudoers.d/aether` (`internal/runtime/session.go`, constant `UserScript`).
Met in `echo $HOME`, `whoami` and the shell prompt in an image whose user is
not root and has no passwd entry; `docs/harnesses.md:303` tells people to
put `/home/aether/...` in `CODEX_PATH`. Class a. Advice: rename with a
symlink.

1. New containers mount the member home at `/home/cloudfield` and name the
   added user and group `cloudfield`. `UserScript` adds the symlink
   `/home/aether -> /home/cloudfield`, which stays forever. The checks accept
   both prefixes forever: agent configuration persists absolute paths.
   The sudoers file becomes `/etc/sudoers.d/cloudfield`.
2. One home is shared by containers of both generations. Absolute paths that
   tools write in a new container (`/home/cloudfield/...`) do not exist in an
   old container until it is recreated. Old paths work in both.
3. Rollback: old containers again; the symlink is gone in containers the old
   binary makes, so paths written as `/home/cloudfield/...` break there.
4. None on the host (the mount is per container).
5. None. A workspace variable such as `CODEX_PATH=/home/aether/...` keeps
   working through the symlink.
6. Dockerfiles or setup scripts that `chown /home/aether` act on the symlink.
   `chown` without `-h` follows it, so they change the mounted home.
7. Unit tests for `HomeRelative` and the path check; a Docker integration
   test with a non-root image (`internal/runtime/docker_integration_test.go`)
   checking `$HOME`, `whoami` and the symlink.
8. 1 pull request. Risk medium.
9. Family 20 (paths under the home).
10. Step 1. The path is in the fingerprinted spec, so a kept non-root
    terminal is recreated once (see corrections).
11. "In images whose user is not root, the home is `/home/cloudfield`;
    `/home/aether` links to it."

**Owner decision.** Rename with the symlink (pick), or leave. The symlink
means `ls /home` still shows `aether`.

## 20. `~/.aether/` in member homes

Members: `~/.aether/terminal-images` (`internal/memberhome/image.go:22`),
`~/.aether/terminal-files` (`internal/memberhome/terminal_file.go:21`),
`~/.aether/account/{bin,lib}` (`internal/scheduler/environment.go:744-745`), and
the references the server checks (`internal/scheduler/image.go:125`, `:134`,
`:159`, `:202`). Met in `ls -a ~` and in pasted image paths agents read. Class
a. Advice: rename for new writes; read both forever.

1. New pastes go to `~/.cloudfield/...`. Reference checks accept either
   directory. The account mounts use the new path in new containers.
   Existing files stay where they are.
2. Live sessions keep their mounts and references.
3. Rollback: the old binary writes `~/.aether` again and rejects references
   to `~/.cloudfield/...` that a resumed agent repeats.
4. None.
5. Optional: a person may delete `~/.aether` once it holds nothing they want.
6. `.gitignore` lines with `.aether/` in members' repositories.
7. `internal/scheduler` image reference tests.
8. 1 pull request. Risk low.
9. Family 19.
10. Step 1.
11. "Pasted images and files go to `~/.cloudfield`."

## 21. Signing key file and GitHub key title

Members: `~/.ssh/aether_signing.pub` (`internal/memberhome/signing.go:24`, written
at `:37-60`, uploaded by `gh ssh-key add` at `internal/scheduler/github.go:212`),
the legacy private key name `~/.ssh/aether_signing` (`signing.go:23`, removed by
`RemoveLegacySigningKey`), and the key title `aether <member id>` (`github.go:209`).
Met in `ls ~/.ssh` and on GitHub's key list. Class a. Advice: rename the
file and the title for new connects. This touches git signing, so
coordinate with the git group.

1. Git signs with `user.signingkey = key::<public key>`, not a path
   (`signing.go:155-159`). So the public file is read only by the upload. New
   connects write `cloudfield_signing.pub` and remove the old file. The title
   becomes `cloudfield <member id>`. Keys already on GitHub keep their title;
   whether GitHub lets a title be edited is not known.
2. No effect on sessions.
3. Rollback writes the old file again.
4. Both files after a crash: the next connect removes the old one.
5. None.
6. `allowed_signers` files that name the old file path.
7. `internal/memberhome` signing tests.
8. 1 pull request. Risk low.
9. Group git.
10. Step 1.
11. "New signing keys are titled `cloudfield <member id>` on GitHub."

## Leftover text (copy sweep)

Code strings a person reads, fixed by the copy sweep with no migration:
`internal/scheduler/supervisor.go:138`, `:140` (`[aether] harness exited with
code N`, shown in every session terminal); `internal/runtime/mounts.go:104`,
`:126`; `internal/codexapp/launch.go:73`; `internal/runtime/vm/monitor_linux.go:36`;
`internal/runtime/vm/dictation.go:39`; `internal/egress/proxy.go:98`
(`aether: forward to …`, an agent's HTTP error body); `internal/domain/prompt.go:34-35`
(`--- AETHER ATTACHMENTS ---`, nothing parses it); the plugin console lines in
`internal/coordhooks/pi.ts:47`, `:52`, `omp.ts:58`, `opencode-v1.js:51`,
`internal/agentstatus/opencode-status-v2.js:27`, `status.ts:21`;
`internal/ompbroker/broker.go:249`; `internal/dictation/engine_linux.go:22`;
and the slice `Description=` in `packaging/systemd/aether.slice:2`. That is
19 code lines. Changing
`supervisor.go:138,140` changes the container command, and the
`Description=` changes what `warnIfUnitOutdated` compares; both ship in the
release that carries family 4.

Docs lines that name this group's names, counted with `git grep` over
`docs/*.md` minus `docs/plans/`: `aether-internal` 59, `/run/aether` 30,
other in-session paths 30, `AETHER_*` session variables 21, `aether.*`
labels and keys 19 (includes git keys), `/opt/aether` 18, `aether.slice` 16,
`.aether/` 15, `aether-vm-` 14, `/aether-cache` 11, `aether/` images 9,
networks 5, VM link names 5, `aether_signing` 5, `aether-omp` 4, install
paths 6, `/home/aether` 3, container names 3, hook names 2, volume 1. Each
line changes in the pull request that renames its name. Lines about names
that stay keep the old name and say why.

## Class b: names only programs read

| Name | Why it stays | How a person would see it |
| --- | --- | --- |
| `aether.guest.v1` (`internal/guest/guestpb/guest.proto:6`) | It is the wire method name between server and helper. A rename is a `Protocol` bump (`internal/guest/client.go:27`), and every saved VM with an older helper then needs a cold start. | Capture the vsock gRPC traffic of a VM. |
| Kernel arguments `aether.*` (`internal/guest/config.go:212-221`) | A restored helper ignores keys without its prefix. Both spellings would spend the 2047-byte command line (`config.go:41`). | `cat /proc/cmdline` inside a VM. |
| virtio-fs tag `aether` (`config.go:25`, passed as `--fs tag=` at `internal/runtime/vm/engine.go:578`, mounted by the helper at `internal/guest/helper/root_linux.go:215`) | Server and helper must agree on it, including on restore. | Not in this session's `mount` output. `ps -eo args` on the host shows `--fs tag=aether,…` in Cloud Hypervisor's arguments. |
| ACP names `_aether/keeper/*`, `_aether/delivery`, `_aether/prompt-answered`, `_aether_model`, `_aether_mode`, `clientInfo` `aether`, `aether://room/…` (`internal/acpkeeper/protocol.go:35-39`, `internal/acphost/options.go:130,156`, `conn.go:294`, `items.go:350`) | Keepers outlive server restarts and speak frame version 2 (`protocol.go:26-31`). Stored items are parsed back by prefix. | Read an ACP adapter's debug log. |
| Agent-runtime markers `aether-mailbox-pending`, `aether-mailbox-wake`, `msg_aether_mailbox_context`, `aetherMailbox`, `Symbol.for('aether.opencode.*')`, `__aether*Scope` (`internal/coordhooks/omp.ts:18-28`, `pi.ts:24-28`, `opencode-v1.js:7-8`) | Possibly stored in agents' own session files (not verified). Hand copies and managed copies must agree within one process. | Open an omp, pi or opencode session export. |
| Helper-program variables `AETHER_NATIVE_HOOK_OWNER`, `AETHER_MANAGED_NATIVE_WAKE`, `AETHER_STATUS_OWNER`, `AETHER_BROWSER_CREATION_KEY`, `AETHER_DEVEXEC_CONTROL_GROUP`, `AETHER_ACP_COMMAND_PREFIX_ENV`, `AETHER_ASSISTANT` | Hand copies of the plugins in member homes read the first two directly (`pi.ts:31,35`) to avoid running twice. The rest are set and read by one release's programs (`internal/envname/readers_test.go:21-37`). | Run `env` inside the agent's own shell tool. |
| Browser companion paths `/aether-control`, `/opt/aether-browser`, `/tmp/aether-browser-home`, header `X-Aether-Metadata`, type `application/x-aether-browser-frames` | Baked into the browser image. The server and a pinned `AETHER_BROWSER_IMAGE` can differ (`cmd/aether-server/main.go:317-322`). | `docker inspect` a browser companion. |
| Assistant install path `/opt/aether-assistant` (`internal/scheduler/assistant_container.go:29`) | The assistant's agent installs live there. A move means reinstalling them. | `docker exec` into the assistant container. |
| Temporary and internal names: `/tmp/.aether-devexec-*` (`internal/devexec/control.go:64`), `$TMPDIR/aether-hook-*`, `/tmp/aether-github-oauth.lock`, `.git/index.aether`, `.aether-file-*` (ignored by `internal/gitengine/diffwatch.go:318`), `aether-gitconfig-*`, `.gitconfig.aether-tmp`, `<file>.aether-new`, host staged files `aether-server-<digest>` | Each is written and read by one program. Renaming `.aether-file-` would make an old binary's diff watcher show temporary files as changes. | `ls -a /tmp` in a session right after the step; `ls` the data directory. |
| Session hostname (record "Session hostname, user and process identity") | It holds no aether name: `hostname` prints `run-<id>` in a VM (`internal/runtime/vm/engine.go:519`) and the container ID in Docker. Listed so it is accounted for. | `hostname` in a session. |

## Records that belong to other groups

| Record | Group |
| --- | --- |
| MCP server name `aether`, tools `aether_*`, `mcp__aether__aether_report` | connectors |
| Commit identity `aether@localhost`, `<member>@aether.local`, `aether:` subjects | git |
| `aether.*` git config keys, `refs/aether/*` (both records), `aether-prepared`, `aether/run-` | git |
| `ghcr.io/3xdevops/aether-standard`, `aether-browser` | releases |
| SSH subsystems (`aether-attach`, `aether-events`, `aether-acp`, `aether-run-ssh`), extensions and banner (gaps record) | edge / server-data (protocol). The task assigns those groups no protocol names, so this needs an owner. |

## Not known

- Whether systemd allows aliasing a slice unit (family 11). Find out with the
  `ln -s` check above on a test host.
- Who owns the Docker Hub namespaces `aether` and `cloudfield` (family 10).
- Whether omp, pi or opencode persist the mailbox `customType` in their
  session files (class b row). Read an exported session after a wake.
- Whether a kept terminal that is *running* is re-fingerprinted on reattach;
  `startOrCreateTerminal` checks only on start (`terminal.go:351`).
- Whether GitHub lets a signing key's title be edited (family 21).
- Whether omp's providers rotate refresh tokens, which decides how bad two
  brokers are (family 13).
- How long containers made before `v0.8.7-beta.15` can still be running on
  some server (family 1, `hook file`). A server can count those that lack
  `/usr/local/bin/cloudfield-internal` with
  `docker ps -q --filter label=aether.managed=true | xargs docker inspect --format '{{.Name}} {{range .Mounts}}{{.Destination}} {{end}}' | grep -v cloudfield-internal`.
