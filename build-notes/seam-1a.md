# Seam 1a re-check against HEAD 6f177c29b

Read only; nothing built or run except `python3 -I /tmp/mm/seam1a_mig.py`, which
counts the string literals in `var migrations` and numbers them. Every
`path:line` below was read at this HEAD. Where I list a function but did not
read its body, the entry says **not read**.

Plan and evidence read: `docs/plans/2026-11-27-multi-machine.md` "Calls to a
host" (:327), "5. State" (:684, Placement row), "6. Failure" (:797-947), phase 1
table (:1124); `research/2026-11-27-multi-machine/evidence/01-capacity-and-vm-runtime.md`
§0, §6 (:250-309), §7.

---

## A. The `runs` table and what a new column touches

### Created and altered (internal/store/migrate.go)

`migrations` is a `[]string`; entry i is schema version i+1 (migrate.go:15-18).
It has **125 entries; the current highest version is 125** (v125 at
migrate.go:2842-2844, `ALTER TABLE launch_intents ADD COLUMN limits`).
`SchemaVersion()` is `len(migrations)` (migrate.go:2871). A new migration is
**v126** today; re-check right before merge (memory note: number races).

| Version | Line | What it does to `runs` |
| --- | --- | --- |
| v1 | :47 | `CREATE TABLE runs`; indexes :61-63 |
| v3 | :129 | add `profile_snapshot_id` |
| v4 | :138 | add `protected` |
| v9 | :251 | add `tool_snapshot_id` |
| v11 | :299 | add `reason` |
| v12 | :439, :442, :460-463 | `DROP TABLE runs`, `CREATE TABLE runs` again (session collapse), `INSERT INTO runs SELECT * FROM runs_migrate`, indexes |
| v15 | :608 | drop `tool_snapshot_id` |
| v16 | :618 | add `title` |
| v17 | :623-624 | add `last_commit`, `last_commit_at` |
| v18 | :630 | add `harness_session_id` |
| v21 | :658-659 | add `account_member_id`, backfill |
| v26 | :715-718 | add `base_commit`, `base_branch`, `base_source`, `base_checked_at` |
| v31 | :955 | add `archived_at` |
| v46 | :1373 | add `home_member_id` |
| v48 | :1419 | add `outcome_unseen` |
| v51 | :1533-1534 | add `acp`, backfill |
| v56 | :1562 | add `finish_unopened` |
| v57 | :1568 | add `status_changed_at` |
| v59 | :1585 | add `model` |
| v61 | :1607-1609 | add `requested_account_member_id`, `fallback_disabled`, `fallback_order` |
| v68 | :1763-1767 | four indexes; add `swarm_run` |
| v69 | :1779-1780 | add `activity`, `status_seq` |
| v72 | :1798-1799 | add `review`, `review_changed_at` |
| v78 | :1914 | add `via` |
| v87 | :2066-2068 | add `children`, `children_set_by`, `child_refused` |
| v92 | :2213-2215 | add `cpu_limit`, `memory_limit_bytes`, `pids_limit` |
| v93 | :2220 | add `effort` |
| v96 | :2285 | drop `child_refused` |
| v97 | :2290 | add `permission` |
| v99 | :2345, :2393 | backfill `children`; drop `swarm_run` |
| v110 | :2593-2594 | add `refused_model`, `model_error` |
| v114 | :2668 | add `linear_issue_url` |
| v117 | :2699, :2702 | add `account_login`, `account_login_per_use` |
| v122 | :2802-2803 | add `spare`; `CREATE VIEW visible_runs AS SELECT rowid, * FROM runs WHERE spare = 0` |

Things a v126 `ALTER TABLE runs ADD COLUMN` must respect:

- **`visible_runs` is `SELECT rowid, *`** (migrate.go:2803). Every member-facing
  read goes through it: `runTable()` returns `visible_runs` unless the handle is
  `WithSpares()` (runs.go:231-236, sqlite.go:33). `runCols` names
  `runs.<column>` against that view (runs.go:194-200, :207-214). **No migration
  after v122 has added a column to `runs`**, so nothing in the repo has yet
  proved that a new column shows through the view. I did not run SQLite to
  check. The v122 comment (migrate.go:2796-2800) only covers a rebuild of
  `runs` (drop the view first). The 1a test must read the new column through a
  plain `store.Open` handle (the view), not only through `WithSpares()`.
- `foreignKeysOffMigrations` (migrate.go:2867) and
  `existingDatabaseMigrations` (migrate.go:2851-2854) are not needed for a
  plain `ADD COLUMN ... NOT NULL DEFAULT`.
- The scheduler's store is `s.db.WithSpares()` (server.go:477), so the
  scheduler's `ListActiveRuns` includes spare sessions.

### How migrations are tested

