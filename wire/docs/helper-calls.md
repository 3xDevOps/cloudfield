# The helper in a VM

The reference worker runs a helper as the first process of each VM it
makes, and runs every program in the VM through it. Package `helper/v1`
holds the helper's calls that run a program and read its output, which is
what a worker needs to answer [the process calls](guest-calls.md) of its
controller. The helper has more calls; they are not part of this module.

A worker that runs a VM's processes another way needs none of this page:
its controller sees only [worker/v1](guest-calls.md).

## Reaching the helper

The helper answers on vsock port 1024 (`Port`) of its VM, as gRPC over
HTTP/2 with no further security: only the VM's host reaches the port.

The calls were in use before this module and keep the method names they
had, under the service `cloudfield.guest.v1.Guest`: `MethodSpawn`,
`MethodRead`, `MethodWrite`, `MethodSignal` and `MethodStatus`.
`NewClient` calls them on a connection.

## The calls

| Method | What it does |
| --- | --- |
| `Spawn` | Starts a program under an id the caller chose |
| `Read` | Returns output of one stream from an offset |
| `Write` | Sends input, and closes it |
| `Signal` | Sends a Linux signal |
| `Status` | Says whether the process has exited, and with what code |

- An id names one process for the life of the VM. `Spawn` under an id the
  helper has used is `ALREADY_EXISTS`, so a caller that lost the answer of
  a `Spawn` repeats it and takes that code as its own success.
- A `Spawn` whose program could not be executed fails with a status that
  carries a `SpawnFailure`: `exit_code` 127 for a program that was not
  found, 126 otherwise. `StartFailure` reads it from the error.
- Every other call answers `NOT_FOUND` for an id the helper does not know.
- `Read.offset` counts a stream's bytes from the start of the process, and
  acknowledges every byte before it: the helper no longer holds those. The
  reply's `offset` is where its `data` starts, which is past the offset
  asked for when the bytes between are gone. `eof` is set once the stream
  ended and all of it was read.
- A process started with `lossless` waits when its output is not read,
  instead of losing its oldest bytes. Its output stays in the VM, so a
  worker that lost its connection reads on from the offset it had.
- `Status` with `wait` answers once the process has exited. The exit code
  of a process a signal ended is 128 plus the signal's number.

Fields 6, 9 and 10 of `Process`, a terminal's size, the helper of a session
the process runs in and a cgroup of its own for that process, are reserved
here and not defined.

## Bytes to check against

`helper/v1/helper_test.go` holds each message with the bytes the helper
reads and writes for it.
