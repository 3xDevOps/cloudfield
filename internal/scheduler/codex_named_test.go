package scheduler

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type namedTestRuntime struct {
	staged   atomic.Int32
	missing  atomic.Bool
	attempts atomic.Int32
	attaches atomic.Int32
	runtime.Runtime
	runtime.ManagedExecRuntime
}

func (r *namedTestRuntime) Create(ctx context.Context, spec runtime.Spec) (runtime.ID, error) {
	for _, m := range spec.Mounts {
		if m.Kind == runtime.MountCodexSignIn && strings.HasPrefix(spec.Name, "login-") && m.ContainerPath == spec.Env["CODEX_HOME"] {
			r.staged.Add(1)
		}
	}
	return r.Runtime.Create(ctx, spec)
}

func (r *namedTestRuntime) Attach(ctx context.Context, id runtime.ID) (runtime.Attachment, error) {
	r.attaches.Add(1)
	return r.Runtime.Attach(ctx, id)
}

func (*namedTestRuntime) CheckSubpathAPI(context.Context) error { return nil }
func (r *namedTestRuntime) CheckCodexHome(_ context.Context, id runtime.ID, base, target string) error {
	r.attempts.Add(1)
	if r.missing.Load() {
		return errors.New("missing selected mount")
	}
	var rt *fakeRuntime
	switch v := r.Runtime.(type) {
	case *codexRuntime:
		rt = v.fakeRuntime
	case *acpRuntime:
		rt = v.fakeRuntime
	case *codexLoginRuntime:
		rt = v.fakeRuntime
	}
	c, err := rt.get(id)
	if err != nil {
		return err
	}
	for _, m := range c.spec.Mounts {
		if m.Kind == runtime.MountCodexLogin && m.HostPath == base && m.Subpath == ".codex" && m.ContainerPath == target && !m.ReadOnly && c.spec.Env["CODEX_HOME"] == target {
			return memberhome.CheckCodexSetup(base)
		}
	}
	return errors.New("missing selected mount")
}

func namedTestConfig(t *testing.T) func(*Config) {
	t.Helper()
	t.Setenv("CODEX_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	logins, err := memberhome.NewLogins(filepath.Join(t.TempDir(), "logins"))
	if err != nil {
		t.Fatal(err)
	}
	return func(c *Config) {
		c.Logins = logins
		c.Runtime = &namedTestRuntime{Runtime: c.Runtime, ManagedExecRuntime: c.Runtime.(runtime.ManagedExecRuntime)}
	}
}

func fakeCodexAuth(t *testing.T, account string) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{"auth_mode": "chatgpt", "tokens": map[string]string{"account_id": account, "access_token": rand.Text(), "refresh_token": rand.Text()}})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func namedDevice(t *testing.T, e *testEnv, name, auth string, replace domain.LoginID) (domain.AgentLogin, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var id domain.LoginID
	var err error
	if replace == "" {
		id, err = e.sched.BeginLoginSignIn(ctx, e.member.ID, "codex", name, false, false, nil)
	} else {
		id, err = e.sched.BeginLoginReplace(ctx, e.member.ID, "codex", replace, false, nil)
	}
	if err != nil {
		return domain.AgentLogin{}, err
	}
	att := newSignInAttachment()
	e.rt.mu.Lock()
	e.rt.execTTYHook = func(_ context.Context, cid runtime.ID, argv []string, _ string, _, _ uint) (runtime.Attachment, error) {
		if !slices.Equal(argv, []string{"codex", "login", "--device-auth"}) {
			return nil, errors.New("wrong login command")
		}
		c, getErr := e.rt.get(cid)
		if getErr != nil {
			return nil, getErr
		}
		dir := hostPathAt(t, c.spec, ".codex")
		if c.spec.Env["CODEX_HOME"] != filepath.Join(c.spec.Env["HOME"], ".codex") || !strings.HasPrefix(dir, e.cfg.Logins.Root()+"/") {
			return nil, errors.New("wrong login directory")
		}
		if auth != "" {
			writeHomeFile(t, dir, "auth.json", auth)
		}
		_ = att.pw.Close()
		return att, nil
	}
	e.rt.mu.Unlock()
	if _, err = e.sched.StartLoginSignIn(ctx, e.member.ID, id, 80, 24); err != nil {
		return domain.AgentLogin{}, err
	}
	return e.sched.LoginSignInResult(ctx, e.member.ID, "codex", id)
}

