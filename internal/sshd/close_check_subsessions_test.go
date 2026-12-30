package sshd

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func leadSession(t *testing.T, e *testEnv, title string) *domain.Run {
	t.Helper()
	r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: title, Title: title, Harness: "claude", Mode: domain.LaunchTUI,
		Status: domain.RunRunning, Branch: "cloudfield/" + title, BaseBranch: "main", BaseCommit: "aaaa"}
	if err := e.db.CreateRun(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	return r
}

// endedSubsession is a completed subsession of parent, forked from its
// branch, whose last commit is commit.
func endedSubsession(t *testing.T, e *testEnv, parent *domain.Run, title, commit string, mod func(*domain.Run)) *domain.Run {
	t.Helper()
	ctx := t.Context()
	c, _, err := e.db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID),
		WorkspaceID: parent.WorkspaceID, OwnerID: parent.MemberID, AccountID: parent.MemberID, Harness: "claude", Mode: domain.LaunchTUI,
		Purpose: "help", Task: "help", IdempotencyKey: title, RequestHash: "h"})
	if err != nil {
		t.Fatal(err)
	}
	r := &domain.Run{ID: c.RunID, ParentRunID: parent.ID, WorkspaceID: parent.WorkspaceID, MemberID: parent.MemberID, Task: title, Title: title,
		Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunCompleted, Branch: "cloudfield/" + title, BaseBranch: parent.Branch,
		BaseCommit: "aaaa", LastCommit: commit, LastCommitAt: time.Now().Add(-2 * time.Hour)}
	if mod != nil {
		mod(r)
	}
	if err = e.db.CreateRunWithID(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err = e.db.SetChildState(ctx, c.RunID, domain.ChildStarted, "", domain.ChildQueued, domain.ChildLaunching); err != nil {
		t.Fatal(err)
	}
	return r
}

func recordPR(t *testing.T, e *testEnv, run *domain.Run, number int, state, head, base string, observed time.Time) {
	t.Helper()
	if err := e.db.RecordRunPullRequest(t.Context(), &store.RunPullRequest{RunID: run.ID, Repository: "acme/api", Number: number,
		URL: fmt.Sprintf("https://github.com/acme/api/pull/%d", number), State: state, HeadBranch: head, BaseBranch: base, ObservedAt: observed}); err != nil {
		t.Fatal(err)
	}
}

// warningsOf is what a close check warns of, as "<session title> <kind>".
func warningsOf(check protocol.RunCloseCheck, runs ...*domain.Run) []string {
	out := []string{}
	for _, w := range check.Warnings {
		who := w.Subsession
		for _, r := range runs {
			if string(r.ID) == who {
				who = r.Title
			}
		}
		out = append(out, strings.TrimSpace(who+" "+w.Kind))
	}
	return out
}

func TestCloseCheckFindsASubsessionsWorkPastItsParentsBranch(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	lead := leadSession(t, e, "lead")
	squashed := endedSubsession(t, e, lead, "squashed", "c1", nil)
	recordPR(t, e, squashed, 1, "closed", squashed.Branch, "main", time.Now())
	nested := endedSubsession(t, e, squashed, "nested", "c2", nil)
	endedSubsession(t, e, lead, "shared", "c3", func(r *domain.Run) { r.WorkingBranch = "feature" })
	released := endedSubsession(t, e, lead, "released", "c4", func(r *domain.Run) { r.WorkingBranch = "hotfix" })
	recordPR(t, e, released, 4, "merged", "hotfix", "release", time.Now())
	for _, commit := range []string{"c1", "c2", "c3"} {
		e.git.land(commit)
	}
	e.git.landOn("release", "c4")
	if check := closeCheckOf(t, e, lead); len(check.Warnings) != 0 {
		t.Fatalf("warnings = %+v, want none: a base branch above each subsession's own holds its work", check.Warnings)
	}
	if check := closeCheckOf(t, e, nested); len(check.Warnings) != 0 || !check.MergedPullRequest {
		t.Fatalf("a nested subsession's own check = %+v, want its work merged", check)
	}

	// Among them, work no base branch holds still warns, each alone.
	lost := endedSubsession(t, e, lead, "lost", "c5", nil)
	recordPR(t, e, lost, 5, "closed", lost.Branch, "main", time.Now())
	unshared := endedSubsession(t, e, lead, "unshared", "c6", func(r *domain.Run) { r.WorkingBranch = "feature" })
	unread := endedSubsession(t, e, lead, "unread", "unreadable", nil)
	// The branch its first pull request came from holds its commit, and a
	// second one merged into that branch, not into a base.
	stacked := endedSubsession(t, e, lead, "stacked", "c7", nil)
	recordPR(t, e, stacked, 7, "closed", "stack", "main", time.Now())
	merged := time.Now().Add(-3 * time.Hour)
	if err := e.db.RecordRunPullRequest(t.Context(), &store.RunPullRequest{RunID: stacked.ID, Repository: "acme/api", Number: 8, State: "merged",
		HeadBranch: "stack-2", BaseBranch: "stack", MergedAt: &merged, ObservedAt: merged}); err != nil {
		t.Fatal(err)
	}
	e.git.landOn("stack", "c7")
	check := closeCheckOf(t, e, lead)
	got := warningsOf(check, lost, unshared, unread, stacked)
	if want := []string{"subsessions", "lost unmerged_work", "unshared unmerged_work", "unread unmerged_work", "stacked unmerged_work"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("warnings = %q, want %q", got, want)
	}
	if want := "Commits on cloudfield/lost are not merged into cloudfield/lead. The branch stays; merge it or open a pull request"; check.Warnings[1].Detail != want {
		t.Errorf("detail = %q, want %q", check.Warnings[1].Detail, want)
	}
	if want := "Merge not confirmed for work on feature. Cloudfield backup: cloudfield/unshared. The branch stays; merge it or open a pull request"; check.Warnings[2].Detail != want {
		t.Errorf("detail = %q, want %q", check.Warnings[2].Detail, want)
	}
}