- Unit, per migration: `openLegacy(t, path, n)`
  (internal/store/workspace_migration_test.go:28-38) writes a database built by
  `legacyImage` (:52-104), which **applies the first n entries of the
  `migrations` slice by hand** to a raw SQLite file (`raw.Exec(migrations[i])`
  :85, inserts the `schema_migrations` row :88) and caches the image per
  version. The test seeds rows in the old shape, closes, then calls
  `store.Open(path)`, which runs the migration under test. Newest example:
  `TestSteerLostSourceMigrationFromV122`
  (internal/store/auto_allow_migration_test.go:14-45). Others:
  `TestRunBaseProvenanceMigrationFromV25` (run_base_test.go:140),
  swarm_migration_test.go:8, watch_migration_test.go:8.
- Integration: `TestIntegrationUpgradeFromMainWithoutTheEdge`
  (internal/server/upgrade_integration_test.go:170). `mainMigrations` (:39-69)
  **parses internal/store/migrate.go with go/parser and takes the first 44
  entries** (`mainSchemaVersion = 44`, :34); `seedMainDatabase` (:71-101)
  applies them and seeds; then `server.New` on that data directory. Same
  pattern at v110: `migrationsThrough`
  (workspace_access_upgrade_integration_test.go:36-64,
  `preAccessSchemaVersion = 110` :31).
- **No test obtains a database from an older release binary or a checked-in
  file.** Searched `schema_migrations` in `*.go`, `*.sh`, `*.yml`, `Makefile`;
  the only other hit, internal/serverupdate/trial_test.go:210, inserts a bare
  version row. Every "old database" is rebuilt from the append-only slice.
- A 1a test therefore is: `openLegacy(t, path, 125)`, seed runs of each status
  (and a spare), `Open`, assert every row reads `machine == ""` and
  `generation == 0` through both handles.

### Go code a new column must be added to

| What | Where |
| --- | --- |
| `domain.Run` struct | internal/domain/domain.go:891 (`Worktree` :949, `Spare` :959) |
| Insert | `createRun`, internal/store/runs.go:66; the `INSERT INTO runs (...)` column list, placeholders and arguments :119-131. Used by `CreateRun` :50, `CreateRunWithID` :57, `CreateRunForIntent` (launch_intents.go:253) |
| Column list every read uses | `runCols`, runs.go:194-200 |
| Scan | `scanRun`, runs.go:150-190 (order must match `runCols` + the 7 trailing computed columns of `runSnapshotQuery` :207-214) |
| Whole-row update | `UpdateRun`, runs.go:369 (`UPDATE runs SET ...` :419). Placement "is never rewritten" (plan :900), so it should **not** be added here; a narrow setter beside `ClearRunWorktree` (runs.go:492) or `SetRunAccount` (run_accounts.go:39) fits |
| Store interface | internal/store/store.go:137 (`ListActiveRuns`); a new setter or list method goes into this interface and the scheduler's fakes (internal/scheduler/fakes_test.go) |
| Spares | `ClaimSpareRun` internal/store/spare.go:20, `ListSpareRuns` :69. **Not read**: check whether either has its own column list |
| Wire | `protocol.Run`, internal/protocol/wire.go:15; `RunFromDomain` :284. The struct comment says "server-side host paths never appear on the wire" (:12-14); a machine name is new exposure and belongs to 1b's Machines page, not 1a |
| `merge_rows.go` | Not relevant: its `runs` statements rewrite member-id columns only (internal/store/merge_rows.go:51-57) |

---

## B. Every place that reads "not here" as "gone"

The scheduler has two kinds of loop, and the difference decides the 1a work:

- **Kind D** (database or directory driven): lists runs from the store or files
  from disk and acts on the local runtime or local files. These act on a run
  whether or not this process supervises it. **Each needs its own rule in 1a.**
- **Kind M** (map driven): iterates `s.runs`, the in-memory map of supervised
  runs (internal/scheduler/scheduler.go:430 `supervised`). A run reaches the
  map only through launch or recovery. If 1a's recovery never puts a run of
  another machine in the map, every Kind M loop skips it without a change. They
  need rules in 1c, when a host's runs are supervised.

Runtime column: **both** = the code runs for container and VM sessions;
**VM** = behind a type assertion only the VM runtime satisfies.

The not-found signal is one sentinel, `runtime.ErrNotFound`
(internal/runtime/runtime.go:25). For a VM, `find` and `inspect` answer from
`<data dir>/vm/<key>/vm.json` on this machine (internal/runtime/vm/lifecycle.go:560-563,
:595-600), so a VM on another machine is `ErrNotFound` here today.

### B.1 Recovery at start (all Kind D; all both runtimes unless said)