func namedReady(t *testing.T, e *testEnv) {
	t.Helper()
	startScheduler(t, e.sched)
	select {
	case <-e.sched.RecoveryReady():
	case <-time.After(5 * time.Second):
		t.Fatal("recovery timeout")
	}
	waitFor(t, "recovery", func() bool { return e.sched.retainedListed.Load() })
}

func TestNamedCodexStandard(t *testing.T) {
	e, rt, _ := newCodexEnv(t, namedTestConfig(t), func(c *Config) { c.RunContainerTTL = time.Hour })
	namedReady(t, e)
	home, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	def := fakeCodexAuth(t, "default")
	writeHomeFile(t, home, ".codex/auth.json", def)
	ctx := t.Context()
	launch := func(id domain.LoginID) (*domain.Run, error) {
		return e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "test", "codex", domain.LaunchTUI, domain.LaunchOptions{AccountLogin: id})
	}
	var runs []*domain.Run
	for _, name := range []string{"a", "b"} {
		login, err := namedDevice(t, e, name, fakeCodexAuth(t, name), "")
		if err != nil {
			t.Fatal(err)
		}
		if login.Automatic || login.Shared || !login.ID.Added() {
			t.Fatal("not private")
		}
		run, err := launch(login.ID)
		if err != nil {
			t.Fatal(err)
		}
		runs = append(runs, run)
		srv, _ := rt.bridge(t, len(runs))
		dialed(t, srv, 1)
		c := e.rt.byName(string(run.ID))
		dir, _ := e.cfg.Logins.Path(e.member.ID, "codex", login.ID)
		if run.AccountLogin != login.ID || !run.Fallback.Disabled || hostPathAt(t, c.spec, ".codex") != filepath.Join(dir, ".codex") {
			t.Fatal("wrong launch identity")
		}
		if _, err = e.sched.BeginLoginReplace(ctx, e.member.ID, "codex", login.ID, false, nil); err == nil || !strings.Contains(err.Error(), "cloudfield agent logins codex") {
			t.Fatalf("busy replacement: %v", err)
		}
		if _, err = launch(login.ID); err == nil || !strings.Contains(err.Error(), "refresh") {
			t.Fatalf("concurrent redemption admitted or wrong error: %v", err)
		}
		if inherited, err := e.sched.ChildLogin(ctx, e.ws.ID, e.member.ID, e.member.ID, login.ID, "codex", domain.LaunchTUI, domain.PermissionDefault); err == nil || inherited != "" {
			t.Fatalf("child: %v", err)
		} else if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "refresh") || strings.Contains(err.Error(), "End the session") {
			t.Error("child refusal should explain contention without asking the parent to end its own session")
		}
	}
	if e.cfg.Runtime.(*namedTestRuntime).staged.Load() != 2 {
		t.Error("device sign-in needs a staging mount")
	}
	if used, err := e.sched.LoginInUse(ctx, domain.AccountOf(e.member.ID), "codex"); err != nil || len(used) != 0 {
		t.Fatal("default blocked by a named login")
	}
	if id, err := e.sched.StartLogin(ctx, e.ws.ID, e.member.ID, e.member.ID, "codex", domain.LaunchTUI, domain.PermissionDefault); err != nil || id != "" {
		t.Fatalf("unnamed: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(home, ".codex/auth.json")); err != nil || string(got) != def {
		t.Fatal("default changed")
	}
	first := runs[0]
	if err := e.sched.CloseRun(ctx, first.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, first.ID, domain.RunMerged)
	if err := e.sched.codexReplaceReady(ctx, e.member.ID, first.AccountLogin, memberhome.LoginSubscription); err == nil {
		t.Fatal("retained replacement permitted")
	}
	other := runs[1].Account()
	if _, err := e.sched.ResumeSession(ctx, first.ID, e.member.ID, ResumeOptions{Account: &other}); err == nil {
		t.Fatal("resume changed login")
	}
	if _, err := e.sched.ResumeSession(ctx, first.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatal(err)
	}
	waitAwake(t, e.sched, first.ID)
	survivor := e.rt.byName(string(runs[1].ID))
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetWorkspaceEnvironment(ctx, e.ws.ID, domain.WorkspaceEnvironment{Variables: map[string]string{"OPENAI_API_KEY": "future"}}); err != nil {
		t.Fatal(err)
	}
	rt.mu.Lock()
	prior := len(rt.execs)
	rt.mu.Unlock()
	s2 := e.newScheduler(t, e.cfg.Runtime, newFakePTY())
	startScheduler(t, s2)
	select {
	case <-s2.RecoveryReady():
	case <-time.After(10 * time.Second):
		t.Fatal("restart timed out")
	}
	if e.rt.byName(string(runs[1].ID)) != survivor {
		t.Fatal("future environment change lost the running container")
	}
	rt.bridge(t, prior+2)
	if _, buildErr := s2.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "new", "codex", domain.LaunchTUI, domain.LaunchOptions{AccountLogin: runs[1].AccountLogin}); buildErr == nil || !strings.Contains(buildErr.Error(), "OPENAI_API_KEY") {
		t.Fatalf("new launch on conflicting workspace: %v", buildErr)
	}
	for _, run := range runs {
		stored, err := e.db.GetRun(ctx, run.ID)
		if err != nil || stored.Account() != run.Account() {
			t.Fatal("restart lost identity")
		}
	}
}

