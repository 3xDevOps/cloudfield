package push

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"golang.org/x/crypto/ssh"
)

// carrySessions shows a carry request as the scheduler does: as the run's
// pending input, published.
type carrySessions struct{ h *harness }

func (c carrySessions) Run(ctx context.Context, run domain.RunID) (*domain.Run, error) {
	return c.h.db.GetRun(ctx, run)
}

func (c carrySessions) Name(context.Context, domain.MemberID) (string, error) { return "Ada", nil }

func (c carrySessions) ShowRequest(_ context.Context, run domain.RunID, id, title string, to domain.MemberID, _ time.Time) error {
	r, err := c.h.db.GetRun(c.h.ctx, run)
	if err != nil {
		return err
	}
	in := carryInput(id, title, to)
	c.h.runs.set(run, in)
	c.h.publish(r, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{in}})
	return nil
}

func (c carrySessions) HideRequest(context.Context, domain.RunID, string) error { return nil }

func (c carrySessions) Message(context.Context, domain.RunID, string, string) error { return nil }

func (c carrySessions) Note(context.Context, domain.RunID, domain.MemberID, string, bool) error {
	return nil
}

// heldStart raises a request to start run as an ordinary session, as a held
// start of it does, and returns the request's id and its title.
func (h *harness) heldStart(run *domain.Run) (string, string) {
	h.t.Helper()
	svc := carry.NewService(h.db, carry.NoMarks{}, nil)
	svc.SetSessions(carrySessions{h})
	id, err := svc.RequestStart(h.ctx, *run, reason.LFS)
	if err != nil {
		h.t.Fatal(err)
	}
	inputs := h.runs.PendingInputs(run.ID)
	if len(inputs) != 1 || inputs[0].ID != id {
		h.t.Fatalf("pending inputs %+v, want the request %s", inputs, id)
	}
	return id, inputs[0].Title
}

// restartOn restarts h's service, whose next reads run again.
func (h *harness) restartOn(run domain.RunID) {
	h.t.Helper()
	h.restart()
	h.svc.Recheck(run)
}

func TestUnconfinedStartPushesAtOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone, bobs := h.subscribe(h.ada), h.subscribe(h.bob)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	id, title := h.heldStart(run)
	allow, deny := carry.Answers(carry.RequestStart)
	want := Answer{Run: string(run.ID), Request: id, Allow: allow, Deny: deny}
	select {
	case got := <-phone.received:
		if got.Title != "Fix the login form" || got.Body != title || got.Answer == nil || *got.Answer != want {
			t.Fatalf("push = %+v (answer %+v), want %q answered by %+v", got, got.Answer, title, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the request was not pushed")
	}
	expectQuiet(t, phone, bobs)
}

func TestUnconfinedStartPushesOnceMoreAfterThirtyMinutes(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	id, title := h.heldStart(run)
	pushed := func() {
		t.Helper()
		select {
		case got := <-phone.received:
			if got.Body != title || got.Answer == nil || got.Answer.Request != id {
				t.Fatalf("push = %+v, want the request %s", got, id)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the request was not pushed")
		}
	}
	pushes := func(want int) {
		t.Helper()
		r, err := h.db.GetCarryRequest(h.ctx, id)
		if err != nil || r.Pushes != want {
			t.Fatalf("request %+v, %v; want %d pushes recorded", r, err, want)
		}
	}
	pushed()
	phone.expectNone(t, testQuiet)
	pushes(1)

	h.clock.advance(startRepush - time.Minute)
	h.restartOn(run.ID)
	phone.expectNone(t, testQuiet)

	h.clock.advance(time.Minute)
	h.svc.Recheck(run.ID)
	pushed()
	phone.expectNone(t, testQuiet)
	pushes(2)

	h.restartOn(run.ID)
	h.clock.advance(startRepush)
	h.svc.Recheck(run.ID)
	phone.expectNone(t, testQuiet)
	pushes(2)
}

// startPushed expects d to be pushed the start request id titled title.
func (d *device) startPushed(t *testing.T, id, title string) {
	t.Helper()
	select {
	case got := <-d.received:
		if got.Body != title || got.Answer == nil || got.Answer.Request != id {
			t.Fatalf("push = %+v, want the request %s", got, id)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the request was not pushed")
	}
}

// startPushes checks that start request id has want pushes stored, and a
// first push time once it has one, and returns it.
func (h *harness) startPushes(id string, want int) *store.CarryRequest {
	h.t.Helper()
	r, err := h.db.GetCarryRequest(h.ctx, id)
	for deadline := time.Now().Add(10 * time.Second); err == nil && r.Pushes < want && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
		r, err = h.db.GetCarryRequest(h.ctx, id)
	}
	if err != nil || r.Pushes != want || r.FirstPushedAt.IsZero() != (want == 0) {
		h.t.Fatalf("request %+v, %v; want %d pushes recorded", r, err, want)
	}
	return r
}

// tried waits until d's push service was sent n messages.
func (d *device) tried(t *testing.T, n int32) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); d.tries.Load() < n; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the push service was sent %d messages, want %d", d.tries.Load(), n)
		}
	}
}

