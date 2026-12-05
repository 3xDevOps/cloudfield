package scheduler

import (
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// The server names the new session directory only in a container or
// session VM whose mounts include it: one an older server created gets the
// old path, and so does one it cannot inspect.
func TestContainerDirFollowsTheContainersMounts(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime()
	created := func(name string, paths ...string) runtime.ID {
		var mounts []runtime.Mount
		for _, p := range paths {
			mounts = append(mounts, runtime.Mount{HostPath: "/data/coord/run", ContainerPath: p, ReadOnly: true})
		}
		id, err := rt.Create(t.Context(), runtime.Spec{Name: name, Image: "img", Command: []string{"agent"}, Mounts: mounts})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	both := created("both", coordtransport.MountDir, coordtransport.CloudfieldMountDir)
	old := created("old", coordtransport.MountDir, coordtransport.CloudfieldCLIPath, coordtransport.CloudfieldBinaryPath)
	for name, s := range map[string]*Scheduler{"container": {cfg: Config{Runtime: rt}}, "VM": {cfg: Config{Runtime: vmFakeRuntime{rt}}}} {
		for cid, want := range map[runtime.ID]string{both: coordtransport.CloudfieldMountDir, old: coordtransport.MountDir, "": coordtransport.MountDir, "gone": coordtransport.MountDir} {
			if got := s.containerDir(t.Context(), cid); got != want {
				t.Errorf("%s: containerDir(%q) = %s, want %s", name, cid, got, want)
			}
		}
	}
}

// A new session gets its directory at both paths, from one host directory,
// and its supervisor reads the next command under the new one.
func TestNewSessionMountsItsDirectoryAtBothPaths(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launch(t, "fix the flaky test", domain.LaunchTUI)
	c := e.rt.byName(string(run.ID))
	c.mu.Lock()
	spec := c.spec
	c.mu.Unlock()
	old, ok := mountFor(spec, coordtransport.MountDir)
	if !ok || !old.ReadOnly {
		t.Fatalf("no read-only mount at %s in %+v", coordtransport.MountDir, spec.Mounts)
	}
	if m, ok := mountFor(spec, coordtransport.CloudfieldMountDir); !ok || m != (runtime.Mount{HostPath: old.HostPath, ContainerPath: coordtransport.CloudfieldMountDir, ReadOnly: true}) {
		t.Fatalf("mount at %s = %+v, want %s read-only", coordtransport.CloudfieldMountDir, m, old.HostPath)
	}
	if want := wrapTUICommand(coordtransport.CloudfieldMountDir, nil); len(spec.Command) < len(want) || !slices.Equal(spec.Command[:len(want)], want) {
		t.Fatalf("command %q, want the supervisor reading %s/%s", spec.Command, coordtransport.CloudfieldMountDir, coordtransport.NextCommandName)
	}
}

// The Standard command a switch writes, with its launch arguments and the
// co-author rule, names the session directory the container has: the new
// path in a container this server created, the old one in a container an
// older server created.
func TestStandardCommandNamesTheContainersSessionDir(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launch(t, "say pong", domain.LaunchACP)
	waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
	profile, ok := harness.Lookup("codex")
	if !ok {
		t.Fatal("no codex profile")
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	cid := entry.containerID
	e.sched.mu.Unlock()
	command := func() string {
		t.Helper()
		sw := modeSwitch{s: e.sched, c: e.sched.coordinationSeam(), entry: entry, run: run, profile: profile, cid: cid, session: "thread-1"}
		if _, _, _, err := sw.writeTerminal(t.Context()); err != nil {
			t.Fatal(err)
		}
		return e.coord.fileBody(run.ID, coordtransport.NextCommandName)
	}
	names := func(body, dir, other string) bool {
		return strings.Contains(body, dir+"/co-authors") && !strings.Contains(body, other+"/")
	}
	if body := command(); !names(body, coordtransport.CloudfieldMountDir, coordtransport.MountDir) {
		t.Fatalf("next command in a container with both paths:\n%s\nwant only %s", body, coordtransport.CloudfieldMountDir)
	}
	c := e.rt.byName(string(run.ID))
	c.mu.Lock()
	c.spec.Mounts = slices.DeleteFunc(slices.Clone(c.spec.Mounts), func(m runtime.Mount) bool {
		return m.ContainerPath == coordtransport.CloudfieldMountDir
	})
	c.mu.Unlock()
	if body := command(); !names(body, coordtransport.MountDir, coordtransport.CloudfieldMountDir) {
		t.Fatalf("next command in a container with only the old path:\n%s\nwant only %s", body, coordtransport.MountDir)
	}
}

// A session VM an older server created has only the old path on its
// record, and Relaunch starts it with a supervisor that reads the next
// command there.
func TestRelaunchedOldVMReadsTheNextCommandAtTheOldPath(t *testing.T) {
	t.Parallel()
	var sr *saveRuntime
	e := newSwitchEnv(t, func(cfg *Config) {
		sr = &saveRuntime{acpRuntime: cfg.Runtime.(*acpRuntime), saved: map[runtime.ID]string{}}
		cfg.Runtime = sr
	})
	run := e.launch(t, "fix the flaky test", domain.LaunchTUI)
	waitFor(t, "the container running", func() bool { return containerState(e.container(t, run.ID)) == "running" })
	c := e.rt.byName(string(run.ID))
	c.mu.Lock()
	c.spec.Mounts = slices.DeleteFunc(slices.Clone(c.spec.Mounts), func(m runtime.Mount) bool {
		return m.ContainerPath == coordtransport.CloudfieldMountDir
	})
	c.mu.Unlock()
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Relaunch: %v", err)
	}
	command := sr.command(e.cid(t, run.ID))
	want := wrapTUICommand(coordtransport.MountDir, nil)
	if len(command) < len(want) || !slices.Equal(command[:len(want)], want) || strings.Contains(strings.Join(command, " "), coordtransport.CloudfieldMountDir+"/") {
		t.Fatalf("the old VM starts from its disk with %q, want the supervisor reading %s/%s", command, coordtransport.MountDir, coordtransport.NextCommandName)
	}
}
