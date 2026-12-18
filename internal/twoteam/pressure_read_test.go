package twoteam

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/sysstats"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
)

// The pressure files read a worker while someone else loads it, and judge
// what was read against the test lines of G13 and G15. They start no load
// and are no row of the suite: a run of them on a test's own folders shows
// that the reading and the arithmetic are right, never that a worker keeps
// the rule.

// cgroup is what one cgroup's files said at one instant.
type cgroup struct {
	// cpuUsec is cpu.stat's usage_usec, counted since the cgroup was made.
	cpuUsec uint64
	// memory is memory.current less the inactive file cache, as the memory
	// guard counts a team.
	memory uint64
	// frozen is cgroup.events' frozen.
	frozen bool
	// events is memory.events, each a count since the cgroup was made. It
	// always holds oom_kill.
	events map[string]uint64
}

// keyed reads a file of "name number" lines.
func keyed(path string) (map[string]uint64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := map[string]uint64{}
	for line := range strings.Lines(string(data)) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		if name == "" {
			continue
		}
		if out[name], err = strconv.ParseUint(value, 10, 64); err != nil {
			return nil, fmt.Errorf("%s: line %q: %w", path, strings.TrimSpace(line), err)
		}
	}
	return out, nil
}

// counter is one count of a keyed file. A file without it is an error: a
// count that was not read is never taken for zero.
func counter(path, name string) (uint64, error) {
	all, err := keyed(path)
	if err != nil {
		return 0, err
	}
	n, ok := all[name]
	if !ok {
		return 0, fmt.Errorf("%s has no %s", path, name)
	}
	return n, nil
}

func readCgroup(dir string) (c cgroup, err error) {
	if c.cpuUsec, err = counter(filepath.Join(dir, "cpu.stat"), "usage_usec"); err != nil {
		return c, err
	}
	if c.memory, err = sysstats.CgroupWorkingSet(dir); err != nil {
		return c, fmt.Errorf("%s: %w", dir, err)
	}
	frozen, err := counter(filepath.Join(dir, "cgroup.events"), "frozen")
	if err != nil {
		return c, err
	}
	c.frozen = frozen != 0
	if c.events, err = keyed(filepath.Join(dir, "memory.events")); err != nil {
		return c, err
	}
	if _, ok := c.events["oom_kill"]; !ok {
		return c, fmt.Errorf("%s has no oom_kill", filepath.Join(dir, "memory.events"))
	}
	return c, nil
}

// teamAt is a team's slice and the units in it at one instant.
type teamAt struct {
	slice cgroup
	// capBytes is the slice's memory.max, 0 for none.
	capBytes uint64
	units    map[string]cgroup
}

