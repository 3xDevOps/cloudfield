package vm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

var (
	errMeterDisk    = errors.New("vm meter: disk unavailable")
	errMeterHelpers = errors.New("vm meter: helpers unavailable")
	errMeterCPU     = errors.New("vm meter: CPU unavailable")
	errMeterMemory  = errors.New("vm meter: memory unavailable")
)

// SessionMeter gives the census state of a session and a reader bound
// to this instance. A replacement or removal returns runtime.ErrNotFound.
// Read retains measured fields on partial failure. Field errors omit guest and path data.
type SessionMeter struct {
	VM   VM
	Read func(context.Context) (SessionUsage, error)
}

// SessionUsage leaves each unmeasured field nil.
type SessionUsage struct {
	CPUUsec, MemoryBytes, DiskBytes, Helpers *uint64
	UnitInode                                uint64
}

// Monitors and guest agents each get one budget per observation.
const meterBudget = time.Second

func meterDeadline(ctx context.Context) time.Time {
	budget := meterBudget
	if end, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(end)/2)
	}
	return time.Now().Add(budget)
}

// SessionMeters lists a worker's session VMs without reconciling a lost
// unit, migrating a record or contacting any guest. An active VM whose
// state cannot be determined is omitted from this observation.
func (h *Host) SessionMeters(ctx context.Context) ([]SessionMeter, error) {
	e := h.e
	keys, err := e.folders()
	if err != nil {
		return nil, err
	}
	deadline := meterDeadline(ctx)
	helperDeadline := sync.OnceValue(func() time.Time { return meterDeadline(ctx) })
	var meters []SessionMeter
	for i, key := range keys {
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
		if errors.Is(err, fs.ErrNotExist) {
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
		halted := up && (e.frozen(key) || h.e.groupFrozen(key))
		if up && !halted {
			// Leave each remaining monitor a share even if this one stalls.
			probe, cancel := context.WithTimeout(ctx, time.Until(deadline)/time.Duration(len(keys)-i))
			state, probeErr := newCHAPI(e.path(key, apiSocket)).state(probe)
			cancel()
			if probeErr != nil || state != "Running" && state != "Paused" {
				if !rec.Frozen {
					continue
				}
				halted = true
			} else {
				halted = state == "Paused"
			}
		}
		m := sessionMeter{
			engine: e, key: key, dir: dir, instance: rec.Instance, unit: unit,
			up: up, reachable: up && !booting && !halted, deadline: helperDeadline,
		}
		meters = append(meters, SessionMeter{
			VM:   VM{Key: key, UnitActive: up, Booting: booting, Paused: halted || up && rec.Frozen},
			Read: m.read,
		})
	}
	return meters, ctx.Err()
}

func (e *engine) meterRecord(key string) (*record, error) {
	data, err := os.ReadFile(e.recordPath(key))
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
	deadline      func() time.Time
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
		if errors.Is(err, fs.ErrNotExist) {
			return nil, runtime.ErrNotFound
		}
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
	var gaps []error
	if parts, whole := e.diskParts(key, rec); whole && parts.Total() >= 0 {
		n := uint64(parts.Total())
		use.DiskBytes = &n
	} else {
		gaps = append(gaps, errMeterDisk)
	}
	if m.reachable && rec.Helpers {
		helpers, cancel := context.WithDeadline(ctx, m.deadline())
		if helpers.Err() == nil {
			use.Helpers = e.countHelpers(helpers, key)
		}
		cancel()
		if use.Helpers == nil {
			gaps = append(gaps, errMeterHelpers)
		}
	}
	if m.up && m.unit != 0 {
		if cpu, cpuErr := e.unitCPU(key); cpuErr == nil {
			use.CPUUsec, use.UnitInode = &cpu.UsageUsec, m.unit
		} else {
			gaps = append(gaps, errMeterCPU)
		}
		if mem, memErr := e.unitMemory(key); memErr == nil {
			use.MemoryBytes = &mem
		} else {
			gaps = append(gaps, errMeterMemory)
		}
	}
	if _, err = current(); err != nil {
		return SessionUsage{}, err
	}
	return use, errors.Join(gaps...)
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
