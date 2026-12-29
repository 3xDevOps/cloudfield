package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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

// pausedForResume is a session of a new member Bob that is paused, or
// ended when ended is set, with no awake session free.
func pausedForResume(t *testing.T, ended bool) (*testEnv, *domain.Member, *domain.Run) {
	t.Helper()
	e := newTestEnv(t, nil)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: bob.ID, Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err := e.store.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if ended {
		endSession(t, e, run.ID)
	} else {
		e.runs.setPaused(run.ID, true)
	}
	e.runs.setErr(&scheduler.AwakeRefusal{Awake: 2, Limit: 2})
	return e, bob, run
}

func endSession(t *testing.T, e *testEnv, run domain.RunID) {
	t.Helper()
	at := time.Now().UTC()
	if _, err := e.store.UpdateRunStatus(t.Context(), run, domain.RunMerged, "closed", "", nil, &at); err != nil {
		t.Fatal(err)
	}
}

func resumesWaiting(e *testEnv) int {
	e.srv.resumeMu.Lock()
	defer e.srv.resumeMu.Unlock()
	return len(e.srv.resumeWaits)
}

// The Resume of an ended session that finds no awake session free waits
// too, and reopens the session with what it chose once there is room.
func TestAResumeOfAnEndedSessionRefusedAnAwakeSessionWaitsAndReopensIt(t *testing.T) {
	e, bob, run := pausedForResume(t, true)
	reopens := func() (n int) {
		for _, call := range e.runs.Calls() {
			if call == "relaunch:"+string(run.ID)+":"+string(bob.ID) {
				n++
			}
		}
		return n
	}
	_, perr := callJSON(t, e, bob.ID, protocol.MethodRunResume, protocol.RunResumeParams{RunID: string(run.ID), Detach: true})
	if want := "Waiting for a free session. 2 of 2 awake." + resumeWaitsNote; perr == nil || perr.Code != protocol.CodeUnavailable || !strings.HasSuffix(perr.Message, want) {
		t.Fatalf("resume of an ended session at the limit = %+v; want a refusal that ends %q", perr, want)
	}
	e.srv.resumeWaiting(t.Context(), time.Now())
	if reopens() != 2 || resumesWaiting(e) != 1 {
		t.Fatalf("a try with no room: %d reopenings, %d waiting; want a second try and the wait kept", reopens(), resumesWaiting(e))
	}
	e.runs.setErr(nil)
	e.srv.resumeWaiting(t.Context(), time.Now())
	e.runs.mu.Lock()
	detach := e.runs.resumed.Detach
	e.runs.mu.Unlock()
	if reopens() != 3 || resumesWaiting(e) != 0 || !detach {
		t.Fatalf("a try with room: %d reopenings, %d waiting, detach %t; want the session reopened detached and the wait over", reopens(), resumesWaiting(e), detach)
	}
}

