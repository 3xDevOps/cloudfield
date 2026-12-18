package scheduler

import (
	"context"
	"log/slog"
	"strconv"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// TerminalWaits says whether a session waits on the exit of a terminal
// whose command still runs. Satisfied by *watch.Service, when it is the
// scheduler's RunWaits.
type TerminalWaits interface {
	HoldsAwake(ctx context.Context, run domain.RunID) (bool, error)
}

// terminalWaitLive reports whether run waits on a terminal's exit. A read
// that fails counts as waiting. It reads the store: never call it with s.mu
// held.
func (s *Scheduler) terminalWaitLive(ctx context.Context, run domain.RunID) bool {
	s.mu.Lock()
	waits, ok := s.waits.(TerminalWaits)
	s.mu.Unlock()
	if !ok {
		return false
	}
	live, err := waits.HoldsAwake(ctx, run)
	if err != nil {
		slog.Warn("scheduler: read whether a session waits on a terminal; taken as waiting", "run", run, "error", err)
		return true
	}
	return live
}

func cpuLimitHeldBackNotice(limit int64) func(string) string {
	return func(cli string) string {
		return "Held: while this session waited on its terminal, its team was at its " + strconv.FormatFloat(float64(limit)/1000, 'f', -1, 64) +
			" vCPUs for " + strconv.Itoa(int(cpuHeldBeforeTold.Minutes())) + " minutes on end. Nothing failed: commands ran slower.\n" +
			"Next: " + cli + " size"
	}
}

// TellHeldBack writes run's agent the notices of vCPU limits that were held
// back while it waited on a terminal's exit, once that wait is over. Call
// it when one of run's waits changes.
func (s *Scheduler) TellHeldBack(ctx context.Context, run domain.RunID) {
	if !s.cfg.LimitNotices || s.terminalWaitLive(ctx, run) {
		return
	}
	episodes, err := s.cfg.Store.ListLimitEpisodes(ctx, run)
	if err != nil {
		slog.Warn("scheduler: read a session's limit episodes", "run", run, "error", err)
		return
	}
	for _, ep := range episodes {
		if ep.Kind != store.LimitCPU || ep.NoticeID != "" {
			continue
		}
		s.held.mu.Lock()
		hold, held := s.held.runs[run]
		s.held.mu.Unlock()
		notice := cpuLimitHeldBackNotice(ep.Limit)
		// The same words CPUHeld writes for a hold that still stands, so the
		// two write one message between them.
		if held && hold.limit == ep.Limit && hold.counted {
			notice = cpuLimitNotice(ep.Limit)
		}
		s.sendLimitNotice(ctx, run, ep.Kind, ep.Limit, notice)
	}
}