| # | E1 | Where | Trigger | What it does |
| --- | --- | --- | --- | --- |
| 1 | 1 | `recoverRuns` recovery.go:702-772; `ListActiveRuns` :703 | Every start | Recovers every non-terminal row, 4 at a time (`runRecoveryConcurrency` :32), no filter |
| 2 | 2 | `recoverSupervised` recovery.go:1479-1483 | Active row, sidecar unreadable | `interrupt` (:1442): status `interrupted`, reason `server restarted` (:1450), sidecar removed |
| 3 | new | recovery.go:1496-1499 | Sidecar has no `container_id` | `recoverUnstarted` (row 5) |
| 4 | 3 | recovery.go:1544, :1554-1556; `didNotSurvive` :1696-1733 | `Runtime.Inspect` returns `ErrNotFound` | Commits `wip: <task>` and publishes the branch from the local checkout (`preserveRecoveryWork` :1297-1343), `Destroy`, then `finishDestroyPending` (:1237; `interrupted`, `server restarted` :1268) or `interrupt` (:1732) |
| 5 | 4 | `recoverUnstarted` recovery.go:1369-1431; `FindByCreationKey` :1380 | Row `queued`/`provisioning` (:743-744), or row 3 | Finds a container by run id on the local runtime, destroys it, `interrupt` (:1430). A lookup error other than not-found keeps a destroy-pending owner (:1397-1411) |
| 6 | new (E1 named it under "what marks a session lost") | `finishRecoveredExit` recovery.go:1579-1585 | Recorded or observed exit code > 128 with no kill, report or usage limit | `didNotSurvive`. A VM whose unit is gone is given 255 by `inspect` → `lost` (vm/lifecycle.go:565-574, :398-415, `lostExitCode` :33) |
| 7 | new | `recoverAsleep` sleep_recovery.go:15-41 | Sidecar says asleep | `ErrNotFound` → returns false → row 4. Found and running with no saved memory → `stopRecoveredAsleep` (:48) saves or stops it |
| 8 | new | `attachAndSupervise` recovery.go:1873; `Runtime.Attach` :1924; failures :1935, :1947 → `cleanupFailedRecoveryAttachment` :1808-1838 | Container inspected fine, but **Attach returns any error**, or the agent resume fails | Marks destroy-pending, preserves work, **destroys the container**, ends the run `interrupted`. Not limited to `ErrNotFound` |
| 9 | new | recovery.go:1518-1520 | Unfinished account move, row already on the new account | `didNotSurvive` on the old container |
| 10 | new | recovery.go:1562-1569; `adoptLiveSidecar` :596 | Inspect fails with any other error | Keeps the run: adopts it without attaching, starts the exit waiter. **This is the existing "inconclusive" precedent** |
| 11 | new | recovery.go:739-740; `sleepFrozen` vm_freeze.go:271; `needGuest` :244 | Each recovered run | Reads the local frozen list and local VM memory. VM only (`FreezeRuntime` assertion :245, :262) |
| 12 | 5 | `cleanupTerminalSidecars` recovery.go:780-1006 (called :766 and hourly, scheduler.go:1057) | Every `*.json` in the state directory | (a) sidecar with no row: `cleanupLeftoverContainer` destroys by recorded id (:808-818; :1677-1694). (b) terminal row, not retained: same (:886). (c) retained and asleep: `Inspect`, only not-found counts (:935-950). (d) retained: `Wait` probe 50 ms; **`ErrNotFound` or a clean return → destroy, sidecar removed, reason `retained container unavailable`** (:953-967). `Destroy` not-found is success (:1687) |
| 13 | 6 | `cleanupTerminalCreationKeyContainers` recovery.go:1011-1091; `ListRunsByWorkspace` :1018 | Start; terminal row with no sidecar | `FindByCreationKey` (:1030); not found → nothing. Found → evidence, destroy |
| 14 | new | `removeLeftoverSpares` spare.go:464-492 (scheduler.go:980); `removeSpareRun` :275-304 | Start; every spare row | Deletes the spare's run (`DeleteRun` :290) |
| 15 | new | `recoverDevelopment` development_lifecycle.go:359-399 (scheduler.go:985) | Start; Kind M | Terminals and browser of each entry in `s.runs`, 8 at a time, 30 s per step (`recoveryStepTimeout` recovery.go:36) |
| 16 | new | `collectStagedBridges` coordination.go:533 (recovery.go:768-771) | Start | Removes staged bridge builds no surviving sidecar names. **Body not read** |
| 17 | new | `recoverTerminals` terminal.go:1041 | Start | Member environment terminals, not sessions. The plan keeps them on the primary (plan :1136-1138). Out of scope; listed so nobody adds a rule |

### B.2 Supervision between sweeps (Kind M; reached per supervised run)

