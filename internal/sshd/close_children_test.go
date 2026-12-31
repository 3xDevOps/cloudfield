package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// finishedLead is an ended session of the caller's in Finished: review whose
// last commit is commit.
func finishedLead(t *testing.T, e *testEnv, title, commit string) *domain.Run {
	t.Helper()
	r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: title, Title: title, Harness: "claude", Mode: domain.LaunchTUI,
		Status: domain.RunCompleted, Branch: "cloudfield/" + title, BaseBranch: "main", BaseCommit: "aaaa", LastCommit: commit, LastCommitAt: time.Now().Add(-time.Hour)}
	if err := e.db.CreateRun(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.db.SetRunReview(t.Context(), r.ID, domain.ReviewReady, ""); err != nil {
		t.Fatal(err)
	}
	return r
}

// finishedWarningsOf is what Mark all complete's check warns of for run, as
// warningsOf words it.
func finishedWarningsOf(t *testing.T, e *testEnv, run *domain.Run, children ...*domain.Run) []string {
	t.Helper()
	row, ok := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{})[run.ID]
	if !ok || row.Error != nil {
		t.Fatalf("run.review_finished of %s = %+v, listed %v", run.Title, row, ok)
	}
	return warningsOf(protocol.RunCloseCheck{Warnings: row.Warnings}, children...)
}

func TestCloseChecksLeaveOutWorkASessionAboveHolds(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	lead := finishedLead(t, e, "lead", "p1")
	held := endedSubsession(t, e, lead, "held", "c1", nil)
	deep := endedSubsession(t, e, held, "deep", "c2", nil)
	stray := endedSubsession(t, e, lead, "stray", "c3", nil)
	under := endedSubsession(t, e, stray, "under", "c4", nil)
	unread := endedSubsession(t, e, lead, "unread", "unreadable", nil)
	e.git.hold("p1", "c1")
	e.git.hold("c1", "c2")
	e.git.hold("c3", "c4")
	kids := []*domain.Run{held, deep, stray, under, unread}

	// stray's own warning covers what it holds of under.
	if got, want := finishedWarningsOf(t, e, lead, kids...), []string{"subsessions", "stray unmerged_work", "unread unmerged_work"}; !reflect.DeepEqual(got, want) {
		t.Errorf("run.review_finished warns of %q, want %q", got, want)
	}
	if got, want := warningsOf(closeCheckOf(t, e, lead), kids...), []string{"unmerged_work", "subsessions", "stray unmerged_work", "unread unmerged_work"}; !reflect.DeepEqual(got, want) {
		t.Errorf("run.close_check of an unmerged session warns of %q, want %q", got, want)
	}
	e.git.land("p1")
	if got, want := warningsOf(closeCheckOf(t, e, lead), kids...), []string{"subsessions", "stray unmerged_work", "unread unmerged_work"}; !reflect.DeepEqual(got, want) {
		t.Errorf("run.close_check of a merged session warns of %q, want %q", got, want)
	}

	// A session with no commits of its own has no warning to cover one with.
	bare := finishedLead(t, e, "bare", "aaaa")
	kid := endedSubsession(t, e, bare, "kid", "c5", nil)
	e.git.hold("aaaa", "c5")
	if got := finishedWarningsOf(t, e, bare, kid); len(got) != 0 {
		t.Errorf("run.review_finished warns of %q, want none", got)
	}
	if got, want := warningsOf(closeCheckOf(t, e, bare), kid), []string{"subsessions", "kid unmerged_work"}; !reflect.DeepEqual(got, want) {
		t.Errorf("run.close_check warns of %q, want %q", got, want)
	}
}

