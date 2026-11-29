# 03 - Mechanisms: sharing host CPU between Cloud Hypervisor microVMs

Access date for every URL: 2026-11-29.

Method. Pages were fetched as raw HTML or text and searched, so quotes are
verbatim from the fetched text. A URL marked "search snippet only" could not be
fetched (HTTP 403 or a bot wall) and the quote comes from a search-result
excerpt, which is weaker. "Not established" means no source I read says it.
Statements labelled "Inference" are mine, drawn from the quoted source plus
source code I read; they are not quotes.

Kernel-doc URLs under docs.kernel.org render the current development tree (the
sched-bwc page header read "7.4.0-rc4"). Older kernels differ in details.

## 1. cgroup v2 CPU controller and systemd

### 1.1 cpu.weight is proportional and work-conserving

- Only runnable children share the parent's CPU, in proportion to weight.
  - "A parent's resource is distributed by adding up the weights of all active children and giving each the fraction matching the ratio of its weight against the sum."
  - "As only children which can make use of the resource at the moment participate in the distribution, this is work-conserving."
  - "cpu.weight" proportionally distributes CPU cycles to active children
  - Source: https://docs.kernel.org/admin-guide/cgroup-v2.html (section "Weights")
- Range and default: "All weights are in the range [1, 10000] with the default at 100." Same page. `cpu.weight` default is "100".
- Weights only compare siblings. systemd's worked example: "In the slice system.slice, CPU resources are split 1:6 for service a.service, and 5:6 for slice b.slice, because slice b.slice gets the default value of 100 for cpu.weight when CPUWeight= is not set."
  Source: https://www.freedesktop.org/software/systemd/man/latest/systemd.resource-control.html