| # | E1 | Where | Trigger | What it does |
| --- | --- | --- | --- | --- |
| 18 | new | `superviseWait` supervise.go:64-82; `waitForExit` :28-57 | `Runtime.Wait` returns `ErrNotFound` | "the one non-success result that proves this run can no longer be supervised": exit code -1, run finalized. Any other error retries forever, 50 ms to 1 s. Both |
| 19 | new | `retryDestroyPendingLocked` supervise.go:408-467; not-found :427-441 | Destroy-pending owner with no container id, on each tick through `sweepRetained` (:345-380) | `FindByCreationKey` not found → preserve work, `finishDestroyPending` → active row becomes `interrupted` (recovery.go:1267-1272). Both |
| 20 | new | `WakeRun` sleep.go:88; not-found :361-366; `finalizeAsleep` :993 | `startAsleep` returns `ErrNotFound` | Session ends: "the session's container was removed while it slept". Both |
| 21 | new | `restoreAsleep` sleep_vm.go:267-329 | Restore of a saved VM fails | Not-found returned up (:286) → row 20. Otherwise inspects (:296); an exited VM has its **saved memory discarded by `Stop`** (:328) and starts from disk. The plan cites this (plan :346-349). VM |
| 22 | new | sleep_vm.go:187 | A save failed | Not-found or exited → `unmarkAsleep`, no reattach. VM |
| 23 | new | `Relaunch` recovery.go:46; :431-435 | Reopen of a closed session whose container is not found | `expireRetainedLocked`: the kept sandbox is released. Both |
| 24 | new | usage_fallback.go:214-218 | Account move probes the old container | Not-found → exit code -1. Both |
| 25 | new | `captureStoppedVM` evidence.go:111-128 | Evidence capture needs a stopped VM booted | `FindByCreationKey` not found → note "VM is gone with its work" (`workUncapturedReason`), **cleanup goes ahead**. VM (`CaptureRuntime` :112) |
| 26 | new | steer.go:101, :1034, :1314, :1326; supervise.go:308, :461, :541; account_revoke.go:338; sleep_vm.go:567; usage_fallback.go:934, :1034; launch.go:791 | Kill, close, delete, move, launch failure | `Stop`/`Destroy`/`Pause` returning `ErrNotFound` is treated as done. Person-initiated, not a sweep, but with a VM elsewhere each would "succeed" locally and release the run while the VM lives. Both |

### B.3 The supervisor tick (scheduler.go:1038-1052, every `PollInterval`, at most 1 min)

| # | E1 | Where | Kind | What it does |
| --- | --- | --- | --- | --- |
| 27 | new | `checkStalls` supervise.go:590 | M | Parks a quiet run as needing attention from driver and file activity. Both |
| 28 | new | `sleepIdle` sleep.go:625-668; `launchedEnhanced` inspects :701 | M | Sleeps idle runs. Both |
| 29 | new | `sweepSpares` spare.go:426-458 | M | Removes a ready spare when `s.runs[sp.run] == nil` (:442). Both |
| 30 | new | `refreshActivities` activity.go:390 | **not read** | |
| 31 | new | `finishOverdueReports` reported.go:529 | **not read** | |
| 32 | new | `sweepRetained` supervise.go:345-380; `expireRetained` :473 | M | Row 19; expires kept sandboxes; finalizes observed exits |
| 33 | new | `drainEvidencePublications` evidence.go:570 | **not read** | |
| 34 | new | `tickUpdates` serverupdate.go:33; `working` :159-180 | D (read only) | Counts every active row as busy for the idle-update check. Host-neutral |
| 35 | 14 | `checkOOMKills` oomwatch.go:70-88; `checkOOMKill` :100-125 | M | Reads the container's cgroup through `InitPIDRuntime` (:101); not-found only forgets the counter (:111). Both |
| 36 | 11 | `leaveRevokedAccounts` account_revoke.go:136-158 | D, gated by `s.runs[run.ID]` (:144-147) | Skips a run this process does not supervise |
| 37 | new | `reclaimDiskLocked` reclaim.go:69; `reclaimClosed` :158; `DropKeptCheckoutDisks` :160 | M + local disk | Frees this machine's disk: spares, closed sandboxes, caches |

### B.4 The hourly pass (scheduler.go:1053-1061) and start (scheduler.go:1024-1028)

