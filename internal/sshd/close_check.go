package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// recentMail is how long mail from another session warns a close even
// after the run read it.
const recentMail = 30 * time.Minute

// closeChecksAtOnce bounds the sessions one request checks at a time, and
// apart from that the sessions and subsessions it reads the work of.
const closeChecksAtOnce = 8

// closeSlots is that second bound; closeSlotsKey holds it for the checks of
// one request to share.
type closeSlots chan struct{}

type closeSlotsKey struct{}

func (c closeSlots) take() { c <- struct{}{} }
func (c closeSlots) free() { <-c }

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
	s.refreshPullRequests(ctx, actor, p.RunIDs, true)
	ctx = context.WithValue(ctx, landedByKey{}, time.Now().Add(s.cfg.closeLimits.request))
	ctx = context.WithValue(ctx, closeSlotsKey{}, make(closeSlots, closeChecksAtOnce))
	var ids []string
	for _, id := range p.RunIDs {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	out := protocol.RunCloseCheckResult{Runs: make([]protocol.RunCloseCheck, len(ids))}
	var checks errgroup.Group
	checks.SetLimit(closeChecksAtOnce)
	parts, join := notesApart(ctx, len(ids))
	for i, id := range ids {
		checks.Go(func() error {
			out.Runs[i] = s.closeCheck(parts[i], actor, domain.RunID(id), outcome)
			return nil
		})
	}
	_ = checks.Wait()
	join()
	return out, nil
}

