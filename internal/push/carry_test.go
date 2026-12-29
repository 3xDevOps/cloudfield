package push

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func carryInput(id, title string, to domain.MemberID) domain.RunInputRequest {
	return domain.RunInputRequest{ID: id, SessionID: domain.CarrySessionID, Kind: "permission", Title: title, For: to}
}

func TestEachCarryRequestIsPushedOnItsOwn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone, bobs := h.subscribe(h.ada), h.subscribe(h.bob)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	merge := carryInput("carry-merge", "Merge #7 into main", h.ada.ID)
	publish := carryInput("carry-publish", "Publish fix-login-form: it was kept here", h.ada.ID)
	changed := func(inputs ...domain.RunInputRequest) {
		h.runs.set(run.ID, inputs...)
		h.publish(run, events.RunInputPayload{PendingInputs: inputs})
	}
	topic := func(want string) {
		t.Helper()
		if got := phone.topic.Load(); got != topicOf(want) {
			t.Fatalf("topic = %v, want %s's", got, want)
		}
	}

	changed(merge)
	phone.expect(t, notification{Title: "Fix the login form", Body: merge.Title, Run: string(run.ID)})
	topic(merge.ID)
	if got := phone.urgency.Load(); got != urgencyHigh {
		t.Fatalf("urgency = %v, want %s", got, urgencyHigh)
	}

	// A second request while the first waits is pushed at once, under its
	// own topic, so it does not replace the first.
	changed(merge, publish)
	phone.expect(t, notification{Title: "Fix the login form", Body: publish.Title, Run: string(run.ID)})
	topic(publish.ID)

	// The person answers the second first: only its push is cleared.
	changed(merge)
	phone.expect(t, notification{Title: "Fix the login form", Body: clearedBody, Run: string(run.ID), Clear: true})
	topic(publish.ID)

	changed()
	phone.expect(t, notification{Title: "Fix the login form", Body: clearedBody, Run: string(run.ID), Clear: true})
	topic(merge.ID)
	expectQuiet(t, phone, bobs)
}

func TestACarryRequestGoesToTheMemberItIsFor(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone, bobs := h.subscribe(h.ada), h.subscribe(h.bob)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	force := carryInput("carry-force", "Force-push fix-login-form to GitHub (history rewritten)", h.bob.ID)
	h.runs.set(run.ID, force)
	h.publish(run, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{force}})
	bobs.expect(t, notification{Title: "Fix the login form", Body: force.Title, Run: string(run.ID)})
	phone.expectNone(t, testQuiet)
}

func TestSizeRequestPushOpensTheCard(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	owner, phone := h.subscribe(h.ada), h.subscribe(h.bob)
	run := h.run(h.ada, "Build the index", domain.LaunchACP)
	in := domain.RunInputRequest{
		ID: "size-1", SessionID: domain.SizeSessionID, Kind: "permission", For: h.bob.ID,
		Title: "Restart this session to change its size?", Body: "Terminal build, running",
	}
	h.runs.set(run.ID, in)
	h.publish(run, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{in}})
	phone.expect(t, notification{Body: in.Title})
	if phone.url.Load() != RequestLink(in.ID) || phone.topic.Load() != topicOf(in.ID) {
		t.Fatalf("request URL %v, topic %v", phone.url.Load(), phone.topic.Load())
	}
	h.runs.set(run.ID)
	h.publish(run, events.RunInputPayload{})
	phone.expect(t, notification{Body: clearedBody, Clear: true})
	if phone.topic.Load() != topicOf(in.ID) {
		t.Fatal("clear did not replace the request")
	}
	if err := h.db.RevokeWorkspaceGrant(h.ctx, h.ws.ID, h.bob.ID, ""); err != nil {
		t.Fatal(err)
	}
	in.ID = "size-2"
	h.runs.set(run.ID, in)
	h.publish(run, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{in}})
	expectQuiet(t, owner, phone)
}

