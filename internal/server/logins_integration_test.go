//go:build integration

package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/quota"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// stubLoginUsage reports each login's used share of its Claude five-hour
// window; a login it has no figure for reads 0%.
type stubLoginUsage struct {
	mu   sync.Mutex
	used map[domain.Account]float64
}

func (u *stubLoginUsage) set(account domain.Account, used float64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.used[account] = used
}

func (u *stubLoginUsage) Read(ctx context.Context, account domain.MemberID, refresh bool) ([]quota.Provider, error) {
	return u.ReadLogin(ctx, domain.AccountOf(account), refresh)
}

func (u *stubLoginUsage) ReadLogin(_ context.Context, account domain.Account, _ bool) ([]quota.Provider, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	resets := time.Now().Add(time.Hour)
	return []quota.Provider{{Provider: "claude", Status: "ok", Windows: []quota.Window{
		{ID: "five_hour", UsedPercent: u.used[account], ResetsAt: &resets},
	}}}, nil
}

// addLogin settles an added login for member as a finished sign-in would,
// with made-up values.
func addLogin(ctx context.Context, t *testing.T, srv *coordServer, dataDir string, member domain.MemberID, id domain.LoginID, name string) {
	t.Helper()
	logins, err := memberhome.NewLogins(filepath.Join(dataDir, "logins"))
	if err != nil {
		t.Fatal(err)
	}
	dir, err := logins.Add(member, "claude", id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, memberhome.LoginCredentials), []byte(`{"claudeAiOauth":{"accessToken":"test-access-`+name+`","refreshToken":"test-refresh-`+name+`","expiresAt":4102444800000}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := logins.Settle(member, "claude", id, memberhome.LoginIdentity{Kind: memberhome.LoginSubscription, Plan: "max"}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.srv.Store().AddAgentLogin(ctx, domain.AgentLogin{MemberID: member, Agent: "claude", ID: id, Name: name, CreatedAt: time.Now()}, ""); err != nil {
		t.Fatal(err)
	}
}

// signInDefault signs member's default login in with made-up values, so
// only its usage can pass it over.
func signInDefault(t *testing.T, dataDir string, member domain.MemberID) {
	t.Helper()
	dir := filepath.Join(dataDir, "homes", string(member), ".claude")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"test-access-default","refreshToken":"test-refresh-default","expiresAt":4102444800000}}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationExplicitLoginIgnoresOtherQuota(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	usage := &stubLoginUsage{used: map[domain.Account]float64{}}
	rt := newE2ERuntime()
	e := &coordEnv{rt: rt, image: "e2e/fake", usage: usage}
	srv := e.seed(ctx, t, false)
	second := domain.LoginID("lgn-second0000")
	addLogin(ctx, t, srv, e.dataDir, e.ada.id, second, "second")
	signInDefault(t, e.dataDir, e.ada.id)
	usage.set(domain.AccountOf(e.ada.id), 100)
	usage.set(domain.Account{Member: e.ada.id, Login: second}, 10)

	ctrl, client := srv.control(t, e.ada.key)
	defer client.Close()
	var launched protocol.RunResult
	if err := ctrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: string(e.ws.ID), Task: "second login launch", Harness: "claude", Mode: string(domain.LaunchHeadless), Login: string(second),
	}, &launched); err != nil {
		t.Fatalf("run.launch: %v", err)
	}
	if launched.Run.AccountMemberID != string(e.ada.id) || launched.Run.AccountLogin != string(second) || launched.Run.AccountLoginName != "second" || launched.Run.AccountLoginPerUse {
		t.Fatalf("run account %s login %q (%q); want Ada's login second", launched.Run.AccountMemberID, launched.Run.AccountLogin, launched.Run.AccountLoginName)
	}
	var c *e2eContainer
	deadline := time.Now().Add(time.Minute)
	for c == nil && time.Now().Before(deadline) {
		c = rt.container(launched.Run.ID)
		time.Sleep(50 * time.Millisecond)
	}
	if c == nil {
		t.Fatal("no container for the run")
	}
	dir := filepath.Join(e.dataDir, "logins", string(e.ada.id), "claude", string(second))
	found := false
	for _, m := range c.spec.Mounts {
		if m.HostPath == dir && m.Subpath == memberhome.LoginCredentials {
			found = true
		}
	}
	if !found {
		t.Fatalf("the container does not mount login second's credentials as a subpath; mounts %+v", c.spec.Mounts)
	}
	boCtrl, boClient := srv.control(t, e.bo.key)
	defer boClient.Close()
	for _, login := range []string{"", string(second)} {
		if err := boCtrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
			WorkspaceID: string(e.ws.ID), Task: "foreign account", Harness: "claude", Mode: string(domain.LaunchHeadless),
			AccountMemberID: string(e.ada.id), Login: login,
		}, &launched); err == nil || !strings.Contains(err.Error(), "use your own agent login") {
			t.Fatalf("Bo's launch on Ada's login %q: %v; want a refusal", login, err)
		}
	}
}

func headlessLimit(t *testing.T, rt *e2eRuntime, task, text string) {
	t.Helper()
	limit, err := os.ReadFile(filepath.Join("..", "adapter", "testdata", "claude_usage_limit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	fixture := string(limit)
	if text != "" {
		fixture = strings.ReplaceAll(fixture, "You've hit your", text)
	}
	rt.script(task, func(c *e2eContainer) {
		c.output(strings.ReplaceAll(fixture, "\n", "\r\n"))
		time.Sleep(500 * time.Millisecond)
		c.exitNow(1)
	})
}

func waitLoginRun(t *testing.T, ctrl interface {
	Call(string, any, any) error
}, id string, done func(protocol.Run) bool) protocol.Run {
	t.Helper()
	var run protocol.RunResult
	deadline := time.Now().Add(time.Minute)
	for {
		if err := ctrl.Call(protocol.MethodRunGet, protocol.RunIDParams{RunID: id}, &run); err != nil {
			t.Fatalf("run.get: %v", err)
		}
		if done(run.Run) {
			return run.Run
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %s on %s login %q (%s)", run.Run.Status, run.Run.AccountMemberID, run.Run.AccountLogin, run.Run.Reason)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestIntegrationHeadlessLimitKeepsLogin(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	usage := &stubLoginUsage{used: map[domain.Account]float64{}}
	rt := newE2ERuntime()
	e := &coordEnv{rt: rt, image: "e2e/fake", usage: usage}
	srv := e.seed(ctx, t, false)
	second := domain.LoginID("lgn-second0000")
	addLogin(ctx, t, srv, e.dataDir, e.ada.id, second, "second")
	usage.set(domain.AccountOf(e.ada.id), 50)
	usage.set(domain.Account{Member: e.ada.id, Login: second}, 10)
	const task = "run until the first login runs out"
	headlessLimit(t, rt, task, "")

	ctrl, client := srv.control(t, e.ada.key)
	defer client.Close()
	var launched protocol.RunResult
	if err := ctrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: string(e.ws.ID), Task: task, Harness: "claude", Mode: string(domain.LaunchHeadless), Login: "default",
	}, &launched); err != nil {
		t.Fatalf("run.launch: %v", err)
	}
	ended := waitLoginRun(t, ctrl, launched.Run.ID, func(r protocol.Run) bool { return r.Status == string(domain.RunFailed) })
	if ended.AccountMemberID != string(e.ada.id) || ended.AccountLogin != "" || ended.Reason != "Usage limit reached on Ada's account" {
		t.Fatalf("session ended on member %q login %q: %s", ended.AccountMemberID, ended.AccountLogin, ended.Reason)
	}
	segments, err := srv.srv.Store().ListRunAccountSegments(ctx, domain.RunID(launched.Run.ID))
	if err != nil || len(segments) != 0 {
		t.Fatalf("segments = %+v, %v; a session that never switched logins has no segments", segments, err)
	}
}

// TestIntegrationSeatLimitStays: a seat message is a
// restriction on the account, not a spent balance, so Ada's session does not
// move to her second login; with no other account it stops with the reason.
func TestIntegrationSeatLimitStays(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	usage := &stubLoginUsage{used: map[domain.Account]float64{}}
	rt := newE2ERuntime()
	e := &coordEnv{rt: rt, image: "e2e/fake", usage: usage}
	srv := e.seed(ctx, t, false)
	second := domain.LoginID("lgn-second0000")
	addLogin(ctx, t, srv, e.dataDir, e.ada.id, second, "second")
	const task = "run until a seat restriction"
	headlessLimit(t, rt, task, "Your seat type doesn't include usage")
	ctrl, client := srv.control(t, e.ada.key)
	defer client.Close()
	var launched protocol.RunResult
	if err := ctrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: string(e.ws.ID), Task: task, Harness: "claude", Mode: string(domain.LaunchHeadless), Login: "default",
	}, &launched); err != nil {
		t.Fatalf("run.launch: %v", err)
	}
	ended := waitLoginRun(t, ctrl, launched.Run.ID, func(r protocol.Run) bool { return r.Status == string(domain.RunFailed) })
	if ended.AccountLogin != "" || !strings.HasPrefix(ended.Reason, "Usage limit reached on Ada's account") {
		t.Fatalf("run failed on login %q with %q; want it stopped on the default login", ended.AccountLogin, ended.Reason)
	}
}

func TestIntegrationTemplateKeepsDefaultLoginAtLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	usage := &stubLoginUsage{used: map[domain.Account]float64{}}
	e := &coordEnv{rt: newE2ERuntime(), image: "e2e/fake", usage: usage}
	srv := e.seed(ctx, t, false)
	second := domain.LoginID("lgn-second0000")
	addLogin(ctx, t, srv, e.dataDir, e.ada.id, second, "second")
	signInDefault(t, e.dataDir, e.ada.id)
	usage.set(domain.AccountOf(e.ada.id), 100)
	usage.set(domain.Account{Member: e.ada.id, Login: second}, 10)
	if err := srv.srv.Store().SaveTemplate(ctx, &store.Template{WorkspaceID: e.ws.ID, Name: "nightly", Task: "nightly run", Harness: "claude", Mode: domain.LaunchHeadless}); err != nil {
		t.Fatal(err)
	}
	ctrl, client := srv.control(t, e.ada.key)
	defer client.Close()
	var launched protocol.TemplateLaunchResult
	if err := ctrl.Call(protocol.MethodTemplateLaunch, protocol.TemplateLaunchParams{WorkspaceID: string(e.ws.ID), Name: "nightly"}, &launched); err != nil {
		t.Fatalf("template.launch: %v", err)
	}
	if launched.Run.AccountMemberID != string(e.ada.id) || launched.Run.AccountLogin != "" {
		t.Fatalf("template run on %s login %q; want Ada's default login", launched.Run.AccountMemberID, launched.Run.AccountLogin)
	}
}
