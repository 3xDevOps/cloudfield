# 01 - Session CPU today: who decides, what is enforced, what is assumed

All line numbers are at HEAD `d7dc9aad9` (2026-11-29). PR statements come from
`gh pr view <n> --repo 3xDevOps/cloudfield`. No live server was queried.
"Not established" marks what the repository cannot answer, with what would
settle it.

## 1. From launch request to vCPUs, quota, weight and memory

### 1.1 The value: three levels, then an automatic default

- Automatic default: `ResolveRunLimits` sets CPUs `min(8, goruntime.NumCPU())`,
  memory `8<<30`, pids `4096` (`internal/scheduler/capacity.go:78-84`).
  `resolveRunBudgets` writes that into `cfg.RunCPULimit` at scheduler
  construction (`capacity.go:86-89`, called at `internal/scheduler/scheduler.go:774`),
  so `RunCPULimit` is never 0 after startup.
- Flag: `--run-cpus` ("CPU ceiling per session/member environment (0 =
  automatic, up to 8 host CPUs)", `cmd/aether-server/main.go:355-356`), passed
  as `RunCPULimit` (`main.go:456`).
- Admin-saved server limits: table `server_run_limits` (migration v92,
  `internal/store/migrate.go:2204-2215`), read by `Store.ServerRunLimits`
  (`internal/store/run_limits.go:24`).
- `runLimits` picks the run override, then the stored server limit, then the
  flag/automatic value, field by field (`capacity.go:94-104`).
- Go toolchain is `go 1.26.0` / `go1.26.11` (`go.mod:3,5`). What
  `runtime.NumCPU()` returns (CPU affinity of the server process at startup,
  per the Go documentation) is not established from this repository; read the
  Go 1.26 `runtime.NumCPU` documentation and source to settle whether cgroup
  `cpu.max` or only affinity affects it.

### 1.2 Who calls `runLimits`, and who bypasses it

| Container / VM | CPU value used | Source |
| --- | --- | --- |
| Session (agent run) | `runLimits(ctx, run.Limits)`: per-run override, then stored, then flag | `internal/scheduler/launch.go:722`, spec built at `scheduler.go:1242-1244` |
| Member environment terminal | `runLimits(ctx, RunLimits{})`: stored, then flag | `internal/scheduler/terminal.go:283,301-303` |
| Agent sign-in container | `runLimits(ctx, RunLimits{})` | `internal/scheduler/agent_logins.go:239,255-257` |
| Assistant container and its install container | `s.cfg.RunCPULimit` directly: flag/automatic only, ignores the admin's stored limits | `internal/scheduler/assistant_container.go:197,325` |
| Agent updater container | `s.cfg.RunCPULimit` directly | `internal/scheduler/harness_update.go:154` |
| Development browser | fixed `CPULimit: 1`, 1 GiB | `internal/scheduler/development.go:117`; manager default 1 at `internal/browser/manager.go:81-82` |
| Dictation engine | `min(max(NumCPU/4, 1), 4)` | `internal/dictation/engine.go:224,352` |
| VM image check | fixed `CPULimit: 1`, 1 GiB, offline, short lifetime | `internal/runtime/vm/images.go:109-110` |

Doc claim to compare: PR #628 says the global limits are "Also applied to
environment terminals and verification containers"; the assistant and the
updater do not read them (rows above).

### 1.3 Which launch paths can carry a per-run override

- `run.launch` param `limits` (`internal/protocol/wire.go:565-567`). Validated
  only by `ValidateRunBudgets` (`internal/sshd/handlers.go:227-231`), copied into
  `LaunchOptions.Limits` (`handlers.go:466-472`), stored on the run
  (`internal/scheduler/launch.go:398`; columns `cpu_limit`, `memory_limit_bytes`,
  `pids_limit`, `internal/store/runs.go:123,130,170`).
- Dashboard launch dialog: "Resource limits" (`web/src/components/launch/launch-options.tsx:222-239`),
  shown when the server offers `server.run_limits`
  (`web/src/components/launch/launch-dialog.tsx:108-110,524,577`), sent as
  `limits` (`launch-dialog.tsx:306-326`). Client check: any positive number
  (`web/src/components/launch/run-limits.tsx:23-37`). The dialog's saved draft
  keeps the limits (`web/src/components/launch/draft.ts:15,43-44`).
