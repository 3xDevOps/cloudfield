package sshd

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	githubservice "github.com/cloudfield-ai/cloudfield/internal/github"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// agentPRSession is a session on the workspace acme/api, at lastCommit
// over its base aaaa, and an extra repository acme/lib; its container
// mounted the home of home.
func agentPRSession(t *testing.T, e *testEnv, home domain.MemberID, lastCommit string) *domain.Run {
	t.Helper()
	ctx := context.Background()
	lib := &domain.Workspace{Name: "lib", BaseBranch: "main"}
	if err := e.db.CreateWorkspace(ctx, lib); err != nil {
		t.Fatal(err)
	}
	for ws, origin := range map[domain.WorkspaceID]string{e.ws.ID: "https://github.com/Acme/API.git", lib.ID: "git@github.com:acme/lib.git"} {
		if err := e.db.SetWorkspaceOrigin(ctx, ws, origin); err != nil {
			t.Fatal(err)
		}
	}
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, HomeMemberID: home, Task: "fix", Harness: "claude", Mode: domain.LaunchTUI,
		Status: domain.RunRunning, Branch: "cloudfield/run-fix", BaseBranch: "main", BaseCommit: "aaaa", LastCommit: lastCommit, LastCommitAt: time.Now().Add(-time.Hour),
		Extras: []domain.RunRepo{{WorkspaceID: lib.ID, Name: "lib", Path: "/repos/lib", BaseBranch: "main"}}}
	if err := e.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	return run
}

func closeCheckOf(t *testing.T, e *testEnv, run *domain.Run) protocol.RunCloseCheck {
	t.Helper()
	var res protocol.RunCloseCheckResult
	if err := controlClient(t, e).Call(protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: []string{string(run.ID)}}, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Runs) != 1 || res.Runs[0].Error != nil {
		t.Fatalf("run.close_check = %+v", res.Runs)
	}
	return res.Runs[0]
}

func agentReport(t *testing.T, e *testEnv, run *domain.Run) {
	t.Helper()
	if _, err := e.bus.Publish(context.Background(), events.Event{WorkspaceID: run.WorkspaceID, RunID: run.ID,
		Payload: events.TimelinePayload{Kind: events.TimelineReport, Outcome: protocol.CoordOutcomeWaiting}}); err != nil {
		t.Fatal(err)
	}
}

// forgetPRSearch ends the minute of run's last search, so the next report
// or check searches at once.
func forgetPRSearch(e *testEnv, run *domain.Run) {
	e.srv.prMu.Lock()
	defer e.srv.prMu.Unlock()
	delete(e.srv.prSearched, run.ID)
}

func recordedPRs(t *testing.T, e *testEnv, run *domain.Run) []string {
	t.Helper()
	recorded, err := e.db.RunPullRequests(context.Background(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range recorded {
		out = append(out, fmt.Sprintf("%s#%d", p.Repository, p.Number))
	}
	return out
}

func (f *githubRepositoryFixture) searches() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.lookups)
}

// timedSearches notes when each search ran, and the test's reports, in
// milliseconds since start. Its first search does not return before
// release is closed; GitHub takes longer to answer each later one than the
// shortened minute of the tests.
type timedSearches struct {
	*githubRepositoryFixture
	start   time.Time
	release chan struct{}
	asked   atomic.Int32
	mu      sync.Mutex
	log     []string
}

func (f *timedSearches) note(what string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, fmt.Sprintf("%dms %s", time.Since(f.start).Milliseconds(), what))
}

func (f *timedSearches) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.log)
}

func (f *timedSearches) SessionPullRequests(ctx context.Context, member domain.MemberID, run domain.RunID) ([]githubservice.SessionPullRequest, error) {
	first := f.asked.Add(1) == 1
	if !first {
		select {
		case <-time.After(1500 * time.Millisecond):
		case <-ctx.Done():
			f.note(fmt.Sprintf("search cut short: %v", ctx.Err()))
			return nil, ctx.Err()
		}
	}
	prs, err := f.githubRepositoryFixture.SessionPullRequests(ctx, member, run)
	f.note(fmt.Sprintf("search found %d, error %v", len(prs), err))
	if first {
		<-f.release
	}
	return prs, err
}