func (s *Server) closeCheck(ctx context.Context, actor permissions.Actor, id domain.RunID, outcome domain.RunStatus) protocol.RunCloseCheck {
	check := protocol.RunCloseCheck{RunID: string(id), Warnings: []protocol.CloseWarning{}}
	warnings, merged, perr := s.closeWarnings(ctx, actor, id, closeAsk{outcome: outcome, own: true})
	if perr != nil {
		check.Error = perr
		return check
	}
	s.discoverPullRequests(id)
	check.MergedPullRequest = merged
	since, err := s.idleSince(ctx, id)
	if err != nil {
		check.Error = rpcError(err)
		return check
	}
	check.IdleSince = since.UTC().Format(time.RFC3339)
	check.Warnings = append(check.Warnings, warnings...)
	return check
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

// closeAsk is what a close check is asked.
type closeAsk struct {
	outcome domain.RunStatus
	// own includes the run's own pull requests and unmerged commits, and
	// reads whether its work is merged.
	own bool
	// proven counts a subsession's commits as merged only when the
	// repository shows it, not by when its pull request merged
	// (mergedAfterCommit).
	proven bool
}

// closeWarnings also reports whether the run's work is merged, when ask.own
// has it read that.
func (s *Server) closeWarnings(ctx context.Context, actor permissions.Actor, id domain.RunID, ask closeAsk) ([]protocol.CloseWarning, bool, *protocol.Error) {
	run, deps, perr := s.closeTarget(ctx, actor, id)
	if perr != nil {
		return nil, false, perr
	}
	known := map[domain.RunID]*domain.Run{id: run}
	slots, ok := ctx.Value(closeSlotsKey{}).(closeSlots)
	if !ok {
		slots = make(closeSlots, closeChecksAtOnce)
	}
	var out []protocol.CloseWarning
	if run.Protected {
		out = append(out, protectedWarning)
	}
	merged := false
	if ask.own {
		slots.take()
		work, landed, err := s.workWarnings(ctx, s.cfg.Carry.Reads(carryViewer(ctx, actor.ID)), run, ask.outcome)
		slots.free()
		if err != nil {
			return nil, false, rpcError(err)
		}
		merged, out = landed, append(out, withCloseEffect(work)...)
	}
	children, err := s.closingChildren(ctx, actor, run, known, deps.Children, ask, slots)
	if err != nil {
		return nil, false, rpcError(err)
	}
	if deps.Messages > 0 {
		senders, labels, others := s.visibleRuns(ctx, actor, known, deps.Senders, false)
		out = append(out, protocol.CloseWarning{Kind: protocol.CloseWarningMessages, Count: deps.Messages, RunIDs: senders,
			OtherSessions: others, Detail: messagesDetail(deps.Messages, labels)})
	}
	tree := func(w domain.RunID) bool { return w == id || slices.Contains(deps.Children, w) }
	out = append(out, s.awaitedWarnings(ctx, actor, known, slices.DeleteFunc(deps.Awaiting, tree))...)
	// A subsession closes as its parent does, so what closing it would
	// affect is part of this close.
	var childOut []protocol.CloseWarning
	for i, child := range children {
		for _, w := range append(child.warnings, s.awaitedWarnings(ctx, actor, known, slices.DeleteFunc(child.waiters, tree))...) {
			w.Subsession = string(deps.Children[i])
			childOut = append(childOut, w)
		}
	}
	// Count names the open subsessions; an ended one is listed for the
	// warnings of its own that close with the parent.
	listed := slices.DeleteFunc(slices.Clone(deps.Children), func(c domain.RunID) bool {
		return !slices.Contains(deps.Live, c) && !slices.ContainsFunc(childOut, func(w protocol.CloseWarning) bool { return w.Subsession == string(c) })
	})
	if len(listed) > 0 {
		ids, labels, others := s.visibleRuns(ctx, actor, known, listed, true)
		ended := slices.DeleteFunc(slices.Clone(ids), func(c string) bool { return slices.Contains(deps.Live, domain.RunID(c)) })
		out = append(out, protocol.CloseWarning{Kind: protocol.CloseWarningSubsessions, Count: len(deps.Live), RunIDs: ids, EndedRunIDs: ended,
			OtherSessions: others, Detail: subsessionsDetail(len(listed), labels)})
	}
	if len(deps.Kept) > 0 {
		ids, labels, others := s.visibleRuns(ctx, actor, known, deps.Kept, true)
		out = append(out, protocol.CloseWarning{Kind: protocol.CloseWarningKeptSubsessions, Count: len(deps.Kept), RunIDs: ids,
			OtherSessions: others, Detail: keptSubsessionsDetail(len(deps.Kept), labels)})
	}
	if len(deps.Beside) > 0 {
		ids, labels, others := s.visibleRuns(ctx, actor, known, deps.Beside, true)
		out = append(out, protocol.CloseWarning{Kind: protocol.CloseWarningBesideSubsessions, Count: len(deps.Beside), RunIDs: ids,
			OtherSessions: others, Detail: besideSubsessionsDetail(len(deps.Beside), labels)})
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
	out, open := pullRequestWarnings(prs)
	merged, doubt := s.workMerged(ctx, run, prs, true)
	if !open && !merged && holdsWork(run, outcome) {
		out = append(out, unmergedWarning(ctx, reads, run, doubt))
	}
	return out, merged, nil
}

// pullRequestWarnings also reports whether one of the run's own repository
// is open.
func pullRequestWarnings(prs []*store.RunPullRequest) (out []protocol.CloseWarning, open bool) {
	for _, pr := range prs {
		if pr.State == "merged" || pr.State == "closed" {
			continue
		}
		open = open || pr.RepoWorkspace == ""
		out = append(out, protocol.CloseWarning{Kind: protocol.CloseWarningPullRequest, URL: pr.URL, Number: pr.Number,
			ObservedAt: pr.ObservedAt.UTC().Format(time.RFC3339), Detail: pullRequestDetail(pr)})
	}
	return out, open
}

// holdsWork reports whether run has commits of its own that a close with
// outcome does not say are merged.
func holdsWork(run *domain.Run, outcome domain.RunStatus) bool {
	return outcome != domain.RunMerged && run.Status != domain.RunMerged && run.LastCommit != "" && run.LastCommit != run.BaseCommit
}

func unmergedWarning(ctx context.Context, reads *carry.Reads, run *domain.Run, doubt mergeDoubt) protocol.CloseWarning {
	branch, _ := reads.Branch(ctx, run.ID, run.Branch, run.BranchSource)
	working := run.WorkingBranch
	if working != "" && reads.Line(ctx, run.ID) != "" {
		working = ""
	}
	return protocol.CloseWarning{Kind: protocol.CloseWarningUnmergedWork, Unconfirmed: doubt != "",
		Detail: unmergedDetail(branch, reads.Base(ctx, run.ParentRunID, run.BaseBranch, run.BaseSource), working, doubt)}
}

// WorkLander is implemented by a GitTransport that can tell from the
// server's repository whether a branch holds a commit's changes, and with
// since those since that commit, and whether one commit holds another's
// (*gitengine.Engine).
type WorkLander interface {
	Landed(ctx context.Context, ws domain.WorkspaceID, base, tip, since string) (bool, error)
	Holds(ctx context.Context, ws domain.WorkspaceID, holder, tip, since string) (bool, error)
}

// landedRefreshEvery is how often a workspace's base branch is fetched for
// close checks at most.
const landedRefreshEvery = 30 * time.Second

// closeLimits are how long the parts of a close check may take.
type closeLimits struct {
	// session bounds one session's read of the repository for merged work,
	// and request those of one request; a later check goes on from where a
	// read stopped. finished is request for a check of Mark all complete: a
	// person waits for it, while its close has all of request, since a
	// warning it has no time to clear refuses it.
	session, request, finished time.Duration
	// fetch is how long a check waits for the base branch to be fetched,
	// and pullRequests for pull requests to be read again from GitHub.
	fetch, pullRequests time.Duration
}

var defaultCloseLimits = closeLimits{session: 2 * time.Second, request: 8 * time.Second, finished: 3 * time.Second,
	fetch: 3 * time.Second, pullRequests: 3 * time.Second}

// landedByKey holds the time by which a request's reads of merged work end.
type landedByKey struct{}

// landedLeft is how long one session's read of merged work may take now.
func (s *Server) landedLeft(ctx context.Context) time.Duration {
	if by, ok := ctx.Value(landedByKey{}).(time.Time); ok {
		return min(s.cfg.closeLimits.session, time.Until(by))
	}
	return s.cfg.closeLimits.session
}

// fetchlessKey marks a check that only reads what the server holds, as a
// card's does: it fetches no base branch.
type fetchlessKey struct{}

// workMerged reports that run's base branch, or one that work moves on to
// (onwardBranches), holds its last commit's changes, however they got there,
// or that a pull request for the session's own branch merged after that
// commit. With refresh, branches that do not hold them are fetched and read
// again. A repository that cannot be read, or not to the end in time, leaves
// the work not merged, in doubt.
func (s *Server) workMerged(ctx context.Context, run *domain.Run, prs []*store.RunPullRequest, refresh bool) (merged bool, doubt mergeDoubt) {
	if mergedAfterCommit(run, prs) {
		return true, ""
	}
	return s.workLanded(ctx, run, prs, refresh)
}

// mergedAfterCommit reports whether a pull request for run's own branch
// merged after its last commit. That commit can still be missing from it, as
// when it was made after the last push.
func mergedAfterCommit(run *domain.Run, prs []*store.RunPullRequest) bool {
	// On a shared branch someone else can merge the PR while the session's
	// latest commit exists only on its backup. The recorded PR has no head
	// SHA, so only a base branch is evidence there.
	return run.StartPR == nil && run.WorkingBranch == "" && slices.ContainsFunc(prs, func(pr *store.RunPullRequest) bool {
		return pr.RepoWorkspace == "" && pr.State == "merged" && (pr.MergedAt == nil || !pr.MergedAt.Before(run.LastCommitAt))
	})
}

// workLanded is workMerged by the repository alone.
func (s *Server) workLanded(ctx context.Context, run *domain.Run, prs []*store.RunPullRequest, refresh bool) (merged bool, doubt mergeDoubt) {
	refresh = refresh && ctx.Value(fetchlessKey{}) == nil
	git, ok := s.cfg.Git.(WorkLander)
	if !ok || run.LastCommit == "" || run.LastCommit == run.BaseCommit {
		return false, ""
	}
	onward := s.onwardBranches(ctx, run, prs)
	landed := func() bool {
		left := s.landedLeft(ctx)
		if left <= 0 {
			doubt = mergeNotInTime
			return false
		}
		doubt = ""
		bounded, cancel := context.WithTimeout(ctx, left)
		defer cancel()
		holds := func(branch, since string) bool {
			held, err := git.Landed(bounded, run.WorkspaceID, branch, run.LastCommit, since)
			if err != nil {
				slog.Warn("sshd: read whether a session's work is merged", "run", run.ID, "branch", branch, "error", err)
				doubt = mergeNotRead
			}
			return held
		}
		held := run.BaseBranch != "" && holds(run.BaseBranch, "") ||
			slices.ContainsFunc(onward, func(branch string) bool { return holds(branch, run.BaseCommit) })
		if !held && doubt == "" && bounded.Err() != nil {
			doubt = mergeNotInTime
		}
		return held
	}
	if landed() {
		return true, ""
	}
	by, bounded := ctx.Value(landedByKey{}).(time.Time)
	if !refresh || s.cfg.Services.Mirrors == nil || bounded && time.Until(by) < s.cfg.closeLimits.fetch {
		return false, doubt
	}
	fetched, started := s.refreshLanded(ctx, run.WorkspaceID)
	// At least a millisecond, so a fetch that ended is always seen.
	timeout := time.NewTimer(max(time.Until(started.Add(s.cfg.closeLimits.fetch)), time.Millisecond))
	defer timeout.Stop()
	select {
	case <-fetched:
		merged = landed()
		return merged, doubt
	case <-timeout.C:
		return false, doubt
	}
}

// refreshLanded starts a fetch of ws's base branch when one is due
// (claimLandedRefresh). It returns when the last one started and what is
// closed once it ended, which every check that runs beside it waits for.
func (s *Server) refreshLanded(ctx context.Context, ws domain.WorkspaceID) (<-chan struct{}, time.Time) {
	claimed := s.claimLandedRefresh(ws)
	s.landedMu.Lock()
	fetched, started := s.landedFetched[ws], s.landedRefreshed[ws]
	s.landedMu.Unlock()
	if claimed {
		go func() {
			defer close(fetched)
			// A failed fetch is kept on the workspace's mirror, where its
			// settings show it; the check answers from what the server has.
			_ = s.cfg.Services.Mirrors.WarmAhead(ctx, ws)
		}()
	}
	return fetched, started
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
// counts the caller's as started: the caller closes its landedFetched.
func (s *Server) claimLandedRefresh(ws domain.WorkspaceID) bool {
	s.landedMu.Lock()
	defer s.landedMu.Unlock()
	now := time.Now()
	if now.Sub(s.landedRefreshed[ws]) < landedRefreshEvery {
		return false
	}
	if s.landedRefreshed == nil {
		s.landedRefreshed, s.landedFetched = make(map[domain.WorkspaceID]time.Time), make(map[domain.WorkspaceID]chan struct{})
	}
	s.landedRefreshed[ws], s.landedFetched[ws] = now, make(chan struct{})
	return true
}

var protectedWarning = protocol.CloseWarning{Kind: protocol.CloseWarningProtected, Detail: protectedDetail}

func (s *Server) awaitedWarnings(ctx context.Context, actor permissions.Actor, known map[domain.RunID]*domain.Run, waiters []domain.RunID) []protocol.CloseWarning {
	if len(waiters) == 0 {
		return nil
	}
	ids, labels, others := s.visibleRuns(ctx, actor, known, waiters, false)
	return []protocol.CloseWarning{{Kind: protocol.CloseWarningAwaited, RunIDs: ids, OtherSessions: others, Detail: awaitedDetail(labels)}}
}

// visibleRuns is the IDs and labels of the runs in ids that actor reaches;
// the rest are counted only, last and in the labels as "other sessions". It reads each run once
// per check: known holds what the check already read, and a nil entry a
// run with no record yet. With queued set, ids are the checked run's
// subsessions and such a run is one still queued under it; otherwise it
// was deleted and is left out.
func (s *Server) visibleRuns(ctx context.Context, actor permissions.Actor, known map[domain.RunID]*domain.Run, ids []domain.RunID, queued bool) ([]string, string, int) {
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
	hidden := len(ids) - len(visible)
	if hidden > 0 {
		labels = append(labels, fmt.Sprintf("%d other %s", hidden, plural(hidden, "session", "sessions")))
	}
	return visible, strings.Join(labels, ", "), hidden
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
	warnings, _, perr := s.closeWarnings(ctx, actor, id, closeAsk{outcome: domain.RunCompleted})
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
