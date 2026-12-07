package sshd

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	githubservice "github.com/3xDevOps/cloudfield/internal/github"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// agentPRSession is a session with commits on the workspace acme/api and
// an extra repository acme/lib; its container mounted the home of home.
func agentPRSession(t *testing.T, e *testEnv, home domain.MemberID) *domain.Run {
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
		Status: domain.RunRunning, Branch: "aether/run-fix", BaseBranch: "main", BaseCommit: "aaaa", LastCommit: "bbbb", LastCommitAt: time.Now().Add(-time.Hour),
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

func (f *githubRepositoryFixture) searches() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.lookups)
}

// A pull request the agent opened with gh is recorded for its session
// when it reports, found with the GitHub login of the session's home; the
// close check then reads it, and a check after a minute finds its merge.
func TestAgentPullRequestsAreRecordedForTheirSession(t *testing.T) {
	t.Parallel()
	gh := newGitHubRepositoryFixture()
	e := newTestEnv(t, func(c *Config) { c.Services.GitHub = gh })
	ctx := context.Background()
	_, home := addMember(t, e, "Hal", domain.RoleCollaborator, false)
	run := agentPRSession(t, e, home.ID)
	opened := time.Now().Add(-30 * time.Minute).UTC().Truncate(time.Second)
	pr := func(repo string, number int, created time.Time) githubservice.SessionPullRequest {
		return githubservice.SessionPullRequest{Repository: repo, Number: number, CreatedAt: created,
			PullRequest: githubservice.PullRequest{URL: fmt.Sprintf("https://github.com/%s/pull/%d", repo, number), State: "open"}}
	}
	gh.session = []githubservice.SessionPullRequest{pr("acme/api", 7, opened), pr("acme/lib", 2, opened.Add(time.Minute)), pr("acme/other", 9, opened)}
	sub, err := e.bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Run: run.ID, Types: []events.Type{events.TypeRunPR}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })

	if _, err = e.bus.Publish(ctx, events.Event{WorkspaceID: run.WorkspaceID, RunID: run.ID,
		Payload: events.TimelinePayload{Kind: events.TimelineReport, Outcome: protocol.CoordOutcomeWaiting}}); err != nil {
		t.Fatal(err)
	}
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
		got = append(got, fmt.Sprintf("%s %s#%d %s %s", p.RepoWorkspace, p.Repository, p.Number, p.State, p.URL))
	}
	want := []string{
		string(run.Extras[0].WorkspaceID) + " acme/lib#2 open https://github.com/acme/lib/pull/2",
		" acme/api#7 open https://github.com/acme/api/pull/7",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("recorded pull requests = %q, want %q: the session's own repositories only, newest first", got, want)
	}
	searched := []string{fmt.Sprintf("search %s %s", home.ID, run.ID)}
	if got := gh.searches(); !reflect.DeepEqual(got, searched) {
		t.Errorf("GitHub reads = %q, want one search with the login of the session's home %q", got, searched)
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
	gh.mu.Unlock()
	e.srv.prSearched.Delete(run.ID)
	closeCheckOf(t, e, run)
	waitForPayload(t, sub, "run.pr of the merge", func(p events.Payload) bool {
		got, ok := p.(events.RunPRPayload)
		return ok && got.Number == 7 && got.State == "merged"
	})
	if check := closeCheckOf(t, e, run); !check.MergedPullRequest || len(check.Warnings) != 1 || check.Warnings[0].URL != "https://github.com/acme/lib/pull/2" {
		t.Errorf("run.close_check after the merge = %+v, want merged with only the extra repository's open pull request", check)
	}
	if got := gh.searches(); len(got) != 2 {
		t.Errorf("GitHub reads = %q, want a second search once the minute passed", got)
	}
}

// A home with no GitHub login finds nothing and logs nothing; any other
// failure is logged.
func TestAgentPullRequestSearchFailures(t *testing.T) {
	// Not parallel: captureLogs swaps the process-wide slog default.
	logs := captureLogs(t)
	gh := newGitHubRepositoryFixture()
	e := newTestEnv(t, func(c *Config) { c.Services.GitHub = gh })
	run := agentPRSession(t, e, e.member.ID)
	gh.sessionErr = fmt.Errorf("%w; run cloudfield github connect", githubservice.ErrNoLogin)
	closeCheckOf(t, e, run)
	eventually(t, "the search", func() bool { return len(gh.searches()) == 1 })

	gh.mu.Lock()
	gh.sessionErr = &githubservice.APIError{Status: 502}
	gh.mu.Unlock()
	e.srv.prSearched.Delete(run.ID)
	closeCheckOf(t, e, run)
	eventually(t, "the failed search's warning", func() bool { return strings.Contains(logs.String(), "HTTP 502 Bad Gateway") })
	if got := logs.String(); strings.Count(got, "find the pull requests a session's agent opened") != 1 || strings.Contains(got, "no native gh login") {
		t.Errorf("logs = %q, want one warning, for the failed search only", got)
	}
	if recorded, err := e.db.RunPullRequests(context.Background(), run.ID); err != nil || len(recorded) != 0 {
		t.Errorf("recorded = %+v, %v; want none", recorded, err)
	}
}