func TestUnconfinedStartCountsAPushOnlyOnceADeviceTookIt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	phone.answer.Store(http.StatusInternalServerError)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	id, title := h.heldStart(run)
	phone.tried(t, 1)
	phone.expectNone(t, testQuiet)
	h.startPushes(id, 0)

	h.clock.advance(20 * time.Minute)
	h.restartOn(run.ID)
	phone.tried(t, 2)
	phone.expectNone(t, testQuiet)
	h.startPushes(id, 0)

	phone.answer.Store(http.StatusCreated)
	before := h.clock.now()
	h.svc.Recheck(run.ID)
	phone.startPushed(t, id, title)
	phone.expectNone(t, testQuiet)
	if first := h.startPushes(id, 1).FirstPushedAt; first.Before(before) || first.After(h.clock.now()) {
		t.Fatalf("first push at %v, want once the device took it, after %v", first, before)
	}

	h.clock.advance(startRepush - time.Minute)
	h.restartOn(run.ID)
	phone.expectNone(t, testQuiet)

	h.clock.advance(time.Minute)
	h.svc.Recheck(run.ID)
	phone.startPushed(t, id, title)
	phone.expectNone(t, testQuiet)
	h.startPushes(id, 2)

	h.restartOn(run.ID)
	h.clock.advance(startRepush)
	h.svc.Recheck(run.ID)
	phone.expectNone(t, testQuiet)
	h.startPushes(id, 2)
}

func TestUnconfinedStartPushesOnceMoreThirtyMinutesAfterADelayedFirstPush(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	quiet := h.clock.now().UTC().Truncate(time.Minute).Add(-time.Minute)
	prefs, err := h.db.GetNotifyPrefs(h.ctx, h.ada.ID)
	if err != nil {
		t.Fatal(err)
	}
	prefs.QuietStart, prefs.QuietEnd, prefs.QuietTZ = quiet.Format("15:04"), quiet.Add(time.Hour).Format("15:04"), "UTC"
	if err = h.db.PutNotifyPrefs(h.ctx, h.ada.ID, prefs); err != nil {
		t.Fatal(err)
	}
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	id, title := h.heldStart(run)
	phone.expectNone(t, testQuiet)

	h.clock.advance(time.Hour)
	h.svc.Recheck(run.ID)
	phone.startPushed(t, id, title)
	phone.expectNone(t, testQuiet)
	h.startPushes(id, 1)

	h.clock.advance(startRepush - time.Minute)
	h.svc.Recheck(run.ID)
	phone.expectNone(t, testQuiet)

	h.clock.advance(time.Minute)
	h.svc.Recheck(run.ID)
	phone.startPushed(t, id, title)
	phone.expectNone(t, testQuiet)
	h.startPushes(id, 2)
}

// A launch held for its owner is pushed once, as the request to start it.
func TestAHeldLaunchIsPushedOnlyAsItsStartRequest(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	id, title := h.heldStart(run)
	phone.startPushed(t, id, title)
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou,
		domain.SandboxNotStartedReasonPrefix+domain.CarriedOnlyReasonPrefix+" It cannot right now: a repository uses Git LFS.")
	phone.expectNone(t, testQuiet)
}

