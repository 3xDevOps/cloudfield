package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/forgewrite"
	githubservice "github.com/cloudfield-ai/cloudfield/internal/github"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runrepo"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

const carryHead = "1111111111111111111111111111111111111111"

type carryFake struct {
	mu        sync.Mutex
	confined  bool
	forwarded string
	// forwardedTo is the GitHub repository the head was forwarded to.
	forwardedTo string
	lifted      bool
	owner       domain.MemberID
	askErr      error
	requests    []string
	shown       carry.Request
	withdrawn   []string
	waiting     []carry.Request
	seq         int
	// liftMu stands for the lock a lift and its undo take.
	liftMu sync.Mutex
}

func (f *carryFake) Owner(context.Context, domain.RunID) (domain.MemberID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.owner, nil
}

func (f *carryFake) Confined(context.Context, domain.RunID) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.confined, nil
}

func (f *carryFake) Forwarded(context.Context, domain.RunID, domain.WorkspaceID, string) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.forwarded, f.forwardedTo, nil
}

func (f *carryFake) Lifted(context.Context, domain.RunID) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lifted, nil
}

func (f *carryFake) WhileLifted(ctx context.Context, run domain.RunID, fn func(context.Context) error) (bool, error) {
	f.liftMu.Lock()
	defer f.liftMu.Unlock()
	confined, _ := f.Confined(ctx, run)
	lifted, _ := f.Lifted(ctx, run)
	if !confined || !lifted {
		return false, nil
	}
	return true, fn(ctx)
}

func (f *carryFake) WithdrawMerges(_ context.Context, _ domain.RunID, repository string, number int, keep, result string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.withdrawn = append(f.withdrawn, fmt.Sprintf("%s#%d but %q: %s", repository, number, keep, result))
	f.waiting = slices.DeleteFunc(f.waiting, func(r carry.Request) bool {
		return r.Repository == repository && r.PRNumber == number && r.ID != keep
	})
	return nil
}

func (f *carryFake) RequestMerge(_ context.Context, _ domain.Run, _ domain.WorkspaceID, shown carry.Request) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.askErr != nil {
		return "", f.askErr
	}
	f.withdrawn = append(f.withdrawn, fmt.Sprintf("%s#%d but %q: %s", shown.Repository, shown.PRNumber, "", carry.MergesReplaced))
	f.waiting = slices.DeleteFunc(f.waiting, func(r carry.Request) bool {
		return r.Kind == carry.RequestMerge && r.Repository == shown.Repository && r.PRNumber == shown.PRNumber
	})
	f.requests, f.shown = append(f.requests, "merge"), shown
	f.seq++
	shown.ID = fmt.Sprintf("carry-merge-%d", f.seq)
	f.waiting = append(f.waiting, shown)
	return shown.ID, nil
}

func (f *carryFake) Waiting(context.Context, domain.RunID) ([]carry.Request, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]carry.Request(nil), f.waiting...), nil
}

func (f *carryFake) RequestLogin(context.Context, domain.Run, error) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, "github_login")
	return "carry-login-1", nil
}

func (f *carryFake) lastWithdrawn() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.withdrawn) == 0 {
		return ""
	}
	return f.withdrawn[len(f.withdrawn)-1]
}

func (f *carryFake) raised() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.requests
	f.requests = nil
	return out
}

type forgeFake struct {
	mu      sync.Mutex
	created bool
	err     error
	onMerge func()
	// answer, when set, is the pull request CreatePR returns with err.
	answer  *forgewrite.PR
	calls   []string
	targets []forgewrite.Target
}

func (f *forgeFake) CreatePR(_ context.Context, t forgewrite.Target, title, _ string, draft bool) (forgewrite.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls, f.targets = append(f.calls, "create "+title), append(f.targets, t)
	if f.answer != nil {
		return *f.answer, f.err
	}
	if f.err != nil {
		return forgewrite.PR{}, f.err
	}
	return forgewrite.PR{Number: 12, URL: "https://github.com/acme/app/pull/12", State: "open", Title: title, Draft: draft, HeadOID: carryHead,
		HeadBranch: t.HeadBranch, BaseBranch: t.BaseBranch, Created: f.created}, nil
}

func (f *forgeFake) MergePR(_ context.Context, t forgewrite.Target, number int, method, expectedHead string) (forgewrite.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls, f.targets = append(f.calls, "merge "+method+" "+expectedHead), append(f.targets, t)
	if f.onMerge != nil {
		f.onMerge()
	}
	if f.err != nil {
		return forgewrite.PR{}, f.err
	}
	return forgewrite.PR{Number: number, State: "merged", HeadOID: expectedHead, HeadBranch: t.HeadBranch, BaseBranch: t.BaseBranch}, nil
}

func (f *forgeFake) made() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.calls
	f.calls = nil
	return out
}

// carryPREnv is a test server whose run has acme/app as origin; exec fails
// the test when it reaches the session's container with gh.
type carryPREnv struct {
	*testEnv
	carry  *carryFake
	forge  *forgeFake
	github *githubRepositoryFixture
	execs  *[]string
	dir    string
}