// A resume that waits is not made on a session that is no longer as it
// was found, nor once the member who asked may no longer steer it: the
// resume of a paused session never reopens one that ended since, and the
// resume of an ended one never acts on a later ending or an open session.
func TestAResumeThatWaitsIsNotMadeOnAStaleAsk(t *testing.T) {
	demote := func(t *testing.T, e *testEnv, bob *domain.Member, _ *domain.Run) {
		if _, err := e.db.SetMemberRole(t.Context(), bob.ID, domain.RoleViewer, ""); err != nil {
			t.Fatal(err)
		}
	}
	open := func(t *testing.T, e *testEnv, _ *domain.Member, run *domain.Run) {
		if _, err := e.store.UpdateRunStatus(t.Context(), run.ID, domain.RunRunning, "", "", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		ended bool
		stale func(t *testing.T, e *testEnv, bob *domain.Member, run *domain.Run)
	}{
		"paused, the member lost the right": {false, demote},
		"ended, the member lost the right":  {true, demote},
		"the session was paused again": {false, func(t *testing.T, e *testEnv, bob *domain.Member, run *domain.Run) {
			e.runs.setErr(scheduler.ErrInvalidTransition)
			if _, perr := callJSON(t, e, bob.ID, protocol.MethodRunPause, protocol.RunIDParams{RunID: string(run.ID)}); perr != nil {
				t.Fatalf("pause of a paused session whose resume waits = %+v; want it to end the wait", perr)
			}
		}},
		"the session is paused no more": {false, func(_ *testing.T, e *testEnv, _ *domain.Member, run *domain.Run) {
			e.runs.setPaused(run.ID, false)
		}},
		"the paused session ended": {false, func(t *testing.T, e *testEnv, _ *domain.Member, run *domain.Run) {
			endSession(t, e, run.ID)
		}},
		"the ended session is open again": {true, open},
		"the ended session was reopened and ended again": {true, func(t *testing.T, e *testEnv, bob *domain.Member, run *domain.Run) {
			open(t, e, bob, run)
			time.Sleep(time.Millisecond)
			endSession(t, e, run.ID)
		}},
		"the wait of the ended session was stopped": {true, func(t *testing.T, e *testEnv, bob *domain.Member, run *domain.Run) {
			e.runs.setErr(scheduler.ErrInvalidTransition)
			if _, perr := callJSON(t, e, bob.ID, protocol.MethodRunPause, protocol.RunIDParams{RunID: string(run.ID)}); perr != nil {
				t.Fatalf("pause of an ended session whose resume waits = %+v; want it to end the wait", perr)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			e, bob, run := pausedForResume(t, c.ended)
			if _, perr := callJSON(t, e, bob.ID, protocol.MethodRunResume, protocol.RunIDParams{RunID: string(run.ID)}); perr == nil || resumesWaiting(e) != 1 {
				t.Fatalf("resume at the limit = %+v with %d waiting; want the refusal and the resume kept", perr, resumesWaiting(e))
			}
			c.stale(t, e, bob, run)
			e.runs.setErr(nil)
			e.runs.mu.Lock()
			e.runs.calls = nil
			e.runs.mu.Unlock()
			e.srv.resumeWaiting(t.Context(), time.Now())
			if calls := e.runs.Calls(); len(calls) != 0 || resumesWaiting(e) != 0 {
				t.Fatalf("the scheduler was called %v and %d resumes wait; want no resume made and none waiting", calls, resumesWaiting(e))
			}
		})
	}
}

type resumeNotices struct {
	PushService
	got chan string
}

func (n resumeNotices) Notify(_ context.Context, member domain.MemberID, title, body string, _ domain.RunID, _ bool, _ <-chan struct{}, _ func(context.Context) bool) error {
	n.got <- string(member) + ": " + title + ": " + body
	return nil
}

// A resume whose wait is over is not made, and the member who asked is
// told why and what to do, for a paused and for an ended session.
func TestAResumeWhoseWaitIsOverTellsItsMemberWhy(t *testing.T) {
	for name, ended := range map[string]bool{"paused": false, "ended": true} {
		t.Run(name, func(t *testing.T) {
			e, bob, run := pausedForResume(t, ended)
			notices := resumeNotices{got: make(chan string, 2)}
			e.srv.cfg.Services.Push = notices
			if _, perr := callJSON(t, e, bob.ID, protocol.MethodRunResume, protocol.RunIDParams{RunID: string(run.ID)}); perr == nil {
				t.Fatal("resume at the limit = nil; want the refusal")
			}
			e.runs.setErr(nil)
			e.runs.mu.Lock()
			e.runs.calls = nil
			e.runs.mu.Unlock()
			e.srv.resumeWaiting(t.Context(), time.Now().Add(domain.DefaultStartWait))
			want := string(bob.ID) + ": A waiting resume did not start: no awake session came free within " + domain.WaitText(domain.DefaultStartWait) +
				", so session " + string(run.ID) + " was not resumed; resume it again to wait again"
			select {
			case got := <-notices.got:
				if got != want {
					t.Fatalf("the notice = %q; want %q", got, want)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("no notice of the resume whose wait is over")
			}
			if calls := e.runs.Calls(); len(calls) != 0 || resumesWaiting(e) != 0 {
				t.Fatalf("the scheduler was called %v and %d resumes wait; want no resume made and none waiting", calls, resumesWaiting(e))
			}
		})
	}
}

// A pause sent while a resume that waited is being made waits for it, so
// the pause is the last word, and no lock of the waits is held meanwhile.
func TestAPauseDuringATryOfAResumeThatWaitsComesAfterIt(t *testing.T) {
	e, bob, run := pausedForResume(t, true)
	if _, perr := callJSON(t, e, bob.ID, protocol.MethodRunResume, protocol.RunIDParams{RunID: string(run.ID)}); perr == nil {
		t.Fatal("resume at the limit = nil; want the refusal")
	}
	e.runs.setErr(nil)
	started, release := e.runs.blockRelaunch()
	tried := make(chan struct{})
	go func() {
		defer close(tried)
		e.srv.resumeWaiting(t.Context(), time.Now())
	}()
	<-started
	paused := make(chan *protocol.Error, 1)
	go func() {
		_, perr := callJSON(t, e, bob.ID, protocol.MethodRunPause, protocol.RunIDParams{RunID: string(run.ID)})
		paused <- perr
	}()
	pause := "pause:" + string(run.ID) + ":" + string(bob.ID)
	deadline := time.Now().Add(10 * time.Second)
	for {
		e.srv.resumeMu.Lock()
		stopped := e.srv.resumeWaits[run.ID] == nil
		e.srv.resumeMu.Unlock()
		if stopped {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the pause did not end the wait while the try was under way")
		}
		time.Sleep(time.Millisecond)
	}
	if slices.Contains(e.runs.Calls(), pause) {
		t.Fatal("the session was paused while the try was under way; want the pause after it")
	}
	close(release)
	<-tried
	if perr := <-paused; perr != nil || !slices.Contains(e.runs.Calls(), pause) {
		t.Fatalf("pause after the try = %+v, calls %v; want the session paused", perr, e.runs.Calls())
	}
}

// A client can tell a Resume that was kept from one that failed, sees on
// the session that its resume waits, and is told when that begins and
// ends, here by the pause that stops it.
func TestAResumeThatWaitsIsMarkedForClients(t *testing.T) {
	for name, ended := range map[string]bool{"paused": false, "ended": true} {
		t.Run(name, func(t *testing.T) {
			e, bob, run := pausedForResume(t, ended)
			sub, err := e.bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Run: run.ID, Types: []events.Type{events.TypeRunResumeWaiting}}})
			if err != nil {
				t.Fatal(err)
			}
			defer sub.Close() //nolint:errcheck // test cleanup
			told := func(want bool) {
				t.Helper()
				select {
				case ev := <-sub.Events():
					if p, ok := ev.Payload.(events.RunResumeWaitingPayload); !ok || p.Waiting != want {
						t.Fatalf("event = %+v; want waiting %t", ev.Payload, want)
					}
				case <-time.After(5 * time.Second):
					t.Fatalf("no event that the resume waits: %t", want)
				}
			}
			shown := func() bool {
				t.Helper()
				raw, perr := callJSON(t, e, bob.ID, protocol.MethodRunGet, protocol.RunIDParams{RunID: string(run.ID)})
				if perr != nil {
					t.Fatal(perr)
				}
				var got protocol.RunResult
				if err := json.Unmarshal(raw, &got); err != nil {
					t.Fatal(err)
				}
				return got.Run.ResumeWaiting
			}

			_, perr := callJSON(t, e, bob.ID, protocol.MethodRunResume, protocol.RunIDParams{RunID: string(run.ID)})
			var data struct {
				ResumeWaits bool   `json:"resume_waits"`
				Waiting     string `json:"waiting"`
			}
			if perr == nil || json.Unmarshal(perr.Data, &data) != nil || !data.ResumeWaits || !strings.HasSuffix(data.Waiting, "Waiting for a free session. 2 of 2 awake.") {
				t.Fatalf("resume at the limit = %+v; want its data to mark that it waits and to carry the refusal alone", perr)
			}
			told(true)
			if !shown() {
				t.Fatal("the session does not show that its resume waits")
			}
			e.runs.setErr(scheduler.ErrInvalidTransition)
			if _, perr = callJSON(t, e, bob.ID, protocol.MethodRunPause, protocol.RunIDParams{RunID: string(run.ID)}); perr != nil {
				t.Fatalf("pause to stop the wait = %+v", perr)
			}
			told(false)
			if shown() {
				t.Fatal("the session still shows a resume that waits after the pause")
			}
			// With no resume waiting, the same pause is the refusal it was.
			if _, perr = callJSON(t, e, bob.ID, protocol.MethodRunPause, protocol.RunIDParams{RunID: string(run.ID)}); perr == nil {
				t.Fatal("pause with no resume waiting = nil; want the scheduler's refusal")
			}
		})
	}
}

