claude-opus-5-5

# Review 01: systems (VM hosts, cgroup v2, overcommit)

Plan at f74603b88; code at `f03716870`. Only reads and `git show`, plus the local gitignored `measurements/raw/*.log`.

1. **Blocks. Phase 2's exit cannot detect harm in time, and rollback is slow (lines 442-453).**
   - "Freezes per day" counts episodes, not harm. `CapacityFreeze` is counted once per brake episode (`vm_freeze.go:89-91`, `vmFreezeCounted`), however many VMs it froze and for however long. Two vCPUs could make episodes longer and wider with no change in the count. The brake thaws one VM every 500 ms (`vm_freeze.go:19`, `65`). A thawed 2-vCPU VM refills its memory faster, so freeze/thaw cycling gets worse, and the count does not show that either.
   - There is no baseline period and no normalisation by awake sessions. Three days of load that varies by day cannot show "do not rise".
   - Host `/proc/pressure/cpu` `some avg60` saturates early on 12 threads shared by tens of VMs, and avg60 smooths away the 10 to 30 s stalls that time tests out.
   - The criterion does not use phase 1.4's held-back figure, which the plan calls "the instrument phases 2 and 3 are judged with" (line 439).
   - Going back is not immediate. A saved VM restores with its old vCPUs and quota (`save.go:436-446` relaunches through `e.launch`, which reapplies `CPUQuota`). Cutting quota live with `set-property` leaves 2 vCPUs on a 100% quota, which is the burn-then-stall case of section 2.
   - To settle it: measure frozen VM-seconds and working saves (`countSave` op `working`, `capacity_count.go:152-162`) per awake-VM-hour against an equal 1-vCPU baseline, plus the p95 of per-unit `cpu.pressure`. Set a same-day tripwire. Name the rollback path for live and saved VMs.

2. **Blocks phase 3, should fix for phase 2. Overcommit at forty sessions is never worked out, and SMT and core scheduling are missing.** This sandbox's `/proc/cpuinfo` names an AMD Ryzen 5 7600X, which has 6 cores and 12 threads. Forty sessions at 2 vCPUs are 80 vCPU threads on 12 hardware threads, about 6.7:1. At 4 vCPUs they are 160, about 13:1, past SUSE's "above 8x ... malfunctioning" (E10 §A).
   - The plan omits it. CH's default `core_scheduling=vm` keeps different VMs' vCPUs off sibling threads (E10 §A). Cloudfield pins CH v55.0 (`internal/serversetup/vmhost.go:40`) and passes no `core_scheduling` (`engine.go:569`).
   - If core scheduling is active, 1-vCPU VMs can use about 6 cores, not 12. Forced idle lands in `run_delay`, which the guest sees as steal. That would fit the 36% of wanted time stolen at half load (`duty-50-*`: 12.3 s steal against 21.9 s busy). This is an inference. 2-vCPU VMs could fill both siblings, so the effect of more vCPUs is non-linear in either direction.
   - To settle it, add to phase 0.2: `/sys/devices/system/cpu/smt/active`, whether core scheduling is in effect for CH v55.0, the number of awake VMs at a busy hour, and per-vCPU-thread `run_delay` from `/proc/<tid>/schedstat`.

3. **Should fix. Phase 1.1's idle-check change uses the wrong signal and also changes the memory guard (lines 420-424).**
   - Tests mostly wait on timers, not disk. `coordtransport` was idle for 277 of 298 s on about 1 s of CPU. `test-norace-3` was 35% plain idle (399 s of 1144). A one-second sample that counts iowait as busy still reads those runs as idle.
   - `iowait` is per-CPU and is documented as unreliable in proc(5) (manual page, not re-read here). On more vCPUs it is diluted.
   - The guard calls the same `guestBusy` (`vm_memory.go:437-441`). During a guard save, the disk-write burst raises every guest's iowait. Then no VM reads as idle, the guard falls through to working saves, and those VMs are marked to wake again. That is a feedback loop the plan does not name.
   - Keeping VMs with background tasks awake (a dev server, a watcher) moves eviction from cheap idle sleeps to the brake and the guard. That is the harm phase 2 counts.
   - To settle it: probe processes (live descendants of tool calls or terminals), not one CPU sample. Measure awake VMs and working saves before and after.

4. **Should fix. "Waiting on disk" is not known to be disk, so "more vCPUs do not shorten that" is unsupported (lines 164-166).**
   - Block I/O is served in user space by Cloud Hypervisor (raw or qcow2 with backing files, `engine.go:622-640`). The share is served by virtiofsd (`monitor_linux.go:315-320`). Both run inside the VM's unit and quota.
   - When those threads wait for a host CPU, or are throttled while the vCPUs are busy, the guest records iowait, not steal.
   - `IOWeight=50` on `aether.slice` (`serversetup/unit.go:103-111`) only works with io.cost or BFQ on the host. Which one the host uses is unknown, so no I/O fairness between sessions is established.
   - To settle it: during a test run, read on the host the unit's `cpu.stat` throttled delta, its `cpu.pressure`, its `io.pressure`, and `run_delay` of the CH and virtiofsd threads.

