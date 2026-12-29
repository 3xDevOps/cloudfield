package endpoint

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/forgetest"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/github"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestMain lets the test binary stand in for the server binary the
// pre-receive hook runs.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "carry-hook" {
		os.Exit(RunHook(os.Stdin, os.Stderr, os.Getenv))
	}
	os.Exit(m.Run())
}

type fakeCarry struct {
	mu       sync.Mutex
	owner    domain.MemberID
	confined map[domain.RunID]bool
	allowed  map[string]bool
	forced   []string
	requests []carry.Request
	logins   []domain.Run
	refusals []carry.Refusal
	accepted []string
	worked   []domain.MemberID
}

func (c *fakeCarry) Sandbox(_ context.Context, run domain.RunID) (carry.Confinement, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.confined[run] {
		return carry.Confinement{}, false, nil
	}
	return carry.Confinement{Confined: true, Sandbox: "sbx-1"}, true, nil
}

// allow allows the force push of the session's branch in repository from
// old to new.
func (c *fakeCarry) allow(repository, old, new string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.allowed[repository+" refs/heads/"+testBranch+" "+old+" "+new] = true
}

func (c *fakeCarry) ForcePushAllowed(_ context.Context, _ domain.RunID, _ domain.WorkspaceID, repository, ref, old, new string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.allowed[repository+" "+ref+" "+old+" "+new], nil
}

func (c *fakeCarry) ForcePushed(_ context.Context, _ domain.RunID, _ domain.WorkspaceID, repository, ref, old, new string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := repository + " " + ref + " " + old + " " + new
	if !c.allowed[key] {
		return fmt.Errorf("no allowed force push %s", key)
	}
	delete(c.allowed, key)
	c.forced = append(c.forced, key)
	return nil
}

func (c *fakeCarry) forcePushed() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.forced)
}

func (c *fakeCarry) Accepted(_ context.Context, _ domain.RunID, _ domain.WorkspaceID, ref string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.accepted = append(c.accepted, ref)
	return nil
}

// Raise keeps one request per kind, workspace, repository and ref, as
// carry.Service does: a second takes the first one's place and id.
func (c *fakeCarry) Raise(_ context.Context, r carry.Request) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, w := range c.requests {
		if w.Kind == r.Kind && w.WorkspaceID == r.WorkspaceID && w.Repository == r.Repository && w.Ref == r.Ref {
			c.requests[i] = r
			return fmt.Sprintf("req-%d", i+1), nil
		}
	}
	c.requests = append(c.requests, r)
	return fmt.Sprintf("req-%d", len(c.requests)), nil
}

func (c *fakeCarry) RequestLogin(_ context.Context, run domain.Run, _ error) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.logins = append(c.logins, run)
	return fmt.Sprintf("login-%d", len(c.logins)), nil
}

func (c *fakeCarry) Refuse(_ context.Context, r carry.Refusal) (carry.Refusal, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refusals = append(c.refusals, r)
	return r, nil
}

func (c *fakeCarry) LoginWorked(_ context.Context, member domain.MemberID) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.worked = append(c.worked, member)
	return nil
}

func (c *fakeCarry) Owner(context.Context, domain.RunID) (domain.MemberID, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.owner, nil
}

func (c *fakeCarry) lastRefusal(t testing.TB) carry.Refusal {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.refusals) == 0 {
		t.Fatal("no refusal was recorded")
	}
	return c.refusals[len(c.refusals)-1]
}

func (c *fakeCarry) raised() []carry.Request {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]carry.Request(nil), c.requests...)
}

type fakeStore struct {
	mu       sync.Mutex
	runs     map[domain.RunID]domain.Run
	wss      map[domain.WorkspaceID]domain.Workspace
	forwards map[string]store.CarryForward
}

func (s *fakeStore) GetRun(_ context.Context, id domain.RunID) (*domain.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, ok := s.runs[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &run, nil
}

func (s *fakeStore) GetWorkspace(_ context.Context, id domain.WorkspaceID) (*domain.Workspace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ws, ok := s.wss[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &ws, nil
}

func (s *fakeStore) GetMember(_ context.Context, id domain.MemberID) (*domain.Member, error) {
	return &domain.Member{ID: id, DisplayName: "Ada"}, nil
}

func (s *fakeStore) PutCarryForward(_ context.Context, f store.CarryForward) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forwards[string(f.RunID)+"|"+string(f.WorkspaceID)+"|"+f.Branch] = f
	return nil
}

func (s *fakeStore) GetCarryForward(_ context.Context, run domain.RunID, ws domain.WorkspaceID, branch string) (store.CarryForward, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.forwards[string(run)+"|"+string(ws)+"|"+branch]
	if !ok {
		return store.CarryForward{}, store.ErrNotFound
	}
	return f, nil
}

func (s *fakeStore) setRun(run domain.Run) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs[run.ID] = run
}

