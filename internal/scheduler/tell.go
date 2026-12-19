package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// launchSize names the size every session's sandbox is created at.
const launchSize = "base"

// cpuHeldBeforeTold is how long a session is held at a vCPU limit on end
// before its agent is told.
const cpuHeldBeforeTold = 10 * time.Minute

// cpuHolds is when each session's present hold at a vCPU limit began.
type cpuHolds struct {
	mu   sync.Mutex
	runs map[domain.RunID]cpuHold
}

type cpuHold struct {
	limit int64
	since time.Time
	// counted marks a hold already recorded as an episode.
	counted bool
}

// tellLimit records count hits of run at limit and, until a notice for
// that limit is in its inbox, writes its agent one that starts no turn. With
// LimitNotices off it does nothing; with conflict coordination off the hits
// are recorded and the agent is not told.
func (s *Scheduler) tellLimit(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, kind store.LimitKind, limit, count int64) {
	if !s.cfg.LimitNotices {
		return
	}
	ep, err := s.cfg.Store.RecordLimitEpisode(ctx, store.LimitEpisode{
		RunID: run, WorkspaceID: workspace, Kind: kind, Limit: limit, Count: count, LastAt: s.cfg.Now(),
	})
	if err != nil {
		slog.Warn("scheduler: record a session's limit episode", "run", run, "kind", kind, "error", err)
		return
	}
	if ep.NoticeID == "" {
		s.tellEpisode(ctx, *ep)
	}
}

// tellEpisode writes the notice of ep, which has none. The message's key is
// the episode's, so a notice whose record failed is found, not sent twice.
// A vCPU limit's notice is held back while the session waits on a
// terminal's exit; TellHeldBack and retellLimits write it once that wait is
// over, in the past tense when the hold is over too.
func (s *Scheduler) tellEpisode(ctx context.Context, ep store.LimitEpisode) {
	if ep.Kind == store.LimitCPU && s.terminalWaitLive(ctx, ep.RunID) {
		return
	}
	c, err := s.RequireCoordination()
	inbox, ok := c.(interface {
		NotifyQuiet(ctx context.Context, run domain.RunID, body, key string) (string, error)
	})
	if err != nil || !ok {
		return
	}
	notice := memoryLimitNotice
	if ep.Kind == store.LimitMemory && s.hasLargerSize(ctx, ep.RunID, ep.Limit) {
		notice = memoryLimitSizeNotice
	}
	if ep.Kind == store.LimitCPU {
		notice = cpuLimitNotice
		s.held.mu.Lock()
		hold, held := s.held.runs[ep.RunID]
		s.held.mu.Unlock()
		if !held || hold.limit != ep.Limit {
			notice = cpuLimitEndedNotice
		}
	}
	id, err := inbox.NotifyQuiet(ctx, ep.RunID, notice(ep.Limit, s.RunCLI(ctx, ep.RunID)), fmt.Sprintf("limit:%s:%d", ep.Kind, ep.Limit))
	if err == nil && id != "" {
		err = s.cfg.Store.SetLimitEpisodeNotice(ctx, ep.RunID, ep.Kind, ep.Limit, id)
	}
	if err != nil {
		slog.Warn("scheduler: tell a session's agent of a limit", "run", ep.RunID, "kind", ep.Kind, "error", err)
	}
}

// retellLimits writes the notices that could not be written when their
// limit was hit, as with the session's inbox full, for the sessions that
// still run. It adds no hit.
func (s *Scheduler) retellLimits(ctx context.Context) {
	if !s.cfg.LimitNotices {
		return
	}
	untold, err := s.cfg.Store.ListUntoldLimitEpisodes(ctx)
	if err != nil {
		slog.Warn("scheduler: list untold limit episodes", "error", err)
		return
	}
	for _, ep := range untold {
		s.mu.Lock()
		entry := s.runs[ep.RunID]
		live := entry != nil && !entry.finalizing
		s.mu.Unlock()
		if live {
			s.tellEpisode(ctx, ep)
		}
	}
}

func memoryLimitNotice(limit int64, cli string) string {
	return "Out of memory: the kernel killed a process in this session at its " + formatGiB(uint64(limit)) + " memory limit. " +
		"Check what still runs: it may have been a command, a terminal's job or a nested container. " +
		"This server has no larger size for a running session: use less memory at once, or ask a person, since an admin can raise the limit of new sessions.\n" +
		"Next: " + cli + " size"
}

func memoryLimitSizeNotice(limit int64, cli string) string {
	return "Out of memory: the kernel killed a process in this session at its " + formatGiB(uint64(limit)) + " memory limit. " +
		"Check what still runs: it may have been a command, a terminal's job or a nested container. " +
		"Use less memory at once, or ask for a size with more: the change restarts this session's sandbox, which stops what runs in it.\n" +
		"Next: " + cli + " size"
}