// That the parent holds a subsession's commits says nothing of its pull
// request, its unsaved edits or who may close it.
func TestReviewFinishedKeepsTheOtherWarningsOfHeldWork(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	lead := finishedLead(t, e, "lead", "p1")
	requested := endedSubsession(t, e, lead, "requested", "c1", nil)
	recordPR(t, e, requested, 1, "open", requested.Branch, "main", time.Now())
	kept := endedSubsession(t, e, lead, "kept", "c1", nil)
	guarded := endedSubsession(t, e, lead, "guarded", "c1", nil)
	if err := e.db.SetRunProtected(t.Context(), guarded.ID, true); err != nil {
		t.Fatal(err)
	}
	e.git.hold("p1", "c1")
	e.runs.mu.Lock()
	e.runs.refusals = map[domain.RunID][]protocol.PublishRefusal{
		kept.ID: {{Branch: kept.Branch, Kept: true, Error: "a stash holds work"}},
		lead.ID: {{Branch: lead.Branch, Error: "push refused"}},
	}
	e.runs.mu.Unlock()
	want := []string{"subsessions", "requested pull_request", "kept unpublished", "guarded protected", "unpublished"}
	if got := finishedWarningsOf(t, e, lead, requested, kept, guarded); !reflect.DeepEqual(got, want) {
		t.Fatalf("warnings = %q, want %q", got, want)
	}
	row := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{})[lead.ID]
	if got, detail := row.Warnings[4].Detail, "Branch cloudfield/lead is not published: push refused. Open the session to publish it again"; got != detail {
		t.Errorf("detail = %q, want %q", got, detail)
	}
}

func TestReviewFinishedReadsSubsessionPullRequestsAgain(t *testing.T) {
	t.Parallel()
	gh := newPRAnswers(map[int]string{1: "merged", 2: "open", 3: "closed", 4: "merged"})
	e := newTestEnv(t, func(c *Config) { c.Services.GitHub = gh })
	old := time.Now().Add(-14 * 24 * time.Hour)
	lead := finishedLead(t, e, "lead", "p1")
	recordPR(t, e, lead, 4, "open", lead.Branch, "main", old)
	merged := endedSubsession(t, e, lead, "merged", "c1", nil)
	recordPR(t, e, merged, 1, "open", merged.Branch, "main", old)
	e.git.land("c1")
	open := endedSubsession(t, e, lead, "open", "c2", nil)
	recordPR(t, e, open, 2, "open", open.Branch, "main", old)
	closed := endedSubsession(t, e, lead, "closed", "c3", nil)
	recordPR(t, e, closed, 3, "open", closed.Branch, "main", old)

	want := []string{"subsessions", "open pull_request", "closed unmerged_work"}
	if got := finishedWarningsOf(t, e, lead, merged, open, closed); !reflect.DeepEqual(got, want) {
		t.Fatalf("warnings = %q, want %q", got, want)
	}
	me := string(e.member.ID)
	if got, reads := gh.taken(), []string{me + " acme/api#1", me + " acme/api#2", me + " acme/api#3"}; !reflect.DeepEqual(got, reads) {
		t.Errorf("reads = %q, want the subsessions' only: %q", got, reads)
	}
}

// A pull request that merged after a subsession's last commit can lack it:
// the subsession pushed, then committed again to its backup only.
func TestReviewFinishedWarnsOfACommitItsMergedPullRequestLacks(t *testing.T) {
	t.Parallel()
	gh := newPRAnswers(map[int]string{1: "merged"})
	e := newTestEnv(t, func(c *Config) { c.Services.GitHub = gh })
	lead := finishedLead(t, e, "lead", "p1")
	kid := endedSubsession(t, e, lead, "kid", "b", nil)
	recordPR(t, e, kid, 1, "open", kid.Branch, "main", time.Now().Add(-time.Hour))
	e.git.land("a")
	for range 2 {
		if got, want := finishedWarningsOf(t, e, lead, kid), []string{"subsessions", "kid unmerged_work"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("warnings = %q, want %q", got, want)
		}
	}
	if got := gh.taken(); len(got) != 1 {
		t.Fatalf("reads = %q, want the pull request read again as merged", got)
	}
	left := roomyCloseLimits.request
	row := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{})[lead.ID]
	if row = e.srv.closeOneFinished(t.Context(), e.member.ID, row.Shown(false), &left); row.Closed || row.Error == nil {
		t.Fatalf("a close that acknowledged nothing = %+v, want refused", row)
	}
	e.git.land("b")
	if got := finishedWarningsOf(t, e, lead, kid); len(got) != 0 {
		t.Fatalf("warnings once main holds the commit = %q, want none", got)
	}
}