| # | E1 | Where | Kind | What it does |
| --- | --- | --- | --- | --- |
| 38 | 7 | `sweepCheckoutsHeld` supervise.go:755-917; `ListActiveRuns` :764, `ListRunsByWorkspace` :790 | D | For each **terminal** run past the TTL: evidence, `Git.RemoveRunCheckout` on this machine (:878), clears `runs.worktree`, removes the sidecar (:907). Active runs' worktrees are protected by path (:769-774). Both |
| 39 | 5 | `cleanupTerminalSidecars` | D | Row 12 again |
| 40 | 18 | `closeIdleRuns` idle_close.go:46-72 | M | 7-day idle close; wakes a sleeping VM first (:62). Both |
| 41 | 8 | `sweepScratch` scratch.go:74-135; `ListActiveRuns` :93 | D | Removes `scratch/`, account-config and `scheduler/vm-databases/<run>` directories no active row, supervised run or sidecar owns (:98-128). An active row protects its directories whatever machine it is on |
| 42 | new | `sweepBrowsers` development_lifecycle.go:236-262; `browserSessionEnded` :294-312; `containerGone` :314-320 | D (journals on disk) | Removes a journaled browser companion when the session's container is **not found** on the local runtime, even for an open run. Both |
| 43 | new | `sweepCaches` cache.go:226; `cacheOwnershipSnapshot` :52-60; `SweepImages` :232 → vm/sweep.go:5 → vmimage/store.go:400-441 | D | Member caches are protected by active rows (host-neutral). VM image sweep is by hard-link count on this machine's files |

### B.5 Watchers started after recovery (scheduler.go:949-952, :996-1010)

