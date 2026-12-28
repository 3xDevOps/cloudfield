package push

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// fakeHolds holds each need, by domain need key, until the time set for
// it.
type fakeHolds struct {
	mu       sync.Mutex
	until    map[string]time.Time
	owed     map[string]bool
	err      error
	asked    []HeldNeed
	firstAsk chan struct{}
	pushed   []string
}

func newFakeHolds() *fakeHolds {
	return &fakeHolds{until: map[string]time.Time{}, owed: map[string]bool{}, firstAsk: make(chan struct{})}
}

func (f *fakeHolds) Hold(_ context.Context, _ domain.MemberID, _ *domain.Run, need HeldNeed) (time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, need)
	if len(f.asked) == 1 {
		close(f.firstAsk)
	}
	return f.until[need.Key], f.err
}

func (f *fakeHolds) Pushed(_ context.Context, _ domain.MemberID, key string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pushed = append(f.pushed, key)
	delete(f.owed, key)
	return nil
}

func (f *fakeHolds) Owed(_ context.Context, _ domain.MemberID, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.owed[key], nil
}

func (f *fakeHolds) OwedRuns(context.Context) ([]domain.RunID, error) { return nil, nil }

func (f *fakeHolds) set(key string, until time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.until[key] = until
}

func (f *fakeHolds) heard() ([]HeldNeed, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]HeldNeed(nil), f.asked...), append([]string(nil), f.pushed...)
}

// pushedOnce waits until Pushed was called and checks it was called once,
// for key. A device takes the push before the need counts as announced, so
// Pushed comes after the device has it.
func (f *fakeHolds) pushedOnce(t *testing.T, key string) {
	t.Helper()
	_, pushed := f.heard()
	for deadline := time.Now().Add(10 * time.Second); len(pushed) == 0 && time.Now().Before(deadline); _, pushed = f.heard() {
		time.Sleep(10 * time.Millisecond)
	}
	if len(pushed) != 1 || pushed[0] != key {
		t.Fatalf("Holds told pushed %v, want %s once", pushed, key)
	}
}

// withHolds restarts h's service with holds.
func (h *harness) withHolds(holds Holds) {
	h.t.Helper()
	if err := h.svc.Close(); err != nil {
		h.t.Fatal(err)
	}
	h.holds = holds
	h.start()
}

// arrives waits for want on d and returns when it arrived.
func (d *device) arrives(t *testing.T, want notification) time.Time {
	t.Helper()
	d.expect(t, want)
	return time.Now()
}

// With Holds nil a question and a permission request are pushed at once,
// and exactly as with a Holds that holds nothing.
func TestNilHoldsPushesEveryNeedAtOnce(t *testing.T) {
	t.Parallel()
	var got [2][]notification
	for i, holds := range []*fakeHolds{nil, newFakeHolds()} {
		h := newHarness(t)
		if holds != nil {
			h.withHolds(holds)
		}
		if err := h.db.SetWorkspaceQuestions(h.ctx, h.ws.ID, true, ""); err != nil {
			t.Fatal(err)
		}
		phone := h.subscribe(h.ada)
		run := h.run(h.ada, "Ship the release notes", domain.LaunchACP)
		for _, step := range []func(){
			func() { h.ask(run, "k1", protocol.QuestionUrgencyBlocking) },
			func() {
				h.runs.set(run.ID, domain.RunInputRequest{ID: "r1", SessionID: "s1", Kind: "permission"})
				h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
			},
		} {
			start := time.Now()
			step()
			select {
			case n := <-phone.received:
				if waited := time.Since(start); waited > 5*time.Second {
					t.Fatalf("need pushed after %v", waited)
				}
				if n.Run != string(run.ID) {
					t.Fatalf("notification %+v is not of run %s", n, run.ID)
				}
				n.Run = ""
				got[i] = append(got[i], n)
			case <-time.After(10 * time.Second):
				t.Fatal("no notification arrived")
			}
		}
		if holds != nil {
			if asked, _ := holds.heard(); len(asked) == 0 {
				t.Fatal("the push path did not ask Holds")
			}
		}
	}
	if len(got[0]) != 2 || got[0][0] != got[1][0] || got[0][1] != got[1][1] {
		t.Fatalf("pushed with Holds nil %+v, with no hold %+v", got[0], got[1])
	}
}

