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
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/sysstats"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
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

	// mu guards holds, turns and every write of a slice's cgroup.freeze.
	mu    sync.Mutex
	holds map[teamkey.Key]*hold
	turns map[teamkey.Key]*turn
}

// turn is the right to change one team's slice, held by one Apply at a
// time from its reading of the slice until its settings are written.
type turn struct {
	taken chan struct{}
	// n is how many Apply calls hold or wait for it.
	n int
}

// hold is a slice kept frozen while Apply lowers its cap.
type hold struct {
	// n is how many Apply calls keep it.
	n int
	// thaw says the slice runs again after the last of them: no freeze
	// was asked for before the first, or a Thaw came since.
	thaw bool
}

func New(units Units) *Manager { return NewAt(units, cgroupRoot) }

// NewAt is New for a control group tree at root, for a test that drives
// the Manager on a tree of its own.
func NewAt(units Units, root string) *Manager {
	return &Manager{
		units: units, root: root, confirm: confirmLimit,
		holds: map[teamkey.Key]*hold{}, turns: map[teamkey.Key]*turn{},
	}
}

// Apply starts team key's slice if it is not there and sets it to shape.
// Every setting is written each time, so one left by an earlier shape does
// not stay.
//
// A memory cap under the one the slice has is set only while the slice is
// frozen, from before its memory is read until the cap is set, so the team
// cannot grow past a reading already taken. A freeze asked for by Freeze,
// or found on the slice, stays. When the slice does not read frozen in
// time the cap is not lowered and the error is ErrNotFrozen.
//
// Calls for one team take effect one after another, each on the slice as
// the one before left it; a call that waits for another ends with ctx.
// Calls for other teams, Freeze and Thaw do not wait.
func (m *Manager) Apply(ctx context.Context, key teamkey.Key, shape Shape) (err error) {
	name, err := Name(key)
	if err != nil {
		return err
	}
	properties, err := shape.properties()
	if err != nil {
		return err
	}
	if err = m.units.Start(ctx, name); err != nil {
		return err
	}
	done, err := m.takeTurn(ctx, key)
	if err != nil {
		return fmt.Errorf("team slice: wait to change %s: %w", name, err)
	}
	defer done()
	dir, _ := Path(m.root, key)
	lowers, first, err := lowersCap(dir, shape.MemoryMaxBytes)
	if err != nil {
		return fmt.Errorf("team slice: %w", err)
	}
	if lowers {
		if err = m.holdStill(key, dir); err != nil {
			return fmt.Errorf("team slice: hold %s to lower its cap: %w", name, err)
		}
		defer func() {
			if rerr := m.release(key, dir); rerr != nil {
				err = errors.Join(err, fmt.Errorf("team slice: thaw %s: %w", name, rerr))
			}
		}()
		wait, cancel := context.WithTimeout(ctx, m.confirm)
		defer cancel()
		if err := m.confirmed(wait, name, dir); err != nil {
			return err
		}
		held, err := readUint(filepath.Join(dir, "memory.current"))
		if errors.Is(err, fs.ErrNotExist) && first {
			// A slice whose memory is not counted yet may get its first
			// cap only when it says nothing is in it.
			var populated string
			if populated, err = event(dir, "populated"); err == nil && populated != "0" {
				err = fmt.Errorf("%s has no memory.current and does not read empty", name)
			}
		}
		if err != nil {
			return fmt.Errorf("team slice: cap of %s not set: %w", name, err)
		}
		if held > uint64(shape.MemoryMaxBytes) {
			return fmt.Errorf("%w: %s holds %d bytes, the cap asked for is %d", ErrOverCap, name, held, shape.MemoryMaxBytes)
		}
	}
	return m.units.SetProperties(ctx, name, properties...)
}

// takeTurn waits for team key's turn and returns what gives it back.
func (m *Manager) takeTurn(ctx context.Context, key teamkey.Key) (func(), error) {
	m.mu.Lock()
	t := m.turns[key]
	if t == nil {
		t = &turn{taken: make(chan struct{}, 1)}
		m.turns[key] = t
	}
	t.n++
	m.mu.Unlock()
	leave := func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if t.n--; t.n == 0 {
			delete(m.turns, key)
		}
	}
	select {
	case t.taken <- struct{}{}:
		return func() { <-t.taken; leave() }, nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
}

// lowersCap reports whether limit is a memory cap under the one the slice
// at dir has now, and whether it is the first cap of a slice with none.
func lowersCap(dir string, limit int64) (lowers, first bool, err error) {
	if limit <= 0 {
		return false, false, nil
	}
	path := filepath.Join(dir, "memory.max")
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return true, true, nil
	}
	if err != nil {
		return false, false, err
	}
	now := strings.TrimSpace(string(data))
	if now == "max" {
		return true, true, nil
	}
	n, err := strconv.ParseUint(now, 10, 64)
	if err != nil {
		return false, false, fmt.Errorf("parse %s: %w", path, err)
	}
	return n > uint64(limit), false, nil
}