func readTeam(root string, key teamkey.Key) (teamAt, error) {
	dir, err := teamslice.Path(root, key)
	if err != nil {
		return teamAt{}, err
	}
	at := teamAt{units: map[string]cgroup{}}
	if at.slice, err = readCgroup(dir); err != nil {
		return at, err
	}
	limit, err := os.ReadFile(filepath.Join(dir, "memory.max"))
	if err != nil {
		return at, err
	}
	if v := strings.TrimSpace(string(limit)); v != "max" {
		if at.capBytes, err = strconv.ParseUint(v, 10, 64); err != nil {
			return at, fmt.Errorf("%s: memory.max: %w", dir, err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return at, err
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasSuffix(e.Name(), ".service") {
			continue
		}
		unit, err := readCgroup(filepath.Join(dir, e.Name()))
		// A unit that stopped since the folder was listed is not there.
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return at, err
		}
		at.units[e.Name()] = unit
	}
	return at, nil
}

// sample is one reading of the machine and both teams. at is the time
// since the run began, on the monotonic clock.
type sample struct {
	at          time.Duration
	machineUsec uint64
	a, b        teamAt
}

type readings []sample

// take reads the machine below root at at. A reading that is not later
// than the one before is refused, so no rate is drawn over a gap that is
// not there.
func (r *readings) take(at time.Duration, root string, a, b teamkey.Key) error {
	if n := len(*r); n > 0 && at <= (*r)[n-1].at {
		return fmt.Errorf("a reading at %s follows one at %s: the clock did not go on", at, (*r)[n-1].at)
	}
	s := sample{at: at}
	var err error
	if s.machineUsec, err = counter(filepath.Join(root, "cpu.stat"), "usage_usec"); err != nil {
		return err
	}
	if s.a, err = readTeam(root, a); err != nil {
		return fmt.Errorf("team A: %w", err)
	}
	if s.b, err = readTeam(root, b); err != nil {
		return fmt.Errorf("team B: %w", err)
	}
	*r = append(*r, s)
	return nil
}

// observe reads the machine every every until length has passed. It is the
// one place that waits on a clock, and only a run on a worker calls it.
func observe(ctx context.Context, root string, a, b teamkey.Key, every, length time.Duration) (readings, error) {
	began := time.Now()
	tick := time.NewTicker(every)
	defer tick.Stop()
	var r readings
	for {
		at := time.Since(began)
		if err := r.take(at, root, a, b); err != nil {
			return r, err
		}
		if at >= length {
			return r, nil
		}
		select {
		case <-ctx.Done():
			return r, ctx.Err()
		case <-tick.C:
		}
	}
}

// milliCores is the mean CPU a count of usec is over elapsed.
func milliCores(usec uint64, elapsed time.Duration) int64 {
	return int64(usec) * 1000 / elapsed.Microseconds()
}

// verdict is what a set of readings says of a rule's test line. The line
// is shown only with nothing against it and nothing lacking: a reading
// that is not there is never a pass.
type verdict struct {
	// read is the figures themselves, for the record of the run.
	read []string
	// against is each reading that breaks the line.
	against []string
	// lacking is each thing the line needs that was not read, or that the
	// load did not do.
	lacking []string
}

func (v verdict) shown() bool { return len(v.against) == 0 && len(v.lacking) == 0 }

func (v *verdict) readf(format string, args ...any) {
	v.read = append(v.read, fmt.Sprintf(format, args...))
}
func (v *verdict) againstf(format string, args ...any) {
	v.against = append(v.against, fmt.Sprintf(format, args...))
}
func (v *verdict) lackingf(format string, args ...any) {
	v.lacking = append(v.lacking, fmt.Sprintf(format, args...))
}

// cgroupTree is a folder laid out as a worker's cgroup tree, for the tests of
// the reading itself.
type cgroupTree struct {
	t   *testing.T
	dir string
}

func newTree(t *testing.T) cgroupTree {
	t.Helper()
	return cgroupTree{t, t.TempDir()}
}

func (m cgroupTree) write(dir, name, content string) {
	m.t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		m.t.Fatal(err)
	}
}

func (m cgroupTree) root(usec uint64) {
	m.write(m.dir, "cpu.stat", fmt.Sprintf("usage_usec %d\nuser_usec 0\n", usec))
}

func (m cgroupTree) cgroup(dir string, c cgroup) {
	m.write(dir, "cpu.stat", fmt.Sprintf("usage_usec %d\nuser_usec 0\nsystem_usec 0\n", c.cpuUsec))
	m.write(dir, "memory.current", fmt.Sprintf("%d\n", c.memory))
	m.write(dir, "memory.stat", "anon 0\ninactive_file 0\n")
	frozen := 0
	if c.frozen {
		frozen = 1
	}
	m.write(dir, "cgroup.events", fmt.Sprintf("populated 1\nfrozen %d\n", frozen))
	events := ""
	for _, name := range []string{"low", "high", "max", "oom", "oom_kill", "oom_group_kill"} {
		events += fmt.Sprintf("%s %d\n", name, c.events[name])
	}
	m.write(dir, "memory.events", events)
}

func (m cgroupTree) path(key teamkey.Key) string {
	m.t.Helper()
	dir, err := teamslice.Path(m.dir, key)
	if err != nil {
		m.t.Fatal(err)
	}
	return dir
}

// slice writes team key's slice with memory.max limit.
func (m cgroupTree) slice(key teamkey.Key, c cgroup, limit string) {
	m.cgroup(m.path(key), c)
	m.write(m.path(key), "memory.max", limit+"\n")
}

func (m cgroupTree) unit(key teamkey.Key, name string, c cgroup) {
	m.cgroup(filepath.Join(m.path(key), name), c)
}

