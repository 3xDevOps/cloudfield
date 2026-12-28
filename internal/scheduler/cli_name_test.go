package scheduler

import (
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// The server names the new command only in a container or session VM whose
// mounts include its path: one an older server created gets the old name,
// and so does one it cannot inspect.
func TestContainerCLIFollowsTheContainersMounts(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime()
	created := func(paths ...string) runtime.ID {
		var mounts []runtime.Mount
		for _, p := range paths {
			mounts = append(mounts, runtime.Mount{HostPath: "/staged/cloudfield-server", ContainerPath: p, ReadOnly: true})
		}
		id, err := rt.Create(t.Context(), runtime.Spec{Name: string(rune('a' + len(paths))), Image: "img", Command: []string{"agent"}, Mounts: mounts})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	both, old := created(coordtransport.CLIPath, coordtransport.CloudfieldCLIPath), created(coordtransport.CLIPath)
	for name, s := range map[string]*Scheduler{"container": {cfg: Config{Runtime: rt}}, "VM": {cfg: Config{Runtime: vmFakeRuntime{rt}}}} {
		for cid, want := range map[runtime.ID]string{both: coordhooks.NewCLI, old: coordhooks.OldCLI, "": coordhooks.OldCLI, "gone": coordhooks.OldCLI} {
			if got := s.containerCLI(t.Context(), cid); got != want {
				t.Errorf("%s: containerCLI(%q) = %s, want %s", name, cid, got, want)
			}
		}
		if s.createdCLI() != coordhooks.NewCLI {
			t.Errorf("a %s this server creates is not told the new name", name)
		}
	}
}

// A keeper runs as cloudfield-internal only where Docker reports a
// read-only bind there from the source of the old path's bind, whether the
// server runs sessions as containers or VMs. A container an older server
// created, one where something else is at the path, one never inspected
// and every VM, whatever its record lists, run cloudfield-internal.
func TestKeeperCLIIsThePathTheContainerHas(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime()
	const staged = "/staged/cloudfield-server"
	cli := func(p string) runtime.Mount {
		return runtime.Mount{HostPath: staged, ContainerPath: p, ReadOnly: true, Kind: runtime.MountServerBinary}
	}
	info := func(name string, mounts ...runtime.Mount) runtime.ContainerInfo {
		id, err := rt.Create(t.Context(), runtime.Spec{Name: name, Image: "img", Command: []string{"agent"}, Mounts: mounts})
		if err != nil {
			t.Fatal(err)
		}
		got, err := rt.Inspect(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	both := info("both", cli(coordtransport.CLIPath), cli(coordtransport.CloudfieldCLIPath))
	old := info("old", cli(coordtransport.CLIPath))
	workspace := info("workspace", cli(coordtransport.CLIPath), runtime.Mount{HostPath: "/srv/tools/cloudfield-internal", ContainerPath: coordtransport.CloudfieldCLIPath, ReadOnly: true})
	volume := info("volume", cli(coordtransport.CLIPath), runtime.Mount{HostPath: "/var/lib/docker/volumes/v/_data", ContainerPath: coordtransport.CloudfieldCLIPath})
	elsewhere := info("elsewhere", cli(coordtransport.CLIPath), runtime.Mount{HostPath: "/srv/tools", ContainerPath: "/opt/tools", ReadOnly: true})
	// A VM's info, from its stored record or its host's, lists mount
	// targets and no binds.
	vmInfo := func(i runtime.ContainerInfo) runtime.ContainerInfo {
		i.ReadOnlyBinds = nil
		return i
	}
	for mode, s := range map[string]*Scheduler{"container": {cfg: Config{Runtime: rt}}, "VM": {cfg: Config{Runtime: vmFakeRuntime{rt}}}} {
		for name, tc := range map[string]struct {
			info runtime.ContainerInfo
			want string
		}{
			"container with both binds": {both, coordtransport.CloudfieldCLIPath}, "container without the new bind": {old, coordtransport.CLIPath},
			"container with a workspace mount there": {workspace, coordtransport.CLIPath}, "container with an image volume there": {volume, coordtransport.CLIPath},
			"container with a file elsewhere": {elsewhere, coordtransport.CLIPath}, "not inspected": {runtime.ContainerInfo{}, coordtransport.CLIPath},
			"new VM": {vmInfo(both), coordtransport.CLIPath}, "VM with an old record": {vmInfo(old), coordtransport.CLIPath},
			"VM on a host": {runtime.ContainerInfo{MountTargets: both.MountTargets}, coordtransport.CLIPath},
		} {
			if got := s.keeperCLI(tc.info); got != tc.want {
				t.Errorf("%s server, %s: keeperCLI = %s, want %s", mode, name, got, tc.want)
			}
		}
	}
}

// vmDockerContainers is a server that runs sessions as VMs and still holds
// Docker containers, which its fake inspects as Docker does.
type vmDockerContainers struct{ *acpRuntime }

func (vmDockerContainers) SessionVMs() {}

// A Docker container a session had before its server switched to session
// VMs keeps it: its keeper runs as cloudfield-internal only where Docker
// reports the server's own bind there, as in one a server since v0.8.7
// made, and as cloudfield-internal where an image declares a volume there or
// an older server made it.
func TestKeeperInADockerContainerOfAVMServerFollowsItsBinds(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		older, volume bool
		want          string
	}{
		"with the server's bind":                      {want: coordtransport.CloudfieldCLIPath},
		"from an older server":                        {older: true, want: coordtransport.CLIPath},
		"from an older server, an image volume there": {older: true, volume: true, want: coordtransport.CLIPath},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, rt := newACPEnv(t, hostMemoryAvailable(16<<30), withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")),
				func(cfg *Config) { cfg.Runtime = vmDockerContainers{cfg.Runtime.(*acpRuntime)} })
			withCoordination(t, e)
			run := e.launchACP(t, "say pong")
			waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
			c := e.rt.byName(string(run.ID))
			c.mu.Lock()
			if tc.older {
				c.spec.Mounts = slices.DeleteFunc(slices.Clone(c.spec.Mounts), func(m runtime.Mount) bool { return m.ContainerPath == coordtransport.CloudfieldCLIPath })
			}
			if tc.volume {
				c.spec.Mounts = append(c.spec.Mounts, runtime.Mount{HostPath: "/var/lib/docker/volumes/v/_data", ContainerPath: coordtransport.CloudfieldCLIPath})
			}
			c.mu.Unlock()
			killAgent(t, rt.all()[0])
			waitFor(t, "the agent restarted", func() bool {
				rt.mu.Lock()
				defer rt.mu.Unlock()
				return len(rt.specs) == 2 && len(rt.bridges) == 2
			})
			rt.mu.Lock()
			keeper, bridge := rt.specs[1].Argv[0], rt.bridges[1].Argv[0]
			rt.mu.Unlock()
			if keeper != tc.want || bridge != tc.want {
				t.Errorf("keeper ran as %s and its bridge as %s, want %s", keeper, bridge, tc.want)
			}
		})
	}
}

// An Enhanced session's keeper and its bridge run as cloudfield-internal in
// the container this server made; an agent restarted in a container that
// has only cloudfield-internal, as one an older server made, gets them run as
// that.
func TestEnhancedRunStartsItsKeeperAsTheCommandItsContainerHas(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, hostMemoryAvailable(16<<30), withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")))
	withCoordination(t, e)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	started := func(n int) bool {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		return len(rt.specs) == n && len(rt.bridges) == n
	}
	ranAs := func(i int, want string) {
		t.Helper()
		rt.mu.Lock()
		keeper, bridge := rt.specs[i].Argv[0], rt.bridges[i].Argv[0]
		rt.mu.Unlock()
		if keeper != want || bridge != want {
			t.Errorf("keeper %d ran as %s and its bridge as %s, want %s", i, keeper, bridge, want)
		}
	}
	waitFor(t, "the keeper and its bridge", func() bool { return started(1) })
	ranAs(0, coordtransport.CloudfieldCLIPath)
	c := e.rt.byName(string(run.ID))
	c.mu.Lock()
	c.spec.Mounts = slices.DeleteFunc(slices.Clone(c.spec.Mounts), func(m runtime.Mount) bool { return m.ContainerPath == coordtransport.CloudfieldCLIPath })
	c.mu.Unlock()
	killAgent(t, rt.all()[0])
	waitFor(t, "the agent restarted", func() bool { return started(2) })
	ranAs(1, coordtransport.CLIPath)
}

// A development terminal's keeper runs as the command its container has,
// as an agent's keeper does.
func TestDevelopmentTerminalKeeperRunsAsTheCommandItsContainerHas(t *testing.T) {
	e := newTerminalTestEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")))
	rt := e.sched.cfg.Runtime.(*terminalTestRuntime)
	rt.keepers = true
	withCoordination(t, e)
	run, c := e.launchFake(t, "kept")
	ranAs := func(name, want string) {
		t.Helper()
		startTestTerminal(t, e, run.ID, name)
		rt.mu.Lock()
		defer rt.mu.Unlock()
		terms := slices.DeleteFunc(slices.Clone(rt.keeperArgv), func(argv []string) bool { return argv[2] != "term" })
		if got := terms[len(terms)-1][0]; got != want {
			t.Errorf("terminal %s's keeper ran as %s, want %s", name, got, want)
		}
	}
	ranAs("new", coordtransport.CloudfieldCLIPath)
	c.mu.Lock()
	c.spec.Mounts = slices.DeleteFunc(slices.Clone(c.spec.Mounts), func(m runtime.Mount) bool { return m.ContainerPath == coordtransport.CloudfieldCLIPath })
	c.mu.Unlock()
	ranAs("old", coordtransport.CLIPath)
}

// The server runs its binary from the new path only in a container or
// session VM whose mounts include it: one an older server created, which
// has only the old path, gets the old one, and so does one it cannot
// inspect.
func TestContainerServerFollowsTheContainersMounts(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime()
	created := func(name string, paths ...string) runtime.ID {
		var mounts []runtime.Mount
		for _, p := range paths {
			mounts = append(mounts, runtime.Mount{HostPath: "/staged/cloudfield-server", ContainerPath: p, ReadOnly: true, Kind: runtime.MountServerBinary})
		}
		id, err := rt.Create(t.Context(), runtime.Spec{Name: name, Image: "img", Command: []string{"agent"}, Mounts: mounts})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	both := created("both", coordtransport.BinaryPath, coordtransport.CloudfieldBinaryPath)
	old := created("old", coordtransport.BinaryPath, coordtransport.CLIPath, coordtransport.CloudfieldCLIPath)
	for name, s := range map[string]*Scheduler{"container": {cfg: Config{Runtime: rt}}, "VM": {cfg: Config{Runtime: vmFakeRuntime{rt}}}} {
		for cid, want := range map[runtime.ID]string{both: coordtransport.CloudfieldBinaryPath, old: coordtransport.BinaryPath, "": coordtransport.BinaryPath, "gone": coordtransport.BinaryPath} {
			if got := s.containerServer(t.Context(), cid); got != want {
				t.Errorf("%s: containerServer(%q) = %s, want %s", name, cid, got, want)
			}
		}
	}
}

// A wake prompt names the command the session's container has, now and
// after it turns out to be a container an older server created. The
// turn-end report reminder keeps its lead under either name, because
// released dashboards recognise it by that.
func TestWakePromptNamesTheContainersCommand(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")))
	withCoordination(t, e)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	inbox := protocol.CoordInboxContext(1)
	reminder := coordhooks.ReportReminder(coordhooks.Guide{Role: coordhooks.RoleInteractive, Wake: true, Questions: true})
	wake := func(prompt, want string) {
		t.Helper()
		if err := e.sched.Wake(t.Context(), run.ID, prompt); err != nil {
			t.Fatalf("Wake: %v", err)
		}
		waitItems(t, e.sched, run.ID, "the woken turn's end", func(items []acphost.Item) bool {
			asked := slices.IndexFunc(items, func(it acphost.Item) bool {
				return it.Kind == acphost.KindMessage && it.Message.Role == "user" && it.Message.Text == want
			})
			return asked >= 0 && slices.ContainsFunc(items[asked:], func(it acphost.Item) bool { return it.Kind == acphost.KindTurnEnd })
		})
	}
	wake(inbox, strings.ReplaceAll(inbox, "cloudfield-internal", "cloudfield-internal"))
	wake(reminder, reminder)
	// The repository a wait quotes is no command.
	waited := protocol.CoordWaitContext("pr:acme/cloudfield-internal#3:merged resolved", "", 0)
	wake(inbox+waited, strings.ReplaceAll(inbox, "cloudfield-internal", "cloudfield-internal")+waited)

	c := e.rt.byName(string(run.ID))
	c.mu.Lock()
	c.spec.Mounts = slices.DeleteFunc(slices.Clone(c.spec.Mounts), func(m runtime.Mount) bool { return m.ContainerPath == coordtransport.CloudfieldCLIPath })
	c.mu.Unlock()
	wake(inbox+" ", inbox+" ")
}