// A pull request the agent opened with gh is recorded for its session
// when it reports, with its title and branches, found with the GitHub
// login of the session's home; the close check then reads it, and a check
// after a minute finds its merge.
func TestAgentPullRequestsAreRecordedForTheirSession(t *testing.T) {
	t.Parallel()
	gh := newGitHubRepositoryFixture()
	gh.pr = githubservice.PullRequest{Draft: true, HeadRef: "fix-login", BaseRef: "main"}
	e := newTestEnv(t, func(c *Config) { c.Services.GitHub = gh })
	ctx := context.Background()
	_, home := addMember(t, e, "Hal", domain.RoleCollaborator, false)
	run := agentPRSession(t, e, home.ID, "bbbb")
	opened := time.Now().Add(-30 * time.Minute).UTC().Truncate(time.Second)
	pr := func(repo string, number int, created time.Time) githubservice.SessionPullRequest {
		return githubservice.SessionPullRequest{Repository: repo, Number: number, CreatedAt: created,
			PullRequest: githubservice.PullRequest{URL: fmt.Sprintf("https://github.com/%s/pull/%d", repo, number), State: "open", Title: fmt.Sprintf("Fix %d", number)}}
	}
	gh.session = []githubservice.SessionPullRequest{pr("acme/api", 7, opened), pr("acme/lib", 2, opened.Add(time.Minute)), pr("acme/other", 9, opened)}
	sub, err := e.bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Run: run.ID, Types: []events.Type{events.TypeRunPR}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })

	agentReport(t, e, run)
	for _, number := range []int{7, 2} {
		waitForPayload(t, sub, fmt.Sprintf("run.pr of #%d", number), func(p events.Payload) bool {
			got, ok := p.(events.RunPRPayload)
			return ok && got.Number == number && got.State == "open"
		})
	}
	recorded, err := e.db.RunPullRequests(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range recorded {
		got = append(got, fmt.Sprintf("%s %s#%d %s %s %q %s into %s draft %v", p.RepoWorkspace, p.Repository, p.Number, p.State, p.URL, p.Title, p.HeadBranch, p.BaseBranch, *p.Draft))
	}
	want := []string{
		string(run.Extras[0].WorkspaceID) + ` acme/lib#2 open https://github.com/acme/lib/pull/2 "Fix 2" fix-login into main draft true`,
		` acme/api#7 open https://github.com/acme/api/pull/7 "Fix 7" fix-login into main draft true`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("recorded pull requests = %q, want %q: the session's own repositories only, newest first", got, want)
	}
	searched := []string{fmt.Sprintf("search %s %s", home.ID, run.ID), fmt.Sprintf("%s acme/api#7", home.ID), fmt.Sprintf("%s acme/lib#2", home.ID)}
	if got := gh.searches(); !reflect.DeepEqual(got, searched) {
		t.Errorf("GitHub reads = %q, want one search and one read of each pull request's branches, with the login of the session's home %q", got, searched)
	}

	// Two checks within the minute search no more.
	for range 2 {
		check := closeCheckOf(t, e, run)
		var kinds []string
		for _, w := range check.Warnings {
			kinds = append(kinds, w.Kind+" "+w.URL)
		}
		if want := []string{"pull_request https://github.com/acme/lib/pull/2", "pull_request https://github.com/acme/api/pull/7"}; !reflect.DeepEqual(kinds, want) || check.MergedPullRequest {
			t.Errorf("run.close_check = %q merged %v, want the open pull requests and no unmerged work %q", kinds, check.MergedPullRequest, want)
		}
	}
	if got := gh.searches(); !reflect.DeepEqual(got, searched) {
		t.Errorf("GitHub reads after two checks within a minute = %q, want %q", got, searched)
	}

	merged := time.Now().UTC().Truncate(time.Second)
	gh.mu.Lock()
	gh.session[0].State, gh.session[0].MergedAt = "merged", &merged
	gh.pr.State, gh.pr.HeadSHA = "merged", run.LastCommit
	gh.mu.Unlock()
	forgetPRSearch(e, run)
	closeCheckOf(t, e, run)
	waitForPayload(t, sub, "run.pr of the merge", func(p events.Payload) bool {
		got, ok := p.(events.RunPRPayload)
		return ok && got.Number == 7 && got.State == "merged"
	})
	if check := closeCheckOf(t, e, run); !check.MergedPullRequest || len(check.Warnings) != 1 || check.Warnings[0].URL != "https://github.com/acme/lib/pull/2" {
		t.Errorf("run.close_check after the merge = %+v, want merged with only the extra repository's open pull request", check)
	}
	if got, want := gh.searches(), append(slices.Clone(searched), searched[0], searched[1]); !reflect.DeepEqual(got, want) {
		t.Errorf("GitHub reads = %q, want a second search once the minute passed and a read of the merged head %q", got, want)
	}
}