func (m cgroupTree) remove(key teamkey.Key, name string) {
	m.t.Helper()
	if err := os.RemoveAll(filepath.Join(m.path(key), name)); err != nil {
		m.t.Fatal(err)
	}
}

func TestPressureReading(t *testing.T) {
	m := newTree(t)
	m.root(900)
	m.slice(teamA, cgroup{cpuUsec: 500, memory: 4096, events: map[string]uint64{"max": 3}}, "8192")
	m.unit(teamA, "a1.service", cgroup{cpuUsec: 400, memory: 1024, frozen: true})
	m.write(filepath.Join(m.path(teamA), "a1.service"), "memory.stat", "inactive_file 24\n")
	m.slice(teamB, cgroup{}, "max")
	// Only a unit is a session's: a folder of another kind is not read.
	m.cgroup(filepath.Join(m.path(teamB), "other.scope"), cgroup{})

	var r readings
	if err := r.take(time.Second, m.dir, teamA, teamB); err != nil {
		t.Fatal(err)
	}
	got := r[0]
	a1 := got.a.units["a1.service"]
	if got.machineUsec != 900 || got.a.slice.cpuUsec != 500 || got.a.slice.memory != 4096 || got.a.slice.events["max"] != 3 || got.a.capBytes != 8192 ||
		len(got.a.units) != 1 || a1.cpuUsec != 400 || a1.memory != 1000 || !a1.frozen || got.a.slice.frozen {
		t.Errorf("team A read as %+v", got.a)
	}
	if got.b.capBytes != 0 || len(got.b.units) != 0 {
		t.Errorf("team B, with no cap and no unit, read as %+v", got.b)
	}

	for _, at := range []time.Duration{time.Second, time.Second - 1} {
		if err := r.take(at, m.dir, teamA, teamB); err == nil || !strings.Contains(err.Error(), "the clock did not go on") {
			t.Errorf("a reading at %s after one at 1s: %v", at, err)
		}
	}

	// What is not there is an error, never a zero.
	unit := filepath.Join(m.path(teamA), "a1.service")
	for what, breakIt := range map[string]func(){
		"a cpu.stat with no usage":           func() { m.write(unit, "cpu.stat", "user_usec 5\n") },
		"a memory.events with no oom_kill":   func() { m.write(unit, "memory.events", "low 0\nhigh 0\nmax 0\noom 0\n") },
		"a count that is no number":          func() { m.write(unit, "memory.events", "oom many\n") },
		"a unit with no cgroup.events":       func() { m.write(unit, "cgroup.events", "populated 1\n") },
		"a slice with no memory.max":         func() { _ = os.Remove(filepath.Join(m.path(teamA), "memory.max")) },
		"a slice that is not there":          func() { _ = os.RemoveAll(m.path(teamB)) },
		"a machine with no count of its own": func() { _ = os.Remove(filepath.Join(m.dir, "cpu.stat")) },
	} {
		before := len(r)
		breakIt()
		if err := r.take(time.Minute, m.dir, teamA, teamB); err == nil || len(r) != before {
			t.Errorf("%s: read without an error, or kept: %v", what, err)
		}
		m.root(900)
		m.slice(teamA, cgroup{}, "max")
		m.unit(teamA, "a1.service", cgroup{})
		m.slice(teamB, cgroup{}, "max")
	}
	if err := r.take(time.Minute, m.dir, teamA, teamB); err != nil {
		t.Errorf("control: the machine put right again: %v", err)
	}

	// The loop reads at once, then until the length has passed, each time
	// later than the last by the clock that never goes back.
	seen, err := observe(t.Context(), m.dir, teamA, teamB, time.Millisecond, 3*time.Millisecond)
	if err != nil || len(seen) < 2 || seen[len(seen)-1].at < 3*time.Millisecond {
		t.Fatalf("%d readings: %v", len(seen), err)
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if seen, err := observe(ended, m.dir, teamA, teamB, time.Hour, time.Hour); !errors.Is(err, context.Canceled) || len(seen) != 1 {
		t.Errorf("a run that was ended: %d readings, %v", len(seen), err)
	}
}
