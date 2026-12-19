package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func init() {
	registerMethod(protocol.MethodRunReviewFinished, (*Server).runReviewFinished)
}

// runReviewFinished holds Mark all complete's rules for every surface:
// only the caller's own sessions, none with a close warning unless
// acknowledged, and each checked again right before it closes.
func (s *Server) runReviewFinished(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunReviewFinishedParams](params)
	if perr != nil {
		return nil, perr
	}
	if fromAssistant(ctx) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: protocol.MethodRunReviewFinished + ": the Assistant marks sessions complete one at a time, with run.review"}
	}
	if len(p.Close) > protocol.MaxReviewFinishedRuns {
		return nil, invalidParams(fmt.Sprintf("close must name at most %d sessions", protocol.MaxReviewFinishedRuns))
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	// The run's own pull requests and commits are no warning here, so a
	// check reads only what the server holds, as a card's does.
	ctx = context.WithValue(ctx, fetchlessKey{}, true)
	ctx = context.WithValue(ctx, landedByKey{}, time.Now().Add(landedRequestBudget))
	if len(p.Close) > 0 {
		return s.closeFinished(ctx, actor, p.Close, p.Acknowledge), nil
	}
	var workspaces []*domain.Workspace
	if p.WorkspaceID != "" {
		if !actor.Reaches(domain.WorkspaceID(p.WorkspaceID)) {
			return nil, rpcError(permissions.ErrNoAccess)
		}
		ws, err := s.cfg.Store.GetWorkspace(ctx, domain.WorkspaceID(p.WorkspaceID))
		if err != nil {
			return nil, rpcError(err)
		}
		workspaces = []*domain.Workspace{ws}
	} else if workspaces, err = s.reachableWorkspaces(ctx, actor); err != nil {
		return nil, rpcError(err)
	}
	out := protocol.RunReviewFinishedResult{Runs: []protocol.RunReviewFinished{}}
	for _, ws := range workspaces {
		runs, err := s.cfg.Store.ListCurrentRuns(ctx, store.RunFilter{Workspace: ws.ID}, false, nil)
		if err != nil {
			return nil, rpcError(err)
		}
		for _, run := range runs {
			if !s.awaitsFinishedReview(run) || !reachesRun(actor, run) {
				continue
			}
			if run.MemberID != member {
				out.Others++
				continue
			}
			row := s.finishedRow(ctx, run)
			row.Warnings, row.Error = s.finishedWarnings(ctx, actor, run)
			out.Runs = append(out.Runs, row)
		}
	}
	return out, nil
}

// closeFinished closes each of ids that is still the caller's, still in
// Finished: review and still without a warning it did not acknowledge;
// every other one is reported with why it was not closed.
func (s *Server) closeFinished(ctx context.Context, actor permissions.Actor, ids, acknowledged []string) protocol.RunReviewFinishedResult {
	out := protocol.RunReviewFinishedResult{Runs: []protocol.RunReviewFinished{}}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		row := protocol.RunReviewFinished{RunID: id, Warnings: []protocol.CloseWarning{}}
		run, err := s.cfg.Store.GetRun(ctx, domain.RunID(id))
		if err == nil && !reachesRun(actor, run) {
			err = permissions.ErrNoAccess
		}
		if err != nil {
			row.Error = rpcError(err)
			out.Runs = append(out.Runs, row)
			continue
		}
		row = s.finishedRow(ctx, run)
		row.Error = s.closeOneFinished(ctx, actor, run, slices.Contains(acknowledged, id), &row)
		row.Closed = row.Error == nil
		out.Runs = append(out.Runs, row)
	}
	return out
}

func (s *Server) closeOneFinished(ctx context.Context, actor permissions.Actor, run *domain.Run, acknowledged bool, row *protocol.RunReviewFinished) *protocol.Error {
	id := run.ID
	if run.MemberID != actor.ID {
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf("session %s is not yours: Mark all complete closes only your own sessions", id)}
	}
	target, err := resolveRunTarget(ctx, s.cfg.Store, id)
	if err != nil {
		return rpcError(err)
	}
	if cerr := permissions.Check(permissions.Kill, actor, target); cerr != nil {
		return checkError(protocol.MethodRunReviewFinished, cerr)
	}
	if !s.awaitsFinishedReview(run) {
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("session %s is no longer in Finished: review; it is %s", id, run.Status)}
	}
	warnings, perr := s.finishedWarnings(ctx, actor, run)
	row.Warnings = warnings
	if perr != nil {
		return perr
	}
	if len(warnings) > 0 && !acknowledged {
		details := make([]string, len(warnings))
		for i, w := range warnings {
			details[i] = w.Detail
		}
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("session %s has a close warning: %s", id, strings.Join(details, "; "))}
	}
	if target.Workspace != "" {
		lock := s.workspaceLock(target.Workspace)
		lock.RLock()
		defer lock.RUnlock()
	}
	if _, err := s.cfg.Runs.ReviewFinished(ctx, id, actor.ID); err != nil {
		if errors.Is(err, scheduler.ErrReviewNotReported) {
			return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("session %s is no longer in Finished: review: %v", id, err)}
		}
		return rpcError(err)
	}
	return nil
}

// awaitsFinishedReview is the dashboard's Finished: review group: a
// reported success awaiting its owner's review, not archived.
func (s *Server) awaitsFinishedReview(run *domain.Run) bool {
	return run.ArchivedAt == nil && run.AwaitsReview(s.cfg.Runs.Paused(run.ID))
}

func (s *Server) finishedRow(ctx context.Context, run *domain.Run) protocol.RunReviewFinished {
	row := protocol.RunReviewFinished{RunID: string(run.ID), WorkspaceID: string(run.WorkspaceID), Warnings: []protocol.CloseWarning{}}
	if run.Title != "" {
		row.Title, _ = s.cfg.Carry.Reads(carryViewer(ctx, run.MemberID)).Title(ctx, run.ID, run.Title)
	}
	return row
}

// finishedWarnings are the warnings that leave run out: those a single
// Mark complete asks about, which leave out the run's own pull requests and
// unmerged commits, and each branch Cloudfield has not published or kept a
// checkout for.
func (s *Server) finishedWarnings(ctx context.Context, actor permissions.Actor, run *domain.Run) ([]protocol.CloseWarning, *protocol.Error) {
	warnings, _, perr := s.closeWarnings(ctx, actor, run.ID, domain.RunCompleted)
	if perr != nil {
		return []protocol.CloseWarning{}, perr
	}
	warnings = slices.DeleteFunc(warnings, func(w protocol.CloseWarning) bool {
		return w.Subsession == "" && (w.Kind == protocol.CloseWarningPullRequest || w.Kind == protocol.CloseWarningUnmergedWork)
	})
	for _, refusal := range s.cfg.Runs.PublishRefusals(ctx, run) {
		detail := "Branch " + refusal.Branch + " is not published"
		if refusal.Kept {
			detail = "Checkout kept for branch " + refusal.Branch
		}
		if refusal.Error != "" {
			detail += ": " + refusal.Error
		}
		warnings = append(warnings, protocol.CloseWarning{Kind: protocol.CloseWarningUnpublished, Detail: detail})
	}
	if warnings == nil {
		warnings = []protocol.CloseWarning{}
	}
	return warnings, nil
}
