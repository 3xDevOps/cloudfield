package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"os"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostproc"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// HomeLock is one lock on a file in a member's home that a session's
// processes, or the member's environment terminal's, hold. Run is empty
// for the terminal. State is described at protocol.HomeLock, empty for a
// session that ended during the lookup.
type HomeLock struct {
	hostproc.Lock
	Run   domain.RunID
	State string
}

type lockHolder struct {
	cid runtime.ID
	run domain.RunID
	vm  bool
}

// HomeLockHolders names the holders of the locks on f, an open file in
// member's home, among every live session and member's environment
// terminal, by the cgroup the holding process runs in (hostproc.Find).
// Locks whose holder it cannot name, such as those of another member's
// terminal or of a session whose cgroup the runtime cannot name, come back
// as unknown. A session's state is read after the locks.
func (s *Scheduler) HomeLockHolders(ctx context.Context, member domain.MemberID, f *os.File) ([]HomeLock, []hostproc.Lock, error) {
	target, err := hostproc.NewTarget(procRoot, f)
	if err != nil {
		return nil, nil, err
	}
	cgroups, ok := s.cfg.Runtime.(runtime.CgroupRuntime)
	if !ok {
		return nil, nil, errors.New("scheduler: home locks: the runtime cannot name a session's cgroup")
	}
	name := cgroups.Cgroups(ctx)
	pids, _ := s.cfg.Runtime.(runtime.InitPIDRuntime)
	var holders []lockHolder
	var candidates []hostproc.Candidate
	for _, h := range s.lockHolders(member) {
		cgroup, cgroupErr := name(h.cid)
		if cgroupErr != nil {
			slog.Warn("scheduler: home locks: name a holder's cgroup", "run", h.run, "container", h.cid, "error", cgroupErr)
			continue
		}
		c := hostproc.Candidate{Cgroup: cgroup}
		if _, h.vm = s.saver(h.cid); h.vm && pids != nil {
			cid := h.cid
			c.Monitor = func() (int, error) { return pids.InitPID(ctx, cid) }
		}
		holders = append(holders, h)
		candidates = append(candidates, c)
	}
	found, err := target.Find(ctx, candidates)
	if err != nil {
		return nil, nil, err
	}
	var out []HomeLock
	var frozen map[runtime.ID]bool
	for i, h := range holders {
		if len(found.Held[i]) == 0 {
			continue
		}
		if vms, ok := s.cfg.Runtime.(runtime.FreezeRuntime); ok && h.vm && frozen == nil {
			frozen = map[runtime.ID]bool{}
			for _, id := range vms.Frozen() {
				frozen[id] = true
			}
		}
		state := s.lockState(h, frozen[h.cid])
		for _, l := range found.Held[i] {
			out = append(out, HomeLock{Lock: l, Run: h.run, State: state})
		}
	}
	return out, found.Unknown, nil
}

// lockHolders are the containers of every live session and member's
// environment terminal.
func (s *Scheduler) lockHolders(member domain.MemberID) []lockHolder {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []lockHolder
	for _, e := range s.runs {
		if e.containerID != "" {
			out = append(out, lockHolder{cid: e.containerID, run: e.runID})
		}
	}
	if t := s.terminals[member]; t != nil && t.containerID != "" {
		out = append(out, lockHolder{cid: t.containerID})
	}
	return out
}

// lockState is h's state now, by the predicates Sleep and Paused use;
// empty for a session no longer supervised.
func (s *Scheduler) lockState(h lockHolder, frozen bool) string {
	if h.run == "" {
		return "running"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.runs[h.run]
	switch {
	case e == nil || e.containerID != h.cid:
		return ""
	case e.status.Terminal():
		// Closed, whether or not its sandbox still runs.
	case e.frozenSave:
		return "saving"
	case frozen:
		return "frozen"
	case e.asleep():
		return "asleep"
	case e.pausedAwake():
		return "paused"
	}
	return string(e.status)
}
