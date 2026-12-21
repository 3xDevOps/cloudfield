package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// recentMail is how long mail from another session warns a close even
// after the run read it.
const recentMail = 30 * time.Minute

func init() {
	registerMethod(protocol.MethodRunCloseCheck, (*Server).runCloseCheck)
}

func (s *Server) runCloseCheck(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunCloseCheckParams](params)
	if perr != nil {
		return nil, perr
	}
	if len(p.RunIDs) == 0 || len(p.RunIDs) > protocol.MaxCloseCheckRuns {
		return nil, invalidParams(fmt.Sprintf("run_ids must name 1 to %d sessions", protocol.MaxCloseCheckRuns))
	}
	outcome := domain.RunStatus(p.Outcome)
	if outcome != "" && outcome != domain.RunMerged && outcome != domain.RunAbandoned && outcome != domain.RunCompleted {
		return nil, invalidParams(`outcome must be "merged", "abandoned" or "completed"`)
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	s.refreshPullRequests(ctx, actor, p.RunIDs)
	ctx = context.WithValue(ctx, landedByKey{}, time.Now().Add(landedRequestBudget))
	out := protocol.RunCloseCheckResult{Runs: []protocol.RunCloseCheck{}}
	seen := map[string]bool{}
	for _, id := range p.RunIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		check := protocol.RunCloseCheck{RunID: id, Warnings: []protocol.CloseWarning{}}
		warnings, merged, perr := s.closeWarnings(ctx, actor, domain.RunID(id), outcome)
		if perr == nil {
			s.discoverPullRequests(domain.RunID(id))
			check.MergedPullRequest = merged
			if since, err := s.idleSince(ctx, domain.RunID(id)); err != nil {
				perr = rpcError(err)
			} else {
				check.IdleSince = since.UTC().Format(time.RFC3339)
			}
		}
		if perr != nil {
			check.Error = perr
		} else {
			check.Warnings = append(check.Warnings, warnings...)
		}
		out.Runs = append(out.Runs, check)
	}
	return out, nil
}

// idleSince is when a person last used run, or, on a row from before that
// was recorded, when its status, reason or activity last changed.
func (s *Server) idleSince(ctx context.Context, id domain.RunID) (time.Time, error) {
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return time.Time{}, err
	}
	if run.LastUsedAt != nil {
		return *run.LastUsedAt, nil
	}
	return s.cfg.Store.RunLastChange(ctx, id)
}

// closeTarget is the run id and what its close affects, for an actor that
// may view it.
func (s *Server) closeTarget(ctx context.Context, actor permissions.Actor, id domain.RunID) (*domain.Run, store.CloseDependents, *protocol.Error) {
	var deps store.CloseDependents
	if id == "" {
		return nil, deps, invalidParams("run_id is required")
	}
	target, err := resolveRunTarget(ctx, s.cfg.Store, id)
	if err != nil {
		return nil, deps, rpcError(err)
	}
	if cerr := permissions.Check(permissions.View, actor, target); cerr != nil {
		return nil, deps, checkError(protocol.MethodRunCloseCheck, cerr)
	}
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return nil, deps, rpcError(err)
	}
	if deps, err = s.cfg.Store.CloseDependents(ctx, id, time.Now().Add(-recentMail), run.SuccessStands()); err != nil {
		return nil, deps, rpcError(err)
	}
	return run, deps, nil
}