func TestNamedCodexMissingMount(t *testing.T) {
	for _, where := range []string{"resume", "recovery"} {
		t.Run(where, func(t *testing.T) {
			e, rt, _ := newCodexEnv(t, namedTestConfig(t), func(c *Config) { c.RunContainerTTL = time.Hour })
			namedReady(t, e)
			login, err := namedDevice(t, e, "work", fakeCodexAuth(t, "work"), "")
			if err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "test", "codex", domain.LaunchTUI, domain.LaunchOptions{AccountLogin: login.ID})
			if err != nil {
				t.Fatal(err)
			}
			srv, _ := rt.bridge(t, 1)
			dialed(t, srv, 1)
			gate := e.cfg.Runtime.(*namedTestRuntime)
			if where == "resume" {
				if err = e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
					t.Fatal(err)
				}
				e.waitStoreStatus(t, run.ID, domain.RunMerged)
			} else if err = e.sched.Close(); err != nil {
				t.Fatal(err)
			}
			checks, attaches := gate.attempts.Load(), gate.attaches.Load()
			gate.missing.Store(true)
			if where == "resume" {
				if _, err = e.sched.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{}); err == nil || !strings.Contains(err.Error(), "missing selected mount") {
					t.Fatalf("missing mount on resume: %v", err)
				}
			} else {
				s2 := e.newScheduler(t, gate, newFakePTY())
				startScheduler(t, s2)
				select {
				case <-s2.RecoveryReady():
				case <-time.After(10 * time.Second):
					t.Fatal("recovery timeout")
				}
			}
			if gate.attempts.Load() == checks || gate.attaches.Load() != attaches {
				t.Fatal("reattached before checking the named login")
			}
			if where == "resume" {
				checks = gate.attempts.Load()
				if err = e.sched.WakeRun(ctx, run.ID, e.member.ID); err == nil || !strings.Contains(err.Error(), "missing selected mount") {
					t.Errorf("missing mount on wake: %v", err)
				}
				cid := e.rt.byName(string(run.ID)).id
				info, inspectErr := gate.Inspect(ctx, cid)
				if inspectErr != nil || !info.Paused || gate.attempts.Load() == checks || gate.attaches.Load() != attaches {
					t.Fatal("wake did not recheck and freeze before attachment")
				}
				gate.missing.Store(false)
				if err = e.sched.WakeRun(ctx, run.ID, e.member.ID); err != nil {
					t.Fatal(err)
				}
				waitAwake(t, e.sched, run.ID)
				if gate.attaches.Load() <= attaches {
					t.Fatal("retry did not reattach")
				}
			}
		})
	}
}