func TestSizeRequestsAndTheSessionSink(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if err := h.svc.Close(); err != nil {
		t.Fatal(err)
	}
	heard := &sink{heard: make(chan string, 64)}
	h.sink = heard
	h.start()
	run := h.run(h.ada, "Build the index", domain.LaunchACP)
	owner := domain.RunInputRequest{
		ID: "size-1", SessionID: domain.SizeSessionID, Kind: "permission", For: h.ada.ID,
		Title: "Restart this session to change its size?", Body: "Terminal build, running",
	}
	other := owner
	other.ID, other.For = "size-2", h.bob.ID
	changed := func(inputs ...domain.RunInputRequest) {
		h.runs.set(run.ID, inputs...)
		h.publish(run, events.RunInputPayload{PendingInputs: inputs})
	}
	changed(owner, other)
	heard.expect(t, string(run.ID)+" needs nothing")
	permission := domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"}
	changed(owner, other, permission)
	heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, "Permission requested", permission.ID))
	changed(other)
	heard.expect(t, string(run.ID)+" needs nothing")
}

func TestSizeRequestPushFollowsPreferences(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Build the index", domain.LaunchACP)
	now := h.clock.now().UTC()
	prefs := store.NotifyPrefs{Level: protocol.NotifyBlockers, DigestAt: "09:00"}
	save := func() {
		t.Helper()
		if err := h.db.PutNotifyPrefs(h.ctx, h.ada.ID, prefs); err != nil {
			t.Fatal(err)
		}
		h.svc.PrefsChanged()
	}
	save()
	in := domain.RunInputRequest{
		ID: "size-2", SessionID: domain.SizeSessionID, Kind: "permission", For: h.ada.ID,
		Title: "Restart this session to change its size?", Body: "Terminal build, running",
	}
	h.runs.set(run.ID, in)
	h.publish(run, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{in}})
	phone.expectNone(t, testQuiet)
	prefs.Push = true
	prefs.QuietStart, prefs.QuietEnd, prefs.QuietTZ = now.Add(-time.Hour).Format("15:04"), now.Add(time.Hour).Format("15:04"), "UTC"
	save()
	phone.expectNone(t, testQuiet)
	prefs.QuietEnd = now.Add(-time.Minute).Format("15:04")
	save()
	phone.expect(t, notification{Body: in.Title})
}

// A run's own permission beside a carry request is pushed as it was before
// carry requests existed, with the run's words.
func TestARunsOwnNeedIsPushedAsBeforeBesideACarryRequest(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)
	merge := carryInput("carry-merge", "Merge #7 into main", h.ada.ID)

	h.runs.set(run.ID, domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"}, merge)
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "")
	got := map[string]bool{}
	for range 2 {
		select {
		case n := <-phone.received:
			got[n.Body] = n == notification{Title: "Upgrade the linter", Body: n.Body, Run: string(run.ID)}
		case <-time.After(10 * time.Second):
			t.Fatalf("pushes = %v, want the permission and the carry request", got)
		}
	}
	if !got["Permission requested"] || !got[merge.Title] {
		t.Fatalf("pushes = %v, want the run's permission and the carry request", got)
	}
	phone.expectNone(t, testQuiet)
}

// The sink keeps one message per run: a run that needs nothing of its own
// shows its oldest waiting carry request there, until none waits.
func TestASinkShowsTheOldestCarryRequestOfARun(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	heard := &sink{heard: make(chan string, 64)}
	h.sink = heard
	h.start()
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	merge := carryInput("carry-merge", "Merge #7 into main", h.ada.ID)
	publish := carryInput("carry-publish", "Publish fix-login-form: it was kept here", h.ada.ID)
	changed := func(inputs ...domain.RunInputRequest) {
		h.runs.set(run.ID, inputs...)
		h.publish(run, events.RunInputPayload{PendingInputs: inputs})
	}

	changed(merge, publish)
	heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, merge.Title, merge.ID))
	changed(publish)
	heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, publish.Title, publish.ID))
	changed()
	select {
	case got := <-heard.heard:
		for got != string(run.ID)+" needs nothing" {
			if !strings.HasPrefix(got, string(run.ID)+" needs \"Publish") {
				t.Fatalf("sink heard %q, want the request cleared", got)
			}
			got = <-heard.heard
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the sink was not cleared when the last carry request closed")
	}
}