func newCarryPREnv(t *testing.T, confined bool) carryPREnv {
	t.Helper()
	fixture, _ := newNativeRepoFixture(t)
	c := carryPREnv{carry: &carryFake{confined: confined, forwardedTo: "acme/app"}, forge: &forgeFake{created: true}, github: newGitHubRepositoryFixture(), execs: &[]string{}, dir: fixture.dir}
	c.github.snap = githubservice.Snapshot{Repo: "acme/app", Number: 12, State: "open", URL: "https://github.com/acme/app/pull/12", HeadSHA: carryHead,
		HeadRef: "cloudfield/run-x-do-things", BaseRef: "main"}
	c.testEnv = newTestEnv(t, func(cfg *Config) {
		cfg.Services.RunRepo, cfg.Services.Carry, cfg.Services.ForgeWrite, cfg.Services.GitHub = fixture, c.carry, c.forge, c.github
	})
	fixture.native = runrepo.New(func(ctx context.Context, id runtime.ID, argv []string, dir string) (int, string, string, error) {
		*c.execs = append(*c.execs, strings.Join(argv, " "))
		if slices.Contains(argv, "gh") {
			return 0, "octocat\n", "", nil
		}
		if slices.Contains(argv, "push") {
			return 0, "", "", nil
		}
		return repoLocalExec(ctx, id, argv, dir)
	})
	c.carry.owner = c.member.ID
	repoGit(t, fixture.dir, "checkout", "-q", "-b", "cloudfield/run-x-do-things")
	if err := c.store.SetWorkspaceOrigin(t.Context(), c.ws.ID, "https://github.com/acme/app.git"); err != nil {
		t.Fatal(err)
	}
	return c
}

func (c carryPREnv) session(t *testing.T, method string, params any) (protocol.CarryPRResult, *protocol.Error) {
	t.Helper()
	run, err := c.store.GetRun(t.Context(), c.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	value, err := c.srv.SessionPR(t.Context(), *run, method, repoParams(t, params))
	if err != nil {
		var perr *protocol.Error
		if !errors.As(err, &perr) {
			t.Fatalf("%s: untyped error %v", method, err)
		}
		return protocol.CarryPRResult{}, perr
	}
	return value.(protocol.CarryPRResult), nil
}

func (c carryPREnv) usedGH() bool {
	return slices.ContainsFunc(*c.execs, func(cmd string) bool { return strings.Contains(cmd, "gh ") })
}

// TestCarryPRMethodsGateWalk drives every outcome of carry.pr.*: only the
// merge request and the missing login raise a request to the person.
func TestCarryPRMethodsGateWalk(t *testing.T) {
	c := newCarryPREnv(t, false)
	create := protocol.CarryPRCreateParams{Head: carryHead, Title: "Fix it", Body: "What changed"}

	_, perr := c.session(t, protocol.MethodCarryPRCreate, create)
	if perr == nil || perr.Code != protocol.CodeDenied || perr.Message != "carry.pr.create: this session is not carried; use gh in this session" {
		t.Fatalf("not carried: %+v", perr)
	}
	if _, perr = c.session(t, protocol.MethodCarryPRMerge, protocol.CarryPRMergeParams{}); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("not carried merge: %+v", perr)
	}

	c.carry.confined = true
	_, perr = c.session(t, protocol.MethodCarryPRCreate, create)
	if perr == nil || perr.Message != "carry.pr.create: push first: git push origin HEAD:cloudfield/run-x-do-things" {
		t.Fatalf("push first: %+v", perr)
	}
	if made := c.forge.made(); len(made) != 0 {
		t.Fatalf("push first reached the forge: %v", made)
	}

	c.carry.forwarded = carryHead
	opened, perr := c.session(t, protocol.MethodCarryPRCreate, create)
	if perr != nil || opened.Number != 12 || !opened.Created || opened.Repository != "acme/app" {
		t.Fatalf("opened = %+v, %+v", opened, perr)
	}
	target := c.forge.targets[len(c.forge.targets)-1]
	if target != (forgewrite.Target{Repository: "acme/app", HeadBranch: "cloudfield/run-x-do-things", BaseBranch: "main", Head: carryHead, Member: c.run.HomeMember(), Run: c.run.ID}) {
		t.Fatalf("create target = %+v", target)
	}
	recorded, err := c.store.RunPullRequests(t.Context(), c.run.ID)
	if err != nil || len(recorded) != 1 || recorded[0].Number != 12 || recorded[0].Repository != "acme/app" {
		t.Fatalf("recorded = %+v, %v", recorded, err)
	}

	c.forge.created = false
	found, perr := c.session(t, protocol.MethodCarryPRCreate, create)
	if perr != nil || found.Number != 12 || found.Created {
		t.Fatalf("found = %+v, %+v", found, perr)
	}

	c.github.snap.CheckRuns = []githubservice.CheckRun{{ID: 1, Name: "build", Status: "completed", Conclusion: "success"}}
	viewed, perr := c.session(t, protocol.MethodCarryPRView, protocol.CarryPRViewParams{Checks: true})
	if perr != nil || viewed.State != "open" || viewed.HeadOID != carryHead || len(viewed.Checks) == 0 {
		t.Fatalf("viewed = %+v, %+v", viewed, perr)
	}

	asked, perr := c.session(t, protocol.MethodCarryPRMerge, protocol.CarryPRMergeParams{})
	if perr != nil || asked.Requested != "carry-merge-1" || asked.Number != 12 {
		t.Fatalf("merge asked = %+v, %+v", asked, perr)
	}
	if raised := c.carry.raised(); !slices.Equal(raised, []string{"merge"}) {
		t.Fatalf("merge raised %v", raised)
	}
	for _, call := range c.forge.made() {
		if strings.HasPrefix(call, "merge") {
			t.Fatal("a merge request merged without the person")
		}
	}

	if _, perr = c.session(t, protocol.MethodCarryPRMerge, protocol.CarryPRMergeParams{Method: "octopus"}); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("merge method octopus: %+v", perr)
	}

	c.carry.lifted = true
	merged, perr := c.session(t, protocol.MethodCarryPRMerge, protocol.CarryPRMergeParams{Method: "rebase"})
	if perr != nil || merged.State != "merged" || merged.Requested != "" {
		t.Fatalf("merged = %+v, %+v", merged, perr)
	}
	if made := c.forge.made(); !slices.Equal(made, []string{"merge rebase " + carryHead}) {
		t.Fatalf("lifted merge = %v", made)
	}
	if c.carry.lastWithdrawn() != `acme/app#12 but "": merged` {
		t.Fatalf("after the lifted merge, withdrawn = %v", c.carry.withdrawn)
	}
	c.carry.lifted = false

	c.forge.err = &forgewrite.LoginError{Err: errors.New("github: no native gh login found")}
	_, perr = c.session(t, protocol.MethodCarryPRCreate, create)
	if perr == nil || perr.Code != protocol.CodeDenied || !strings.HasPrefix(perr.Message, "carry.pr.create: github: no native gh login found; ") ||
		!strings.HasSuffix(perr.Message, " has been asked to connect GitHub") {
		t.Fatalf("no login: %+v", perr)
	}
	if raised := c.carry.raised(); !slices.Equal(raised, []string{"github_login"}) {
		t.Fatalf("no login raised %v", raised)
	}

	c.forge.err = &forgewrite.Error{Status: 422, Message: "Validation Failed"}
	_, perr = c.session(t, protocol.MethodCarryPRCreate, create)
	if perr == nil || perr.Message != "carry.pr.create: github.com answered 422: Validation Failed" {
		t.Fatalf("forge error: %+v", perr)
	}
	if raised := c.carry.raised(); len(raised) != 0 {
		t.Fatalf("forge error raised %v", raised)
	}
	if c.usedGH() {
		t.Fatalf("a carried session's call ran gh in its container: %v", *c.execs)
	}
}