// A home with no GitHub login finds nothing and logs nothing; any other
// failure is logged.
func TestAgentPullRequestSearchFailures(t *testing.T) {
	// Not parallel: captureLogs swaps the process-wide slog default.
	logs := captureLogs(t)
	gh := newGitHubRepositoryFixture()
	e := newTestEnv(t, func(c *Config) { c.Services.GitHub = gh })
	run := agentPRSession(t, e, e.member.ID, "bbbb")
	gh.sessionErr = fmt.Errorf("%w; run cloudfield github connect", githubservice.ErrNoLogin)
	closeCheckOf(t, e, run)
	eventually(t, "the search", func() bool { return len(gh.searches()) == 1 })

	gh.mu.Lock()
	gh.sessionErr = &githubservice.APIError{Status: 502}
	gh.mu.Unlock()
	forgetPRSearch(e, run)
	closeCheckOf(t, e, run)
	eventually(t, "the failed search's warning", func() bool { return strings.Contains(logs.String(), "HTTP 502 Bad Gateway") })
	if got := logs.String(); strings.Count(got, "find the pull requests a session's agent opened") != 1 || strings.Contains(got, "no native gh login") {
		t.Errorf("logs = %q, want one warning, for the failed search only", got)
	}
	if recorded, err := e.db.RunPullRequests(context.Background(), run.ID); err != nil || len(recorded) != 0 {
		t.Errorf("recorded = %+v, %v; want none", recorded, err)
	}
}

// A session whose commits are all in its extra repository, which never
// moves its last commit, has the pull request it opened there recorded.
func TestAgentPullRequestInAnExtraRepositoryIsRecorded(t *testing.T) {
	t.Parallel()
	gh := newGitHubRepositoryFixture()
	e := newTestEnv(t, func(c *Config) { c.Services.GitHub = gh })
	run := agentPRSession(t, e, e.member.ID, "")
	gh.session = []githubservice.SessionPullRequest{{Repository: "acme/lib", Number: 2,
		PullRequest: githubservice.PullRequest{URL: "https://github.com/acme/lib/pull/2", State: "open"}}}
	closeCheckOf(t, e, run)
	eventually(t, "the extra repository's pull request", func() bool { return slices.Equal(recordedPRs(t, e, run), []string{"acme/lib#2"}) })
}

// Reports within a session's minute are not dropped: when it ends the
// session is searched once more, and finds the pull request its agent
// opened meanwhile, though that search takes longer than the tests' minute.
func TestAgentPullRequestOpenedWithinTheMinuteIsRecordedWhenItEnds(t *testing.T) {
	t.Parallel()
	gh := newGitHubRepositoryFixture()
	timed := &timedSearches{githubRepositoryFixture: gh, start: time.Now(), release: make(chan struct{})}
	e := newTestEnv(t, func(c *Config) {
		c.Services.GitHub = timed
		c.prSearchEvery = time.Second
	})
	release := sync.OnceFunc(func() { close(timed.release) })
	t.Cleanup(release)
	run := agentPRSession(t, e, e.member.ID, "bbbb")
	agentReport(t, e, run)
	timed.note("report 1")
	eventually(t, "the first search", func() bool { return len(gh.searches()) == 1 })
	gh.mu.Lock()
	gh.session = []githubservice.SessionPullRequest{{Repository: "acme/api", Number: 7,
		PullRequest: githubservice.PullRequest{URL: "https://github.com/acme/api/pull/7", State: "open"}}}
	gh.mu.Unlock()
	for n := 2; n <= 3; n++ {
		e.srv.prMu.Lock()
		e.srv.prSearched[run.ID] = false
		e.srv.prMu.Unlock()
		agentReport(t, e, run)
		timed.note(fmt.Sprintf("report %d", n))
		eventually(t, "the report to ask for a search", func() bool {
			e.srv.prMu.Lock()
			defer e.srv.prMu.Unlock()
			return e.srv.prSearched[run.ID]
		})
	}
	release()
	for deadline := time.Now().Add(30 * time.Second); !slices.Equal(recordedPRs(t, e, run), []string{"acme/api#7"}); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			e.srv.prMu.Lock()
			again, searching := e.srv.prSearched[run.ID]
			e.srv.prMu.Unlock()
			row, err := e.db.GetRun(context.Background(), run.ID)
			if err != nil {
				t.Fatal(err)
			}
			t.Fatalf("timed out waiting for the pull request opened within the minute\nseen: %s\nprSearched: held %t, again %t\nrecorded: %q\nlast commit %q, base commit %q",
				strings.Join(timed.seen(), "; "), searching, again, recordedPRs(t, e, run), row.LastCommit, row.BaseCommit)
		}
	}
	eventually(t, "the second search's minute to end", func() bool {
		e.srv.prMu.Lock()
		defer e.srv.prMu.Unlock()
		_, searching := e.srv.prSearched[run.ID]
		return !searching
	})
	search := fmt.Sprintf("search %s %s", e.member.ID, run.ID)
	if got, want := gh.searches(), []string{search, search, fmt.Sprintf("%s acme/api#7", e.member.ID)}; !reflect.DeepEqual(got, want) {
		t.Errorf("GitHub reads = %q, want %q: the first report's search, one when its minute ended, and the branches of what it found", got, want)
	}
}

