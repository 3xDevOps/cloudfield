package teamslice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/sysstats"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

const (
	cgroupRoot = "/sys/fs/cgroup"
	// confirmLimit is how long a freeze may take to show.
	confirmLimit = 5 * time.Second
	// quotaPeriod is short so a team at its quota slows evenly: with the
	// default 100 ms every thread of a guest stops for most of a period.
	quotaPeriod = "10ms"

	minWeight = 1
	maxWeight = 10000
)

// ErrNotFrozen is returned by Freeze when the slice did not read frozen in
// time. The freeze stays asked for; the caller cuts the team off another
// way until it shows.
var ErrNotFrozen = errors.New("team slice: the freeze is not confirmed")

// ErrOverCap is returned by Apply for a memory cap under what the slice
// holds now. With no swap the kernel would end a VM to meet it, so the
// caller frees the team's memory first.
var ErrOverCap = errors.New("team slice: the slice holds more than the memory cap")

// Units is the part of systemd the Manager needs.
type Units interface {
	// Start starts unit, and is no error when it already runs.
	Start(ctx context.Context, unit string) error
	// Stop stops unit, and is no error when systemd does not know it.
	Stop(ctx context.Context, unit string) error
	// SetProperties changes settings of a unit until the next boot.
	SetProperties(ctx context.Context, unit string, properties ...string) error
}

// Systemd is Units by systemctl.
type Systemd struct{}

func (Systemd) Start(ctx context.Context, unit string) error {
	return systemctl(ctx, "start", unit)
}

func (Systemd) Stop(ctx context.Context, unit string) error {
	err := systemctl(ctx, "stop", unit)
	var exit *exec.ExitError
	// systemctl exits 5 for a unit that is not loaded.
	if errors.As(err, &exit) && exit.ExitCode() == 5 {
		return nil
	}
	return err
}

func (Systemd) SetProperties(ctx context.Context, unit string, properties ...string) error {
	return systemctl(ctx, append([]string{"set-property", "--runtime", unit}, properties...)...)
}

func systemctl(ctx context.Context, args ...string) error {
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "systemctl", args...)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("team slice: systemctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// Shape is what one team's slice is set to on this machine. The caller
// takes each value from the team's signed limits; a zero quota or cap
// means none.
type Shape struct {
	// ReservedMilliCores is the team's reserved CPU here, in thousandths
	// of a physical core. The slice's CPU and I/O weight are 100 a core.
	ReservedMilliCores int64
	// CPUQuotaMilliCores is this machine's part of the team's vCPU limit.
	CPUQuotaMilliCores int64
	// MemoryMaxBytes is this machine's part of the team's memory limit.
	MemoryMaxBytes int64
}

// Weight is the CPU and I/O weight of a slice that reserves milliCores:
// 100 a core, rounded down so a team never weighs more than it reserved,
// and inside the range a cgroup takes.
func Weight(milliCores int64) int64 {
	return min(max(milliCores/10, minWeight), maxWeight)
}

func (s Shape) properties() ([]string, error) {
	if s.ReservedMilliCores < 0 || s.CPUQuotaMilliCores < 0 || s.MemoryMaxBytes < 0 {
		return nil, fmt.Errorf("team slice: shape %+v has a negative value", s)
	}
	weight := strconv.FormatInt(Weight(s.ReservedMilliCores), 10)
	quota := ""
	if s.CPUQuotaMilliCores > 0 {
		// systemd takes the quota as a percentage of one CPU. Rounding
		// down keeps it at or under the limit it came from.
		percent := s.CPUQuotaMilliCores / 10
		if percent == 0 {
			return nil, fmt.Errorf("team slice: a CPU quota of %d thousandths of a core is under 1%% of one", s.CPUQuotaMilliCores)
		}
		quota = strconv.FormatInt(percent, 10) + "%"
	}
	memory := "infinity"
	if s.MemoryMaxBytes > 0 {
		memory = strconv.FormatInt(s.MemoryMaxBytes, 10)
	}
	return []string{
		"CPUWeight=" + weight,
		"IOWeight=" + weight,
		"CPUQuota=" + quota,
		"CPUQuotaPeriodSec=" + quotaPeriod,
		"MemoryMax=" + memory,
		"MemorySwapMax=0",
	}, nil
}

// Manager makes, sets, freezes and removes team slices.
type Manager struct {
	units Units
	root  string
	// confirm is confirmLimit; tests shorten it.
	confirm time.Duration
}

func New(units Units) *Manager { return NewAt(units, cgroupRoot) }

// NewAt is New for a control group tree at root, for a test that drives
// the Manager on a tree of its own.
func NewAt(units Units, root string) *Manager {
	return &Manager{units: units, root: root, confirm: confirmLimit}
}

// Apply starts team key's slice if it is not there and sets it to shape.
// Every setting is written each time, so one left by an earlier shape does
// not stay.
func (m *Manager) Apply(ctx context.Context, key teamkey.Key, shape Shape) error {
	name, err := Name(key)
	if err != nil {
		return err
	}
	properties, err := shape.properties()
	if err != nil {
		return err
	}
	if shape.MemoryMaxBytes > 0 {
		dir, _ := Path(m.root, key)
		held, err := readUint(filepath.Join(dir, "memory.current"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("team slice: %w", err)
		}
		if held > uint64(shape.MemoryMaxBytes) {
			return fmt.Errorf("%w: %s holds %d bytes, the cap asked for is %d", ErrOverCap, name, held, shape.MemoryMaxBytes)
		}
	}
	if err := m.units.Start(ctx, name); err != nil {
		return err
	}
	return m.units.SetProperties(ctx, name, properties...)
}

func readUint(path string) (uint64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", path, err)
	}
	return n, nil
}

// Remove stops team key's slice. It refuses while anything is in it:
// stopping a slice stops its units, and ending a team's VMs is not this
// call's to do.
func (m *Manager) Remove(ctx context.Context, key teamkey.Key) error {
	name, err := Name(key)
	if err != nil {
		return err
	}
	dir, _ := Path(m.root, key)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("team slice: read %s: %w", dir, err)
	}
	for _, e := range entries {
		if e.IsDir() {
			return fmt.Errorf("team slice: %s still holds %s", name, e.Name())
		}
	}
	return m.units.Stop(ctx, name)
}