// hookedRuns is a store whose read of a session first asks get.
type hookedRuns struct {
	store.Store
	get func(domain.RunID) error
}

func (h hookedRuns) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	if err := h.get(id); err != nil {
		return nil, err
	}
	return h.Store.GetRun(ctx, id)
}

// A session that cannot be read keeps its resume waiting, with its place
// and with nothing resumed, and the resume is made once it reads again.
func TestAResumeThatWaitsOutlastsAFailedReadOfItsSession(t *testing.T) {
	for name, ended := range map[string]bool{"paused": false, "ended": true} {
		t.Run(name, func(t *testing.T) {
			e, bob, run := pausedForResume(t, ended)
			if _, perr := callJSON(t, e, bob.ID, protocol.MethodRunResume, protocol.RunIDParams{RunID: string(run.ID)}); perr == nil {
				t.Fatal("resume at the limit = nil; want the refusal")
			}
			e.runs.setErr(nil)
			e.runs.mu.Lock()
			e.runs.calls = nil
			e.runs.mu.Unlock()
			var placed []domain.RunID
			e.runs.startOrder = func(ids []domain.RunID) []domain.RunID {
				placed = ids
				return ids
			}
			var down atomic.Bool
			down.Store(true)
			was := e.srv.cfg.Store
			e.srv.cfg.Store = hookedRuns{Store: was, get: func(domain.RunID) error {
				if down.Load() {
					return errors.New("database is locked")
				}
				return nil
			}}
			e.srv.resumeWaiting(t.Context(), time.Now().Add(domain.DefaultStartWait))
			if calls := e.runs.Calls(); len(calls) != 0 || resumesWaiting(e) != 1 || !slices.Equal(placed, []domain.RunID{run.ID}) {
				t.Fatalf("with its session unread: calls %v, %d waiting, places %v; want nothing resumed, the wait kept and its place held", calls, resumesWaiting(e), placed)
			}
			down.Store(false)
			e.srv.resumeWaiting(t.Context(), time.Now())
			if calls := e.runs.Calls(); len(calls) != 1 || resumesWaiting(e) != 0 {
				t.Fatalf("once it reads again: calls %v, %d waiting; want the resume made and the wait over", calls, resumesWaiting(e))
			}
		})
	}
}

