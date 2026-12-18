package scheduler

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func TestASizeRequestIsAnsweredOnlyByTheMemberItAsks(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchFake(t, "build the app")
	owner := e.member.ID
	const other = domain.MemberID("mem-someone-else")
	op := &store.SizeOp{
		RunID: run.ID, WorkspaceID: run.WorkspaceID, FromSize: "base", FromMemory: 16 << 30, ToSize: "mem-32", ToMemory: 32 << 30,
		ByAgent: true, CreatedAt: e.sched.cfg.Now(),
	}
	if err := e.db.CreateSizeOp(ctx, op); err != nil {
		t.Fatalf("record the operation: %v", err)
	}
	card := sizeCard(op, "", "8 vCPUs, 16 GiB", "8 vCPUs, 32 GiB", sizeStops{terminals: []string{"build, running"}})
	if err := e.sched.askSize(ctx, op, card, []domain.MemberID{owner}); err != nil {
		t.Fatalf("ask: %v", err)
	}
	id := sizeRequestID(op.ID, op.AskRev, owner)
	shown := func() (domain.RunInputRequest, bool) {
		inputs := e.sched.PendingInputs(run.ID)
		i := slices.IndexFunc(inputs, func(in domain.RunInputRequest) bool { return in.ID == id })
		if i < 0 {
			return domain.RunInputRequest{}, false
		}
		return inputs[i], true
	}
	in, ok := shown()
	if !ok || in.SessionID != domain.SizeSessionID || in.Kind != "permission" || in.For != owner ||
		in.Title+"\n"+in.Body != card || in.Title != "This session's agent asks to restart this session's sandbox at another size." {
		t.Fatalf("shown %v as %+v", ok, in)
	}

	if err := e.sched.AnswerSizeRequest(ctx, run.ID, id, other, true); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("another member's answer: %v", err)
	}
	answers, err := e.db.SizeConsents(ctx, op.ID)
	if _, still := shown(); err != nil || len(answers) != 0 || !still {
		t.Fatalf("after a refused answer: answers %v, shown %v, %v", answers, still, err)
	}

	if err = e.sched.AnswerSizeRequest(ctx, run.ID, id, owner, true); err != nil {
		t.Fatalf("its member's answer: %v", err)
	}
	answers, err = e.db.SizeConsents(ctx, op.ID)
	if _, still := shown(); err != nil || len(answers) != 1 || !answers[owner].Allow || still {
		t.Fatalf("after its member allowed: answers %v, shown %v, %v", answers, still, err)
	}
	if err = e.sched.AnswerSizeRequest(ctx, run.ID, id, owner, false); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a second answer: %v", err)
	}

	if _, err = e.db.AdvanceSizeOp(ctx, op.ID, store.SizeOpPending, store.SizeOpDropped, "", e.sched.cfg.Now()); err != nil {
		t.Fatalf("end the operation: %v", err)
	}
	if err = e.sched.ShowSizeRequest(ctx, run.ID, op.ID, op.AskRev, card, owner, op.CreatedAt); err != nil {
		t.Fatalf("show again: %v", err)
	}
	if err = e.sched.AnswerSizeRequest(ctx, run.ID, id, owner, true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("an answer to an ended operation: %v", err)
	}
	if _, still := shown(); still {
		t.Fatal("the request of an ended operation stayed up after its answer was refused")
	}
}