func TestConfinedRunPRCreateGoesHostSide(t *testing.T) {
	c := newCarryPREnv(t, true)
	c.carry.forwarded = carryHead
	value, perr := c.srv.dispatch(t.Context(), c.member.ID, protocol.MethodRunPRCreate, repoParams(t, map[string]any{"run_id": string(c.run.ID), "title": "Fix it", "body": "Text",
		"expected": map[string]string{"branch": "cloudfield/run-x-do-things", "head": carryHead}}))
	if perr != nil {
		t.Fatal(perr)
	}
	var result protocol.RunPRCreateResult
	if err := json.Unmarshal(value, &result); err != nil {
		t.Fatal(err)
	}
	if result.Error != "" || result.PullRequest == nil || result.PullRequest.Number != 12 || !result.Created {
		t.Fatalf("result = %+v", result)
	}
	if made := c.forge.made(); !slices.Equal(made, []string{"create Fix it"}) {
		t.Fatalf("forge calls = %v", made)
	}
	if c.usedGH() {
		t.Fatalf("run.pr.create ran gh in the container: %v", *c.execs)
	}
}

func TestConfinedRunPRFeedbackReadsHostSide(t *testing.T) {
	c := newCarryPREnv(t, true)
	c.carry.forwarded = carryHead
	if _, perr := c.session(t, protocol.MethodCarryPRCreate, protocol.CarryPRCreateParams{Head: carryHead, Title: "Fix it", Body: "Text"}); perr != nil {
		t.Fatal(perr)
	}
	value, perr := c.srv.dispatch(t.Context(), c.member.ID, protocol.MethodRunPRFeedback, repoParams(t, map[string]any{"run_id": string(c.run.ID)}))
	if perr != nil {
		t.Fatal(perr)
	}
	var result protocol.RunPRFeedbackResult
	if err := json.Unmarshal(value, &result); err != nil {
		t.Fatal(err)
	}
	if result.Error != "" || result.PullRequest == nil || result.PullRequest.HeadOID != carryHead || result.Identity != "octocat" {
		t.Fatalf("result = %+v", result)
	}
	if !slices.ContainsFunc(c.github.lookups, func(l string) bool {
		return strings.HasPrefix(l, "snapshot "+string(c.run.HomeMember())+" acme/app#12")
	}) {
		t.Fatalf("lookups = %v", c.github.lookups)
	}
	if c.usedGH() {
		t.Fatalf("run.pr.feedback ran gh in the container: %v", *c.execs)
	}
}

