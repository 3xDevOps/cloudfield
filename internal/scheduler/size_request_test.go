package scheduler

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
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
		in.Title+"\n"+in.Body != card || in.Title != "Restart this session to change its size?" {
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

func TestSizeCardGrew(t *testing.T) {
	t.Parallel()
	op := &store.SizeOp{FromSize: "base", ToSize: "mem-32", ByAgent: true}
	card := func(stops sizeStops) string {
		return sizeCard(op, "", "8 vCPUs, 16 GiB", "8 vCPUs, 32 GiB", stops)
	}
	shown := card(sizeStops{
		terminals: []string{"build, running", "test, exited"}, connections: []string{"SSH connection"},
		cards: 10, prompts: 2,
	})
	for _, tc := range []struct {
		name string
		now  sizeStops
		grew bool
	}{
		{"terminal exited", sizeStops{terminals: []string{"build, exited"}}, false},
		{"terminal running again", sizeStops{terminals: []string{"test, running"}}, true},
		{"different terminal", sizeStops{terminals: []string{"deploy, exited"}}, true},
		{"fewer cards", sizeStops{cards: 9}, false},
		{"more cards", sizeStops{cards: 11}, true},
		{"fewer prompts", sizeStops{prompts: 1}, false},
		{"more prompts", sizeStops{prompts: 3}, true},
		{"second connection", sizeStops{connections: []string{"SSH connection", "SSH connection"}}, true},
	} {
		if got := sizeCardGrew(shown, card(tc.now)); got != tc.grew {
			t.Errorf("%s: sizeCardGrew = %t, want %t", tc.name, got, tc.grew)
		}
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
	card := func(stops sizeStops) string {
		return sizeCard(op, "", "8 vCPUs, 16 GiB", "8 vCPUs, 32 GiB", stops)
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
	two := card(sizeStops{terminals: []string{"build, running", "tab-1, exited"}, cards: 2, prompts: 2})
	_, twoBody, _ := strings.Cut(two, "\n")

	if err := e.sched.askSize(ctx, op, two, both); err != nil {
		t.Fatalf("ask: %v", err)
	}
	first := sizeRequestID(op.ID, op.AskRev, owner)
	if err := e.sched.AnswerSizeRequest(ctx, run.ID, first, owner, true); err != nil {
		t.Fatalf("answer: %v", err)
	}
	less := card(sizeStops{terminals: []string{"build, exited"}, cards: 1, prompts: 1})
	if err := e.sched.askSize(ctx, op, less, both); err != nil {
		t.Fatalf("ask with less to stop: %v", err)
	}
	answers, err := e.db.SizeConsents(ctx, op.ID)
	if got := waiting(); err != nil || !answers[owner].Allow || len(got) != 1 || got[bob] != twoBody {
		t.Fatalf("a card that says less: answers %v, waiting %v, %v", answers, got, err)
	}

	three := card(sizeStops{terminals: []string{"build, running", "tab-1, exited", "deploy, running"}})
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
	if state, err := e.sched.settleSizeAsk(ctx, op, card, nil); err != nil || state != sizeConsentWaiting || requests() != 0 {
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
	twoPrompts := sizeCard(op, "", "8 vCPUs, 16 GiB", "8 vCPUs, 32 GiB", sizeStops{prompts: 2})
	if state, err := e.sched.settleSizeAsk(ctx, op, twoPrompts, both); err != nil || state != sizeConsentWaiting {
		t.Fatalf("asked again: %v, %v", state, err)
	}
	if err := e.sched.AnswerSizeRequest(ctx, run.ID, sizeRequestID(op.ID, op.AskRev, bob), bob, false); err != nil {
		t.Fatalf("not now: %v", err)
	}
	onePrompt := sizeCard(op, "", "8 vCPUs, 16 GiB", "8 vCPUs, 32 GiB", sizeStops{prompts: 1})
	if state, err := e.sched.settleSizeAsk(ctx, op, onePrompt, both); err != nil || state != sizeConsentDeferred || requests() != 0 {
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
	ask := sizeAsk{now: now.Add(10 * time.Minute), sizes: testSizes, current: "base", want: "mem-32", byAgent: true, free: 64 << 30, recent: recent}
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

func TestSizeOwnerRequestWaitsForApproval(t *testing.T) {
	t.Parallel()
	e, sr, _ := sizeEnv(t, sleepsAtOnce)
	ctx := t.Context()
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	owner := e.member.ID
	got, err := e.sched.SetRunSize(ctx, run, owner, "mem-4", "compile the tests")
	if err != nil || got.Outcome != SizeAccepted {
		t.Fatalf("request %v, %v", got, err)
	}
	var request domain.RunInputRequest
	waitFor(t, "request for the owner who asked", func() bool {
		for _, in := range e.sched.PendingInputs(run) {
			if in.SessionID == domain.SizeSessionID && in.For == owner {
				request = in
				return true
			}
		}
		return false
	})
	if request.Title != "Restart this session to change its size?" ||
		!strings.HasPrefix(request.Body, "Running commands will stop. Your files and conversation will stay.") ||
		!strings.Contains(request.Body, `"compile the tests"`) {
		t.Fatalf("size request %+v", request)
	}
	op, err := e.db.OpenSizeOp(ctx, run)
	if err != nil || op.State != store.SizeOpPending || op.AskedBy != owner {
		t.Fatalf("pending operation %v, %v", op, err)
	}
	answers, err := e.db.SizeConsents(ctx, op.ID)
	if err != nil || len(answers) != 0 {
		t.Fatalf("the request counted as approval %v, %v", answers, err)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	hold := entry.releaseHoldLocked()
	e.sched.mu.Unlock()
	if hold == "" || !errors.Is(e.sched.sleepLive(ctx, entry), errStayAwake) {
		t.Fatal("an idle sleep or timed release could take the session while a request waits")
	}
	if err = e.sched.AnswerSizeRequest(ctx, run, request.ID, owner, false); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.AnswerSizeRequest(ctx, run, request.ID, owner, true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a retry changed the answer: %v", err)
	}
	if op = e.waitSizeOp(t, run); op.State != store.SizeOpDropped || op.DeferredUntil == nil {
		t.Fatalf("operation after Not now %+v", op)
	}
	if limit, _ := sr.MemoryLimit(ctx, cid); limit != sizeBase || len(sr.all()) != 1 {
		t.Fatal("the VM restarted after Not now")
	}
}

func TestSizeNeedsEveryAttachedMember(t *testing.T) {
	t.Parallel()
	e, sr, _ := sizeEnv(t)
	ctx := t.Context()
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	member := &domain.Member{DisplayName: "Viewer", Color: "#3cb44b", Role: domain.RoleViewer}
	if err := e.db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	release, err := e.sched.HoldRunConnection(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	defer e.sched.AttachMember(run, member.ID, 8080)()
	got, err := e.sched.SetRunSize(ctx, run, "", "mem-4", "build")
	if err != nil || got.Outcome != SizeAccepted {
		t.Fatalf("request %v, %v", got, err)
	}
	e.allowSize(t, run)
	var id string
	waitFor(t, "the forward's owner", func() bool {
		for _, input := range e.sched.PendingInputs(run) {
			if input.SessionID == domain.SizeSessionID && input.For == member.ID && strings.Contains(input.Body, "8080") {
				id = input.ID
				return true
			}
		}
		return false
	})
	if err = e.sched.AnswerSizeRequest(ctx, run, id, e.member.ID, true); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("owner answered for another member: %v", err)
	}
	op, err := e.db.OpenSizeOp(ctx, run)
	if err != nil || op.State != store.SizeOpPending {
		t.Fatalf("owner approval sufficed: %v, %v", op, err)
	}
	if err = e.sched.AnswerSizeRequest(ctx, run, id, member.ID, true); err != nil {
		t.Fatal(err)
	}
	if op := e.waitSizeOp(t, run); op.State != store.SizeOpDone {
		t.Fatalf("all allowed: %v", op)
	}
}

func TestSizeApprovalsFollowSessionChanges(t *testing.T) {
	t.Parallel()
	e, sr, _ := sizeEnv(t, func(c *Config) { c.Store = c.Store.(storetest.Unscoped).DB })
	ctx := t.Context()
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	member := newSteerer(t, e, "Lin", "", "")
	if err := e.db.GrantWorkspace(ctx, e.ws.ID, member.ID, ""); err != nil {
		t.Fatal(err)
	}
	lock := e.sched.lockForShell(run)
	lock.Lock()
	set, err := e.sched.loadRunTerminalsLocked(ctx, run)
	if err == nil {
		set.ContainerID = cid
		set.Terminals["build"] = &runTerminal{ID: "build", Incarnation: "build-1", State: runtime.ExecState{Running: true}}
	}
	lock.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	e.sched.NoteShellInput(run, "build", member.ID)
	got, err := e.sched.SetRunSize(ctx, run, "", "mem-4", "build")
	if err != nil || got.Outcome != SizeAccepted {
		t.Fatalf("request %v, %v", got, err)
	}
	card := func(id domain.MemberID) string {
		for _, in := range e.sched.PendingInputs(run) {
			if in.SessionID == domain.SizeSessionID && in.For == id && strings.Contains(in.Body, "Terminal build, running") {
				return in.ID
			}
		}
		return ""
	}
	waitFor(t, "both size cards", func() bool { return card(member.ID) != "" && card(e.member.ID) != "" })
	ownerCard, otherCard := card(e.member.ID), card(member.ID)
	if err := e.db.SetRunProtected(ctx, run, true); err != nil {
		t.Fatal(err)
	}
	check := func(both bool) {
		t.Helper()
		f, err := e.sched.readSizeFacts(ctx, run, "", "mem-4")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(f.asked, e.member.ID) || slices.Contains(f.asked, member.ID) != both {
			t.Fatalf("asked %v, want both %t", f.asked, both)
		}
	}
	check(false)
	waitFor(t, "the owner's card alone", func() bool { return card(member.ID) == "" && card(e.member.ID) == ownerCard })
	if err := e.sched.AnswerSizeRequest(ctx, run, otherCard, member.ID, true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("answer to an old card: %v", err)
	}
	detach := e.sched.AttachMember(run, member.ID, 8080)
	check(true)
	detach()
	if err := e.db.SetRunProtected(ctx, run, false); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := e.db.RevokeWorkspaceGrant(ctx, e.ws.ID, member.ID, ""); err != nil {
		t.Fatal(err)
	}
	check(false)
	e.allowSize(t, run)
	if op := e.waitSizeOp(t, run); op.State != store.SizeOpDone {
		t.Fatalf("after approval: %v", op)
	}
}

func TestSizeRefusesTerminalWait(t *testing.T) {
	t.Parallel()
	waits := &fakeWaits{}
	e, sr, _ := sizeEnv(t, func(c *Config) { c.WaitConditions = waits })
	run := e.runOf(t, e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30))
	waits.set(nil, waitingOnTerminal(time.Now()))
	got, err := e.sched.SetRunSize(t.Context(), run, "", "mem-4", "compile")
	if err != nil || got.Outcome != SizeRunning || len(e.sizeOps(t, run)) != 0 {
		t.Fatalf("pending terminal exit: %v, %v", got, err)
	}
}

func TestSizeDisabledHasNoAttachmentsOrRequests(t *testing.T) {
	t.Parallel()
	e, _ := newMemoryEnv(t)
	ctx := t.Context()
	e.sched.AttachMember("run", "member", 0)()
	e.sched.NoteShellInput("run", "tab", "member")
	_, err := e.sched.SetRunSize(ctx, "run", "member", "mem-4", "compile")
	if !errors.Is(err, errNoSizes) || e.sched.ties.runs != nil || e.sched.recordsSizes() {
		t.Fatalf("disabled: %v, %v", err, e.sched.ties.runs)
	}
}

func TestSizeCountsSSHExecutionsAndForwardHolds(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"SSH", "forward"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, sr, _ := sizeEnv(t)
			ctx := t.Context()
			run := e.runOf(t, e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30))
			member := control.Principal{Kind: control.PrincipalMember, MemberID: e.member.ID}
			check := func(conns, tracked int) {
				t.Helper()
				e.sched.mu.Lock()
				holds := e.sched.runs[run].conns
				e.sched.mu.Unlock()
				attached, lines, got, err := e.sched.sizeAttachments(run)
				if err != nil || holds != conns || got != tracked {
					t.Fatalf("holds %d, tracked %d, want %d and %d: %v", holds, got, conns, tracked, err)
				}
				if tracked == 0 {
					if len(attached) != 0 || len(lines) != 0 {
						t.Fatalf("unexpected attachments %v, %v", attached, lines)
					}
				} else if len(attached) != 1 || attached[0].member != member.MemberID || !slices.Equal(lines, []string{"SSH connection"}) {
					t.Fatalf("attachments %v, %v", attached, lines)
				}
			}
			holds := 0
			if name == "forward" {
				release, err := e.sched.HoldRunConnection(ctx, run)
				if err != nil {
					t.Fatal(err)
				}
				defer release()
				check(1, 0)
				defer e.sched.AttachMember(run, member.MemberID, 0)()
				holds++
			}
			exec, err := e.sched.StartRunExec(ctx, run, member, RunExec{Argv: []string{"cat"}}, func() error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _, _ = exec.Stop(ctx, 0) }()
			check(holds+1, holds+1)
			got, err := e.sched.SetRunSize(ctx, run, "", "mem-4", "build")
			if err != nil || got.Outcome != SizeAccepted {
				t.Fatalf("request %v, %v", got, err)
			}
			e.allowSize(t, run)
			if op := e.waitSizeOp(t, run); op.State != store.SizeOpDone {
				t.Fatalf("approved with a connection open: %v", op)
			}
			if _, err := exec.Stop(ctx, 0); err != nil {
				t.Fatal(err)
			}
			if err := exec.Detach(); err != nil {
				t.Fatal(err)
			}
			check(holds, holds)
		})
	}
}

func TestSizeRecentShellInputOutlastsTheTab(t *testing.T) {
	t.Parallel()
	const run, member = domain.RunID("run"), domain.MemberID("member")
	now := time.Now()
	pty := newFakePTY()
	s := &Scheduler{cfg: Config{
		PTY: pty, Now: func() time.Time { return now },
		Sizes: []Size{{Name: "mem-4", MemoryBytes: 4 << 30}},
	}}
	key := ptyhost.RunShellSession(run, "tab")
	pty.sessions[key] = &fakePTYSession{}
	s.NoteShellInput(run, "tab", member)
	check := func(want bool) {
		t.Helper()
		attached, _, _, err := s.sizeAttachments(run)
		if err != nil || slices.Contains(sizeAsked(now, "owner", attached), member) != want {
			t.Fatalf("attachments %v, want member asked %t: %v", attached, want, err)
		}
	}
	now = now.Add(sizeInputAttaches)
	check(true)
	s.NoteShellInput(run, "tab", member)
	delete(pty.sessions, key)
	check(true)
	now = now.Add(sizeInputAttaches - time.Nanosecond)
	check(true)
	now = now.Add(time.Nanosecond)
	check(false)
	if len(s.ties.runs[run]) != 0 {
		t.Fatal("the closed shell kept an expired attachment")
	}
}