// A session that changes between the check before a try and the try
// itself is not resumed, and nobody is told: the wait just ends.
func TestAResumeThatGoesStaleDuringItsTryEndsWithoutANotice(t *testing.T) {
	e, bob, run := pausedForResume(t, false)
	notices := resumeNotices{got: make(chan string, 1)}
	e.srv.cfg.Services.Push = notices
	if _, perr := callJSON(t, e, bob.ID, protocol.MethodRunResume, protocol.RunIDParams{RunID: string(run.ID)}); perr == nil {
		t.Fatal("resume at the limit = nil; want the refusal")
	}
	e.runs.setErr(nil)
	e.runs.mu.Lock()
	e.runs.calls = nil
	e.runs.mu.Unlock()
	var reads atomic.Int32
	e.srv.cfg.Store = hookedRuns{Store: e.srv.cfg.Store, get: func(domain.RunID) error {
		if reads.Add(1) == 2 {
			e.runs.setPaused(run.ID, false)
		}
		return nil
	}}
	e.srv.resumeWaiting(t.Context(), time.Now())
	if calls := e.runs.Calls(); len(calls) != 0 || resumesWaiting(e) != 0 || reads.Load() < 2 {
		t.Fatalf("calls %v, %d waiting after %d reads; want the try made, nothing resumed and the wait over", calls, resumesWaiting(e), reads.Load())
	}
	select {
	case got := <-notices.got:
		t.Fatalf("a stale resume told its member %q; want no notice", got)
	case <-time.After(300 * time.Millisecond):
	}
}

// Stopping the wait alone never pauses: sent after the session resumed, or
// with no resume waiting, it leaves the session as it is.
func TestStoppingTheWaitOfAResumePausesNothing(t *testing.T) {
	e, bob, run := pausedForResume(t, false)
	stop := protocol.RunPauseParams{RunID: string(run.ID), StopWaiting: true}
	if _, perr := callJSON(t, e, bob.ID, protocol.MethodRunResume, protocol.RunIDParams{RunID: string(run.ID)}); perr == nil || resumesWaiting(e) != 1 {
		t.Fatalf("resume at the limit = %+v with %d waiting; want the refusal and the resume kept", perr, resumesWaiting(e))
	}
	e.runs.setErr(nil)
	e.runs.mu.Lock()
	e.runs.calls = nil
	e.runs.mu.Unlock()
	if _, perr := callJSON(t, e, bob.ID, protocol.MethodRunPause, stop); perr != nil || resumesWaiting(e) != 0 {
		t.Fatalf("stop waiting = %+v with %d waiting; want the wait over", perr, resumesWaiting(e))
	}
	e.runs.setPaused(run.ID, false)
	if _, perr := callJSON(t, e, bob.ID, protocol.MethodRunPause, stop); perr != nil {
		t.Fatalf("stop waiting after the session resumed = %+v; want it to answer and do nothing", perr)
	}
	if calls := e.runs.Calls(); len(calls) != 0 {
		t.Fatalf("stopping the wait called the scheduler: %v; want no pause", calls)
	}
	_, alice := addMember(t, e, "Alice", domain.RoleViewer, false)
	if _, perr := callJSON(t, e, alice.ID, protocol.MethodRunPause, stop); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("stop waiting by a member who may not pause = %+v; want it denied", perr)
	}
}