func TestConfinedRunGitPushGoesToTheEndpoint(t *testing.T) {
	c := newCarryPREnv(t, true)
	head := repoGit(t, c.dir, "rev-parse", "HEAD")
	push := func(repository string) (protocol.RunGitPushResult, *protocol.Error) {
		expected := map[string]string{"branch": "cloudfield/run-x-do-things", "head": head}
		value, perr := c.srv.dispatch(t.Context(), c.member.ID, protocol.MethodRunGitPush, repoParams(t, map[string]any{"run_id": string(c.run.ID), "expected": expected,
			"target": map[string]string{"remote": "origin", "repository": repository, "head_branch": "cloudfield/run-x-do-things"}}))
		var result protocol.RunGitPushResult
		if perr == nil {
			if err := json.Unmarshal(value, &result); err != nil {
				t.Fatal(err)
			}
		}
		return result, perr
	}
	endpoint := "http://git.cloudfield.internal/" + string(c.ws.ID) + ".git"
	repoGit(t, c.dir, "remote", "add", "origin", endpoint)
	if _, perr := push("https://github.com/acme/app.git"); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != "run.git.push: a carried session pushes only to "+endpoint {
		t.Fatalf("push to GitHub: %+v", perr)
	}
	result, perr := push(endpoint)
	if perr != nil || result.Error != "" {
		t.Fatalf("push to the endpoint: %+v, %+v", result, perr)
	}
	if !slices.ContainsFunc(*c.execs, func(cmd string) bool { return strings.Contains(cmd, "push") && strings.Contains(cmd, endpoint) }) {
		t.Fatalf("the push did not go to the endpoint: %v", *c.execs)
	}
}

// TestUnconfinedRunRepoUnchanged: with no confined sandbox the member
// methods run gh in the session as before and never reach the forge writer.
func TestUnconfinedRunRepoUnchanged(t *testing.T) {
	c := newCarryPREnv(t, false)
	params := map[string]any{"run_id": string(c.run.ID), "title": "Fix it", "body": "Text",
		"expected": map[string]string{"branch": "cloudfield/run-x-do-things", "head": repoGit(t, c.dir, "rev-parse", "HEAD")},
		"target":   map[string]string{"repository": "acme/app", "base_branch": "main", "head_repository": "acme/app", "head_branch": "cloudfield/run-x-do-things"}}
	if _, perr := c.srv.dispatch(t.Context(), c.member.ID, protocol.MethodRunPRCreate, repoParams(t, params)); perr != nil {
		t.Fatal(perr)
	}
	if made := c.forge.made(); len(made) != 0 {
		t.Fatalf("an unconfined run reached the forge writer: %v", made)
	}
	if !c.usedGH() {
		t.Fatalf("an unconfined run did not use gh in its container: %v", *c.execs)
	}
	if _, perr := c.srv.dispatch(t.Context(), c.member.ID, protocol.MethodRunGitPush, repoParams(t, map[string]any{"run_id": string(c.run.ID),
		"target": map[string]string{"remote": "origin", "repository": "https://github.com/acme/app.git", "head_branch": "cloudfield/run-x-do-things"}})); perr != nil && perr.Code == protocol.CodeDenied {
		t.Fatalf("an unconfined push was refused: %+v", perr)
	}
}

// person is the context of the member's own signed-in connection.
func (c carryPREnv) person(t *testing.T) context.Context {
	return context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: c.member.ID, device: "dev-laptop"})
}

// openCarriedPR has the confined session open its pull request #12.
func (c carryPREnv) openCarriedPR(t *testing.T) {
	t.Helper()
	c.carry.forwarded = carryHead
	if _, perr := c.session(t, protocol.MethodCarryPRCreate, protocol.CarryPRCreateParams{Head: carryHead, Title: "Fix it", Body: "Text"}); perr != nil {
		t.Fatal(perr)
	}
	c.forge.made()
}

func TestConnectorCannotMergeCarriedRun(t *testing.T) {
	c := newCarryPREnv(t, true)
	c.openCarriedPR(t)
	connector := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: c.member.ID, connector: "conn-1", connectorClient: "ChatGPT",
		scopes: []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl}})
	assistant := context.WithValue(t.Context(), assistantCallKey{}, true)
	params := repoParams(t, map[string]any{"run_id": string(c.run.ID), "expected_head": carryHead})
	for _, tc := range []struct {
		name  string
		ctx   context.Context
		merge bool
	}{
		{"connector", connector, false},
		{"assistant", assistant, false},
		{"a call that names no member", t.Context(), false},
		{"person", c.person(t), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value, perr := c.srv.dispatch(tc.ctx, c.member.ID, protocol.MethodRunPRMerge, params)
			made := c.forge.made()
			if !tc.merge {
				if perr == nil || perr.Code != protocol.CodeDenied || len(made) != 0 {
					t.Fatalf("%s merged a carried run: %s, %+v, %v", tc.name, value, perr, made)
				}
				if _, err := c.srv.MergeCarriedPR(tc.ctx, c.carry.shown); err == nil || len(c.forge.made()) != 0 {
					t.Fatalf("%s merged through a merge request: %v", tc.name, err)
				}
				return
			}
			var result protocol.RunPRMergeResult
			if perr != nil || json.Unmarshal(value, &result) != nil || !result.Merged || !slices.Equal(made, []string{"merge squash " + carryHead}) {
				t.Fatalf("person's merge: %s, %+v, %v", value, perr, made)
			}
		})
	}
}

