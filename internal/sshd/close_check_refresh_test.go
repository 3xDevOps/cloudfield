package sshd

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	githubservice "github.com/3xDevOps/cloudfield/internal/github"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// prAnswers answers each pull request by number, one without an answer only
// when its read is given up, and notes the reads.
type prAnswers struct {
	*githubRepositoryFixture
	mu       sync.Mutex
	answers  map[int]string
	failing  map[int]bool
	reads    []string
	now, max int
}

func (f *prAnswers) PullRequest(ctx context.Context, member domain.MemberID, repo string, number int) (githubservice.Account, githubservice.PullRequest, error) {
	f.mu.Lock()
	f.reads = append(f.reads, fmt.Sprintf("%s %s#%d", member, repo, number))
	f.now++
	f.max = max(f.max, f.now)
	state, fails := f.answers[number], f.failing[number]
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.now--
		f.mu.Unlock()
	}()
	if fails {
		return githubservice.Account{}, githubservice.PullRequest{}, errors.New("github: API request: HTTP 502 Bad Gateway")
	}
	if state == "" {
		<-ctx.Done()
		return githubservice.Account{}, githubservice.PullRequest{}, ctx.Err()
	}
	time.Sleep(10 * time.Millisecond)
	pr := githubservice.PullRequest{URL: githubservice.PullRequestLink(repo, number), State: state, BaseRef: "main"}
	if state == "merged" {
		now := time.Now()
		pr.MergedAt = &now
	}
	return f.account, pr, nil
}

func (f *prAnswers) taken() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := slices.Clone(f.reads)
	slices.Sort(out)
	f.reads = nil
	return out
}

func newPRAnswers(answers map[int]string, failing ...int) *prAnswers {
	f := &prAnswers{githubRepositoryFixture: newGitHubRepositoryFixture(), answers: answers, failing: map[int]bool{}}
	for _, n := range failing {
		f.failing[n] = true
	}
	return f
}

func TestCloseCheckReadsStalePullRequestsAgain(t *testing.T) {
	t.Parallel()
	gh := newPRAnswers(map[int]string{1: "merged", 2: "merged", 3: "open", 5: "merged"}, 4)
	e := newTestEnv(t, func(c *Config) { c.Services.GitHub = gh })
	_, home := addMember(t, e, "Hal", domain.RoleCollaborator, false)
	old := time.Now().Add(-48 * time.Hour).UTC().Truncate(time.Second)
	lead := leadSession(t, e, "lead")
	recordPR(t, e, lead, 1, "open", lead.Branch, "main", old)
	merged := endedSubsession(t, e, lead, "merged", "c1", func(r *domain.Run) { r.HomeMemberID = home.ID })
	recordPR(t, e, merged, 2, "open", merged.Branch, "main", old)
	open := endedSubsession(t, e, lead, "open", "c2", nil)
	recordPR(t, e, open, 3, "open", open.Branch, "main", old)
	failing := endedSubsession(t, e, lead, "failing", "c3", nil)
	recordPR(t, e, failing, 4, "open", failing.Branch, "main", old)
	fresh := endedSubsession(t, e, lead, "fresh", "c4", nil)
	recordPR(t, e, fresh, 5, "open", fresh.Branch, "main", time.Now().Add(-prRefreshEvery/2))
	recordPR(t, e, fresh, 6, "closed", fresh.Branch, "main", old)
	sub, err := e.bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Run: merged.ID, Types: []events.Type{events.TypeRunPR}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })

	// Archiving reads the same warnings as recorded.
	actor, err := resolveActor(t.Context(), e.store, e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, perr := e.srv.closeWarnings(t.Context(), actor, lead.ID, ""); perr != nil {
		t.Fatal(perr)
	}
	if got := gh.taken(); len(got) != 0 {
		t.Fatalf("reads outside run.close_check = %q, want none", got)
	}

	check := closeCheckOf(t, e, lead)
	want := []string{"subsessions", "open pull_request", "failing pull_request", "fresh pull_request"}
	if got := warningsOf(check, merged, open, failing, fresh); !reflect.DeepEqual(got, want) {
		t.Fatalf("warnings = %q, want %q", got, want)
	}
	me := string(e.member.ID)
	reads := []string{me + " acme/api#1", string(home.ID) + " acme/api#2", me + " acme/api#3", me + " acme/api#4"}
	slices.Sort(reads)
	if got := gh.taken(); !reflect.DeepEqual(got, reads) {
		t.Errorf("reads = %q, want each stale open pull request once with its session's home login %q", got, reads)
	}
	if at, parseErr := time.Parse(time.RFC3339, check.Warnings[1].ObservedAt); parseErr != nil || time.Since(at) > time.Minute {
		t.Errorf("the open pull request was last checked %q, want now", check.Warnings[1].ObservedAt)
	}
	if got := check.Warnings[2].ObservedAt; got != old.Format(time.RFC3339) {
		t.Errorf("the pull request whose read failed was last checked %q, want still %s", got, old.Format(time.RFC3339))
	}
	prs, err := e.db.RunPullRequests(t.Context(), merged.ID)
	if err != nil || len(prs) != 1 || prs[0].State != "merged" || prs[0].MergedAt == nil {
		t.Errorf("recorded = %+v (%v), want merged", prs, err)
	}
	waitForPayload(t, sub, "run.pr of #2", func(p events.Payload) bool {
		got, ok := p.(events.RunPRPayload)
		return ok && got.Number == 2 && got.State == "merged"
	})

	closeCheckOf(t, e, lead)
	if got, again := gh.taken(), []string{me + " acme/api#4"}; !reflect.DeepEqual(got, again) {
		t.Errorf("reads of a second check = %q, want only the failed one %q", got, again)
	}
}