func TestNamedCodexResumeDenial(t *testing.T) {
	e, _, _ := newCodexEnv(t, namedTestConfig(t))
	namedReady(t, e)
	ctx := t.Context()
	login, err := namedDevice(t, e, "work", fakeCodexAuth(t, "work"), "")
	if err != nil {
		t.Fatal(err)
	}
	create := func(id domain.LoginID, status domain.RunStatus) domain.RunID {
		t.Helper()
		r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, AccountMemberID: e.member.ID, AccountLogin: id, Harness: "codex", Task: "test", Mode: domain.LaunchTUI, Status: status}
		if createErr := e.db.CreateRun(ctx, r); createErr != nil {
			t.Fatal(createErr)
		}
		return r.ID
	}
	create(login.ID, domain.RunRunning)
	denied := errors.New("caller refused")
	for _, id := range []domain.LoginID{login.ID, "lgn-missing000"} {
		ended := create(id, domain.RunMerged)
		opts := ResumeOptions{Allowed: func(*domain.Run) error { return denied }}
		if _, err = e.sched.ResumeSession(ctx, ended, e.member.ID, opts); !errors.Is(err, denied) {
			t.Error("did not return the caller's refusal first")
		}
		if got, getErr := e.db.GetRun(ctx, ended); getErr != nil || got.Status != domain.RunMerged || e.rt.byName(string(ended)) != nil {
			t.Fatal("refused session reopened")
		}
	}
}

func TestNamedCodexAdapters(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mode    domain.LaunchMode
		adapter bool
	}{{"enhanced", domain.LaunchACP, true}, {"background-acp", domain.LaunchHeadless, true}, {"background-exec", domain.LaunchHeadless, false}} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := newACPEnv(t, namedTestConfig(t), func(cfg *Config) {
				cfg.RunSleepAfter = time.Nanosecond
				cfg.sleepAnyAgent = true
			})
			namedReady(t, e)
			home, err := e.cfg.Homes.Path(e.member.ID)
			if err != nil {
				t.Fatal(err)
			}
			p, _ := harness.Lookup("codex")
			if tc.adapter {
				for _, name := range []string{"codex", p.ACPArgs[0]} {
					file := filepath.Join(".local/bin", name)
					writeHomeFile(t, home, file, "fake")
					if err = os.Chmod(filepath.Join(home, file), 0700); err != nil {
						t.Fatal(err)
					}
				}
			}
			login, err := namedDevice(t, e, "work", fakeCodexAuth(t, "work"), "")
			if err != nil {
				t.Fatal(err)
			}
			run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "test", "codex", tc.mode, domain.LaunchOptions{AccountLogin: login.ID})
			if err != nil {
				t.Fatal(err)
			}
			waitFor(t, "container", func() bool { return e.rt.byName(string(run.ID)) != nil })
			c := e.rt.byName(string(run.ID))
			if tc.adapter {
				e.opened(t, run.ID)
			}
			if run.ACP != tc.adapter || c.spec.Env["CODEX_HOME"] != filepath.Join(c.spec.Env["HOME"], ".codex") || !strings.Contains(hostPathAt(t, c.spec, ".codex"), string(login.ID)) {
				t.Fatalf("wrong launch, ACP=%v", run.ACP)
			}
			if tc.mode == domain.LaunchACP {
				waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
				e.sleepRun(t, run.ID)
				if err = e.db.SetWorkspaceEnvironment(t.Context(), e.ws.ID, domain.WorkspaceEnvironment{Variables: map[string]string{"OPENAI_API_KEY": "future"}}); err != nil {
					t.Fatal(err)
				}
				if err = e.sched.WakeRun(t.Context(), run.ID, e.member.ID); err != nil || e.rt.byName(string(run.ID)) != c {
					t.Fatalf("future environment change blocked waking the same container: %v", err)
				}
			}
		})
	}
}

