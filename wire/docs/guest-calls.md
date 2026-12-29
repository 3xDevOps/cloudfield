# Processes in a VM

Service `cloudfield.wire.worker.v1.Processes` runs programs in a VM that
`VMs.Create` made ([worker-link.md](worker-link.md#vms)). The caller names
the VM by `vm_id` and by `generation`, which the create's answer gave, and
gives each process an id of its own: 1 to 32 of `0-9 a-z`.

A process and its output live in the VM, not in the worker's link. A caller
that loses the link reads on, after it returns, from the offset it had.

| Method | What it does |
| --- | --- |
| `Start` | Runs a program under a `process_id` |
| `Read` | Returns output from an offset |
| `Write` | Sends input and optionally closes it |
| `Signal` | Sends a Linux signal |
| `Status` | Says whether the process has exited, and how |

Every method returns `FAILED_PRECONDITION` if the link's controller epoch
is missing or below the highest the worker has seen.
Every method answers `NOT_FOUND` for a VM that does not exist, has ended,
is of another generation or belongs to another team or controller.
For an unknown process, calls other than `Start` return `NOT_FOUND`.
The reference worker checks the VM and process ID syntax but sends no
process call for an empty `Write` without `close`. Unknown request fields
give `INVALID_ARGUMENT`.

## Start

| Field | Meaning |
| --- | --- |
| `argv` | The program and its arguments. Not run through a shell |
| `env` | The entire environment as `KEY=value` entries. The reference helper fills missing `HOME` and `PATH` |
| `dir` | An absolute path in the VM. Empty is `/` |
| `user` | `uid:gid` in digits. Empty is root. The reference worker sets `NoNewPrivileges`, so a non-root process cannot gain privileges through `sudo` |

`argv`, `env` and `dir` together take at most 131072 bytes, counting one
extra byte per argument and environment entry.

A bare VM remembers each accepted `process_id` until it ends. A repeat
starts nothing and sets `repeat`. Retry a lost answer with the same ID.
Even an execution failure consumes the ID. Check `Status` after a repeat.
The reference helper accepts 128 IDs per VM. At the limit, a new ID
gets `RESOURCE_EXHAUSTED` and a repeat still answers.
On execution failure, `start_exit_code` is 127 (not found) or 126 (could
not run). `start_error` says why. The program did not run.

## Read

Output is addressed by stream, `STREAM_STDOUT` or `STREAM_STDERR`, and by
offset: the number of bytes of that stream since the process started.

| Field | Meaning |
| --- | --- |
| `offset` | Where to read from. Every byte before it is acknowledged and may be dropped |
| `max_bytes` | At most 65536. 0 is 65536 |
| `wait_millis` | First-byte wait, at most 20000 ms. The reference worker enforces a 100 ms minimum even for zero |

The reply's `offset` is where its `data` starts, and `eof` says the stream
ended and every byte of it was read. A wait that ends with no byte answers
with no data and `eof` unset. An offset before the retained bytes or
past the stream's end gives `OUT_OF_RANGE`.

The helper keeps unacknowledged output. In the reference helper, each
stream has a 256 KiB window. A full window blocks further output to that
stream until a read acknowledges bytes. To read the stream in full,
start each read at the offset after the last byte you kept.

## Write, Signal, Status

`Write` sends at most 65536 bytes of input, and with `close` set closes the
input after them. `written` is how many bytes were taken; a write that took
fewer than it was sent leaves the input open.

`Signal` accepts Linux signal numbers 1 through 64. Other numbers return
`INVALID_ARGUMENT`.

`Status` polls first. For a running process and positive `wait_millis`,
it waits for exit for at most 20000 ms. The reference worker rounds
positive waits below 100 ms up to 100 ms.
`exit_code` is the program's own, or 128 plus the signal number for a
process a signal killed.