// resumeDevice gives member one more approved device.
func resumeDevice(t *testing.T, e *testEnv, member *domain.Member) domain.DeviceID {
	t.Helper()
	dev := &domain.Device{Member: member.ID, Provider: edgeproto.ProviderGitHub, Subject: string(member.ID), Login: "bob",
		Credential: edgeproto.DeviceKeyLine(newSigner(t).PublicKey()), Label: "second", Status: domain.DeviceApproved, ApprovedBy: member.ID}
	if err := identities(t, e).RegisterDevice(t.Context(), dev); err != nil {
		t.Fatal(err)
	}
	return dev.ID
}

// A resume that waits is tried on the connection it was asked on: one from
// a device on a direct connection ends with that device's lease, and one
// from a device behind the edge does not.
func TestAResumeThatWaitsFromADirectDeviceEndsWithItsLease(t *testing.T) {
	for _, tc := range []struct {
		name          string
		ended, direct bool
	}{{"paused, direct", false, true}, {"ended, direct", true, true}, {"paused, behind the edge", false, false}} {
		t.Run(tc.name, func(t *testing.T) {
			e, bob, run := pausedForResume(t, tc.ended)
			notices := resumeNotices{got: make(chan string, 2)}
			e.srv.cfg.Services.Push = notices
			dev := resumeDevice(t, e, bob)
			ctx := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: bob.ID, device: dev, direct: tc.direct})
			if _, perr := e.srv.dispatch(ctx, bob.ID, protocol.MethodRunResume, json.RawMessage(`{"run_id":"`+string(run.ID)+`"}`)); perr == nil || resumesWaiting(e) != 1 {
				t.Fatalf("resume at the limit = %+v, %d waiting; want it kept", perr, resumesWaiting(e))
			}
			if err := e.db.TouchDevice(t.Context(), dev, time.Now().Add(-deviceLease-time.Minute)); err != nil {
				t.Fatal(err)
			}
			e.runs.setErr(nil)
			e.runs.mu.Lock()
			e.runs.calls = nil
			e.runs.mu.Unlock()
			e.srv.resumeWaiting(t.Context(), time.Now())
			if !tc.direct {
				if calls := e.runs.Calls(); len(calls) != 1 || resumesWaiting(e) != 0 {
					t.Fatalf("the scheduler was called %v and %d resumes wait; want the session resumed", calls, resumesWaiting(e))
				}
				return
			}
			if calls := e.runs.Calls(); len(calls) != 0 || resumesWaiting(e) != 0 {
				t.Fatalf("the scheduler was called %v and %d resumes wait; want no resume made and none waiting", calls, resumesWaiting(e))
			}
			select {
			case got := <-notices.got:
				if !strings.Contains(got, "the device that asked for it is no longer admitted") {
					t.Fatalf("the notice = %q; want it to name the device", got)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("no notice of the resume that was not made")
			}
		})
	}
}

// A connector removed after a try's first check and before the try holds
// the admission lock stops the resume of an ended session: the check is
// made again there.
func TestAConnectorRemovedWhileATryWaitsForAdmissionStopsTheResume(t *testing.T) {
	e, bob, run := pausedForResume(t, true)
	grant := ConnectorGrant{Member: bob.ID}
	scopes := []string{ConnectorScopeRead, ConnectorScopeWrite}
	if _, perr := e.srv.ConnectorLocal(grant, "con-1", "ChatGPT", scopes).Call(t.Context(), protocol.MethodRunResume, json.RawMessage(`{"run_id":"`+string(run.ID)+`"}`)); perr == nil || resumesWaiting(e) != 1 {
		t.Fatalf("a connector's resume at the limit = %+v, %d waiting; want it kept", perr, resumesWaiting(e))
	}
	admitted := func() (*store.Connector, error) {
		return &store.Connector{ID: "con-1", Member: bob.ID, ClientName: "ChatGPT", Scopes: scopes, RefreshExpiresAt: time.Now().Add(48 * time.Hour)}, nil
	}
	removed := func() (*store.Connector, error) { return nil, fmt.Errorf("%w: connector con-1", store.ErrNotFound) }
	connectors := &scriptedConnectors{answers: []func() (*store.Connector, error){admitted, removed}}
	connectors.Store, connectors.ConnectorStore = e.srv.cfg.Store, e.db
	e.srv.cfg.Store = connectors
	e.runs.setErr(nil)
	e.runs.mu.Lock()
	e.runs.calls = nil
	e.runs.mu.Unlock()
	e.srv.resumeWaiting(t.Context(), time.Now())
	if calls := e.runs.Calls(); connectors.calls != 2 || len(calls) != 0 || resumesWaiting(e) != 0 {
		t.Fatalf("after %d connector reads the scheduler was called %v and %d resumes wait; want the resume stopped at the second read", connectors.calls, calls, resumesWaiting(e))
	}
}

