package sshd

import (
	"cmp"
	"context"
	"errors"
	"log/slog"

	"golang.org/x/sync/errgroup"

	"github.com/3xDevOps/cloudfield/internal/contain"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// closingChild is what closing one subsession with its parent would affect:
// its own warnings, and the sessions that wait for it.
type closingChild struct {
	warnings []protocol.CloseWarning
	waiters  []domain.RunID
}

// prRefreshedKey holds what is closed once the pull requests of a check's
// subsessions were read again; one recorded as open is read after that.
type prRefreshedKey struct{}

// closingChildren checks ids, the subsessions that close with root, side by
// side and answers in their order: nothing for one with no record yet, or
// one that actor does not reach. It puts each run it read in known.
func (s *Server) closingChildren(ctx context.Context, actor permissions.Actor, root *domain.Run, known map[domain.RunID]*domain.Run, ids []domain.RunID, ask closeAsk, slots closeSlots) ([]closingChild, error) {
	runs := make([]*domain.Run, len(ids))
	var reads errgroup.Group
	reads.SetLimit(closeChecksAtOnce)
	for i, id := range ids {
		reads.Go(func() error {
			slots.take()
			defer slots.free()
			run, err := s.cfg.Store.GetRun(ctx, id)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
			runs[i] = run
			return nil
		})
	}
	if err := reads.Wait(); err != nil {
		return nil, err
	}
	for i, id := range ids {
		known[id] = runs[i]
	}
	children := make([]closingChild, len(ids))
	var checks errgroup.Group
	checks.SetLimit(closeChecksAtOnce)
	for i, run := range runs {
		if run == nil || !reachesRun(actor, run) {
			continue
		}
		checks.Go(func() error {
			slots.take()
			defer slots.free()
			return contain.Call(closeCheckWork, string(run.ID), func() (err error) {
				children[i], err = s.closingChild(ctx, actor, root, known, run, ask, slots)
				return err
			})
		})
	}
	return children, checks.Wait()
}

// closingChild runs with one of slots, which it lets go while it waits.
func (s *Server) closingChild(ctx context.Context, actor permissions.Actor, root *domain.Run, known map[domain.RunID]*domain.Run, run *domain.Run, ask closeAsk, slots closeSlots) (closingChild, error) {
	var out closingChild
	prs, err := s.cfg.Store.RunPullRequests(ctx, run.ID)
	if err != nil {
		return out, err
	}
	requests, open := pullRequestWarnings(prs)
	if refreshed, ok := ctx.Value(prRefreshedKey{}).(chan struct{}); ok && len(requests) > 0 {
		slots.free()
		<-refreshed
		slots.take()
		if prs, err = s.cfg.Store.RunPullRequests(ctx, run.ID); err != nil {
			return out, err
		}
		requests, open = pullRequestWarnings(prs)
	}
	if !open && holdsWork(run, ask.outcome) {
		kept, keptDoubt := s.workKept(ctx, actor, root, known, run, ask)
		if !kept {
			isMerged := s.workMerged
			if ask.proven {
				isMerged = s.workLanded
			}
			merged, doubt := isMerged(ctx, run, prs, true)
			if !merged {
				reads := s.cfg.Carry.Reads(carryViewer(ctx, actor.ID))
				requests = append(requests, unmergedWarning(ctx, reads, run, cmp.Or(doubt, keptDoubt)))
			}
		}
	}
	out.warnings = withCloseEffect(requests)
	unpublished, err := s.unpublishedWarnings(ctx, actor, run)
	if err != nil {
		return out, err
	}
	out.warnings = append(out.warnings, unpublished...)
	if run.Protected {
		out.warnings = append(out.warnings, protectedWarning)
	}
	out.waiters, err = s.cfg.Store.RunWaiters(ctx, run.ID)
	return out, err
}

// workKept reports whether the commits of child, a subsession under root,
// need no warning of their own: a session above it holds them, and that
// session's own work is what the check warns of, finds on a base branch or,
// for root closed as completed, never warns of. doubt is as for workMerged.
func (s *Server) workKept(ctx context.Context, actor permissions.Actor, root *domain.Run, known map[domain.RunID]*domain.Run, child *domain.Run, ask closeAsk) (kept bool, doubt mergeDoubt) {
	for child.ID != root.ID {
		parent := known[child.ParentRunID]
		if parent == nil || !reachesRun(actor, parent) {
			return false, ""
		}
		held, unread := s.workHeld(ctx, parent, child)
		if !held {
			return false, unread
		}
		if parent.ID == root.ID && ask.outcome == domain.RunCompleted {
			return true, ""
		}
		if holdsWork(parent, ask.outcome) {
			if ask.proven {
				return true, ""
			}
			// A merge that only its time shows may lack what parent holds of
			// child, and leaves parent with no warning to cover it.
			prs, err := s.cfg.Store.RunPullRequests(ctx, parent.ID)
			return err == nil && !mergedAfterCommit(parent, prs), ""
		}
		child = parent
	}
	return false, ""
}

// workHeld reports whether parent's last commit holds the work of child, so
// that it is merged, or not, as parent's own is. doubt is as for workMerged.
func (s *Server) workHeld(ctx context.Context, parent, child *domain.Run) (held bool, doubt mergeDoubt) {
	git, ok := s.cfg.Git.(WorkLander)
	if !ok || parent.WorkspaceID != child.WorkspaceID {
		return false, ""
	}
	bounded, cancel := context.WithTimeout(ctx, s.landedLeft(ctx))
	defer cancel()
	held, err := git.Holds(bounded, child.WorkspaceID, parent.LastCommit, child.LastCommit, child.BaseCommit)
	if err != nil {
		slog.Warn("sshd: read whether a session's work is held by the one it was started under", "run", child.ID, "parent", parent.ID, "error", err)
		return false, mergeNotRead
	}
	if !held && bounded.Err() != nil {
		return false, mergeNotInTime
	}
	return held, ""
}