// TestAHandedOffHeldStartIsPushedAsItsStatusToItsMember: after a hand-off
// the request to start a held session still waits on its tree's owner,
// who is pushed it, and the session's member is pushed its status.
func TestAHandedOffHeldStartIsPushedAsItsStatusToItsMember(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone, bobs := h.subscribe(h.ada), h.subscribe(h.bob)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	id, title := h.heldStart(run)
	phone.startPushed(t, id, title)
	if err := h.db.TransferRun(h.ctx, run.ID, h.bob.ID); err != nil {
		t.Fatal(err)
	}
	moved, err := h.db.GetRun(h.ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	h.status(moved, domain.RunNeedsAttention, domain.ActivityNeedsYou, domain.SandboxNotStartedReasonPrefix+carriedOnlyLFS)
	h.clock.advance(startAskSettle)
	h.svc.Recheck(run.ID)
	bobs.expect(t, notification{Title: "Fix the login form", Body: "Sandbox did not start: " + carriedOnlyLFS, Run: string(run.ID)})
	expectQuiet(t, phone, bobs)
}

const carriedOnlyLFS = domain.CarriedOnlyReasonPrefix + " It cannot right now: a repository uses Git LFS."

// A launch held for its owner whose request to start it comes after its
// status is pushed once, as that request.
func TestAHeldLaunchWhoseRequestFollowsIsPushedOnlyAsItsStartRequest(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, domain.SandboxNotStartedReasonPrefix+carriedOnlyLFS)
	phone.expectNone(t, 2*time.Second)
	id, title := h.heldStart(run)
	phone.startPushed(t, id, title)
	phone.expectNone(t, testQuiet)
}

// A launch held for its owner with no request to start it is pushed as
// its status once startAskSettle passed, once.
func TestAHeldLaunchWithNoStartRequestIsPushedAsItsStatus(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, domain.SandboxNotStartedReasonPrefix+carriedOnlyLFS)
	phone.expectNone(t, testQuiet)
	h.clock.advance(startAskSettle - time.Second)
	h.svc.Recheck(run.ID)
	phone.expectNone(t, testQuiet)

	h.clock.advance(time.Second)
	h.svc.Recheck(run.ID)
	phone.expect(t, notification{Title: "Fix the login form", Body: "Sandbox did not start: " + carriedOnlyLFS, Run: string(run.ID)})
	h.svc.Recheck(run.ID)
	phone.expectNone(t, testQuiet)
}