// The Assistant's resume does not wait: it is refused as it was before
// resumes waited, and nothing resumes the session later.
func TestAnAssistantsResumeDoesNotWait(t *testing.T) {
	for name, ended := range map[string]bool{"paused": false, "ended": true} {
		t.Run(name, func(t *testing.T) {
			e, bob, run := pausedForResume(t, ended)
			turn := grants.WithVoucher(t.Context(), grants.Voucher{Turn: "turn-1"})
			_, perr := e.srv.AssistantLocal(bob.ID).Call(turn, protocol.MethodRunResume, json.RawMessage(`{"run_id":"`+string(run.ID)+`"}`))
			if perr == nil || perr.Code != protocol.CodeUnavailable || strings.Contains(perr.Message, resumeWaitsNote) || resumesWaiting(e) != 0 {
				t.Fatalf("the Assistant's resume at the limit = %+v, %d waiting; want the plain refusal and none waiting", perr, resumesWaiting(e))
			}
			e.runs.setErr(nil)
			e.runs.mu.Lock()
			e.runs.calls = nil
			e.runs.mu.Unlock()
			e.srv.resumeWaiting(t.Context(), time.Now())
			if calls := e.runs.Calls(); len(calls) != 0 {
				t.Fatalf("the scheduler was called %v after the Assistant's refused resume; want no resume made", calls)
			}
		})
	}
}