func TestNamedCodexInterruptedDevice(t *testing.T) {
	e, _, _ := newCodexEnv(t, namedTestConfig(t))
	namedReady(t, e)
	ctx := t.Context()
	id, err := e.sched.BeginLoginSignIn(ctx, e.member.ID, "codex", "work", false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.SignInCodexKey(ctx, e.member.ID, "another", "", rand.Text()); err == nil || !strings.Contains(err.Error(), "cloudfield agent login codex --attach "+string(id)) {
		t.Fatalf("device sign-in busy: %v", err)
	}
	if err := e.sched.CancelLoginSignIn(ctx, e.member.ID, "codex", id); err != nil {
		t.Fatal(err)
	}
	const retry = "cloudfield agent login codex --as work"
	if _, err := e.sched.LoginSignInResult(ctx, e.member.ID, "codex", id); err == nil || !strings.Contains(err.Error(), "cancelled") || !strings.HasSuffix(err.Error(), retry) {
		t.Fatalf("cancelled device sign-in: %v", err)
	}
	if _, err := namedDevice(t, e, "work", "", ""); err == nil || !strings.Contains(err.Error(), "auth.json") || !strings.HasSuffix(err.Error(), retry) {
		t.Fatalf("missing device sign-in file: %v", err)
	}
}

func TestNamedCodexRefreshAndReplace(t *testing.T) {
	e, _, _ := newCodexEnv(t, namedTestConfig(t))
	namedReady(t, e)
	login, err := namedDevice(t, e, "work", fakeCodexAuth(t, "work"), "")
	if err != nil {
		t.Fatal(err)
	}
	base, _ := e.cfg.Logins.Path(e.member.ID, "codex", login.ID)
	dir := filepath.Join(base, ".codex")
	ctx := t.Context()
	active := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, AccountMemberID: e.member.ID, AccountLogin: login.ID, Harness: "codex", Task: "fake refresh", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err = e.db.CreateRun(ctx, active); err != nil {
		t.Fatal(err)
	}
	next := fakeCodexAuth(t, "work")
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, launchErr := e.sched.LaunchWithOptions(r.Context(), e.ws.ID, e.member.ID, e.member.ID, "contender", "codex", domain.LaunchTUI, domain.LaunchOptions{AccountLogin: login.ID}); launchErr == nil || !strings.Contains(launchErr.Error(), "refresh") {
			t.Error("a second session could redeem during refresh")
		}
		if _, childErr := e.sched.ChildLogin(r.Context(), e.ws.ID, e.member.ID, e.member.ID, login.ID, "codex", domain.LaunchHeadless, domain.PermissionDefault); childErr == nil {
			t.Error("a child could redeem during refresh")
		}
		_, _ = io.WriteString(w, next)
	}))
	defer issuer.Close()
	client := issuer.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.Timeout = 5 * time.Second
	res, err := client.Get(issuer.URL)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFile(t, dir, "new", string(data))
	if err = os.Rename(filepath.Join(dir, "new"), filepath.Join(dir, "auth.json")); err != nil {
		t.Fatal(err)
	}
	if _, err = e.db.UpdateRunStatus(ctx, active.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = namedDevice(t, e, "", fakeCodexAuth(t, "other"), login.ID); err == nil {
		t.Fatal("different account accepted")
	}
	if _, err = namedDevice(t, e, "", "", login.ID); err == nil || !strings.Contains(err.Error(), "cloudfield agent login codex --as work --replace") {
		t.Fatalf("interrupted replacement: %v", err)
	}
	if stored, listErr := e.cfg.Logins.List(e.member.ID); listErr != nil || len(stored) != 1 || stored[0].ID != login.ID {
		t.Fatal("interrupted sign-in left a directory")
	}
	if got, readErr := e.cfg.Logins.ReadCredential(e.member.ID, "codex", login.ID, 4096); readErr != nil || string(got) != next {
		t.Fatal("failed replacement changed the login")
	}
	replaced, err := namedDevice(t, e, "", fakeCodexAuth(t, "work"), login.ID)
	if err != nil || replaced.ID != login.ID {
		t.Fatalf("replace: %v", err)
	}
}