All Kind M or local-measurement, all **VM only** (each returns at once without
the VM runtime's interface).

| # | E1 | Where | What it does |
| --- | --- | --- | --- |
| 44 | new | `watchVMBrake` vm_freeze.go:78-108; `brakeVMMemory` :119; `settleFrozen` :160 | Freezes and thaws local VMs by this machine's memory. On start it adopts `vms.Frozen()` (:83) and on stop thaws all (:90-96). The plan's group freeze must not be undone by it (plan :804-815) |
| 45 | new | `watchVMMemory` vm_memory.go:40; `checkVMMemory` :77; `saveIdleVMs` :167; `memoryCandidates` :270; `saveForMemory` :327; `wakeSavedForMemory` :535 | Saves VMs from `s.runs` to free **this** machine's memory, wakes them later |
| 46 | new | `watchVMDisks` vm_disks.go:36; `guardVMDisks` :58-96; `holdGrowingVMs` :99-123; `releaseHeldVMs` :162 | Pauses the sessions whose local disks grow. A VM id it cannot match to `s.runs` is logged as "a VM that is not a session" and left alone |
| 47 | new | `watchVMCPU` vm_cpu.go:54; `readVMCPU` :76 | Stats reader |
| 48 | 12, 13 | `claimedMemory` capacity.go:309; `measureCapacity` :353; Docker `Capacity` runtime/docker_capacity.go:38; engine-id check runtime/docker_disk.go:183-189 | Admission measures this machine only |
| 49 | new | `Scheduler.Machine` machine.go:120; `Scheduler.VMs` :141 (from #1224) | Stats readers for the capacity page |
| 50 | new | internal/sysstats/sampler.go:229 → vm/stats.go:82; `attributeStorage` internal/server/storage.go:149 | Stats readers; a container with no row is skipped, not removed |

### B.6 Outside the scheduler

| # | E1 | Where | What it does |
| --- | --- | --- | --- |
| 51 | 9 | `recoverListeners` internal/coord/socket.go:260-316 (called coord.go:337); `ListActiveRuns` :270 | Keeps the socket directory of every active or retained run; **removes every other run's directory and retires its mailbox** (:308-314). An active row protects it whatever its machine |
| 52 | 10 | `scan` internal/adapter/manager.go:85-99 | Taps every `running` row |
| 53 | 15 | internal/sshd/forward.go:74; `ContainerAddr` scheduler.go:1091-1101 | Port forward dials a local address |
| 54 | 16 | launch.go:500 (`createCheckouts`, repos.go:58), :588 (`StartDiffWatch`) | Launch uses the local git engine |
| 55 | 17 | internal/server/server.go:326 (one store), :340/:347 (one runtime), :385-386 and :494 (one repos and checkouts directory) | Wiring |
| 56 | 19 | internal/children/dispatch.go:46; `ChildCounts` internal/store/children.go:294 | Slot count is from the database; host-neutral |
| 57 | 20 | `sidecarPath` state.go:667; `terminalSidecarPath` :674; `sidecar` struct :457 (`container_id` :462) | Sidecars are under this machine's state directory. The plan keeps them on the primary (plan :692) |
| 58 | new | VM engine `settle` vm/lifecycle.go:213-240; `endLinger` :195-207; `allocateNet` vm/network.go:92-118 | Walks this machine's `vm/` directories only (`keys` vm/record.go:207-224). **It never consults the database**, so it has no "row without VM" or "VM without row" rule today. There is no orphan sweep of VM directories, units or taps in `internal/runtime/vm`; a VM is removed only by `destroy` (vm/lifecycle.go:420-463). The plan's "a VM the primary does not know is held and listed" (plan :892) is therefore new host code, not a change to an existing sweep |
| 59 | new | `ShareDetachedHistory` internal/gitengine/snapshot_retention.go:453 (server.go:872); `extraKeys` gitengine/repos.go:21 | Walk `checkouts/` for diff-history stores, which stay on the primary (plan :689). No rule needed |
| 60 | new | Other `ListActiveRuns` readers: internal/overlap/index.go:246, :282; internal/sshd/account.go:103, admin.go:238, merge.go:313, role.go:90, workspace_access.go:170; scheduler/agent_logins_launch.go:574, coauthors.go:320; `ListRunsByWorkspace` at sshd/settings.go:53, scheduler/workspace_delete.go:39 | Database readers. agent_logins_launch.go:574-590 was read (in-use check, host-neutral); **the rest were found by grep and not read** |

### Counts

- E1 §6's 20 entries: **20 found, 0 gone.** 16 are at clearly different lines;
  4 are within a few lines of the plan's (9 coord, 10 adapter, 13 engine-id,
  and the sshd half of 15).
- **40 entries are new to the list** (rows tagged "new" above: 3, 6-11, 14-34,
  37, 42-47, 49-50, 58-60). 5 of them are listed but their bodies were not
  read (16, 30, 31, 33, and part of 60).
- Files not walked for this: `terminal.go`, `dev_terminal.go`,
  `assistant_*.go`, `harness_update.go`, `environment_save.go`, `cache.go`
  beyond :45-75 and :226-262. Their `ErrNotFound` checks (list from
  `grep -n 'runtime\.ErrNotFound' internal/scheduler/*.go`) concern member
  terminals, the assistant and updaters, which the plan keeps on the primary.

---

## C. Recovery order and timing at server start

1. `cmd/aether-server/main.go:423` `server.New(...)` opens and migrates the
   store (server.go:326) and builds the one runtime (:340-379) and scheduler
   (:476).
2. main.go:471 `trial.Migrated()` starts the update deadline; zero when this
   start is not an update's trial (internal/serverupdate/trial.go:317-331).
3. **The 5-minute deadline is enforced in two places.**
   `trialDeadline = 5 * time.Minute` (trial.go:30).
   - In this process: main.go:475-483, `time.AfterFunc(time.Until(deadline))`
     calls `trial.Expire()` (trial.go:337-344) and then **`os.Exit(1)`**, "rather
     than cancelling ctx: a start stuck somewhere that ignores ctx would
     otherwise never end" (main.go:468-470).
   - At the next start: `Boot` rolls back when the stored deadline has passed
     (trial.go:286-287) or after `maxTrialBoots = 2` uncommitted starts
     (trial.go:26, :280-285).
4. main.go:487-500: VM files installed, bounded at 2 min.
5. main.go:501 `go commitWhenServing(...)`: waits for the SSH listener
   (:522-528), then for `srv.Recovered()` (:531-535), then `trial.Commit`
   (:536). `Recovered` is `sched.RecoveryReady()` (server.go:785,
   scheduler.go:937-941).
6. main.go:505 `srv.Run(ctx)`. `Run` starts `sched.Start` in its own goroutine
   (server.go:889-895) beside the SSH server (:896-), so SSH serves during
   recovery.
7. `Scheduler.Start` (scheduler.go:944), in order, each blocking the next:
   brake watcher goroutine (:949-952); `EventSeq` (:964); usage-limit
   subscription (:969); **`recoverRuns` (:976)**; `removeLeftoverSpares`
   (:980, starts goroutines, does not wait); `recoverTerminals` (:981);
   `recoverDevelopment` (:985); **`close(s.recoveryReady)` (:989)**. The disk,
   memory and CPU watchers and the tick loop start only after that
   (:996-1031).
8. `recoverRuns` (recovery.go:702-772): one goroutine per active row behind a
   4-slot channel (:723), `wg.Wait()` for **all** of them (:752), then
   `refreshActivities`, `cleanupTerminalSidecars`,
   `cleanupTerminalCreationKeyContainers`, `collectStagedBridges` (:765-771),
   all inside the deadline.

So "recovered" today means every active row finished `recoverUnstarted` or
`recoverSupervised`, and one row that blocks holds a slot. A row that waits on
a machine would hold the update's commit and, past 5 minutes, exit the
process and roll the update back, database copy included
(docs/failure-handling.md:45, :1030-1035). "Recovery that does not wait for
hosts" has to mean: a run of another machine is never given a slot.

Launches and some calls wait on `recoveryReady` (launch.go:629,
agent_logins_launch.go:564, account_revoke.go:107 and :123,
usage_fallback.go:408, recovery.go:1646).

### Tests a "no host: nothing changes" test can extend

| Test | Where | Pins |
| --- | --- | --- |
| `TestRebootRecoveryContainerGone` | internal/scheduler/recovery_test.go:328 | Row 4: container gone → interrupted |
| `TestRebootRecoveryQueuedAndMissingSidecar` | recovery_test.go:485 | Rows 2 and 5 |
| `TestRecoveryUnstartedLookupFailureKeepsSyntheticOwner` | recovery_test.go:620 | Row 5's inconclusive branch |
| `TestRecoveryAttachesRunningContainerWithoutWaiting` | recovery_test.go:2651 | Attach order; uses a barrier runtime that wraps the fake |
| `TestSuperviseWaitRetriesTransportErrorUntilExit` | scheduler_test.go:1656 | Row 18: a transport error is not an exit |
| `TestEnhancedRunsReconnectWhileOneIsStuckAfterARestart` | acp_keeper_test.go:671 | One stuck session does not hold the others |
| `TestARestartKeepsASessionWhoseGuestDoesNotAnswer` | recovery_guest_test.go:333 | A silent sandbox keeps its session |
| `TestBootRollsBackPastTheDeadline`, `TestTheDeadlineStartsAfterTheMigration` | internal/serverupdate/trial_test.go:142, :318 | The deadline |
| `TestSteerLostSourceMigrationFromV122` | internal/store/auto_allow_migration_test.go:14 | Shape for the v126 test |

I found **no test that pins how long recovery takes** (searched test names for
duration, deadline and recovery; evidence file §6 also says no source quotes a
duration). A "recovery does not wait" test would be new: a row with a machine
set and a runtime whose every call blocks, asserting `RecoveryReady` closes
and the row's status is unchanged.

---

## D. Runtime kind: where stored, where branched

- **Not stored per run.** No column (`runCols` runs.go:194-200), no field on
  `domain.Run` (domain.go:891-).
- Server-wide: `Config.SessionRuntime` (server.go:207-210), constants
  `SessionRuntimeDocker`/`SessionRuntimeVM` (:224-225), switch (:348-379);
  flag `--session-runtime` (cmd/aether-server/main.go:364).
- Per sandbox, by id: a VM's `runtime.ID` is `"vm-" + key` (`idPrefix`
  internal/runtime/vm/vm.go:22; `vmKey` :129-131); the routing rule is `vmFor`
  (:122-127) with `isSession` (:106-108): a spec whose creation key equals its
  `AETHER_RUN_ID`. `vm.Runtime` embeds `*runtime.Docker` and sends everything
  else there (:24-33, `Create` :133-139). The id is in the sidecar
  (`container_id`, state.go:462) and in `supervised.containerID`.
