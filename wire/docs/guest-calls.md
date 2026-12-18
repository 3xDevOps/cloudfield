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
| `Write` | Sends input, and closes it |
| `Signal` | Sends a Linux signal |
| `Status` | Says whether the process has exited, and how |

Every method answers `NOT_FOUND` for a VM that does not exist, has ended,
is of another generation or belongs to another team or controller, and all
but `Start` answer it for a `process_id` the VM does not know. A request with a field the worker does not know is
`INVALID_ARGUMENT`.

## Start

| Field | Meaning |
| --- | --- |
| `argv` | The program and its arguments. Not run through a shell |
| `env` | `KEY=value`, the whole environment |
| `dir` | An absolute path in the VM. Empty is `/` |
| `user` | `uid:gid` in digits. Empty is root |

`argv`, `env` and `dir` together take at most 131072 bytes.

A VM knows every `process_id` it was given until it ends. A repeat of one
starts nothing and answers with `repeat` set, so a caller that got no
answer sends the same `Start` again. A VM takes 128 of them: a `Start` with
one more is refused with `RESOURCE_EXHAUSTED`. When the program could not
be started, `start_exit_code` is 127 (not found) or 126 (could not run),
`start_error` says why, and nothing of it ran.

## Read

Output is addressed by stream, `STREAM_STDOUT` or `STREAM_STDERR`, and by
offset: the number of bytes of that stream since the process started.

| Field | Meaning |
| --- | --- |
| `offset` | Where to read from. Every byte before it is acknowledged and may be dropped |
| `max_bytes` | At most 65536. 0 is 65536 |
| `wait_millis` | How long to wait for a first byte, at most 20000 |

The reply's `offset` is where its `data` starts, and `eof` says the stream
ended and every byte of it was read. A wait that ends with no byte answers
with no data and `eof` unset. An offset before bytes already dropped is
`OUT_OF_RANGE`.

Output is never dropped before it is acknowledged. A process whose
unacknowledged output fills the VM's window waits until a read acknowledges
some. To read a stream once and in full, a caller sends each read with the
offset after the last byte it kept.

## Write, Signal, Status

`Write` sends at most 65536 bytes of input, and with `close` set closes the
input after them. `written` is how many bytes were taken; a write that took
fewer than it was sent leaves the input open.

`Signal` sends the signal with the given Linux number to the process.

`Status` waits up to `wait_millis`, at most 20000, for the process to exit.
`exit_code` is the program's own, or 128 plus the signal number for a
process a signal killed.
