package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	githubservice "github.com/cloudfield-ai/cloudfield/internal/github"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runrepo"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestRunPRStatusDefaultsExpectedAndTarget(t *testing.T) {
	fixture, expected := newNativeRepoFixture(t)
	e := newTestEnv(t, func(cfg *Config) { cfg.Services.RunRepo = fixture })
	if err := e.store.SetWorkspaceOrigin(t.Context(), e.ws.ID, "https://github.com/acme/app.git"); err != nil {
		t.Fatal(err)
	}
	repoGit(t, fixture.dir, "remote", "add", "origin", "https://github.com/acme/app.git")
	repoGit(t, fixture.dir, "checkout", "-q", "-b", "cloudfield/run-x")
	var lookups []string
	fixture.native = runrepo.New(func(ctx context.Context, id runtime.ID, argv []string, dir string) (int, string, string, error) {
		gh := slices.Index(argv, "gh")
		if gh < 0 {
			return repoLocalExec(ctx, id, argv, dir)
		}
		if slices.Contains(argv, "user") {
			return 0, "octo\n", "", nil
		}
		lookups = append(lookups, strings.Join(argv[gh:], " "))
		return 0, `[{"number":7,"html_url":"https://github.com/acme/app/pull/7","state":"open","title":"Fix","draft":false,"merged_at":null,"base":{"ref":"main","repo":{"full_name":"acme/app"}},"head":{"ref":"cloudfield/run-x","sha":"` + expected.Head + `","repo":{"full_name":"acme/app"}}}]`, "", nil
	})
	value, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodRunPRStatus, repoParams(t, map[string]string{"run_id": string(e.run.ID)}))
	if perr != nil {
		t.Fatal(perr)
	}
	var status protocol.RunPRStatusResult
	if err := json.Unmarshal(value, &status); err != nil {
		t.Fatal(err)
	}
	want := protocol.RunPRTarget{Repository: "acme/app", BaseBranch: "main", HeadRepository: "acme/app", HeadBranch: "cloudfield/run-x"}
	if status.Target == nil || *status.Target != want || status.Expected == nil || status.Expected.Branch != "cloudfield/run-x" || status.Expected.Head != expected.Head {
		t.Fatalf("run.pr.status used expected %+v, target %+v; want %+v", status.Expected, status.Target, want)
	}
	if status.Error != "" || status.PullRequest == nil || status.PullRequest.Number != 7 || status.PullRequest.HeadBranch != "cloudfield/run-x" {
		t.Fatalf("run.pr.status = %+v", status)
	}
	if len(lookups) != 1 || !strings.Contains(lookups[0], "repos/acme/app/pulls?") || !strings.Contains(lookups[0], "base=main") || !strings.Contains(lookups[0], "head=acme%3Acloudfield%2Frun-x") {
		t.Fatalf("lookups = %v, want acme/app pulls for acme:cloudfield/run-x into main", lookups)
	}
}