// TestCarriedMergeOnlyForTreeOwner: a member who may push to and steer a
// carried session but does not own its tree is refused run.pr.merge, and
// nothing is written to the forge.
func TestCarriedMergeOnlyForTreeOwner(t *testing.T) {
	c := newCarryPREnv(t, true)
	c.openCarriedPR(t)
	params := repoParams(t, map[string]any{"run_id": string(c.run.ID), "expected_head": carryHead})
	c.carry.owner = "mem-tree-owner"
	value, perr := c.srv.dispatch(c.person(t), c.member.ID, protocol.MethodRunPRMerge, params)
	if perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "who owns this carried session") {
		t.Fatalf("a member who is not the owner merged: %s, %+v", value, perr)
	}
	if made := c.forge.made(); len(made) != 0 {
		t.Fatalf("forge writes for a refused merge: %v", made)
	}
	c.carry.owner = c.member.ID
	if _, perr = c.srv.dispatch(c.person(t), c.member.ID, protocol.MethodRunPRMerge, params); perr != nil {
		t.Fatalf("the owner's merge: %+v", perr)
	}
	if made := c.forge.made(); !slices.Equal(made, []string{"merge squash " + carryHead}) {
		t.Fatalf("the owner's merge wrote %v", made)
	}
}

// TestCarryMergeTapBindsShownTarget: a person's tap merges only what the
// merge request showed. When the pull request changed, nothing is merged
// and a new request shows what it is now.
func TestCarryMergeTapBindsShownTarget(t *testing.T) {
	c := newCarryPREnv(t, true)
	c.openCarriedPR(t)
	asked, perr := c.session(t, protocol.MethodCarryPRMerge, protocol.CarryPRMergeParams{Method: "merge"})
	if perr != nil || asked.Requested == "" {
		t.Fatalf("merge request: %+v, %+v", asked, perr)
	}
	shown := carry.Request{RunID: c.run.ID, WorkspaceID: c.ws.ID, Kind: carry.RequestMerge, Repository: "acme/app", PRNumber: 12, Head: carryHead, Base: "main",
		Login: "octocat", MergeMethod: "merge"}
	if c.carry.shown != shown {
		t.Fatalf("the request showed %+v, want %+v", c.carry.shown, shown)
	}
	fresh := shown
	asNow := func(edit func(*carry.Request)) carry.Request {
		r := fresh
		edit(&r)
		return r
	}
	shown.ID, shown.State, shown.DecidedBy = "carry-merge-1", carry.RequestAllowed, c.member.ID

	c.forge.made()
	moved := strings.Repeat("b", 40)
	for _, tc := range []struct {
		name   string
		change func()
		want   carry.Request
		merges int
	}{
		{"base", func() { c.github.snap.BaseRef = "dev" }, asNow(func(r *carry.Request) { r.Base = "dev" }), 0},
		{"head", func() { c.github.snap.HeadSHA = moved }, asNow(func(r *carry.Request) { r.Head = moved }), 0},
		{"login", func() { c.github.account.Login = "someone" }, asNow(func(r *carry.Request) { r.Login = "someone" }), 0},
		{"at the write", func() { c.forge.err = fmt.Errorf("%w: head moved", forgewrite.ErrShownChanged) }, asNow(func(*carry.Request) {}), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c.github.snap.BaseRef, c.github.snap.HeadSHA, c.github.account.Login, c.forge.err = "main", carryHead, "octocat", nil
			before, next := len(c.carry.requests), c.carry.seq+1
			tc.change()
			_, err := c.srv.MergeCarriedPR(t.Context(), shown)
			if !errors.Is(err, forgewrite.ErrShownChanged) || !strings.Contains(err.Error(), fmt.Sprintf("request carry-merge-%d asks again", next)) {
				t.Fatalf("changed merge: %v", err)
			}
			if len(c.carry.requests) != before+1 || c.carry.shown != tc.want {
				t.Fatalf("asked again %v showing %+v, want %+v", c.carry.requests[before:], c.carry.shown, tc.want)
			}
			if made := c.forge.made(); len(made) != tc.merges {
				t.Fatalf("merges sent: %v, want %d", made, tc.merges)
			}
			id := fmt.Sprintf("carry-merge-%d", next)
			if waiting, _ := c.carry.Waiting(t.Context(), c.run.ID); len(waiting) != 1 || waiting[0].ID != id {
				t.Fatalf("waiting = %+v; want only %s", waiting, id)
			}
		})
	}
	for _, tc := range []struct {
		name, want string
		change     func()
	}{
		{"asking again fails", "asking again failed: the store is closed", func() {
			c.github.snap.BaseRef, c.carry.askErr = "dev", errors.New("the store is closed")
		}},
		{"reading again fails", "reading #12 again failed: github: API request failed", func() {
			c.forge.err = fmt.Errorf("%w: head moved", forgewrite.ErrShownChanged)
			c.forge.onMerge = func() { c.github.err = errors.New("github: API request failed") }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := len(c.carry.requests)
			tc.change()
			_, err := c.srv.MergeCarriedPR(t.Context(), shown)
			c.github.snap.BaseRef, c.github.err, c.carry.askErr, c.forge.err, c.forge.onMerge = "main", nil, nil, nil, nil
			c.forge.made()
			if err == nil || errors.Is(err, forgewrite.ErrShownChanged) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v; want a plain error with %q, so the request is not withdrawn", err, tc.want)
			}
			if len(c.carry.requests) != before {
				t.Fatalf("asked again: %v", c.carry.requests[before:])
			}
		})
	}

	c.github.snap.BaseRef, c.github.snap.HeadSHA, c.github.account.Login, c.forge.err = "main", carryHead, "octocat", nil
	line, err := c.srv.MergeCarriedPR(t.Context(), shown)
	if err != nil || line != "merged #12 into main" {
		t.Fatalf("merge as shown: %q, %v", line, err)
	}
	if c.carry.lastWithdrawn() != `acme/app#12 but "carry-merge-1": merged` {
		t.Fatalf("after the tap's merge, withdrawn = %v", c.carry.withdrawn)
	}
	target := c.forge.targets[len(c.forge.targets)-1]
	if made := c.forge.made(); !slices.Equal(made, []string{"merge merge " + carryHead}) || target.BaseBranch != "main" || target.Login != "octocat" {
		t.Fatalf("merge = %v to %+v", made, target)
	}
}