// closeWarnings also reports whether a merged pull request of the run's
// own repository holds its last commit.
func (s *Server) closeWarnings(ctx context.Context, actor permissions.Actor, id domain.RunID, outcome domain.RunStatus) ([]protocol.CloseWarning, bool, *protocol.Error) {
	run, deps, perr := s.closeTarget(ctx, actor, id)
	if perr != nil {
		return nil, false, perr
	}
	known := map[domain.RunID]*domain.Run{id: run}
	reads := s.cfg.Carry.Reads(carryViewer(ctx, actor.ID))
	var out []protocol.CloseWarning
	if run.Protected {
		out = append(out, protectedWarning)
	}
	work, merged, err := s.workWarnings(ctx, reads, run, outcome)
	if err != nil {
		return nil, false, rpcError(err)
	}
	out = append(out, work...)
	if deps.Messages > 0 {
		senders, labels := s.visibleRuns(ctx, actor, known, deps.Senders, false)
		out = append(out, protocol.CloseWarning{Kind: protocol.CloseWarningMessages, Count: deps.Messages, RunIDs: senders,
			Detail: fmt.Sprintf("%d %s from %s %s unread or arrived in the last 30 minutes", deps.Messages, plural(deps.Messages, "message", "messages"),
				labels, plural(deps.Messages, "is", "are"))})
	}
	tree := func(w domain.RunID) bool { return w == id || slices.Contains(deps.Children, w) }
	out = append(out, s.awaitedWarnings(ctx, actor, known, slices.DeleteFunc(deps.Awaiting, tree))...)
	// A subsession closes as its parent does, so what closing it would
	// affect is part of this close.
	var childOut []protocol.CloseWarning
	for _, childID := range deps.Children {
		child, read := known[childID]
		if !read {
			var err error
			if child, err = s.cfg.Store.GetRun(ctx, childID); err != nil && !errors.Is(err, store.ErrNotFound) {
				return nil, false, rpcError(err)
			}
		}
		if child == nil || !reachesRun(actor, child) {
			continue
		}
		waiters, err := s.cfg.Store.RunWaiters(ctx, childID)
		if err != nil {
			return nil, false, rpcError(err)
		}
		childWork, _, err := s.workWarnings(ctx, reads, child, outcome)
		if err != nil {
			return nil, false, rpcError(err)
		}
		unpublished, err := s.unpublishedWarnings(ctx, actor, child)
		if err != nil {
			return nil, false, rpcError(err)
		}
		childWork = append(childWork, unpublished...)
		if child.Protected {
			childWork = append(childWork, protectedWarning)
		}
		for _, w := range append(childWork, s.awaitedWarnings(ctx, actor, known, slices.DeleteFunc(waiters, tree))...) {
			w.Subsession = string(childID)
			childOut = append(childOut, w)
		}
	}
	// Count names the open subsessions; an ended one is listed for the
	// warnings of its own that close with the parent.
	listed := slices.DeleteFunc(slices.Clone(deps.Children), func(c domain.RunID) bool {
		return !slices.Contains(deps.Live, c) && !slices.ContainsFunc(childOut, func(w protocol.CloseWarning) bool { return w.Subsession == string(c) })
	})
	if len(listed) > 0 {
		children, labels := s.visibleRuns(ctx, actor, known, listed, true)
		ended := slices.DeleteFunc(slices.Clone(children), func(c string) bool { return slices.Contains(deps.Live, domain.RunID(c)) })
		out = append(out, protocol.CloseWarning{Kind: protocol.CloseWarningSubsessions, Count: len(deps.Live), RunIDs: children, EndedRunIDs: ended,
			Detail: fmt.Sprintf("%d %s close with it: %s", len(listed), plural(len(listed), "subsession", "subsessions"), labels)})
	}
	return append(out, childOut...), merged, nil
}

// workWarnings reads recorded pull request states as last observed; it
// never asks GitHub. run.close_check has refreshPullRequests do so first.
func (s *Server) workWarnings(ctx context.Context, reads *carry.Reads, run *domain.Run, outcome domain.RunStatus) ([]protocol.CloseWarning, bool, error) {
	prs, err := s.cfg.Store.RunPullRequests(ctx, run.ID)
	if err != nil {
		return nil, false, err
	}
	var out []protocol.CloseWarning
	open := false
	for _, pr := range prs {
		if pr.State == "merged" || pr.State == "closed" {
			continue
		}
		open = open || pr.RepoWorkspace == ""
		observed := pr.ObservedAt.UTC().Format(time.RFC3339)
		out = append(out, protocol.CloseWarning{Kind: protocol.CloseWarningPullRequest, URL: pr.URL, Number: pr.Number, ObservedAt: observed,
			Detail: fmt.Sprintf("Pull request %s#%d was %s, not merged, when Cloudfield last checked %s", pr.Repository, pr.Number, pr.State, observed)})
	}
	merged := s.workMerged(ctx, run, prs, true)
	branch, _ := reads.Branch(ctx, run.ID, run.Branch, run.BranchSource)
	base := reads.Base(ctx, run.ParentRunID, run.BaseBranch, run.BaseSource)
	if outcome != domain.RunMerged && run.Status != domain.RunMerged && run.LastCommit != "" && run.LastCommit != run.BaseCommit && !open && !merged {
		detail := "Commits on " + cmp.Or(branch, "its branch") + " are not merged into " + cmp.Or(base, "its base branch")
		if working := run.WorkingBranch; working != "" && reads.Line(ctx, run.ID) == "" {
			detail = "Merge not confirmed for work on " + working + ". Cloudfield backup: " + cmp.Or(branch, "its branch")
		}
		out = append(out, protocol.CloseWarning{Kind: protocol.CloseWarningUnmergedWork, Detail: detail})
	}
	return out, merged, nil
}