// hasLargerSize reports whether run's session may restart at a size with
// more memory than limit.
func (s *Scheduler) hasLargerSize(ctx context.Context, run domain.RunID, limit int64) bool {
	if len(s.cfg.Sizes) == 0 {
		return false
	}
	row, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return false
	}
	s.mu.Lock()
	var cid runtime.ID
	if entry := s.runs[run]; entry != nil {
		cid = entry.containerID
	}
	s.mu.Unlock()
	sizes, _, err := s.runSizes(ctx, row, cid)
	return err == nil && sizes[len(sizes)-1].MemoryBytes > limit
}

func cpuLimitNotice(limit int64, cli string) string {
	return "Held: this session's team is at its " + strconv.FormatFloat(float64(limit)/1000, 'f', -1, 64) + " vCPUs, and has been for " +
		strconv.Itoa(int(cpuHeldBeforeTold.Minutes())) + " minutes. Nothing failed: commands run slower until the team uses less CPU.\n" +
		"Next: " + cli + " size"
}

func cpuLimitEndedNotice(limit int64, cli string) string {
	return "Held: this session's team was at its " + strconv.FormatFloat(float64(limit)/1000, 'f', -1, 64) + " vCPUs for " +
		strconv.Itoa(int(cpuHeldBeforeTold.Minutes())) + " minutes on end. Nothing failed: commands ran slower until the team used less CPU.\n" +
		"Next: " + cli + " size"
}

// CPUHeld takes one sample of whether run is held at a limit of vcpus: its
// CPU use is capped there. A session held for cpuHeldBeforeTold on end has
// that recorded as a limit episode, once per hold, and its agent told once
// per limit. A server restart starts the count again.
func (s *Scheduler) CPUHeld(ctx context.Context, run domain.RunID, vcpus float64, held bool) {
	limit := int64(math.Round(vcpus * 1000))
	s.mu.Lock()
	entry := s.runs[run]
	s.mu.Unlock()
	now := s.cfg.Now()
	s.held.mu.Lock()
	hold, known := s.held.runs[run]
	switch {
	case entry == nil || !held || limit <= 0:
		delete(s.held.runs, run)
		s.held.mu.Unlock()
		return
	case !known || hold.limit != limit:
		hold = cpuHold{limit: limit, since: now}
	}
	due := !hold.counted && now.Sub(hold.since) >= cpuHeldBeforeTold
	hold.counted = hold.counted || due
	if s.held.runs == nil {
		s.held.runs = map[domain.RunID]cpuHold{}
	}
	s.held.runs[run] = hold
	s.held.mu.Unlock()
	if due {
		s.tellLimit(ctx, entry.workspaceID, run, store.LimitCPU, limit, 1)
	}
}

// RunSize answers run.size: run's size, the sizes this server has and the
// limits run ran into. Every session has the launch size, whose ceilings
// are those a sandbox of run is created with now.
func (s *Scheduler) RunSize(ctx context.Context, run domain.RunID) (protocol.RunSizeResult, error) {
	if !s.cfg.LimitNotices {
		return protocol.RunSizeResult{}, &protocol.Error{Code: protocol.CodeUnavailable, Message: "limit notices are off on this server (limit-notices)"}
	}
	row, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return protocol.RunSizeResult{}, fmt.Errorf("scheduler: size of %s: %w", run, err)
	}
	s.mu.Lock()
	var cid runtime.ID
	if entry := s.runs[run]; entry != nil {
		cid = entry.containerID
	}
	s.mu.Unlock()
	sizes, current, err := s.runSizes(ctx, row, cid)
	if err != nil {
		return protocol.RunSizeResult{}, err
	}
	episodes, err := s.cfg.Store.ListLimitEpisodes(ctx, run)
	if err != nil {
		return protocol.RunSizeResult{}, fmt.Errorf("scheduler: size of %s: %w", run, err)
	}
	out := protocol.RunSizeResult{
		Size:     current,
		Sizes:    sizes,
		Episodes: make([]protocol.RunLimitEpisode, len(episodes)),
	}
	at := sizeRank(sizes, current)
	killed := slices.ContainsFunc(episodes, func(ep store.LimitEpisode) bool {
		return ep.Kind == store.LimitMemory && ep.Limit == sizes[at].MemoryBytes
	})
	if limits, resizes := s.resizable(cid); resizes && killed && at < len(sizes)-1 {
		room, _, roomErr := s.sizeRoom(ctx, cid, limits.HostMemory(sizes[at].MemoryBytes))
		if roomErr != nil {
			return protocol.RunSizeResult{}, roomErr
		}
		for _, size := range sizes[at+1:] {
			if limits.HostMemory(size.MemoryBytes)-limits.HostMemory(sizes[at].MemoryBytes) <= room {
				out.Fits = size.Name
			}
		}
	}
	for i, ep := range episodes {
		out.Episodes[i] = protocol.RunLimitEpisode{
			Kind: string(ep.Kind), Limit: ep.Limit, Count: ep.Count, Told: ep.NoticeID != "",
			FirstAt: ep.FirstAt.UTC().Format(time.RFC3339), LastAt: ep.LastAt.UTC().Format(time.RFC3339),
		}
	}
	return out, nil
}