// TestCarryDirectMergeRequiresOwnerAndShownHead: run.pr.merge on a carried
// session merges only for the owner of its tree, from their own connection,
// at the head commit they name.
func TestCarryDirectMergeRequiresOwnerAndShownHead(t *testing.T) {
	c := newCarryPREnv(t, true)
	c.openCarriedPR(t)
	merge := func(ctx context.Context, params map[string]any) (protocol.RunPRMergeResult, *protocol.Error) {
		params["run_id"] = string(c.run.ID)
		value, perr := c.srv.dispatch(ctx, c.member.ID, protocol.MethodRunPRMerge, repoParams(t, params))
		var result protocol.RunPRMergeResult
		if perr == nil {
			if err := json.Unmarshal(value, &result); err != nil {
				t.Fatal(err)
			}
		}
		return result, perr
	}
	if _, perr := merge(c.person(t), map[string]any{}); perr == nil || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, "expected_head") {
		t.Fatalf("no head named: %+v", perr)
	}
	if _, perr := merge(c.person(t), map[string]any{"expected_head": carryHead, "method": "octopus"}); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("merge method octopus: %+v", perr)
	}
	c.carry.owner = "mem-tree-owner"
	if _, perr := merge(c.person(t), map[string]any{"expected_head": carryHead}); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("not the owner: %+v", perr)
	}
	c.carry.owner = c.member.ID
	if made := c.forge.made(); len(made) != 0 {
		t.Fatalf("refused merges reached the forge: %v", made)
	}
	moved := strings.Repeat("b", 40)
	if _, perr := merge(c.person(t), map[string]any{"expected_head": moved}); perr != nil {
		t.Fatalf("merge at a named head: %+v", perr)
	}
	if made := c.forge.made(); !slices.Equal(made, []string{"merge squash " + moved}) {
		t.Fatalf("the forge was asked %v; want it pinned to the named head", made)
	}
	if result, perr := merge(c.person(t), map[string]any{"expected_head": carryHead}); perr != nil || !result.Merged {
		t.Fatalf("the owner's merge: %+v, %+v", result, perr)
	}
}

// TestCarryMergeAskedTwiceReusesTheRequest: a session that asks again to
// merge the same pull request gets the request that already waits; once the
// pull request shows another base, it gets a new one and the older one is
// withdrawn.
func TestCarryMergeAskedTwiceReusesTheRequest(t *testing.T) {
	c := newCarryPREnv(t, true)
	c.openCarriedPR(t)
	first, perr := c.session(t, protocol.MethodCarryPRMerge, protocol.CarryPRMergeParams{})
	if perr != nil {
		t.Fatal(perr)
	}
	second, perr := c.session(t, protocol.MethodCarryPRMerge, protocol.CarryPRMergeParams{})
	if perr != nil || second.Requested != first.Requested {
		t.Fatalf("asked again: %+v, %+v; want %s", second, perr, first.Requested)
	}
	if raised := c.carry.raised(); !slices.Equal(raised, []string{"merge"}) {
		t.Fatalf("raised %v; want one merge request", raised)
	}
	c.github.snap.BaseRef = "dev"
	third, perr := c.session(t, protocol.MethodCarryPRMerge, protocol.CarryPRMergeParams{})
	if perr != nil || third.Requested == first.Requested {
		t.Fatalf("asked after the base changed: %+v, %+v; want a new request", third, perr)
	}
	if raised := c.carry.raised(); !slices.Equal(raised, []string{"merge"}) {
		t.Fatalf("raised %v; want one new merge request", raised)
	}
	waiting, err := c.carry.Waiting(t.Context(), c.run.ID)
	if err != nil || len(waiting) != 1 || waiting[0].ID != third.Requested || waiting[0].Base != "dev" {
		t.Fatalf("waiting = %+v, %v; want only %s with base dev", waiting, err, third.Requested)
	}
	if want := `acme/app#12 but "": replaced`; c.carry.lastWithdrawn() != want {
		t.Fatalf("withdrawn %q, want %q", c.carry.lastWithdrawn(), want)
	}
}

