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

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	githubservice "github.com/cloudfield-ai/cloudfield/internal/github"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
		pr.HeadSHA = "c1"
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
	if _, _, perr := e.srv.closeWarnings(t.Context(), actor, lead.ID, closeAsk{own: true}); perr != nil {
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
	if got := gh.taken(); len(got) != 0 {
		t.Errorf("reads of a second check = %q, want none, the failed one included", got)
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
	const wait = 100 * time.Millisecond
	e.srv.cfg.closeLimits.pullRequests = wait
	started := time.Now()
	check = closeCheckOf(t, e, slow)
	if took := time.Since(started); took > wait+30*time.Second {
		t.Errorf("a check whose pull request read does not answer took %s, want about %s", took, wait)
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

// ageTries makes every try of a pull request by older.
func ageTries(e *testEnv, by time.Duration) {
	e.srv.prMu.Lock()
	defer e.srv.prMu.Unlock()
	for key, at := range e.srv.prTried {
		e.srv.prTried[key] = at.Add(-by)
	}
}

// Pull requests that keep failing to read do not hold the cap: they are
// skipped until their time comes, and then go after one not yet tried.
func TestCloseCheckReadsPastFailingPullRequests(t *testing.T) {
	t.Parallel()
	failing := make([]int, prRefreshReads)
	for i := range failing {
		failing[i] = i + 1
	}
	last := prRefreshReads + 1
	for name, c := range map[string]struct {
		age  time.Duration
		want int
	}{"at once": {0, 1}, "once they are due again": {prRefreshEvery, prRefreshReads}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gh := newPRAnswers(map[int]string{last: "merged"}, failing...)
			e := newTestEnv(t, func(c *Config) { c.Services.GitHub = gh })
			lead := leadSession(t, e, "lead")
			for n := 1; n <= last; n++ {
				recordPR(t, e, lead, n, "open", lead.Branch, "main", time.Now().Add(-48*time.Hour+time.Duration(n)*time.Minute))
			}
			check := closeCheckOf(t, e, lead)
			if got := gh.taken(); len(got) != prRefreshReads || len(check.Warnings) != last {
				t.Fatalf("the first check made %d reads and has %d warnings, want %d and %d", len(got), len(check.Warnings), prRefreshReads, last)
			}
			ageTries(e, c.age)
			check = closeCheckOf(t, e, lead)
			got := gh.taken()
			if len(got) != c.want || !slices.Contains(got, fmt.Sprintf("%s acme/api#%d", e.member.ID, last)) || len(check.Warnings) != last-1 {
				t.Errorf("the second check read %q and has %d warnings, want %d reads, #%d among them, and %d warnings", got, len(check.Warnings), c.want, last, last-1)
			}
		})
	}
}

func TestCloseChecksAtOnceReadAPullRequestOnce(t *testing.T) {
	t.Parallel()
	const prs = 10
	answers := map[int]string{}
	var want []string
	gh := newPRAnswers(answers)
	e := newTestEnv(t, func(c *Config) { c.Services.GitHub = gh })
	lead := leadSession(t, e, "lead")
	for n := 1; n <= prs; n++ {
		answers[n] = "open"
		recordPR(t, e, lead, n, "open", lead.Branch, "main", time.Now().Add(-time.Hour))
		want = append(want, fmt.Sprintf("%s acme/api#%d", e.member.ID, n))
	}
	slices.Sort(want)
	actor, err := resolveActor(t.Context(), e.store, e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	var checks sync.WaitGroup
	for range 8 {
		checks.Go(func() { e.srv.refreshPullRequests(t.Context(), actor, []string{string(lead.ID)}, true) })
	}
	checks.Wait()
	if got := gh.taken(); !reflect.DeepEqual(got, want) {
		t.Errorf("eight checks at once read %q, want each pull request once", got)
	}
}

// The reads spend the home member's GitHub login, so the limit is the
// login's, whichever sessions are checked.
func TestCloseCheckLimitsReadsPerLogin(t *testing.T) {
	t.Parallel()
	answers := map[int]string{}
	gh := newPRAnswers(answers)
	e := newTestEnv(t, func(c *Config) { c.Services.GitHub = gh })
	_, home := addMember(t, e, "Hal", domain.RoleCollaborator, false)
	number := 0
	lead := func(title string, home domain.MemberID) *domain.Run {
		r := leadSession(t, e, title)
		kid := endedSubsession(t, e, r, title+"-kid", "c1", func(r *domain.Run) { r.HomeMemberID = home })
		for range prRefreshReads {
			number++
			answers[number] = "open"
			recordPR(t, e, kid, number, "open", kid.Branch, "main", time.Now().Add(-time.Hour))
		}
		return r
	}
	leads := []*domain.Run{lead("one", home.ID), lead("two", home.ID), lead("three", home.ID)}
	other := lead("other", e.member.ID)
	started := time.Now()
	reads := 0
	for _, r := range leads {
		if check := closeCheckOf(t, e, r); len(check.Warnings) != prRefreshReads+1 {
			t.Errorf("%s has %d warnings, want each pull request's and the subsession's", r.Title, len(check.Warnings))
		}
		reads += len(gh.taken())
	}
	if refilled := int(time.Since(started).Minutes()*prReadsPerMinute) + 1; reads < prReadsAtOnce || reads > prReadsAtOnce+refilled {
		t.Errorf("%d reads with one login, want %d", reads, prReadsAtOnce)
	}
	closeCheckOf(t, e, other)
	if got := len(gh.taken()); got != prRefreshReads {
		t.Errorf("%d reads with another login, want %d", got, prRefreshReads)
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
	e := newTestEnv(t, func(c *Config) {
		c.Services.GitHub = newPRAnswers(map[int]string{1: "merged"})
		c.closeLimits.pullRequests = defaultCloseLimits.pullRequests
	})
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
		e.srv.refreshPullRequests(t.Context(), actor, []string{string(lead.ID)}, true)
	}()
	<-stuck.writing
	select {
	case <-returned:
		if took := time.Since(started); took < defaultCloseLimits.pullRequests/2 {
			t.Errorf("the refresh returned after %s, before its write or its wait ended", took)
		}
	case <-time.After(defaultCloseLimits.pullRequests + 30*time.Second):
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
