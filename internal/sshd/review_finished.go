package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/3xDevOps/cloudfield/internal/contain"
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
		return nil, invalidParams(fmt.Sprintf("close names %d sessions; one call closes at most %d", len(p.Close), protocol.MaxReviewFinishedRuns))
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	// The run's own pull requests and commits are no warning here, so a
	// check fetches no base branch, as a card's does not.
	ctx = context.WithValue(ctx, fetchlessKey{}, true)
	if len(p.Close) > 0 {
		return s.closeFinished(ctx, member, p.Close), nil
	}
	var workspaces []*domain.Workspace
	if p.WorkspaceID != "" {
		if !actor.Reaches(domain.WorkspaceID(p.WorkspaceID)) {
			return nil, rpcError(permissions.ErrNoAccess)
		}
		ws, wserr := s.cfg.Store.GetWorkspace(ctx, domain.WorkspaceID(p.WorkspaceID))
		if wserr != nil {
			return nil, rpcError(wserr)
		}
		workspaces = []*domain.Workspace{ws}
	} else if workspaces, err = s.reachableWorkspaces(ctx, actor); err != nil {
		return nil, rpcError(err)
	}
	conn, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	var names func(domain.MemberID) string
	if p.ReadyOnly {
		if names, err = s.memberNames(ctx, actor); err != nil {
			return nil, rpcError(err)
		}
	}
	var own []*domain.Run
	others := 0
	for _, ws := range workspaces {
		runs, lerr := s.cfg.Store.ListCurrentRuns(ctx, store.RunFilter{Workspace: ws.ID}, false, nil)
		if lerr != nil {
			return nil, rpcError(lerr)
		}
		role, _ := actor.RoleIn(ws.ID)
		viewer := attentionViewer{id: member, admin: role == domain.RoleAdmin, name: names, person: conn.connector == ""}
		for _, run := range runs {
			if !s.awaitsFinishedReview(run) || !reachesRun(actor, run) {
				continue
			}
			if p.ReadyOnly {
				// Needs you lists a session under Finished only when that
				// is its row, not one asking something first.
				listed, aerr := s.listedReady(ctx, run, viewer)
				if aerr != nil {
					return nil, rpcError(aerr)
				}
				if !listed {
					continue
				}
			}
			if run.MemberID != member {
				others++
				continue
			}
			own = append(own, run)
		}
	}
	return protocol.RunReviewFinishedResult{Runs: s.checkFinished(ctx, actor, own), Others: others}, nil
}

// checkFinished checks runs side by side while the pull requests of their
// subsessions are read again from GitHub.
func (s *Server) checkFinished(ctx context.Context, actor permissions.Actor, runs []*domain.Run) []protocol.RunReviewFinished {
	ids := make([]string, len(runs))
	for i, run := range runs {
		ids[i] = string(run.ID)
	}
	refreshed := make(chan struct{})
	ctx = context.WithValue(ctx, prRefreshedKey{}, refreshed)
	ctx = context.WithValue(ctx, landedByKey{}, time.Now().Add(s.cfg.closeLimits.finished))
	ctx = context.WithValue(ctx, closeSlotsKey{}, make(closeSlots, closeChecksAtOnce))
	// The last part is the refresh, which resolves only what the checks do.
	parts, join := notesApart(ctx, len(runs)+1)
	go func() {
		defer close(refreshed)
		s.refreshPullRequests(parts[len(runs)], actor, ids, false)
	}()
	rows := make([]protocol.RunReviewFinished, len(runs))
	var checks errgroup.Group
	checks.SetLimit(closeChecksAtOnce)
	for i, run := range runs {
		checks.Go(func() error {
			contain.Run(closeCheckWork, string(run.ID), func() {
				row := s.finishedRow(parts[i], actor, run)
				row.Warnings, row.Error = s.finishedWarnings(parts[i], actor, run)
				row.Acknowledge = acknowledgements(row.Warnings)
				rows[i] = row
			}, func(err error) {
				rows[i] = protocol.RunReviewFinished{RunID: string(run.ID), WorkspaceID: string(run.WorkspaceID), StatusSeq: run.StatusSeq,
					Warnings: []protocol.CloseWarning{}, Error: requestUnhandled(err)}
			})
			return nil
		})
	}
	_ = checks.Wait()
	<-refreshed
	join()
	return rows
}

// listedReady is whether attention.list gives run viewer's Finished: review
// row.
func (s *Server) listedReady(ctx context.Context, run *domain.Run, viewer attentionViewer) (bool, error) {
	r, err := s.attentionRun(ctx, run)
	if err != nil || r == nil {
		return false, err
	}
	item, ok := attentionItem(r, viewer)
	return ok && item.Kind == protocol.AttentionKindReady, nil
}

func acknowledgements(warnings []protocol.CloseWarning) []string {
	var out []string
	for _, w := range warnings {
		out = append(out, w.Acknowledgement())
	}
	return out
}