type countingGit struct {
	*fakeGit
	asked []string
	left  []time.Duration
}

func (g *countingGit) Landed(ctx context.Context, _ domain.WorkspaceID, base, tip, since string) (bool, error) {
	by, _ := ctx.Deadline()
	g.asked, g.left = append(g.asked, strings.TrimSpace(base+" "+tip+" "+since)), append(g.left, time.Until(by))
	time.Sleep(20 * time.Millisecond)
	return false, nil
}

func TestWorkMergedReadsEveryBranchInOneSessionsTime(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	lead := leadSession(t, e, "lead")
	run := endedSubsession(t, e, lead, "kid", "c1", nil)
	git := &countingGit{fakeGit: e.git}
	s := &Server{cfg: Config{Git: git, Store: e.store, closeLimits: roomyCloseLimits}}
	prs := []*store.RunPullRequest{
		{State: "merged", HeadBranch: "x", BaseBranch: "main", MergedAt: &time.Time{}},
		{State: "merged", HeadBranch: "x", BaseBranch: "release", MergedAt: &time.Time{}},
		{State: "closed", HeadBranch: "x", BaseBranch: "dropped"},
		{State: "merged", HeadBranch: "x", BaseBranch: "docs", RepoWorkspace: "ws-other"},
	}
	if merged, _ := s.workMerged(t.Context(), run, prs, false); merged {
		t.Fatal("work no branch holds reads as merged")
	}
	if want := []string{"cloudfield/lead c1", "main c1 aaaa", "release c1 aaaa"}; !reflect.DeepEqual(git.asked, want) {
		t.Fatalf("asked %q, want each branch once: %q", git.asked, want)
	}
	if git.left[2] > roomyCloseLimits.session-40*time.Millisecond {
		t.Fatalf("the third branch had %s, want what the first two left of %s", git.left[2], roomyCloseLimits.session)
	}
}

// Edits the final commit could not save are in no commit, so the merge of
// what was committed before them says nothing of them.
func TestCloseCheckWarnsOfASubsessionsUnpublishedWork(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	lead := leadSession(t, e, "lead")
	kept := endedSubsession(t, e, lead, "kept", "c1", nil)
	endedSubsession(t, e, lead, "saved", "c1", nil)
	e.git.land("c1")
	e.runs.mu.Lock()
	e.runs.refusals = map[domain.RunID][]protocol.PublishRefusal{kept.ID: {{Branch: kept.Branch, Outcome: string(domain.PublishCommitFailed), Kept: true, Error: "pre-commit hook failed"}}}
	e.runs.mu.Unlock()
	want := []protocol.CloseWarning{
		{Kind: protocol.CloseWarningSubsessions, RunIDs: []string{string(kept.ID)}, EndedRunIDs: []string{string(kept.ID)}, Detail: "1 subsession close with it: " + string(kept.ID) + " (kept)"},
		{Kind: protocol.CloseWarningUnpublished, Subsession: string(kept.ID),
			Detail: "Checkout kept for branch cloudfield/kept: pre-commit hook failed. Resume the session to save what it holds, or discard it and lose that work"},
	}
	if check := closeCheckOf(t, e, lead); !reflect.DeepEqual(check.Warnings, want) {
		t.Fatalf("warnings = %+v, want %+v", check.Warnings, want)
	}
	e.runs.mu.Lock()
	e.runs.refusalsErr = errors.New("database is locked")
	e.runs.mu.Unlock()
	var res protocol.RunCloseCheckResult
	if err := controlClient(t, e).Call(protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: []string{string(lead.ID)}}, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Runs) != 1 || res.Runs[0].Error == nil {
		t.Fatalf("a check that cannot read them = %+v, want its error", res.Runs)
	}
}

func TestReviewFinishedSecondPullRequest(t *testing.T) {
	e := newTestEnv(t, nil)
	parent := finishedRun(t, e, "parent", e.member.ID, false)
	child := endedSubsession(t, e, parent, "child", "aaaa", nil)
	recordPR(t, e, child, 1, "open", child.Branch, "main", time.Now())
	row := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{})[parent.ID]
	if len(row.Acknowledge) != 2 || row.Warnings[1].Number != 1 {
		t.Fatalf("first check = %+v", row)
	}
	recordPR(t, e, child, 2, "open", child.Branch, "main", time.Now())
	done := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{Close: []protocol.ReviewFinishedClose{row.Shown(true)}})[parent.ID]
	if done.Closed || done.Error == nil || len(done.Acknowledge) != 3 {
		t.Fatalf("close after a second pull request = %+v", done)
	}
}
