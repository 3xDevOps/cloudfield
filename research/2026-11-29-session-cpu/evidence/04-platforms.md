# How other platforms decide CPU for a dev environment, sandbox or job

Access date for every URL: 2026-11-29.

Method and caveats:

- Every claim has a URL fetched in this session and a short quote. The fetch tool passes each page through a small summarising model, so quotes are the tool's returned text, not a diff against the raw page. Pages the tool returned in full (raw markdown) are marked `[raw]`.
- "not established" means no fetched page confirmed it. Search-result snippets were used only to find URLs, never as evidence.
- Pages that returned 403/404 and were therefore not read: codesandbox.io blog and docs, repost.aws knowledge-center, Replit Boosts and Core docs, Runloop and Morph pages (some alternates worked, see sections).
- The NSDI'20 Firecracker paper PDF could not be read (the fetch tool got compressed PDF streams and no PDF-to-text tool is installed). Firecracker statements below come from the repo docs instead.

---

## 1. Firecracker

Sources: https://raw.githubusercontent.com/firecracker-microvm/firecracker/main/docs/design.md, https://raw.githubusercontent.com/firecracker-microvm/firecracker/main/docs/prod-host-setup.md, https://github.com/firecracker-microvm/firecracker/blob/main/docs/jailer.md, https://raw.githubusercontent.com/firecracker-microvm/firecracker/main/src/firecracker/swagger/firecracker.yaml, https://github.com/firecracker-microvm/firecracker/issues/2609

(a) CPU model. Oversubscription is allowed and left to the operator.
- design.md: "Firecracker microVMs can oversubscribe host CPU and memory. The degree of oversubscription is controlled by customers" (continues: "who may factor in workload correlation and load in order to ensure smooth host system operation.")
- design.md: "any combination of vCPU (up to 64) and memory to match their application requirements."
- A vCPU is a host thread; the VMM does no accounting of its own. Per-VM CPU time comes from cgroups (below).

(b) What the user chooses. `vcpu_count` and `mem_size_mib` per VM. Swagger: "Number of vCPUs (either 1 or an even number)". No default read.

(c) Who sets limits. The operator, through cgroups. design.md: "each Firecracker microVM can have its own dedicated quota of the CPU time via the cpu subsystem". jailer.md: "--cgroup can be passed to the jailer to let it set the values when the microVM process is spawned." and "The user must manage any fine tuning of resource partitioning via cgroups". By default "the VMs are not asigned to any NUMA node or pinned to any CPU." prod-host-setup.md: "`cpu.shares` - limits the amount of CPU that each group it is expected to get."

vCPU count fixed at boot. Swagger: `PATCH /machine-config` is "Partially updates the Machine Configuration of the VM. Pre-boot only." Hotplug issue #2609 (opened Jun 3, 2021, still open): "We'd like to be able to add (and remove) vCPUs from running firecracker microvms." Latest maintainer comment, Jan 15, 2026: "we do not currently have a use case for vCPU hot-plugging, and have therefore de-prioritized its implementation." Labels "Priority: Low", "Status: Parked". Nov 13, 2024 note: prototype latency "prohibitively expensive for the post-restore scenario".

(d) Throttling visibility. Not established. Nothing in the docs read describes a guest-visible signal; guests would see steal time only through normal KVM accounting (not stated in these docs).

(e) Problems. prod-host-setup.md on SMT: "our recommendation is to disable SMT in production scenarios that require tenant separation." The swagger `smt` flag defaults to false and "Can be enabled only on x86." Secondary source (not primary): https://blog.acolyer.org/2020/03/02/firecracker/ summarising the NSDI paper: "Memory and CPU over-subscriptions ration have been tested up to 20x without problems" and "production ratios of up to 10x have been used." Not verified against the paper.

(f) Lesson. The VMM gives a fixed vCPU count per VM and leaves fair sharing to host cgroups, so the CPU policy is ours to build and "change vCPUs on a live VM" is not available.

---

## 2. Fly.io Machines

Sources: https://docs.fly.io/machines/cpu-performance, https://community.fly.io/t/predictable-processor-performance/22259, https://community.fly.io/t/cpu-quotas-update/23473, https://community.fly.io/t/shared-cpu-burst-balance-behaviour-with-iowait/28303, https://community.fly.io/t/postgres-primary-flapping-health-checks-89-cpu-steal-time-on-shared-cpu-2x/28500, https://fly.io/blog/new-vms-more-ram-extra-cpu-and-a-dollar-menu/, https://docs.fly.io/about/pricing/

(a) CPU model. Two kinds: docs: "We offer two kinds of virtual CPUs for Machines: `shared` and `performance`." and "The difference is how much time they are allowed to spend running your applications."
- Shared: CFS quota plus a burst balance. Docs table row: "`shared` | 80ms | 5ms (6.25%) | 5s | 500s" (column headers not captured by the fetch; the 5 s initial balance is corroborated by a Fly engineer below). Docs: "we allow a balance of unused CPU time to be accrued." "When bursting, the vCPU is allowed to run at up to 100%." "Quotas are shared between a Machine's vCPUs."
- Performance: Fly staff, Oct 22 update: "We've decided to give `performance` vCPUs a 100% CPU quota."
- Throttle: "its tasks will be 'throttled' (not scheduled to run again) for the remainder of the 80ms period."
- Mechanism: "We're rolling out scheduling code based on `cpu.cfs_quota_us`" and "We run a ~12hz process that dynamically adjusts quotas." (btoews)
- Older blog (date not read) on the pre-quota model: "We can pool a bunch of CPUs together, and share each with an average of 12 VMs." and "Over subscribing hardware is a terrible thing to do unless you set the right expectations".

