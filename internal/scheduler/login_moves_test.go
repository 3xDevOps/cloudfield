package scheduler

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/ctxlock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/quota"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// loginUsage reports each login's used share of its Claude five-hour window,
// which resets at resets, or at no time given for a login in noReset; a
// login it has no figure for reads 0%. It counts the fresh reads of each
// login.
type loginUsage struct {
	mu      sync.Mutex
	used    map[domain.Account]float64
	fresh   map[domain.Account]int
	resets  time.Time
	noReset map[domain.Account]bool
}

func newLoginUsage() *loginUsage {
	return &loginUsage{used: map[domain.Account]float64{}, fresh: map[domain.Account]int{}, resets: time.Now().Add(time.Hour).Truncate(time.Second)}
}

func (u *loginUsage) Read(ctx context.Context, member domain.MemberID, refresh bool) ([]quota.Provider, error) {
	return u.ReadLogin(ctx, domain.AccountOf(member), refresh)
}

func (u *loginUsage) ReadLogin(_ context.Context, account domain.Account, refresh bool) ([]quota.Provider, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if refresh {
		u.fresh[account]++
	}
	resets := &u.resets
	if u.noReset[account] {
		resets = nil
	}
	return []quota.Provider{{Provider: "claude", Status: "ok", Windows: []quota.Window{
		{ID: "five_hour", UsedPercent: u.used[account], ResetsAt: resets},
	}}}, nil
}

func (u *loginUsage) set(account domain.Account, used float64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.used[account] = used
}

// newLoginMoveEnv is newSubscriptionEnv on a server that keeps added logins,
// with Ada's second subscription login after her default one and usage
// read per login.
func newLoginMoveEnv(t *testing.T, mutate func(*Config)) (*personalLoginEnv, *acpRuntime, *roomNotes, *loginUsage, domain.Account) {
	t.Helper()
	logins, err := memberhome.NewLogins(filepath.Join(t.TempDir(), "logins"))
	if err != nil {
		t.Fatal(err)
	}
	e, rt, notes := newSubscriptionEnv(t, func(cfg *Config) {
		cfg.Logins = logins
		mutate(cfg)
	})
	le := &personalLoginEnv{accountEnv: e, logins: logins}
	second := le.addLogin(t, e.member.ID, "lgn-second0000", "second", workLogin)
	usage := newLoginUsage()
	e.sched.UseSubscriptionServices(SubscriptionServices{Usage: usage, AuthorizationMu: &ctxlock.Mutex{}, Note: notes.post})
	return le, rt, notes, usage, second
}

// mountsLogin reports whether spec mounts login's credentials over the
// container's Claude Code login file, from the login's own directory.
func (e *personalLoginEnv) mountsLogin(t *testing.T, spec runtime.Spec, login domain.Account) bool {
	t.Helper()
	dir, err := e.logins.Path(login.Member, "claude", login.Login)
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(spec.Mounts, func(m runtime.Mount) bool {
		return m.HostPath == dir && m.Subpath == memberhome.LoginCredentials && m.ContainerPath == path.Join(spec.Env["HOME"], ".claude/.credentials.json")
	})
}

func sentPrompts(t *testing.T, exec *acpExec) []string {
	t.Helper()
	var texts []string
	for _, p := range exec.wire.prompts(t) {
		if len(p) > 0 && p[0].Text != nil {
			texts = append(texts, p[0].Text.Text)
		}
	}
	return texts
}

// waitSpent waits for a session that moved to rest on a usage limit. The
// end of the turn that continued it on the new login rests it too, with
// another reason, and can arrive after the next prompt.
func (e *testEnv) waitSpent(t *testing.T, run domain.RunID) *domain.Run {
	t.Helper()
	deadline := time.Now().Add(waitTimeout)
	for {
		r, err := e.db.GetRun(t.Context(), run)
		if err != nil {
			t.Fatalf("GetRun: %v", err)
		}
		if r.Status == domain.RunNeedsAttention && strings.HasPrefix(r.Reason, "Usage limit reached") {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("session %s stuck at %s with %q, want it resting on a usage limit", run, r.Status, r.Reason)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestALoginBilledPerUseIsSaidSo(t *testing.T) {
	t.Parallel()
	const billed = "Ada (console)'s account is billed per use."
	for _, how := range []string{"enhanced", "standard"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			logins, err := memberhome.NewLogins(filepath.Join(t.TempDir(), "logins"))
			if err != nil {
				t.Fatal(err)
			}
			standard := how == "standard"
			fe, _, notes := newSubscriptionEnv(t, func(cfg *Config) {
				cfg.Logins = logins
				if standard {
					delete(cfg.Harnesses, "claude")
				} else {
					enhancedClaude(cfg)
				}
			})
			e := &personalLoginEnv{accountEnv: fe, logins: logins}
			console := e.addLogin(t, e.member.ID, "lgn-console000", "console", "")
			e.sched.UseSubscriptionServices(SubscriptionServices{Usage: newLoginUsage(), AuthorizationMu: &ctxlock.Mutex{}, Note: notes.post})
			opts, mode := domain.LaunchOptions{AccountLogin: console.Login}, domain.LaunchACP
			if standard {
				mode = domain.LaunchTUI
			}
			run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", mode, opts)
			if err != nil {
				t.Fatal(err)
			}
			note := billed
			waitFor(t, "the room note", func() bool { return slices.Equal(notes.all(), []string{note}) })
			waitFor(t, "the log line", func() bool {
				if standard {
					e.pty.mu.Lock()
					defer e.pty.mu.Unlock()
					return slices.ContainsFunc(e.pty.annotations, func(a fakeInject) bool { return a.run == run.ID && a.message == billed })
				}
				log, readErr := os.ReadFile(e.pty.ItemLogPath(run.ID))
				return readErr == nil && strings.Contains(string(log), billed)
			})
		})
	}
}

func (e *personalLoginEnv) switchLogin(t *testing.T, id domain.RunID, target domain.Account) {
	t.Helper()
	if err := e.sched.SwitchSubscription(t.Context(), id, e.member.ID, target, admitNow); err != nil {
		t.Fatal(err)
	}
}