// A try can take a while. A resume and a launch whose waits end during the
// try before theirs are not made: each is judged at its own time.
func TestAWaitThatEndsDuringAnEarlierTryIsNotMade(t *testing.T) {
	e := newWaitEnv(t)
	_, bob := addMember(t, e.testEnv, "Bob", domain.RoleCollaborator, false)
	notices := resumeNotices{got: make(chan string, 4)}
	e.srv.cfg.Services.Push = notices
	ended := func() domain.RunID {
		run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: bob.ID, Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
		if err := e.store.CreateRun(t.Context(), run); err != nil {
			t.Fatal(err)
		}
		endSession(t, e.testEnv, run.ID)
		return run.ID
	}
	first, second := ended(), ended()
	e.runs.setErr(&scheduler.AwakeRefusal{Awake: 2, Limit: 2})
	for _, run := range []domain.RunID{first, second} {
		if _, perr := callJSON(t, e.testEnv, bob.ID, protocol.MethodRunResume, protocol.RunIDParams{RunID: string(run)}); perr == nil {
			t.Fatal("resume at the limit = nil; want the refusal")
		}
	}
	waiting, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "waits", Wait: true})
	if perr != nil || waiting.Waiting == nil {
		t.Fatalf("a launch that asks to wait = %+v, %v", waiting, perr)
	}
	asked := e.intent(waiting.Waiting.ID).CreatedAt
	e.srv.resumeMu.Lock()
	e.srv.resumeWaits[first].askedAt, e.srv.resumeWaits[second].askedAt = asked.Add(time.Minute), asked
	e.srv.resumeMu.Unlock()
	e.runs.mu.Lock()
	e.runs.startOrder = func(ids []domain.RunID) []domain.RunID {
		slices.SortFunc(ids, func(a, b domain.RunID) int { return cmp.Compare(b2i(a == second), b2i(b == second)) })
		return ids
	}
	e.runs.calls = nil
	e.runs.mu.Unlock()
	e.runs.setErr(nil)
	e.setRoom(true)
	started, release := e.runs.blockRelaunch()
	passed := make(chan struct{})
	// The second resume and the launch have 100 ms left as the pass begins.
	go func() {
		defer close(passed)
		e.srv.dispatchWaiting(t.Context(), asked.Add(domain.DefaultStartWait-100*time.Millisecond))
	}()
	<-started
	time.Sleep(300 * time.Millisecond)
	close(release)
	<-passed
	reopened := 0
	for _, call := range e.runs.Calls() {
		if strings.HasPrefix(call, "relaunch:") {
			reopened++
		}
	}
	if got := e.intent(waiting.Waiting.ID); reopened != 1 || resumesWaiting(e.testEnv) != 0 || e.launches() != 0 || got.State != domain.IntentExpired {
		t.Fatalf("after the pass: %d sessions reopened, %d resumes wait, %d launches, the launch %s; want the first reopened only, and the launch expired",
			reopened, resumesWaiting(e.testEnv), e.launches(), got.State)
	}
	select {
	case got := <-notices.got:
		if !strings.Contains(got, "session "+string(second)+" was not resumed") {
			t.Fatalf("the notice = %q; want the second resume's wait over", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no notice of the resume whose wait ended during the first try")
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// A connector whose grant runs out during the try before its resume's is
// not admitted on the reading the pass began with.
func TestAConnectorThatRunsOutDuringAnEarlierTryStopsItsResume(t *testing.T) {
	e, bob, first := pausedForResume(t, true)
	second := &domain.Run{WorkspaceID: e.ws.ID, MemberID: bob.ID, Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err := e.store.CreateRun(t.Context(), second); err != nil {
		t.Fatal(err)
	}
	endSession(t, e, second.ID)
	scopes := []string{ConnectorScopeRead, ConnectorScopeWrite}
	if _, perr := callJSON(t, e, bob.ID, protocol.MethodRunResume, protocol.RunIDParams{RunID: string(first.ID)}); perr == nil {
		t.Fatal("resume at the limit = nil; want the refusal")
	}
	if _, perr := e.srv.ConnectorLocal(ConnectorGrant{Member: bob.ID}, "con-1", "ChatGPT", scopes).Call(t.Context(), protocol.MethodRunResume, json.RawMessage(`{"run_id":"`+string(second.ID)+`"}`)); perr == nil || resumesWaiting(e) != 2 {
		t.Fatalf("a connector's resume at the limit = %+v, %d waiting; want both kept", perr, resumesWaiting(e))
	}
	runsOut := time.Now().Add(150 * time.Millisecond)
	connectors := &scriptedConnectors{answers: []func() (*store.Connector, error){func() (*store.Connector, error) {
		return &store.Connector{ID: "con-1", Member: bob.ID, ClientName: "ChatGPT", Scopes: scopes, RefreshExpiresAt: runsOut}, nil
	}}}
	connectors.Store, connectors.ConnectorStore = e.srv.cfg.Store, e.db
	e.srv.cfg.Store = connectors
	e.runs.mu.Lock()
	e.runs.startOrder = func(ids []domain.RunID) []domain.RunID {
		slices.SortFunc(ids, func(a, b domain.RunID) int { return cmp.Compare(b2i(a == second.ID), b2i(b == second.ID)) })
		return ids
	}
	e.runs.calls = nil
	e.runs.mu.Unlock()
	e.runs.setErr(nil)
	started, release := e.runs.blockRelaunch()
	passed := make(chan struct{})
	now := time.Now()
	go func() {
		defer close(passed)
		e.srv.resumeWaiting(t.Context(), now)
	}()
	<-started
	time.Sleep(time.Until(runsOut) + 100*time.Millisecond)
	close(release)
	<-passed
	if calls := e.runs.Calls(); len(calls) != 1 || !strings.Contains(calls[0], string(first.ID)) || resumesWaiting(e) != 0 {
		t.Fatalf("the scheduler was called %v and %d resumes wait; want only the first session reopened and none waiting", calls, resumesWaiting(e))
	}
}

func (f *fakeRuns) left() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.startLeft)
}

// A waiting launch that is cancelled, and a resume that waits and is no
// longer admitted, leave the order of starts at once: neither holds up
// another queue's start until its own queue's next pass.
func TestAStartThatNoLongerWaitsLeavesTheOrderAtOnce(t *testing.T) {
	t.Run("a cancelled launch", func(t *testing.T) {
		e := newWaitEnv(t)
		waiting, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "waits", Wait: true})
		if perr != nil || waiting.Waiting == nil {
			t.Fatalf("a launch that asks to wait = %+v, %v", waiting, perr)
		}
		if _, perr = callJSON(t, e.testEnv, e.member.ID, protocol.MethodLaunchWaitingCancel, protocol.LaunchWaitingCancelParams{ID: waiting.Waiting.ID}); perr != nil {
			t.Fatal(perr)
		}
		if want := []string{launchQueue + " " + waiting.Waiting.ID}; !slices.Equal(e.runs.left(), want) {
			t.Fatalf("places left after the cancel = %v; want %v", e.runs.left(), want)
		}
	})
	t.Run("a launch whose wait is over", func(t *testing.T) {
		e := newWaitEnv(t)
		waiting, perr := e.launch(e.member.ID, protocol.RunLaunchParams{Task: "waits", Wait: true})
		if perr != nil || waiting.Waiting == nil {
			t.Fatalf("a launch that asks to wait = %+v, %v", waiting, perr)
		}
		e.srv.startWaitingLaunches(t.Context(), time.Now().Add(domain.DefaultStartWait))
		if want := []string{launchQueue + " " + waiting.Waiting.ID}; !slices.Equal(e.runs.left(), want) {
			t.Fatalf("places left after the wait ended = %v; want %v", e.runs.left(), want)
		}
	})
	t.Run("a resume no longer admitted", func(t *testing.T) {
		e, bob, run := pausedForResume(t, false)
		dev := resumeDevice(t, e, bob)
		ctx := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: bob.ID, device: dev})
		if _, perr := e.srv.dispatch(ctx, bob.ID, protocol.MethodRunResume, json.RawMessage(`{"run_id":"`+string(run.ID)+`"}`)); perr == nil || resumesWaiting(e) != 1 {
			t.Fatalf("resume at the limit = %+v, %d waiting; want it kept", perr, resumesWaiting(e))
		}
		if err := identities(t, e).RevokeDevice(t.Context(), dev, domain.DeviceApproved); err != nil {
			t.Fatal(err)
		}
		e.runs.setErr(nil)
		e.srv.dispatchWaiting(t.Context(), time.Now())
		if want := []string{resumeQueue + " " + string(run.ID)}; !slices.Equal(e.runs.left(), want) || resumesWaiting(e) != 0 {
			t.Fatalf("places left after the pass = %v, %d resumes wait; want %v and none waiting", e.runs.left(), resumesWaiting(e), want)
		}
	})
}