func TestCloseCheckBoundsItsPullRequestReads(t *testing.T) {
	t.Parallel()
	answers := map[int]string{}
	for n := 1; n <= 30; n++ {
		answers[n] = "merged"
	}
	gh := newPRAnswers(answers)
	e := newTestEnv(t, func(c *Config) { c.Services.GitHub = gh })
	lead := leadSession(t, e, "lead")
	for n := 1; n <= 30; n++ {
		recordPR(t, e, lead, n, "open", lead.Branch, "main", time.Now().Add(-time.Duration(n)*time.Hour))
	}
	check := closeCheckOf(t, e, lead)
	if got := len(gh.taken()); got != prRefreshReads || len(check.Warnings) != 30-prRefreshReads {
		t.Fatalf("%d reads and %d warnings, want %d reads and the rest still warning", got, len(check.Warnings), prRefreshReads)
	}
	if gh.max > prRefreshAtOnce || gh.max < 2 {
		t.Errorf("%d reads at once, want 2 to %d", gh.max, prRefreshAtOnce)
	}
	if check = closeCheckOf(t, e, lead); len(check.Warnings) != 0 {
		t.Errorf("a second check still warns: %+v, want it to read those the first left", check.Warnings)
	}

	slow := leadSession(t, e, "slow")
	observed := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	recordPR(t, e, slow, 99, "open", slow.Branch, "main", observed)
	started := time.Now()
	check = closeCheckOf(t, e, slow)
	if took := time.Since(started); took > prRefreshWait+3*time.Second {
		t.Errorf("a check whose pull request read does not answer took %s, want about %s", took, prRefreshWait)
	}
	if len(check.Warnings) != 1 || check.Warnings[0].ObservedAt != observed.Format(time.RFC3339) {
		t.Errorf("warnings = %+v, want the pull request as last checked", check.Warnings)
	}
}

