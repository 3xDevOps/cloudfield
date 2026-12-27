package children

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// Related reports whether a and b are parent and child, either way. Such
// runs may always message each other.
func (s *Service) Related(ctx context.Context, a, b domain.RunID) (bool, error) {
	for _, pair := range [][2]domain.RunID{{a, b}, {b, a}} {
		c, err := s.cfg.Store.GetChild(ctx, pair[0])
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return false, err
		}
		if c.ParentRunID == pair[1] && !c.Detached {
			return true, nil
		}
	}
	return false, nil
}

// Lineage is run's parent and its children that have a run, the peers it
// may always message.
func (s *Service) Lineage(ctx context.Context, run domain.RunID) ([]domain.RunID, error) {
	var out []domain.RunID
	if c, err := s.cfg.Store.GetChild(ctx, run); err == nil && !c.Detached {
		out = append(out, c.ParentRunID)
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	kids, err := s.cfg.Store.ListChildren(ctx, run)
	if err != nil {
		return nil, err
	}
	for _, c := range kids {
		if c.State == domain.ChildStarted && !c.Detached {
			out = append(out, c.RunID)
		}
	}
	return out, nil
}

// Unfinished counts run's attached subsessions that still owe it a report.
func (s *Service) Unfinished(ctx context.Context, run domain.RunID) (int, error) {
	n, _, err := s.cfg.Store.UnfinishedChildren(ctx, run, time.Time{})
	return n, err
}

// ReportRecipient is the parent an attached child's reports go to, or
// nothing.
func (s *Service) ReportRecipient(ctx context.Context, run domain.RunID) (domain.RunID, error) {
	c, err := s.cfg.Store.GetChild(ctx, run)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if c.Detached {
		return "", nil
	}
	return c.ParentRunID, nil
}

// ValidateReport refuses success while the run has an attached child that
// has not ended, so no session sits in Finished: review with a live
// subsession. Every other outcome is allowed.
func (s *Service) ValidateReport(ctx context.Context, run domain.RunID, outcome store.CoordOutcome) error {
	if outcome != store.CoordOutcomeSuccess {
		return nil
	}
	open, err := s.cfg.Store.OpenChildren(ctx, run)
	if err != nil {
		return err
	}
	if len(open) == 0 {
		return nil
	}
	cli := s.cfg.Runs.RunCLI(ctx, run)
	ids := make([]string, len(open))
	working := ""
	for i, c := range open {
		ids[i] = string(c.RunID)
		if c.Unfinished {
			ids[i] += " (still working)"
			working = " Wait for the report of one still working, inside your turn or by reporting waiting --for agents."
		}
	}
	return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
		"coord.report: success is refused while subsessions are open: %s.%s Collect each with %s subsession fetch --run-id <id>, then end it with %s subsession cancel --run-id <id>; or report another outcome: waiting, answered, needs-input, blocked or failure",
		strings.Join(ids, ", "), working, cli, cli)}
}

// NeedsInput tells an attached child's parent what the child asked its
// owner.
func (s *Service) NeedsInput(ctx context.Context, run domain.RunID, question string) {
	parent, err := s.ReportRecipient(ctx, run)
	if err != nil || parent == "" {
		return
	}
	_ = s.notify(ctx, run, parent, "Subsession "+string(run)+" asks its owner: "+question+
		"\nIf you can answer within its task, reply with "+s.cfg.Runs.RunCLI(ctx, parent)+" send --to "+string(run)+".", "child-needs-input:"+string(run)+":"+digest(question))
}

func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}