// WorkLander is implemented by a GitTransport that can tell from the
// server's repository whether a branch holds a commit's changes, and with
// since those since that commit (*gitengine.Engine).
type WorkLander interface {
	Landed(ctx context.Context, ws domain.WorkspaceID, base, tip, since string) (bool, error)
}

const (
	// landedBudget bounds one session's read of the repository, and
	// landedRequestBudget those of one run.close_check; a later check goes
	// on from where a read stopped.
	landedBudget        = 2 * time.Second
	landedRequestBudget = 8 * time.Second
	// landedRefreshWait is how long a check waits for the base branch to
	// be fetched, and landedRefreshEvery how often a workspace's is.
	landedRefreshWait  = 3 * time.Second
	landedRefreshEvery = 30 * time.Second
)

type landedByKey struct{}

// fetchlessKey marks a check that only reads what the server holds, as a
// card's does: it fetches no base branch.
type fetchlessKey struct{}

// workMerged reports that run's base branch, or one that work moves on to
// (onwardBranches), holds its last commit's changes, however they got there,
// or that a pull request for the session's own branch merged after that
// commit. With refresh, branches that do not hold them are fetched and read
// again. A repository that cannot be read in time, or at all, leaves the
// work not merged.
func (s *Server) workMerged(ctx context.Context, run *domain.Run, prs []*store.RunPullRequest, refresh bool) bool {
	refresh = refresh && ctx.Value(fetchlessKey{}) == nil
	// On a shared branch someone else can merge the PR while the session's
	// latest commit exists only on its backup. The recorded PR has no head
	// SHA, so require independent evidence from a base branch below.
	if run.StartPR == nil && run.WorkingBranch == "" && slices.ContainsFunc(prs, func(pr *store.RunPullRequest) bool {
		return pr.RepoWorkspace == "" && pr.State == "merged" && (pr.MergedAt == nil || !pr.MergedAt.Before(run.LastCommitAt))
	}) {
		return true
	}
	git, ok := s.cfg.Git.(WorkLander)
	if !ok || run.LastCommit == "" || run.LastCommit == run.BaseCommit {
		return false
	}
	by, _ := ctx.Value(landedByKey{}).(time.Time)
	left := func() time.Duration {
		if by.IsZero() {
			return landedBudget
		}
		return min(landedBudget, time.Until(by))
	}
	onward := s.onwardBranches(ctx, run, prs)
	landed := func() bool {
		if left() <= 0 {
			return false
		}
		bounded, cancel := context.WithTimeout(ctx, left())
		defer cancel()
		holds := func(branch, since string) bool {
			merged, err := git.Landed(bounded, run.WorkspaceID, branch, run.LastCommit, since)
			if err != nil {
				slog.Warn("sshd: read whether a session's work is merged", "run", run.ID, "branch", branch, "error", err)
			}
			return merged
		}
		return run.BaseBranch != "" && holds(run.BaseBranch, "") ||
			slices.ContainsFunc(onward, func(branch string) bool { return holds(branch, run.BaseCommit) })
	}
	if landed() {
		return true
	}
	if !refresh || s.cfg.Services.Mirrors == nil || !by.IsZero() && time.Until(by) < landedRefreshWait || !s.claimLandedRefresh(run.WorkspaceID) {
		return false
	}
	fetched := make(chan struct{})
	go func() {
		defer close(fetched)
		// A failed fetch is kept on the workspace's mirror, where its
		// settings show it; the check answers from what the server has.
		_ = s.cfg.Services.Mirrors.WarmAhead(ctx, run.WorkspaceID)
	}()
	select {
	case <-fetched:
		return landed()
	case <-time.After(landedRefreshWait):
		return false
	}
}

// onwardBranches are the branches besides its base that run's work can have
// landed on: those its merged pull requests merged into, and the base
// branches of the sessions it was started under. The run's own branches, and
// those its pull requests were opened from, hold its commits unmerged, so
// they are no evidence.
func (s *Server) onwardBranches(ctx context.Context, run *domain.Run, prs []*store.RunPullRequest) []string {
	if run.BaseCommit == "" {
		return nil
	}
	skip := []string{"", run.BaseBranch, run.Branch, run.WorkingBranch}
	var bases []string
	for _, pr := range prs {
		if pr.RepoWorkspace != "" {
			continue
		}
		skip = append(skip, pr.HeadBranch)
		if pr.State == "merged" {
			bases = append(bases, pr.BaseBranch)
		}
	}
	for id := run.ParentRunID; id != ""; {
		parent, err := s.cfg.Store.GetRun(ctx, id)
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				slog.Warn("sshd: read the session a session was started under", "run", run.ID, "parent", id, "error", err)
			}
			break
		}
		if parent.WorkspaceID == run.WorkspaceID {
			bases = append(bases, parent.BaseBranch)
		}
		id = parent.ParentRunID
	}
	var out []string
	for _, base := range bases {
		if !slices.Contains(skip, base) && !slices.Contains(out, base) {
			out = append(out, base)
		}
	}
	return out
}