- Predicates the scheduler has:
  - `s.sessionVMs()` vm_sessions.go:25-28: is the server's runtime the VM one.
    Whole server, not per run.
  - `s.saver(cid)` / `s.entrySaver(entry)` sleep_vm.go:65-78: does this
    sandbox save to disk (`SaveRuntime.Saves`, vm.go:436). **The nearest thing
    to "is a VM run"**, and per sandbox.
  - `s.vmFrozen(cid)` vm_freeze.go:261-264.
  - `s.asleepStandardVM(run)` acp_session.go:469.
  - Capability assertions on `s.cfg.Runtime`: `FreezeRuntime` (vm_freeze.go:79),
    `SaveRuntime` (vm_memory.go:41), `DiskUseRuntime` (vm_disks.go:59),
    `MemoryUseRuntime` (vm_memory.go:517), `CaptureRuntime` (evidence.go:112),
    `InitPIDRuntime` (oomwatch.go:101).
  - Git side: `Engine.IsVMCheckout(run)` internal/gitengine/vm.go:74.
- A "run is on another machine" predicate has no natural neighbour keyed by
  run row: every one above is keyed by sandbox id or by the whole runtime. It
  would be the first predicate on `*domain.Run`, and belongs in
  vm_sessions.go beside `sessionVMs()`.

---

## E. Proposal: the rule per place

### Shape

- v126: `ALTER TABLE runs ADD COLUMN machine TEXT NOT NULL DEFAULT ''` and
  `ADD COLUMN vm_generation INTEGER NOT NULL DEFAULT 0`. `''` is the primary
  ("Existing rows are the primary's", plan :691). Names are mine; the plan
  names none.
- One predicate, `elsewhere(r *domain.Run) bool { return r.Machine != "" }`.
  In 1a no code writes a non-empty machine, so every guard below is a branch
  never taken and each path is today's.
- Three rules:
  - **skip**: not this machine's; do nothing here.
  - **ask**: the answer must come from the run's machine (1c builds the call).
  - **hold**: while that machine cannot answer, change nothing: no status, no
    file, no row.

### Rule per row