// A carry request is the tree owner's whoever controls the session: a
// control change pushes it to nobody else and not again.
func TestACarryRequestStaysTheOwnersWhenControlChanges(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone, bobs := h.subscribe(h.ada), h.subscribe(h.bob)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	merge := carryInput("carry-merge", "Merge acme/app#7 into main", h.ada.ID)
	h.runs.set(run.ID, merge)
	h.publish(run, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{merge}})
	phone.expect(t, notification{Title: "Fix the login form", Body: merge.Title, Run: string(run.ID)})
	h.take(run, h.bob)
	expectQuiet(t, phone, bobs)
}

// expectQuiet fails if any of devices is sent anything within one quiet
// window.
func expectQuiet(t *testing.T, devices ...*device) {
	t.Helper()
	time.Sleep(testQuiet)
	for _, d := range devices {
		select {
		case got := <-d.received:
			t.Fatalf("unexpected notification %+v", got)
		default:
		}
	}
}

// A run with no carry request is read as it always was: only the run's
// own read asks the scheduler for its state, whether it needs something
// or nothing.
func TestARunWithoutCarryRequestsIsReadOnlyByItsOwnRead(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	heard := &sink{heard: make(chan string, 64)}
	h.sink = heard
	h.start()
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)
	h.runs.set(run.ID, domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"})
	h.publish(run, events.RunInputPayload{})
	heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, "Permission requested", "p1"))
	h.runs.set(run.ID)
	h.publish(run, events.RunInputPayload{})
	heard.expect(t, string(run.ID)+" needs nothing")
	h.runs.mu.Lock()
	defer h.runs.mu.Unlock()
	if len(h.runs.readers) == 0 {
		t.Fatal("the run was never read")
	}
	for _, reader := range h.runs.readers {
		if !strings.HasSuffix(reader, ".(*Service).readInputs") && !strings.HasSuffix(reader, ".(*Service).read") {
			t.Fatalf("the scheduler was asked for the run's state by %s; readers %v", reader, h.runs.readers)
		}
	}
}

// A carry request that shows new words, such as a force push whose commits
// changed while it waited, is pushed again once under its own topic.
func TestACarryRequestWithNewWordsIsPushedAgainOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	first := carryInput("carry-force", "Force-push fix-login-form to acme/app on GitHub (o1..n1, history rewritten)", h.ada.ID)
	h.runs.set(run.ID, first)
	h.publish(run, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{first}})
	phone.expect(t, notification{Title: "Fix the login form", Body: first.Title, Run: string(run.ID)})

	next := carryInput("carry-force", "Force-push fix-login-form to acme/app on GitHub (o1..n2, history rewritten)", h.ada.ID)
	for range 2 {
		h.runs.set(run.ID, next)
		h.publish(run, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{next}})
	}
	phone.expect(t, notification{Title: "Fix the login form", Body: next.Title, Run: string(run.ID)})
	phone.expectNone(t, testQuiet)
}

func TestUnconfinedStartIsAnsweredFromThePush(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	raise := func(kind string) domain.RunInputRequest {
		t.Helper()
		r := store.CarryRequest{RunID: run.ID, WorkspaceID: run.WorkspaceID, Kind: kind, Ref: "refs/heads/fix-login-form", Old: "o1", New: "n1", CreatedAt: time.Now()}
		if err := h.db.CreateCarryRequest(h.ctx, &r); err != nil {
			t.Fatal(err)
		}
		return carryInput(r.ID, kind+" request", h.ada.ID)
	}
	start, force := raise(string(carry.RequestStart)), raise(string(carry.RequestForcePush))
	next := func() notification {
		t.Helper()
		select {
		case got := <-phone.received:
			return got
		case <-time.After(10 * time.Second):
			t.Fatal("no notification arrived")
		}
		return notification{}
	}

	h.runs.set(run.ID, start)
	h.publish(run, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{start}})
	want := Answer{Run: string(run.ID), Request: start.ID, Allow: "Start with my GitHub login", Deny: "Keep it stopped"}
	if got := next(); got.Body != start.Title || got.Answer == nil || *got.Answer != want {
		t.Fatalf("the start request's push = %+v (answer %+v), want answer %+v", got, got.Answer, want)
	}

	h.runs.set(run.ID, start, force)
	h.publish(run, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{start, force}})
	if got := next(); got.Body != force.Title || got.Answer != nil {
		t.Fatalf("the force push's push = %+v, want no answer on the device", got)
	}
}

