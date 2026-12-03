# Several-machines spike prototype

Throwaway code for the spike in
`docs/plans/2026-11-27-multi-machine.md` ("The spike, before any phase 1
code"). This branch is never merged and never becomes a pull request.

- `cmd/spike-host`: runs on the host. Owns a real VM engine, dials the
  primary over SSH, serves numbered calls from a journal and joins stream
  channels to a VM's vsock device.
- `cmd/spike-primary`: runs on the primary. `proxy` is the link's fault
  point, `bench-local` and `bench-remote` measure a launch and a terminal.
- `internal/runtime/vm/spike.go`: the engine, exported for the two above.

Results and how to run it are in
`research/2026-11-27-multi-machine/spike/` once the lead publishes them.
