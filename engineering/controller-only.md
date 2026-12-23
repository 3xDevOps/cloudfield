# The controller-only server

`server.Config.ControllerOnly` starts a server that runs every session on
certified workers and nothing on its own machine. It is off by default, and
no server option sets it yet. A server without it is unchanged.

[The certified worker link](certified-worker-link.md) describes what
crosses to a worker. This page records what the server itself leaves out.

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

`RunCPULimit` left at zero gives a session as many CPUs as the controller
has, up to eight. Set it to what a worker should give.

## What it leaves out

- **Docker.** `runtime.NoDocker` opens no connection. It lists nothing and
  refuses the rest with `runtime.ErrControllerOnly`.
- **VMs.** `vm.NewController` returns the same `vm.Runtime` as a server with
  session VMs, so sessions on workers take the same path. It checks for no
  KVM, guest kernel or reflink support, and sets up no network.
- **Image disks.** `vmimage.OpenConfigs` reads an image's configuration from
  its registry and keeps it under `workers/images`. It downloads no layer.
- **Host memory.** A start is admitted on the data filesystem alone. The
  memory guard, which saves and freezes VMs, does not run.

A session that no worker takes is refused. Nothing falls back to the
controller.

## Commands in a worker's VM

The agent's keeper, terminals and one-off commands start in a worker's VM
through its helper, as they do in a VM of the server. They are recovered
the same way. Two rules hold only there:

- A worker lists a secret by its name alone. The server that made the VM
  has the value in memory. After a restart or a move it has not, so a new
  command is refused and names the variable. Commands that already run are
  still recovered and stopped.
- A worker out of reach does not show that its command ended. The server
  then fails the open instead of starting a second agent. Only a VM that
  its worker reports ended or gone counts as an ended command. A connection
  that is cut leaves the agent running and recorded. The server opens the
  conversation again, with that agent, once the worker answers.

After a restart the server takes up a running session only once its worker
shows the VM, at one generation, and says whether its agent still runs. A
try that fails changes nothing and is repeated, 1 second later at first and
at most 30 seconds apart, until the server stops. No try removes a VM.

These sessions are not taken up: one whose launch, move or end was under
way, and one whose VM ended while no server ran.

A session that slept is taken up paused. If its worker shows it running,
the server pauses it again first, and never wakes it for this.

A stream or command belongs to one VM. Once the session's VM is made again
on another worker, the old one is refused.

## What does not work on it

Each of these runs in a sandbox beside the server, so it fails with
`runtime.ErrControllerOnly`: environment terminals and saved environment
images, sign-ins that open a sandbox, offline MCP connections and local
dictation. The Assistant's own sandbox is refused too. Agents are not
updated before a launch, so the image must bring them. Egress control is
refused, as it is for every session on a worker.