// TestUndoDuringSnapshotStopsLiftedMerge: a lift undone while the merge
// reads the pull request turns the session's merge into a request.
func TestUndoDuringSnapshotStopsLiftedMerge(t *testing.T) {
	c := newCarryPREnv(t, true)
	c.openCarriedPR(t)
	c.carry.lifted = true
	c.github.betweenPages = func() {
		c.carry.mu.Lock()
		c.carry.lifted = false
		c.carry.mu.Unlock()
	}
	asked, perr := c.session(t, protocol.MethodCarryPRMerge, protocol.CarryPRMergeParams{})
	if perr != nil || asked.Requested == "" {
		t.Fatalf("after the undo: %+v, %+v", asked, perr)
	}
	if made := c.forge.made(); len(made) != 0 {
		t.Fatalf("merged after the undo: %v", made)
	}
}

// TestCarryCreateRequiresCurrentForward: a pull request opens only for the
// commit last forwarded to GitHub.
func TestCarryCreateRequiresCurrentForward(t *testing.T) {
	c := newCarryPREnv(t, true)
	c.carry.forwarded = strings.Repeat("2", 40)
	_, perr := c.session(t, protocol.MethodCarryPRCreate, protocol.CarryPRCreateParams{Head: carryHead, Title: "Fix it", Body: "Text"})
	if perr == nil || perr.Message != "carry.pr.create: push first: git push origin HEAD:cloudfield/run-x-do-things" {
		t.Fatalf("an earlier forward: %+v", perr)
	}
	value, perr := c.srv.dispatch(t.Context(), c.member.ID, protocol.MethodRunPRCreate, repoParams(t, map[string]any{"run_id": string(c.run.ID), "title": "Fix it", "body": "Text",
		"expected": map[string]string{"branch": "cloudfield/run-x-do-things", "head": carryHead}}))
	var result protocol.RunPRCreateResult
	if perr != nil || json.Unmarshal(value, &result) != nil || !strings.Contains(result.Error, "push first") {
		t.Fatalf("run.pr.create on an earlier forward: %s, %+v", value, perr)
	}
	if made := c.forge.made(); len(made) != 0 {
		t.Fatalf("created on an earlier forward: %v", made)
	}
	c.carry.forwarded, c.carry.forwardedTo = carryHead, "fork/app"
	if _, perr = c.session(t, protocol.MethodCarryPRCreate, protocol.CarryPRCreateParams{Head: carryHead, Title: "Fix it", Body: "Text"}); perr == nil || !strings.Contains(perr.Message, "push first") {
		t.Fatalf("a forward to another repository: %+v", perr)
	}
	c.carry.forwardedTo = "acme/app"
	if opened, perr := c.session(t, protocol.MethodCarryPRCreate, protocol.CarryPRCreateParams{Head: carryHead, Title: "Fix it", Body: "Text"}); perr != nil || opened.Number != 12 {
		t.Fatalf("the current forward: %+v, %+v", opened, perr)
	}
}

// allowed is the merge request the session raised, allowed by the owner.
func (c carryPREnv) allowed(t *testing.T) carry.Request {
	t.Helper()
	if asked, perr := c.session(t, protocol.MethodCarryPRMerge, protocol.CarryPRMergeParams{}); perr != nil || asked.Requested == "" {
		t.Fatalf("merge request: %+v, %+v", asked, perr)
	}
	r := c.carry.shown
	r.ID, r.State, r.DecidedBy = "carry-merge-1", carry.RequestAllowed, c.member.ID
	return r
}

// TestCarryMergeConflictReasks: a merge GitHub refuses because the head
// moved after the last read asks the person again with the new head.
func TestCarryMergeConflictReasks(t *testing.T) {
	c := newCarryPREnv(t, true)
	c.openCarriedPR(t)
	r := c.allowed(t)
	moved := strings.Repeat("b", 40)
	c.forge.err = fmt.Errorf("#12 changed before the merge: %w: %w", &forgewrite.Error{Status: 409, Message: "Head branch was modified"}, forgewrite.ErrShownChanged)
	c.forge.onMerge = func() { c.github.snap.HeadSHA = moved }
	_, err := c.srv.MergeCarriedPR(t.Context(), r)
	if !errors.Is(err, forgewrite.ErrShownChanged) || !strings.Contains(err.Error(), "asks again") {
		t.Fatalf("conflict: %v", err)
	}
	if c.carry.shown.Head != moved {
		t.Fatalf("asked again showing %+v", c.carry.shown)
	}
}

// TestCarryTapOnMergedPullRequestEndsTheRequest: a tap on a merge request
// whose pull request GitHub already merged writes nothing to the forge,
// asks nothing new, and ends the other waiting requests for it.
func TestCarryTapOnMergedPullRequestEndsTheRequest(t *testing.T) {
	c := newCarryPREnv(t, true)
	c.openCarriedPR(t)
	r := c.allowed(t)
	c.github.snap.State, c.github.snap.HeadSHA = "merged", strings.Repeat("c", 40)
	before := len(c.carry.requests)
	_, err := c.srv.MergeCarriedPR(t.Context(), r)
	if !errors.Is(err, reason.ErrAlreadyMerged) || errors.Is(err, forgewrite.ErrShownChanged) {
		t.Fatalf("tap on a merged pull request: %v", err)
	}
	if made := c.forge.made(); len(made) != 0 || len(c.carry.requests) != before {
		t.Fatalf("merged %v or asked again %v", made, c.carry.requests[before:])
	}
	if c.carry.lastWithdrawn() != `acme/app#12 but "carry-merge-1": merged` {
		t.Fatalf("withdrawn = %v", c.carry.withdrawn)
	}
}