func (s *fakeStore) setOrigin(ws domain.WorkspaceID, origin string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.wss[ws]
	w.Origin = origin
	s.wss[ws] = w
}

type fakeRepos map[domain.WorkspaceID]string

func (r fakeRepos) CarryRepo(_ context.Context, ws domain.WorkspaceID) (gitengine.CarryRepo, error) {
	path, ok := r[ws]
	if !ok {
		return gitengine.CarryRepo{}, store.ErrNotFound
	}
	return gitengine.CarryRepo{Path: path, Objects: filepath.Join(path, "objects"), Bound: 1 << 30}, nil
}

var errNoLogin = errors.New("no GitHub login for member-1")

type fakeCredentials struct {
	mu    sync.Mutex
	token string
	err   error
	read  []domain.MemberID
}

func (c *fakeCredentials) Credentials(_ context.Context, member domain.MemberID) (string, github.Account, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.read = append(c.read, member)
	return c.token, github.Account{ID: forgetest.UserID, Login: forgetest.Login}, c.err
}

type fakeBus struct {
	mu     sync.Mutex
	events []events.Event
}

func (b *fakeBus) Publish(_ context.Context, e events.Event) (events.Event, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events = append(b.events, e)
	return e, nil
}

// env is one confined session pushing through the endpoint to a fake
// forge. srv stands in for the proxy: it hands every request to ServeGit
// with the session and workspace as the store has them now.
type env struct {
	f        *forgetest.Forge
	h        *Handler
	carry    *fakeCarry
	store    *fakeStore
	creds    *fakeCredentials
	repos    fakeRepos
	bus      *fakeBus
	srv      *httptest.Server
	base     string
	wsRepo   string
	work     string
	sandbox  []string
	fullName string
	// posts counts the pushes that reached the endpoint's receive-pack.
	posts atomic.Int32
}

const (
	testRun    domain.RunID       = "run-1"
	testWS     domain.WorkspaceID = "ws-app"
	testBranch                    = "cloudfield/fix"
)

type envOptions struct {
	repo   forgetest.RepoOptions
	origin string
	launch bool
	// files are committed on the forge's main before the session starts.
	files map[string]string
	// state is the server's data directory; a new temporary one when empty.
	state string
}

func newEnv(t testing.TB, opts envOptions) *env {
	t.Helper()
	e := &env{f: forgetest.New(t), fullName: "acme/app"}
	e.base = e.f.CreateRepo(e.fullName, opts.repo)
	if len(opts.files) > 0 {
		e.base = e.forgeCommit(t, "main", opts.files)
	}
	dir := t.TempDir()
	e.wsRepo = filepath.Join(dir, "ws.git")
	hostGit(t, e.f, "", "clone", "--quiet", "--bare", e.f.GitURL(e.fullName), e.wsRepo)

	origin := opts.origin
	if origin == "" {
		origin = "https://github.com/" + e.fullName + ".git"
	}
	run := domain.Run{
		ID: testRun, WorkspaceID: testWS, MemberID: "member-1", Status: domain.RunRunning,
		Branch: testBranch, BaseBranch: "main", BaseCommit: e.base,
	}
	if opts.launch {
		run.BranchSource = domain.BranchLaunch
	}
	e.store = &fakeStore{
		runs:     map[domain.RunID]domain.Run{run.ID: run},
		wss:      map[domain.WorkspaceID]domain.Workspace{testWS: {ID: testWS, Name: "app", Origin: origin}},
		forwards: map[string]store.CarryForward{},
	}
	e.carry = &fakeCarry{owner: run.MemberID, confined: map[domain.RunID]bool{testRun: true}, allowed: map[string]bool{}}
	e.creds = &fakeCredentials{token: forgetest.Token}
	e.bus = &fakeBus{}
	e.repos = fakeRepos{testWS: e.wsRepo}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	state := opts.state
	if state == "" {
		state = t.TempDir()
	}
	e.h, err = New(Config{
		Carry: e.carry, Store: e.store, Repos: e.repos, Credentials: e.creds, Bus: e.bus,
		StateDir: state, HookCommand: self,
		Forge: Forge{GitURL: e.f.URL, APIURL: e.f.URL, CAFile: e.f.CAFile},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e.h.Start(ctx)
	e.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		run, err := e.store.GetRun(r.Context(), testRun)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		ws, err := e.store.GetWorkspace(r.Context(), run.WorkspaceID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/git-receive-pack") {
			e.posts.Add(1)
		}
		e.h.ServeGit(w, r, run, ws)
	}))
	t.Cleanup(e.srv.Close)

	home := t.TempDir()
	e.sandbox = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_TERMINAL_PROMPT=0", "LC_ALL=C",
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
	}
	e.work = filepath.Join(dir, "work")
	e.git(t, "", "clone", "--quiet", e.srv.URL+"/"+string(testWS)+".git", e.work)
	e.git(t, e.work, "checkout", "--quiet", "-b", testBranch)
	e.f.ResetRequests()
	return e
}