func TestAWaitingResumeAppliesToItsOriginalHold(t *testing.T) {
	for _, tc := range []struct {
		name     string
		original int64
		next     int64
		source   string
		ok       bool
	}{
		{"first hold after queue", 0, 1, store.HoldDetector, false},
		{"identical hold reissued", 1, 2, store.HoldDetector, false},
		{"hold released", 1, 0, store.HoldDetector, false},
		{"same hold", 1, 1, store.HoldDetector, true},
		{"provider", 0, 1, store.HoldProvider, false},
		{"still unheld", 0, 0, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			holds := &fakeHolds{}
			e := newTestEnv(t, func(cfg *Config) { cfg.Holds = holds })
			_, admin := addMember(t, e, "Ada", domain.RoleAdmin, false)
			run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: admin.ID, Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
			if err := e.store.CreateRun(t.Context(), run); err != nil {
				t.Fatal(err)
			}
			e.runs.setPaused(run.ID, true)
			set := func(rev int64) {
				holds.mu.Lock()
				defer holds.mu.Unlock()
				holds.held = rev != 0
				holds.hold = store.RunHold{Source: tc.source, Run: run.ID, Rev: rev, Reason: "review"}
			}
			set(tc.original)
			e.runs.setErr(&scheduler.AwakeRefusal{Awake: 1, Limit: 1})
			_, perr := callJSON(t, e, admin.ID, protocol.MethodRunResume, protocol.RunIDParams{RunID: string(run.ID)})
			if perr == nil || !e.srv.resumeWaitsFor(run.ID) {
				t.Fatalf("initial wait: %+v", perr)
			}
			set(tc.next)
			e.runs.setErr(nil)
			e.srv.resumeWaiting(t.Context(), time.Now())
			resumes := 0
			for _, call := range e.runs.Calls() {
				if call == "resume:"+string(run.ID)+":"+string(admin.ID) {
					resumes++
				}
			}
			held, _, released := holds.state()
			want := 1
			if tc.ok {
				want++
			}
			wantReleased := 0
			if tc.next != 0 && tc.ok {
				wantReleased = 1
			}
			if resumes != want || held != (tc.next != 0 && !tc.ok) || released != wantReleased || e.srv.resumeWaitsFor(run.ID) {
				t.Fatalf("resumes=%d held=%v releases=%d", resumes, held, released)
			}
		})
	}
}
