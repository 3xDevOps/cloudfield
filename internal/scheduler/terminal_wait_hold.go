package scheduler

import (
	"context"
	"log/slog"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// TerminalWaits says whether a session waits on the exit of a terminal
// whose command still runs. Satisfied by *watch.Service, when it is the
// scheduler's RunWaits.
type TerminalWaits interface {
	HoldsAwake(ctx context.Context, run domain.RunID) (bool, error)
}

// terminalWaitHolds is what keeps a session awake, and its sandbox from
// release, while it waits on a terminal's exit.
const terminalWaitHolds = "a wait on a terminal's exit"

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
		if ep.Kind == store.LimitCPU && ep.NoticeID == "" {
			s.tellEpisode(ctx, ep)
		}
	}
}