// TestACarryRequestHeldByQuietHoursIsPushedWhenTheyAreShortened: a carry
// request raised in quiet hours waits for their end, and is pushed at once
// when the member saves hours that ended, with no other event.
func TestACarryRequestHeldByQuietHoursIsPushedWhenTheyAreShortened(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	now := h.clock.now().UTC()
	prefs := store.NotifyPrefs{Push: true, Level: protocol.NotifyBlockers, DigestAt: now.Add(10 * time.Hour).Format("15:04"),
		QuietStart: now.Add(-time.Hour).Format("15:04"), QuietEnd: now.Add(8 * time.Hour).Format("15:04"), QuietTZ: "UTC"}
	if err := h.db.PutNotifyPrefs(h.ctx, h.ada.ID, prefs); err != nil {
		t.Fatal(err)
	}
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	merge := carryInput("carry-merge", "Merge #7 into main", h.ada.ID)
	h.runs.set(run.ID, merge)
	h.publish(run, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{merge}})
	phone.expectNone(t, testQuiet)

	prefs.QuietEnd = now.Add(-time.Minute).Format("15:04")
	if err := h.db.PutNotifyPrefs(h.ctx, h.ada.ID, prefs); err != nil {
		t.Fatal(err)
	}
	h.svc.PrefsChanged()
	phone.expect(t, notification{Title: "Fix the login form", Body: merge.Title, Run: string(run.ID)})
}

// TestAWithdrawnCarryRequestIsNotPushed: a carry request whose stored row
// no longer waits is not pushed, though it is still among the run's
// inputs; one beside it that waits is.
func TestAWithdrawnCarryRequestIsNotPushed(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	raise := func(kind string) domain.RunInputRequest {
		t.Helper()
		r := store.CarryRequest{RunID: run.ID, WorkspaceID: run.WorkspaceID, Kind: kind, Ref: "refs/heads/fix-login-form", Old: "o1", New: "n1", CreatedAt: time.Now()}
		if err := h.db.CreateCarryRequest(h.ctx, &r); err != nil {
			t.Fatal(err)
		}
		return carryInput(r.ID, kind+" request", h.ada.ID)
	}
	start, force := raise(string(carry.RequestStart)), raise(string(carry.RequestForcePush))
	if _, err := h.db.WithdrawCarryStarts(h.ctx, run.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	h.runs.set(run.ID, start, force)
	h.publish(run, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{start, force}})
	phone.expect(t, notification{Title: "Fix the login form", Body: force.Title, Run: string(run.ID)})
	phone.expectNone(t, testQuiet)
}

// TestACarryRequestClosedWhileOneDeviceStallsReachesNoOtherDevice: a carry
// request decided while its push to the first device stalls is not sent to
// the member's next device, and both devices are then cleared.
func TestACarryRequestClosedWhileOneDeviceStallsReachesNoOtherDevice(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	laptop, phone := h.subscribe(h.ada), h.subscribe(h.ada)
	laptop.slow.Store(true)
	var once sync.Once
	release := func() { once.Do(func() { laptop.slow.Store(false); close(laptop.release) }) }
	t.Cleanup(release)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	r := store.CarryRequest{RunID: run.ID, WorkspaceID: run.WorkspaceID, Kind: string(carry.RequestStart), CreatedAt: time.Now()}
	if err := h.db.CreateCarryRequest(h.ctx, &r); err != nil {
		t.Fatal(err)
	}
	start := carryInput(r.ID, "Start it?", h.ada.ID)
	h.runs.set(run.ID, start)
	h.publish(run, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{start}})
	select {
	case got := <-laptop.received:
		if got.Body != start.Title || got.Answer == nil {
			t.Fatalf("the laptop's push = %+v, want the start request", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the laptop was not pushed the start request")
	}

	if _, err := h.db.WithdrawCarryStarts(h.ctx, run.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	h.runs.set(run.ID)
	h.publish(run, events.RunInputPayload{})
	release()
	cleared := notification{Title: "Fix the login form", Body: clearedBody, Run: string(run.ID), Clear: true}
	phone.expect(t, cleared)
	laptop.expect(t, cleared)
}