// A session above whose own work reads as merged only by when its pull
// request merged has no warning to cover its subsession's.
func TestCloseCheckCoversNothingWithAMergeByTime(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	lead := finishedLead(t, e, "lead", "p1")
	recordPR(t, e, lead, 1, "merged", lead.Branch, "main", time.Now())
	kid := endedSubsession(t, e, lead, "kid", "c1", nil)
	e.git.hold("p1", "c1")
	if got, want := warningsOf(closeCheckOf(t, e, lead), kid), []string{"subsessions", "kid unmerged_work"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("warnings = %q, want %q", got, want)
	}
}

// A live subsession closes with its parent whatever it reported, and what
// it holds outside its commits goes with it.
func TestCloseCheckCountsEveryLiveSubsessionAsOpen(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.git.land("c1")
	lead := leadSession(t, e, "lead")
	var ids []string
	for _, activity := range []domain.RunActivity{domain.ActivityFinished, domain.ActivityAnswered, domain.ActivityFailed, domain.ActivityNeedsYou} {
		kid := endedSubsession(t, e, lead, string(activity), "c1", func(r *domain.Run) { r.Status = domain.RunRunning })
		if _, err := e.db.UpdateRunStatus(t.Context(), kid.ID, domain.RunNeedsAttention, "", activity, nil, nil); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, string(kid.ID))
	}
	endedSubsession(t, e, lead, "ended", "c1", nil)
	check := closeCheckOf(t, e, lead)
	if len(check.Warnings) != 1 || check.Warnings[0].Count != len(ids) || !slices.Equal(check.Warnings[0].RunIDs, ids) || len(check.Warnings[0].EndedRunIDs) != 0 {
		t.Fatalf("warnings = %+v, want the four live subsessions open and nothing of the ended one", check.Warnings)
	}
}

// gaugedGit notes how many reads run at once. The first waits for a second
// beside it, so checks that run side by side always show it.
type gaugedGit struct {
	*fakeGit
	gauge    sync.Mutex
	now, max int
	beside   chan struct{}
}

func (g *gaugedGit) Landed(ctx context.Context, ws domain.WorkspaceID, base, tip, since string) (bool, error) {
	g.gauge.Lock()
	g.now++
	if g.max < 2 && g.now == 2 {
		close(g.beside)
	}
	g.max = max(g.max, g.now)
	beside := g.beside
	g.gauge.Unlock()
	select {
	case <-beside:
	case <-time.After(30 * time.Second):
	}
	defer func() {
		g.gauge.Lock()
		g.now--
		g.gauge.Unlock()
	}()
	return g.fakeGit.Landed(ctx, ws, base, tip, since)
}

