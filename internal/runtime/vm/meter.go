package vm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
	"time"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// SessionMeter gives the census state of a session and a reader bound
// to this instance. A replacement or removal returns runtime.ErrNotFound.
type SessionMeter struct {
	VM   VM
	Read func(context.Context) (SessionUsage, error)
}

// SessionUsage leaves each unmeasured field nil.
type SessionUsage struct {
	CPUUsec, MemoryBytes, DiskBytes, Helpers *uint64
	UnitInode                                uint64
}

// Monitors and guest agents share one deadline per observation. A stalled
// one must leave time for local readings and the reply to the challenge.
const meterBudget = time.Second

// SessionMeters lists a worker's session VMs without reconciling a lost
// unit, migrating a record or contacting any guest.
func (h *Host) SessionMeters(ctx context.Context) ([]SessionMeter, error) {
	e := h.e
	keys, err := e.folders()
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(meterBudget)
	monitors, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	var meters []SessionMeter
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dir, err := os.Lstat(e.dir(key))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		rec, err := e.meterRecord(key)
		if errors.Is(err, runtime.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !rec.session() {
			continue
		}
		unit, err := e.meterUnit(key)
		if err != nil {
			return nil, err
		}
		up, err := e.running(ctx, key)
		if err != nil {
			return nil, err
		}
		booting := e.flag(e.booting, key)
		halted := up && (e.frozen(key) || h.groupFrozen(key) || monitors.Err() == nil && e.halted(monitors, key))
		m := sessionMeter{
			engine: e, key: key, dir: dir, instance: rec.Instance, unit: unit,
			up: up, reachable: up && !booting && !halted, deadline: deadline,
		}
		meters = append(meters, SessionMeter{
			VM:   VM{Key: key, UnitActive: up, Booting: booting, Paused: halted || up && rec.Frozen},
			Read: m.read,
		})
	}
	return meters, nil
}

func (e *engine) meterRecord(key string) (*record, error) {
	data, err := os.ReadFile(e.recordPath(key))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("vm runtime: VM %s: %w", key, runtime.ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	rec, err := decodeRecord(key, data)
	if err != nil {
		return nil, err
	}
	if rec.Key != key {
		return nil, fmt.Errorf("vm runtime: VM %s has the record of %s: %w", key, rec.Key, runtime.ErrNotFound)
	}
	return rec, nil
}

// A stop and boot or a save and restore replaces the transient unit's
// cgroup while keeping the VM's directory, instance and generation.
func (e *engine) meterUnit(key string) (uint64, error) {
	dir, err := os.Lstat(e.cgroup(key))
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return dir.Sys().(*syscall.Stat_t).Ino, nil
}

// A VM made without a checkout has no instance token. Check its
// directory too, alongside the generation the host service checks.
type sessionMeter struct {
	engine        *engine
	key, instance string
	dir           fs.FileInfo
	unit          uint64
	up, reachable bool
	deadline      time.Time
}

func (m sessionMeter) read(ctx context.Context) (SessionUsage, error) {
	e, key := m.engine, m.key
	current := func() (*record, error) {
		dir, err := os.Lstat(e.dir(key))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, runtime.ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		if !dir.IsDir() || !os.SameFile(m.dir, dir) {
			return nil, runtime.ErrNotFound
		}
		rec, err := e.meterRecord(key)
		if err != nil {
			return nil, err
		}
		if !rec.session() || rec.Instance != m.instance {
			return nil, runtime.ErrNotFound
		}
		unit, err := e.meterUnit(key)
		if err != nil {
			return nil, err
		}
		if unit != m.unit {
			return nil, runtime.ErrNotFound
		}
		return rec, ctx.Err()
	}
	rec, err := current()
	if err != nil {
		return SessionUsage{}, err
	}
	var use SessionUsage
	if parts, whole := e.diskParts(key, rec); whole && parts.Total() >= 0 {
		n := uint64(parts.Total())
		use.DiskBytes = &n
	}
	if m.reachable && rec.Helpers {
		helpers, cancel := context.WithDeadline(ctx, m.deadline)
		if helpers.Err() == nil {
			use.Helpers = e.countHelpers(helpers, key)
		}
		cancel()
	}
	if m.up && m.unit != 0 {
		if cpu, cpuErr := e.unitCPU(key); cpuErr == nil {
			use.CPUUsec, use.UnitInode = &cpu.UsageUsec, m.unit
		}
		if mem, memErr := e.unitMemory(key); memErr == nil {
			use.MemoryBytes = &mem
		}
	}
	if _, err = current(); err != nil {
		return SessionUsage{}, err
	}
	return use, nil
}

func (e *engine) countHelpers(ctx context.Context, key string) *uint64 {
	client, err := e.dial(e.path(key, vsockSocket))
	if err != nil {
		return nil
	}
	defer func() { _ = client.Close() }()
	reader, ok := client.(interface {
		HelperStats(context.Context) ([]guest.HelperSample, error)
	})
	if !ok {
		return nil
	}
	// HelperStats lists guest helper slots only. The parent has no slot.
	slots, err := reader.HelperStats(ctx)
	if err != nil {
		return nil
	}
	n := uint64(len(slots))
	return &n
}