func TestHeldNeedIsPushedAtItsUntil(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	holds := newFakeHolds()
	h.withHolds(holds)
	if err := h.db.SetWorkspaceQuestions(h.ctx, h.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Ship the release notes", domain.LaunchACP)
	until := time.Now().Add(time.Second)
	q, key := h.askHeld(run, holds, until)
	want := notification{Title: "Ship the release notes", Body: "Asks you: " + q.Text, Run: string(run.ID)}
	phone.expectNone(t, testQuiet)
	if at := phone.arrives(t, want); at.Before(until) {
		t.Fatalf("held need pushed at %v, before its until %v", at, until)
	}
	holds.pushedOnce(t, key)
	phone.expectNone(t, testQuiet)
	asked, _ := holds.heard()
	if len(asked) == 0 || asked[0].Key != key || asked[0].Question != q.ID || asked[0].Request != nil || !asked[0].Since.Equal(q.CreatedAt) {
		t.Fatalf("Holds asked %+v", asked)
	}
	holds.pushedOnce(t, key)
}

// askHeld asks a blocking question of run that holds holds until until,
// and returns it and its need key.
func (h *harness) askHeld(run *domain.Run, holds *fakeHolds, until time.Time) (*store.Question, string) {
	h.t.Helper()
	q := &store.Question{RunID: run.ID, Source: store.QuestionFromAsk, IdempotencyKey: "held", Text: "Merge #12 now?",
		Options: []store.QuestionOption{{ID: "wait", Label: "Wait"}, {ID: "merge", Label: "Merge"}}, Default: "wait", Urgency: protocol.QuestionUrgencyBlocking}
	if _, err := h.db.CreateQuestion(h.ctx, q, 0); err != nil {
		h.t.Fatal(err)
	}
	key := domain.QuestionNeed(q.ID)
	holds.set(key, until)
	h.publish(run, events.RunQuestionPayload{QuestionID: q.ID, State: q.State})
	return q, key
}

func TestAReleasedHoldIsPushedOnRecheck(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	holds := newFakeHolds()
	h.withHolds(holds)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)
	key := domain.InputNeed(run.ID, "r1")
	holds.set(key, time.Now().Add(time.Hour))
	h.runs.set(run.ID, domain.RunInputRequest{ID: "r1", SessionID: "s1", Kind: "permission"})
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	select {
	case <-holds.firstAsk:
	case <-time.After(10 * time.Second):
		t.Fatal("the push path did not ask Holds")
	}
	phone.expectNone(t, 2*testQuiet)
	asked, _ := holds.heard()
	if len(asked) == 0 || asked[0].Key != key || asked[0].Request == nil || asked[0].Request.ID != "r1" || !asked[0].Since.IsZero() {
		t.Fatalf("Holds asked %+v", asked)
	}
	holds.set(key, time.Time{})
	h.svc.Recheck(run.ID)
	phone.expect(t, notification{Title: "Upgrade the linter", Body: "Permission requested", Run: string(run.ID)})
}

func TestHoldReadErrorPushesAtOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	holds := newFakeHolds()
	holds.err = errors.New("fake holds: the hold cannot be read")
	h.withHolds(holds)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)
	holds.set(domain.InputNeed(run.ID, "r1"), time.Now().Add(time.Hour))
	h.runs.set(run.ID, domain.RunInputRequest{ID: "r1", SessionID: "s1", Kind: "permission"})
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	phone.expect(t, notification{Title: "Upgrade the linter", Body: "Permission requested", Run: string(run.ID)})
}

// A question that stood before the start is pushed once when its hold was
// released and not pushed, and not again.
func TestReleasedHoldIsPushedOnceAfterARestart(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	holds := newFakeHolds()
	h.withHolds(holds)
	if err := h.db.SetWorkspaceQuestions(h.ctx, h.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Ship the release notes", domain.LaunchACP)
	q, key := h.askHeld(run, holds, time.Now().Add(time.Hour))
	phone.expectNone(t, 2*testQuiet)

	if err := h.svc.Close(); err != nil {
		t.Fatal(err)
	}
	holds.set(key, time.Time{})
	holds.mu.Lock()
	holds.owed[key] = true
	holds.mu.Unlock()
	h.start()
	h.svc.Recheck(run.ID)
	phone.expect(t, notification{Title: "Ship the release notes", Body: "Asks you: " + q.Text, Run: string(run.ID)})
	h.publish(run, events.RunQuestionPayload{QuestionID: q.ID, State: q.State})
	phone.expectNone(t, testQuiet)
	holds.pushedOnce(t, key)
}

// While a first permission's push is held, a second one that needs a
// person is pushed at once, on its own.
func TestASecondPermissionIsPushedWhileTheFirstIsHeld(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	holds := newFakeHolds()
	h.withHolds(holds)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)
	holds.set(domain.InputNeed(run.ID, "r1"), time.Now().Add(time.Hour))
	first := domain.RunInputRequest{ID: "r1", SessionID: "s1", Kind: "permission"}
	h.runs.set(run.ID, first)
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	phone.expectNone(t, 2*testQuiet)

	h.runs.set(run.ID, first, domain.RunInputRequest{ID: "r2", SessionID: "s1", Kind: "permission"})
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	phone.expect(t, notification{Title: "Upgrade the linter", Body: "Permission requested", Run: string(run.ID)})
	holds.pushedOnce(t, domain.InputNeed(run.ID, "r2"))
}

// While a first question's push is held, a second one that needs a person
// is pushed at once, on its own.
func TestASecondQuestionIsPushedWhileTheFirstIsHeld(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	holds := newFakeHolds()
	h.withHolds(holds)
	if err := h.db.SetWorkspaceQuestions(h.ctx, h.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Ship the release notes", domain.LaunchACP)
	h.askHeld(run, holds, time.Now().Add(time.Hour))
	phone.expectNone(t, 2*testQuiet)

	second := h.ask(run, "k2", protocol.QuestionUrgencyBlocking)
	phone.expect(t, notification{Title: "Ship the release notes", Body: "Asks you: " + second.Text, Run: string(run.ID)})
	holds.pushedOnce(t, domain.QuestionNeed(second.ID))
}
