package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	githubservice "github.com/3xDevOps/cloudfield/internal/github"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// MemberPullDetails reads in three requests, calling check before each as
// the real reader does, and betweenPages, when set, after the first.
func (f *githubRepositoryFixture) MemberPullDetails(ctx context.Context, member domain.MemberID, fullName string, number, filesPage int,
	check func(context.Context) error) (githubservice.Account, githubservice.PullDetails, error) {
	for step := range 3 {
		if err := check(ctx); err != nil {
			return githubservice.Account{}, githubservice.PullDetails{}, err
		}
		f.mu.Lock()
		f.lookups = append(f.lookups, fmt.Sprintf("details %s %s#%d files %d step %d", member, fullName, number, filesPage, step+1))
		between := f.betweenPages
		f.mu.Unlock()
		if step == 0 && between != nil {
			between()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.account, f.details, f.err
}

// prWorld is accessEnv with wsA's origin acme/app, which collaborator U is
// granted, wsB's acme/secret, which U does not reach, and a session admin
// A launched in wsA that recorded upstream/app#9.
type prWorld struct {
	*accessEnv
	gh  *githubRepositoryFixture
	run *domain.Run
}

func newPRWorld(t *testing.T) *prWorld {
	t.Helper()
	gh := newGitHubRepositoryFixture()
	gh.details = githubservice.PullDetails{Number: 9, State: "open", Title: "Fix login", HeadSHA: "0123456789abcdef0123456789abcdef01234567",
		Additions: 3, Deletions: 1, ChangedFiles: 2, ChecksTotal: 1,
		Checks: []githubservice.CheckRun{{ID: 11, Name: "test", Status: "completed", Conclusion: "failure", App: "GitHub Actions"}}}
	w := &prWorld{accessEnv: newAccessEnv(t, func(c *Config) { c.Services.GitHub = gh }), gh: gh}
	ctx := t.Context()
	if err := w.db.SetWorkspaceOrigin(ctx, w.wsA.ID, "https://github.com/acme/app.git"); err != nil {
		t.Fatal(err)
	}
	if err := w.db.SetWorkspaceOrigin(ctx, w.wsB.ID, "git@github.com:acme/secret.git"); err != nil {
		t.Fatal(err)
	}
	if err := w.db.GrantWorkspace(ctx, w.wsA.ID, w.u.ID, w.a.ID); err != nil {
		t.Fatal(err)
	}
	w.run = &domain.Run{WorkspaceID: w.wsA.ID, MemberID: w.a.ID, HomeMemberID: w.a.ID, Task: "fix login", Harness: "claude",
		Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "fix-login"}
	if err := w.db.CreateRun(ctx, w.run); err != nil {
		t.Fatal(err)
	}
	if err := w.db.RecordRunPullRequest(ctx, &store.RunPullRequest{RunID: w.run.ID, Repository: "upstream/app", Number: 9,
		URL: "https://github.com/upstream/app/pull/9", State: "open", ObservedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *prWorld) details(t *testing.T, who domain.MemberID, p protocol.PRDetailsParams) (protocol.PRDetailsResult, *protocol.Error) {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	out, perr := w.srv.dispatch(t.Context(), who, protocol.MethodPRDetails, raw)
	var res protocol.PRDetailsResult
	if perr == nil {
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatal(err)
		}
	}
	return res, perr
}

func byNumber(repository string, number int) protocol.PRDetailsParams {
	return protocol.PRDetailsParams{PRTarget: protocol.PRTarget{Repository: repository, Number: number}}
}

func (w *prWorld) ofRun() protocol.PRDetailsParams {
	return protocol.PRDetailsParams{PRTarget: protocol.PRTarget{RunID: string(w.run.ID)}}
}

func wantOnlyOwnRepository(t *testing.T, perr *protocol.Error, what string) {
	t.Helper()
	if perr == nil || perr.Code != protocol.CodeNotFound || perr.Message != "not found: only a workspace's own repository" {
		t.Fatalf("%s = %+v; want not found: only a workspace's own repository", what, perr)
	}
}

// TestPRByNumberOnlyForAWorkspacesOwnRepository: a pull request named by
// number is read only in the origin of a workspace the caller reaches; any
// other repository answers the same not found, without asking GitHub.
func TestPRByNumberOnlyForAWorkspacesOwnRepository(t *testing.T) {
	w := newPRWorld(t)
	for _, repository := range []string{"acme/app", "ACME/App"} {
		res, perr := w.details(t, w.u.ID, byNumber(repository, 7))
		if perr != nil || res.Repository != "acme/app" || res.Number != 7 {
			t.Fatalf("pr.details of %s#7 = %+v, %+v; want acme/app#7", repository, res, perr)
		}
	}
	read := len(w.gh.searches())
	for _, repository := range []string{"acme/secret", "other/thing", "upstream/app"} {
		_, perr := w.details(t, w.u.ID, byNumber(repository, 7))
		wantOnlyOwnRepository(t, perr, "pr.details of "+repository)
	}
	if got := w.gh.searches(); len(got) != read {
		t.Fatalf("refused reads asked GitHub: %q", got[read:])
	}
	if _, perr := w.details(t, w.u.ID, byNumber("acme/app", 0)); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("pr.details without a number = %+v; want invalid params", perr)
	}
}

// TestPRByNumberReadsWithTheCallersSignIn: each caller reads a pull
// request named by number with their own GitHub sign-in.
func TestPRByNumberReadsWithTheCallersSignIn(t *testing.T) {
	w := newPRWorld(t)
	for _, who := range []domain.MemberID{w.u.ID, w.a.ID} {
		res, perr := w.details(t, who, byNumber("acme/app", 7))
		reads := w.gh.searches()
		if perr != nil || res.ReadAs != "octocat" || res.Account != "you" || !strings.HasPrefix(reads[len(reads)-1], "details "+string(who)+" acme/app#7") {
			t.Fatalf("pr.details by %s = %+v, %+v, reads %q; want it read with their own sign-in", who, res, perr, reads)
		}
	}
}

// TestSessionPRReadsWithTheSessionsAccount: the launcher reads their
// session's recorded pull request with their own sign-in, the session's.
func TestSessionPRReadsWithTheSessionsAccount(t *testing.T) {
	w := newPRWorld(t)
	res, perr := w.details(t, w.a.ID, w.ofRun())
	want := []string{"details " + string(w.a.ID) + " upstream/app#9 files 0 step 1", "details " + string(w.a.ID) + " upstream/app#9 files 0 step 2",
		"details " + string(w.a.ID) + " upstream/app#9 files 0 step 3"}
	if perr != nil || res.Account != "session" || res.ReadAs != "octocat" || res.Repository != "upstream/app" || res.Number != 9 ||
		res.Head != w.gh.details.HeadSHA || res.Additions != 3 || len(res.Checks) != 1 || res.Checks[0].ID != 11 || !reflect.DeepEqual(w.gh.searches(), want) {
		t.Fatalf("pr.details of the launcher's session = %+v, %+v, reads %q; want upstream/app#9 read as the session", res, perr, w.gh.searches())
	}
}

// TestSessionPRReadsWithTheViewersOwnSignIn: anyone but the launcher reads
// a session's pull request with their own sign-in, including the owner of
// the harness account the session borrowed, and without one gets the real
// error.
func TestSessionPRReadsWithTheViewersOwnSignIn(t *testing.T) {
	w := newPRWorld(t)
	ctx := t.Context()
	w.run.AccountMemberID = w.u.ID
	if err := w.db.UpdateRun(ctx, w.run); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.ShareAccount(ctx, w.u.ID, w.a.ID); err != nil {
		t.Fatal(err)
	}
	res, perr := w.details(t, w.u.ID, w.ofRun())
	reads := w.gh.searches()
	if perr != nil || res.Account != "you" || !strings.HasPrefix(reads[len(reads)-1], "details "+string(w.u.ID)+" ") {
		t.Fatalf("pr.details by the borrowed account's owner = %+v, %+v, reads %q; want their own sign-in", res, perr, reads)
	}
	w.gh.err = fmt.Errorf("%w; run cloudfield github connect", githubservice.ErrNoLogin)
	_, perr = w.details(t, w.u.ID, w.ofRun())
	if perr == nil || !strings.Contains(perr.Message, "github: no native gh login found; run cloudfield github connect") ||
		!strings.Contains(perr.Message, "your GitHub sign-in") || !strings.HasSuffix(perr.Message, "connect GitHub in Settings → GitHub or with cloudfield github connect") {
		t.Fatalf("pr.details by a signed-out viewer = %+v; want the real error naming their sign-in", perr)
	}
}

// TestSessionPRNeedsTheRunRepoAuthority: a session's pull request is read
// only with the authority of run.pr.feedback, checked between requests: a
// harness login no longer shared is refused before GitHub, and a session
// whose account changed mid-read stops it.
func TestSessionPRNeedsTheRunRepoAuthority(t *testing.T) {
	w := newPRWorld(t)
	ctx := t.Context()
	if _, err := w.db.ShareAccount(ctx, w.a.ID, w.u.ID); err != nil {
		t.Fatal(err)
	}
	if _, perr := w.details(t, w.u.ID, w.ofRun()); perr != nil {
		t.Fatalf("pr.details with the login shared = %+v", perr)
	}
	if _, err := w.db.RevokeAccountShare(ctx, w.a.ID, w.u.ID); err != nil {
		t.Fatal(err)
	}
	before := len(w.gh.searches())
	if _, perr := w.details(t, w.u.ID, w.ofRun()); perr == nil || perr.Code != protocol.CodeDenied || len(w.gh.searches()) != before {
		t.Fatalf("pr.details with the login no longer shared = %+v, reads %q; want denied before GitHub", perr, w.gh.searches()[before:])
	}
	w.gh.betweenPages = func() {
		changed := *w.run
		changed.AccountMemberID = w.b.ID
		if err := w.db.UpdateRun(ctx, &changed); err != nil {
			t.Error(err)
		}
	}
	before = len(w.gh.searches())
	if _, perr := w.details(t, w.a.ID, w.ofRun()); perr == nil || perr.Code != protocol.CodeDenied ||
		!strings.Contains(perr.Message, "session account changed") || len(w.gh.searches()) != before+1 {
		t.Fatalf("pr.details whose session account changed mid-read = %+v, reads %q; want denied after one request", perr, w.gh.searches()[before:])
	}
}

// TestSessionPRReadsOnlyARecordedPROfThatWorkspace: run_id reads only a
// pull request the session recorded for the named repository's workspace.
func TestSessionPRReadsOnlyARecordedPROfThatWorkspace(t *testing.T) {
	w := newPRWorld(t)
	ctx := t.Context()
	other := &domain.Run{WorkspaceID: w.wsA.ID, MemberID: w.a.ID, Task: "other", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "other"}
	if err := w.db.CreateRun(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := w.db.RecordRunPullRequest(ctx, &store.RunPullRequest{RunID: other.ID, RepoWorkspace: w.wsB.ID, Repository: "acme/secret", Number: 4,
		URL: "https://github.com/acme/secret/pull/4", State: "open", ObservedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	before := len(w.gh.searches())
	_, perr := w.details(t, w.a.ID, protocol.PRDetailsParams{PRTarget: protocol.PRTarget{RunID: string(other.ID)}})
	if perr == nil || perr.Code != protocol.CodeNotFound || !strings.Contains(perr.Message, "no recorded pull request") || len(w.gh.searches()) != before {
		t.Fatalf("pr.details of a session whose only pull request is another workspace's = %+v, reads %q; want not found before GitHub", perr, w.gh.searches()[before:])
	}
	if _, perr = w.details(t, w.a.ID, protocol.PRDetailsParams{PRTarget: protocol.PRTarget{RunID: string(w.run.ID), Number: 4}}); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("pr.details with run_id and a number = %+v; want invalid params", perr)
	}
}

// TestSessionPRAnswersAHiddenSessionAsAMissingOne: a session the caller
// does not reach answers as one that does not exist, whatever repo names.
func TestSessionPRAnswersAHiddenSessionAsAMissingOne(t *testing.T) {
	w := newPRWorld(t)
	hidden := &domain.Run{WorkspaceID: w.wsB.ID, MemberID: w.b.ID, Task: "hidden", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "hidden"}
	if err := w.db.CreateRun(t.Context(), hidden); err != nil {
		t.Fatal(err)
	}
	for _, repo := range []string{"", string(w.wsA.ID), "ws-other"} {
		_, missing := w.details(t, w.u.ID, protocol.PRDetailsParams{PRTarget: protocol.PRTarget{RunID: "run-missing", Repo: repo}})
		_, perr := w.details(t, w.u.ID, protocol.PRDetailsParams{PRTarget: protocol.PRTarget{RunID: string(hidden.ID), Repo: repo}})
		if missing == nil || perr == nil || perr.Code != missing.Code || perr.Message != missing.Message {
			t.Fatalf("repo %q: hidden session = %+v, missing session = %+v; want the same answer", repo, perr, missing)
		}
	}
}

// TestRevokedViewStopsAPagedFilesRead: a caller who loses the workspace
// while a files read runs is stopped before the next request.
func TestRevokedViewStopsAPagedFilesRead(t *testing.T) {
	w := newPRWorld(t)
	w.gh.betweenPages = func() {
		if err := w.db.RevokeWorkspaceGrant(t.Context(), w.wsA.ID, w.u.ID, ""); err != nil {
			t.Error(err)
		}
	}
	p := byNumber("acme/app", 7)
	p.Files = true
	_, perr := w.details(t, w.u.ID, p)
	wantOnlyOwnRepository(t, perr, "pr.details revoked mid-read")
	if got := w.gh.searches(); !reflect.DeepEqual(got, []string{"details " + string(w.u.ID) + " acme/app#7 files 1 step 1"}) {
		t.Fatalf("reads = %q; want one request, files page 1", got)
	}
}

// TestNoGitHubSignInIsTheRealError: a caller without a GitHub sign-in gets
// GitHub's own error and where to connect one.
func TestNoGitHubSignInIsTheRealError(t *testing.T) {
	w := newPRWorld(t)
	w.gh.err = fmt.Errorf("%w; run cloudfield github connect", githubservice.ErrNoLogin)
	_, perr := w.details(t, w.u.ID, byNumber("acme/app", 7))
	want := "pr.details reads with your GitHub sign-in: github: no native gh login found; run cloudfield github connect; connect GitHub in Settings → GitHub or with cloudfield github connect"
	if perr == nil || perr.Code != protocol.CodeInvalidState || perr.Message != want {
		t.Fatalf("pr.details without a sign-in = %+v; want %q", perr, want)
	}
}

// MemberCheckLog reads in one step, calling check first as the real
// reader does.
func (f *githubRepositoryFixture) MemberCheckLog(ctx context.Context, member domain.MemberID, fullName string, number int, checkRunID int64, tailBytes int,
	check func(context.Context) error) (githubservice.Account, githubservice.CheckLog, error) {
	if err := check(ctx); err != nil {
		return githubservice.Account{}, githubservice.CheckLog{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups = append(f.lookups, fmt.Sprintf("check log %s %s#%d check %d tail %d", member, fullName, number, checkRunID, tailBytes))
	return f.account, f.checkLog, f.err
}

// MemberMergeQueue reads in one step, calling check first as the real
// reader does.
func (f *githubRepositoryFixture) MemberMergeQueue(ctx context.Context, member domain.MemberID, fullName string, number int,
	check func(context.Context) error) (githubservice.Account, githubservice.PullQueue, error) {
	if err := check(ctx); err != nil {
		return githubservice.Account{}, githubservice.PullQueue{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups = append(f.lookups, fmt.Sprintf("queue %s %s#%d", member, fullName, number))
	return f.account, f.queue, f.err
}

func (w *prWorld) call(t *testing.T, who domain.MemberID, method string, p, res any) *protocol.Error {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	out, perr := w.srv.dispatch(t.Context(), who, method, raw)
	if perr == nil {
		if err := json.Unmarshal(out, res); err != nil {
			t.Fatal(err)
		}
	}
	return perr
}

// TestQueueOfAViewersSessionPRReadsWithTheViewersSignIn: a viewer reads
// the merge queue of a session's pull request with their own sign-in, and
// the launcher with the session's.
func TestQueueOfAViewersSessionPRReadsWithTheViewersSignIn(t *testing.T) {
	w := newPRWorld(t)
	if _, err := w.db.ShareAccount(t.Context(), w.a.ID, w.u.ID); err != nil {
		t.Fatal(err)
	}
	w.gh.queue = githubservice.PullQueue{MergeQueue: githubservice.MergeQueue{Head: w.gh.details.HeadSHA, Queued: true}, EntriesTotal: 1,
		Entries: []githubservice.QueueEntry{{Position: 1, Number: 9, State: "QUEUED", Title: "Fix login"}}}
	target := protocol.PRTarget{RunID: string(w.run.ID)}
	for who, account := range map[domain.MemberID]string{w.u.ID: "you", w.a.ID: "session"} {
		var res protocol.PRQueueResult
		perr := w.call(t, who, protocol.MethodPRQueue, target, &res)
		reads := w.gh.searches()
		if perr != nil || res.Account != account || res.ReadAs != "octocat" || res.Repository != "upstream/app" || res.Number != 9 || !res.Queued ||
			len(res.Entries) != 1 || res.Entries[0].Title != "Fix login" || reads[len(reads)-1] != "queue "+string(who)+" upstream/app#9" {
			t.Fatalf("pr.queue by %s = %+v, %+v, reads %q; want upstream/app#9 read with their own sign-in as %s", who, res, perr, reads, account)
		}
	}
	var res protocol.PRQueueResult
	wantOnlyOwnRepository(t, w.call(t, w.u.ID, protocol.MethodPRQueue, protocol.PRTarget{Repository: "acme/secret", Number: 4}, &res), "pr.queue of acme/secret")
}

// TestCheckLogReadsATailWithinItsBounds: pr.check_log reads 16 KiB of
// tail unless asked for up to 64 KiB, needs a check run id, follows the
// target rules of pr.details, and says when and why a check has no log.
func TestCheckLogReadsATailWithinItsBounds(t *testing.T) {
	w := newPRWorld(t)
	w.gh.checkLog = githubservice.CheckLog{ID: 11, Name: "test", Status: "completed", Conclusion: "failure", App: "CI", DetailsURL: "https://ci.example/runs/11",
		Annotations: []githubservice.Annotation{{Path: "src/login.go", StartLine: 12, Message: "boom"}}}
	var res protocol.PRCheckLogResult
	perr := w.call(t, w.u.ID, protocol.MethodPRCheckLog, protocol.PRCheckLogParams{PRTarget: protocol.PRTarget{Repository: "acme/app", Number: 7}, CheckRunID: 11}, &res)
	reads := w.gh.searches()
	if perr != nil || res.CheckRunID != 11 || res.NoLog != "log not on GitHub Actions" || res.Account != "you" || len(res.Annotations) != 1 ||
		reads[len(reads)-1] != fmt.Sprintf("check log %s acme/app#7 check 11 tail %d", w.u.ID, protocol.DefaultCheckLogTail) {
		t.Fatalf("pr.check_log = %+v, %+v, reads %q; want the default tail and no log", res, perr, reads)
	}
	w.gh.checkLog.OnActions, w.gh.checkLog.LogError = true, "github: API request: HTTP 410 Gone"
	perr = w.call(t, w.u.ID, protocol.MethodPRCheckLog, protocol.PRCheckLogParams{PRTarget: protocol.PRTarget{Repository: "acme/app", Number: 7}, CheckRunID: 11}, &res)
	if perr != nil || res.NoLog != "log not read: github: API request: HTTP 410 Gone" || len(res.Annotations) != 1 {
		t.Fatalf("pr.check_log of a job without its log = %+v, %+v; want the annotations and why there is no log", res, perr)
	}
	for _, p := range []protocol.PRCheckLogParams{{PRTarget: protocol.PRTarget{Repository: "acme/app", Number: 7}},
		{PRTarget: protocol.PRTarget{Repository: "acme/app", Number: 7}, CheckRunID: 11, TailBytes: protocol.MaxCheckLogTail + 1}} {
		if perr := w.call(t, w.u.ID, protocol.MethodPRCheckLog, p, &res); perr == nil || perr.Code != protocol.CodeInvalidParams {
			t.Fatalf("pr.check_log with %+v = %+v; want invalid params", p, perr)
		}
	}
	wantOnlyOwnRepository(t, w.call(t, w.u.ID, protocol.MethodPRCheckLog,
		protocol.PRCheckLogParams{PRTarget: protocol.PRTarget{Repository: "acme/secret", Number: 4}, CheckRunID: 11}, &res), "pr.check_log of acme/secret")
}