// holdStill asks for the freeze of the slice at dir until release.
func (m *Manager) holdStill(key teamkey.Key, dir string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	path := filepath.Join(dir, "cgroup.freeze")
	h := m.holds[key]
	if h == nil {
		asked, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		h = &hold{thaw: strings.TrimSpace(string(asked)) != "1"}
	}
	if err := writeCgroup(path, "1"); err != nil {
		return err
	}
	h.n++
	m.holds[key] = h
	return nil
}

func (m *Manager) release(key teamkey.Key, dir string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	h := m.holds[key]
	if h.n--; h.n > 0 {
		return nil
	}
	delete(m.holds, key)
	if !h.thaw {
		return nil
	}
	return writeCgroup(filepath.Join(dir, "cgroup.freeze"), "0")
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
// slice does not read frozen in time, counted from the call, the error is
// ErrNotFrozen. When the start fails the freeze of a slice that is there
// is asked for all the same, and the error holds the start's.
func (m *Manager) Freeze(ctx context.Context, key teamkey.Key) error {
	name, err := Name(key)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, m.confirm)
	defer cancel()
	dir, _ := Path(m.root, key)
	// Freezing a slice that is there needs no systemd, so a start that
	// failed or ran out of time does not stop the freeze being asked for.
	started := m.units.Start(ctx, name)
	if err := m.setFreeze(key, dir, "1"); err != nil {
		if started != nil && errors.Is(err, fs.ErrNotExist) {
			return started
		}
		return errors.Join(started, fmt.Errorf("team slice: freeze %s: %w", name, err))
	}
	if err := m.confirmed(ctx, name, dir); err != nil {
		return errors.Join(err, started)
	}
	return started
}

// confirmed waits until the slice at dir reads frozen. A slice that reads
// frozen only once ctx has ended is not confirmed.
func (m *Manager) confirmed(ctx context.Context, name, dir string) error {
	tick := time.NewTicker(m.confirm / 100)
	defer tick.Stop()
	for {
		if ctx.Err() != nil {
			return fmt.Errorf("%w: %s: %w", ErrNotFrozen, name, ctx.Err())
		}
		ok, err := frozen(dir)
		if err != nil {
			return fmt.Errorf("team slice: freeze %s: %w", name, err)
		}
		if ok {
			// A reading that took past the limit is no confirmation.
			if ctx.Err() != nil {
				continue
			}
			return nil
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

// Thaw lifts this slice's own freeze. A freeze of a slice above it is
// another file and stays. A slice that is not there has nothing to thaw.
// While Apply lowers the slice's cap the freeze is lifted when that ends.
func (m *Manager) Thaw(key teamkey.Key) error {
	dir, err := Path(m.root, key)
	if err != nil {
		return err
	}
	if err := m.setFreeze(key, dir, "0"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("team slice: thaw %s: %w", filepath.Base(dir), err)
	}
	return nil
}

func (m *Manager) setFreeze(key teamkey.Key, dir, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if h := m.holds[key]; h != nil {
		h.thaw = value == "0"
		if h.thaw {
			return nil
		}
	}
	return writeCgroup(filepath.Join(dir, "cgroup.freeze"), value)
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
	stopped, err := frozen(dir)
	if err != nil {
		return State{}, fmt.Errorf("team slice: %w", err)
	}
	return State{Exists: true, Held: strings.TrimSpace(string(held)) == "1", Frozen: stopped}, nil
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

// frozen reports whether every process in the slice at dir is stopped: the
// slice reads frozen, or its own freeze is asked for and each unit in it
// reads frozen. After a frozen unit of a held slice ends, the slice itself
// can read not frozen while nothing in it runs. A slice with no unit, or
// with one whose state cannot be read, is not confirmed that way.
func frozen(dir string) (bool, error) {
	ok, err := eventsFrozen(dir)
	if err != nil || ok {
		return ok, err
	}
	asked, err := os.ReadFile(filepath.Join(dir, "cgroup.freeze"))
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(string(asked)) != "1" {
		return false, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	units := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if ok, err := eventsFrozen(filepath.Join(dir, e.Name())); err != nil || !ok {
			return false, nil
		}
		units++
	}
	return units > 0, nil
}

func eventsFrozen(dir string) (bool, error) {
	v, err := event(dir, "frozen")
	return v == "1", err
}

// event is the value of one line of the cgroup.events of the slice at dir.
func event(dir, name string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, "cgroup.events"))
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if v, ok := strings.CutPrefix(line, name+" "); ok {
			return strings.TrimSpace(v), nil
		}
	}
	return "", fmt.Errorf("%s has no %s line", filepath.Join(dir, "cgroup.events"), name)
}

func writeCgroup(path, value string) error {
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = file.WriteString(value)
	return errors.Join(err, file.Close())
}