- CLI `cloudfield` launch: no limits field (`cmd/aether/run.go:272-283`); no
  `--cpus`-style flag found in `cmd/aether` (grep for `cpus`/`limits`).
- MCP connector / `internal/ops` launch: builds `RunLaunchParams` without
  `Limits` (`internal/ops/write.go:379-382`).
- Assistant: may send `run.launch` with `limits`, but such a card never
  matches an auto-approval rule (`internal/assistant/rules.go:125`;
  `docs/assistant.md:411-413`), so each one needs a person's approval.
- Subsessions: `children` dispatch passes `Permission: parent.Permission` but no
  `Limits` (`internal/children/dispatch.go:202-205`). A child gets the server
  limit/flag, not the parent's override.
- Templates/schedules: no `Limits` (`internal/templates/templates.go:289`).
- Saved launch defaults: fields are agent, agents, account, fallback,
  permission, mode, model; no limits (`internal/protocol/launch_defaults.go:35-60`;
  table at `internal/store/migrate.go:2195-2201`).
- Workspace settings: no CPU column in the store; the only `cpu` columns are
  `runs.cpu_limit` and `server_run_limits.cpus` (`internal/store/migrate.go:2209,2213`,
  `runs.go:123`). `cmd/aether/workspace_settings.go:63` is the subsession limit.

### 1.4 Ceilings and roles

- Per-run override: no role check in `run.launch` beyond launching
  (`handlers.go:215-231`); the only ceiling is representability: finite,
  `>= 0`, `< MaxInt64/1e9` (`capacity.go:64-75`). Any member who may launch can
  ask for 64 CPUs (or any memory). In the VM runtime that gives
  `min(NumCPU, 64)` vCPUs and `CPUQuota=6400%` (`internal/runtime/vm/engine.go:319-324,660-661`).
  Docker would get `NanoCPUs=64e9` (`internal/runtime/docker.go:340,502-504`);
  whether dockerd refuses NanoCPUs above the host's CPU count is Docker
  behavior, not established here (settle: Docker daemon source
  `verifyPlatformContainerResources`, or a test on a host).
- Admission claims a fixed 512 MiB per launch whatever the memory limit
  (`capacity.go:44-46,147-160`), so a large override is not counted at launch.
- Server limits: setting any field needs `requireSuperAdmin`
  (`internal/sshd/run_limits.go:26-29`), which is the `permissions.ServerAdmin`
  capability (`internal/sshd/admin.go:40-42`). Reading them has no role check
  (`run_limits.go:44-46`); the result carries `limits`, `default` (flag or
  automatic, from `s.cfg.RunLimits`, set at `internal/server/server.go:548`) and
  `effective` (`run_limits.go:51-59`). Dashboard row "Session limits" renders
  only for a super admin (`web/src/routes/settings/server.tsx:123,166-178`), with
  help text "Now: <effective>".
- `docs/local-gateway.md:1330` says setting is "admin only"; code requires the
  server-admin capability.

### 1.5 VM runtime

- `vcpus(limit)`: `host := NumCPU()`; limit `<= 0` gives every host CPU and no
  quota; else `min(host, max(1, ceil(limit)))` vCPUs and the exact limit kept
  as quota (`engine.go:317-324`). So the vCPU count is also capped by the
  server process's own `NumCPU`, not only rounded up.
- Stored in the VM record: `cpus`, `cpu_limit` (`internal/runtime/vm/record.go:76-77`;
  set at `engine.go:296-303`).
- Cloud Hypervisor args: `--cpus boot=N,nested=off`, `--memory
  size=<guestMiB>M,shared=on`, `--balloon size=0,free_page_reporting=on`
  (`engine.go:568-570`). No `max=` (no vCPU hotplug), no topology, no affinity.
  No `maxcpus`/`nr_cpus` kernel argument anywhere in `internal/` (grep).
- Guest RAM `limit + limit/32 + 432 MiB` (`engine.go:327-333`, overhead at
  `engine.go:70-72`); unit `MemoryMax` adds 512 MiB for Cloud Hypervisor,
  virtiofsd and the monitor (`engine.go:73-76`), `MemorySwapMax=0` (`engine.go:657`).