func TestACardThatSaysMoreIsAskedAfresh(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchFake(t, "build the app")
	owner := e.member.ID
	added := &domain.Member{DisplayName: "Bob", Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(ctx, added); err != nil {
		t.Fatalf("add a member: %v", err)
	}
	bob := added.ID
	op := &store.SizeOp{
		RunID: run.ID, WorkspaceID: run.WorkspaceID, FromSize: "base", FromMemory: 16 << 30, ToSize: "mem-32", ToMemory: 32 << 30,
		ByAgent: true, CreatedAt: e.sched.cfg.Now(),
	}
	if err := e.db.CreateSizeOp(ctx, op); err != nil {
		t.Fatalf("record the operation: %v", err)
	}
	card := func(terminals ...string) string {
		return sizeCard(op, "", "8 vCPUs, 16 GiB", "8 vCPUs, 32 GiB", sizeStops{terminals: terminals})
	}
	waiting := func() map[domain.MemberID]string {
		out := map[domain.MemberID]string{}
		for _, in := range e.sched.PendingInputs(run.ID) {
			if in.SessionID == domain.SizeSessionID {
				out[in.For] = in.Body
			}
		}
		return out
	}
	both := []domain.MemberID{bob, owner}
	two := card("build, running", "tab-1, exited")
	_, twoBody, _ := strings.Cut(two, "\n")

	if err := e.sched.askSize(ctx, op, two, both); err != nil {
		t.Fatalf("ask: %v", err)
	}
	first := sizeRequestID(op.ID, op.AskRev, owner)
	if err := e.sched.AnswerSizeRequest(ctx, run.ID, first, owner, true); err != nil {
		t.Fatalf("answer: %v", err)
	}
	if err := e.sched.askSize(ctx, op, card("build, running"), both); err != nil {
		t.Fatalf("ask with less to stop: %v", err)
	}
	answers, err := e.db.SizeConsents(ctx, op.ID)
	if got := waiting(); err != nil || !answers[owner].Allow || len(got) != 1 || got[bob] != twoBody {
		t.Fatalf("a card that says less: answers %v, waiting %v, %v", answers, got, err)
	}

	three := card("build, running", "tab-1, exited", "deploy, running")
	_, threeBody, _ := strings.Cut(three, "\n")
	if err = e.sched.askSize(ctx, op, three, both); err != nil {
		t.Fatalf("ask with more to stop: %v", err)
	}
	answers, err = e.db.SizeConsents(ctx, op.ID)
	if got := waiting(); err != nil || len(answers) != 0 || len(got) != 2 || got[bob] != threeBody || got[owner] != threeBody {
		t.Fatalf("a card that says more: answers %v, waiting %v, %v", answers, got, err)
	}

	if err = e.sched.AnswerSizeRequest(ctx, run.ID, first, owner, true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("an answer to the card shown before: %v", err)
	}
	answers, err = e.db.SizeConsents(ctx, op.ID)
	if got := waiting(); err != nil || len(answers) != 0 || got[owner] != threeBody {
		t.Fatalf("after an answer to the card shown before: answers %v, waiting %v, %v", answers, got, err)
	}

	// The operation asks again while the card shown now is being answered:
	// the store, not the scheduler's list, decides.
	shownNow := sizeRequestID(op.ID, op.AskRev, owner)
	if _, err = e.db.AskSizeOp(ctx, op.ID, three+"\n- one more", e.sched.cfg.Now()); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.AnswerSizeRequest(ctx, run.ID, shownNow, owner, true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("an answer that lost to a new ask: %v", err)
	}
	answers, err = e.db.SizeConsents(ctx, op.ID)
	if _, up := waiting()[owner]; err != nil || len(answers) != 0 || up {
		t.Fatalf("after an answer that lost to a new ask: answers %v, still shown %v, %v", answers, up, err)
	}

	if err = e.sched.HideSizeRequests(ctx, run.ID); err != nil {
		t.Fatalf("take them down: %v", err)
	}
	if got := waiting(); len(got) != 0 {
		t.Fatalf("still waiting after the operation ended: %v", got)
	}
}

func TestANotNowEndsTheSizeChangeAndTakesEveryRequestDown(t *testing.T) {
	c := newCarryEnv(t)
	e := c.testEnv
	ctx := t.Context()
	run, _ := e.launchFake(t, "build the app")
	owner := e.member.ID
	added := &domain.Member{DisplayName: "Bob", Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(ctx, added); err != nil {
		t.Fatalf("add a member: %v", err)
	}
	bob := added.ID
	record := func() *store.SizeOp {
		op := &store.SizeOp{
			RunID: run.ID, WorkspaceID: run.WorkspaceID, FromSize: "base", FromMemory: 16 << 30, ToSize: "mem-32", ToMemory: 32 << 30,
			ByAgent: true, CreatedAt: e.sched.cfg.Now(),
		}
		if err := e.db.CreateSizeOp(ctx, op); err != nil {
			t.Fatalf("record the operation: %v", err)
		}
		return op
	}
	requests := func() int {
		return len(slices.DeleteFunc(e.sched.PendingInputs(run.ID), func(in domain.RunInputRequest) bool { return in.SessionID != domain.SizeSessionID }))
	}
	both := []domain.MemberID{bob, owner}

	op := record()
	card := sizeCard(op, "", "8 vCPUs, 16 GiB", "8 vCPUs, 32 GiB", sizeStops{})
	if state, err := e.sched.settleSizeAsk(ctx, op, card, nil); err != nil || state != sizeConsentReady || requests() != 0 {
		t.Fatalf("nobody to ask: %v, %v, %d requests", state, err, requests())
	}
	if state, err := e.sched.settleSizeAsk(ctx, op, card, both); err != nil || state != sizeConsentWaiting || requests() != 2 {
		t.Fatalf("asked: %v, %v, %d requests", state, err, requests())
	}
	for _, member := range both {
		if err := e.sched.AnswerSizeRequest(ctx, run.ID, sizeRequestID(op.ID, op.AskRev, member), member, true); err != nil {
			t.Fatalf("%s allows: %v", member, err)
		}
	}
	if state, err := e.sched.settleSizeAsk(ctx, op, card, both); err != nil || state != sizeConsentReady || requests() != 0 {
		t.Fatalf("both allowed: %v, %v, %d requests", state, err, requests())
	}
	if _, err := e.db.AdvanceSizeOp(ctx, op.ID, store.SizeOpPending, store.SizeOpDropped, "", e.sched.cfg.Now()); err != nil {
		t.Fatal(err)
	}

	op = record()
	if state, err := e.sched.settleSizeAsk(ctx, op, card, both); err != nil || state != sizeConsentWaiting {
		t.Fatalf("asked again: %v, %v", state, err)
	}
	if err := e.sched.AnswerSizeRequest(ctx, run.ID, sizeRequestID(op.ID, op.AskRev, bob), bob, false); err != nil {
		t.Fatalf("not now: %v", err)
	}
	if state, err := e.sched.settleSizeAsk(ctx, op, card, both); err != nil || state != sizeConsentDeferred || requests() != 0 {
		t.Fatalf("after a not now: %v, %v, %d requests", state, err, requests())
	}
	if _, err := e.db.OpenSizeOp(ctx, run.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the operation after a not now: %v", err)
	}
	now := e.sched.cfg.Now()
	recent, err := e.db.SizeOpsSince(ctx, run.ID, now.Add(-time.Hour))
	if err != nil || len(recent) != 2 || recent[1].DeferredUntil == nil || recent[1].DeferredUntil.Sub(now) < sizeAskDefers-time.Minute {
		t.Fatalf("the recorded deadline: %+v, %v", recent, err)
	}
	until := *recent[1].DeferredUntil
	notices := c.notices.noticesOf(run.ID)
	if len(notices) != 1 || !strings.Contains(notices[0], "Not allowed for now") || !strings.Contains(notices[0], until.UTC().Format(time.RFC3339)) {
		t.Fatalf("mail to the agent: %q", notices)
	}
	if untold, err := e.db.UntoldDeferredSizeOps(ctx); err != nil || len(untold) != 0 {
		t.Fatalf("untold after the mail: %v, %v", untold, err)
	}

	// The deadline is read from the store, as after a restart.
	ask := sizeAsk{now: now.Add(10 * time.Minute), sizes: testSizes, current: "base", want: "mem-32", byAgent: true, agentLine: "mem-32", free: 64 << 30, recent: recent}
	if got, err := judgeSize(ask); err != nil || got.Outcome != SizeTooSoon || !got.Until.Equal(until) {
		t.Fatalf("an agent's ask inside the deadline: %+v, %v", got, err)
	}
	ask.now = until
	if got, err := judgeSize(ask); err != nil || got.Outcome != SizeAccepted {
		t.Fatalf("an agent's ask at the deadline: %+v, %v", got, err)
	}
}

func TestADeferralItsAgentWasNotToldIsToldLater(t *testing.T) {
	c := newCarryEnv(t)
	e := c.testEnv
	ctx := t.Context()
	run, _ := e.launchFake(t, "build the app")
	now := e.sched.cfg.Now()
	op := &store.SizeOp{
		RunID: run.ID, WorkspaceID: run.WorkspaceID, FromSize: "base", FromMemory: 16 << 30, ToSize: "mem-32", ToMemory: 32 << 30,
		ByAgent: true, CreatedAt: now,
	}
	if err := e.db.CreateSizeOp(ctx, op); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.DeferSizeOp(ctx, op.ID, "not allowed for now", now.Add(sizeAskDefers), now); err != nil {
		t.Fatal(err)
	}
	e.sched.retellSizeDeferrals(ctx)
	e.sched.retellSizeDeferrals(ctx)
	if notices := c.notices.noticesOf(run.ID); len(notices) != 1 || !strings.Contains(notices[0], "keeps base") {
		t.Fatalf("mail to the agent: %q", notices)
	}
}
