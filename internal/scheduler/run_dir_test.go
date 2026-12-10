package scheduler

import (
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

type vmACPRuntime struct{ *acpRuntime }

func (vmACPRuntime) SessionVMs() {}

type vmSaveRuntime struct{ *saveRuntime }

func (vmSaveRuntime) SessionVMs() {}

// The server names the new session directory only in a Docker container
// whose read-only bind there has the source of its bind at the old path.
// A container an older server created, one whose image put a volume at the
// new path, one it cannot inspect and every session VM get the old path.
func TestContainerDirNeedsTheSessionsOwnBindAtTheNewPath(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime()
	const session = "/data/coord/run"
	created := func(name string, mounts ...runtime.Mount) runtime.ID {
		id, err := rt.Create(t.Context(), runtime.Spec{Name: name, Image: "img", Command: []string{"agent"}, Mounts: mounts})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	old := runtime.Mount{HostPath: session, ContainerPath: coordtransport.MountDir, ReadOnly: true}
	both := created("both", old, runtime.Mount{HostPath: session, ContainerPath: coordtransport.CloudfieldMountDir, ReadOnly: true})
	oldOnly := created("old", old, runtime.Mount{HostPath: "/staged/aether-server", ContainerPath: coordtransport.CloudfieldCLIPath, ReadOnly: true, Kind: runtime.MountServerBinary})
	volume := created("volume", old, runtime.Mount{HostPath: "/var/lib/docker/volumes/team/_data", ContainerPath: coordtransport.CloudfieldMountDir})
	other := created("other", old, runtime.Mount{HostPath: "/srv/team-files", ContainerPath: coordtransport.CloudfieldMountDir, ReadOnly: true})
	alone := created("alone", runtime.Mount{HostPath: session, ContainerPath: coordtransport.CloudfieldMountDir, ReadOnly: true})
	containers := map[runtime.ID]string{both: coordtransport.CloudfieldMountDir, oldOnly: coordtransport.MountDir, volume: coordtransport.MountDir, other: coordtransport.MountDir, alone: coordtransport.MountDir, "": coordtransport.MountDir, "gone": coordtransport.MountDir}
	s := &Scheduler{cfg: Config{Runtime: rt}}
	for cid, want := range containers {
		if got := s.containerDir(t.Context(), cid); got != want {
			t.Errorf("container: containerDir(%q) = %s, want %s", cid, got, want)
		}
	}
	vm := &Scheduler{cfg: Config{Runtime: vmFakeRuntime{rt}}}
	for cid := range containers {
		if got := vm.containerDir(t.Context(), cid); got != coordtransport.MountDir {
			t.Errorf("VM: containerDir(%q) = %s, want %s", cid, got, coordtransport.MountDir)
		}
	}
}

// A new Docker session gets its directory at both paths, from one host
// directory, and its supervisor reads the next command under the new one.
// A new session VM gets only the old path.
func TestNewSessionMountsItsDirectoryAtBothPaths(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		vm   bool
		want string
	}{"container": {false, coordtransport.CloudfieldMountDir}, "VM": {true, coordtransport.MountDir}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSwitchEnv(t, func(cfg *Config) {
				if tc.vm {
					cfg.Runtime = vmACPRuntime{cfg.Runtime.(*acpRuntime)}
				}
			})
			run := e.launch(t, "fix the flaky test", domain.LaunchTUI)
			c := e.rt.byName(string(run.ID))
			c.mu.Lock()
			spec := c.spec
			c.mu.Unlock()
			old, ok := mountFor(spec, coordtransport.MountDir)
			if !ok || !old.ReadOnly {
				t.Fatalf("no read-only mount at %s in %+v", coordtransport.MountDir, spec.Mounts)
			}
			m, ok := mountFor(spec, coordtransport.CloudfieldMountDir)
			if tc.vm && ok {
				t.Fatalf("a session VM has a mount at %s: %+v", coordtransport.CloudfieldMountDir, m)
			}
			if !tc.vm && (!ok || m != (runtime.Mount{HostPath: old.HostPath, ContainerPath: coordtransport.CloudfieldMountDir, ReadOnly: true})) {
				t.Fatalf("mount at %s = %+v, want %s read-only", coordtransport.CloudfieldMountDir, m, old.HostPath)
			}
			if want := wrapTUICommand(tc.want, nil); len(spec.Command) < len(want) || !slices.Equal(spec.Command[:len(want)], want) {
				t.Fatalf("command %q, want the supervisor reading %s/%s", spec.Command, tc.want, coordtransport.NextCommandName)
			}
		})
	}
}

// vmCmdlineBase is runtime/vm's cmdlineBase (engine.go).
const vmCmdlineBase = "root=/dev/vda ro rootfstype=ext4 init=/init console=ttyS0 quiet panic=-1 page_reporting.page_reporting_order=0"

