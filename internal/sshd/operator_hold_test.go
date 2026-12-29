package sshd

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// fakeHolds holds one session for a detector.
type fakeHolds struct {
	mu         sync.Mutex
	hold       store.RunHold
	held       bool
	releaseErr error
	released   []scheduler.HoldActor
	frozen     int
}

func (f *fakeHolds) OperatorHold(domain.RunID) (store.RunHold, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hold, f.held
}

func (f *fakeHolds) ReleaseOperatorHold(_ context.Context, _ domain.RunID, admin scheduler.HoldActor, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.releaseErr != nil {
		return f.releaseErr
	}
	f.held = false
	f.released = append(f.released, admin)
	return nil
}

func (f *fakeHolds) FreezeHeld(context.Context, domain.RunID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.frozen++
	return nil
}

func (f *fakeHolds) state() (held bool, frozen, released int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.held, f.frozen, len(f.released)
}

func TestAnAdminsFailedResumeOfAHeldSessionFreezesItAgain(t *testing.T) {
	holds := &fakeHolds{held: true, hold: store.RunHold{Source: store.HoldDetector, Reason: "review 1"}}
	e := newTestEnv(t, func(cfg *Config) { cfg.Holds = holds })
	_, admin := addMember(t, e, "Ada", domain.RoleAdmin, false)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunNeedsAttention}
	if err := e.store.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	resume := func() *protocol.Error {
		t.Helper()
		_, perr := callJSON(t, e, admin.ID, protocol.MethodRunResume, protocol.RunIDParams{RunID: string(run.ID)})
		return perr
	}

	e.runs.setErr(errors.New("the sandbox did not answer"))
	if perr := resume(); perr == nil {
		t.Fatal("a resume the scheduler refused was answered as done")
	}
	if held, frozen, released := holds.state(); !held || frozen != 1 || released != 0 {
		t.Fatalf("after a resume that failed: held %v, frozen again %d times, %d releases", held, frozen, released)
	}

	e.runs.setErr(nil)
	holds.mu.Lock()
	holds.releaseErr = errors.New("the store is closed")
	holds.mu.Unlock()
	if perr := resume(); perr == nil {
		t.Fatal("a resume whose hold could not be ended was answered as done")
	}
	if held, frozen, released := holds.state(); !held || frozen != 2 || released != 0 {
		t.Fatalf("after a release that failed: held %v, frozen again %d times, %d releases", held, frozen, released)
	}

	holds.mu.Lock()
	holds.releaseErr = nil
	holds.mu.Unlock()
	if perr := resume(); perr != nil {
		t.Fatalf("an admin's resume: %+v", perr)
	}
	if held, frozen, released := holds.state(); held || frozen != 2 || released != 1 || holds.released[0].Member != admin.ID {
		t.Fatalf("after the resume: held %v, frozen again %d times, releases %+v", held, frozen, holds.released)
	}
}