| Rows | Rule |
| --- | --- |
| 1 `recoverRuns` | **skip** before a slot is taken: an elsewhere row is not recovered here and never enters `s.runs`. This one guard is "recovery that does not wait for hosts", and it makes every Kind M row (15, 18-24, 27-29, 32, 35-37, 40, 44-47) skip with no change in 1a |
| 2-9 | Never reached for an elsewhere row once row 1 skips. In 1c they are **ask**, then **hold**; row 8 must stop treating "attach failed" as "destroy" for a host |
| 10 | Keep. It is the model for **hold** |
| 12 (a) no row | Unchanged in 1a: a sidecar without a row has no machine to read. Flagged below |
| 12 (b)-(d), 13 | **skip** terminal rows that are elsewhere; in 1c **ask**, **hold** (a `Wait` not-found on the primary says nothing about a host's VM) |
| 14 spares | **skip** in 1a. 1d decides whether spares exist on hosts |
| 16, 30, 31, 33 | Not read; need a rule before 1a merges or a note that they are Kind M |
| 25, 26 | Kind M in 1a. In 1c: **ask**, and "not found" from the primary's own runtime must not count |
| 34, 56, 60 | No rule: database readers, host-neutral |
| 38 checkout sweep | **skip** elsewhere terminal rows in 1a (their checkout disk is on the host, plan :693); in 1c **ask**, **hold** |
| 41 scratch, 43 caches, 51 coord sockets | No change: an active row already protects, whatever its machine. In 1c the `vm-databases` directory of a host's run lives on the host |
| 42 browsers | **skip** when the journal's run is elsewhere; `containerGone` on the local runtime is the wrong question for it |
| 48-50 | No change in 1a. 1b/1d add per-machine measures |
| 52 adapter | **skip** in 1a (it would tap a transcript stream that 1c provides) or leave: `attach` on a run with no local stream was **not read** |
| 53-55, 57 | Structural; 1c |
| 58 VM engine | No rule on the primary. New on the host in 1c |
| 17, 59 | None |

### Where "byte-for-byte with zero hosts" is hard

1. **`visible_runs` and the new column** (A). The guarantee for reads through
   the view rests on SQLite re-expanding `*`; not exercised in this repo since
   v122, not run by me. Must be the first thing the v126 test proves.
2. **Row 12 (a), a sidecar with no run row.** A database restored from an
   older backup (plan :888) leaves sidecars of sessions the database does not
   know; this path destroys their sandboxes by id today. With zero hosts that
   is today's behaviour and stays; it cannot get a machine rule from a row
   that does not exist. Either the sidecar records the machine (a sidecar
   format change, so not byte-for-byte on disk), or the host refuses a
   destroy for a VM the primary's database does not hold. Needs a decision.
3. **Row 8.** Any attach error destroys. A guard on `elsewhere` is free in 1a,
   but 1c must change the branch itself, and that branch is today's behaviour
   for local runs too.
4. **The wire.** A `machine` field on `protocol.Run` changes every run
   snapshot's JSON unless it is `omitempty` and empty. Leave it off the wire
   in 1a.
5. **"Unreachable" has no place to live.** The plan wants such a session shown
   as unreachable, not `interrupted` (plan :880-881). `domain.AllRunStatuses`
   feeds `liveStatusArgs` (runs.go:273-284) and so every list above; a new
   status changes those queries for everyone. A derived, unstored flag beside
   `Paused` ("comes from the scheduler, never from the stored run",
   wire.go:12-14) keeps 1a's guarantee; a new status does not. `runs.status`
   has no CHECK constraint (migrate.go:449), so the schema would not stop one.
6. **Never-taken branches against the code style.** CLAUDE.md forbids
   "branches for cases that cannot happen". 1a is exactly that by design.
   The smallest honest 1a is: the two columns, the predicate, the guards on
   Kind D rows 1, 12 (b)-(d), 13, 14, 38, 42, and one test that sets a machine
   on a row by SQL and asserts a restart leaves the row, its sidecar and its
   checkout untouched and `RecoveryReady` closes. Kind M rows get no code
   until 1c; this file is their checklist.
7. **Row 58 has nothing to change.** The plan's row "each sweep that treats a
   missing local VM as gone ... ask the VM's machine" assumes sweeps that
   compare VMs with rows. In the VM engine there are none; the comparisons all
   sit in the scheduler, through `Inspect`, `Wait` and `FindByCreationKey`.
   So the seam is the scheduler's three calls and their `ErrNotFound` readers
   (76 lines test `ErrNotFound` in non-test files of `internal/scheduler`,
   by `grep -n 'runtime\.ErrNotFound'`, which also matches the
   `containerruntime` alias), not
   `internal/runtime/vm/sweep.go`, which holds two image-store one-liners
   (sweep.go:5, :9).