func newNamedKeyEnv(t *testing.T) (*testEnv, *codexLoginRuntime) {
	t.Helper()
	rt := &codexLoginRuntime{input: make(chan string, 3)}
	setup := namedTestConfig(t)
	e := newTestEnv(t, func(c *Config) {
		rt.githubOAuthTestRuntime = &githubOAuthTestRuntime{fakeRuntime: c.Runtime.(*fakeRuntime), started: make(chan *githubOAuthTestExec, 3)}
		c.Runtime = rt
		setup(c)
		c.ServerBinary = fakeServerBinary(t, "fake devexec helper")
	})
	namedReady(t, e)
	return e, rt
}

func TestNamedCodexKeyNameTakenDuringSignIn(t *testing.T) {
	e, rt := newNamedKeyEnv(t)
	e.sched.UseCoordination(nil, t.TempDir(), false)
	ctx := t.Context()
	rt.createHook = func() {
		if _, err := e.db.AddAgentLogin(ctx, domain.AgentLogin{MemberID: e.member.ID, Agent: "codex", Name: "work", ID: "lgn-work000000", CreatedAt: time.Now()}, ""); err != nil {
			t.Fatal(err)
		}
	}
	_, err := e.sched.SignInCodexKey(ctx, e.member.ID, "work", "", rand.Text())
	if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "another name") || strings.Contains(err.Error(), "constraint") {
		t.Fatal("late collision did not return a safe conflict")
	}
	if dirs, listErr := e.cfg.Logins.List(e.member.ID); listErr != nil || len(dirs) != 0 {
		t.Fatal("late collision left staged files")
	}
}

func TestNamedCodexKey(t *testing.T) {
	e, rt := newNamedKeyEnv(t)
	ctx := t.Context()
	if _, err := e.sched.SignInCodexKey(ctx, e.member.ID, "work", "", rand.Text()); err == nil || !strings.Contains(err.Error(), "sign-in helper") {
		t.Fatalf("missing helper: %v", err)
	}
	e.sched.UseCoordination(nil, t.TempDir(), false)
	pending := &loginSignIn{member: e.member.ID, agent: "codex", name: "another", apiKey: true}
	if _, err := e.sched.beginLoginSignIn(pending); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.BeginLoginSignIn(ctx, e.member.ID, "codex", "work", false, false, nil); err == nil || !strings.Contains(err.Error(), "cloudfield agent logins codex") || strings.Contains(err.Error(), "--attach") {
		t.Fatalf("key sign-in busy: %v", err)
	}
	e.sched.endLoginSignIn(pending, domain.AgentLogin{}, context.Canceled)
	login, err := e.sched.SignInCodexKey(ctx, e.member.ID, "work", "", rand.Text())
	if err != nil || login.Shared || login.Automatic || !login.ID.Added() {
		t.Fatalf("private key login: %v", err)
	}
	if e.cfg.Runtime.(*namedTestRuntime).staged.Load() != 1 {
		t.Error("key sign-in needs a staging mount")
	}
	_, err = e.sched.SignInCodexKey(ctx, e.member.ID, "work", "", rand.Text())
	if len(rt.started) != 1 || len(rt.input) != 1 {
		t.Error("duplicate key sign-in started an extra command")
	}
	if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "another name") || !strings.Contains(err.Error(), "--replace") || strings.Contains(err.Error(), "constraint") {
		t.Fatal("missing duplicate key login guidance")
	}
	if _, err = e.sched.BeginLoginSignIn(ctx, e.member.ID, "codex", "work", false, false, nil); !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "--replace") {
		t.Fatal("missing duplicate device login guidance")
	}
	key := rand.Text()
	next, err := e.sched.SignInCodexKey(ctx, e.member.ID, "", login.ID, key)
	if err != nil || next.ID != login.ID {
		t.Fatalf("replace: %v", err)
	}
	data, err := e.cfg.Logins.ReadCredential(e.member.ID, "codex", login.ID, 4096)
	if err != nil || verifyCodexKey(data, key) != nil {
		t.Fatal("key was not replaced")
	}
	for range 2 {
		cmd := <-rt.started
		if !slices.Equal(cmd.spec.Argv, []string{"codex", "login", "--with-api-key"}) || len(cmd.spec.Env) != 0 {
			t.Fatal("expected pipe input only")
		}
	}
	id, err := e.sched.ChildLogin(ctx, e.ws.ID, e.member.ID, e.member.ID, login.ID, "codex", domain.LaunchHeadless, domain.PermissionDefault)
	if err != nil || id != login.ID {
		t.Fatalf("child did not inherit key login: %v", err)
	}
	if _, err = e.sched.ChildLogin(ctx, e.ws.ID, "other", e.member.ID, login.ID, "codex", domain.LaunchHeadless, domain.PermissionDefault); err == nil {
		t.Fatal("foreign child inherited login")
	}
	if _, err = e.sched.BeginLoginReplace(ctx, e.member.ID, "codex", login.ID, false, nil); err == nil {
		t.Fatal("changed billing method")
	}
	dir, _ := e.cfg.Logins.Path(e.member.ID, "codex", login.ID)
	writeHomeFile(t, dir, ".codex/auth.json", `{"OPENAI_API_KEY":"changed"}`)
	if _, err := e.sched.ChildLogin(ctx, e.ws.ID, e.member.ID, e.member.ID, login.ID, "codex", domain.LaunchHeadless, domain.PermissionRoot); err == nil {
		t.Fatal("changed key accepted")
	}
}

