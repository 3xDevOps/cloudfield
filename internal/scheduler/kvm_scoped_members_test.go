//go:build kvm

package scheduler

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
)

// TestKVMTwoMembersScopedSessionsKeepTheirOwnHomesThroughAStop launches a
// scoped session of the mock agent for each of two members of one workspace,
// in real VMs, over member homes that each hold a made-up Claude login. In
// its guest each session runs as its own user, reads its member's login,
// and keeps a file in its home and one in its checkout. The first is then
// stopped at its mark with no memory saved while its member's teammate is
// at work in the second, and the first member's next prompt boots it from
// its disks: another boot of the guest, with its member's login and both
// files. The second is in the boot it was launched in throughout, with its
// own login, files and agent, and answers its member's next prompt.
func TestKVMTwoMembersScopedSessionsKeepTheirOwnHomesThroughAStop(t *testing.T) {
	e, vms := kvmEnhancedEnv(t, func(*vm.Config) {}, func(cfg *Config) {
		// The mock stands in for an agent that resumes its conversation.
		cfg.ScopedSessions, cfg.sleepAnyAgent = true, true
		cfg.VMSleepAfter, cfg.VMUnloadAfter = 2*time.Second, 5*time.Second
	})
	type session struct {
		member                    *domain.Member
		login, note               string
		run                       domain.RunID
		cid                       runtime.ID
		home, user, layer, booted string
	}
	firstHome, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := os.ReadFile(filepath.Join(firstHome, ".local/bin/acp-mock"))
	if err != nil {
		t.Fatal(err)
	}
	guest := func(s *session, script string) string {
		t.Helper()
		release, holdErr := e.sched.HoldRunAwake(t.Context(), s.run)
		if holdErr != nil {
			t.Fatalf("hold the session of %s awake: %v", s.member.ID, holdErr)
		}
		defer release()
		code, stdout, stderr, execErr := vms.Exec(t.Context(), s.cid, []string{"/bin/sh", "-c", "cd " + s.home + " && " + script}, "")
		if execErr != nil || code != 0 {
			t.Fatalf("%s in the guest of %s: exit %d, %v: %s", script, s.member.ID, code, execErr, stderr)
		}
		return stdout
	}
	notes := ".session-notes " + filepath.Join(e.cfg.WorktreeMount, "session-notes")
	// itsOwn checks, as the session's own user reads them, the member's
	// login and the two files the session keeps, and returns the guest's boot.
	itsOwn := func(s *session, when string) string {
		t.Helper()
		if got := strings.Join(strings.Fields(guest(s, "id -u; id -g")), ":"); got != s.user {
			t.Fatalf("%s commands in the guest of %s run as %s, want the session's user %s", when, s.member.ID, got, s.user)
		}
		if got := strings.TrimSpace(guest(s, "stat -c '%u:%g %a' .")); got != s.user+" 700" {
			t.Fatalf("%s the home of the session of %s is %q, want %s 700", when, s.member.ID, got, s.user)
		}
		if got := guest(s, "cat .claude/.credentials.json"); got != s.login {
			t.Fatalf("%s the session of %s reads the login %q, want its member's %q", when, s.member.ID, got, s.login)
		}
		if got := guest(s, "cat "+notes); got != s.note+s.note {
			t.Fatalf("%s the session of %s reads %q in its home and its checkout, want its own %q in each", when, s.member.ID, got, s.note)
		}
		if data, readErr := os.ReadFile(filepath.Join(s.layer, ".session-notes")); readErr != nil || string(data) != s.note {
			t.Fatalf("%s the home of the session of %s holds %q on the host, %v; want %q", when, s.member.ID, data, readErr, s.note)
		}
		return guest(s, "cat /proc/sys/kernel/random/boot_id")
	}
	var sessions []*session
	for i, m := range []*domain.Member{e.member, e.teammate(t)} {
		s := &session{member: m, login: madeUpClaudeLogin(i + 1), note: fmt.Sprintf("kept by the session of member %d\n", i+1)}
		homePath, pathErr := e.cfg.Homes.Path(m.ID)
		if pathErr != nil {
			t.Fatal(pathErr)
		}
		if err = os.MkdirAll(filepath.Join(homePath, ".local/bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(homePath, ".local/bin/acp-mock"), agent, 0o755); err != nil {
			t.Fatal(err)
		}
		writeHomeFile(t, homePath, ".claude/.credentials.json", s.login)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
		run, launchErr := e.sched.Launch(ctx, e.ws.ID, m.ID, m.ID, "say pong", "claude", domain.LaunchACP)
		cancel()
		if launchErr != nil {
			t.Fatalf("member %d's launch: %v", i+1, launchErr)
		}
		sc, sidecarErr := e.sched.readSidecar(run.ID)
		if sidecarErr != nil {
			t.Fatal(sidecarErr)
		}
		s.run, s.cid = run.ID, runtime.ID(sc.ContainerID)
		t.Cleanup(func() {
			cctx, ccancel := context.WithTimeout(context.Background(), time.Minute)
			defer ccancel()
			_ = vms.Destroy(cctx, s.cid)
		})
		waitItems(t, e.sched, s.run, "the task's turn", turnEnded("end_turn", 1))
		e.sched.mu.Lock()
		s.home, s.user = e.sched.runs[s.run].home, e.sched.runs[s.run].runUser
		e.sched.mu.Unlock()
		s.layer = filepath.Join(e.sched.scratchRoot(), string(s.run), "home")
		row, getErr := e.db.GetRun(t.Context(), s.run)
		if getErr != nil {
			t.Fatal(getErr)
		}
		if row.MemberID != m.ID || row.AccountMemberID != m.ID || row.WorkspaceID != e.ws.ID {
			t.Fatalf("the session of %s is of member %s on the account of %s in workspace %s", m.ID, row.MemberID, row.AccountMemberID, row.WorkspaceID)
		}
		guest(s, "for f in "+notes+`; do printf '%s' '`+s.note+`' > "$f" || exit 1; done`)
		sessions = append(sessions, s)
	}
	stopped, used := sessions[0], sessions[1]
	if stopped.layer == used.layer {
		t.Fatal("the two sessions share a home")
	}

	// A member at work in the second session keeps it awake.
	release, err := e.sched.HoldRunAwake(t.Context(), used.run)
	if err != nil {
		t.Fatalf("hold the second session awake: %v", err)
	}
	defer release()
	for _, s := range sessions {
		s.booted = itsOwn(s, "after its launch")
	}
	usedAgent := e.sched.acp.session(used.run)

	e.sleepRun(t, stopped.run)
	waitFor(t, "the idle VM stopped at its mark", func() bool {
		e.sched.sleepIdle(t.Context())
		state := e.sched.Sleep(stopped.run)
		info, inspectErr := vms.Inspect(t.Context(), stopped.cid)
		return state.AsleepSince != nil && !state.InMemory && inspectErr == nil && info.Exited
	})
	if saved, savedErr := vms.SavedMemory(t.Context(), stopped.cid); savedErr != nil || saved != 0 {
		t.Fatalf("the stopped VM has %d bytes of memory on disk, %v; want none", saved, savedErr)
	}
	if state := e.sched.Sleep(used.run); state.AsleepSince != nil {
		t.Fatalf("beside the stopped session the one in use reads %+v, want it awake", state)
	}
	if info, inspectErr := vms.Inspect(t.Context(), used.cid); inspectErr != nil || info.Exited {
		t.Fatalf("beside the stopped session the VM of the one in use exited %v, %v; want it running", info.Exited, inspectErr)
	}

	if _, err = e.sched.Inject(t.Context(), stopped.run, stopped.member.ID, domain.AgentPrompt{Text: "after the stop"}, false, nil); err != nil {
		t.Fatalf("its member's prompt to the stopped session: %v", err)
	}
	waitItems(t, e.sched, stopped.run, "a turn after the stop", turnEnded("end_turn", 2))
	if again := itsOwn(stopped, "after the start from its disks"); again == stopped.booted {
		t.Fatal("the session woke in the boot it was stopped in; want a start from its disks")
	}
	if again := itsOwn(used, "after the other's start from its disks"); again != used.booted {
		t.Fatal("the session in use is in another boot after the other was stopped and started")
	}
	if e.sched.acp.session(used.run) != usedAgent {
		t.Fatal("the session in use lost its agent while the other was stopped and started")
	}
	if _, err = e.sched.Inject(t.Context(), used.run, used.member.ID, domain.AgentPrompt{Text: "beside the stop"}, false, nil); err != nil {
		t.Fatalf("its member's prompt to the session in use: %v", err)
	}
	waitItems(t, e.sched, used.run, "the next turn of the session in use", turnEnded("end_turn", 2))
}