- Unit properties: `CPUQuota=ceil(limit*100)%` when limit > 0
  (`engine.go:660-661`); no `CPUWeight`, `IOWeight`, `AllowedCPUs`,
  `CPUAffinity` or `Nice` in `launch` or `sandbox` (`engine.go:651-666`,
  `internal/runtime/vm/sandbox.go:102-118`). No `OOMScoreAdjust` (comment at
  `engine.go:654-656`; PR #892 originally listed `OOMScoreAdjust=500`).
- Started with `systemd-run --unit=aether-vm-<key>.service --slice=aether.slice`
  (`internal/runtime/vm/unit.go:30,39`).
- Since `RunCPULimit` is never 0 (1.1), every scheduler-made session VM has a
  `CPUQuota`. The "no limit" path is exercised by tests only
  (`internal/runtime/vm/kvm_savelimit_test.go:101-121`).

### 1.6 Docker runtime

- `HostConfig.Resources{NanoCPUs: round(cores*1e9), Memory, MemorySwap}`
  (`internal/runtime/docker.go:339-343,502-504`). No `CPUShares`,
  `CpusetCpus` or `CPUQuota/CPUPeriod` set (grep of `internal/runtime/*.go`).
- Cgroup parent `aether.slice` with the systemd driver, `/aether` with
  cgroupfs (`internal/runtime/docker_cgroup.go:15,37-41`).
- Browser: `NanoCPUs: nanoCPUs(spec.CPULimit)` (`internal/runtime/docker_browser.go:65`);
  dictation: `NanoCPUs: nanoCPUs(spec.CPUs)` (`internal/runtime/docker_dictation.go:103`).
- `nproc` in a Docker session reports the CPU affinity, not `NanoCPUs`
  (Linux/coreutils behavior; not established from this repository).

### 1.7 Persistence, wake, restore, live change

- Override persisted per run in `runs.cpu_limit` (`runs.go:123,130,170`).
  The effective value is persisted only in the runtime object: VM record
  `cpus`/`cpu_limit` (`record.go:76-77`), Docker `HostConfig.NanoCPUs`
  (read back at `internal/runtime/docker_stats.go:122-136`).
- Cold start of a stopped VM reuses the record: `e.launch(ctx, rec, l)`
  (`engine.go:459`) builds `--cpus boot=rec.CPUs` and `CPUQuota` from
  `rec.CPULimit`.
- Restore of a saved VM: `loadSaved` passes `--restore source_url=...` with no
  `--cpus` (`internal/runtime/vm/save.go:436-439`) and calls the same `launch`
  (`save.go:446`), so the unit gets `CPUQuota` from the record again. That the
  vCPU count comes from the snapshot's saved config is Cloud Hypervisor
  behavior, not established from this repository.
- A new container is made, and `runLimits` re-read, at each `startRunContainer`
  (`launch.go:722`): first launch, the retry at `launch.go:569`, and a move
  between logins (`internal/scheduler/usage_fallback.go:981,1009`, which copies the
  run, so the override survives and the stored server limit is re-read).
  `Relaunch` re-reads the run from the store (`internal/scheduler/recovery.go:45-53`).
  Whether "relaunch closed sessions from their disks" (PR #1071) reuses the old
  VM record (old CPU) or creates a new one is not established; settle by
  tracing `recovery.go` into `internal/runtime/vm` create vs start.
- Live change: none. The Cloud Hypervisor API calls used are `vm.info`,
  `vm.pause`, `vm.resume`, `vm.snapshot`, `vm.counters` (`internal/runtime/vm/chapi.go:33-92`);
  no `vm.resize`. The only `SetProperty` calls set `MemoryMax`
  (`save.go:122,264`). No Docker `ContainerUpdate` (grep). Docs agree: "A new
  limit applies to containers created afterwards" (`docs/environments.md:307`).
- Member environments are recreated when their resource limits differ
  (`docs/environments.md:125-129`).

## 2. Variation by permission tier, mode or harness

None for CPU. `containerSpec` takes CPU, memory and pids from `limits` only
(`internal/scheduler/scheduler.go:1242-1244`). Permission changes only
`NestedDocker: run.Permission != PermissionIsolated` (`scheduler.go:1246`); mode
changes only env vars and the TUI wrapper (`scheduler.go:1213-1226`). Tiers are
`root`, `default`, `isolated` (`internal/domain/domain.go:283-288`). Indirect
effect: a non-Isolated VM starts `dockerd`, about 970 ms of CPU at boot, which
"On a 1-vCPU session ... share[s] the vCPU" (PR #1161).

## 3. Weights, slices, pinning

- Server unit: `CPUWeight=10000`, `IOWeight=10000`, `MemoryLow=1G`,
  `OOMScoreAdjust=-500`, in `system.slice` by default
  (`packaging/systemd/aether-server.service:10-14`; same text at
  `internal/serversetup/unit.go:52-56`).
- `aether.slice`: `CPUWeight=50`, `IOWeight=50`, no memory limit
  (`internal/serversetup/unit.go:104-111`, `packaging/systemd/aether.slice`).
  It is a top-level slice, a sibling of `system.slice` and `user.slice`
  (`internal/runtime/docker_cgroup.go:11-15`; PR #859).
- So the server's 10000 competes only inside `system.slice`; at the root,
  all sessions together (50) compete with `system.slice` (100) and
  `user.slice` (100): "sessions get a fifth of CPU and disk and `system.slice`
  two fifths; against `system.slice` alone, sessions get a third"
  (`docs/install.md:630-636`).
- Inside `aether.slice` every VM unit and Docker scope has the default weight
  (no `CPUWeight` set: `engine.go:651-666`, `docker.go:339-343`), so contended
  CPU is split per busy unit, not per vCPU or per CPU limit, each still capped
  by its own quota.
- Same unit, same quota: the unit runs `aether-server vm-monitor`, which
  starts virtiofsd as a child, serves the file service itself, then execs
  Cloud Hypervisor (`internal/runtime/vm/monitor_linux.go:29-33,55-62,313-322`).
  So vCPU threads, Cloud Hypervisor's device emulation, virtiofsd and the home
  file service all count against the session's `CPUQuota`. Networking is a
  plain `tap=` device with no vhost option (`internal/runtime/vm/network.go:81-84`);
  whether Cloud Hypervisor then uses in-kernel vhost-net threads (outside the
  unit) is not established; settle with Cloud Hypervisor's `--net` docs.
- Other priority controls: program-disk builds run at nice 19 and idle I/O
  class (`internal/vmimage/programs.go:81-84`); the dictation engine at nice
  10 (`internal/dictation/engine_linux.go:36`).
- Pinning, cpuset, NUMA, SMT: none (grep for `cpuset`, `AllowedCPUs`,
  `CPUAffinity`, `numa`, `affinity` in `internal/` and `cmd/` finds nothing
  in product code).
- Doc drift: `docs/failure-handling.md:1597-1600` still says "the server gets a
  hundred shares to each container's one", which held for containers in
  `system.slice` before `aether.slice` (PR #859); `docs/install.md:648-653`
  limits that ratio to pre-slice containers.

## 4. Inside the guest

- Session cgroup enables only `+pids +memory` (`internal/guest/helper/cgroup_linux.go:51,108`):
  no CPU control between the agent, its commands and the helper. The
  agent's protected cgroup (PR #1199) states "No CPU share is reserved."
- Browser companion: cgroup `/session/browser` (`internal/guest/helper/browser_linux.go:29`)
  with `cpu.max` `max 100000`, or `<millis*100> 100000` when a limit is given
  (`browser_linux.go:94-101`); its start enables `+memory +pids +cpu` on
  `/sys/fs/cgroup` and `/session` (`browser_linux.go:187-191`). The server sends
  `CPUMillis = ceil(CPULimit*1000)` (`internal/runtime/vm/browser.go:113,144`),
  i.e. 1 CPU, inside the session VM's own vCPUs (`docs/vm-guest.md:388-396`).
  On a 1-vCPU VM that cap is the whole VM.
- `ErrBrowserCPUCapacity`: `reserveBrowser` refuses when the number of reserved
  browsers `>= runtime.NumCPU()` of the server, "each browser requires one
  CPU" (`internal/scheduler/development_lifecycle.go:22-34`), called at
  `internal/scheduler/development_browser.go:95,577` and `development_lifecycle.go:153`.
  It counts browsers only, against host CPUs, not session CPUs, and it is
  the same check in the VM runtime, where the browser uses the session's
  vCPUs. It is not counted by the capacity counters
  (`docs/failure-handling.md:896-897`).
- Dictation in the VM runtime: `CPULimit: spec.CPUs`
  (`internal/runtime/vm/dictation.go:62`), the same `threads()` value.
- Guest kernel: built from `allnoconfig` plus a fragment
  (`images/kernel/build.sh:30`) with `CONFIG_SMP=y`, `CONFIG_PARAVIRT=y`,
  `CONFIG_KVM_GUEST=y` (`images/kernel/config-x86_64:8,58,60`); `NR_CPUS` is not
  set in the fragment, so the guest's maximum CPU count is the Kconfig
  default for that kernel version (not established; settle by reading the
  built `.config`).

## 5. Admission and guards

Admission (`tryReserveCapacity`, `internal/scheduler/capacity.go:345-430`) checks:

1. Disk per filesystem: free `>=` reserve + 1 GiB per provisioning in flight;
   wakes skip the reserve (`capacity.go:357-372`).
2. Memory: `MemAvailable >= floor + claim + claimed`, floor
   `max(2 GiB, total/10)` (`capacity.go:106-109,249-256`), claim 512 MiB for a
   start (`capacity.go:44-46`), a wake's claim its saved memory
   (`capacity.go:205-222`).
3. Stall: the server's own cgroup `memory.pressure` `some avg60 >= 10` refuses
   (`capacity.go:51-53,390-406`; `internal/scheduler/machine.go:57-71`;
   `internal/sysstats/host.go:289-292`). Skipped when the server has no cgroup
   of its own.
4. On a memory shortage, one pass saving idle VMs, then a re-check
   (`capacity.go:229-247`). A launch that asked to wait queues instead
   (`ErrLaunchesWaiting`, `capacity.go:29`; PR #1225: one server-wide
   oldest-first queue, 8 waiting launches per member).

Nothing reads CPU count, load average, `/proc/pressure/cpu`, `cpu.pressure`, or
the sum of vCPUs. `MachineStatus` has memory, stalls and disk only
(`machine.go:15-45`). The multi-machine plan agrees: "There is no CPU check and
no session count limit" (`docs/plans/2026-11-27-multi-machine.md:392`).

Memory brake and guard (VM runtime only):

- Brake: every 500 ms (`internal/scheduler/vm_freeze.go:19`); below the floor
  it writes `1` to each listed VM unit's `cgroup.freeze` (`vm_freeze.go:59-67`;
  `internal/runtime/vm/freeze.go:35-41`).
- Guard: every 5 s (`internal/scheduler/vm_memory.go:19`). Host stall is
  `/proc/pressure/memory` `full avg10` (`internal/sysstats/host.go:322-327`),
  limit 60% for 30 s, "systemd-oomd's defaults" (`vm_memory.go:20-24`). Low when
  `available < floor` or the stall lasted; saves one VM per check while
  `available < 2*floor` or the stall lasts; calm at `available >= 2*floor`
  and stall `< 60` (`vm_memory.go:79-110,134-152`). It saves VMs, never stops
  one; with twice the floor free it saves only VMs that are not working
  (`vm_memory.go:99-103`).
- Whether CPU shortage moves these figures: they are memory PSI files only.
  That CPU run-queue wait is accounted in `cpu.pressure`, not
  `memory.pressure`, is kernel PSI semantics, not established here (settle:
  kernel `Documentation/accounting/psi.rst`). Indirectly, a CPU-starved
  reclaimer could lengthen memory stalls; not measured in any PR read.
- Host CPU PSI is read for display only: `/proc/pressure/{cpu,memory,io}`
  `some avg10` (`internal/sysstats/host.go:82-83`), sent as `pressure_cpu`
  (`internal/protocol/gateway.go:160`).
- Concurrency caps: none on running sessions or total vCPUs. The only count
  limit is subsessions busy at once per parent, default 8
  (`internal/store/migrate.go:2069`), at most 64 (`internal/domain/children.go:30-31`).
  One self-hosted server ran "about 80 session VMs" (PR #1278, open draft).
- When every session is busy: each is held to its quota, the group to the
  slice weight; no refusal, freeze or save is triggered by CPU (above).

## 6. Idle handling

- Sleep: idle session VMs are saved to disk after `--run-sleep-after`,
  default 5 min for VMs, 30 min for containers (`internal/scheduler/sleep.go:22-27`;
  `cmd/aether-server/main.go:350-352,403-408`). PR #1245 restored save-to-disk
  after #1159 had kept idle VMs paused in memory.
- CPU as an idle signal: a VM stays awake when its guest uses more than 50% of
  one core over 1 s (`sleep.go:703-736,783-788`). The script counts user, nice,
  system, irq, softirq and scales by the guest's CPU count; steal is not
  counted (`sleep.go:706-713`).
- CPU while asleep: a saved VM's unit ends (`docs/vm-guest.md:666-668`), so it
  uses none. A frozen VM "runs no vCPU" (`freeze.go:35-38`;
  `docs/failure-handling.md:470-474`). Pause stops vCPUs or freezes the session
  in the guest (`internal/runtime/vm/lifecycle.go:480`; PR #1159).
  Containers asleep are stopped (`docs/failure-handling.md:23`).
- vCPU count and save/restore: save size is the memory the host held
  (`save.go:208-213`); restore timeout scales with `unitMemoryMiB` only
  (`save.go:449`). No code or doc ties save size or wake time to vCPU count.
  PR #1255 (open draft) lists "1 and 2 vCPU" bare-metal runs as an unmet merge
  condition and "more than 2 vCPUs" as untested. Not established; settle with
  a KVM run varying `CPULimit` at fixed memory.
- Memory sharing that costs CPU: `shared=on` guest memory and
  `free_page_reporting=on` (`engine.go:569-570`); DAMON reclaim inside the
  guest (`docs/plans/2026-11-13-microvm-sessions.md:106-108`). Their CPU cost is
  not measured in any PR read.

## 7. What a person sees about CPU

- Insights > System, host: CPU user/system/iowait/steal percentages, load,
  and CPU/memory/I/O pressure (`internal/protocol/gateway.go:143-163`;
  `web/src/routes/insights/system/kpis.tsx:72`). Host core count is the number
  of `cpuN` lines in `/proc/stat` (`internal/sysstats/host.go:125-129`), not
  `NumCPU`.
- Per container: `cpu_cores` (rate), `cpu_limit_cores`, `cpu_throttled_percent`
  (`gateway.go:172-190`); the dashboard shows "throttled N%" above 5%
  (`web/src/routes/insights/system/consumers.tsx:243-244`, `model.ts:153`) and
  "X of N cores" (`consumers.tsx:116`).
- Throttling exists for Docker only: from Docker's `ThrottlingData`
  (`internal/runtime/docker_stats.go:144-146`; computed at
  `internal/sysstats/sampler.go:283-286`). VM stats set no periods, so a VM
  never shows throttling (`internal/runtime/vm/stats.go:133-137`). No
  product code reads `cpu.stat`, `nr_throttled` or `throttled_usec` (grep).
- VM CPU use is the guest's `/proc/stat` non-idle time (`internal/guest/helper/cgroup_linux.go:190-215,261-284`),
  so Cloud Hypervisor, virtiofsd and file-service time in the unit are not
  shown. `cpu_limit_cores` is `rec.CPULimit`, or `rec.CPUs` without one
  (`stats.go:126-129`).
- Machine capacity (PR #1224 server, PR #1228 dashboard Settings > Machines;
  `cloudfield-server status`): memory, stalls, disk only (`machine.go:15-45`;
  no `cpu` in `web/src/routes/settings/machines.tsx` or
  `cmd/aether-server/status.go`).
- A session's own CPU limit is not on the run's wire object (`limits`
  appears only in `RunLaunchParams`, `internal/protocol/wire.go:565-567`); Insights'
  per-container `cpu_limit_cores` is the only place it shows.

## 8. History

Introducing PRs:

- #293 "protect runtime capacity by default": introduced `min(8, NumCPU)`
  (git log -S on `capacity.go`; PR body not read).
- #628 (merged): global limits via `server.run_limits`, per-run override in
  the launch dialog, stored on the run.
- #892 (merged): VM runtime; "vCPUs = CPU limit rounded up, held to the exact
  limit by `CPUQuota`"; measured "1.5 CPUs gives 2 vCPUs".
- #859 (merged 2026-11-11): `aether.slice` at `CPUWeight=50`/`IOWeight=50`;
  rationale "Under full contention all sessions together get 50/250 = 1/5".
- #247: introduced `reserveBrowser` (git log -S; body not read).

PRs in #1153..#1276 that matter for CPU:

| PR | State | What matters for CPU |
| --- | --- | --- |
| #1156 | merged | Author notes VM tests expecting 2 vCPUs fail on "this 1-CPU machine" that "caps them at 1": the `NumCPU` cap in `vcpus()` applies on 1-CPU servers. |
| #1158 | merged | Logs launch and wake step durations; no CPU figure. |
| #1159 | merged | Kept idle VMs paused in memory (frozen or vCPUs stopped); reverted by #1245. |
| #1160 | merged | A wake can end a sleep in progress; 24 s of a 26.8 s save was waiting for freed memory. |
| #1161 | merged | dockerd start costs about 970 ms CPU; on a 1-vCPU session it competes with setup and agent start. |
| #1172 | open draft | Huge pages: "unit CPU until ready" 999 ms to 219 ms on 1 CPU / 8 GiB runners. |
| #1199 | merged | Agent gets its own protected guest cgroup for memory and pids; "No CPU share is reserved". Cost runs used 1 vCPU / 1 GiB sessions. |
| #1218, #1244 | merged | Save lifts the unit's `MemoryMax`; #1244 found a sibling unit with `CPUQuota`/`CPUWeight` starting or stopping makes systemd reapply a unit without a CPU setting. VMs with a CPU limit were not written back by any sibling tried. |
| #1219 | merged | Cloud Hypervisor v55.0; same `--cpus` args. |
| #1222 | merged | Subsession refused for memory/disk is retried when room returns; CPU never refuses. |
| #1223 | merged | Counts refusals, waits, freezes and saves; all memory/disk. |
| #1224, #1228 | merged | Machine capacity view and `cloudfield-server status`: memory, stalls, disk; no CPU. |
| #1225 | merged | Launch can wait for room; queue per server, 8 waiting per member; room means memory/disk. |
| #1243 | merged | Disk-cleanup loop ran "at 100% CPU" in the server; server CPU can be burned by its own loops. |
| #1245 | merged | Idle VMs saved to disk again after 5 min. |
| #1246 | merged | 32 GiB data disk; no CPU change. |
| #1255 | open draft | Lazy wake and delta save; tests only at 1 and 2 vCPUs, nested runners. |
| #1234 | open | Spare started session VM per recent member; the claim compares limits; adds a running agent VM per member. |
| #1278 | open draft | Mentions a server with about 80 session VMs. |
| #1130 | open draft | Observed `nproc = 1`, 8 GiB, cgroup `memory.max` 8589934592, `pids.max` 4096 in a session VM; `cpu.pressure some avg10=50.37 avg60=20.59` with 8 subagents, later `avg10=99.96 avg60=95.75`; "I could not establish why it has 1 vCPU". |

Plans and docs:

- `docs/plans/2026-11-13-microvm-sessions.md:106-108`: "vCPUs and memory come
  from the session's limits." "The launch capacity check counts VM memory."
- `docs/plans/2026-11-27-multi-machine.md:392-395`: "There is no CPU check and
  no session count limit (E1 §0). PR #1130 measured one vCPU per session
  sandbox on the production server". Placement filters on connection,
  release, a per-host session cap and allow lists, and scores by image
  presence then "the most memory above its floor" (`multi-machine.md:416-422`);
  CPU does not count.
- `docs/environments.md:286-305`: "Each new session and environment gets a
  ceiling on CPU, memory and processes"; `--run-cpus` "Up to 8 cores, capped at
  the host's CPU count"; "Limits saved there replace the flags for containers
  created afterwards, one field at a time"; "A single session overrides both
  under **Resource limits** in the launch dialog's **Session** tab".
- `docs/environments.md:378-379`: "The VM gets the CPU limit rounded up to
  whole vCPUs, held to the exact limit by the unit's `CPUQuota`."
- `docs/failure-handling.md:1589`: "`--run-cpus` | 8, or the host's CPU count
  if lower | CPU ceiling per session and environment. | Lower to share a small
  host."; `:1594-1595`: "The CPU, memory and process ceilings apply to
  containers created after the change."

## 9. Why one CPU: statements and hypotheses

Statements found (grep `one CPU`, `1 CPU`, `single CPU`, `nproc`, `one vCPU`):

- `docs/dictation.md:42`: engine on "`nproc / 4` cores (1 to 4), at nice 10".
- `docs/plans/2026-11-27-multi-machine.md:393` (quoted in 8).
- `internal/scheduler/development_lifecycle.go:30`: "each browser requires one CPU".
- Tests: `internal/runtime/vm/kvm_integration_test.go:122,152` expects `nproc`
  `2` for `CPULimit: 1.5`; `kvm_homeread_test.go:45,72` uses a one-CPU limit.
  Most KVM tests use `CPULimit: 1` (`internal/runtime/vm/kvm_*_test.go`).
- No product doc says sessions get one CPU by design.

Code paths that yield exactly 1:

- `min(8, NumCPU())` when the server process sees one CPU (`capacity.go:80`),
  and `vcpus()` then caps any limit, override included, at 1 vCPU
  (`engine.go:320-324`).
- Fixed 1: browser (`development.go:117`), VM image check (`images.go:109`),
  dictation on hosts with fewer than 8 CPUs (`dictation/engine.go:352`). None of
  these is a session sandbox.

Hypotheses for `nproc == 1` with 8 GiB (the default memory) in a session VM:

| # | Hypothesis | What settles it, without probing from here |
| --- | --- | --- |
| H1 | A super admin saved CPUs = 1 in Settings > Server > Session limits (`server_run_limits.cpus = 1`), leaving memory unset | The Session limits row: a value in the CPUs field (not a placeholder) and "Now: 1 CPUs". `server.run_limits` `limits.cpus` |
| H2 | `run-cpus` = 1 in the server config or command line | `server.run_limits` `default.cpus` = 1 while Insights > System shows more host cores; `/etc/aether/server.conf` |
| H3 | The server process sees one CPU: a 1-CPU host, or affinity restricted (unit drop-in, `taskset`, a container cpuset if the server runs in one) | `default.cpus` = 1 with no `run-cpus` set; compare with Insights host "of N cores" (`/proc/stat` count). On the host: `systemctl show aether-server -p CPUAffinity`, `taskset -pc <server pid>`. Under H3 even a per-run override gives 1 vCPU (with a larger `CPUQuota`) |
| H4 | That session was launched with a per-run CPUs = 1 (dialog, possibly from a restored draft) | Insights > System per-session `cpu_limit_cores`; `runs.cpu_limit` for that run. Its subsessions would then get the server value, not 1 |
| H5 | The sandbox is a Docker container, where `nproc` shows affinity | Ruled out for the #1130 observation: it identified a VM (PID 1 `init`, `aether.*` kernel arguments) |
| H6 | The guest limits online CPUs | No `maxcpus`/`nr_cpus` argument in code (grep); `CONFIG_SMP=y`. Settle fully with `/proc/cmdline` and `/sys/devices/system/cpu/possible` in a session |

H1-H3 give 1 to every session and environment; H4 gives it to one session.
`limits` (H1), `default` (H2/H3) and `effective` from one `server.run_limits`
read, plus the Insights host core count, tell H1, H2 and H3 apart.

## Surprises and risks for a CPU design

1. Any member can ask for any CPU count or memory per launch; the only ceiling
   is representability (`capacity.go:64-75`, `handlers.go:227-231`), and admission
   claims 512 MiB whatever the limit (`capacity.go:44-46`).
2. vCPU count is capped by the server process's `NumCPU`, so on a server that
   sees one CPU every VM gets one vCPU whatever is configured
   (`engine.go:319-324`; PR #1156).
3. The VM's `CPUQuota` also covers Cloud Hypervisor's device work, virtiofsd
   and the home file service (`monitor_linux.go:29-33,313-322`); at 1 CPU, I/O
   and guest compute share one core's worth.
4. No CPU-aware admission, placement, guard or session cap
   (`machine.go:15-45`; `multi-machine.md:392,416-422`); the only count cap is
   8 busy subsessions per parent (`migrate.go:2069`).
5. Contended CPU in `aether.slice` is split per unit, not per CPU limit:
   a 1-CPU and an 8-CPU session weigh the same (`engine.go:651-666`).
6. Assistant and agent-updater containers ignore the admin's stored limits
   and use the flag/automatic value (`assistant_container.go:197,325`;
   `harness_update.go:154`).
7. Subsessions do not inherit a parent's CPU override
   (`children/dispatch.go:202-205`).
8. Limits are fixed at creation; no live resize, and a restored VM keeps its
   old vCPU count and quota (`chapi.go:33-92`; `save.go:436-446`).
9. VM CPU use excludes host-side unit time and VMs never show throttling
   (`stats.go:126-137`; `cgroup_linux.go:261-284`); no `cpu.stat` read anywhere.
10. The browser check counts browsers against host CPUs even in the VM
    runtime, where the browser lives inside the session's vCPUs
    (`development_lifecycle.go:29`; `browser.go:144`).
11. The idle probe treats more than half a core as busy, scaled by the
    guest's CPU count (`sleep.go:703-718`); a VM with more vCPUs needs the
    same absolute work to stay awake, and quota throttling is invisible to it.
12. Doc drift: `docs/failure-handling.md:1597-1600` (hundred shares to one)
    predates `aether.slice`; `docs/local-gateway.md:1330` says "admin only"
    where code needs the server-admin capability.