// A subsession with a repository the viewer does not reach is not read for
// them, and neither is a session itself out of their reach.
func TestCloseCheckReadsNoPullRequestOutOfReach(t *testing.T) {
	t.Parallel()
	w := newScopeWorld(t)
	gh := newPRAnswers(map[int]string{1: "merged", 2: "merged"})
	w.e.srv.cfg.Services.GitHub = gh
	hidden := endedSubsession(t, w.e, w.runUA, "hidden", "c1", func(r *domain.Run) {
		r.Extras = []domain.RunRepo{{WorkspaceID: w.wsB.ID, Name: "b", Path: "/repos/b", BaseBranch: "main"}}
	})
	old := time.Now().Add(-time.Hour)
	recordPR(t, w.e, hidden, 1, "open", hidden.Branch, "main", old)
	recordPR(t, w.e, w.runB, 2, "open", "b", "main", old)
	ids := []string{string(w.runUA.ID), string(w.runB.ID)}
	if err := w.call(t, "U", protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: ids}, nil); err != nil {
		t.Fatal(err)
	}
	if got := gh.taken(); len(got) != 0 {
		t.Fatalf("U's check read %q, want none", got)
	}
	if err := w.call(t, "S", protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: ids}, nil); err != nil {
		t.Fatal(err)
	}
	if got := gh.taken(); len(got) != 2 {
		t.Fatalf("S reaches both and their check read %q, want 2 reads", got)
	}
}

// Pull requests that keep failing to read do not hold the cap: one not yet
// tried goes before them.
func TestCloseCheckReadsPastFailingPullRequests(t *testing.T) {
	t.Parallel()
	failing := make([]int, prRefreshReads)
	for i := range failing {
		failing[i] = i + 1
	}
	last := prRefreshReads + 1
	gh := newPRAnswers(map[int]string{last: "merged"}, failing...)
	e := newTestEnv(t, func(c *Config) { c.Services.GitHub = gh })
	lead := leadSession(t, e, "lead")
	for n := 1; n <= last; n++ {
		recordPR(t, e, lead, n, "open", lead.Branch, "main", time.Now().Add(-48*time.Hour+time.Duration(n)*time.Minute))
	}
	for i, want := range []int{last, last - 1, last - 1} {
		if check := closeCheckOf(t, e, lead); len(check.Warnings) != want {
			t.Errorf("check %d has %d warnings, want %d", i+1, len(check.Warnings), want)
		}
		if got := len(gh.taken()); got != prRefreshReads {
			t.Errorf("check %d read %d pull requests, want %d", i+1, got, prRefreshReads)
		}
	}
}

// stuckWrites is a store whose observations wait for release.
type stuckWrites struct {
	store.Store
	store.IdentityStore
	writing, release chan struct{}
}

func (s stuckWrites) ObserveRunPullRequest(ctx context.Context, pr *store.RunPullRequest) error {
	close(s.writing)
	<-s.release
	return s.Store.ObserveRunPullRequest(ctx, pr)
}

// A database that is slow to write holds a check no longer than GitHub
// does; the write ends behind it, before the server has closed.
func TestCloseCheckDoesNotWaitForASlowPullRequestWrite(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.Services.GitHub = newPRAnswers(map[int]string{1: "merged"}) })
	lead := leadSession(t, e, "lead")
	recordPR(t, e, lead, 1, "open", lead.Branch, "main", time.Now().Add(-time.Hour))
	stuck := stuckWrites{Store: e.store, IdentityStore: e.db, writing: make(chan struct{}), release: make(chan struct{})}
	e.srv.cfg.Store = stuck
	actor, err := resolveActor(t.Context(), e.store, e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	returned := make(chan struct{})
	started := time.Now()
	go func() {
		defer close(returned)
		e.srv.refreshPullRequests(t.Context(), actor, []string{string(lead.ID)})
	}()
	<-stuck.writing
	select {
	case <-returned:
		if took := time.Since(started); took < prRefreshWait/2 {
			t.Errorf("the refresh returned after %s, before its write or its wait ended", took)
		}
	case <-time.After(prRefreshWait + 2*time.Second):
		t.Error("the refresh still waits for its write")
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		_ = e.srv.Close()
	}()
	select {
	case <-closed:
		t.Error("the server closed over a write still running")
	case <-time.After(200 * time.Millisecond):
	}
	close(stuck.release)
	<-closed
	<-returned
	prs, err := e.db.RunPullRequests(t.Context(), lead.ID)
	if err != nil || len(prs) != 1 || prs[0].State != "merged" {
		t.Errorf("recorded = %+v (%v), want the write done", prs, err)
	}
}
