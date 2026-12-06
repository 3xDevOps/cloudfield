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
			mounts = append(mounts, runtime.Mount{HostPath: "/staged/aether-server", ContainerPath: p, ReadOnly: true})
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

// A keeper runs as cloudfield-internal only where the server put that path
// there: in a container, a read-only bind from the source of the old path's
// bind; in a session VM, a mount in its stored record. A container or VM an
// older server created, one where an image or workspace put something else
// at the path, and one never inspected run aether-internal.
func TestKeeperCLIIsThePathTheContainerHas(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime()
	const staged = "/staged/aether-server"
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
	container := &Scheduler{cfg: Config{Runtime: rt}}
	for name, tc := range map[string]struct {
		info runtime.ContainerInfo
		want string
	}{
		"new": {both, coordtransport.CloudfieldCLIPath}, "old": {old, coordtransport.CLIPath},
		"workspace mount": {workspace, coordtransport.CLIPath}, "image volume": {volume, coordtransport.CLIPath},
		"file elsewhere": {elsewhere, coordtransport.CLIPath}, "not inspected": {runtime.ContainerInfo{}, coordtransport.CLIPath},
	} {
		if got := container.keeperCLI(tc.info); got != tc.want {
			t.Errorf("container %s: keeperCLI = %s, want %s", name, got, tc.want)
		}
	}
	vm := &Scheduler{cfg: Config{Runtime: vmFakeRuntime{rt}}}
	vmInfo := func(i runtime.ContainerInfo) runtime.ContainerInfo {
		i.ReadOnlyBinds = nil
		return i
	}
	for name, tc := range map[string]struct {
		info runtime.ContainerInfo
		want string
	}{
		"new": {vmInfo(both), coordtransport.CloudfieldCLIPath}, "old record": {vmInfo(old), coordtransport.CLIPath},
		"file elsewhere": {vmInfo(elsewhere), coordtransport.CLIPath}, "not inspected": {runtime.ContainerInfo{}, coordtransport.CLIPath},
	} {
		if got := vm.keeperCLI(tc.info); got != tc.want {
			t.Errorf("VM %s: keeperCLI = %s, want %s", name, got, tc.want)
		}
	}
}

// An Enhanced session's keeper and its bridge run as cloudfield-internal in
// the container this server made; an agent restarted in a container that
// has only aether-internal, as one an older server made, gets them run as
// that.
func TestEnhancedRunStartsItsKeeperAsTheCommandItsContainerHas(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, hostMemoryAvailable(16<<30), withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho aether\n")))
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
	e := newTerminalTestEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho aether\n")))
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
			mounts = append(mounts, runtime.Mount{HostPath: "/staged/aether-server", ContainerPath: p, ReadOnly: true, Kind: runtime.MountServerBinary})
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
	e, _ := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho aether\n")))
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
	wake(inbox, strings.ReplaceAll(inbox, "aether-internal", "cloudfield-internal"))
	wake(reminder, reminder)

	c := e.rt.byName(string(run.ID))
	c.mu.Lock()
	c.spec.Mounts = slices.DeleteFunc(slices.Clone(c.spec.Mounts), func(m runtime.Mount) bool { return m.ContainerPath == coordtransport.CloudfieldCLIPath })
	c.mu.Unlock()
	wake(inbox+" ", inbox+" ")
}