// Freeze stops every process in team key's slice and no other. It starts
// the slice first, so a unit started in it later starts frozen. When the
// slice does not read frozen in time the error is ErrNotFrozen.
func (m *Manager) Freeze(ctx context.Context, key teamkey.Key) error {
	name, err := Name(key)
	if err != nil {
		return err
	}
	if err := m.units.Start(ctx, name); err != nil {
		return err
	}
	dir, _ := Path(m.root, key)
	if err := writeCgroup(filepath.Join(dir, "cgroup.freeze"), "1"); err != nil {
		return fmt.Errorf("team slice: freeze %s: %w", name, err)
	}
	deadline := time.NewTimer(m.confirm)
	defer deadline.Stop()
	tick := time.NewTicker(m.confirm / 100)
	defer tick.Stop()
	for {
		frozen, err := eventsFrozen(dir)
		if err != nil {
			return fmt.Errorf("team slice: freeze %s: %w", name, err)
		}
		if frozen {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %s: %w", ErrNotFrozen, name, ctx.Err())
		case <-deadline.C:
			return fmt.Errorf("%w: %s after %s", ErrNotFrozen, name, m.confirm)
		case <-tick.C:
		}
	}
}

// Thaw lifts this slice's own freeze. A freeze of a slice above it is
// another file and stays. A slice that is not there has nothing to thaw.
func (m *Manager) Thaw(key teamkey.Key) error {
	dir, err := Path(m.root, key)
	if err != nil {
		return err
	}
	if err := writeCgroup(filepath.Join(dir, "cgroup.freeze"), "0"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("team slice: thaw %s: %w", filepath.Base(dir), err)
	}
	return nil
}

// State is what a team slice's files say now.
type State struct {
	// Exists is false when the machine has no slice for the team.
	Exists bool
	// Held says this slice's own freeze is asked for.
	Held bool
	// Frozen says its processes are stopped, by its own freeze or by one
	// of a slice above it.
	Frozen bool
}

func (m *Manager) State(key teamkey.Key) (State, error) {
	dir, err := Path(m.root, key)
	if err != nil {
		return State{}, err
	}
	held, err := os.ReadFile(filepath.Join(dir, "cgroup.freeze"))
	if errors.Is(err, fs.ErrNotExist) {
		return State{}, nil
	}
	if err != nil {
		return State{}, fmt.Errorf("team slice: %w", err)
	}
	frozen, err := eventsFrozen(dir)
	if err != nil {
		return State{}, fmt.Errorf("team slice: %w", err)
	}
	return State{Exists: true, Held: strings.TrimSpace(string(held)) == "1", Frozen: frozen}, nil
}

// Usage is what a team's slice holds and has used.
type Usage struct {
	// MemoryBytes is the slice's memory less its inactive file cache. A
	// paused VM's memory counts.
	MemoryBytes uint64
	CPU         sysstats.CgroupCPUStat
}

func (m *Manager) Usage(key teamkey.Key) (Usage, error) {
	dir, err := Path(m.root, key)
	if err != nil {
		return Usage{}, err
	}
	memory, err := sysstats.CgroupWorkingSet(dir)
	if err != nil {
		return Usage{}, fmt.Errorf("team slice: %w", err)
	}
	cpu, err := sysstats.CgroupCPU(dir)
	if err != nil {
		return Usage{}, fmt.Errorf("team slice: %w", err)
	}
	return Usage{MemoryBytes: memory, CPU: cpu}, nil
}

func eventsFrozen(dir string) (bool, error) {
	data, err := os.ReadFile(filepath.Join(dir, "cgroup.events"))
	if err != nil {
		return false, err
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if v, ok := strings.CutPrefix(line, "frozen "); ok {
			return strings.TrimSpace(v) == "1", nil
		}
	}
	return false, fmt.Errorf("%s has no frozen line", filepath.Join(dir, "cgroup.events"))
}

func writeCgroup(path, value string) error {
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = file.WriteString(value)
	return errors.Join(err, file.Close())
}