// One search reads the branches of at most prBranchReadsPerSearch pull
// requests; the next reads the rest, and none is read twice.
func TestAgentPullRequestBranchesAreReadOnceAndTenASearch(t *testing.T) {
	t.Parallel()
	gh := newGitHubRepositoryFixture()
	gh.pr = githubservice.PullRequest{HeadRef: "fix", BaseRef: "main"}
	e := newTestEnv(t, func(c *Config) {
		c.Services.GitHub = gh
		c.prSearchEvery = 10 * time.Millisecond
	})
	run := agentPRSession(t, e, e.member.ID, "bbbb")
	for n := 1; n <= prBranchReadsPerSearch+2; n++ {
		gh.session = append(gh.session, githubservice.SessionPullRequest{Repository: "acme/api", Number: n,
			PullRequest: githubservice.PullRequest{URL: fmt.Sprintf("https://github.com/acme/api/pull/%d", n), State: "open"}})
	}
	search := func() []string {
		t.Helper()
		before := len(gh.searches())
		agentReport(t, e, run)
		deadline := time.Now().Add(defaultPRSearchEvery + time.Second)
		for {
			e.srv.prMu.Lock()
			again, searching := e.srv.prSearched[run.ID]
			reads := gh.searches()
			e.srv.prMu.Unlock()
			if !searching && len(reads) > before {
				return reads[before:]
			}
			if time.Now().After(deadline) {
				t.Fatalf("waiting for the search to finish: searching %t, again %t, reads before %d, all reads %q", searching, again, before, reads)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	reads := func(numbers ...int) []string {
		out := []string{fmt.Sprintf("search %s %s", e.member.ID, run.ID)}
		for _, n := range numbers {
			out = append(out, fmt.Sprintf("%s acme/api#%d", e.member.ID, n))
		}
		return out
	}
	for i, want := range [][]string{reads(1, 2, 3, 4, 5, 6, 7, 8, 9, 10), reads(11, 12), reads()} {
		if got := search(); !reflect.DeepEqual(got, want) {
			t.Fatalf("GitHub reads of search %d = %q, want %q", i+1, got, want)
		}
	}
	recorded, err := e.db.RunPullRequests(context.Background(), run.ID)
	if err != nil || len(recorded) != prBranchReadsPerSearch+2 {
		t.Fatalf("recorded = %+v, %v", recorded, err)
	}
	for _, pr := range recorded {
		if pr.HeadBranch != "fix" || pr.BaseBranch != "main" {
			t.Errorf("#%d branches = %q into %q, want fix into main", pr.Number, pr.HeadBranch, pr.BaseBranch)
		}
	}
}

// A search the login's limit held back runs when the session's minute
// ends.
func TestAgentPullRequestSearchHeldBackByTheLoginRunsWhenTheMinuteEnds(t *testing.T) {
	t.Parallel()
	gh := newGitHubRepositoryFixture()
	e := newTestEnv(t, func(c *Config) {
		c.Services.GitHub = gh
		c.prSearchEvery = time.Second
	})
	run := agentPRSession(t, e, e.member.ID, "bbbb")
	spent := rate.NewLimiter(rate.Every(500*time.Millisecond), 1)
	spent.Allow()
	e.srv.prSearches.Store(e.member.ID, spent)
	agentReport(t, e, run)
	eventually(t, "the search held back", func() bool { return len(gh.searches()) == 1 })
}

// GitHub is searched with one login at most prSearchesPerMinute times in
// any minute, and that many times in the first.
func TestPullRequestSearchesOfALoginAreTenAMinute(t *testing.T) {
	t.Parallel()
	limiter := newPRSearchLimiter()
	start := time.Now()
	var allowed []time.Time
	for at := start; at.Before(start.Add(3 * time.Minute)); at = at.Add(100 * time.Millisecond) {
		if limiter.AllowN(at, 1) {
			allowed = append(allowed, at)
		}
	}
	if len(allowed) < prSearchesPerMinute || allowed[prSearchesPerMinute-1].Sub(start) > time.Minute {
		t.Fatalf("searches allowed at %v, want %d in the first minute", allowed, prSearchesPerMinute)
	}
	for i := range len(allowed) - prSearchesPerMinute {
		if span := allowed[i+prSearchesPerMinute].Sub(allowed[i]); span <= time.Minute {
			t.Fatalf("searches %d to %d came within %s, want at most %d in a minute", i+1, i+prSearchesPerMinute+1, span, prSearchesPerMinute)
		}
	}
}
