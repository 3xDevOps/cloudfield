package vm

// Throwaway: the several-machines spike (docs/plans/2026-11-27-multi-machine.md)
// reaches the engine through this file. Never merged.

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/vmimage"
)

// Spike is the VM engine as the KVM tests build it: real systemd units, the
// server binary as monitor and helper, the image store under dataDir.
type Spike struct{ e *engine }

func NewSpike(dataDir, kernel, server string) (*Spike, error) {
	s, _, err := NewSpikeGit(dataDir, kernel, server)
	return s, err
}

// NewSpikeGit is NewSpike with a git engine, as kvm_checkout_test.go builds
// it: a session checkout made by CreateRunCheckoutAt goes on a disk of the
// VM, served by its git service.
func NewSpikeGit(dataDir, kernel, server string) (*Spike, *gitengine.Engine, error) {
	images, err := vmimage.Open(filepath.Join(dataDir, "vm", "images"), kernel, nil, -1)
	if err != nil {
		return nil, nil, err
	}
	var git *gitengine.Engine
	e := newEngine(Config{DataDir: dataDir, Images: images, Monitor: []string{server, MonitorCommand}, Helper: server, MinFreeDisk: -1,
		CheckoutDisks: func(ctx context.Context, path, target string, uid, gid int) (string, guest.Checkout, bool, error) {
			return git.VMCheckoutDisk(ctx, path, target, uid, gid)
		},
	}, SystemdUnits{}, dialHelper)
	vms := &Runtime{vms: e}
	bus, err := events.NewInProc(context.Background(), nil)
	if err != nil {
		return nil, nil, err
	}
	git, err = gitengine.New(gitengine.Config{
		ReposDir: filepath.Join(dataDir, "repos"), CheckoutsDir: filepath.Join(dataDir, "checkouts"), Bus: bus,
		VM: &gitengine.VM{Disks: images, Guest: vms.Git},
	})
	if err != nil {
		return nil, nil, err
	}
	return &Spike{e: e}, git, nil
}

func (s *Spike) Create(ctx context.Context, key string, spec runtime.Spec) error {
	_, err := s.e.create(ctx, key, spec, options{})
	return err
}

func (s *Spike) Start(ctx context.Context, key string) error   { return s.e.start(ctx, key) }
func (s *Spike) Save(ctx context.Context, key string) error    { return s.e.save(ctx, key) }
func (s *Spike) Restore(ctx context.Context, key string) error { return s.e.restore(ctx, key) }
func (s *Spike) Destroy(ctx context.Context, key string) error { return s.e.destroy(ctx, key) }
func (s *Spike) Stop(ctx context.Context, key string, grace time.Duration) error {
	return s.e.stop(ctx, key, grace)
}

// VsockPath is the host side of the VM's vsock device, which guest.Dial takes.
func (s *Spike) VsockPath(key string) string { return s.e.path(key, vsockSocket) }

// SpikeState is what the record and the unit say of a VM.
type SpikeState struct {
	Key    string `json:"key"`
	Booted bool   `json:"booted"`
	Exited bool   `json:"exited"`
	Saved  bool   `json:"saved"`
	Active bool   `json:"unit_active"`
	Frozen bool   `json:"frozen"`
}

func (s *Spike) State(ctx context.Context, key string) (SpikeState, error) {
	rec, err := s.e.load(key)
	if err != nil {
		return SpikeState{}, err
	}
	st, err := s.e.units.State(ctx, unitName(key))
	if err != nil {
		return SpikeState{}, err
	}
	return SpikeState{Key: key, Booted: rec.Booted, Exited: rec.Exited, Saved: rec.Saved, Active: st.Active, Frozen: s.e.frozen(key)}, nil
}

func (s *Spike) Keys() ([]string, error) { return s.e.keys() }

// SpikeHomeSocket is where the host agent listens for a VM whose home is
// served by the primary; the engine links vsock port 1023 to it instead of
// the monitor's home.sock. spikeRemoteHomeMarker in the VM's directory
// turns this on for the VM.
const (
	SpikeHomeSocket       = "spike-home.sock"
	spikeRemoteHomeMarker = "spike-remote-home"
)

func spikeRemoteHome(e *engine, key string) bool {
	_, err := os.Stat(e.path(key, spikeRemoteHomeMarker))
	return err == nil
}

// SetRemoteHome marks key's VM, before its boot, as having its home served
// through SpikeHomeSocket.
func (s *Spike) SetRemoteHome(key string) error {
	return os.WriteFile(s.e.path(key, spikeRemoteHomeMarker), nil, 0o600)
}

func (s *Spike) RemoteHome(key string) bool { return spikeRemoteHome(s.e, key) }

// Path is a file in key's VM directory.
func (s *Spike) Path(key, name string) string { return s.e.path(key, name) }

// Freeze and Thaw are the memory brake's per-VM freeze (freeze.go).
func (s *Spike) Freeze(key string) (bool, error) { return s.e.freeze(key) }
func (s *Spike) Thaw(key string) error           { return s.e.thaw(key) }

// FreezeFile is the per-VM cgroup.freeze the brake writes.
func (s *Spike) FreezeFile(key string) string { return s.e.freezeFile(key) }

// Record is what the record file alone says, read with no lock, so it can
// be sampled while an operation holds the VM's lock.
func (s *Spike) Record(key string) (booted, exited, saved, resumed bool, err error) {
	rec, err := s.e.load(key)
	if err != nil {
		return false, false, false, false, err
	}
	return rec.Booted, rec.Exited, rec.Saved, rec.Resumed != nil, nil
}

// SnapshotPresent says whether key's saved memory is on disk.
func (s *Spike) SnapshotPresent(key string) bool {
	_, err := os.Stat(filepath.Join(s.e.path(key, snapshotDir), "config.json"))
	return err == nil
}
