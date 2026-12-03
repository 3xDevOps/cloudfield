# Root test of origin/feat/home-unit at 7cc957855 on host1

PASS: `TestKVMHomeUnitServesItsShare` passed three times out of three. Each unit had connect, io_uring_setup, io_uring_enter and io_uring_register denied. The journal had no line about an unknown system call name. Nothing was left behind.

Where and how: on the machine host1, 2026-12-03 12:30-12:31 UTC, after #1495's second proof had cleaned up, with the lock /tmp/mm/host1.lock held. The script was /tmp/mm/verify/1495b-scripts/roottest.sh, run as root in the transient unit `v1495b-root`. Its raw output, with addresses scrubbed, is in raw/v1495b-root/:
- log.txt
- show-<run>-*.txt
- journal-<run>.txt
- journal-all.txt, the whole system journal of the run

## Machine

| | |
| --- | --- |
| `systemctl --version` first line | `systemd 255 (255.4-1ubuntu8.19)` |
| `dpkg -l \| grep libseccomp` | `ii  libseccomp2:amd64  2.5.5-1ubuntu3.1  amd64  high level interface to Linux seccomp filter` |
| kernel | 7.0.0-1020-azure |
| Go | go1.26.11 linux/amd64 |

## Steps

1. The scratch checkout was `git clone --filter=blob:none --no-checkout https://github.com/3xDevOps/cloudfield /var/tmp/hu-1495b/src`, then `git fetch <url> feat/home-unit` and `git checkout --detach 7cc957855`. HEAD and FETCH_HEAD were both 7cc95785575fe370814f9a66772513378c391b61. The Go caches were scratch too, under /var/tmp/hu-1495b. The spike's cache in /var/lib/aether/build was not used. Cloning the machine's own clone failed: it is owned by `cf`, so git as root refused it as "dubious ownership". I did not change any git config.
2. `go build -o /tmp/aether-server ./cmd/aether-server` exited 0 and wrote an 80223330-byte binary.
3. `AETHER_VM_TEST_SERVER=/tmp/aether-server go test -count=1 -tags kvm -run '^TestKVMHomeUnitServesItsShare$' -v ./internal/hosthome/` ran as root three times:

| Run | Result | Test time | Unit seen by the poller |
| --- | --- | --- | --- |
| 1 (12:31:30) | `--- PASS` / `ok`, exit 0 | 0.41 s | `aether-home-run-hosthometest.service` at 12:31:37.509, activating |
| 2 (12:31:37) | `--- PASS` / `ok`, exit 0 | 0.37 s | same name at 12:31:38.715, activating |
| 3 (12:31:38) | `--- PASS` / `ok`, exit 0 | 0.51 s | same name at 12:31:40.014, activating |

Run 1 started at 12:31:30, but its unit started at 12:31:37: that run first compiled the test.

## Unit properties

A poller ran every 20 ms beside each run and captured `systemctl show` of every `aether-home-*` unit while it existed. All three captures were the same apart from the temporary paths:

```
SystemCallFilter=~connect io_uring_enter io_uring_register io_uring_setup
SystemCallArchitectures=native
SystemCallErrorNumber=2147483646
RestrictAddressFamilies=AF_UNIX
MemoryMax=268435456
ExecStart={ path=/tmp/aether-server ; argv[]=/tmp/aether-server vm-home /tmp/TestKVMHomeUnitServesItsShare.../001/hosts/homes/run-hosthometest/home-....json ; ... }
```

`~` marks a deny list, so all four calls the builder expected to be denied are denied. The unit does not set `SystemCallErrorNumber`: hosthome.go's property list has no such entry. 2147483646 is the value systemd printed; I do not know what systemd means by it.

## Journal

For each run, the unit's journal had exactly five lines: Starting, Started, Stopping, "Deactivated successfully", Stopped. The whole system journal from the start of the script had 308 lines. None contained `system call`, `syscall` or `seccomp` (case-insensitive), and no line warned about an unknown system call name. Finding: none.

## After

- `systemctl list-units 'aether-home-*' --all` printed `0 loaded units listed.`
- /var/tmp/hu-1495b (checkout and Go caches) and /tmp/aether-server were removed: `ls` printed "No such file or directory" for both.
- The output was copied here, then removed from the machine.
- linkmon stayed active, with 0 `drop` lines in its log.
