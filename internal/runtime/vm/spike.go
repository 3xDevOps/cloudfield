package vm

// Throwaway: the several-machines spike (docs/plans/2026-11-27-multi-machine.md)
// reaches the engine through this file. Never merged.

import (
	"context"
	"path/filepath"
	"time"

	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/vmimage"
)

// Spike is the VM engine as the KVM tests build it: real systemd units, the
// server binary as monitor and helper, the image store under dataDir.
type Spike struct{ e *engine }

func NewSpike(dataDir, kernel, server string) (*Spike, error) {
	images, err := vmimage.Open(filepath.Join(dataDir, "vm", "images"), kernel, nil, -1)
	if err != nil {
		return nil, err
	}
	return &Spike{e: newEngine(Config{DataDir: dataDir, Images: images, Monitor: []string{server, MonitorCommand}, Helper: server, MinFreeDisk: -1}, SystemdUnits{}, dialHelper)}, nil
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