// claimLandedRefresh reports whether ws's base branch is due a fetch, and
// counts the caller's as started.
func (s *Server) claimLandedRefresh(ws domain.WorkspaceID) bool {
	s.landedMu.Lock()
	defer s.landedMu.Unlock()
	now := time.Now()
	if now.Sub(s.landedRefreshed[ws]) < landedRefreshEvery {
		return false
	}
	if s.landedRefreshed == nil {
		s.landedRefreshed = make(map[domain.WorkspaceID]time.Time)
	}
	s.landedRefreshed[ws] = now
	return true
}

var protectedWarning = protocol.CloseWarning{Kind: protocol.CloseWarningProtected,
	Detail: "Protected: only its owner or an admin can steer, message or close it"}

func (s *Server) awaitedWarnings(ctx context.Context, actor permissions.Actor, known map[domain.RunID]*domain.Run, waiters []domain.RunID) []protocol.CloseWarning {
	if len(waiters) == 0 {
		return nil
	}
	ids, labels := s.visibleRuns(ctx, actor, known, waiters, false)
	return []protocol.CloseWarning{{Kind: protocol.CloseWarningAwaited, RunIDs: ids, Detail: "Waiting for it to finish: " + labels}}
}

// visibleRuns is the IDs and labels of the runs in ids that actor reaches;
// the rest are counted only, as "other sessions". It reads each run once
// per check: known holds what the check already read, and a nil entry a
// run with no record yet. With queued set, ids are the checked run's
// subsessions and such a run is one still queued under it; otherwise it
// was deleted and is left out.
func (s *Server) visibleRuns(ctx context.Context, actor permissions.Actor, known map[domain.RunID]*domain.Run, ids []domain.RunID, queued bool) ([]string, string) {
	visible, labels := []string{}, []string{}
	reads := s.cfg.Carry.Reads(carryViewer(ctx, actor.ID))
	for _, id := range ids {
		r, read := known[id]
		if !read {
			var err error
			r, err = s.cfg.Store.GetRun(ctx, id)
			// A failed read hides the run here; the caller that needs it
			// reads it again and returns the error.
			if err == nil || errors.Is(err, store.ErrNotFound) {
				known[id] = r
			}
		}
		_, cached := known[id]
		label := string(id)
		switch {
		case queued && cached && r == nil:
			label += " (queued)"
		case r == nil || !reachesRun(actor, r):
			continue
		case r.Title != "":
			title, _ := reads.Title(ctx, r.ID, r.Title)
			label += " (" + title + ")"
		}
		visible, labels = append(visible, string(id)), append(labels, label)
	}
	if hidden := len(ids) - len(visible); hidden > 0 {
		labels = append(labels, fmt.Sprintf("%d other %s", hidden, plural(hidden, "session", "sessions")))
	}
	return visible, strings.Join(labels, ", ")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// archiveHolds refuses to archive a completed session whose result still
// awaits review, which would hide a standing need, or that still holds work a
// close would interrupt: live subsessions or sessions waiting on it.
// Archiving a session has no effect on its PRs. A Final session was closed past those warnings
// already. The check runs before SetArchived takes its lock, so work that
// appears in between is not seen.
func (s *Server) archiveHolds(ctx context.Context, member domain.MemberID, id domain.RunID) *protocol.Error {
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return rpcError(err)
	}
	if run.Status != domain.RunCompleted {
		return nil
	}
	if run.Review == domain.ReviewReady || run.Review == domain.ReviewLater {
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: "completed session " + string(id) + " awaits review: mark it complete first"}
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return rpcError(err)
	}
	warnings, _, perr := s.closeWarnings(ctx, actor, id, domain.RunCompleted)
	if perr != nil {
		return perr
	}
	var held []string
	for _, w := range warnings {
		if archiveHolding(w.Kind) {
			held = append(held, w.Detail)
		}
	}
	if len(held) == 0 {
		return nil
	}
	return &protocol.Error{Code: protocol.CodeInvalidState, Message: "completed session " + string(id) + " still holds work: " + strings.Join(held, "; ")}
}

func archiveHolding(kind string) bool {
	switch kind {
	case protocol.CloseWarningSubsessions, protocol.CloseWarningAwaited:
		return true
	}
	return false
}