// noForgeWrite fails t when the forge received a push or an API call;
// fetches are not counted.
func (e *env) noForgeWrite(t testing.TB) {
	t.Helper()
	for _, r := range e.f.Requests() {
		if strings.HasSuffix(r.Path, "/git-receive-pack") || r.Query == "service=git-receive-pack" || strings.HasPrefix(r.Path, "/repos/") {
			t.Errorf("the forge received %s %s?%s", r.Method, r.Path, r.Query)
		}
	}
}

// hostGit runs git as the test itself, reaching the fake forge with its
// login.
func hostGit(t testing.TB, f *forgetest.Forge, dir string, args ...string) string {
	t.Helper()
	argv := append([]string{"-c", "http.extraHeader=Authorization: " + forgetest.BasicAuth(forgetest.Token)}, args...)
	if dir != "" {
		argv = append([]string{"-C", dir}, argv...)
	}
	cmd := exec.Command("git", argv...)
	cmd.Env = append(f.GitEnv(), "PATH="+os.Getenv("PATH"), "HOME="+t.TempDir(),
		"GIT_AUTHOR_NAME=Other", "GIT_AUTHOR_EMAIL=other@example.com",
		"GIT_COMMITTER_NAME=Other", "GIT_COMMITTER_EMAIL=other@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// git runs git as the sandbox does: no login, only the endpoint.
func (e *env) git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	out, err := e.gitErr(dir, args...)
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func (e *env) gitErr(dir string, args ...string) (string, error) {
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	cmd := exec.Command("git", args...)
	cmd.Env = e.sandbox
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// commit writes file in the sandbox's checkout and commits it.
func (e *env) commit(t testing.TB, file, content string) string {
	t.Helper()
	path := filepath.Join(e.work, file)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	e.git(t, e.work, "add", "-A")
	e.git(t, e.work, "commit", "--quiet", "-m", "change "+file)
	return e.git(t, e.work, "rev-parse", "HEAD")
}

// push runs git push with args, "origin" included.
func (e *env) push(args ...string) (string, error) {
	return e.gitErr(e.work, append([]string{"push"}, args...)...)
}

// forwarded records head as the session's last forward of its branch and
// puts it on the forge's branch, as an earlier accepted push would have.
func (e *env) forwarded(t testing.TB, head string) {
	t.Helper()
	if err := e.store.PutCarryForward(t.Context(), store.CarryForward{
		RunID: testRun, WorkspaceID: testWS, Branch: testBranch, Repository: e.fullName, Head: head,
	}); err != nil {
		t.Fatal(err)
	}
	hostGit(t, e.f, e.work, "push", "--quiet", e.f.GitURL(e.fullName), head+":refs/heads/"+testBranch)
}

// forgeCommit commits files on the forge's branch as another person would,
// creating the branch from main when it is absent, and returns the commit.
func (e *env) forgeCommit(t testing.TB, branch string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "other")
	hostGit(t, e.f, "", "clone", "--quiet", e.f.GitURL(e.fullName), dir)
	if e.f.Ref(e.fullName, "refs/heads/"+branch) != "" {
		hostGit(t, e.f, dir, "checkout", "--quiet", branch)
	} else {
		hostGit(t, e.f, dir, "checkout", "--quiet", "-b", branch)
	}
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	hostGit(t, e.f, dir, "add", "-A")
	hostGit(t, e.f, dir, "commit", "--quiet", "--allow-empty", "-m", "other change")
	hostGit(t, e.f, dir, "push", "--quiet", "origin", "HEAD:refs/heads/"+branch)
	return hostGit(t, e.f, dir, "rev-parse", "HEAD")
}

// mustRefuse pushes and wants it refused with want in git's output and kind
// recorded, the forge's branch left as it was.
func (e *env) mustRefuse(t testing.TB, kind carry.RefusalKind, want string, args ...string) {
	t.Helper()
	before := e.f.Ref(e.fullName, "refs/heads/"+testBranch)
	out, err := e.push(args...)
	if err == nil {
		t.Fatalf("push %v went through:\n%s", args, out)
	}
	if !strings.Contains(out, want) {
		t.Fatalf("push %v output lacks %q:\n%s", args, want, out)
	}
	if got := e.carry.lastRefusal(t); got.Kind != kind {
		t.Fatalf("push %v recorded %q, want %q", args, got.Kind, kind)
	}
	if after := e.f.Ref(e.fullName, "refs/heads/"+testBranch); after != before {
		t.Fatalf("the forge's %s moved from %q to %q on a refused push", testBranch, before, after)
	}
}