func TestCloseChecksRunSideBySideInOrder(t *testing.T) {
	t.Parallel()
	git := &gaugedGit{beside: make(chan struct{})}
	e := newTestEnv(t, func(c *Config) {
		git.fakeGit = c.Git.(*fakeGit)
		c.Git = git
	})
	var ids, warned []string
	for i := range 12 {
		lead := finishedLead(t, e, fmt.Sprintf("lead-%d", i), "")
		ids = append(ids, string(lead.ID))
		for j := range 4 {
			kid := endedSubsession(t, e, lead, fmt.Sprintf("kid-%d-%d", i, j), fmt.Sprintf("c%d-%d", i, j), nil)
			if j == 1 {
				git.land(kid.LastCommit)
				continue
			}
			warned = append(warned, string(lead.ID)+" "+string(kid.ID))
		}
	}
	inOrder := func(method string, rows []protocol.RunCloseCheck) {
		t.Helper()
		var gotIDs, gotWarned []string
		for _, row := range rows {
			gotIDs = append(gotIDs, row.RunID)
			for _, w := range row.Warnings {
				if w.Subsession != "" {
					gotWarned = append(gotWarned, row.RunID+" "+w.Subsession)
				}
			}
		}
		if !slices.Equal(gotIDs, ids) || !slices.Equal(gotWarned, warned) {
			t.Errorf("%s lists %q warning of %q, want %q and %q", method, gotIDs, gotWarned, ids, warned)
		}
		git.gauge.Lock()
		defer git.gauge.Unlock()
		if git.max < 2 || git.max > closeChecksAtOnce {
			t.Errorf("%s made %d reads at once, want 2 to %d", method, git.max, closeChecksAtOnce)
		}
		git.max, git.beside = 0, make(chan struct{})
	}
	res, perr := e.srv.runReviewFinished(t.Context(), e.member.ID, json.RawMessage(`{}`))
	if perr != nil {
		t.Fatal(perr)
	}
	var rows []protocol.RunCloseCheck
	for _, row := range res.(protocol.RunReviewFinishedResult).Runs {
		rows = append(rows, protocol.RunCloseCheck{RunID: row.RunID, Warnings: row.Warnings})
	}
	inOrder("run.review_finished", rows)
	var check protocol.RunCloseCheckResult
	if err := controlClient(t, e).Call(protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: ids}, &check); err != nil {
		t.Fatal(err)
	}
	inOrder("run.close_check", check.Runs)
}

// Work not read to the end in time keeps its warning, which says so, and is
// not closed as if it had been found merged.
func TestReviewFinishedKeepsAWarningItsCheckHadNoTimeFor(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	lead := finishedLead(t, e, "lead", "p1")
	endedSubsession(t, e, lead, "kid", "c1", nil)
	e.git.land("c1")
	row := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{})[lead.ID]
	if len(row.Warnings) != 0 {
		t.Fatalf("merged work warns: %+v", row.Warnings)
	}
	var left time.Duration
	row = e.srv.closeOneFinished(t.Context(), e.member.ID, row.Shown(false), &left)
	want := "Could not confirm in time that commits on cloudfield/kid are merged into cloudfield/lead. The branch stays. Check again"
	if row.Closed || row.Error == nil || len(row.Warnings) != 2 || !row.Warnings[1].Unconfirmed || row.Warnings[1].Detail != want {
		t.Fatalf("a close with no time to check = %+v, want refused with %q", row, want)
	}
}

// Closing despite "not merged" is not closing despite "could not confirm",
// nor the reverse.
func TestReviewFinishedAcknowledgesOnlyTheDoubtItShowed(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	lead := finishedLead(t, e, "lead", "p1")
	kid := endedSubsession(t, e, lead, "kid", "c1", nil)
	confirmed, unconfirmed := "unmerged_work/"+string(kid.ID), "unmerged_work/"+string(kid.ID)+":unconfirmed"
	var none time.Duration
	ample := roomyCloseLimits.request
	shown := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{})[lead.ID]
	if !slices.Contains(shown.Acknowledge, confirmed) {
		t.Fatalf("acknowledge = %q, want %q", shown.Acknowledge, confirmed)
	}
	late := e.srv.closeOneFinished(t.Context(), e.member.ID, shown.Shown(true), &none)
	if late.Closed || late.Error == nil || !slices.Contains(late.Acknowledge, unconfirmed) {
		t.Fatalf("acknowledged as not merged, closed with no time to check = %+v, want refused with %q", late, unconfirmed)
	}
	again := e.srv.closeOneFinished(t.Context(), e.member.ID, late.Shown(true), &ample)
	if again.Closed || again.Error == nil || !slices.Contains(again.Acknowledge, confirmed) {
		t.Fatalf("acknowledged as unconfirmed, closed once it is known = %+v, want refused with %q", again, confirmed)
	}
}

