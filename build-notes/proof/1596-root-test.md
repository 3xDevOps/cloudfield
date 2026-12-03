PASS

# Root test of #1596 (origin/feat/home-estale-renamed at 903079d9f) on host1

`TestKVMReaderOpensAFileReplacedInTheSameMount` passed 10 of 10 runs idle and 10 of 10 runs with 8 CPU burners. Every run showed 0 ESTALE. `TestKVMRepeatedCallsRunAtMostOnce` passed 3 of 3. On `origin/main` (27ccd4be6) with the branch's test file added, the first test failed 5 of 5 with ENOENT ("no such file or directory", 1 to 6 per run), as the builder said.

Not shown:
- An ESTALE that reached the reader. All 20 branch runs counted 0, so the test's "below 1%" allowance was never used.
- That the new `Open` branch ran at all. The test counts only what the reader sees, and the kernel's retry hides an ESTALE the service returns. What does show the fix at work: 0 ENOENT in 20 branch runs against 15 ENOENT in 5 main runs.

## Where and how

The run was on host1, 2026-12-03 16:52:28-16:54:56 UTC, as root in the transient unit `v-h23-1596`, with the lock /tmp/mm/host1.lock held.
- Trees: `git archive 903079d9f90169c09097eb8e24eab87718abe6cc | ssh ... tar -x` into /var/tmp/h23/1596/src, and `git archive 27ccd4be60120a1ad58bd3de75f70e238f25d3b3` (origin/main) into /var/tmp/h23/main/src.
- The main tree also got the branch's `internal/guest/home/rename_kvm_linux_test.go` (`git show 903079d9f:<path>`). Main has no such test, and the fix in fs_linux.go was not copied.
- Go caches were scratch, in /var/tmp/h23.
- Script: /tmp/mm/verify/h23-scripts/r1596.sh. Raw output: raw/log.txt.

## Machine

| | |
| --- | --- |
| `systemctl --version` | `systemd 255 (255.4-1ubuntu8.19)` |
| libseccomp | `libseccomp2:amd64 2.5.5-1ubuntu3.1` |
| kernel | 7.0.0-1020-azure, 8 CPUs |
| Go | go1.26.11 linux/amd64 |
| /dev/fuse | `crw-rw-rw- 1 root root 10, 229` |

## Branch, idle: 10 of 10 passed

Command: `go test -count=1 -tags kvm -run '^TestKVMReaderOpensAFileReplacedInTheSameMount$' -v ./internal/guest/home/`. Each run took 5.01 s. The test's own line, `rename_kvm_linux_test.go:95: <reads> reads of <versions> versions, <n> ESTALE`:

| Run | Reads | Versions | ESTALE |
| --- | --- | --- | --- |
| 1 | 1609 | 784 | 0 |
| 2 | 1614 | 768 | 0 |
| 3 | 1603 | 791 | 0 |
| 4 | 1611 | 795 | 0 |
| 5 | 1603 | 793 | 0 |
| 6 | 1610 | 785 | 0 |
| 7 | 1604 | 778 | 0 |
| 8 | 1608 | 767 | 0 |
| 9 | 1606 | 795 | 0 |
| 10 | 1605 | 796 | 0 |

## Branch, 8 CPU burners: 10 of 10 passed

Eight `yes > /dev/null &` were started with their pids kept: 519117-519124. The load average was 2.74 at the start of the runs and 6.87 at the end. The burners were stopped with `kill <pids>`; afterwards `ps -p` found 0 still running. Each run took 5.01-5.04 s.

| Run | Reads | Versions | ESTALE |
| --- | --- | --- | --- |
| 1 | 1550 | 497 | 0 |
| 2 | 1570 | 472 | 0 |
| 3 | 1533 | 456 | 0 |
| 4 | 1539 | 483 | 0 |
| 5 | 1526 | 467 | 0 |
| 6 | 1535 | 479 | 0 |
| 7 | 1555 | 476 | 0 |
| 8 | 1540 | 470 | 0 |
| 9 | 1554 | 479 | 0 |
| 10 | 1525 | 479 | 0 |

## Branch, `TestKVMRepeatedCallsRunAtMostOnce`: 3 of 3 passed

Each run was `--- PASS (0.01s)`, exit 0. Each printed its expected lines:
- three `WARN ... DataLoss desc = Open|Write|Rename ... attempt 2: its result is lost, so it is not run again`
- the matching `replay_kvm_linux_test.go:172:` lines for exclusive create, append and rename across a restart, each ending in an I/O error
- `replay_kvm_linux_test.go:201: append lost before the service read it: <nil>:`

## origin/main with the test added: 5 of 5 failed

| Run | Line 90 of the test |
| --- | --- |
| 1 | `map[no such file or directory:3] and 0 ESTALE of 1604 reads were not a whole version` |
| 2 | `map[no such file or directory:4] and 0 ESTALE of 1604 reads were not a whole version` |
| 3 | `map[no such file or directory:6] and 0 ESTALE of 1600 reads were not a whole version` |
| 4 | `map[no such file or directory:1] and 0 ESTALE of 1615 reads were not a whole version` |
| 5 | `map[no such file or directory:1] and 0 ESTALE of 1599 reads were not a whole version` |

Each run printed `--- FAIL ... (5.01s)` and exited 1. This matches the builder's claim that main fails with ENOENT.

## After

- Only `fusectl` at /sys/fs/fuse/connections was left mounted, which is the system's own mount. No test FUSE mount remained.
- /var/tmp/h23 (trees and Go caches), /root/h23-1596 and the scripts were removed; `ls` printed "No such file or directory".
- linkmon was active before and after, with 0 `drop` lines.
