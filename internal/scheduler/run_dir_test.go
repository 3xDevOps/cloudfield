package scheduler

import (
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

type vmACPRuntime struct{ *acpRuntime }

func (vmACPRuntime) SessionVMs() {}

func TestSessionMountsCoordinationPathsOnce(t *testing.T) {
	t.Parallel()
	for name, vm := range map[string]bool{"container": false, "VM": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSwitchEnv(t, func(cfg *Config) {
				if vm {
					cfg.Runtime = vmACPRuntime{cfg.Runtime.(*acpRuntime)}
				}
			})
			run := e.launch(t, "fix the flaky test", domain.LaunchTUI)
			c := e.rt.byName(string(run.ID))
			c.mu.Lock()
			spec := c.spec
			c.mu.Unlock()
			for _, target := range []string{coordtransport.MountDir, coordtransport.BinaryPath, coordtransport.CLIPath} {
				count := 0
				for _, m := range spec.Mounts {
					if m.ContainerPath == target {
						count++
						if !m.ReadOnly || m.HostPath == "" {
							t.Errorf("invalid coordination mount: %+v", m)
						}
					}
				}
				if count != 1 {
					t.Fatalf("%d mounts at %s, want one: %+v", count, target, spec.Mounts)
				}
			}
			if want := wrapTUICommand(nil); len(spec.Command) < len(want) || !slices.Equal(spec.Command[:len(want)], want) {
				t.Fatalf("command %q, want the supervisor reading %s/%s", spec.Command, coordtransport.MountDir, coordtransport.NextCommandName)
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
// checkout disks.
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
	if want := 2034; len(cmdline) != want {
		t.Fatalf("the kernel command line is %d bytes, want %d:\n%s", len(cmdline), want, cmdline)
	}
}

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
	if body := command(); !strings.Contains(body, coordtransport.MountDir+"/co-authors") || !strings.Contains(body, coordtransport.MountDir+"/"+coordtransport.InstructionArgName) {
		t.Fatalf("next command:\n%s\nwant instructions in %s", body, coordtransport.MountDir)
	}
}