- Equal split without configuration: "Because there is no explicit configuration for system.slice and user.slice, CPU resources will be split equally between them. Similarly, resources are allocated equally between children of user.slice". Same page.
- systemd option text: "The available CPU time is split up among all units within one slice relative to their CPU time weight." Same page, CPUWeight=.
- systemd enables the controller on demand: "when CPUWeight= is set, the cpu controller will be enabled". Same page. It also enables it on parents and siblings: "controllers will be automatically enabled for all parent units and for any sibling units starting with the lowest level at which a controller is enabled."
- StartupCPUWeight: "While StartupCPUWeight= applies to the startup and shutdown phases of the system, CPUWeight= applies to normal runtime of the system". Same page. Boot/shutdown only; irrelevant to per-VM steady state.
- What a weight does not give: a floor in absolute CPUs. Not stated by any doc as a guarantee; the kernel text above only gives a ratio among active siblings. (Inference: with W total active weight, a group's guaranteed share is its weight over the sum of active sibling weights at every level up the tree.)

### 1.2 cpu.max: quota per period, throttling, stats

- Format: "$MAX $PERIOD which indicates that the group may consume up to $MAX in each $PERIOD duration." Default "max 100000" (microseconds). Source: https://docs.kernel.org/admin-guide/cgroup-v2.html (cpu.max)
- Mechanism: "Within each given "period" (microseconds), a task group is allocated up to "quota" microseconds of CPU time."
  - "Once all quota has been assigned any additional requests for quota will result in those threads being throttled. Throttled threads will not be able to run again until the next period when the quota is replenished."
  - Source: https://docs.kernel.org/scheduler/sched-bwc.html
- Quota is a total across all CPUs. Go team's wording: "an '8 CPU limit' is actually a limit of 800ms of CPU time every 100ms of wall time." Source: https://go.dev/blog/container-aware-gomaxprocs
- Limits: "The minimum quota allowed for the quota or period is 1ms. There is also an upper bound on the period length of 1s." sched-bwc (cgroup v1 file names). systemd clamps the same way: "The default setting is 100ms. The period is clamped to the range supported by the kernel, which is [1ms, 1000ms]." (CPUQuotaPeriodSec=)
- Slice size: "/proc/sys/kernel/sched_cfs_bandwidth_slice_us (default=5ms)". sched-bwc, "System wide settings".
- Changing a limit unthrottles: "Any updates to a group's bandwidth specification will result in it becoming unthrottled if it is in a constrained state." sched-bwc.
- Hierarchy: "There are two ways in which a group may become throttled: it fully consumes its own quota within a period / a parent's quota is fully consumed within its period." sched-bwc, "Hierarchical considerations". Children quotas may over-subscribe the parent: "Sum (c_i) may exceed C".
- Stats, `cpu.stat`: "nr_periods nr_throttled throttled_usec nr_bursts burst_usec" and "Note that the above five CFS bandwidth stats are non-hierarchical; they only account for throttling caused by this cgroup's own bandwidth limit, not including throttling inherited from ancestor cgroups." Source: cgroup-v2 page. `cpu.stat.local` "reports the actual throttling time incurred by this cgroup's own runqueues, which may include throttling inherited from ancestor cgroup bandwidth limits."
- Definitions (v1 names): "nr_throttled: Number of times the group has been throttled/limited." "throttled_time: The total time duration (in nanoseconds) for which entities of the group have been throttled." sched-bwc, "Statistics". Note the sum is over entities, so it can exceed wall time on multi-thread groups (the "(entities of the group)" wording). Indeed's example: "throttled_time - sum total amount of time individual threads within the cgroup were throttled" https://engineering.indeedblog.com/blog/2019/12/unthrottled-fixing-cpu-limits-in-the-cloud/
- systemd mapping: CPUQuota= "controls the "cpu.max" attribute on the unified control group hierarchy"; "Use values > 100% for allotting CPU time on more than one CPU." CPUQuotaPeriodSec= controls "the second field of "cpu.max"". Source: systemd.resource-control page above.

### 1.3 cpu.max.burst

- cgroup v2: "cpu.max.burst ... The default is "0". The burst in the range [0, $MAX]." Source: cgroup-v2 page.
- Semantics: "This feature borrows time now against our future underrun, at the cost of increased interference against the other system users." and "A value of 0 for cpu.cfs_burst_us indicates that the group can not accumulate any unused bandwidth." Source: sched-bwc.
- Plain-language: "Rather than being an absolute limit, the quota is an amount of CPU time that is deposited into the group's CPU-time account every period, with the burst value capping the value of that account." Source: https://lwn.net/Articles/844976/ (LWN, "The burstable CFS bandwidth controller"). Burst only helps a group that was below quota in earlier periods: "but only if they have carried over the 15ms beyond their normal quota from previous periods."
- It does not raise the long-run average above quota. (Inference from the two quotes; the LWN text says "while still keeping it within the quota in the longer term.")
- systemd.resource-control has no burst option: a case-insensitive search of the page for "burst" returned 0 matches. Writing `cpu.max.burst` directly would bypass systemd. Not established whether any systemd version exposes it elsewhere.

### 1.4 PSI cpu.pressure

- "The "some" line indicates the share of time in which at least some tasks are stalled on a given resource." "The "full" line indicates the share of time in which all non-idle tasks are stalled on a given resource simultaneously." Source: https://docs.kernel.org/accounting/psi.html
- System-wide CPU full is meaningless: "CPU full is undefined at the system level, but has been reported since 5.13, so it is set to zero for backward compatibility." Same page.
- Per-cgroup: "At the cgroup level, FULL means all non-idle tasks in the cgroup are delayed on the CPU resource which is being used by others outside of the cgroup or throttled by the cgroup cpu.max configuration." Source (code comment, master at fetch time): https://github.com/torvalds/linux/blob/master/kernel/sched/psi.c (lines 47-50). So cgroup `cpu.pressure` full counts quota throttling as well as contention. The docs page does not say this.
- File: "cpu.pressure ... Shows pressure stall information for CPU ... This file accounts for all the processes in the cgroup." cgroup-v2 page.
- Consequence (inference): per-VM `cpu.pressure` cannot by itself tell contention from the VM's own quota; `cpu.stat` `nr_throttled` separates them.

### 1.5 cpu.idle, cpu.uclamp

- cpu.idle: "This is the cgroup analog of the per-task SCHED_IDLE sched policy ... the cgroup itself will be treated as very low priority relative to its peers." cgroup-v2 page. systemd: CPUWeight=idle "will get CPU resources only when there are no processes not marked in this way to execute in this cgroup or its siblings." Weight reads 0 when idle is set (cgroup-v2 page).
- uclamp is a hint, not a share: "Uclamp is a hinting mechanism that allows the scheduler to understand the performance requirements and restrictions of the tasks". "For task placement case, only Energy Aware and Capacity Aware Scheduling (EAS/CAS) make use of uclamp for now, which implies that it is applied on heterogeneous systems only." It also "will influence the CPU frequency selection" with schedutil. Source: https://docs.kernel.org/scheduler/sched-util-clamp.html. On a homogeneous desktop-class host it is therefore not a CPU-time-sharing tool (inference from the quote).
- AllowedCPUs=: "Restrict processes to be executed on specific CPUs." and "Setting AllowedCPUs= or StartupAllowedCPUs= does not guarantee that all of the CPUs will be used". systemd.resource-control page. Maps to cpuset.

## 2. Known problems of CFS quota throttling

### 2.1 Multi-threaded burn-then-stall

- Mechanism: quota is handed out in slices to per-CPU run queues. "A slice of quota is transferred from the global quota to the per-CPU queue" and "This slice amount defaults to 5ms". "If an application only has 100ms of quota (1 CPU), and the kernel uses 5ms slices, the application can only use 20 cores before running out of quota". Source: https://engineering.indeedblog.com/blog/2019/12/cpu-throttling-regression-fix
- The pause itself: Go team, "Throttling is a blunt mechanism for restricting containers that would otherwise exceed their CPU limit: it completely pauses application execution for the remainder of the throttling period." and "The throttling period is typically 100ms, so throttling can cause substantial tail latency impact". Source: https://go.dev/blog/container-aware-gomaxprocs
- The same quota can be filled by few threads for the whole period or many threads briefly: "the limit could also be filled by running 16 threads for 50ms each". Same page.
- Multi-thread illustration in a paper: "If the containers were multi-threaded ... the limit constrains the cumulative CPU time across all threads (e.g., avg. of 15ms CPU runtime per core with four threads)." Source: https://arxiv.org/html/2510.10747v1 ("CPU-Limits kill Performance: Time to rethink Resource Control", arXiv 2510.10747).
- Arithmetic (inference, not a quote): N runnable threads on N cores exhaust an M-CPU quota (M<N) after about M/N of the period (e.g. 8 threads, 4-CPU quota, 100ms period: 50ms run, 50ms stall). All guest vCPUs busy is the worst case.
- A direct source for "burn the quota in the first ms" wording was not found. The closest is an LWN reader comment (not an authoritative source): "you can use a lot of CPU right after being scheduled without the scheduler stopping you, especially in a multi-threaded process" https://lwn.net/Articles/925371/ (comments). Treat as anecdote.

### 2.2 Kernel fix history

- Commit 512ac999d275 "sched/fair: Fix bandwidth timer clock drift condition": per Indeed, "This change was introduced in the 4.18 kernel." It fixed "throttling that appeared to have no correlation with actual CPU usage ... clock-skew between the cores that resulted in the kernel prematurely expiring the quota for a period." It made quota expire strictly per period, which exposed the low-usage-high-throttling problem on many-core machines. Source: https://engineering.indeedblog.com/blog/2019/12/unthrottled-fixing-cpu-limits-in-the-cloud/
- Commit de53fd7aedb1 "sched/fair: Fix low cpu usage with high throttling by removing expiration of cpu-local slices" (Dave Chiluk, 2019-07-23, committed 2019-08-08). Quotes: "highly-threaded, non-cpu-bound applications running under cpu.cfs_quota_us constraints can hit a high percentage of periods throttled while simultaneously not consuming the allocated amount of quota." "This means that cpu limits no longer strictly apply per period for non-cpu bound applications, but that they are still accurate over longer timeframes." "In the case of an artificial testcase (10ms/100ms of quota on 80 CPU machine), this commit resulted in almost 30x performance improvement". Source: https://git.kernel.org/pub/scm/linux/kernel/git/torvalds/linux.git/commit/?id=de53fd7aedb100f03e5d2231cfce0e4993282425
- Backports and versions: "These changes are now a part of the 5.4+ mainline kernels." "Linux-stable: 4.14.154+, 4.19.84+, 5.3.9+". Source: https://engineering.indeedblog.com/blog/2019/12/cpu-throttling-regression-fix
- Residual 1 ms per CPU: "typically at most 1ms per cpu or as defined by min_cfs_rq_runtime". sched-bwc "CFS Bandwidth Quota Caveats". At the 2019 fix the doc says it "limits the burst ability to no more than 1ms per cpu".
- Newer change, per-task throttling (commit e1fad12dcb66, tip/sched/core 2025-09-03): "when a cfs_rq is throttled, record its throttled status but do not remove it from cpu's rq. Instead, for tasks that belong to this cfs_rq, when they get picked, add a task work to them so that when they return to user, they can be dequeued there." Source: https://lkml.iu.edu/hypermail/linux/kernel/2509.0/04201.html. Mainline release of this commit: not established (a search result suggested 6.18; unverified). It matters for VMs because a vCPU spends most time inside KVM_RUN; where a throttled vCPU is stopped is a kernel detail I did not verify.

### 2.3 Kubernetes guidance and the "remove CPU limits" debate

- Official docs map request to a weight and limit to a ceiling: "The CPU request typically defines a weighting. If several different containers (cgroups) want to run on a contended system, workloads with larger CPU requests are allocated more CPU time than workloads with small requests." and "The CPU limit defines a hard ceiling on how much CPU time the container can use." Source: https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/ (the page does not name cpu.weight; "weighting" only).
- Limit enforcement: "cpu limits are enforced by CPU throttling." Same page. Also: "A container might or might not be allowed to exceed its CPU limit for extended periods of time." (same page).
- Kubernetes docs are neutral; a Grafana SRE post on kubernetes.io argues for limits: "The points made there are totally valid - it doesn't make much sense to pay for compute power that will not be used due to limits, nor to artificially increase latency. This post strives to argue that limits have their legitimate use as well." Source: https://kubernetes.io/blog/2023/11/16/the-case-for-kubernetes-resource-limits/ (author states it is "my personal opinion").
- Tim Hockin (Kubernetes co-founder), May 2019 tweet, as reproduced by a third party: "Always set memory limit == request. Never set CPU limit" https://raw.githubusercontent.com/inevolin/k8s-cpu-limits-analyzed/main/README.md (links the tweet https://x.com/thockin/status/1134193838841401345). I could not fetch the tweet itself, so this is secondary.
- Zalando: a Zalando engineer authored the kubelet change "make CFS quota period configurable, adds a cli flag and config option to kubelet to be able to set cpu.cfs_period and defaults to 100ms as before. It requires to enable feature gate CustomCPUCFSQuotaPeriod." (commit message, linked from https://github.com/kubernetes/kubernetes/issues/51135, signed-off sandor.szuecs@zalando.de). Zalando's "disable CFS quota in all clusters" decision is attributed to slides by a search summary only (slideshare, 403); not read. Confidence: secondary / not established for the decision.
- Indeed: see 2.1/2.2. Their summary: "we lowered worst-case response latency in one of Indeed's applications from over two seconds to 30 milliseconds." https://engineering.indeedblog.com/blog/2019/12/unthrottled-fixing-cpu-limits-in-the-cloud/
- Buffer: not read. Not established.
- Paper position: the fundamental problem "lies not in the policies (how much to allocate), but rather in the mechanism used today". It quotes an operator: "A service with 16 CPUs didn't utilize more than 10 CPUs due to throttling. We eliminated the issue by eliminating c.limits altogether." Also a legitimate use of throttling: "they want their free-tier users to see their CPU utilization and throttle when they hit the quota (thus prompting them to upgrade)." Source: https://arxiv.org/html/2510.10747v1
- Go team's neutral summary: "there are many other factors to consider when deciding whether to set a CPU limit, such as prioritizing utilization of idle resources by avoiding limits vs prioritizing predictable latency by setting limits." https://go.dev/blog/container-aware-gomaxprocs

### 2.4 EEVDF (Linux 6.6) and weight/quota behaviour

- "The Earliest Virtual Deadline First (EEVDF) scheduler was merged as an option for the 6.6 kernel." Source: https://lwn.net/Articles/969062/
- Kernel doc: "Similarly to CFS, EEVDF aims to distribute CPU time equally among all runnable tasks with the same priority." Source: https://docs.kernel.org/scheduler/sched-eevdf.html. The page says nothing about cgroups, weights across groups, or bandwidth control (searched for cgroup, bandwidth, quota, throttl: no hits).
- The cgroup-v2 doc was not changed in meaning: `cpu.weight` and `cpu.max` still "affects only processes under the fair-class scheduler". Same cgroup-v2 page.
- LWN comment by a reader, not authoritative: "EEVDF is work conserving as is CFS ... Throttled tasks due to cpu limits are removed from the run queue and are not runnable and are not contending." https://lwn.net/Articles/925371/ (comments). Whether EEVDF changed quota-induced latency: not established. The per-task throttle change in 2.2 happened on top of EEVDF-era kernels and is a separate change.
- Not established: any measured comparison of throttling latency CFS vs EEVDF.

## 3. vCPU count versus CPU time in KVM guests

### 3.1 N vCPUs, fewer real cores

- vCPUs are host threads. The cgroup doc says only that it controls threads/processes; KVM-side: `record_steal_time` reads the vCPU thread's scheduler accounting: "steal += current->sched_info.run_delay - vcpu->arch.st.last_steal;" https://github.com/torvalds/linux/blob/master/arch/x86/kvm/x86.c (line ~2143).
- SUSE: "A single VM Guest with more virtual CPUs than the VM Host Server has CPUs is always a misconfiguration." and "If you allocate more processors than needed in the VM Guest, this will negatively affect the performance of host and guest." Source: https://documentation.suse.com/sles/15-SP4/single-html/SLES-virtualization-best-practices/ (section 4.5.1)
- Same page: "VM Guests running on an overcommitted host will experience increased latency and a negative effect on per-VM Guest throughput is also likely to be observed." And: "Unless you know exactly how many virtual CPUs are required for a VM Guest, start with one. Target a CPU workload of approximately 70% inside your VM".
- The pathology "N vCPUs under an M<N quota": one real report (mailing-list mirror, thread of 2026-08-25): https://ratatoskr.run/lkml/2026/08/17458850/t .
  - Reporter: a 128-vCPU guest on a 96-CPU host with `cpu.cfs_quota_us = 400000` (4 CPUs, 100 ms period) hangs early in boot. "if I set cpu.cfs_quota_us to -1, or enlarge it beyond a certain point, the guest boots fine."
  - A second developer reproduced it on x86 (64 cores / 128 CPUs, 128-vCPU VM): "with quota set to 4 cpus, the VM booted fine; when I further reduced quota to 1 cpu, the guest kernel would dump a ton of soft lockups during boot."
  - A scheduler developer's first reaction: "Sounds a lot like guest side lock-holder preemption stalling the guest."
  - Reporter, on pinning: "With 1:1 static vCPU pinning, the issue no longer occurs." and restricting vCPU tasks to host CPUs 0-3 "the issue also disappears."
  - Cause unresolved in the thread I read. No source quantifies the pathology at small N (for example 4 vCPUs under a 2-CPU quota).
- Inference from the above: quota below vCPU count makes vCPUs stop together mid-critical-section, which is the lock-holder-preemption case; pinning vCPUs to as many host CPUs as the quota allows removed the problem in that report.

### 3.2 Lock-holder / lock-waiter preemption, PV spinlocks, PLE

- LHP: "while the VCPU is not running, the effective critical region time goes from being microseconds to milliseconds, until it gets scheduled again." LWN, https://lwn.net/Articles/289039/ ("Paravirtual spinlocks", describing Friebel's Xen Summit 2008 talk).
- Ticket-lock amplification (waiter-side): "If all the contending VCPUs are not currently running on real CPUs, then VCPU scheduler will run some random subset of them. If it isn't a given VCPUs turn to take the lock, it will spin, burning a VCPU timeslice." and "One of the results Thomas presents is a kernbench run which normally takes less than a minute going for 45 minutes, with 99+% spent in ticket lock contention." Same LWN page (2008, ticket locks; modern guests use queued spinlocks, see next bullet).
- PV mechanism: "If a CPU has been waiting for a spinlock for SPIN_THRESHOLD iterations, then call out to the __ticket_lock_spinning() pvop, which allows a backend to block the vCPU rather than spinning." https://lwn.net/Articles/487583/ (2012 patch series; the KVM-era queued-spinlock form is in the guest source below).
- Current guest code: `kvm_spinlock_init()` logs "PV spinlocks enabled", or disables them: "PV spinlocks disabled with KVM_HINTS_REALTIME hints", "PV spinlocks disabled, single CPU", "PV spinlocks disabled, no host support" (needs KVM_FEATURE_PV_UNHALT). Source: https://github.com/torvalds/linux/blob/master/arch/x86/kernel/kvm.c (line ~1133). The same file gates PV TLB flush and PV sched yield on `num_possible_cpus() != 1`.
- Cloud Hypervisor starts from KVM's supported CPUID and ORs in bits: for leaf 0x4000_0001 it sets `KVM_FEATURE_MSI_EXT_DEST_ID` and, only with `kvm_hint_realtime`, `KVM_HINTS_REALTIME`. Source: https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/arch/src/x86_64/mod.rs (lines ~1113-1121). Its doc: with the hint "A Linux guest then disables the paravirtual spinlock, TLB flush and scheduler yield paths" https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/docs/cpu.md. So by default the PV paths remain available to the guest; whether a given guest kernel enables them: not established for any specific guest image. Do not set `kvm_hint_realtime` on shared host CPUs: the doc says "Only enable this option when each vCPU is pinned to its own host CPU".
- PLE (hardware spin detection): "ple_window: upper bound on the amount of time a guest is allowed to execute in a PAUSE loop. Tests indicate that most spinlocks are held for less than 2^12 cycles". On a PAUSE exit KVM calls `kvm_vcpu_on_spin(vcpu, true)` (directed yield to another vCPU). Source: https://github.com/torvalds/linux/blob/master/arch/x86/kvm/vmx/vmx.c (comment above `ple_gap`; `handle_pause`). Intel-only; the AMD equivalent was not checked.
- Academic: an APLE paper (CloudCom 2015, Shan, Ding, Gehani) states PLE alone is not a full answer per a search summary; PDF not readable by my tools. Not established beyond that.

### 3.3 Steal time

- Guest-visible definition: "steal: the amount of time in which this vCPU did not run, in nanoseconds. Time during which the vcpu is idle, will not be reported as steal time." Source: https://docs.kernel.org/virt/kvm/x86/msr.html (MSR_KVM_STEAL_TIME). Also `/proc/stat` "steal ... Stolen time, which is the time spent in other operating systems when running in a virtualized environment" https://man7.org/linux/man-pages/man5/proc_stat.5.html
- Implementation: host adds the vCPU thread's `sched_info.run_delay` (x86.c line above). `run_delay` is time spent waiting on a runqueue, set in `sched_info_arrive/dequeue` (https://github.com/torvalds/linux/blob/master/kernel/sched/stats.h).
- Is quota throttling reported as steal? Yes on current master, established by code reading (not run). Path: `throttle_cfs_rq()` queues `task_throttle_setup_work()` on the running task; the work runs at return to user, and for a vCPU thread also before guest entry (`xfer_to_guest_mode_work()` calls `resume_user_mode_work()`, which runs `task_work_run()`; kernel/entry/virt.c). `throttle_cfs_rq_work()` calls `dequeue_task_fair(rq, p, DEQUEUE_SLEEP | DEQUEUE_THROTTLE)` directly, bypassing core `dequeue_task()`, the only caller of `sched_info_dequeue()`, and then `resched_curr()`. The task's state stays TASK_RUNNING, so at the context switch `sched_info_switch()` -> `sched_info_depart()` sees `task_is_running(t)` and calls `sched_info_enqueue()`, stamping `last_queued`. `tg_unthrottle_up()` re-enqueues with `enqueue_task_fair(rq, p, ENQUEUE_WAKEUP)` directly; when the task next runs, `sched_info_arrive()` adds `now - last_queued`, which includes the throttled interval, to `run_delay`, and `record_steal_time()` (x86.c) reports that `run_delay` delta to the guest as steal. KVM x86 Kconfig has `select SCHED_INFO`, so the accounting is always built. Sources: https://raw.githubusercontent.com/torvalds/linux/master/kernel/sched/fair.c , .../kernel/sched/stats.h , .../kernel/sched/core.c , .../kernel/entry/virt.c. Older kernels (cfs_rq-level throttling) were not read. An empirical check (throttle a vCPU thread, read guest `steal` in /proc/stat) is still worth running. (corrected in 06-verification.md #15)
- The 128-vCPU report above shows host `cpu.stat` values (`nr_throttled`, `throttled_time`) as the host-side evidence; the guest could not see the quota. Same URL.
- An optional paravirt hint: `preempted` field: "Non-zero values mean the vCPU has been preempted." (msr.html). Guests use it for PV scheduling decisions.

### 3.4 Guest runtimes sized by nproc, Go specifically

- Go 1.25: "On Linux, the runtime considers the CPU bandwidth limit of the cgroup containing the process, if any. If the CPU bandwidth limit is lower than the number of logical CPUs available, GOMAXPROCS will default to the lower limit." Source: https://go.dev/doc/go1.25 ("Container-aware GOMAXPROCS"). Prior: "GOMAXPROCS defaults to the number of logical CPUs available at startup (runtime.NumCPU)."
- Dynamic: "On all OSes, the runtime periodically updates GOMAXPROCS if the number of logical CPUs available or the cgroup CPU bandwidth limit change." Same page. So guest CPU hotplug changes GOMAXPROCS for guest Go processes that did not set it.
- Inside a VM the process sees the guest's cgroup tree and guest CPUs. A quota on the host unit is invisible to it. (Inference from "the cgroup containing the process" plus the cgroup being per kernel; no source discusses VMs.) So a guest Go program with 8 vCPUs and a 4-CPU host quota gets GOMAXPROCS=8 and meets 2.1.
- Go team: "The worst behaviors from a mismatch between GOMAXPROCS and effective CPU limits occur when GOMAXPROCS is significantly higher than the effective CPU limit." https://go.dev/blog/container-aware-gomaxprocs
- A guest can also set a quota inside itself (a cgroup `cpu.max` on the agent's cgroup in the guest) so Go sees it. Not tested; the doc only says the runtime reads "the cgroup containing the process".

### 3.5 vCPU:pCPU ratio guidance

- OpenStack Compute: current default is not 16. Config reference: `initial_cpu_allocation_ratio` "Default: 4.0" ("Initial virtual CPU to physical CPU allocation ratio."), and `cpu_allocation_ratio` default `<None>`. Source: https://docs.openstack.org/nova/latest/configuration/config.html . Scheduler doc: "Prior to the 19.0.0 Stein release, if left unset, the cpu_allocation_ratio defaults to 16.0" and "Starting with the 27.0.0 Antelope release ... initial_cpu_allocation_ratio ... defaults to 4.0". Source: https://docs.openstack.org/nova/latest/admin/configuration/schedulers.html
- An older OpenStack architecture guide still says "CPU allocation ratio: 16:1": https://docs.openstack.org/arch-design/design-compute/design-compute-overcommit.html . It also says overcommit comes "at the cost of reducing the performance of the instances."
- SUSE: "if you know that all the VM Guests virtual CPUs will not be loaded more than 50% then you can assume that overcommitting the host by a factor of 2 ... will work well." Also: "if you know that all the virtual CPUs of the VM Guests will try to run at 100% for most of the time then even having one virtual CPU more than the host has CPUs is already a misconfiguration." And "Overcommitting to a point where the cumulative number of virtual CPUs is higher than 8 times the number of physical cores ... will most likely lead to a malfunctioning and unstable system". Source: https://documentation.suse.com/sles/15-SP4/single-html/SLES-virtualization-best-practices/
- Red Hat: pages returned HTTP 403 to my tools. Search snippet only: RHEL 5/6 guides said KVM "should safely support guest virtual machines with loads under 100% at a ratio of five VCPUs (on 5 virtual machines) to one physical CPU" and "Do not overcommit guest virtual machines on more than the physical number of processing cores." RHEL 7+ says the ratio is workload-dependent. Not read directly.
- VMware: the sizing pages I could open (Broadcom KB 438023) did not render the guidance text, and the vCAT page did not resolve. Search-snippet claims (about 3:1 typical, 5% CPU Ready per vCPU) are not established from a page I read.
- Interpretation caution: all these ratios count vCPUs whose duty cycle is low (VDI, web). A coding-agent session fits "busy in bursts"; no source gives a ratio for it. Not established.

## 4. Cloud Hypervisor specifics

All from the repo's main branch at fetch time. The latest release then was v55.0 (published 2026-11-19, from the GitHub releases API). README: "the minimum supported host kernel version is 6.8". Docs on `main` may be newer than a deployed binary; check the deployed version before relying on any option below (several, e.g. `core_scheduling`, `kvm_hint_realtime`, `memory_restore_mode`, are not tied to a version number in the docs).

### 4.1 --cpus (docs/cpu.md)

Source: https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/docs/cpu.md
- `boot`: "Number of vCPUs present at boot time ... default value of `1`".
- `max`: "By default this option takes the value of `boot`, meaning vCPU hotplug is not expected and can't be performed." and "The value must be greater than or equal to the number of boot vCPUs."
- `topology`: `topology=<threads_per_core>:<cores_per_die>:<dies_per_package>:<packages>`; "It can be useful to describe to the guest the same topology found on the host".
- `affinity`: "By default each vCPU runs on the entire host CPU set." Per-vCPU host CPU lists: `affinity=[0@[2,3],1@[0,1]]`. Doc rationale: "ensuring multiple VMs won't affect the performance of each other".
- `core_scheduling` (`vm` default, `vcpu`, `off`): "This option controls Linux core scheduling (`PR_SCHED_CORE`) for vCPU threads, which prevents untrusted tasks from sharing SMT siblings." `vm` (default): "All vCPU threads share a single core scheduling cookie." "On hosts without SMT, the option silently has no effect."
- `kvm_hint_realtime`: see 3.2.
- `features`: only `amx` documented. `nested`, `profile` (experimental), `x-cpuid-overrides` exist; not relevant here.

### 4.2 CPU hotplug (docs/hotplug.md)

Source: https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/docs/hotplug.md
- Platform: "Currently Cloud Hypervisor supports hot plugging of CPUs devices (x86 only), PCI devices and memory resizing."
- Guest kernel: "For hotplug on Cloud Hypervisor ACPI GED support is needed in the guest kernel. Linux includes it with `CONFIG_ACPI` since version 5.5."
- Mechanism: "Specifying a number of maximum potential vCPUs that is greater than the number of default (boot) vCPUs" plus "Making a HTTP API request to the VMM". `ch-remote --api-socket=/tmp/ch-socket resize --cpus 8`.
- Guest must online: "The kernel does not bring up the CPUs immediately and instead the user must "online" them from inside the VM" via `echo 1 | tee /sys/devices/system/cpu/cpu[4,5,6,7]/online`; the example shows "Off-line CPU(s) list: 4-7" before onlining. A udev rule is not mentioned anywhere in the CH docs (searched "udev" in cpu, hotplug, snapshot_restore, live_migration, memory, balloon, api: no match). Not established.
- Unplug: "Removing CPUs works similarly by reducing the number in the "desired_vcpus" field of the resize API. The CPUs will be automatically offlined inside the guest so there is no need to run any commands inside the guest."
- Persistence: "After a reboot the added CPUs will remain." and after unplug "after a reboot the VM will be running with the reduced number of vCPUs."
- max is fixed at boot: no API to change `max` is documented (`max` described only as a boot option). The example boots with `--cpus boot=4,max=8`. Max vCPU ceiling imposed by KVM or CH: not established from docs.
- Direct-kernel boot and ACPI: the hotplug doc's own example launches with `--kernel custom-vmlinux.bin` and `--cmdline`, i.e. direct kernel boot, with hotplug via ACPI GED. README: "Cloud Hypervisor also supports direct kernel boot. For x86-64, a `vmlinux` ELF kernel (compiled with PVH support) or a regular bzImage are supported." https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/README.md . So hotplug does not require firmware boot; it requires guest ACPI support.
- API: `VmResize` has `desired_vcpus` (minimum: 1), `desired_ram`, `desired_balloon`. Source: https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/vmm/src/api/openapi/cloud-hypervisor.yaml
- Code behaviour (read in vmm/src/cpu.rs and vm.rs on main, https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/vmm/src/cpu.rs and vm.rs): `resize` errors with "DesiredVCpuCountIsZero" at 0, refuses while an earlier removal is still pending (`VcpuPendingRemovedVcpu`), and `Vm::resize` then sets `config.cpus.boot_vcpus = desired_vcpus`. (Inference: a later snapshot's config.json records the resized count as boot vCPUs. Not run.)
- Unplug can be pending until the guest acknowledges: `check_pending_removed_vcpu` loops over `pending_removal`. How long that takes, and whether a busy guest can delay it: not established.

### 4.3 Snapshot/restore and migration

Sources: https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/docs/snapshot_restore.md , .../live_migration.md
- Snapshot contents: "`config.json` contains the virtual machine configuration. It is used to create a similar virtual machine with the correct amount of CPUs, RAM, and other expected devices." `state.json` holds device/vCPU state; `memory-ranges` holds guest RAM (listing in the doc: 4 vCPUs, 4 GiB: `memory-ranges` 4294967296 bytes, `state.json` 217853 bytes). One data point, no per-vCPU breakdown.
- The doc says config.json "could be modified between the snapshot and restore phases to achieve some very special use cases. But for most cases, manually modifying the configuration should not be needed." Whether changing vCPU count across restore works: not established. Not stated as supported or unsupported.
- Whether a hot-plugged vCPU count survives restore: not documented; see the code inference in 4.2.
- A snapshotted VM is restored paused: "The new virtual machine is restored in a paused state". Restore modes: eager `copy` (default), `ondemand` (userfaultfd), `copyonwrite`. `copyonwrite` falls back to eager copy for hotplug memory: "zones with `host_numa_node`, `reserve`, `mergeable` or hotplug fields ... resizable RAM (`hotplug_size`, virtio-mem)".
- Clock: "`clock_restore_mode` sets the guest clock on the first resume after restore. The default, `advance`, adds the wall time from clock capture to that resume, including any time spent waiting for a manual `resume`. Use `clock_restore_mode=preserve` to skip that adjustment."
- Migration across versions: "Backward migrations, such as `v54 -> v52`, are **not** supported." and a heterogeneous fleet "need the use of a matching **CPU profile**, which are available since `v55`" (live_migration.md).

### 4.4 Memory: balloon and free page reporting

Source: https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/docs/balloon.md
- "`free_page_reporting`: Allow the guest to report lists of free pages. This feature doesn't require the balloon to be of any specific size ... Based on this information, the VMM can advise the host that it doesn't need these pages anymore." Default `off`; example `--balloon size=0,free_page_reporting=on`.
- Hotplug memory docs say "Memory hotplug uses virtio-mem by default. ACPI memory hotplug is deprecated" (hotplug.md). Memory and CPU resize "can be combined together into the same HTTP API request."
- Per-vCPU memory or boot-time cost: not in docs/cpu.md, hotplug.md, memory.md or performance_metrics.md. Searched for boot|vcpu in performance_metrics.md: the boot-time metric tests do not vary vCPU count in the doc.

### 4.5 Pause

Source (code, https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/vmm/src/cpu.rs): paused vCPU threads wait in `thread::park()` (blocked, not spinning). `resume` calls `notify_guest_clock_paused()` for every vCPU on x86 KVM with the comment "KVM_KVMCLOCK_CTRL updates internal KVM state that affects both pvclock (Linux) and the Hyper-V TSC reference page, so it must be called unconditionally."

## 5. What more vCPUs cost

### 5.1 Guest kernel memory

- Memory is allocated for possible CPUs, not online CPUs: "cpu_possible_mask: Bitmap of possible CPUs that can ever be available in the system. This is used to allocate some boot time memory for per_cpu variables that aren't designed to grow/shrink as CPUs are made available or removed. ... Trimming it accurately for your system needs upfront can save some boot time memory." Source: https://docs.kernel.org/core-api/cpu_hotplug.html
- Linux topology doc: "possible: CPUs that have been allocated resources and can be brought online if they are present." https://docs.kernel.org/admin-guide/cputopology.html
- Consequence (inference): a CH guest booted with `max=N` is likely to pay per-CPU memory for N CPUs even while only `boot` are online; the hotplug example's "Off-line CPU(s) list: 4-7" is consistent with that. The size per CPU: not established (no measured source found).

### 5.2 Boot time

- Firecracker spec target, at 1 vCPU: "It takes `<= 125 ms` to go from receiving the Firecracker InstanceStart API call to the start of the Linux guest user-space `/sbin/init` process." with "a microVM with `1 CPUs and 128 MiB of RAM`". Source: https://github.com/firecracker-microvm/firecracker/blob/main/SPECIFICATION.md
- One vendor measurement: "we benchmarked 2 vs 4 vCPUs with no measurable difference" (Firecracker v1.14.2, Graviton, 5 runs, "Variance was ±25ms across runs"). Source: https://numavm.com/blog/2026-03-10-1-second-boot/ . Secondary, ARM, 2 vs 4 only, no sweep. No source found for boot time at 8, 16, 32 vCPUs or for Cloud Hypervisor. Not established.

### 5.3 Snapshot size and restore time

- Firecracker: "The Firecracker snapshot create/resume performance depends on the memory size, vCPU count and emulated devices count." Source: https://github.com/firecracker-microvm/firecracker/blob/main/docs/snapshotting/snapshot-support.md . No numbers per vCPU.
- Cloud Hypervisor: snapshot size is dominated by RAM (4 GiB RAM, `memory-ranges` 4294967296 bytes; 4 vCPU `state.json` 217853 bytes). Restore time vs vCPU count: not established.

### 5.4 Idle vCPU host cost

- Timer ticks: SUSE, "the unused vCPU will still cause timer interrupts" (section 4.5.1 URL above).
- NO_HZ: "The CONFIG_NO_HZ_IDLE=y Kconfig option causes the kernel to avoid sending scheduling-clock interrupts to idle CPUs, which is critically important both to battery-powered devices and to highly virtualized mainframes." and "A mainframe running 1,500 OS instances might find that half of its CPU time was consumed by unnecessary scheduling-clock interrupts." Source: https://docs.kernel.org/timers/no_hz.html . Whether the guest kernel in use sets NO_HZ_IDLE: not established.
- Halt polling: "when a guest vcpu has ceded ... the host kernel polls for wakeup conditions before giving up the cpu to the scheduler in order to let something else run." "Thus this is a per vcpu (or vcore) value." Source: https://docs.kernel.org/virt/kvm/halt-polling.html . Default ceiling on x86: `#define KVM_HALT_POLL_NS_DEFAULT 200000` (200 microseconds) https://github.com/torvalds/linux/blob/master/arch/x86/include/asm/kvm_host.h (line 80). The doc says the interval grows only if polling pays off ("limit pointless polling"). Measured host CPU burned by N idle vCPUs: not established. A host-side poll is charged to the vCPU thread, hence to the VM's cgroup (inference; not stated in the doc).
- CH docs: "`cpuidle-haltpoll` driver, which lowers idle wake-up latency at the cost of busy-polling" applies only with `kvm_hint_realtime` (cpu.md).

## 6. SMT and NUMA on a single-socket desktop host

- What a CPU is: `nproc` counts logical CPUs, i.e. hardware threads. SUSE: "CPU Hyper-Threading: this implementation is used to improve parallelization of computations, but this is not as efficient as a dedicated core." (URL in 3.1). Linux topology doc defines possible/present/online sets over logical CPUs (cputopology page above); it does not discuss SMT yield.
- Measured SMT yield: only secondary or search snippets, since AnandTech and Phoronix pages were blocked (HTTP 403 / bot wall) to my tools.
  - AnandTech, Zen 3: "in single threaded workloads... we saw no change in performance when SMT is enabled, while in multi-threaded workloads, we saw an average uplift in performance of +22% when SMT was enabled." (search snippet only; https://anandtech.com/show/16261/investigating-performance-of-multithreading-on-zen-3-and-amd-ryzen-5000/5)
  - SC17 poster on Broadwell SPEC CPU2006: per-benchmark SMT speedups "0.90 to 1.58 with an average speedup of 1.20" (search snippet only; https://sc17.supercomputing.org/SC17%20Archive/tech_poster/poster_files/post181s2-file3.pdf; PDF unreadable).
  - Inference: two sibling threads yield roughly 1.2x one core on throughput workloads, with a wide range including slowdown. A 6-core/12-thread host is about 7 cores of throughput, not 12. Confidence: low-medium.
- Core scheduling (security): "A cross-HT attack involves the attacker and victim running on different Hyper Threads of the same core. MDS and L1TF are examples of such attacks. The only full mitigation of cross-HT attacks is to disable Hyper Threading (HT)." and "It allows HT to be turned on safely by ensuring that only tasks in a user-designated trusted group can share a core." Cost: "When total_threads <= N_CPUS/2, the extra overhead may cause core scheduling to perform more poorly compared to SMT-disabled". Source: https://docs.kernel.org/admin-guide/hw-vuln/core-scheduling.html . Also "Core scheduling cannot protect against MDS attacks between the siblings" in some cases (end of page). Cloud Hypervisor default `core_scheduling=vm`: see 4.1.
- NUMA: a single-socket part is one NUMA node in the normal case (not verified for the specific CPU). VMware's sizing KB describes NUMA as a multi-socket concern: "Modern multi-socket servers divide memory among the processor sockets." https://knowledge.broadcom.com/external/article/438023/rightsizing-virtual-machines-on-esxi-80.html . Whether a desktop part with multiple core complexes presents several nodes: not established.
- cpuset pinning on small hosts:
  - In the 128-vCPU report, restricting vCPUs to a small cpuset removed the stall. Source in 3.1. This was under a quota; no source compares pinning with weights only.
  - SUSE: "Even though vcpupin can improve performance, it can complicate live migration." Same SUSE page, section 4.5.2.
  - cgroup v2 cpuset partitions give exclusivity: "A partition has exclusive access to the set of exclusive CPUs allocated to it. Other cgroups outside of that partition cannot use any CPUs in that set." https://docs.kernel.org/admin-guide/cgroup-v2.html . Exclusive sets are not work-conserving by definition (inference): idle pinned CPUs cannot be borrowed.
  - Whether pinning helps or hurts a 6C/12T host running many bursty VMs: not established by any source.

## 7. Frozen and paused VMs

- cgroup freezer (v2): "Writing "1" to the file causes freezing of the cgroup and all descendant cgroups. This means that all belonging processes will be stopped and will not run until the cgroup will be explicitly unfrozen." and "Processes in the frozen cgroup can be killed by a fatal signal." Source: https://docs.kernel.org/admin-guide/cgroup-v2.html (`cgroup.freeze`). Stopped tasks use no CPU (inference from "will not run").
- Freeze may never complete for KVM: a merged OpenSandbox change reports "pausing the container via `cgroup.freeze` can deadlock indefinitely." Cause given: KVM worker threads such as `kvm_nx_huge_page_recovery_worker` are attached to the QEMU process's cgroup, and "kernel threads do not process user-space signals, the cgroup v2 freezer never transitions to `frozen 1`". Source: https://github.com/opensandbox-group/OpenSandbox/pull/1986 (tested on Rocky Linux 9.8, kernel 5.14). A 2025 kernel patch on the same issue (vhost kthreads) is cited in a search summary only; LKML was bot-blocked. Whether a current kernel still behaves this way: not established. This applies to a systemd unit that holds a Cloud Hypervisor process, since freezing a unit freezes its cgroup (inference).
- KVM-level pause: `KVM_KVMCLOCK_CTRL`: "This ioctl sets a flag accessible to the guest indicating that the specified vCPU has been paused by the host userspace. The host will set a flag in the pvclock structure that is checked from the soft lockup watchdog." Source: https://docs.kernel.org/virt/kvm/api.html (4.70). Cloud Hypervisor calls it on resume (4.5). Firecracker: "On x86_64, a notification for KVM-clock is injected to notify the guest about being paused." https://github.com/firecracker-microvm/firecracker/blob/main/docs/snapshotting/snapshot-support.md
- A cgroup freeze does not call this ioctl (nothing tells KVM the vCPU threads were stopped). Whether a guest then logs soft lockups on thaw: a 2012 KVM series motivated the flag with "soft lockup message when KVM is stopped by host" per a search result (lkml.iu.edu hypermail 1203.1/01424); not read. Not established for cgroup freeze specifically.
- Watchdogs in guests: "Watchdog timers, such as the lock detector in Linux may fire accidentally when running under hardware virtualization due to timer interrupts being delayed or misinterpretation of the passage of real time." Source: https://docs.kernel.org/virt/kvm/x86/timekeeping.html (section 4.6).
- Timers after resume: the timekeeping doc discusses lost ticks and catch-up: "it may be necessary to inject additional interrupts into the guest in order to increase the effective interrupt rate" and notes guests may "become aware of lost ticks and compensate for them internally". Same page. A burst of timer events after a long pause: not established as measured. Restore clock handling for Cloud Hypervisor is in 4.3 (`clock_restore_mode`); Firecracker documents a jump: "Note that this may cause issues within the guest as the clock will appear to suddenly jump." https://github.com/firecracker-microvm/firecracker/blob/main/docs/snapshotting/snapshot-support.md
- Steal on resume: the steal counter is based on `run_delay` (3.3); if tasks are frozen rather than runnable, `run_delay` is not accruing (inference); not verified.

## 8. Alternatives to static sizing: "burst when idle, fair when busy"

### 8.i Many vCPUs and weights only, no quota

- Weights are work-conserving (1.1). With no `cpu.max`, an idle host lets one VM use all cores; under contention shares follow weight among active siblings.
- Cost side: more vCPUs than cores means 3.1/3.2 effects exist only under contention (inference): preemption of a lock holder needs a competing runnable thread. SUSE says overcommit works when the guests' vCPUs are mostly idle: "will not be loaded more than 50%" (3.5).
- Go in the guest: GOMAXPROCS = vCPUs, with no quota to cause the throttling pathology (inference from 2.1 + 3.4). The Go blog still warns: "CPU spikes from high GOMAXPROCS can still have an adverse impact on application behavior" under weight-based sharing, but calls it "softer" than throttling: "The weight-based constraint of exceeding requests is "softer" than the hard period-based throttling of CPU limits".
- Kubernetes' own default direction: "It is common to create containers with a CPU request but no CPU limit, as this allows containers to utilize machine CPU resources beyond the CPU request that would otherwise be idle due to lack of load from other containers." https://go.dev/blog/container-aware-gomaxprocs
- Gap: weights give no cap against a runaway VM beyond fair sharing; a busy VM still takes its weighted share of all cores, which is the intended behaviour.

### 8.ii Quota plus cpu.max.burst

- See 1.3: burst only banks unused quota from earlier periods; it smooths bursts but keeps the average at quota. Inference: it does not fix the multi-thread stall (2.1) when threads are persistently busy, because a persistently busy group has no unused quota to bank.
- Kernel doc: "Test results showed that when there many cgroups or CPU is under utilized, the interference is limited." (sched-bwc, burst section.)
- Not exposed by systemd (1.3).

### 8.iii Live CPUQuota / CPUWeight changes plus vCPU hotplug

- systemd: `set-property` "allows changing configuration parameter properties such as resource control settings at runtime. Not all properties may be changed at runtime, but many resource control settings (primarily those in systemd.resource-control(5)) may." And: "The changes are applied immediately, and stored on disk for future boots, unless --runtime is passed". Example given: `systemctl set-property foobar.service CPUWeight=200`. Source: https://www.freedesktop.org/software/systemd/man/latest/systemctl.html . CPUQuota is in the resource-control page, hence in the "many" set; the page does not list CPUQuota specifically for set-property. The docs do not say anything specific about transient units: `systemd-run` "Sets a property on the scope or service unit that is created" (--property=) https://www.freedesktop.org/software/systemd/man/latest/systemd-run.html . Whether set-property works on a running transient unit: implied (units are units) but not stated in the docs I read.
- Kernel side: updating cpu.max "will result in it becoming unthrottled" (1.2), so raising a quota takes effect at once.
- Hotplug side (4.2): `resize --cpus N` adds vCPUs; the guest must online them via sysfs; `max` is fixed at boot; unplug is automatic but may be pending. Guest Go: GOMAXPROCS re-evaluated periodically (3.4).
- Coupling: raising quota and vCPUs together keeps quota >= vCPU count, which avoids the burn-then-stall case (inference).
- Not established: time for the guest to online a hotplugged vCPU; cost of changing vCPU count on a guest with a running agent.

### 8.iv sched_ext and uclamp

- uclamp: see 1.5; hint for frequency and heterogeneous placement, not CPU share.
- sched_ext: "The fair-class scheduler enforces CPU controller settings such as cpu.max, cpu.weight and cpu.idle. For sched_ext tasks, the scheduler core communicates these settings to the BPF scheduler ... Each BPF scheduler is responsible for implementing the scheduling semantics of these settings and may choose to ignore them." Source: https://docs.kernel.org/scheduler/sched-ext.html . The tree includes an example: "scx_flatcg[.bpf].c: A flattened cgroup hierarchy scheduler implementing hierarchical weight-based cgroup CPU control by compounding each cgroup's share at every level into a single flat scheduling layer." Same page. API stability: "The APIs provided by sched_ext to BPF schedulers programs have no stability" (section "ABI Instability"; the rest of the sentence says they may change "without warning between kernel" versions). Which kernel version introduced sched_ext, and whether the target host kernel has `CONFIG_SCHED_CLASS_EXT`: not established (the doc says only that CONFIG_SCHED_CLASS_EXT enables it).

### 8.v Per-member slices (hierarchical fairness)

- Kernel: weights are per sibling set (1.1): "A parent's resource is distributed by adding up the weights of all active children and giving each the fraction matching the ratio of its weight against the sum." So a member slice with equal weight to another gets an equal share of the parent no matter how many VM units it holds; within the slice, its VMs split that share by their weights. Only active children count, so an idle member's share is redistributed (work-conserving).
- systemd: "Slices are organized hierarchically in a tree. The name of the slice encodes the location in the tree." and "The root slice is named -.slice." Source: https://www.freedesktop.org/software/systemd/man/latest/systemd.slice.html . "Note that slice units cannot be templated" (same page, so a per-member slice needs its own unit or a transient one; `systemd-run --slice=` creates the unit in a slice: "--slice= Make the new .service or .scope unit part of the specified slice").
- Example of equal split among children: user.slice (resource-control page, 1.1).
- cpu.max composes down the tree too (1.2), so a quota on a member slice bounds that member's total. A parent's quota can throttle children that still have runtime ("even though the child may have runtime remaining it will not be allowed to until the parent's runtime is refreshed", sched-bwc).
- Internal-process rule: "Non-root cgroups can distribute domain resources to their children only when they don't have any processes of their own." cgroup-v2 page ("No Internal Process Constraint"). A member slice with VM units as children satisfies this when the slice has no processes of its own (inference).
- Not established: behaviour of weight-based fairness when a member's VMs are blocked in cgroup freezer, or the effect of many sibling cgroups on scheduler overhead.

## Summary table

| claim | source URL | confidence (read directly / secondary / not established) |
|---|---|---|
| cpu.weight splits a parent's CPU among active children by weight; work-conserving | https://docs.kernel.org/admin-guide/cgroup-v2.html | read directly |
| Weight range 1-10000, default 100; cpu.max default "max 100000" | https://docs.kernel.org/admin-guide/cgroup-v2.html | read directly |
| Quota is total CPU time across all CPUs per period; throttled threads wait for next period | https://docs.kernel.org/scheduler/sched-bwc.html ; https://go.dev/blog/container-aware-gomaxprocs | read directly |
| Quota handed out in 5 ms slices; 1 CPU of quota is used up by 20 cores; slice leftovers up to 1 ms per CPU | https://engineering.indeedblog.com/blog/2019/12/cpu-throttling-regression-fix ; https://docs.kernel.org/scheduler/sched-bwc.html | read directly |
| Changing cpu.max unthrottles a throttled group | https://docs.kernel.org/scheduler/sched-bwc.html | read directly |
| cpu.stat bandwidth counters are non-hierarchical; cpu.stat.local includes ancestor throttling | https://docs.kernel.org/admin-guide/cgroup-v2.html | read directly |
| cpu.max.burst banks unused quota, caps at [0,$MAX], long-run average still quota | https://docs.kernel.org/scheduler/sched-bwc.html ; https://lwn.net/Articles/844976/ | read directly |
| systemd has no burst option (0 matches for "burst") | https://www.freedesktop.org/software/systemd/man/latest/systemd.resource-control.html | read directly (page search) |
| PSI "some"/"full" definitions; system-wide CPU full is zero | https://docs.kernel.org/accounting/psi.html | read directly |
| cgroup-level CPU "full" includes throttling by cpu.max | https://github.com/torvalds/linux/blob/master/kernel/sched/psi.c | read directly (code comment, master) |
| uclamp acts on frequency selection and EAS/CAS placement (heterogeneous systems), not CPU share | https://docs.kernel.org/scheduler/sched-util-clamp.html | read directly |
| systemd CPUWeight/CPUQuota/CPUQuotaPeriodSec map to cpu.weight/cpu.max; period clamp 1ms-1000ms | https://www.freedesktop.org/software/systemd/man/latest/systemd.resource-control.html | read directly |
| systemd slice example: weights compose between siblings (1:6 vs 5:6; equal split under user.slice) | https://www.freedesktop.org/software/systemd/man/latest/systemd.resource-control.html | read directly |
| systemctl set-property changes resource controls at runtime, immediately; --runtime is not persisted | https://www.freedesktop.org/software/systemd/man/latest/systemctl.html | read directly |
| set-property explicitly works on a running transient unit / on CPUQuota | (no page states it) | not established |
| Commit 512ac999d275 (4.18) exposed excess throttling; de53fd7aedb1 (2019) removed slice expiration, 30x on 10ms/100ms quota on 80 CPUs | https://git.kernel.org/pub/scm/linux/kernel/git/torvalds/linux.git/commit/?id=de53fd7aedb100f03e5d2231cfce0e4993282425 ; https://engineering.indeedblog.com/blog/2019/12/unthrottled-fixing-cpu-limits-in-the-cloud/ | read directly |
| Fix in 5.4+, stable 4.14.154+/4.19.84+/5.3.9+ | https://engineering.indeedblog.com/blog/2019/12/cpu-throttling-regression-fix | read directly (vendor blog) |
| Per-task throttle model (tip/sched/core 2025-09-03) keeps throttled cfs_rq on rq, dequeues tasks at return to user | https://lkml.iu.edu/hypermail/linux/kernel/2509.0/04201.html | read directly |
| Mainline version containing per-task throttle | (search suggested 6.18) | not established |
| K8s: request ~ weighting under contention; limit = hard ceiling enforced by throttling | https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/ | read directly |
| K8s docs do not say "cpu.weight" or "cfs shares" | https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/ | read directly (absence in page) |
| Hockin: "Never set CPU limit" | https://raw.githubusercontent.com/inevolin/k8s-cpu-limits-analyzed/main/README.md | secondary (tweet not fetched) |
| Zalando disabled CFS quota cluster-wide | (slideshare, 403) | not established; secondary via search summary |
| Zalando engineer authored the configurable CFS period flag for kubelet | https://github.com/kubernetes/kubernetes/issues/51135 | read directly (commit message) |
| Case for limits (Grafana SRE on kubernetes.io); paper against limits (arXiv 2510.10747) | https://kubernetes.io/blog/2023/11/16/the-case-for-kubernetes-resource-limits/ ; https://arxiv.org/html/2510.10747v1 | read directly |
| EEVDF merged as option in 6.6; doc silent on cgroups/bandwidth | https://lwn.net/Articles/969062/ ; https://docs.kernel.org/scheduler/sched-eevdf.html | read directly |
| EEVDF changes quota/weight behaviour | (no source) | not established |
| KVM steal = vCPU thread sched_info.run_delay delta | https://github.com/torvalds/linux/blob/master/arch/x86/kvm/x86.c | read directly (code) |
| Steal excludes guest-idle time; /proc/stat steal = time in other OSes | https://docs.kernel.org/virt/kvm/x86/msr.html ; https://man7.org/linux/man-pages/man5/proc_stat.5.html | read directly |
| Host cgroup quota throttling shows up as guest steal | https://github.com/torvalds/linux/blob/master/kernel/sched/fair.c ; .../stats.h ; .../core.c ; .../kernel/entry/virt.c | established by code reading on master, not run (corrected in 06-verification.md #15) |
| 128 vCPUs under 4-CPU quota boot; under 1-CPU quota soft lockups; pinning/cpuset 0-3 removes it | https://ratatoskr.run/lkml/2026/08/17458850/t | secondary (mailing-list mirror), read directly |
| Lock-holder preemption inflates critical section from microseconds to milliseconds; ticket-lock storm | https://lwn.net/Articles/289039/ | read directly |
| Guest enables PV spinlocks only with PV_UNHALT, not with KVM_HINTS_REALTIME, not single-CPU | https://github.com/torvalds/linux/blob/master/arch/x86/kernel/kvm.c | read directly (code) |
| KVM PLE: ple_window comment; PAUSE exit -> kvm_vcpu_on_spin | https://github.com/torvalds/linux/blob/master/arch/x86/kvm/vmx/vmx.c | read directly (code) |
| Cloud Hypervisor `kvm_hint_realtime` disables PV spinlock/TLB/yield; only for pinned dedicated CPUs | https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/docs/cpu.md | read directly |
| Go 1.25 GOMAXPROCS uses cgroup CPU bandwidth limit; re-evaluated periodically | https://go.dev/doc/go1.25 | read directly |
| Guest Go cannot see a host-side quota | (inference from Go 1.25 notes) | not established (inference) |
| Go blog: weights "softer" than period throttling; GOMAXPROCS >> limit is the worst case | https://go.dev/blog/container-aware-gomaxprocs | read directly |
| OpenStack current default initial_cpu_allocation_ratio 4.0; 16.0 was pre-Stein/older guide | https://docs.openstack.org/nova/latest/admin/configuration/schedulers.html ; https://docs.openstack.org/nova/latest/configuration/config.html ; https://docs.openstack.org/arch-design/design-compute/design-compute-overcommit.html | read directly |
| SUSE: more vCPUs than host CPUs is a misconfiguration; 2x ok at <=50% load; >8x unstable | https://documentation.suse.com/sles/15-SP4/single-html/SLES-virtualization-best-practices/ | read directly |
| Red Hat 5:1 (RHEL 5/6) and "workload-dependent" (RHEL 7+) | docs.redhat.com (403) | secondary (search snippet) |
| VMware ratio guidance (3:1, 5% ready) | (pages not readable) | not established |
| CH: boot/max/topology/affinity/core_scheduling options and defaults | https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/docs/cpu.md | read directly |
| CH CPU hotplug: x86 only, needs ACPI GED (Linux >= 5.5 CONFIG_ACPI), max fixed at boot, guest onlines via sysfs, unplug automatic | https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/docs/hotplug.md | read directly |
| CH hotplug example uses direct kernel boot (--kernel) | https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/docs/hotplug.md | read directly |
| udev rule needed/recommended to online CPUs | (not in CH docs) | not established |
| `vm.resize` field desired_vcpus (min 1) | https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/vmm/src/api/openapi/cloud-hypervisor.yaml | read directly |
| After resize, config.cpus.boot_vcpus is set to the desired count | https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/vmm/src/vm.rs | read directly (code); snapshot consequence inferred |
| Hotplugged vCPU count preserved across snapshot/restore; changing vCPU count across restore | (docs silent) | not established |
| Snapshot = config.json + state.json + RAM-sized memory-ranges; restored paused; clock_restore_mode advance default | https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/docs/snapshot_restore.md | read directly |
| CH balloon free_page_reporting (default off) | https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/docs/balloon.md | read directly |
| CH paused vCPUs park; resume calls KVM_KVMCLOCK_CTRL | https://github.com/cloud-hypervisor/cloud-hypervisor/blob/main/vmm/src/cpu.rs | read directly (code) |
| Guest per-CPU memory allocated for possible CPUs | https://docs.kernel.org/core-api/cpu_hotplug.html | read directly |
| Per-vCPU guest memory in bytes | (no source) | not established |
| Firecracker boot <=125 ms at 1 vCPU/128 MiB; vendor: no difference 2 vs 4 vCPUs | https://github.com/firecracker-microvm/firecracker/blob/main/SPECIFICATION.md ; https://numavm.com/blog/2026-03-10-1-second-boot/ | read directly / secondary |
| Boot time vs vCPU sweep; CH boot time vs vCPU | (no source) | not established |
| Firecracker snapshot time depends on vCPU count (no numbers) | https://github.com/firecracker-microvm/firecracker/blob/main/docs/snapshotting/snapshot-support.md | read directly |
| Idle vCPUs cost timer interrupts; NO_HZ_IDLE avoids ticks (half CPU on 1,500-OS mainframe) | https://documentation.suse.com/sles/15-SP4/single-html/SLES-virtualization-best-practices/ ; https://docs.kernel.org/timers/no_hz.html | read directly |
| KVM halt polling is per vCPU, polls before yielding CPU; x86 ceiling 200000 ns | https://docs.kernel.org/virt/kvm/halt-polling.html ; https://github.com/torvalds/linux/blob/master/arch/x86/include/asm/kvm_host.h | read directly |
| Measured host CPU burned by idle vCPUs | (no source) | not established |
| SMT sibling yield about 1.2x a core (Zen 3 +22% MT; Broadwell avg 1.20) | https://anandtech.com/show/16261/investigating-performance-of-multithreading-on-zen-3-and-amd-ryzen-5000/5 ; https://sc17.supercomputing.org/SC17%20Archive/tech_poster/poster_files/post181s2-file3.pdf | secondary (search snippets; pages blocked) |
| Core scheduling lets SMT stay on safely for trusted groups; overhead when total_threads <= N_CPUS/2 | https://docs.kernel.org/admin-guide/hw-vuln/core-scheduling.html | read directly |
| NUMA is a multi-socket concern | https://knowledge.broadcom.com/external/article/438023/rightsizing-virtual-machines-on-esxi-80.html | read directly (one sentence; VMware context) |
| cpuset pinning helps or hurts small hosts with bursty VMs | (no source) | not established |
| cgroup v2 freezer stops all processes; KVM kernel worker threads can stop it reaching "frozen 1" | https://docs.kernel.org/admin-guide/cgroup-v2.html ; https://github.com/opensandbox-group/OpenSandbox/pull/1986 | read directly (PR is a secondary report, kernel 5.14) |
| KVM_KVMCLOCK_CTRL flags vCPU as paused for guest soft-lockup watchdog | https://docs.kernel.org/virt/kvm/api.html | read directly |
| cgroup freeze triggers KVM_KVMCLOCK_CTRL / guest softlockups on thaw | (no source) | not established |
| Timer burst after resume | https://docs.kernel.org/virt/kvm/x86/timekeeping.html (general lost-tick text only) | not established |
| sched_ext leaves cpu.max/weight/idle semantics to the BPF scheduler; API unstable | https://docs.kernel.org/scheduler/sched-ext.html | read directly |
| Slices form a tree; slice units cannot be templated | https://www.freedesktop.org/software/systemd/man/latest/systemd.slice.html | read directly |
| Per-member slice gives equal share regardless of VM count (weights among active siblings) | https://docs.kernel.org/admin-guide/cgroup-v2.html | read directly (consequence inferred) |
