package scheduler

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
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/hostproc"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// oomWatcher tracks each live container's cgroup v2 oom_kill counter. The
// first reading is the baseline, as is zero for a container in created; a
// later increase is reported, and killedAt keeps when one came with the
// session at its own limit.
type oomWatcher struct {
	mu        sync.Mutex
	checked   bool
	enabled   bool
	cgroup    string
	proc      string
	paths     map[runtime.ID]string
	kills     map[runtime.ID]uint64
	limitHits map[runtime.ID]uint64
	killedAt  map[runtime.ID]time.Time
	created   map[runtime.ID]time.Time
}

// memoryStats counts in oomKills the kills by any OOM killer, the host's
// included, and in limitHits the times the session ran out at its own limit.
type memoryStats struct {
	oomKills  uint64
	limitHits uint64
	peak      uint64
	max       uint64
}

func (w *oomWatcher) enable() bool {
	if !w.checked {
		w.checked = true
		w.cgroup, w.proc = "/sys/fs/cgroup", "/proc"
		_, err := os.Stat(filepath.Join(w.cgroup, "cgroup.controllers"))
		w.enabled = err == nil
		w.paths = map[runtime.ID]string{}
		w.kills = map[runtime.ID]uint64{}
		w.limitHits = map[runtime.ID]uint64{}
		w.killedAt = map[runtime.ID]time.Time{}
		w.created = map[runtime.ID]time.Time{}
	}
	return w.enabled
}

// oomProbeTimeout bounds one container's Docker lookup so a stalled reply
// cannot block the sweep loop.
const oomProbeTimeout = 5 * time.Second

type oomTarget struct {
	container runtime.ID
	workspace domain.WorkspaceID
	run       domain.RunID
}

// watchCreated starts a container this server just created at no kills, so
// one before the first sweep is told too; created holds it until its first
// reading. A container found after a restart keeps its first reading as the
// baseline: a kill the server did not see before it stopped is not told.
func (s *Scheduler) watchCreated(id runtime.ID) {
	if !s.cfg.LimitNotices {
		return
	}
	s.oom.mu.Lock()
	defer s.oom.mu.Unlock()
	if s.oom.enable() {
		s.oom.kills[id], s.oom.limitHits[id], s.oom.created[id] = 0, 0, time.Now()
	}
}

func (s *Scheduler) checkOOMKills(ctx context.Context) {
	began := time.Now()
	s.mu.Lock()
	var targets []oomTarget
	for _, e := range s.runs {
		if !e.finalizing && e.containerID != "" {
			targets = append(targets, oomTarget{e.containerID, e.workspaceID, e.runID})
		}
	}
	s.mu.Unlock()

	seen := map[runtime.ID]bool{}
	for _, t := range targets {
		seen[t.container] = true
		s.checkOOMKill(ctx, t)
	}
	s.oom.mu.Lock()
	defer s.oom.mu.Unlock()
	for id := range s.oom.kills {
		// A container created during this sweep was not among its targets.
		if !seen[id] && !s.oom.created[id].After(began) {
			s.oom.forget(id)
		}
	}
}

// checkOOMKill reads t's counter, notes an increase on its timeline, tells
// the session's agent of kills at the session's own limit (tellLimit), and
// returns that limit, 0 for none, with when it last saw an increase that
// came with the session at it. A read that fails on a container that still
// exists keeps the baseline, so the next one still reports the kill.
func (s *Scheduler) checkOOMKill(ctx context.Context, t oomTarget) (limit uint64, killedAt time.Time) {
	limit, killedAt, kills := s.readOOMKill(ctx, t)
	if kills > 0 && limit > 0 {
		s.tellLimit(ctx, t.workspace, t.run, store.LimitMemory, int64(limit), int64(kills))
	}
	return limit, killedAt
}