// The pull request run.pr.feedback reads refreshes the session's record of
// it, and publishes run.pr when its title or draft state changed; one the
// session has not recorded stays unrecorded.
func TestRunPRFeedbackRefreshesTheRecordedPullRequest(t *testing.T) {
	fixture, expected := newNativeRepoFixture(t)
	e := newTestEnv(t, func(cfg *Config) { cfg.Services.RunRepo = fixture })
	if err := e.store.SetWorkspaceOrigin(t.Context(), e.ws.ID, "https://github.com/acme/app.git"); err != nil {
		t.Fatal(err)
	}
	repoGit(t, fixture.dir, "remote", "add", "origin", "https://github.com/acme/app.git")
	repoGit(t, fixture.dir, "checkout", "-q", "-b", "cloudfield/run-x")
	fixture.native = runrepo.New(func(ctx context.Context, id runtime.ID, argv []string, dir string) (int, string, string, error) {
		gh := slices.Index(argv, "gh")
		switch {
		case gh < 0:
			return repoLocalExec(ctx, id, argv, dir)
		case slices.Contains(argv, "user"):
			return 0, "octo\n", "", nil
		case slices.ContainsFunc(argv, func(arg string) bool { return strings.HasPrefix(arg, "repos/acme/app/pulls?") }):
			return 0, `[{"number":7,"html_url":"https://github.com/acme/app/pull/7","state":"open","title":"Fix login","draft":true,"merged_at":null,"base":{"ref":"main","repo":{"full_name":"acme/app"}},"head":{"ref":"cloudfield/run-x","sha":"` + expected.Head + `","repo":{"full_name":"acme/app"}}}]`, "", nil
		case slices.Contains(argv, "repos/acme/app/pulls/7"):
			return 0, `{"head":"` + expected.Head + `","mergeable":"MERGEABLE","merge_state_status":"CLEAN"}`, "", nil
		}
		return 0, "[]", "", nil
	})
	feedback := func() {
		t.Helper()
		value, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodRunPRFeedback, repoParams(t, map[string]string{"run_id": string(e.run.ID)}))
		if perr != nil {
			t.Fatal(perr)
		}
		var result protocol.RunPRFeedbackResult
		if err := json.Unmarshal(value, &result); err != nil {
			t.Fatal(err)
		}
		if result.Error != "" || result.PullRequest == nil || result.PullRequest.Number != 7 {
			t.Fatalf("run.pr.feedback = %+v", result)
		}
	}

	feedback()
	if prs, err := e.store.RunPullRequests(t.Context(), e.run.ID); err != nil || len(prs) != 0 {
		t.Fatalf("recorded after reading a pull request the session has not recorded = %+v, %v; want none", prs, err)
	}

	checked := time.Now().Add(-time.Hour).UTC()
	if err := e.store.RecordRunPullRequest(t.Context(), &store.RunPullRequest{RunID: e.run.ID, Repository: "acme/app", Number: 7, URL: "https://github.com/acme/app/pull/7", State: "open", ObservedAt: checked}); err != nil {
		t.Fatal(err)
	}
	sub, err := e.bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Run: e.run.ID, Types: []events.Type{events.TypeRunPR}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	feedback()
	waitForPayload(t, sub, "run.pr of the read title and draft state", func(p events.Payload) bool {
		got, ok := p.(events.RunPRPayload)
		return ok && got.Number == 7 && got.State == "open"
	})
	prs, err := e.store.RunPullRequests(t.Context(), e.run.ID)
	if err != nil || len(prs) != 1 || prs[0].Title != "Fix login" || prs[0].HeadBranch != "cloudfield/run-x" || prs[0].BaseBranch != "main" ||
		!*prs[0].Draft || !prs[0].ObservedAt.After(checked) {
		t.Fatalf("recorded pull request = %+v, %v; want the title, branches and draft state just read", prs, err)
	}
}

type goneRepoFixture struct{ *nativeRepoFixture }

func (goneRepoFixture) Execution(context.Context, domain.Run) (runrepo.Execution, error) {
	return runrepo.Execution{}, scheduler.ErrNoLiveEnvironment
}