// closeFinished closes each session of closes that is still the caller's,
// still in Finished: review as they were shown it, and without a warning
// they did not acknowledge; every other one is reported with why it was
// not closed.
func (s *Server) closeFinished(ctx context.Context, member domain.MemberID, closes []protocol.ReviewFinishedClose) protocol.RunReviewFinishedResult {
	out := protocol.RunReviewFinishedResult{Runs: []protocol.RunReviewFinished{}}
	// The closes themselves take none of the time for reading merged work.
	left := s.cfg.closeLimits.request
	seen := map[string]bool{}
	for _, c := range closes {
		if seen[c.RunID] {
			continue
		}
		seen[c.RunID] = true
		row := s.closeOneFinished(ctx, member, c, &left)
		s.auditFinishedClose(ctx, member, row)
		out.Runs = append(out.Runs, row)
	}
	return out
}

// auditFinishedClose records one session of a close as run.review records
// its session: the session's id, its workspace when the caller reaches it,
// and the outcome. auditEntry leaves out the call's own entry.
func (s *Server) auditFinishedClose(ctx context.Context, member domain.MemberID, row protocol.RunReviewFinished) {
	params, _ := json.Marshal(struct {
		RunID string `json:"run_id"`
	}{row.RunID})
	// A note of its own, so no workspace noted for another session is this one's.
	ctx = context.WithValue(ctx, auditNoteKey{}, &auditNote{})
	if e := s.auditEntry(ctx, member, protocol.MethodRunReviewFinished, params, nil, row.Error, false); e != nil {
		s.recordAudit(ctx, e)
	}
}

// closeOneFinished checks the session first, then decides ownership, reach
// and its state under authorizationMu, which a handoff and a revocation
// hold, and the scheduler's lock the close is decided under. Nothing about
// a session that is not the caller's is returned. It takes what its check
// used of left, the time its call's checks may read merged work.
func (s *Server) closeOneFinished(ctx context.Context, member domain.MemberID, c protocol.ReviewFinishedClose, left *time.Duration) protocol.RunReviewFinished {
	id := domain.RunID(c.RunID)
	run, actor, perr := s.ownFinished(ctx, member, id)
	if perr != nil {
		return refusedRow(c.RunID, perr)
	}
	row := s.finishedRow(ctx, actor, run)
	if !s.awaitsFinishedReview(run) {
		row.Error = notFinished(run, s.cfg.Runs.Paused(run.ID), s.ending(run))
		return row
	}
	started := time.Now()
	warnings, perr := s.finishedWarnings(context.WithValue(ctx, landedByKey{}, started.Add(*left)), actor, run)
	*left -= time.Since(started)
	row.Warnings, row.Acknowledge = warnings, acknowledgements(warnings)
	if perr != nil {
		row.Error = perr
		return row
	}
	var unseen []string
	for _, w := range warnings {
		if !slices.Contains(c.Acknowledge, w.Acknowledgement()) {
			unseen = append(unseen, w.Detail)
		}
	}
	if len(unseen) > 0 {
		if _, _, lost := s.ownFinished(ctx, member, id); lost != nil {
			return refusedRow(c.RunID, lost)
		}
		row.Error = &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("session %s has a close warning: %s", id, strings.Join(unseen, "; "))}
		return row
	}
	done, perr := s.closeFinishedLocked(ctx, member, run.WorkspaceID, id, c.StatusSeq)
	if perr != nil {
		// What was read about a session that is no longer the caller's,
		// or that they no longer reach, is not returned.
		if perr.Code == protocol.CodeDenied || perr.Code == protocol.CodeNotFound {
			return refusedRow(c.RunID, perr)
		}
		row.Error = perr
		return row
	}
	row.Closed, row.Ending = true, done.Status.Live()
	return row
}

func (s *Server) closeFinishedLocked(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID, id domain.RunID, statusSeq int64) (*domain.Run, *protocol.Error) {
	// Lock order: the workspace lock, then authorizationMu.
	if workspace != "" {
		lock := s.workspaceLock(workspace)
		lock.RLock()
		defer lock.RUnlock()
	}
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	_, actor, perr := s.ownFinished(ctx, member, id)
	if perr != nil {
		return nil, perr
	}
	target, err := resolveRunTarget(ctx, s.cfg.Store, id)
	if err != nil {
		return nil, rpcError(err)
	}
	if cerr := permissions.Check(permissions.Kill, actor, target); cerr != nil {
		return nil, checkError(protocol.MethodRunReviewFinished, cerr)
	}
	awaiting := []domain.RunReview{domain.ReviewReady, domain.ReviewLater}
	if connectorReviewReportedOnly(ctx) {
		awaiting = awaiting[:1]
	}
	done, err := s.cfg.Runs.ReviewFinished(ctx, id, actor.ID, awaiting, func(paused bool) error {
		current, rerr := s.cfg.Store.GetRun(ctx, id)
		switch {
		case rerr != nil:
			return rerr
		case current.MemberID != actor.ID:
			return notYours(id)
		case current.ArchivedAt != nil || !current.AwaitsReview(paused):
			return notFinished(current, paused, false)
		case current.StatusSeq != statusSeq:
			return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("session %s changed after it was checked, so it was not closed; check again", id)}
		}
		return nil
	})
	switch {
	case errors.Is(err, scheduler.ErrReviewNotReported) && connectorReviewReportedOnly(ctx):
		cid, _ := ctx.Value(connIdentityKey{}).(connIdentity)
		return nil, scopeRefusal(cid, protocol.MethodRunReviewFinished+" of a session with no reported success awaiting review", scopeControl)
	case errors.Is(err, scheduler.ErrReviewNotReported):
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("session %s is no longer in Finished: review: %v", id, err)}
	case err != nil:
		return nil, rpcError(err)
	}
	return done, nil
}

