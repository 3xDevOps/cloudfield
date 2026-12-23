# The controller-only server

`server.Config.ControllerOnly` starts a server that runs every session on
certified workers and nothing on its own machine. It is off by default, and
no server option sets it yet. A server without it is unchanged.

[The certified worker link](certified-worker-link.md) describes what
crosses to a worker, including how the server
[recovers commands](certified-worker-link.md#commands-and-recovery).

## What it needs

`server.New` refuses to start, and names each missing setting, unless all of
these hold:

- `Workers` is set, and `SessionRuntime` is `vm`.
- `DurableCommits`, `CarryGitWork` and `ScopedSessions` are on.
- `VMSleepAfter` is above zero. So is `VMUnloadAfter`, or the operator's
  `vm_unload_seconds`, which overrides it.
- `SharedHelpers` is off, and `Runtime` is unset.

The data directory must hold no VM of this server. A controller could
neither reach nor end one.

The machine still needs `git`. It needs root and systemd too: the file
service of each session's home, and omp's sign-in broker, run in systemd
units on the controller.

Set `Workers.CPUs` to the verified CPU count for the worker class. With
`RunCPULimit` at zero, a session gets that many CPUs, up to eight. The
server rejects operator settings above the worker count for `vcpus` or
`boot_vcpus`, and settings that leave the unload
time at zero. If saved settings break either rule at startup, the server
tries a newer operator file. It audits and saves the replacement or refuses
to start.

## What it leaves out

- **Docker.** `runtime.NoDocker` opens no connection. It lists nothing and
  refuses the rest with `runtime.ErrControllerOnly`.
- **VMs.** `vm.NewController` returns the same `vm.Runtime` as a server with
  session VMs, so sessions on workers take the same path. It checks for no
  KVM, guest kernel or reflink support, and sets up no network.
- **Image disks.** `vmimage.OpenConfigs` reads an image's configuration from
  its registry and keeps it under `workers/images`. It downloads no layer.
- **Host CPU.** The controller's cores and `host_cpu_reserve` do not limit
  worker starts. A new session still needs a CPU limit of at least
  `cpu_floor` when set. The awake session cap still applies.
- **Host memory.** Starts still require room on the data filesystem. The
  memory guard, which saves and freezes VMs, does not run.

A session that no worker takes is refused. Nothing falls back to the
controller.

## What does not work on it

Each of these runs in a sandbox beside the server, so it fails with
`runtime.ErrControllerOnly`: environment terminals and saved environment
images, sign-ins that open a sandbox, offline MCP connections and local
dictation. The Assistant's own sandbox is refused too. Agents are not
updated before a launch, so the image must bring them. Egress control is
refused, as it is for every session on a worker.