// readOOMKill is checkOOMKill's reading: kills counts the processes killed
// since the last one with the session at its limit. It holds the watcher
// for one probe at most, so the sweep never keeps an agent's restart waiting
// for longer.
func (s *Scheduler) readOOMKill(ctx context.Context, t oomTarget) (limit uint64, killedAt time.Time, kills uint64) {
	pids, ok := s.cfg.Runtime.(runtime.InitPIDRuntime)
	s.oom.mu.Lock()
	defer s.oom.mu.Unlock()
	if !ok || !s.oom.enable() {
		return 0, time.Time{}, 0
	}
	probeCtx, cancel := context.WithTimeout(ctx, oomProbeTimeout)
	stats, err := s.oom.read(probeCtx, pids, t.container)
	cancel()
	if err != nil {
		// A container created and not yet started has no counter to read.
		_, starting := s.oom.created[t.container]
		switch {
		case errors.Is(err, runtime.ErrNotFound), errors.Is(err, fs.ErrNotExist) && !starting:
			s.oom.forget(t.container)
		case !errors.Is(err, fs.ErrNotExist):
			slog.Warn("scheduler: read container memory events", "run", t.run, "container", t.container, "error", err)
		}
		return 0, time.Time{}, 0
	}
	delete(s.oom.created, t.container)
	prev, known := s.oom.kills[t.container]
	atLimit := stats.limitHits > s.oom.limitHits[t.container]
	s.oom.kills[t.container], s.oom.limitHits[t.container] = stats.oomKills, stats.limitHits
	if known && stats.oomKills > prev {
		if atLimit {
			s.oom.killedAt[t.container] = time.Now()
			kills = stats.oomKills - prev
		}
		s.publishTimeline(ctx, t.workspace, t.run, "", events.TimelineNote, oomMessage(stats))
	}
	return stats.max, s.oom.killedAt[t.container], kills
}

// oomKillWindow bounds how long a recent memory kill is useful context
// for an agent exit. The counter alone cannot identify the victim.
const oomKillWindow = 2 * time.Minute

func (w *oomWatcher) forget(id runtime.ID) {
	delete(w.paths, id)
	delete(w.kills, id)
	delete(w.limitHits, id)
	delete(w.killedAt, id)
	delete(w.created, id)
}

func (w *oomWatcher) read(ctx context.Context, pids runtime.InitPIDRuntime, id runtime.ID) (memoryStats, error) {
	if guest, ok := pids.(runtime.MemoryEventsRuntime); ok {
		events, own, err := guest.MemoryEvents(ctx, id)
		if own {
			// A guest's kernel kills only at the session's own limit.
			return memoryStats{oomKills: events.OOMKills, limitHits: events.OOMKills, max: events.LimitBytes}, err
		}
	}
	path, ok := w.paths[id]
	if !ok {
		pid, err := pids.InitPID(ctx, id)
		if err != nil {
			return memoryStats{}, err
		}
		if pid <= 0 {
			return memoryStats{}, fmt.Errorf("container %q is not running: %w", id, fs.ErrNotExist)
		}
		if path, err = hostproc.Cgroup(w.proc, pid); err != nil {
			return memoryStats{}, err
		}
		w.paths[id] = path
	}
	return readMemoryStats(filepath.Join(w.cgroup, path))
}

// readMemoryStats reads memory.events, and memory.peak and memory.max when
// the kernel provides them. A max of "max" (unlimited) reads as 0.
func readMemoryStats(dir string) (memoryStats, error) {
	var st memoryStats
	data, err := os.ReadFile(filepath.Join(dir, "memory.events"))
	if err != nil {
		return st, err
	}
	found := false
	for line := range strings.SplitSeq(string(data), "\n") {
		if v, ok := strings.CutPrefix(line, "oom_kill "); ok {
			if st.oomKills, err = strconv.ParseUint(strings.TrimSpace(v), 10, 64); err != nil {
				return st, fmt.Errorf("parse oom_kill in %s: %w", dir, err)
			}
			found = true
		}
		if v, ok := strings.CutPrefix(line, "oom "); ok {
			if st.limitHits, err = strconv.ParseUint(strings.TrimSpace(v), 10, 64); err != nil {
				return st, fmt.Errorf("parse oom in %s: %w", dir, err)
			}
		}
	}
	if !found {
		return st, fmt.Errorf("%s/memory.events has no oom_kill field", dir)
	}
	st.peak = readUint(filepath.Join(dir, "memory.peak"))
	st.max = readUint(filepath.Join(dir, "memory.max"))
	return st, nil
}

func readUint(path string) uint64 {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0
	}
	return v
}

func oomMessage(st memoryStats) string {
	msg := "Out of memory: the kernel killed a process in this session"
	if st.max > 0 {
		msg += " at its " + formatGiB(st.max) + " memory limit"
	}
	if st.peak > 0 {
		msg += " (peak " + formatGiB(st.peak) + ")"
	}
	return msg
}

func formatGiB(b uint64) string {
	return fmt.Sprintf("%.1f GiB", float64(b)/(1<<30))
}
