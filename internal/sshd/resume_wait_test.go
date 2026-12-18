package sshd

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
)

// A Resume of a paused session that finds no awake session free waits: it
// takes its place at once, is tried again as the member who asked while
// room is still short, and resumes the session once there is room. The
// time it was first asked at stays.
func TestAResumeRefusedAnAwakeSessionWaitsAndIsTriedAgain(t *testing.T) {
	e := newTestEnv(t, nil)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: bob.ID, Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err := e.store.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	e.runs.setPaused(run.ID, true)
	refusal := &scheduler.AwakeRefusal{Awake: 2, Limit: 2}
	resume := "resume:" + string(run.ID) + ":" + string(bob.ID)
	resumes := func() (n int) {
		for _, call := range e.runs.Calls() {
			if call == resume {
				n++
			}
		}
		return n
	}
	asked := func() time.Time {
		e.srv.resumeMu.Lock()
		defer e.srv.resumeMu.Unlock()
		if w := e.srv.resumeWaits[run.ID]; w != nil && w.member == bob.ID {
			return w.askedAt
		}
		return time.Time{}
	}

	e.runs.setErr(refusal)
	_, perr := callJSON(t, e, bob.ID, protocol.MethodRunResume, protocol.RunIDParams{RunID: string(run.ID)})
	if want := "Waiting for a free session. 2 of 2 awake." + resumeWaitsNote; perr == nil || perr.Code != protocol.CodeUnavailable || !strings.HasSuffix(perr.Message, want) {
		t.Fatalf("resume at the limit = %+v; want a refusal that ends %q", perr, want)
	}
	first := asked()
	e.runs.mu.Lock()
	placed := slices.Clone(e.runs.startWaits)
	e.runs.mu.Unlock()
	if want := []string{"resumes " + string(run.ID)}; first.IsZero() || !slices.Equal(placed, want) {
		t.Fatalf("after the refusal: asked %s, places %v; want the resume kept and placed as %v", first, placed, want)
	}

	// Still no room: it is tried as Bob and waits on, from the same time.
	e.srv.resumeWaiting(t.Context(), time.Now())
	if got := asked(); resumes() != 2 || !got.Equal(first) {
		t.Fatalf("a try with no room: %d resumes, asked %s; want a second resume as Bob and the wait kept from %s", resumes(), got, first)
	}
	e.runs.setErr(nil)
	e.srv.resumeWaiting(t.Context(), time.Now())
	if resumes() != 3 || !asked().IsZero() {
		t.Fatalf("a try with room: %d resumes, still waiting %t; want the session resumed and the wait over", resumes(), !asked().IsZero())
	}
	e.srv.resumeWaiting(t.Context(), time.Now())
	if resumes() != 3 {
		t.Fatalf("%d resumes after the session resumed; want no more", resumes())
	}
}

// A resume that waits is not made once the member who asked may no longer
// steer the session, once the session was paused again, once it is paused
// no more, or once its wait is over.
func TestAResumeThatWaitsIsNotMadeOnAStaleAsk(t *testing.T) {
	for name, stale := range map[string]func(t *testing.T, e *testEnv, bob *domain.Member, run *domain.Run) time.Time{
		"the member lost the right": func(t *testing.T, e *testEnv, bob *domain.Member, _ *domain.Run) time.Time {
			if _, err := e.db.SetMemberRole(t.Context(), bob.ID, domain.RoleViewer, ""); err != nil {
				t.Fatal(err)
			}
			return time.Now()
		},
		"the session was paused again": func(t *testing.T, e *testEnv, bob *domain.Member, run *domain.Run) time.Time {
			e.runs.setErr(scheduler.ErrInvalidTransition)
			if _, perr := callJSON(t, e, bob.ID, protocol.MethodRunPause, protocol.RunIDParams{RunID: string(run.ID)}); perr != nil {
				t.Fatalf("pause of a paused session whose resume waits = %+v; want it to end the wait", perr)
			}
			return time.Now()
		},
		"the session is paused no more": func(_ *testing.T, e *testEnv, _ *domain.Member, run *domain.Run) time.Time {
			e.runs.setPaused(run.ID, false)
			return time.Now()
		},
		"its wait is over": func(*testing.T, *testEnv, *domain.Member, *domain.Run) time.Time {
			return time.Now().Add(domain.DefaultStartWait)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTestEnv(t, nil)
			_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
			run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: bob.ID, Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
			if err := e.store.CreateRun(t.Context(), run); err != nil {
				t.Fatal(err)
			}
			e.runs.setPaused(run.ID, true)
			e.runs.setErr(&scheduler.AwakeRefusal{Awake: 2, Limit: 2})
			if _, perr := callJSON(t, e, bob.ID, protocol.MethodRunResume, protocol.RunIDParams{RunID: string(run.ID)}); perr == nil {
				t.Fatal("resume at the limit = nil; want the refusal")
			}
			now := stale(t, e, bob, run)
			e.runs.setErr(nil)
			e.runs.mu.Lock()
			e.runs.calls = nil
			e.runs.mu.Unlock()
			e.srv.resumeWaiting(t.Context(), now)
			e.srv.resumeMu.Lock()
			waits := len(e.srv.resumeWaits)
			e.srv.resumeMu.Unlock()
			if calls := e.runs.Calls(); len(calls) != 0 || waits != 0 {
				t.Fatalf("the scheduler was called %v and %d resumes wait; want no resume made and none waiting", calls, waits)
			}
		})
	}
}