type namedVM struct{ *namedTestRuntime }

func (*namedVM) SessionVMs() {}

func TestNamedCodexUnsupportedRuntime(t *testing.T) {
	e, _, _ := newCodexEnv(t, namedTestConfig(t), func(c *Config) {
		c.Runtime = &namedVM{c.Runtime.(*namedTestRuntime)}
	})
	if err := e.sched.codexLoginRuntime(t.Context()); err == nil {
		t.Fatal("VM accepted")
	}
}

func TestNamedCodexDenied(t *testing.T) {
	e, _, _ := newCodexEnv(t, namedTestConfig(t))
	namedReady(t, e)
	login, err := namedDevice(t, e, "work", fakeCodexAuth(t, "work"), "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	run := &domain.Run{ID: "run-test", Harness: "codex", MemberID: e.member.ID, AccountMemberID: e.member.ID, AccountLogin: login.ID, Permission: domain.PermissionDefault}
	p, _ := harness.Lookup("codex")
	check := func(reason string) {
		t.Helper()
		if _, err := e.sched.BuildEnvironmentPlan(ctx, run, e.ws, e.member, p, EnvironmentPurposeRun); err == nil {
			t.Fatalf("accepted %s", reason)
		}
	}
	run.Permission = domain.PermissionIsolated
	check("isolated")
	run.Permission = domain.PermissionRoot
	run.AccountMemberID = "other"
	check("another member")
	run.AccountMemberID = e.member.ID
	for _, key := range []string{"CODEX_HOME", "CODEX_API_KEY", "OPENAI_API_KEY", "OPENAI_BASE_URL", "CODEX_SQLITE_HOME"} {
		e.ws.Environment.Variables[key] = "conflict"
		check(key)
		delete(e.ws.Environment.Variables, key)
	}
	dir, _ := e.cfg.Logins.Path(e.member.ID, "codex", login.ID)
	for _, setting := range []string{"cli_auth_credentials_store = 'keyring'", "openai_base_url = 'http://127.0.0.1'", "model_provider = 'another'", "["} {
		writeHomeFile(t, dir, ".codex/config.toml", setting)
		check(setting)
	}
	writeHomeFile(t, dir, ".codex/config.toml", "")
	writeHomeFile(t, dir, ".codex/auth.json", fakeCodexAuth(t, "wrong"))
	check("different identity")
	if err := os.Remove(filepath.Join(dir, ".codex/auth.json")); err != nil {
		t.Fatal(err)
	}
	check("missing login")
	if _, err := e.sched.ChildLogin(ctx, e.ws.ID, e.member.ID, e.member.ID, login.ID, "codex", domain.LaunchHeadless, domain.PermissionDefault); err == nil {
		t.Fatal("missing child login fell back")
	}
}