5. **Should fix. Phase 0.1 is not "no host cost" (line 317) at forty sessions.**
   - At 1, 4 and 8 packages at a time, the guest was busy 19%, 27-29% and 40% of wall time. Guest CPU pressure `some` was 9%, 20-21% and 36% (raw JSON). Steal rose from 5.6% to 9%.
   - The same CPU-seconds come in denser bursts with more concurrent I/O, on a disk never measured under many sessions (lines 164-166). The exit is measured "in a session", which cannot see harm to neighbours.
   - To settle it: record host `/proc/pressure/{cpu,io}` before and after rollout, or run four or more sessions at once.

6. **Should fix. The fairness design has a measure that cannot pass and leaves the real starvation path open (lines 429-435, 372-373).**
   - "The one gets half the machine" cannot happen. A 1-vCPU session has `CPUQuota=100%` (`engine.go:662`) and one thread, so it gets at most one CPU of 12.
   - Slice names nest at dashes (`docker_cgroup.go:13`), so member IDs need escaping. Containers and the omp auth broker (`vm/unit.go:33`) need a place too.
   - Memory is the binding limit, and it has no fairness at all. A lead's 8 cold-cache sub-sessions each pay 512 MiB at admission (`capacity.go:45-47`) and then each peak near 1.6 GiB compiling. The brake then freezes every target VM, other members' included (`vm_freeze.go:75`).
   - Option missed: limit per-member launch concurrency or memory share, beside CPU weight.

7. **Should fix. The plan's evidence trail is broken in places.**
   - `M/windows.md` is cited at lines 103, 157, 201 and 339 but is not in the commit.
   - `summary.md`, `packages.txt` and `validity.md` leave out the second session's runs (`test-norace-3`, `-p4-1/2`, `-p8-1`, `test-compile-norace-2`, `web-typecheck-3`). The pause-free status of those runs is therefore unverified.
   - Row (e) "`-p 8` changed which tests fail" contradicts line 159. The local logs show the same 15 failing test events in all four runs.
   - "Memory did not move" (line 156) sits beside 710 rising to 900 MiB, which is +27%.
   - The research README still says no plan is written.

8. **Should fix. Several "Not established" items are in the repository (line 516-517, section 2).** `images/kernel/config-x86_64` sets `CONFIG_NO_HZ_IDLE=y` (27), `CONFIG_PARAVIRT_SPINLOCKS=y` (59) and `CONFIG_ACPI=y` (62).
   - The guest turns PV spinlocks off at 1 CPU (E10 §A, `kvm.c`). Phase 2 is the first time lock-holder preemption matters.
   - Whether CH v55.0 exposes PV_UNHALT is open. Phase 0.3 should read the 2-vCPU guest's `dmesg` for it.
   - `PARAVIRT_TIME_ACCOUNTING` is absent from the allnoconfig miniconfig. That fits the README's "rusage includes steal" (inference).

9. **Should fix. Phase 0.3 has no control (lines 410-414).**
   - Host availability varied from 82% to 93% within one evening. The three 1-package runs varied from 869 to 1144 s.
   - Separate two-hour runs at 2 and 4 vCPUs cannot separate vCPUs from load. Run 1, 2 and 4 vCPUs concurrently, with interleaved queues.
   - Check `nproc` in each session. Under hypothesis H3, `vcpus()` caps at the server's `NumCPU()` (`engine.go:320`), so "2 CPUs" gives 1 vCPU with a 200% quota.
   - Phase 2's "saved limit from 1 to 2" assumes H1 or H2.

10. **Minor. The held-back sentences (lines 379-388) are less separable than stated.**
    - A unit's `cpu.pressure` includes waits of CH, virtiofsd and the monitor, and it overlaps `throttled_usec`.
    - SMT slowdown appears in neither. Per-vCPU `run_delay` is the host-side counterpart of guest steal.

11. **Minor. The idle host cost per vCPU has a known mechanism.** KVM halt polling (https://docs.kernel.org/virt/kvm/halt-polling.html) spends host CPU in the vCPU thread, against the unit's quota, and it grows with vCPU count. Read `halt_poll_ns` and compare idle host CPU at 1 and 2 vCPUs.

12. **Minor.**
    - "81% waiting, not computing" (line 30) includes 5.6% steal, which is CPU wait.
    - Fractional limits give vCPUs above quota (E10 §A, #892). The phase 1.2 ceiling should say whether it rejects them.

**Checked and correct.**
- Defaults, precedence, no ceiling, and the 512 MiB claim (`capacity.go`). vCPU, quota, RAM and no host swap (`engine.go`). `sleep.go:742-749` and `596`. The restore path. The brake and guard reading memory only.
- The plan's table percentages, recomputed from the raw JSON. The 82-91% spin range. 211, 117 and 387 min, and 52 of 143 queue runs (E8).