(b) What the user chooses. Shared vs performance and a size. Default: not established. Smallest listed price row: "Started Machine, `shared-cpu-1x` with 256MB RAM".

(c) Who sets limits. Fly sets the quota numbers; users pick the preset. Docs: "We might change these specific numbers over time."

(d) Visibility. Docs: "We publish a separate `fly_instance_cpu_throttle` metric". Throttling appears on the "CPU Quota Balance and Throttling" panel of the Fly Instance dashboard in Managed Grafana. Docs on steal: "A related and somewhat misleading metric is CPU steal." (steal does not consume quota). Users found the signal late: "I had no idea my app had been throttled." (markoskt, Oct 2024 thread).

(e) Reported problems.
- Rollout: Fly staff (btoews, Jan 14, 2025, thread 23473): "As of today, these changes are fully enabled." and "`shared` vCPUs are allowed to use 1/16th of a CPU core". The "noisy neighbors" line is from the opening post of the earlier thread 22259 (btoews, Oct 2024, last edited 2024-11-18), not the Jan 2025 thread: "The problem we're trying to solve here isn't economic; it's a form of "noisy neighbors" that has been irritating customers for months." (corrected in 06-verification.md #2c)
- Surprise: pkpkpk, Jan 15, 2025: "Zero communication or indication that we'd be affected until it happened." singpolyma moved from 1x to 8x machines to get apps running again.
- Confusing graphs: "Why is my app being throttled while the load average is way below the 100%." (markoskt)
- Price comparison: "It seems like you're getting 20% less performance for half the price with shared 8x vs performance 1x" (or321e).
- Postgres on shared-cpu-2x (Aug 2026): "saw 89% CPU steal time (%st), load average 30+ on a 2-vCPU box"; Fly support: "It's throttling like crazy, this is cpu quota exhaustion and subsequent throttling, not noisy-neighbor steal." The reporter's own fix: steal "went from 44-92% down to 0-1%". Lesson inside the lesson: quota exhaustion shows up in the guest as steal, so the guest cannot tell it from a noisy neighbour.
- iowait bug (Jul 18, 2026): "a process entering `iowait` on a shared-cpu machine instance appears to effectively peg it at 100% "busy"" and so depleted the balance. Staff Jul 21, 2026: "We've just rolled out a change which should fix this behavior".
- Cold-start balance: wjordan, Jan 16, 2025: "We currently provide a small amount of initial balance, enough to run a machine at 100% for a brief 5-second burst after launch."

(f) Lesson. A burst-balance quota works for idle-mostly loads but throttling must be shown in the product itself, because a throttled guest reports it as steal and users misread it.

---

## 3. AWS (Lambda, EC2 T instances, Fargate)

Sources: https://docs.aws.amazon.com/lambda/latest/dg/configuration-memory.html [raw], https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/burstable-credits-baseline-concepts.html [raw], https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/burstable-performance-instances-unlimited-mode.html [raw], https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/burstable-performance-instances-standard-mode.html [raw], https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/burstable-performance-instances-monitoring-cpu-credits.html [raw], https://docs.aws.amazon.com/AmazonECS/latest/developerguide/task-cpu-memory-error.html [raw]

Lambda
- (a)/(b) User chooses memory only; CPU follows. "Lambda allocates CPU power in proportion to the amount of memory configured." Range "between 128 MB and 10,240 MB". "At 1,769 MB, a function has the equivalent of one vCPU (one vCPU-second of credits per second)." Default: "The default setting, 128 MB, is the lowest possible setting."
- (c) The user sets memory; AWS fixes the ratio.
- (d) Visibility: the docs point to CloudWatch duration and memory metrics; a CPU-throttle signal is not established.

EC2 T instances
- (a) Credits. "1 CPU credit = 1 vCPU * 100% utilization * 1 minute." Baseline per vCPU, e.g. t3.large 30%, t3.nano 5%. "In Standard mode ... If there are no accrued credits remaining, then the instance gradually comes down to baseline CPU utilization". Unlimited: "the instance spends surplus credits to burst" and is billed "at a flat additional rate per vCPU-hour" if the 24 h average exceeds baseline.
- (b) User chooses size and mode. Default: "T9g, T8i, T4g, T3a, and T3 instances launch as `unlimited` by default"; T2 defaults to Standard.
- (d) Visibility: CloudWatch `CPUCreditBalance`, `CPUSurplusCreditBalance`, `CPUSurplusCreditsCharged`, "updated every five minutes". A "gradual" fall to baseline means no cliff but also no alarm unless the user watches the balance.
- (e) Problems. Cost: Unlimited can charge extra; Spot warning: "If you launch Spot Instances as `unlimited` and plan to use them immediately and for a short duration, with no idle time for accruing CPU credits, you incur charges for surplus credits." Independent benchmark site excludes burstable types: "Its score is a burst on CPU credits: over an hour, a burstable type slows to its baseline" (https://runs-on.com/benchmarks/github-actions-cpu-performance/).
- Steal time on T instances: not established. The AWS knowledge-center page that covers it returned 403.

Fargate
- (a)/(b) User picks a fixed task size from a table: "256 (.25 vCPU) | 512 MiB, 1 GB, 2 GB" up to "32768 (32 vCPU)". Invalid combinations error: "No Fargate configuration exists for given values."
- (c) Mechanism differs by launch type: "For tasks hosted on Fargate: Amazon ECS uses CPU shares to control CPU allocation. The CPU quota and period values are not used for CPU limiting in Fargate tasks." On EC2 launch type: "Amazon ECS uses the CPU period and the CPU quota to control the task size CPU hard limits."

(f) Lesson. AWS offers three models side by side (memory-proportional, credit-metered, fixed tiers); the credit model needs a visible balance metric and a cost mode, and a default of "unlimited" was chosen so that surprises are billed rather than throttled.

---

## 4. GitHub Codespaces and GitHub Actions

Sources: https://docs.github.com/en/codespaces/customizing-your-codespace/changing-the-machine-type-for-your-codespace, https://docs.github.com/en/codespaces/managing-codespaces-for-your-organization/restricting-access-to-machine-types, https://docs.github.com/en/codespaces/setting-up-your-project-for-codespaces/configuring-dev-containers/setting-a-minimum-specification-for-codespace-machines, https://docs.github.com/en/billing/concepts/product-billing/github-codespaces, https://docs.github.com/en/codespaces/prebuilding-your-codespaces/about-github-codespaces-prebuilds, https://docs.github.com/en/codespaces/managing-codespaces-for-your-organization/managing-the-cost-of-github-codespaces-in-your-organization, https://docs.github.com/en/actions/reference/runners/github-hosted-runners, https://docs.github.com/en/actions/reference/limits, https://docs.github.com/en/actions/concepts/runners/larger-runners

Codespaces
- (a) Dedicated VM per codespace, sized by core count. Overcommit model: not established.
- (b) User chooses 2 to 32 cores. "By default the machine type with the lowest valid resources is used when you create a codespace." "You can choose an alternative machine type either when you create a codespace." and can switch later; a storage change makes the codespace briefly unavailable.
- (c) Both sides limit. Org admins: "Your choice of available machine types may be limited by a number of factors." Org policy behaviour: "there are no valid machine types available that meet the requirements of the repository's GitHub Codespaces configuration" when a policy and a repo requirement conflict. Repo authors: "can set a minimum specification for machines that can be used for codespaces for that repository" via `devcontainer.json` `hostRequirements` (`cpus`, `memory`, `storage`): "you will only be able to select machine types that match or exceed the resources you've specified."
- Prices: the compute table lists 2 cores $0.18/h, 4 $0.36, 8 $0.72, 16 $1.44, 32 $2.88 (price scales linearly with cores). Billing: "The compute time for a codespace is the length of time for which that codespace is active."
- Cost controls: "You can set a spending limit for GitHub Codespaces for your organization." and "You can set a maximum idle timeout constraint to limit the maximum timeout that people can set".
- Prebuilds: the machine-type list shows a label per type: "Prebuild ready"; the page does not say prebuilds restrict machine types.
- (d) Visibility of CPU contention: not established.
- (e) Problems: not established from fetched pages.

Actions hosted runners (standard)
- Public repos, Linux x64 (`ubuntu-latest`): 4 vCPU, 16 GB RAM, 14 GB storage (free and unlimited on public repos).
- Private repos, Linux x64 (`ubuntu-latest`): 2 vCPU, 8 GB RAM, 14 GB storage; "These runners draw from your GitHub account's included compute usage, and are then charged at the per-minute rates." (corrected in 06-verification.md #4c)
- `ubuntu-slim`: 1 vCPU, 5 GB RAM for both.
- Larger runners: "Larger runners are available for organizations and enterprises on GitHub Team and GitHub Enterprise Cloud plans." and "Larger runners are only billed at the per-minute rate". Core counts are on a separate page, not read.
- Concurrency (actions/reference/limits), total concurrent jobs, standard runners: Free 20, Pro 40, Team 60, Enterprise 500. Larger runners: Team 1,000, Enterprise 1,000.
- (b)/(c) The user picks a runner label per job; GitHub fixes the size; owners pay beyond the included quota.

(f) Lesson. GitHub gives every user a menu of core counts but defaults to the smallest, lets repo authors set a floor and org admins set a ceiling, and ties price linearly to cores so choice carries a visible cost.

---

## 5. Gitpod / Ona, Coder, DevPod, Daytona, CodeSandbox, Replit

Gitpod Classic (now hosted on ona.com)
Source: https://ona.com/docs/classic/user/configure/workspaces/workspace-classes
- (a)/(b) "Standard: up to 4 cores, up to 8GB RAM, 30GB storage, 10 credits per hour." "Large: up to 8 cores, up to 16GB RAM, 50GB storage, 20 credits per hour." Default: "The default workspace class is Standard (up to 4 cores, up to 8GB RAM, 30GB storage)." "up to" wording means shared host, overcommit details not read.
- (c) Org owners define which classes are visible; repo members then set classes for their repositories, and members can pick at start.
- (e) Cost doubles with the class (10 vs 20 credits per hour).

Ona (Gitpod Flex) runner environment classes
Source: https://ona.com/docs/ona/runners/aws/environment-classes
- "Environment classes define computing resources (instance type, disk size) for development environments." Users: "Select environment classes when creating environments manually or via project configuration." Who creates them: the page names no role; they are added in organization settings. Default class: not established. The classes map to whole cloud instance types (the page's examples were read via a search listing, not quoted here).

Coder
Sources: https://raw.githubusercontent.com/coder/coder/main/examples/templates/kubernetes/main.tf, https://coder.com/docs/admin/templates/extending-templates/parameters, https://coder.com/docs/admin/users/quotas.md
- (b) Template authors decide whether the user picks. Parameters docs: "Use parameters for the properties that developers choose, such as instance size". Example Kubernetes template: `cpu` parameter `default = "2"` with options 2, 4, 6, 8 cores; `memory` default "2" GB, options 2, 4, 6, 8.
- (a)/(c) In that template the container gets requests `"cpu" = "250m"`, `"memory" = "512Mi"` and limits `"cpu" = "${data.coder_parameter.cpu.value}"`, `"memory" = "${data.coder_parameter.memory.value}Gi"`. The pod is Burstable with a small request and the user-chosen value as the ceiling, so the chosen cores are a cap, not a reservation (per Kubernetes QoS, section 7).
- Quotas: "Credits is the fundamental unit representing cost in the quota system." "Templates describe their cost through the `daily_cost` attribute in resource_metadata." "Coder enforces Quota on workspace start and stop operations." "Each group has a configurable Quota Allowance." Quotas are cost-based, not CPU-based, and enforced at start/stop.
- (d) CPU contention visibility: not established.

DevPod
Source: https://devpod.sh/docs/what-is-devpod
- "Client-only: No need to install a server backend, DevPod runs solely on your computer." Where CPU is set: not established beyond "providers" choosing local, remote or cloud machines.

Daytona
Sources: https://www.daytona.io/docs/en/sandboxes/, https://www.daytona.io/docs/en/limits/
- (b) "Sandboxes have 1 vCPU, 1GB RAM, and 3GiB disk by default." Range 1-4 vCPU, 1-8 GiB RAM, 1-10 GiB disk per sandbox: "Organizations get a maximum sandbox resource limit of 4 vCPUs, 8GB RAM, and 10GB disk."
- (c) Org-level totals by tier: Tier 1 10 vCPU / 10 GiB / 30 GiB; Tier 2 100 vCPU / 200 GiB; Tier 3 250 vCPU / 500 GiB; Tier 4 500 vCPU / 1,000 GiB; Custom via support. Auto-stop default: not stated on pages read. Overcommit: not established.

CodeSandbox
- Not established. The blog, docs and pricing pages all returned 403, so VM tiers and the Firecracker snapshot/hibernation posts could not be read.

Replit
Source: https://docs.replit.com/billing/aug-cloud-billing-updates.md, https://docs.replit.com/features/publishing/machine-configuration
- Workspace vCPU by plan and "boosts": not established (Boosts and Core pages returned 404).
- Reserved VM deployments list dedicated sizes: "Dedicated 8 vCPU / 32 GiB RAM (new) | Per hour | Not available | $0.3611" and "Dedicated 16 vCPU / 64 GiB RAM (new) | Per hour | Not available | $0.7222". Autoscale: "When your app is idle, it scales to zero and costs nothing to run." Autoscale billing: "Autoscale Deployments are billed based on Compute Units, which take into account both CPU and RAM usage over time." (https://docs.replit.com/billing/about-usage-based-billing)

(f) Lesson. Dev-environment products default to a small tier (Codespaces smallest valid, Gitpod 4 cores "up to", Daytona 1 vCPU), put a hard maximum at org level, and make bigger choices cost more; Coder's template pattern of a small request with a chosen limit is the closest thing to a shared pool.

---

## 6. Agent sandboxes

E2B
Sources: https://docs.e2b.dev/sandbox/compute, https://docs.e2b.dev/billing
- (b) "Start with default resources (2 vCPU, 512 MiB RAM) and increase only if necessary". Set via template build: `cpuCount` and `memoryMB`; i.e. CPU is fixed per template, not per sandbox call.
- (c) Plan caps: Hobby up to 8 vCPUs, 8 GiB, 1-hour max continuous runtime, 10 concurrent; Pro 8+ vCPUs, 24-hour runtime, 100 to 1,100 concurrent. Billing: "You pay per second for compute resources while your sandbox is running."
- Overcommit statement: "The page says nothing about whether CPU is shared or overcommitted." Not established.

Modal
Sources: https://modal.com/docs/guide/resources, https://modal.com/docs/guide/sandbox, https://modal.com/blog/sandbox-bursting
- (a) Reservation plus burst. "Each Modal Function or Sandbox container has a default request of 0.125 CPU cores and 128 MiB of memory." "Containers can exceed this minimum if the worker has available CPU or memory." Default limit: "Modal containers have a default CPU limit that is set at 16 physical cores above the CPU request." Fractional: "This allows you to specify a floating-point number of CPU cores". `cpu=(request, limit)` sets both. Memory is hard: "Modal containers can have a hard memory limit which will 'Out of Memory' (OOM) kill".
- Sandbox doc: "Sandboxes can opportunistically burst above their requested resources when needed." Billing is the higher of requested or actual usage.
- Blog (Kevin Yang, Nov 12, 2026): "Across Modal, a typical Sandbox spends more than half its life using less than 6% of its peak CPU." "Your Sandbox is guaranteed its request, which is small by default." "You can also set a limit to cap how far your Sandbox can burst" "you pay each second for what you use, with the small request as a floor." Contention: "the bursting Sandboxes slow down until CPU frees up." Co-tenancy bet: "Sandboxes sharing a machine mostly run unrelated work for different customers, so they rarely spike at the same moment." Default changed: "Every Sandbox bursts by default". Memory: "a Sandbox within its request is never evicted."
- (d) Throttling visibility: not established.

Vercel Sandbox
Source: https://vercel.com/docs/vercel-sandbox/pricing [raw]
- (b) "You can provision 1 or an even number of vCPUs between 2 and 32 depending on your plan. The default is 2 vCPUs." "Each vCPU includes 2 GB of memory."
- (c) Plan caps: Hobby 4 vCPU/8 GB, Pro 8/16 GB, Enterprise 32/64 GB. Also a rate limiter on allocation: "The rate at which you can allocate vCPUs to new sandboxes increases with sustained usage instead of being a fixed cap."
- Billing: "The amount of time your code actively uses the CPU ... Time spent waiting for I/O (such as network requests, database queries, or AI model calls) does not count toward Active CPU." Memory is billed on provisioned time "including idle time". Its examples "assume 10% CPU utilization, reflecting time spent waiting for LLM calls."
- Sandbox has a 5-minute default timeout; max session 45 minutes (Hobby) / 24 hours (Pro).

Cloudflare Containers
Source: https://developers.cloudflare.com/containers/platform-details/limits/
- "The memory, vCPU, and disk space for Containers are set through instance types." lite 1/16 vCPU 256 MiB; basic 1/4 vCPU 1 GiB; standard-1 1/2 vCPU 4 GiB; standard-2 1 vCPU 6 GiB; standard-3 2 vCPU 8 GiB; standard-4 4 vCPU 12 GiB. Custom types allowed (minimum 1/16 vCPU, 256 MiB, 2 GB disk). Per account: concurrent vCPU cap 15,000.

Docker Sandboxes (cloud)
Source: https://docs.docker.com/ai/sandboxes-api/limits/
- "The kit launch helpers default to `small` when you omit `resources`." (2 CPUs, 4 GiB); sizes from `micro` (1 CPU, 2 GiB) to `xl` (16 CPUs, 32 GiB); default quotas 10 concurrent sandboxes.

Runloop
Source: https://docs.runloop.ai/docs/devboxes/configuration/sizes
- Sizes: "X_SMALL | 0.5 | 1 GB | 4 GB", "SMALL | 1 | 2 GB | 4 GB", "MEDIUM | 2 | 4 GB | 8 GB", "LARGE | 2 | 8 GB | 16 GB", "X_LARGE | 4 | 16 GB | 16 GB", "XX_LARGE | 8 | 32 GB | 16 GB". Default size: not stated.

Morph
Source: https://cloud.morph.so/docs/documentation/instances/creating-snapshot
- Snapshot creation takes "the resource specifications like `vcpus`, `memory`, and `disk_size`"; examples use 2 vCPUs / 4096 MB, "sample values, not documented defaults". Defaults and overcommit: not established.

Daytona sandboxes: see section 5.

Cursor cloud agents
Source: https://cursor.com/docs/cloud-agent/setup
- "Each cloud agent runs on a default VM profile with limited memory and CPU." No numbers. "Self-serve custom resource configuration is coming soon." Enterprise: contact support.

OpenAI Codex cloud
Source: https://learn.chatgpt.com/docs/environments/cloud-environment
- No CPU/RAM published on the page. It says Codex "caches container state for up to 12 hours."

Claude Code on the web (cloud sessions)
Source: https://code.claude.com/docs/en/cloud-environments (Resource limits section)
- "Cloud sessions in Anthropic-hosted environments run with approximate resource ceilings that may change over time:" 4 vCPUs, 16 GB RAM, 30 GB disk. "The VM may stop tasks that need significantly more memory, such as large build jobs or memory-intensive tests." Escape hatch: run on your own hardware or a self-hosted environment. No user choice of size.

Devin
Source: https://docs.devin.ai/release-notes/2024
- Dec 24, 2024: "If you need to increase Devin's machine size (disk space, RAM, CPU), we've added additional options in Settings". Default size: not established. Billing doc says VM time is part of ACU use (from a search snippet; not read in full, so not relied on).

(f) Lesson. Agent sandboxes converge on small defaults (1-2 vCPU), vendor-set maximums, and an ever-clearer split between reservation (small) and burst (opportunistic); two of the three hosted coding agents publish one fixed size and no choice.

---

## 7. Kubernetes

Sources: https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/, https://kubernetes.io/docs/concepts/workloads/pods/pod-qos/, https://kubernetes.io/docs/tasks/configure-pod-container/resize-container-resources/, https://kubernetes.io/docs/tasks/administer-cluster/cpu-management-policies/, https://raw.githubusercontent.com/kubernetes/enhancements/master/keps/sig-node/2254-cgroup-v2/README.md

(a) Request vs limit (official wording).
- Request is a weight: "The CPU request typically defines a weighting. If several different containers (cgroups) want to run on a contended system, workloads with larger CPU requests are allocated more CPU time than workloads with small requests."
- Limit is a ceiling: "`cpu` limits are enforced by CPU throttling. When a container approaches its `cpu` limit, the kernel will restrict access to the CPU corresponding to the container's limit." and "container runtimes don't terminate Pods or containers for excessive CPU usage."
- Idle capacity: "it's possible (and allowed) for a container to use more resource than its `request` for that resource specifies."
- Units: "1 CPU unit is equivalent to 1 physical CPU core, or 1 virtual core"; "`500m` CPU represents the roughly same amount of computing power whether that container runs on a single-core, dual-core, or 48-core machine."
- cgroup mapping (KEP-2254): "shares | cpu.weight | y = (1 + ((x - 2) * 9999) / 262142)" and quota/period map to `cpu.max`.

QoS classes (pod-qos). Guaranteed: "have the strictest resource limits and are least likely to face eviction." Burstable: "have some lower-bound resource guarantees based on the request, but do not require a specific limit." and with no limit "it defaults to a limit equivalent to the capacity of the Node". BestEffort: "can use node resources that aren't specifically assigned to Pods in other QoS classes." CPU is not an eviction trigger for CPU pressure; the eviction order text applies to resource pressure generally.

CPU manager static policy. `none` is the default. "Only containers that are both part of a `Guaranteed` pod and have integer CPU `requests` are assigned exclusive CPUs." The shared pool runs `BestEffort` and `Burstable` pods. Guaranteed pods with fractional CPU also stay in the shared pool.

In-place resize. "Stable since Kubernetes v1.35" (first available v1.27). CPU can change without restart: `resizePolicy` CPU `restartPolicy: NotRequired` is the default, memory example uses `RestartContainer`. Limits: QoS class cannot change on resize; "Pods managed by static CPU or Memory manager policies cannot be resized in-place."; "Resource requests and limits cannot be entirely removed once set".

"Set requests, not CPU limits" advice (not official docs):
- Natan Yellin, Robusta: "In most cases, Kubernetes CPU limits do more harm than help." Also "Tim Hockin (one of the original Kubernetes maintainers at Google) has recommended the same for years." (https://home.robusta.dev/blog/stop-using-cpu-limits; the Hockin attribution is second-hand, not verified from Hockin.)
- Counterpoint by Milan Plzik (Grafana Labs), Nov 16, 2023, https://kubernetes.io/blog/2023/11/16/the-case-for-kubernetes-resource-limits/: opens with "There's been quite a lot of posts suggesting that not using Kubernetes resource limits might be a fairly useful thing." The conclusion section was truncated and not read.
- Paper, https://arxiv.org/html/2510.10747v1 ("CPU-Limits kill Performance: Time to rethink Resource Control", Shetty et al.): "Takeaway 1: If a pod's CPU utilization hits c.lim, latency drastically degrades & can cause cascading failures." and "Even _without_ attempting to reduce its actual CPU utilization, the end-to-end tail latency degraded by 5×." Also estimates 25-45% extra requested CPU to avoid limit throttling (the fetch tool's paraphrase).
- Agent-session sizing, Google Developers blog: "If your Pods request less CPU than their limit, Kubernetes places them by their requests." and "Overcommit has the same cost on both sides: agents share CPU and slow down when their neighbors are busy." (https://developers.googleblog.com/agents-are-sessions-not-requests-size-gke-node-pools-for-ai-agent-sessions/)

(d) Visibility. Official pages read name no user-facing throttle indicator; the cfs throttle counters exist in cgroups but that is not stated in a fetched page. Not established.

(f) Lesson. Request = share under contention and limit = throttling ceiling is the documented split; the practice most cited for mixed tenants is a request as the guarantee and no hard CPU limit, accepting that neighbours slow each other.

---

## 8. Nomad

Sources: https://developer.hashicorp.com/nomad/docs/job-specification/resources, https://developer.hashicorp.com/nomad/docs/concepts/cpu, https://developer.hashicorp.com/nomad/docs/job-declare/task-driver/docker, https://developer.hashicorp.com/nomad/docs/configuration/client

(a) `cpu` is MHz shares, soft by default. Docs: "Specifies the CPU required to run this task in MHz." Concepts: "On Linux under cgroups v1, Nomad maps this MHz value directly into a cpu.share." and "On Linux under cgroups v2, Nomad converts the MHz value to a cpu.weight proportionally". "The standard behavior is that Nomad ensures a task has access to at least as much of its allocated CPU bandwidth." "In which case if a node has idle CPU capacity, a task may use additional CPU resources."
- `cores`: "Specifies the number of CPU cores to reserve specifically for the task." Example text: "Unlike the `cpu` field, the task does not share CPU time with any other tasks managed by Nomad on the client." and "If `cores` and `cpu` are both defined in the same resource block, validation of the job fails."
- Hard limit: Docker driver `cpu_hard_limit`: "Use hard CPU limiting instead of soft limiting." Soft behaviour: "containers are able to burst above their CPU limit when there is idle capacity." CFS period default "100000 (0.1 second)".
- Client capacity: `cpu_total_compute`: "This value should be set to `# Cores * Core MHz`." e.g. "a quad-core running at 2 GHz would have a total compute of 8000".
- Memory oversubscription: `memory_max` "specifies the maximum memory the task may use, if the client has excess memory capacity, in MB." Risk text: "If the contention persists, Nomad may kill oversubscribed tasks and reschedule them to other clients." and "Monitor hosts for memory utilization and set alerts on Out-Of-Memory errors."

(b)/(c) Job author sets `cpu` or `cores`; operators enable hard limit in driver config. (d) Visibility: not established.

(f) Lesson. Nomad makes the two models explicit as two fields (shared MHz weight vs exclusive cores) and defaults to the soft one; MHz is a unit that depends on the host, which is why capacity is computed as cores times MHz.

---

## 9. "Run heavy checks elsewhere": concurrency, remote caches, test caching

Sources: https://docs.github.com/en/actions/reference/limits, https://pkg.go.dev/cmd/go, https://pkg.go.dev/cmd/go/internal/cacheprog, https://github.com/richardartoul/gobuildcache, https://bazel.build/remote/rbe, https://turborepo.dev/docs/crafting-your-repository/caching, https://depot.dev/blog/comparing-github-actions-and-depot-runners-for-2x-faster-builds, https://runs-on.com/benchmarks/github-actions-cpu-performance/

- Actions concurrency per plan: see section 4 (Free 20 / Pro 40 / Team 60 / Enterprise 500 standard; 1,000 larger on Team and Enterprise).
- Go test caching (cmd/go): "go test caches successful package test results"; only "a restricted set of 'cacheable' test flags"; "only match future runs in which the files and environment variables are unchanged."; "The idiomatic way to disable test caching explicitly is to use -count=1." (The surrounding text on files/env tracking was only partly read; first 100k of 179k characters.)
- GOCACHEPROG: "GOCACHEPROG can be set to the name of a command" "that implements the go command build cache externally." "The go command will start the GOCACHEPROG as a subprocess and communicate with it via JSON messages over stdin/stdout."
- gobuildcache (third party): "Its primary purpose is to accelerate CI (both compilation and tests) for large Go repositories." Latency caution: "the latency of regular S3 is 10-20x higher than S3OZ, which undermines the approach taken by gobuildcache." No published speedup number on the page.
- Bazel remote execution benefits: "Faster build and test execution through scaling of nodes available for parallel actions" and "Reuse of build outputs across a development team".
- Turborepo: "you can make your entire organization even faster by sharing this cache with your teammates and CI."
- Faster CPUs as a vendor lever (self-reported): Depot, "changing one line in our workflow can speed up our builds by 2x and simultaneously cut our costs in half"; build 105.641 s on `ubuntu-22.04` vs 61.658 s on `depot-ubuntu-22.04` (uncached), sysbench CPU speed 4119.42 vs 8917.15. Independent RunsOn benchmark: "At 4 vCPU on x64, GitHub's runner ranks last of 11 in the single-thread table, at 2,365 versus Namespace's 4,406." (fetch tool's summary, not a verbatim quote of the page).
- Takeaway for what a shared cache gives vs more cores: no source read compares a shared build/test cache against added local cores on the same project. Not established. Namespace and Blacksmith speedups: not read (Blacksmith claims came only from a search snippet).
- Test-impact tooling for Go (only-changed-packages): not established beyond the cmd/go cache semantics above.

(f) Lesson. Caching skips work (`go test` per-package result cache, remote caches keyed on inputs) while faster or more cores only shortens work; vendors that sell speed report mostly per-core speed (2x single-thread) rather than core count.

---

## 10. Agent wall time: inference vs tool execution

All of these are research or vendor measurements on specific scaffolds; none is a measurement of a self-hosted multi-agent host. Treat the spread as the finding.

- Agentic AI Workload Characteristics (Yuan, Nayak, Kundu, Talati), https://arxiv.org/html/2605.26297v1: "SWE-bench Pro and Terminal Bench also incur non-trivial tool costs, reaching 17.7% and 17.6%, respectively." Across all benchmarks "LLM inference accounts for 71-98% of runtime and tools for 2-29%" (fetch tool's paraphrase).
- AgentCgroup (Zheng et al.), https://arxiv.org/html/2602.09345, 144 SWE-rebench tasks, Claude Haiku 4.5 and GLM-4.7-Flash: "OS-level execution (tool calls and container/agent initialization) accounts for 55-60% of end-to-end task latency." "memory, not CPU, is the concurrency bottleneck"; "memory spikes are tool-call-driven" with a peak-to-average ratio of 15.4x (tool figure includes container initialisation, which explains part of the gap with the 17.7% study).
- Modal (vendor, production sandboxes), https://modal.com/blog/sandbox-bursting: "Across Modal, a typical Sandbox spends more than half its life using less than 6% of its peak CPU."
- Google Developers blog, https://developers.googleblog.com/agents-are-sessions-not-requests-size-gke-node-pools-for-ai-agent-sessions/: agent "waits for the user about 80% of the time" (citing a July 2026 study of agent traces; not read); "With 2 prompts an hour over an 8 hour workday, which is our assumption, the agent works 22% of the day and waits for nearly 78% of it." (corrected in 06-verification.md #8d); a turn "takes about 6.5 minutes of agent work on average."
- Fly.io explainer, https://fly.io/learn/claude-code-sandbox-cost/: "a coding agent spends most of its session waiting on model calls" (qualitative); "After a few minutes without activity, a session's VM pauses with its files saved."
- Vercel pricing examples assume 10% CPU utilisation "reflecting time spent waiting for LLM calls" (an assumption, not a measurement).
- Autosuspend: Devin sleeps after inactivity (not verified from a read page); Claude Code cloud: "Cloud sessions stop after a period of inactivity and the session's VM is reclaimed." (https://code.claude.com/docs/en/claude-code-on-the-web [raw]); Modal sandbox `idle_timeout` counts a Sandbox active "while a command is running, while stdin is being written to, or while a TCP connection is open over a Tunnel." (https://modal.com/docs/guide/sandbox).
- Anecdotal only: the 10% and "most of its session" figures. Measured but benchmark-specific: 17.7%, 55-60%, 2-29%.

(f) Lesson. CPU demand from agents is bursty and mostly idle (Modal: under 6% of peak for over half of life), but tool phases (builds, tests) are the part users wait on, so a design should allow bursts and bound them rather than reserve peak per session.

---

## Comparison table

| System | Default CPU | User chooses? | Sharing model | Visible signal | Known failure |
| --- | --- | --- | --- | --- | --- |
| Firecracker | none (set per VM; vCPU 1 or even, up to 64) | operator picks per VM | operator-defined cgroups; oversubscription allowed | none documented | vCPU count fixed at boot (hotplug issue open since 2021) |
| Fly.io shared | not established (smallest `shared-cpu-1x` 256MB) | yes, preset | quota 5 ms per 80 ms (6.25%) plus burst balance | `fly_instance_cpu_throttle`, Grafana quota panel | Jan 2025 enforcement surprised users; throttle shows as steal |
| Fly.io performance | 100% quota per vCPU | yes, preset | dedicated quota, no burst balance | same metric | price versus shared |
| AWS Lambda | 128 MB memory (~0.07 vCPU by 1,769 MB = 1 vCPU) | memory only | CPU proportional to memory | duration/memory metrics | n/a read |
| EC2 T instances | Unlimited mode on T3/T4g/T3a/T8i/T9g | size and mode | credit baseline (5-40%/vCPU) | CloudWatch credit balance, 5-min updates | surplus-credit charges; steal-time claim not established |
| AWS Fargate | task size from fixed table | yes | CPU shares | not established | invalid size combos |
| Codespaces | smallest valid machine | yes, within org policy | dedicated VM per codespace | not established | policy vs repo `hostRequirements` conflict |
| Actions hosted | 4 vCPU public / 2 vCPU private Linux | label per job | VM per job; plan concurrency caps | not established | slowest single-thread of 11 providers (RunsOn) |
| Gitpod Classic | Standard: up to 4 cores, 8 GB | yes, within org classes | "up to" shared | not established | not established |
| Coder (k8s template) | template default 2 cores | template author decides | request 250m, limit = chosen cores | not established | cost quotas only |
| Daytona | 1 vCPU, 1 GB | yes, up to org max 4 vCPU | not established | not established | not established |
| E2B | 2 vCPU, 512 MiB | per template | not established | not established | not established |
| Modal sandbox | request 0.125 cores, limit +16 cores | yes (`cpu`/tuple) | reservation plus opportunistic burst | not established | bursters "slow down until CPU frees up" |
| Vercel Sandbox | 2 vCPU | yes, plan-capped | Active CPU billing | usage dashboard | allocation-rate quotas |
| Cloudflare Containers | `lite` to `standard-4` by instance type | yes | fractional vCPU types | not established | not established |
| Claude Code cloud | ~4 vCPU, 16 GB ceiling | no | not established | none | VM may stop memory-heavy tasks |
| Cursor cloud agent | "default VM profile", no numbers | no (enterprise via support) | not established | none | not established |
| Kubernetes | none (BestEffort) | pod author | requests = weight; limits = CFS throttle | not read | limit throttling latency (5x tail in one study) |
| Nomad | `cpu` MHz soft share | job author | soft share, bursts on idle; `cores` exclusive | not read | memory oversubscription kills under contention |

---

## Not established

- NSDI'20 Firecracker paper text on oversubscription (PDF unreadable); Firecracker default vCPU and guest-visible throttling signal.
- Fly.io default Machine size at `fly launch`; column headers of the shared-CPU quota table.
- AWS: steal time on T instances from an AWS page; Lambda or Fargate throttling visibility; Fargate behaviour under oversubscription.
- Codespaces: CPU overcommit model, contention signal, reported problems, RAM per machine type.
- Gitpod Flex/Ona: default environment class and who creates classes; Gitpod/Ona sharing model.
- CodeSandbox VM tiers and snapshot/hibernation posts (403).
- Replit vCPU by plan and Boosts (404).
- DevPod, Daytona, E2B, Runloop, Morph, Cloudflare: sharing/overcommit statements and throttling visibility; Daytona auto-stop default; Runloop and Morph defaults.
- Cursor, Codex cloud, Devin: published CPU/RAM (only Claude Code cloud publishes one: 4 vCPU/16 GB/30 GB, "approximate").
- Kubernetes: official docs statement of the throttle counters users can read; Milan Plzik's conclusion.
- Nomad: throttling signal for users.
- Namespace, Blacksmith, Buildkite speedups; Nx remote cache; Go only-changed-package tooling; any direct comparison of shared build cache versus extra local cores.
- Any measurement of agent inference-versus-tool time on a self-hosted multi-session host; the 80% idle and 17.7% figures come from studies this session read only through the fetch tool's summary.
