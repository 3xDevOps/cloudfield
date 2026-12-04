# Benchmark of pull request #1817

What measured the tables in the description of
https://github.com/3xDevOps/cloudfield/pull/1817. Nothing here is part of
the change.

- `sched_bench_test.go`: `TestKVMBenchLaunchUnderLoad`. It ran as
  `internal/scheduler/kvm_zbench_test.go`.
- `vm_bench_test.go`: `TestKVMBenchWakeUnderLoad`. It ran as
  `internal/runtime/vm/kvm_zbench_test.go`.
- `kvmrun.sh`: the steps of `make test-kvm` for one tree and one test.
  `env.sh`, which it reads and which is not here, sets `PATH`, Go's cache
  directories and `V=/srv/aether-data/vmspeed`.
- `bench.sh`: one arm under the host's KVM lock, with the test process at
  `CPUWeight=10000` in `system.slice`.
  `bench.sh launch-w1000-b5-r1 w1000 launch 5 6` wrote
  `logs/launch-w1000-b5-r1.log`: 5 busy VMs, 6 measured launches.
- `pool.py`: the medians, minimums and maximums of the tables, from the
  `RUN` lines of `logs/`. `steps.py`: the median of each step on the
  `scheduler: agent start` lines.
- `logs/`: `<launch|wake>-<tree>-b<busy VMs>-r<round>.log`.

The trees, each a checkout with the two test files copied in:

| Tree | What |
| --- | --- |
| `base` | `main`, without the change |
| `w1000` | the pull request with `CPUWeight=1000`, as its commit 2c046bc79 has it |
| `src` | the pull request with `CPUWeight=10000`, as its commit 6078860c2 has it |

`boot_cpu_wait_ms`, `agent_cpu_wait_ms`, `restore_cpu_wait_ms` and
`work_cpu_wait_ms` are differences of `total=` on the `some` line of the
VM unit's `cpu.pressure`, read by the tests (`benchWaited` in
`sched_bench_test.go`, `waited` in `vm_bench_test.go`).
