package vm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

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
}

// SessionMeters lists a worker's session VMs without reconciling a lost
// unit, migrating a record or contacting any guest.
func (h *Host) SessionMeters(ctx context.Context) ([]SessionMeter, error) {
	e := h.e
	keys, err := e.folders()
	if err != nil {
		return nil, err
	}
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
		up, err := e.running(ctx, key)
		if err != nil {
			return nil, err
		}
		booting := e.flag(e.booting, key)
		halted := up && (e.frozen(key) || h.groupFrozen(key) || e.halted(ctx, key))
		m := sessionMeter{engine: e, key: key, dir: dir, instance: rec.Instance, up: up, reachable: up && !booting && !halted}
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

// A VM made without a checkout has no instance token. Check its
// directory too, alongside the generation the host service checks.
type sessionMeter struct {
	engine        *engine
	key, instance string
	dir           fs.FileInfo
	up, reachable bool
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
	if m.up {
		if cpu, cpuErr := e.unitCPU(key); cpuErr == nil {
			use.CPUUsec = &cpu.UsageUsec
		}
		if mem, memErr := e.unitMemory(key); memErr == nil {
			use.MemoryBytes = &mem
		}
	}
	if m.reachable && rec.Helpers {
		use.Helpers = e.countHelpers(ctx, key)
	}
	if _, err = current(); err != nil {
		return SessionUsage{}, err
	}
	return use, nil
}

func (e *engine) countHelpers(ctx context.Context, key string) *uint64 {
	ctx, cancel := context.WithTimeout(ctx, statsTimeout)
	defer cancel()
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