// TestCarryOriginChangeInvalidatesForwardAndTap: a tap after the workspace
// origin moved to another repository merges nothing and asks nothing new.
func TestCarryOriginChangeInvalidatesForwardAndTap(t *testing.T) {
	c := newCarryPREnv(t, true)
	c.openCarriedPR(t)
	r := c.allowed(t)
	if err := c.store.SetWorkspaceOrigin(t.Context(), c.ws.ID, "https://github.com/acme/other.git"); err != nil {
		t.Fatal(err)
	}
	before := len(c.carry.requests)
	_, err := c.srv.MergeCarriedPR(t.Context(), r)
	if !errors.Is(err, reason.ErrTargetGone) || errors.Is(err, forgewrite.ErrShownChanged) || !strings.Contains(err.Error(), "acme/other") {
		t.Fatalf("tap after the origin moved: %v", err)
	}
	if made := c.forge.made(); len(made) != 0 || len(c.carry.requests) != before {
		t.Fatalf("merged %v or asked again %v after the origin moved", made, c.carry.requests[before:])
	}
}

// TestCarriedForgeCallsUseTreeOwnersLogin: a session in a tree another
// member owns reads, opens and merges with the owner's login, and only the
// owner's decision merges.
func TestCarriedForgeCallsUseTreeOwnersLogin(t *testing.T) {
	c := newCarryPREnv(t, true)
	_, root := addMember(t, c.testEnv, "Rosa", domain.RoleCollaborator, false)
	c.carry.owner = root.ID
	c.openCarriedPR(t)
	if target := c.forge.targets[len(c.forge.targets)-1]; target.Member != root.ID {
		t.Fatalf("created with %s's login", target.Member)
	}
	r := c.allowed(t)
	if !slices.ContainsFunc(c.github.lookups, func(l string) bool { return strings.HasPrefix(l, "snapshot "+string(root.ID)+" acme/app#12") }) {
		t.Fatalf("lookups = %v; want the owner's login", c.github.lookups)
	}
	if _, err := c.srv.MergeCarriedPR(t.Context(), r); err == nil {
		t.Fatal("a request the owner did not decide merged")
	}
	r.DecidedBy = root.ID
	if _, err := c.srv.MergeCarriedPR(t.Context(), r); err != nil {
		t.Fatalf("the owner's merge: %v", err)
	}
	if target := c.forge.targets[len(c.forge.targets)-1]; target.Member != root.ID {
		t.Fatalf("merged with %s's login", target.Member)
	}
}

// TestCarryReadsRaiseLoginRequest: a read that finds no usable GitHub login
// asks the owner to connect GitHub.
func TestCarryReadsRaiseLoginRequest(t *testing.T) {
	c := newCarryPREnv(t, true)
	c.openCarriedPR(t)
	c.carry.raised()
	c.github.err = githubservice.ErrNoLogin
	for _, method := range []string{protocol.MethodCarryPRView, protocol.MethodCarryPRMerge} {
		_, perr := c.session(t, method, map[string]any{})
		if perr == nil || perr.Code != protocol.CodeDenied || !strings.HasSuffix(perr.Message, " has been asked to connect GitHub") {
			t.Fatalf("%s without a login: %+v", method, perr)
		}
		if raised := c.carry.raised(); !slices.Equal(raised, []string{"github_login"}) {
			t.Fatalf("%s raised %v", method, raised)
		}
	}
	value, perr := c.srv.dispatch(t.Context(), c.member.ID, protocol.MethodRunPRFeedback, repoParams(t, map[string]any{"run_id": string(c.run.ID)}))
	var result protocol.RunPRFeedbackResult
	if perr != nil || json.Unmarshal(value, &result) != nil || !strings.HasSuffix(result.Error, " has been asked to connect GitHub") {
		t.Fatalf("run.pr.feedback without a login: %s, %+v", value, perr)
	}
}

// TestCarryGitHub443OriginOpensPR holds that a workspace whose origin names
// github.com with its port opens a carried pull request on that repository.
func TestCarryGitHub443OriginOpensPR(t *testing.T) {
	c := newCarryPREnv(t, true)
	if err := c.store.SetWorkspaceOrigin(t.Context(), c.ws.ID, "https://github.com:443/acme/app.git"); err != nil {
		t.Fatal(err)
	}
	c.carry.forwarded = carryHead
	if _, perr := c.session(t, protocol.MethodCarryPRCreate, protocol.CarryPRCreateParams{Head: carryHead, Title: "Fix it", Body: "Text"}); perr != nil {
		t.Fatalf("pr create: %+v", perr)
	}
	c.forge.mu.Lock()
	defer c.forge.mu.Unlock()
	if len(c.forge.targets) != 1 || c.forge.targets[0].Repository != "acme/app" {
		t.Fatalf("pull requests opened on %+v, want one on acme/app", c.forge.targets)
	}
}
