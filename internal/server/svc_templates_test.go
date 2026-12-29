package server

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/ctxlock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// lockedRuns records whether the launch mutex was held each time a
// template's login was chosen, when its launch began, and once its run was
// admitted.
type lockedRuns struct {
	sshd.RunController
	mu                      *ctxlock.Mutex
	starts                  []bool
	atLaunch, afterAdmitted bool
	duringCheck             func() error
	prompts                 domain.PermissionPrompts
}

func held(mu *ctxlock.Mutex) bool {
	if mu.TryLock() {
		mu.Unlock()
		return false
	}
	return true
}

func (r *lockedRuns) StartLogin(context.Context, domain.WorkspaceID, domain.MemberID, domain.MemberID, string, domain.LaunchMode, domain.Permission) (domain.LoginID, error) {
	r.starts = append(r.starts, held(r.mu))
	return "lgn-work000000", nil
}

func (r *lockedRuns) LoginUsageUnknown(context.Context, domain.MemberID, domain.Account, string) (bool, error) {
	return false, nil
}

func (r *lockedRuns) LoginPayer(context.Context, domain.WorkspaceID, domain.MemberID, string, domain.LaunchMode) (string, error) {
	return "", r.duringCheck()
}

func (r *lockedRuns) LaunchWithOptions(_ context.Context, ws domain.WorkspaceID, member, account domain.MemberID, task, harness string, mode domain.LaunchMode, opts domain.LaunchOptions) (*domain.Run, error) {
	r.atLaunch = held(r.mu)
	r.prompts = opts.PermissionPrompts
	if opts.Admitted != nil {
		opts.Admitted()
	}
	r.afterAdmitted = held(r.mu)
	return &domain.Run{ID: "run-template", WorkspaceID: ws, MemberID: member, AccountMemberID: account, AccountLogin: opts.AccountLogin, Task: task, Harness: harness, Mode: mode}, nil
}

type templatePromptStore struct {
	store.Store
	mu     *ctxlock.Mutex
	atRead bool
}

func (s *templatePromptStore) LaunchPrompts(ctx context.Context, member domain.MemberID) (domain.PermissionPrompts, error) {
	s.atRead = held(s.mu)
	return s.Store.LaunchPrompts(ctx, member)
}

func TestATemplateLaunchHoldsTheLaunchMutexUntilItsRunIsStored(t *testing.T) {
	db, err := storetest.Open(filepath.Join(t.TempDir(), "templates.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.com", Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := db.CreateMember(t.Context(), ada); err != nil {
		t.Fatal(err)
	}
	mu := &ctxlock.Mutex{}
	st := &templatePromptStore{Store: db, mu: mu}
	// A new Ask arrives while the login's model usage is being checked.
	runs := &lockedRuns{mu: mu, duringCheck: func() error {
		if !mu.TryLock() {
			return errors.New("model check held the admission lock")
		}
		defer mu.Unlock()
		return db.SetLaunchPrompts(t.Context(), ada.ID, domain.PermissionPromptsAsk, time.Now())
	}}
	guard := guardedRuns{ssh: &sshd.Config{Runs: runs, Store: st, AuthorizationMu: mu}}
	launch := func() *domain.Run {
		t.Helper()
		if err := db.SetLaunchPrompts(t.Context(), ada.ID, domain.PermissionPromptsAllow, time.Now()); err != nil {
			t.Fatal(err)
		}
		st.atRead = false
		admitted := false
		opts := domain.LaunchOptions{Model: "sonnet", Admitted: func() { admitted = !held(mu) }}
		run, err := guard.LaunchWithOptions(t.Context(), "ws-1", ada.ID, ada.ID, "t", "claude", domain.LaunchTUI, opts)
		if err != nil {
			t.Fatal(err)
		}
		if runs.prompts != domain.PermissionPromptsAsk || !st.atRead || !runs.atLaunch || !admitted || runs.afterAdmitted || held(mu) {
			t.Errorf("login %q: prompts %q, lock at read %t, at launch %t, released for callback %t, held after admission %t",
				run.AccountLogin, runs.prompts, st.atRead, runs.atLaunch, admitted, runs.afterAdmitted)
		}
		return run
	}
	if run := launch(); run.AccountLogin != "" || len(runs.starts) != 0 {
		t.Fatalf("login %q, choices %v; want the default login, no choice", run.AccountLogin, runs.starts)
	}
	if _, err := db.AddAgentLogin(t.Context(), domain.AgentLogin{MemberID: ada.ID, Agent: "claude", ID: "lgn-work000000", Name: "work", CreatedAt: time.Now()}, ""); err != nil {
		t.Fatal(err)
	}
	run := launch()
	if run.AccountLogin != "lgn-work000000" || !slices.Equal(runs.starts, []bool{false, true}) {
		t.Fatalf("login %q; mutex held at the choices %v; want work, chosen outside then under it", run.AccountLogin, runs.starts)
	}
	st.atRead, runs.atLaunch = false, false
	if _, launchErr := guard.LaunchWithOptions(t.Context(), "ws-1", "missing", "missing", "t", "claude", domain.LaunchTUI, domain.LaunchOptions{}); launchErr == nil || !st.atRead || runs.atLaunch || held(mu) {
		t.Fatalf("failed prompt read: error %v, lock at read %t, at launch %t, after return %t", launchErr, st.atRead, runs.atLaunch, held(mu))
	}
}
