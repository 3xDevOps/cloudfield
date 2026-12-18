package vm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

const (
	// startCPUWeight is the CPUWeight a session VM's unit starts with;
	// cpuWeight is the one every unit has without one. Ten times the others
	// starts a session as fast as the most systemd takes, 10000, and leaves
	// the running sessions a share while many start at once.
	startCPUWeight = 1000
	cpuWeight      = 100
	// startPriorityLimit ends the priority of a start nobody reported done.
	startPriorityLimit = time.Minute
	setPropertyTimeout = 30 * time.Second
)

// SetSessionSliceWeight sets, until the host restarts, the CPU weight of the
// slice every session VM runs in against the host's other slices.
func (r *Runtime) SetSessionSliceWeight(ctx context.Context, weight int) error {
	return r.vms.units.SetProperty(ctx, runtime.SessionSlice, "CPUWeight="+strconv.Itoa(weight))
}

// SessionSliceWeight is the CPU weight systemd holds for the sessions'
// slice now: 100, systemd's own, where none is set.
func (r *Runtime) SessionSliceWeight(ctx context.Context) (int, error) {
	value, err := r.vms.units.Property(ctx, runtime.SessionSlice, "CPUWeight")
	if err != nil {
		return 0, err
	}
	if value == "[not set]" {
		return 100, nil
	}
	weight, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("vm runtime: CPUWeight of %s is %q: %w", runtime.SessionSlice, value, err)
	}
	return weight, nil
}

// EndStartPriority never waits: the unit's weight changes behind the call.
func (r *Runtime) EndStartPriority(id runtime.ID) {
	if key, ok := vmKey(id); ok {
		r.vms.endStartPriority(key)
	}
}

// limitStartPriority is called before key's unit starts, so the sweep of a
// server that has just started leaves the unit alone.
func (e *engine) limitStartPriority(key string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t := e.startPriority[key]; t != nil {
		t.Stop()
	}
	e.startPriority[key] = time.AfterFunc(e.startPriorityLimit, func() { e.lowerCPUWeight(key) })
}

func (e *engine) endStartPriority(key string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t := e.startPriority[key]; t != nil {
		t.Reset(0)
	}
}

// lowerLeftCPUWeight lowers the weight of a VM that a server which has
// since stopped started, and never lowered.
func (e *engine) lowerLeftCPUWeight(key string) {
	e.mu.Lock()
	starting := e.startPriority[key] != nil
	e.mu.Unlock()
	if !starting {
		e.lowerCPUWeight(key)
	}
}

// lowerCPUWeight goes through systemd, which writes the weight it holds
// over the unit's cpu.weight whenever it sets any property of the unit.
func (e *engine) lowerCPUWeight(key string) {
	e.mu.Lock()
	delete(e.startPriority, key)
	e.mu.Unlock()
	data, err := os.ReadFile(filepath.Join(e.cgroupRoot, runtime.SessionSlice, unitName(key), "cpu.weight"))
	if err == nil && strings.TrimSpace(string(data)) == strconv.Itoa(startCPUWeight) {
		ctx, cancel := context.WithTimeout(context.Background(), setPropertyTimeout)
		defer cancel()
		err = e.units.SetProperty(ctx, unitName(key), "CPUWeight="+strconv.Itoa(cpuWeight))
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("vm runtime: return a started VM to the CPU weight of the others; it keeps the CPUs ahead of them", "vm", key, "error", err)
	}
}