// ownFinished is the run and the caller as they are now, refused when the
// caller does not reach the run or it is not theirs.
func (s *Server) ownFinished(ctx context.Context, member domain.MemberID, id domain.RunID) (*domain.Run, permissions.Actor, *protocol.Error) {
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, actor, rpcError(err)
	}
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err == nil && !reachesRun(actor, run) {
		err = permissions.ErrNoAccess
	}
	if err != nil {
		return nil, actor, rpcError(err)
	}
	if run.MemberID != actor.ID {
		return nil, actor, notYours(id)
	}
	return run, actor, nil
}

func refusedRow(id string, perr *protocol.Error) protocol.RunReviewFinished {
	return protocol.RunReviewFinished{RunID: id, Warnings: []protocol.CloseWarning{}, Error: perr}
}

func notYours(id domain.RunID) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf("session %s is not yours: Mark all complete closes only your own sessions", id)}
}

func notFinished(run *domain.Run, paused, ending bool) *protocol.Error {
	now := string(run.Status)
	switch {
	case run.ArchivedAt != nil:
		now = "archived"
	case paused:
		now = "paused"
	case ending:
		now = "closing"
	}
	return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("session %s is no longer in Finished: review; it is %s", run.ID, now)}
}

// awaitsFinishedReview is the dashboard's Finished: review group: a
// reported success awaiting its owner's review, not archived, and not
// ending.
func (s *Server) awaitsFinishedReview(run *domain.Run) bool {
	return run.ArchivedAt == nil && run.AwaitsReview(s.cfg.Runs.Paused(run.ID)) && !s.ending(run)
}

// ending is whether a live run's end is under way. Its row reads as before
// until the end writes its status, and nothing can close it meanwhile; one
// whose end did not start is not ending.
func (s *Server) ending(run *domain.Run) bool {
	return run.Status.Live() && s.cfg.Runs.Sandbox(run.ID).State == protocol.SandboxEnding
}

func (s *Server) finishedRow(ctx context.Context, actor permissions.Actor, run *domain.Run) protocol.RunReviewFinished {
	row := protocol.RunReviewFinished{RunID: string(run.ID), WorkspaceID: string(run.WorkspaceID), StatusSeq: run.StatusSeq, Warnings: []protocol.CloseWarning{}}
	if run.Title != "" {
		row.Title, _ = s.cfg.Carry.Reads(carryViewer(ctx, actor.ID)).Title(ctx, run.ID, run.Title)
	}
	return row
}

// finishedWarnings are the warnings that leave run out: those a single
// Mark complete asks about, which leave out the run's own pull requests and
// unmerged commits, and each branch Cloudfield has not published or kept a
// checkout for.
func (s *Server) finishedWarnings(ctx context.Context, actor permissions.Actor, run *domain.Run) ([]protocol.CloseWarning, *protocol.Error) {
	warnings, _, perr := s.closeWarnings(ctx, actor, run.ID, closeAsk{outcome: domain.RunCompleted, proven: true})
	if perr != nil {
		return []protocol.CloseWarning{}, perr
	}
	unpublished, err := s.unpublishedWarnings(ctx, actor, run)
	if err != nil {
		return []protocol.CloseWarning{}, rpcError(err)
	}
	if warnings = append(warnings, unpublished...); warnings == nil {
		warnings = []protocol.CloseWarning{}
	}
	return warnings, nil
}

// unpublishedWarnings are the branches of run Cloudfield has not published
// or kept a checkout for.
func (s *Server) unpublishedWarnings(ctx context.Context, actor permissions.Actor, run *domain.Run) ([]protocol.CloseWarning, error) {
	refusals, err := s.cfg.Runs.ReadPublishRefusals(ctx, run)
	if err != nil || len(refusals) == 0 {
		return nil, err
	}
	var warnings []protocol.CloseWarning
	// A carried session's git errors read as the line, without branches.
	line := s.cfg.Carry.Reads(carryViewer(ctx, actor.ID)).Line(ctx, run.ID)
	for _, refusal := range refusals {
		branch, reason := refusal.Branch, refusal.Error
		if line != "" {
			branch, reason = "", line
		}
		warnings = append(warnings, protocol.CloseWarning{Kind: protocol.CloseWarningUnpublished, Detail: unpublishedDetail(branch, reason, refusal.Kept)})
	}
	return warnings, nil
}