// A read that fails says nothing of the work, so its warning says that.
func TestReviewFinishedSaysAFailedReadIsUnconfirmed(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	lead := finishedLead(t, e, "lead", "p1")
	endedSubsession(t, e, lead, "landed", "unreadable", nil)
	endedSubsession(t, e, lead, "held", "unheld", nil)
	endedSubsession(t, e, lead, "looked", "c1", nil)
	warnings := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{})[lead.ID].Warnings
	if len(warnings) != 4 {
		t.Fatalf("warnings = %+v, want the subsessions and one of each", warnings)
	}
	for i, title := range []string{"landed", "held"} {
		w, want := warnings[i+1], "Could not confirm that commits on cloudfield/"+title+" are merged into cloudfield/lead. The branch stays. Check again"
		if !w.Unconfirmed || w.Detail != want {
			t.Errorf("%s = %+v, want unconfirmed with %q", title, w, want)
		}
	}
	if w := warnings[3]; w.Unconfirmed || !strings.HasPrefix(w.Detail, "Commits on cloudfield/looked are not merged") {
		t.Errorf("looked = %+v, want not merged and confirmed", w)
	}
}

// Checks side by side answer from the one fetch they share.
func TestCloseChecksShareABaseBranchFetch(t *testing.T) {
	t.Parallel()
	var e *testEnv
	var fetches atomic.Int32
	e = newTestEnv(t, func(c *Config) {
		c.Services.Mirrors = fetchingMirrors{mirrorRPCFake: &mirrorRPCFake{}, fetch: func() {
			fetches.Add(1)
			time.Sleep(50 * time.Millisecond)
			e.git.land("c1")
		}}
	})
	var ids []string
	for i := range 6 {
		ids = append(ids, string(finishedLead(t, e, fmt.Sprintf("lead-%d", i), "c1").ID))
	}
	var check protocol.RunCloseCheckResult
	if err := controlClient(t, e).Call(protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: ids}, &check); err != nil {
		t.Fatal(err)
	}
	for _, row := range check.Runs {
		if !row.MergedPullRequest || len(row.Warnings) != 0 {
			t.Errorf("%s = %+v, want merged by what the fetch brought", row.RunID, row)
		}
	}
	if got := fetches.Load(); got != 1 {
		t.Errorf("%d fetches, want one", got)
	}
}

func TestCloseChecksKeepWarningsOfUnsuccessfulSubsessions(t *testing.T) {
	for _, status := range []domain.RunStatus{domain.RunFailed, domain.RunInterrupted, domain.RunAbandoned} {
		t.Run(string(status), func(t *testing.T) {
			e := newTestEnv(t, nil)
			parent := finishedLead(t, e, "lead", "aaaa")
			child := endedSubsession(t, e, parent, "child", "saved", func(r *domain.Run) { r.Status = status })
			e.runs.mu.Lock()
			e.runs.refusals = map[domain.RunID][]protocol.PublishRefusal{child.ID: {{Branch: child.Branch, Outcome: string(domain.PublishCommitFailed), Kept: true, Error: "hook failed"}}}
			e.runs.mu.Unlock()
			want := []string{"subsessions", "child unmerged_work", "child unpublished"}
			check := closeCheckOf(t, e, parent)
			if got := warningsOf(check, child); !reflect.DeepEqual(got, want) || check.Warnings[0].Count != 0 {
				t.Errorf("close check = %v, want %v with no live child", got, want)
			}
			if got := finishedWarningsOf(t, e, parent, child); !reflect.DeepEqual(got, want) {
				t.Errorf("review = %v, want %v", got, want)
			}
		})
	}
}
