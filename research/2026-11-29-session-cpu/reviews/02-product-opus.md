claude-opus-5-5

# Review 02: product, of `docs/plans/2026-11-29-session-cpu.md` at `f74603b88`

Reviewed from the product side: should a user ever have to think about CPU. Only file reads and `git show`/`grep` were run.

## Findings

1. **blocks: Phase 0.1 changes a command that was never measured.** `make test` runs with `-race` by default (`Makefile:81` `TEST_RACE ?= -race`, `Makefile:229`; `docs/testing.md:37`). Every `-p` run was `go test ./...` without `-race` and with `-timeout 60m` (`measurements/raw/test-norace-p4-1.json` and the other run files; `scripts/queue5.sh`). Under `-race` a run is 45% busy, not 19% (`summary.md` `test-race-1`), and one package alone reaches 1.6 GiB RSS (`scheduler-race-2`, 1668 MiB). Four such packages at once on one vCPU is unmeasured in both time and memory. Decision 2 calls it "measured, free, and reversible". To settle it, time `make test` at `-p 1` and `-p 4` and record memory, or limit the change to `TEST_RACE=` runs.

2. **blocks: the headline numbers cite files that do not hold them.** `M/windows.md` is cited for the memory drops (710/738/746/900 MiB), the five VM stops and «A», and it is not in the tree (`git ls-files`). `summary.md`, `validity.md` and `packages.txt` contain no `test-norace-3`, `-p4-*` or `-p8-1` rows. So the 1144/576/668/433 s runs have no pause check: the plan says pauses invalidated earlier runs, and that check was never run on these. "The same five packages failed … (`M/packages.txt`)" cites a file that does not cover these runs. To settle it, commit `windows.md` and regenerate the three summaries.

3. **should fix: product scope. Phase 0 is not a product change.** Recommendation 2 and Decision 2 ("in sessions") read as if every session gets faster tests. The change is to Cloudfield's own `Makefile`. A user's Rust, Node or Python project gains nothing, so for a Cloudfield user "each phase is useful alone" is false for phase 0: 0.2 and 0.3 are operator measurements. The first change a user would notice is 1.1. Say that the goal is scoped to shipping this repository. The plan also does not weigh a product-level lever: the session environment, for example a default `GOFLAGS`, the same kind of nproc fix applied for all Go users.

4. **should fix: Decision 1 contradicts itself and adds a setting because the system will not decide.** It says "no member chooses" but keeps the launch dialog's CPU field. Phase 1.2's ceiling defaults to the server's own default, so the field can then only lower CPU. The ceiling is a second operator knob. A simpler product refuses or clamps any launch above the saved session limits, with no new field, or removes the field. The ceiling also covers memory, so launches above 8 GiB that pass today would start failing, and spares copy a launch's limits (`launch.go:356`, `406`, per E7 §2). The plan does not name this change or its migration.

5. **should fix: the "held back" wording is not actionable, is only partly truthful, and misses its main reader.**
   - "This session is at its limit of 2 CPUs" tells a member to do something they cannot do: the field stays capped at the default under finding 4. Both sentences should name who can act and where (Settings → Server → Session limits).
   - The unit's `cpu.pressure` also covers Cloud Hypervisor's threads, the file server and the monitor, which the plan itself puts in the unit (Today table, `engine.go:661-663`). "This session waited" can therefore mean that its file server waited.
   - With more than one vCPU, "some" means any one thread waited.
   - The plan does not show that `throttled_usec` and pressure share a unit and can both be given as "% of the last minute". I did not check this against kernel source.
   - The reader who most needs the signal is the agent. E9 counts 24 PRs blaming timeouts on one CPU or load, and the guest cannot see host waits. The plan shows the signal only in the dashboard. Give it to the agent too, through the in-session status tool or a file in the guest.

6. **should fix: "a frozen or saved VM … is already shown" is half true.** A frozen VM appears only as a machine-wide count in Settings → Machine capacity (`web/src/routes/settings/machines.tsx:269`, `internal/protocol/capacity.go:65`). Nothing on the session shows it (`grep -i 'brake\|frozen' web/src`). The plan itself says an hour-long stalled test "is what a frozen or saved VM looks like from inside", and its own VM stopped five times. Phase 1.4 should show freezes and saves on the session, to the person and the agent.

7. **should fix: the plan skips CPU use by the agent's own subagents.** E9 (#1130) records ten subagents in one one-vCPU session at `cpu.pressure some avg10=99.96`, and "a workflow started 2 of 8 agents and held the rest". That is a lead's normal mode of work and it is CPU-bound on the agent side. Per-member weights and `-p` do nothing for it. The plan's "an agent waiting on the model uses little CPU", with «A» measured with at most two sub-agents, understates it. To settle it, add an eight-subagent fan-out at 1, 2 and 4 vCPUs to phase 0.3.

