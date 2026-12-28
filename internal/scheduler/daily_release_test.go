package scheduler

import (
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestDailyReleaseCannotFreeAReplacementSandbox: a release that names the
// sandbox its card showed frees nothing once the session has another
// sandbox, or when it names none, and frees the one it names.
func TestDailyReleaseCannotFreeAReplacementSandbox(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, func(cfg *Config) { cfg.RunReleaseAfter = time.Hour })
	run := e.idleSession(t)
	shown := e.sched.Sandbox(run.ID).Instance
	if shown == "" || len(shown) != 32 {
		t.Fatalf("sandbox instance = %q, want 32 hex digits", shown)
	}
	for _, named := range []string{"", "0123456789abcdef0123456789abcdef"} {
		if err := e.sched.ReleaseSandbox(t.Context(), run.ID, e.member.ID, named); !errors.Is(err, ErrSandboxChanged) {
			t.Fatalf("release naming sandbox %q = %v, want ErrSandboxChanged", named, err)
		}
		if state := e.sched.Sandbox(run.ID); state.State != protocol.SandboxAwake || state.Instance != shown {
			t.Fatalf("sandbox after a refused release = %+v, want it awake and unchanged", state)
		}
	}
	if err := e.sched.Release(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.waitReleased(t, run.ID)
	if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	waitAwake(t, e.sched, run.ID)
	replacement := e.sched.Sandbox(run.ID).Instance
	if replacement == "" || replacement == shown {
		t.Fatalf("instance of the new sandbox = %q, want one other than %q", replacement, shown)
	}
	if err := e.sched.ReleaseSandbox(t.Context(), run.ID, e.member.ID, shown); !errors.Is(err, ErrSandboxChanged) {
		t.Fatalf("release naming the sandbox before = %v, want ErrSandboxChanged", err)
	}
	if state := e.sched.Sandbox(run.ID); state.State != protocol.SandboxAwake {
		t.Fatalf("new sandbox after a release naming the old one = %+v, want it awake", state)
	}
	if err := e.sched.ReleaseSandbox(t.Context(), run.ID, e.member.ID, replacement); err != nil {
		t.Fatalf("release naming the sandbox it frees = %v", err)
	}
	e.waitReleased(t, run.ID)
}