func TestRunPRFeedbackReportsTheRecordedPRWhenTheEnvironmentIsGone(t *testing.T) {
	fixture, _ := newNativeRepoFixture(t)
	e := newTestEnv(t, func(cfg *Config) { cfg.Services.RunRepo = goneRepoFixture{fixture} })
	if _, err := e.store.UpdateRunStatus(t.Context(), e.run.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := e.store.RecordRunPullRequest(t.Context(), &store.RunPullRequest{RunID: e.run.ID, Repository: "acme/app", Number: 7, URL: "https://github.com/acme/app/pull/7", State: "open", ObservedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	value, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodRunPRFeedback, repoParams(t, map[string]string{"run_id": string(e.run.ID)}))
	if perr != nil {
		t.Fatal(perr)
	}
	var feedback protocol.RunPRFeedbackResult
	if err := json.Unmarshal(value, &feedback); err != nil {
		t.Fatal(err)
	}
	pr := feedback.PullRequest
	if pr == nil || pr.Number != 7 || pr.URL != "https://github.com/acme/app/pull/7" || pr.State != "open" || !strings.Contains(feedback.Error, "environment") {
		t.Fatalf("run.pr.feedback = %+v", feedback)
	}
}

// A finished session's merged pull request recorded without a title is
// read from GitHub once, for its title and branches, and not again.
func TestRunPRStatusReadsAMergedPullRequestWithoutATitleOnce(t *testing.T) {
	fixture, _ := newNativeRepoFixture(t)
	merged := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	gh := newGitHubRepositoryFixture()
	gh.pr = githubservice.PullRequest{URL: "https://github.com/acme/app/pull/7", State: "merged", Title: "Fix login", HeadRef: "fix-login", BaseRef: "main", MergedAt: &merged}
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Services.RunRepo = goneRepoFixture{fixture}
		cfg.Services.GitHub = gh
	})
	if _, err := e.store.UpdateRunStatus(t.Context(), e.run.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := e.store.RecordRunPullRequest(t.Context(), &store.RunPullRequest{RunID: e.run.ID, Repository: "acme/app", Number: 7, URL: "https://github.com/acme/app/pull/7",
		State: "merged", MergedAt: &merged, ObservedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodRunPRStatus, repoParams(t, map[string]string{"run_id": string(e.run.ID)})); perr != nil {
			t.Fatal(perr)
		}
	}
	prs, err := e.store.RunPullRequests(t.Context(), e.run.ID)
	if err != nil || len(prs) != 1 || prs[0].Title != "Fix login" || prs[0].HeadBranch != "fix-login" || prs[0].BaseBranch != "main" || len(gh.searches()) != 1 {
		t.Fatalf("recorded = %+v, %v after GitHub reads %q; want the title and branches from one read", prs, err, gh.searches())
	}
}

// A failed read for a merged pull request's missing title is not the
// session's error: the merge itself is already recorded.
func TestRunPRStatusKeepsQuietWhenAMergedTitleReadFails(t *testing.T) {
	fixture, _ := newNativeRepoFixture(t)
	merged := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	gh := newGitHubRepositoryFixture()
	gh.err = errors.New("gh: no login")
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Services.RunRepo = goneRepoFixture{fixture}
		cfg.Services.GitHub = gh
	})
	if _, err := e.store.UpdateRunStatus(t.Context(), e.run.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := e.store.RecordRunPullRequest(t.Context(), &store.RunPullRequest{RunID: e.run.ID, Repository: "acme/app", Number: 7, URL: "https://github.com/acme/app/pull/7",
		State: "merged", MergedAt: &merged, ObservedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	value, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodRunPRStatus, repoParams(t, map[string]string{"run_id": string(e.run.ID)}))
	if perr != nil {
		t.Fatal(perr)
	}
	var result protocol.RunPRStatusResult
	if err := json.Unmarshal(value, &result); err != nil {
		t.Fatal(err)
	}
	if result.Error != "" || result.PullRequest == nil || result.PullRequest.State != "merged" {
		t.Fatalf("run.pr.status = %+v; want the recorded merge and no error", result)
	}
}

type mirrorReadFails struct{ store.Store }

func (mirrorReadFails) GetWorkspaceMirror(context.Context, domain.WorkspaceID) (*domain.WorkspaceMirror, error) {
	return nil, errors.New("database is locked")
}

func TestRunPRStatusDefaultsExplainWhatTheyNeed(t *testing.T) {
	fixture, _ := newNativeRepoFixture(t)
	e := newTestEnv(t, func(cfg *Config) { cfg.Services.RunRepo = fixture })
	repoGit(t, fixture.dir, "remote", "add", "origin", "https://github.com/acme/app.git")
	status := func() (protocol.RunPRStatusResult, *protocol.Error) {
		t.Helper()
		value, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodRunPRStatus, repoParams(t, map[string]string{"run_id": string(e.run.ID)}))
		var result protocol.RunPRStatusResult
		if perr == nil {
			if err := json.Unmarshal(value, &result); err != nil {
				t.Fatal(err)
			}
		}
		return result, perr
	}

	e.srv.cfg.Store = mirrorReadFails{e.store}
	if _, perr := status(); perr == nil || !strings.Contains(perr.Message, "database is locked") {
		t.Fatalf("run.pr.status with a failing store = %v, want the store error as an RPC error", perr)
	}
	e.srv.cfg.Store = e.store

	repoGit(t, fixture.dir, "checkout", "-q", "--detach")
	result, perr := status()
	if perr != nil || !strings.Contains(result.Error, "detached HEAD") || !strings.Contains(result.Error, "pass both") {
		t.Fatalf("run.pr.status on a detached HEAD = %+v, %v", result, perr)
	}
}