8. **should fix: per-member weights hit the owner's own fleet, and he is not asked.** The plan notes that sub-sessions run on the owner's account (§5 table). One share per member puts the owner's lead and its eight sub-sessions in the same share as a member with one session. The owner ships most of the work, and this is the one CPU decision he can judge. It is missing from the Decisions. The plan also does not establish how many members are active; on a one-member server phase 1.3 changes nothing. The 1.3 measure ("the one gets half the machine") cannot pass while each session is 1 vCPU with a 1-CPU quota.

9. **should fix: phase 1.1's idle change moves the cost onto working sessions.**
   - `Tasks` are "the live background tasks" (`internal/acphost/session.go:135-137`). They include dev servers and watchers that never end, so those VMs would never sleep.
   - Memory is the binding limit (§4). When no idle VM is left, the guard saves *working* VMs (`vm_memory.go:107`, `327-338`).
   - Counting disk wait as busy also keeps a guest awake while it pages to its swap file (`engine.go:341-348`).
   - The proposed measure, "saves that a wake ends within a minute", needs the person to come back within a minute. It misses the harm, which happens while they are away.
   - Decision 4 says the idle check "loses work". It pauses the work and moves the clock forward on restore (README item 6). Say that.
   - To settle it, count saves with live tasks and saves of working VMs (op `working`, `capacity_count.go:155-162`) before and after.

10. **should fix: phase 2 cannot be judged as written.**
    - "An agreed figure" for `some avg60` is left blank, and Decision 5 asks the owner "what ends it?", which he cannot judge.
    - The freeze counter counts brake episodes, not VMs or seconds (`vm_freeze.go:84-87`).
    - Three days with no baseline and no adjustment for how many sessions ran cannot show a rise.
    - The plan does not say where the counters are read (Settings → Machine capacity, 24 h and 14 days).
    - Phase 2 assumes the 1 comes from saved limits, one of four paths (E7 §4).
    - No step asks *why* someone set 1. If it was set after memory incidents, the trial reverses that decision without knowing the reason.

11. **should fix: phase 0.2 gives no commands.** It says "Five minutes of the operator's time" with no command to run, against CLAUDE.md's "Give the exact command". The operator also has to find `<key>` for a busy session, and the plan does not say how.

12. **should fix: numbers that read wrong to a fast reader.**
    - "Halved (1144 s to 576 s and 668 s)": the one-at-a-time runs were 1065, 869 and 1144 s. Against 869 s, `-p 4` cut 23 to 34%. State that the comparison uses the run from the same hour, or say "a third to a half".
    - "Memory did not move", next to 710 → 900 MiB (+27%). §4 and option (e) ("no memory cost") disagree with each other.
    - Option (e) says "`-p 8` changed which tests fail". Section 1 says the opposite, and the raw logs agree with section 1: the same 5 packages and the same 9 top-level tests failed in `test-norace-3`, `-p4-1`, `-p4-2` and `-p8-1`.
    - "81% waiting, not computing" includes 5.6% steal (64.6 s of 1144 s), which is CPU the host withheld.

13. **minor: plain words.**
    - Not introduced: "the liaison", "expand on 5", "work-conserving", sched_ext, cpusets, ACPI, overcommit, `some avg60` and `full avg10`.
    - "Operator" is used where the docs say admin and the code requires a super admin (`docs/environments.md:299`, `internal/sshd/run_limits.go:27`).
    - Recommendation 1's "One CPU is this server's setting or its host, not the product" is garbled.
    - "The smallest of the three waits" never names the three, and CPU time sits *inside* the 211 minutes, not beside them.
    - "A complete local check run is under an hour" leaves out the end-to-end suite and lint.

14. **minor: recommendation 5 leaves out its strongest support.** Most failed queue runs are jobs a session cannot run at any CPU count: integration 16, KVM 10, Windows 9 + 7 (E8:287-292). Say so. As written, a reader may think more session CPU would fix the queue.

## Checked and correct

- The raw JSON for the four new test runs matches the table: busy 19/29/27/40%, disk wait 40/56/56/39%. `sleep.go` at `f03716870` counts iowait as idle (742-743) and ignores VM tasks (596).
- The Session limits setting and the launch dialog's limits field exist (`registry.ts:77`, `docs/environments.md:299-306`). A "save working" counter exists (`capacity_count.go:155-162`).
- The plan answers the owner's question and does not drift: builds and tests are not the slowest part, and the queue is.