// sessionVMKernelArgs is the kernel command line runtime/vm builds for a
// VM with spec's mounts and checkouts checkout disks, as bootLaunch and
// planMounts (share.go) map them; the session directory, coordDir, holds
// the coordination socket, which planMounts forwards beside the share.
func sessionVMKernelArgs(spec runtime.Spec, coordDir string, checkouts int) (string, error) {
	cfg := guest.Config{Hostname: spec.Name, MemoryLimit: 8 << 30, Swap: 2 << 30}
	homes := 0
	for _, m := range spec.Mounts {
		switch m.Kind {
		case runtime.MountScratch:
			cfg.Mounts = append(cfg.Mounts, guest.Mount{Volume: guest.VolumeData, Source: strings.TrimPrefix(m.ContainerPath, "/"), Target: m.ContainerPath})
			continue
		case runtime.MountCache:
			cfg.Mounts = append(cfg.Mounts, guest.Mount{Volume: guest.VolumeCache, Source: ".", Target: m.ContainerPath})
			continue
		case runtime.MountState:
			cfg.Mounts = append(cfg.Mounts, guest.Mount{Volume: guest.VolumeState, Source: m.Subpath, Target: m.ContainerPath})
			continue
		case runtime.MountRootFile:
			continue
		case runtime.MountSeed:
			for i := len(cfg.Mounts) - 1; i >= 0; i-- {
				if rel, ok := strings.CutPrefix(m.ContainerPath, cfg.Mounts[i].Target+"/"); ok && cfg.Mounts[i].Volume == guest.VolumeState {
					cfg.Mounts[i].Seed = append(cfg.Mounts[i].Seed, rel)
					break
				}
			}
			continue
		case runtime.MountServerBinary:
			cfg.Mounts = append(cfg.Mounts, guest.Mount{Volume: guest.VolumeHelper, Source: ".", Target: m.ContainerPath, ReadOnly: true})
			continue
		}
		if m.HostPath == coordDir {
			cfg.Sockets = append(cfg.Sockets, guest.Socket{Port: uint32(1025 + len(cfg.Sockets)), Path: path.Join(m.ContainerPath, coordtransport.SocketName)})
		}
		cfg.Mounts = append(cfg.Mounts, guest.Mount{Volume: guest.VolumeHome, Source: strconv.Itoa(homes), Target: m.ContainerPath, ReadOnly: m.ReadOnly})
		homes++
	}
	for i := range checkouts {
		cfg.Checkouts = append(cfg.Checkouts, guest.CheckoutMount{Serial: "repo" + strconv.Itoa(i), Key: fmt.Sprintf("run-%010d", i), Target: fmt.Sprintf("/repos/platform-service-%02d", i)})
	}
	return cfg.KernelArgs(vmCmdlineBase)
}

// A session VM's kernel command line has a hard limit (guest.maxCmdline),
// and a workspace with many repositories nears it, so the session's own
// mounts must not lengthen it: this pins its length for a VM with 17
// checkout disks at what it was before /run/cloudfield.
func TestSessionVMKernelCommandLineKeepsItsLength(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t, func(cfg *Config) {
		cfg.Runtime = vmACPRuntime{cfg.Runtime.(*acpRuntime)}
	})
	run := e.launch(t, "fix the flaky test", domain.LaunchTUI)
	c := e.rt.byName(string(run.ID))
	c.mu.Lock()
	spec := c.spec
	c.mu.Unlock()
	coord, ok := mountFor(spec, coordtransport.MountDir)
	if !ok {
		t.Fatalf("no mount at %s in %+v", coordtransport.MountDir, spec.Mounts)
	}
	spec.Name = "vm-0123456789abcdef"
	cmdline, err := sessionVMKernelArgs(spec, coord.HostPath, 17)
	if err != nil {
		t.Fatal(err)
	}
	if want := 1997; len(cmdline) != want {
		t.Fatalf("the kernel command line is %d bytes, want %d:\n%s", len(cmdline), want, cmdline)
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
		if _, _, _, _, err := sw.writeTerminal(t.Context(), sw.resume); err != nil {
			t.Fatal(err)
		}
		return ranCommand(e.coord.fileBody(run.ID, coordtransport.NextCommandName), filepath.Join(e.coord.root, string(run.ID)))
	}
	names := func(body, dir, other string) bool {
		return strings.Contains(body, dir+"/co-authors") && strings.Contains(body, dir+"/"+coordtransport.InstructionArgName) && !strings.Contains(body, other+"/")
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

// A session VM is told the old path, which every helper has, and Relaunch
// starts it with a supervisor that reads the next command there.
func TestRelaunchedVMReadsTheNextCommandAtTheOldPath(t *testing.T) {
	t.Parallel()
	var sr *saveRuntime
	e := newSwitchEnv(t, func(cfg *Config) {
		sr = &saveRuntime{acpRuntime: cfg.Runtime.(*acpRuntime), saved: map[runtime.ID]string{}}
		cfg.Runtime = vmSaveRuntime{sr}
	})
	run := e.launch(t, "fix the flaky test", domain.LaunchTUI)
	waitFor(t, "the container running", func() bool { return containerState(e.container(t, run.ID)) == "running" })
	e.sched.mu.Lock()
	e.sched.runs[run.ID].agentSessionID = "sess-1"
	e.sched.mu.Unlock()
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Relaunch: %v", err)
	}
	command := sr.command(e.cid(t, run.ID))
	want := wrapTUICommand(coordtransport.MountDir, nil)
	if len(command) < len(want) || !slices.Equal(command[:len(want)], want) || strings.Contains(strings.Join(command, " "), coordtransport.CloudfieldMountDir+"/") {
		t.Fatalf("the VM starts from its disk with %q, want the supervisor reading %s/%s", command, coordtransport.MountDir, coordtransport.NextCommandName)
	}
}
