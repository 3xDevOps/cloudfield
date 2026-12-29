package scheduler

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// teammate adds a second member with access to the env's workspace.
func (e *testEnv) teammate(t *testing.T) *domain.Member {
	t.Helper()
	m := &domain.Member{DisplayName: "Grace", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(t.Context(), m); err != nil {
		t.Fatalf("create the second member: %v", err)
	}
	if err := e.db.GrantWorkspace(t.Context(), e.ws.ID, m.ID, ""); err != nil {
		t.Fatalf("grant the second member the workspace: %v", err)
	}
	return m
}

// madeUpClaudeLogin is the content of the nth member's made-up Claude login
// file, which no provider accepts.
func madeUpClaudeLogin(n int) string {
	return fmt.Sprintf("made-up claude login of member %d\n", n)
}

// Two members of one workspace each launch a Claude session with scoped
// sessions on. Each session is its member's, on that member's account, with
// a home of its own, its member's login and a checkout of its own. One is
// stopped at its mark and started again from its disks while the other is
// in use: both then have the home, login and files they had.
func TestTwoMembersScopedSessionsRunOnTheirOwnHomesThroughAStop(t *testing.T) {
	t.Parallel()
	var hr *haltRuntime
	e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		hr = &haltRuntime{memoryRuntime: mr}
		return scopedVMs{hr}
	}, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter, cfg.ScopedSessions = time.Nanosecond, 200*time.Millisecond, true
	})
	type session struct {
		member      *domain.Member
		home, login string
		run         domain.RunID
		// files maps each file the session keeps to its content: one in
		// its home, one in its checkout.
		files map[string]string
	}
	var sessions []*session
	for i, m := range []*domain.Member{e.member, e.teammate(t)} {
		home, err := e.cfg.Homes.Path(m.ID)
		if err != nil {
			t.Fatal(err)
		}
		s := &session{member: m, home: home, login: madeUpClaudeLogin(i + 1)}
		writeHomeFile(t, home, ".claude/.credentials.json", s.login)
		run, err := e.sched.Launch(t.Context(), e.ws.ID, m.ID, m.ID, "say pong", "claude", domain.LaunchACP)
		if err != nil {
			t.Fatalf("member %d's launch: %v", i+1, err)
		}
		s.run = run.ID
		waitItems(t, e.sched, s.run, "the task's turn", turnEnded("end_turn", 1))
		note := fmt.Sprintf("kept by the session of member %d\n", i+1)
		s.files = map[string]string{
			filepath.Join(e.sched.scratchRoot(), string(s.run), "home", ".session-notes"): note,
			filepath.Join(e.git.checkoutPath(s.run), "session-notes"):                     note,
		}
		for name, content := range s.files {
			if err = os.WriteFile(name, []byte(content), 0o600); err != nil {
				t.Fatalf("a file of member %d's session: %v", i+1, err)
			}
		}
		sessions = append(sessions, s)
	}
	asItsMembers := func(s *session, when string) {
		t.Helper()
		row, err := e.db.GetRun(t.Context(), s.run)
		if err != nil {
			t.Fatal(err)
		}
		if row.MemberID != s.member.ID || row.AccountMemberID != s.member.ID || row.WorkspaceID != e.ws.ID {
			t.Errorf("%s the session of %s is of member %s on the account of %s in workspace %s", when, s.member.ID, row.MemberID, row.AccountMemberID, row.WorkspaceID)
		}
		spec := e.container(t, s.run).spec
		if checkout := e.git.checkoutPath(s.run); spec.WorktreeHostPath != checkout || spec.WorktreeMountPath != e.sched.cfg.WorktreeMount || row.Worktree != checkout {
			t.Errorf("%s the session of %s has the checkout %s at %s and its run records %s; want %s at %s", when, s.member.ID, spec.WorktreeHostPath, spec.WorktreeMountPath, row.Worktree, checkout, e.sched.cfg.WorktreeMount)
		}
		layer, login := false, false
		for _, m := range spec.Mounts {
			layer = layer || m.HostPath == filepath.Join(e.sched.scratchRoot(), string(s.run), "home")
			if !strings.HasPrefix(m.HostPath, e.cfg.Homes.Root()) {
				continue
			}
			if m.HostPath != s.home {
				t.Errorf("%s the session of %s mounts %s, want only its member's home %s", when, s.member.ID, m.HostPath, s.home)
			}
			login = login || m.Subpath == ".claude/.credentials.json" && !m.ReadOnly
		}
		if !layer || !login {
			t.Errorf("%s the session of %s has a home of its own %v and its member's login %v; want both", when, s.member.ID, layer, login)
		}
		if data, readErr := os.ReadFile(filepath.Join(s.home, ".claude/.credentials.json")); readErr != nil || string(data) != s.login {
			t.Errorf("%s the login of %s reads %q, %v", when, s.member.ID, data, readErr)
		}
		for name, content := range s.files {
			if data, readErr := os.ReadFile(name); readErr != nil || string(data) != content {
				t.Errorf("%s %s reads %q, %v; want %q", when, name, data, readErr, content)
			}
		}
	}
	stopped, used := sessions[0], sessions[1]
	if stopped.home == used.home || e.container(t, stopped.run).spec.WorktreeHostPath == e.container(t, used.run).spec.WorktreeHostPath {
		t.Fatal("the two sessions share a member home or a checkout")
	}
	for _, s := range sessions {
		asItsMembers(s, "after its launch")
	}

	// A member at work in the second session keeps it awake.
	release, err := e.sched.HoldRunAwake(t.Context(), used.run)
	if err != nil {
		t.Fatalf("hold the second session awake: %v", err)
	}
	defer release()
	agent := e.sched.acp.session(used.run)
	e.sleepRun(t, stopped.run)
	stopAtMark(t, e, e.sched, stopped.run)
	if hr.saveCount() != 0 {
		t.Fatalf("%d saves of memory, want none", hr.saveCount())
	}
	if state := e.sched.Sleep(used.run); state.AsleepSince != nil || containerState(e.container(t, used.run)) != "running" {
		t.Fatalf("beside the stopped session the one in use reads %+v in a %s VM; want it awake", state, containerState(e.container(t, used.run)))
	}
	if _, err = e.sched.Inject(t.Context(), stopped.run, stopped.member.ID, domain.AgentPrompt{Text: "after the stop"}, false, nil); err != nil {
		t.Fatalf("its member's prompt to the stopped session: %v", err)
	}
	waitItems(t, e.sched, stopped.run, "a turn after the stop", turnEnded("end_turn", 2))
	for _, s := range sessions {
		asItsMembers(s, "after the start from its disks")
	}
	if e.sched.acp.session(used.run) != agent {
		t.Fatal("the session in use lost its agent while the other was stopped and started")
	}
	if _, err = e.sched.Inject(t.Context(), used.run, used.member.ID, domain.AgentPrompt{Text: "beside the stop"}, false, nil); err != nil {
		t.Fatalf("its member's prompt to the session in use: %v", err)
	}
	waitItems(t, e.sched, used.run, "the next turn of the session in use", turnEnded("end_turn", 2))
}