// A held start whose owner kept it stopped is not pushed as its status,
// and the session still needs them.
func TestAHeldStartKeptStoppedIsNotPushedAsItsStatus(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, domain.SandboxNotStartedReasonPrefix+carriedOnlyLFS)
	id, title := h.heldStart(run)
	phone.startPushed(t, id, title)

	if err := h.db.DecideCarryRequest(h.ctx, id, string(carry.RequestDenied), h.ada.ID, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	h.runs.set(run.ID)
	h.svc.Recheck(run.ID)
	select {
	case got := <-phone.received:
		if !got.Clear {
			t.Fatalf("push = %+v, want the request cleared", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the answered request was not cleared")
	}
	h.clock.advance(startAskSettle)
	h.svc.Recheck(run.ID)
	phone.expectNone(t, testQuiet)
	if row, err := h.db.GetRun(h.ctx, run.ID); err != nil || row.Activity != domain.ActivityNeedsYou {
		t.Fatalf("the session is %+v, %v; want it needing you", row, err)
	}
}

// A held start whose owner kept it stopped on the request raised before
// that hold, which the hold's retry reused, is not pushed as its status.
func TestAHeldStartKeptStoppedOnAReusedRequestIsNotPushedAsItsStatus(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	held := domain.SandboxNotStartedReasonPrefix + carriedOnlyLFS
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, held)
	id, title := h.heldStart(run)
	phone.startPushed(t, id, title)
	time.Sleep(10 * time.Millisecond)
	if _, err := h.db.HoldRunForOwner(h.ctx, run.ID, domain.RunNeedsAttention, held, domain.ActivityNeedsYou, nil, nil, string(reason.LFS)); err != nil {
		t.Fatal(err)
	}
	h.publish(run, events.RunStatusPayload{To: domain.RunNeedsAttention, Reason: held, Activity: domain.ActivityNeedsYou})
	if again, _ := h.heldStart(run); again != id {
		t.Fatalf("the retry raised %s, want the waiting %s reused", again, id)
	}
	if err := h.db.DecideCarryRequest(h.ctx, id, string(carry.RequestDenied), h.ada.ID, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	h.runs.set(run.ID)
	h.svc.Recheck(run.ID)
	select {
	case got := <-phone.received:
		if !got.Clear {
			t.Fatalf("push = %+v, want the request cleared", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the answered request was not cleared")
	}
	h.clock.advance(startAskSettle)
	h.svc.Recheck(run.ID)
	phone.expectNone(t, testQuiet)
}

// A start held again after a restart is pushed as its status, though the
// session's first hold came before the restart: the restart judges each
// held start by when it began, and the first, from before it, stays told.
func TestAStartHeldAgainAfterARestartIsPushed(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	held := domain.SandboxNotStartedReasonPrefix + carriedOnlyLFS
	hold := func() {
		t.Helper()
		if _, err := h.db.HoldRunForOwner(h.ctx, run.ID, domain.RunNeedsAttention, held, domain.ActivityNeedsYou, nil, nil, string(reason.LFS)); err != nil {
			t.Fatal(err)
		}
		h.publish(run, events.RunStatusPayload{To: domain.RunNeedsAttention, Reason: held, Activity: domain.ActivityNeedsYou})
	}
	hold()
	h.restartOn(run.ID)
	h.clock.advance(startAskSettle)
	h.svc.Recheck(run.ID)
	phone.expectNone(t, testQuiet)

	hold()
	h.clock.advance(startAskSettle)
	h.svc.Recheck(run.ID)
	phone.expect(t, notification{Title: "Fix the login form", Body: "Sandbox did not start: " + carriedOnlyLFS, Run: string(run.ID)})
}

// TestAStartHeldInQuietHoursIsPushedWhenTheyEnd: a start request raised in
// quiet hours goes out as they end, on the service's own wake, not at the
// next repush.
func TestAStartHeldInQuietHoursIsPushedWhenTheyEnd(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	now := h.clock.now().UTC()
	end := now.Truncate(time.Minute).Add(2 * time.Minute)
	h.clock.advance(end.Sub(now) - 1500*time.Millisecond)
	prefs, err := h.db.GetNotifyPrefs(h.ctx, h.ada.ID)
	if err != nil {
		t.Fatal(err)
	}
	prefs.QuietStart, prefs.QuietEnd, prefs.QuietTZ = end.Add(-time.Hour).Format("15:04"), end.Format("15:04"), "UTC"
	if err = h.db.PutNotifyPrefs(h.ctx, h.ada.ID, prefs); err != nil {
		t.Fatal(err)
	}
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	id, title := h.heldStart(run)
	phone.expectNone(t, testQuiet)
	phone.startPushed(t, id, title)
	if at := h.clock.now(); at.Before(end) {
		t.Fatalf("pushed at %s, before quiet hours ended at %s", at, end)
	}
}

// TestAStartRequestPushOpensItOnNeedsYou: the push of a start request, its
// tap and its allow, opens Needs you at that request, where it is answered.
func TestAStartRequestPushOpensItOnNeedsYou(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	id, title := h.heldStart(run)
	phone.startPushed(t, id, title)
	if got, want := phone.url.Load(), "/?page=needs-you&request="+id; got != want {
		t.Fatalf("the push opens %v, want %s", got, want)
	}
}

// A waiting start request shown again to the member who owns its session
// now is pushed to their devices at once, with what waits.
func TestAStartRequestShownToItsNewOwnerIsPushedToThemAtOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone, bobs := h.subscribe(h.ada), h.subscribe(h.bob)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	id, title := h.heldStart(run)
	select {
	case <-phone.received:
	case <-time.After(10 * time.Second):
		t.Fatal("the request was not pushed to its first owner")
	}
	if err := h.db.TransferRun(h.ctx, run.ID, h.bob.ID); err != nil {
		t.Fatal(err)
	}
	moved, err := h.db.GetRun(h.ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	in := carryInput(id, title, h.bob.ID)
	h.runs.set(run.ID, in)
	h.publish(moved, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{in}})
	select {
	case got := <-bobs.received:
		if got.Body != title || got.Answer == nil || got.Answer.Request != id {
			t.Fatalf("push = %+v, want the request %s with %q", got, id, title)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the request was not pushed to the member it waits on now")
	}
}

// keyMember is a member who signs in with an SSH key alone, so a member
// with a tailnet login can absorb them.
func (h *harness) keyMember(name string) *domain.Member {
	h.t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		h.t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		h.t.Fatal(err)
	}
	m := &domain.Member{DisplayName: name, PublicKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err = h.db.CreateMember(h.ctx, m); err != nil {
		h.t.Fatal(err)
	}
	if err = h.db.GrantWorkspace(h.ctx, h.ws.ID, m.ID, ""); err != nil {
		h.t.Fatal(err)
	}
	return m
}

// mergeInto merges absorbed into survivor, as member.merge does.
func (h *harness) mergeInto(survivor, absorbed *domain.Member) {
	h.t.Helper()
	now := h.clock.now()
	if err := h.db.CreateMergeCode(h.ctx, survivor.ID, "code", now, now.Add(time.Minute)); err != nil {
		h.t.Fatal(err)
	}
	plan, err := h.db.PlanMerge(h.ctx, "code", absorbed.ID, "", now)
	if err != nil {
		h.t.Fatal(err)
	}
	pm, err := h.db.ProposeMerge(h.ctx, store.MergeProposal{CodeHash: "code", Proposer: absorbed.ID, Keep: survivor.ID, Digest: plan.Digest,
		Now: now, Expires: now.Add(time.Minute)})
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err = h.db.AcceptMerge(h.ctx, store.MergeAccept{ProposalID: pm.ProposalID, Caller: survivor.ID, Digest: plan.Digest, Now: now}); err != nil {
		h.t.Fatal(err)
	}
}

// TestAStartRequestMovedToAnotherMemberIsPushedToThemAsAFirstPush: a start
// request that a member merge moves to the survivor is pushed to them at
// once and again startRepush later, counted from that push, also across
// restarts, and never a third time.
func TestAStartRequestMovedToAnotherMemberIsPushedToThemAsAFirstPush(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	cy := h.keyMember("Cy")
	phone, bobs := h.subscribe(cy), h.subscribe(h.bob)
	run := h.run(cy, "Fix the login form", domain.LaunchACP)
	id, title := h.heldStart(run)
	phone.startPushed(t, id, title)
	phone.expectNone(t, testQuiet)
	h.startPushes(id, 1)

	h.clock.advance(10 * time.Minute)
	if err := h.db.SetRunSandboxReleased(h.ctx, run.ID, h.clock.now()); err != nil {
		t.Fatal(err)
	}
	h.mergeInto(h.bob, cy)
	moved, err := h.db.GetRun(h.ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	in := carryInput(id, title, h.bob.ID)
	h.runs.set(run.ID, in)
	movedAt := h.clock.now()
	h.publish(moved, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{in}})
	bobs.startPushed(t, id, title)
	bobs.expectNone(t, testQuiet)
	if r := h.startPushes(id, 1); r.FirstPushedAt.Before(movedAt) {
		t.Fatalf("first push of the moved request stored at %v, want at its push to Bob, after %v", r.FirstPushedAt, movedAt)
	}

	h.clock.advance(startRepush - time.Minute)
	h.restartOn(run.ID)
	bobs.expectNone(t, testQuiet)

	h.clock.advance(time.Minute)
	h.svc.Recheck(run.ID)
	bobs.startPushed(t, id, title)
	bobs.expectNone(t, testQuiet)
	h.startPushes(id, 2)

	h.restartOn(run.ID)
	h.clock.advance(startRepush)
	h.svc.Recheck(run.ID)
	bobs.expectNone(t, testQuiet)
	h.startPushes(id, 2)
}
