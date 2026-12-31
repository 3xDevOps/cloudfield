package scheduler

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/children"
	"github.com/cloudfield-ai/cloudfield/internal/ctxlock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/push"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// heldStart is a subsession held at launch for its owner: its env, the
// CI check whose reason holds it, the carry service that asks the owner,
// its parent, itself and the request it raised.
type heldStart struct {
	e        *testEnv
	ci       *ciReason
	svc      *carry.Service
	confiner *carry.Confiner
	parent   domain.RunID
	child    domain.RunID
	request  carry.Request
}

// heldChild launches a subsession of a carried parent while GitHub Actions
// can write to the repository, with the carry service asking the owner.
func heldChild(t *testing.T) heldStart {
	t.Helper()
	return heldChildAsking(t, func(_ *testEnv, svc *carry.Service) CarryStarts { return svc })
}

// heldChildAsking is heldChild with starts, made of the env and the carry
// service, asking the owner.
func heldChildAsking(t *testing.T, starts func(*testEnv, *carry.Service) CarryStarts) heldStart {
	t.Helper()
	h := launchHeldChild(t, starts)
	waiting, err := h.svc.Waiting(t.Context(), h.child)
	if err != nil {
		t.Fatal(err)
	}
	if len(waiting) != 1 || waiting[0].Kind != carry.RequestStart || waiting[0].Result != string(reason.CIWrite) {
		t.Fatalf("waiting requests %+v, want one to start the session", waiting)
	}
	h.request = waiting[0]
	return h
}

// launchHeldChild is heldChildAsking with no request asserted.
func launchHeldChild(t *testing.T, starts func(*testEnv, *carry.Service) CarryStarts) heldStart {
	t.Helper()
	e := newTestEnv(t, func(cfg *Config) { cfg.Egress = fakeEgress{}; withCarriedFake(cfg) })
	ctx := t.Context()
	ci := &ciReason{}
	svc := carry.NewService(e.db, marksOf{}, nil)
	svc.SetSessions(e.sched.CarrySessions())
	svc.SetStarter(e.sched)
	confiner := carry.NewConfiner(svc, e.db, noLFS{}, noForge{}, ci)
	e.sched.SetConfiner(confiner)
	e.sched.SetCarryStarts(starts(e, svc))
	parent, _ := e.launchFake(t, "parent")
	if err := confiner.Record(ctx, parent.ID, carry.Confinement{Confined: true, Sandbox: "sbx-parent"}); err != nil {
		t.Fatal(err)
	}
	ci.set(reason.CIWrite)
	reserved, _, err := e.db.ReserveChild(ctx, &domain.ChildReservation{
		ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID), WorkspaceID: e.ws.ID,
		OwnerID: e.member.ID, AccountID: e.member.ID, Harness: carriedFake, Mode: domain.LaunchTUI,
		Purpose: "say pong", Task: "say pong", IdempotencyKey: "k", RequestHash: "h",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", carriedFake, domain.LaunchTUI, domain.LaunchOptions{
		ReservedRunID: reserved.RunID,
		Created: func(run domain.RunID) {
			if stateErr := e.db.SetChildState(ctx, run, domain.ChildStarted, "", domain.ChildQueued, domain.ChildLaunching); stateErr != nil {
				t.Error(stateErr)
			}
		},
	}); err != nil {
		t.Fatalf("child launch = %v, want the session held open", err)
	}
	return heldStart{e: e, ci: ci, svc: svc, confiner: confiner, parent: parent.ID, child: reserved.RunID}
}

func TestUnconfinedStartShowsItsWait(t *testing.T) {
	t.Parallel()
	h := heldChild(t)
	e, child, request := h.e, h.child, h.request
	first, readErr := e.db.GetRun(t.Context(), child)
	if readErr != nil || first.HeldForOwnerAt == nil {
		t.Fatalf("the session is %+v, %v; want it held for its owner", first, readErr)
	}
	held := *first.HeldForOwnerAt
	shows := func(s *Scheduler) {
		t.Helper()
		for in, since := range s.InputOpened(child) {
			if in.ID == request.ID {
				if in.SessionID != domain.CarrySessionID || in.For != e.member.ID || !since.Equal(held) {
					t.Fatalf("the request shows as %+v waiting since %s, want it for the owner since the session was held, %s", in, since, held)
				}
				return
			}
		}
		t.Fatalf("the session shows %v, want the request %s", s.InputOpened(child), request.ID)
	}
	shows(e.sched)

	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	next := e.newScheduler(t, e.rt, newFakePTY())
	if err := next.recoverRuns(t.Context()); err != nil {
		t.Fatal(err)
	}
	svc := carry.NewService(e.db, marksOf{}, nil)
	svc.SetSessions(next.CarrySessions())
	if err := svc.ShowWaiting(t.Context()); err != nil {
		t.Fatal(err)
	}
	shows(next)
	if row, err := e.db.GetRun(t.Context(), child); err != nil || row.Status != domain.RunNeedsAttention || row.Activity != domain.ActivityNeedsYou {
		t.Fatalf("after the restart the session is %+v, %v; want it needing you", row, err)
	}
}

type noChildGit struct{}

func (noChildGit) PublishRunBranch(context.Context, domain.RunID) (string, error) { return "", nil }
func (noChildGit) PublishKeptBranch(context.Context, domain.RunID) error          { return nil }
func (noChildGit) FetchRunBranch(context.Context, domain.WorkspaceID, string, domain.RunID, string) (string, error) {
	return "", nil
}

func (noChildGit) FetchCaptured(context.Context, domain.WorkspaceID, artifact.Receipt, domain.RunID, string) (string, error) {
	return "", errors.New("unexpected fetch of a captured checkout")
}

func TestUnconfinedStartShowsOnTheRowAndTheParent(t *testing.T) {
	t.Parallel()
	h := heldChild(t)
	e, parent, child, request := h.e, h.parent, h.child, h.request
	ctx := t.Context()
	row, err := e.db.GetRun(ctx, child)
	if err != nil {
		t.Fatal(err)
	}
	refusal := (&carry.HeldError{Reason: reason.CIWrite, Parent: true}).Error()
	if said := push.AttentionBody(row); row.Status != domain.RunNeedsAttention || row.Activity != domain.ActivityNeedsYou || said != "Sandbox did not start: "+refusal {
		t.Fatalf("the session's row: status %s, activity %s, shown %q; want it needing you with the refusal", row.Status, row.Activity, said)
	}
	inputs, held := e.sched.InputState(child)
	if held || len(inputs) != 1 || inputs[0].ID != request.ID {
		t.Fatalf("the session's requests %+v (held %v), want the request %s", inputs, held, request.ID)
	}

	kids, err := children.New(children.Config{
		Store: e.db, Runs: e.sched, Git: noChildGit{}, AuthorizationMu: &ctxlock.Mutex{},
		Authorize: func(context.Context, store.Store, domain.MemberID, string, []domain.WorkspaceID) (domain.MemberID, error) {
			return e.member.ID, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	listed, err := kids.Children(ctx, parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Children) != 1 || listed.Children[0].RunID != string(child) || listed.Children[0].State != protocol.ChildNeedsYou {
		t.Fatalf("the parent's subsessions %+v, want %s needing you", listed.Children, child)
	}
}

func TestUnconfinedStartAllowedAtLaunchGetsItsTask(t *testing.T) {
	t.Parallel()
	h := heldChild(t)
	e, child, request := h.e, h.child, h.request
	ctx := t.Context()
	if err := e.db.DecideCarryRequest(ctx, request.ID, string(carry.RequestAllowed), e.member.ID, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.StartAgain(ctx, child); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the allowed start's sandbox", func() bool { return e.rt.byName(string(child)) != nil })
	command := strings.Join(e.rt.byName(string(child)).spec.Command, " ")
	if !strings.Contains(command, "fake-agent") || !strings.Contains(command, "say pong") {
		t.Fatalf("the allowed start runs %q, want the agent started on its task", command)
	}
	if got := e.sched.confinementOf(child); got.Confined || got.Reason != reason.CIWrite {
		t.Fatalf("confinement %+v, want an ordinary session for %s", got, reason.CIWrite)
	}
	waitFor(t, "the session recorded started", func() bool {
		row, err := e.db.GetRun(ctx, child)
		return err == nil && row.StartedAt != nil
	})
}

// An ordinary launch, with no confinement decision or with nothing marked,
// starts as it always did: it is never held for its owner.
func TestAnOrdinaryLaunchIsNeverHeld(t *testing.T) {
	t.Parallel()
	for name, wire := range map[string]func(*testEnv) *carry.Service{
		"no confinement decision": func(*testEnv) *carry.Service { return nil },
		"nothing marked": func(e *testEnv) *carry.Service {
			svc := carry.NewService(e.db, marksOf{}, nil)
			svc.SetSessions(e.sched.CarrySessions())
			e.sched.SetConfiner(carry.NewConfiner(svc, e.db, noLFS{}, noForge{}, &ciReason{why: reason.CIWrite}))
			e.sched.SetCarryStarts(svc)
			return svc
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, func(cfg *Config) { cfg.Egress = fakeEgress{} })
			svc := wire(e)
			sub := e.subscribe(t)
			run, _ := e.launchFake(t, "fix it")
			row, err := e.db.GetRun(t.Context(), run.ID)
			if err != nil || row.Status != domain.RunRunning || row.StartedAt == nil {
				t.Fatalf("the launch is %+v, %v; want it running and started", row, err)
			}
			trail := e.statusTrail(t, sub, run.ID, func(trail []events.RunStatusPayload) bool {
				return slices.ContainsFunc(trail, func(p events.RunStatusPayload) bool {
					return p.From == domain.RunProvisioning && p.To == domain.RunRunning
				})
			})
			for _, p := range trail {
				if p.From == domain.RunProvisioning && p.To == domain.RunNeedsAttention {
					t.Fatalf("the launch went from provisioning to needing attention: %+v", p)
				}
			}
			if svc == nil {
				return
			}
			if waiting, err := svc.Waiting(t.Context(), run.ID); err != nil || len(waiting) != 0 {
				t.Fatalf("waiting requests %+v, %v; want none", waiting, err)
			}
		})
	}

	// With no confinement decision, as with assistant-carry-answers off, a
	// start of a session never held for its owner reads nothing carried.
	t.Run("no carry read", func(t *testing.T) {
		t.Parallel()
		var counted *carryCounted
		e := newTestEnv(t, func(cfg *Config) {
			counted = &carryCounted{Unscoped: cfg.Store.(storetest.Unscoped)}
			cfg.Store = counted
		})
		ctx := t.Context()
		svc := carry.NewService(counted, marksOf{}, nil)
		svc.SetSessions(e.sched.CarrySessions())
		svc.SetStarter(e.sched)
		e.sched.SetCarryStarts(svc)
		noReads := func(after string) {
			t.Helper()
			if calls := counted.called(); len(calls) != 0 {
				t.Fatalf("after %s the store was called for %v, want no carry read", after, calls)
			}
		}

		e.launchFake(t, "fix it")
		noReads("an ordinary launch")

		e.rt.mu.Lock()
		e.rt.createErr = errors.New("no such image")
		e.rt.mu.Unlock()
		var launched domain.RunID
		if _, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchTUI, domain.LaunchOptions{
			Created: func(run domain.RunID) { launched = run },
		}); err == nil {
			t.Fatal("the launch succeeded despite the runtime failure")
		}
		e.waitStoreStatus(t, launched, domain.RunFailed)
		noReads("a failed ordinary launch")

		e.rt.mu.Lock()
		e.rt.createErr = nil
		e.rt.mu.Unlock()
		if _, err := e.sched.Relaunch(ctx, launched, e.member.ID); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the reopened session's sandbox", func() bool { return e.rt.byName(string(launched)) != nil })
		noReads("its reopen")
	})
}

// askedWhen records the status of each session as its owner is asked to
// start it.
type askedWhen struct {
	CarryStarts
	db       *store.DB
	mu       sync.Mutex
	statuses []domain.RunStatus
}

func (a *askedWhen) RequestStart(ctx context.Context, run domain.Run, why reason.Reason) (string, error) {
	row, err := a.db.GetRun(ctx, run.ID)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	a.statuses = append(a.statuses, row.Status)
	a.mu.Unlock()
	return a.CarryStarts.RequestStart(ctx, run, why)
}

// TestHeldLaunchAsksItsOwnerOnceHeld holds that a launch held for its
// owner asks them only once it is held: an answer finds the session
// needing them, never still provisioning.
func TestHeldLaunchAsksItsOwnerOnceHeld(t *testing.T) {
	t.Parallel()
	var asked *askedWhen
	heldChildAsking(t, func(e *testEnv, svc *carry.Service) CarryStarts {
		asked = &askedWhen{CarryStarts: svc, db: e.db}
		return asked
	})
	asked.mu.Lock()
	defer asked.mu.Unlock()
	if !slices.Equal(asked.statuses, []domain.RunStatus{domain.RunNeedsAttention}) {
		t.Fatalf("the owner was asked while the session was %v, want once while it needs them", asked.statuses)
	}
}

// takeHeld holds the first TakeStart once it has read the allowance,
// until release closes.
type takeHeld struct {
	CarryStarts
	once    sync.Once
	taken   chan struct{}
	release chan struct{}
}

func (h *takeHeld) TakeStart(ctx context.Context, run domain.RunID) (bool, error) {
	allowed, err := h.CarryStarts.TakeStart(ctx, run)
	h.once.Do(func() {
		close(h.taken)
		<-h.release
	})
	return allowed, err
}

// startsOnItsTask waits for run's sandbox and checks that it runs the agent
// on its task and that the session is recorded started.
func startsOnItsTask(t *testing.T, e *testEnv, run domain.RunID) {
	t.Helper()
	waitFor(t, "the session's sandbox", func() bool { return e.rt.byName(string(run)) != nil })
	command := strings.Join(e.rt.byName(string(run)).spec.Command, " ")
	if !strings.Contains(command, "fake-agent") || !strings.Contains(command, "say pong") {
		t.Fatalf("the session runs %q, want the agent started on its task", command)
	}
	waitFor(t, "the session recorded started", func() bool {
		row, err := e.db.GetRun(t.Context(), run)
		return err == nil && row.StartedAt != nil
	})
}

// TestAHeldStartIsAnsweredWhileItWaitsForRoom holds that a held session a
// Resume left waiting for room keeps its owner's request, and that the start
// they allow meanwhile is taken once there is room, with no second request.
func TestAHeldStartIsAnsweredWhileItWaitsForRoom(t *testing.T) {
	t.Parallel()
	for name, allow := range map[string]bool{"allowed": true, "kept stopped": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := heldChild(t)
			h.e.sched.UseCoordination(&noticeCoordinator{fakeCoordinator: &fakeCoordinator{root: t.TempDir()}, notices: map[domain.RunID][]string{}}, t.TempDir())
			ctx := t.Context()
			var free atomic.Uint64
			setFreeBytes(h.e, &free)
			if err := h.e.sched.Resume(ctx, h.child, h.e.member.ID); !IsCapacityRefusal(err) || !h.e.sched.returnWaits(h.child) {
				t.Fatalf("Resume with no room = %v, waits %t; want it refused for room and waiting", err, h.e.sched.returnWaits(h.child))
			}
			if _, err := h.svc.Decide(ctx, h.child, h.request.ID, allow, carry.Caller{Member: h.e.member.ID, Person: true, Device: "dev-laptop"}); err != nil {
				t.Fatalf("the owner's answer while the session waits for room: %v", err)
			}
			if !allow {
				return
			}
			free.Store(100 << 30)
			waitFor(t, "the allowed start once there is room", func() bool {
				return h.e.sched.WakeRun(ctx, h.child, "") == nil && h.e.sched.Sandbox(h.child).State == protocol.SandboxAwake
			})
			if waiting, err := h.svc.Waiting(ctx, h.child); err != nil || len(waiting) != 0 {
				t.Fatalf("requests after the allowed start = %+v, %v; want none", waiting, err)
			}
		})
	}
}

// TestStartAllowedDuringAHeldBuildStarts holds that a start the owner
// allows while a build of the session is being held runs once that build
// ends, as an ordinary session on its task.
func TestStartAllowedDuringAHeldBuildStarts(t *testing.T) {
	t.Parallel()
	h := heldChild(t)
	e, ctx := h.e, t.Context()
	take := &takeHeld{CarryStarts: h.svc, taken: make(chan struct{}), release: make(chan struct{})}
	e.sched.SetCarryStarts(take)
	if err := e.sched.StartAgain(ctx, h.child); err != nil {
		t.Fatal(err)
	}
	<-take.taken
	if err := e.db.DecideCarryRequest(ctx, h.request.ID, string(carry.RequestAllowed), e.member.ID, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.StartAgain(ctx, h.child); err != nil {
		t.Fatal(err)
	}
	close(take.release)
	startsOnItsTask(t, e, h.child)
	if got := e.sched.confinementOf(h.child); got.Confined || got.Reason != reason.CIWrite {
		t.Fatalf("confinement %+v, want an ordinary session for %s", got, reason.CIWrite)
	}
	if waiting, err := h.svc.Waiting(ctx, h.child); err != nil || len(waiting) != 0 {
		t.Fatalf("waiting requests %+v, %v; want none once the session started", waiting, err)
	}
}

// retryAsked is takeHeld that also signals asked each time the retry asks
// the owner to start the session.
type retryAsked struct {
	*takeHeld
	asked chan struct{}
}

func (r retryAsked) RequestStart(ctx context.Context, run domain.Run, why reason.Reason) (string, error) {
	id, err := r.CarryStarts.RequestStart(ctx, run, why)
	r.asked <- struct{}{}
	return id, err
}

// TestAStartAllowedDuringAHeldRetryIsTakenAfterARestart holds that an
// allowance the owner gives while a retry of the session is held, whose
// queued start a restart loses, raises no newer request when the retry
// asks again, and that recovery starts the session through the real take
// of that allowance.
func TestAStartAllowedDuringAHeldRetryIsTakenAfterARestart(t *testing.T) {
	t.Parallel()
	h := heldChild(t)
	e, ctx := h.e, t.Context()
	take := retryAsked{takeHeld: &takeHeld{CarryStarts: h.svc, taken: make(chan struct{}), release: make(chan struct{})}, asked: make(chan struct{}, 4)}
	e.sched.SetCarryStarts(take)
	if err := e.sched.StartAgain(ctx, h.child); err != nil {
		t.Fatal(err)
	}
	<-take.taken
	if err := e.db.DecideCarryRequest(ctx, h.request.ID, string(carry.RequestAllowed), e.member.ID, "dev-laptop", time.Now()); err != nil {
		t.Fatal(err)
	}
	// The restart loses every start queued from here on.
	lost := &lostStarts{}
	h.svc.SetStarter(lost)
	close(take.release)
	select {
	case <-take.asked:
	case <-time.After(30 * time.Second):
		t.Fatal("the held retry did not ask the owner again")
	}
	if waiting, err := h.svc.Waiting(ctx, h.child); err != nil || len(waiting) != 0 {
		t.Fatalf("waiting requests %+v, %v; want none over the allowance", waiting, err)
	}
	if lost.count() != 1 {
		t.Fatalf("the retry queued %d starts over the allowance, want one", lost.count())
	}
	h.svc.SetStarter(e.sched)
	row, err := e.db.GetRun(ctx, h.child)
	if err != nil {
		t.Fatal(err)
	}
	if err = h.svc.RequestHeldStart(ctx, *row); err != nil {
		t.Fatal(err)
	}
	startsOnItsTask(t, e, h.child)
	if took, gerr := h.svc.Get(ctx, h.request.ID); gerr != nil || took.State != carry.RequestDone || took.DecidedBy != e.member.ID || took.DecidedDevice != "dev-laptop" {
		t.Fatalf("the allowance = %+v, %v; want the owner's, from their device, taken", took, gerr)
	}
}

// lostStarts counts the starts queued to it and starts nothing, as a
// restart loses the starts queued before it.
type lostStarts struct {
	mu sync.Mutex
	n  int
}

func (l *lostStarts) StartAgain(context.Context, domain.RunID) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.n++
	return nil
}

func (l *lostStarts) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.n
}

// TestAStartAllowedDuringAHeldRetryStartsWithNoRestart holds that a retry
// held while its owner allows the start, which asks again after the
// allowance, starts the session through the real take of that allowance
// with no other start queued.
func TestAStartAllowedDuringAHeldRetryStartsWithNoRestart(t *testing.T) {
	t.Parallel()
	h := heldChild(t)
	e, ctx := h.e, t.Context()
	take := retryAsked{takeHeld: &takeHeld{CarryStarts: h.svc, taken: make(chan struct{}), release: make(chan struct{})}, asked: make(chan struct{}, 4)}
	e.sched.SetCarryStarts(take)
	if err := e.sched.StartAgain(ctx, h.child); err != nil {
		t.Fatal(err)
	}
	<-take.taken
	if err := e.db.DecideCarryRequest(ctx, h.request.ID, string(carry.RequestAllowed), e.member.ID, "dev-laptop", time.Now()); err != nil {
		t.Fatal(err)
	}
	close(take.release)
	startsOnItsTask(t, e, h.child)
	if took, err := h.svc.Get(ctx, h.request.ID); err != nil || took.State != carry.RequestDone {
		t.Fatalf("the allowance = %+v, %v; want it taken", took, err)
	}
	if waiting, err := h.svc.Waiting(ctx, h.child); err != nil || len(waiting) != 0 {
		t.Fatalf("waiting requests %+v, %v; want none", waiting, err)
	}
}

// takeSeen sends what each TakeStart returned on took.
type takeSeen struct {
	CarryStarts
	took chan bool
}

func (s takeSeen) TakeStart(ctx context.Context, run domain.RunID) (bool, error) {
	allowed, err := s.CarryStarts.TakeStart(ctx, run)
	s.took <- allowed
	return allowed, err
}

// TestAnAllowanceANewerStartRequestFollowedIsNeverTaken holds that a Resume
// of a held session takes no allowance its owner gave before a newer start
// request they kept stopped, and the session stays held.
func TestAnAllowanceANewerStartRequestFollowedIsNeverTaken(t *testing.T) {
	t.Parallel()
	h := heldChild(t)
	e, ctx := h.e, t.Context()
	if err := e.db.DecideCarryRequest(ctx, h.request.ID, string(carry.RequestAllowed), e.member.ID, "dev-laptop", time.Now()); err != nil {
		t.Fatal(err)
	}
	newer := store.CarryRequest{RunID: h.child, WorkspaceID: e.ws.ID, Kind: string(carry.RequestStart), Result: string(reason.CIWrite), CreatedAt: time.Now()}
	if err := e.db.CreateCarryRequest(ctx, &newer); err != nil {
		t.Fatal(err)
	}
	if err := e.db.DecideCarryRequest(ctx, newer.ID, string(carry.RequestDenied), e.member.ID, "dev-laptop", time.Now()); err != nil {
		t.Fatal(err)
	}
	seen := takeSeen{CarryStarts: h.svc, took: make(chan bool, 4)}
	e.sched.SetCarryStarts(seen)
	if err := e.sched.StartAgain(ctx, h.child); err != nil {
		t.Fatal(err)
	}
	select {
	case allowed := <-seen.took:
		if allowed {
			t.Fatal("the Resume took the allowance a newer request followed")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the Resume read no allowance")
	}
	if older, err := h.svc.Get(ctx, h.request.ID); err != nil || older.State != carry.RequestAllowed {
		t.Fatalf("the older allowance = %+v, %v; want it left untaken", older, err)
	}
	if e.rt.byName(string(h.child)) != nil {
		t.Fatal("the session's sandbox started")
	}
}

// TestAllowedStartAfterACarriedSandboxResetsTheCheckout holds that the
// ordinary start an owner allowed after a carried sandbox asks the
// checkout step to reset after that sandbox, and notes the reset once.
func TestAllowedStartAfterACarriedSandboxResetsTheCheckout(t *testing.T) {
	t.Parallel()
	h := heldChild(t)
	e, ctx := h.e, t.Context()
	if err := h.confiner.Record(ctx, h.child, carry.Confinement{Confined: true, Sandbox: "sbx-child"}); err != nil {
		t.Fatal(err)
	}
	ran, _, err := h.confiner.Sandbox(ctx, h.child)
	if err != nil {
		t.Fatal(err)
	}
	want := "sbx-child@" + strconv.FormatInt(ran.StartedAt.UnixNano(), 10)
	e.git.mu.Lock()
	e.git.resetRemoved = map[domain.RunID]guest.Reset{h.child: {Removed: []string{"core.fsmonitor"}}}
	e.git.mu.Unlock()
	sub := e.subscribe(t)
	if err = e.db.DecideCarryRequest(ctx, h.request.ID, string(carry.RequestAllowed), e.member.ID, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.StartAgain(ctx, h.child); err != nil {
		t.Fatal(err)
	}
	startsOnItsTask(t, e, h.child)
	e.git.mu.Lock()
	got := e.git.resetAfter
	e.git.mu.Unlock()
	if got != want {
		t.Errorf("the allowed start reset after %q, want %q", got, want)
	}
	const note = "Removed from this session's git settings after its carried sandbox: core.fsmonitor."
	if n := notesHolding(sub, h.child, note); n != 1 {
		t.Errorf("the reset note went out %d times, want once", n)
	}
}

// TestAStartAskedAfterAnAllowedStartFailedShowsItsError holds that the
// start request raised after the ordinary start its owner allowed failed
// shows that start's error, and the request the failed start took keeps it,
// also once a later start goes ahead.
func TestAStartAskedAfterAnAllowedStartFailedShowsItsError(t *testing.T) {
	t.Parallel()
	h := heldChild(t)
	e, ctx := h.e, t.Context()
	first, readErr := e.db.GetRun(ctx, h.child)
	if readErr != nil || first.HeldForOwnerAt == nil {
		t.Fatalf("the session is %+v, %v; want it held for its owner", first, readErr)
	}
	sub := e.subscribe(t)
	e.git.mu.Lock()
	e.git.reopenHook = func(context.Context) error { return errors.New("reset core.fsmonitor: permission denied") }
	e.git.mu.Unlock()
	if err := e.db.DecideCarryRequest(ctx, h.request.ID, string(carry.RequestAllowed), e.member.ID, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.StartAgain(ctx, h.child); err != nil {
		t.Fatal(err)
	}
	const failed = "check out the session's branch: reset core.fsmonitor: permission denied"
	waitFor(t, "the allowed start's failure", func() bool {
		row, err := e.db.GetRun(ctx, h.child)
		return err == nil && strings.HasSuffix(row.Reason, failed)
	})
	if taken, err := e.db.GetCarryRequest(ctx, h.request.ID); err != nil || taken.State != string(carry.RequestFailed) || taken.Failed != failed {
		t.Fatalf("the taken request %+v, %v; want it failed with %q", taken, err, failed)
	}
	trail := e.statusTrail(t, sub, h.child, func(trail []events.RunStatusPayload) bool {
		return slices.ContainsFunc(trail, func(p events.RunStatusPayload) bool { return strings.HasSuffix(p.Reason, failed) })
	})
	for _, p := range trail {
		if strings.HasSuffix(p.Reason, failed) && (p.HeldSince == nil || !p.HeldSince.Equal(*first.HeldForOwnerAt)) {
			t.Fatalf("the failure's event %+v shows the wait from %v, want the hold's start %s", p, p.HeldSince, first.HeldForOwnerAt)
		}
	}
	e.git.mu.Lock()
	e.git.reopenHook = nil
	e.git.mu.Unlock()
	if err := e.sched.StartAgain(ctx, h.child); err != nil {
		t.Fatal(err)
	}
	var asked []carry.Request
	waitFor(t, "the next start request", func() bool {
		var err error
		asked, err = h.svc.Waiting(ctx, h.child)
		return err == nil && len(asked) == 1
	})
	want := "It cannot start as a carried session: " + reason.CIWrite.Words() + ". The start you allowed before failed: " + failed + "."
	if title := carry.RequestTitle(asked[0], "Fix it"); !strings.HasSuffix(title, want) {
		t.Errorf("the next request reads %q, want it to end %q", title, want)
	}
	if err := e.db.DecideCarryRequest(ctx, asked[0].ID, string(carry.RequestAllowed), e.member.ID, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.StartAgain(ctx, h.child); err != nil {
		t.Fatal(err)
	}
	startsOnItsTask(t, e, h.child)
	for id, want := range map[string]struct{ state, failed string }{
		h.request.ID: {string(carry.RequestFailed), failed}, asked[0].ID: {"done", failed},
	} {
		if row, err := e.db.GetCarryRequest(ctx, id); err != nil || row.State != want.state || row.Failed != want.failed {
			t.Errorf("request %s after the start went ahead: %+v, %v; want %s with %q", id, row, err, want.state, want.failed)
		}
	}
}

// TestAHeldStartThatIsStoppedShowsTheStopsTime: the event of a held
// session its owner stops carries no hold time, so the stop's own time
// is the age a person reads.
func TestAHeldStartThatIsStoppedShowsTheStopsTime(t *testing.T) {
	t.Parallel()
	h := heldChild(t)
	e, ctx := h.e, t.Context()
	sub := e.subscribe(t)
	if err := e.sched.Kill(ctx, h.child, e.member.ID); err != nil {
		t.Fatal(err)
	}
	trail := e.statusTrail(t, sub, h.child, func(trail []events.RunStatusPayload) bool {
		return slices.ContainsFunc(trail, func(p events.RunStatusPayload) bool { return p.To.Terminal() })
	})
	for _, p := range trail {
		if p.To.Terminal() && p.HeldSince != nil {
			t.Fatalf("the stop's event %+v shows the wait from the hold, %s", p, p.HeldSince)
		}
	}
}

// TestAnAllowedStartOfASessionThatRanBeforeEndsItsHold: a session that ran
// before, whose new sandbox was held, starts once allowed; the write that
// takes it off the held reason carries no hold time and keeps its start
// time, and a later hold waits from its own start.
func TestAnAllowedStartOfASessionThatRanBeforeEndsItsHold(t *testing.T) {
	t.Parallel()
	h := heldChild(t)
	e, ctx := h.e, t.Context()
	row, err := e.db.GetRun(ctx, h.child)
	if err != nil || row.HeldForOwnerAt == nil {
		t.Fatalf("the held session: %+v, %v", row, err)
	}
	ran := row.HeldForOwnerAt.Add(-time.Hour)
	if _, err = e.db.UpdateRunStatus(ctx, h.child, row.Status, row.Reason, row.Activity, &ran, nil); err != nil {
		t.Fatal(err)
	}
	sub := e.subscribe(t)
	if err = e.db.DecideCarryRequest(ctx, h.request.ID, string(carry.RequestAllowed), e.member.ID, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.StartAgain(ctx, h.child); err != nil {
		t.Fatal(err)
	}
	trail := e.statusTrail(t, sub, h.child, func(trail []events.RunStatusPayload) bool {
		return slices.ContainsFunc(trail, func(p events.RunStatusPayload) bool {
			return !strings.HasPrefix(p.Reason, domain.SandboxNotStartedReasonPrefix)
		})
	})
	for _, p := range trail {
		if !strings.HasPrefix(p.Reason, domain.SandboxNotStartedReasonPrefix) && p.HeldSince != nil {
			t.Fatalf("the started session's event %+v shows the wait from the hold, %s", p, p.HeldSince)
		}
	}
	after, err := e.db.GetRun(ctx, h.child)
	if err != nil {
		t.Fatal(err)
	}
	if after.HeldSince() != nil || after.StartedAt == nil || !after.StartedAt.Equal(ran) && after.Status != domain.RunRunning {
		t.Fatalf("the started session: held since %v, started %v (status %s); want no hold and its first start %s", after.HeldSince(), after.StartedAt, after.Status, ran)
	}
	stamp, err := e.db.HoldRunForOwner(ctx, h.child, domain.RunNeedsAttention, row.Reason, domain.ActivityNeedsYou, nil, nil, "lfs")
	if err != nil {
		t.Fatal(err)
	}
	if stamp.HeldSince == nil || !stamp.HeldSince.After(*row.HeldForOwnerAt) {
		t.Fatalf("the next hold waits since %v, want after the first hold %s", stamp.HeldSince, row.HeldForOwnerAt)
	}
}

// TestHeldLaunchResumedOrdinarilyStartsOnItsTask holds that a resume of a
// session held at launch, once what held it is gone, starts it carried on
// its task, as its launch would have, also after a start the owner allowed
// failed for another reason.
func TestHeldLaunchResumedOrdinarilyStartsOnItsTask(t *testing.T) {
	t.Parallel()
	for name, allowedFailed := range map[string]bool{"held": false, "after an allowed start failed": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := heldChild(t)
			e, ctx := h.e, t.Context()
			if allowedFailed {
				if err := e.db.DecideCarryRequest(ctx, h.request.ID, string(carry.RequestAllowed), e.member.ID, "", time.Now()); err != nil {
					t.Fatal(err)
				}
				e.rt.mu.Lock()
				e.rt.createErr = errors.New("no such image")
				e.rt.mu.Unlock()
				if err := e.sched.StartAgain(ctx, h.child); err != nil {
					t.Fatal(err)
				}
				waitFor(t, "the allowed start's failure", func() bool {
					row, err := e.db.GetRun(ctx, h.child)
					return err == nil && strings.Contains(row.Reason, "no such image") && !domain.CarriedRefusal(row.Reason)
				})
				e.rt.mu.Lock()
				e.rt.createErr = nil
				e.rt.mu.Unlock()
			}
			h.ci.set("")
			if err := e.sched.Resume(ctx, h.child, e.member.ID); err != nil {
				t.Fatal(err)
			}
			startsOnItsTask(t, e, h.child)
			if got := e.sched.confinementOf(h.child); !got.Confined {
				t.Fatalf("confinement %+v, want a carried session", got)
			}
		})
	}
}

// TestCarriedStartWithdrawsHeldStartRequestAndAllowance holds that a start
// request belongs to the held start it was raised for: a start that goes
// ahead carried withdraws it, waiting or allowed, and an answer to one is
// taken only while its session is held.
func TestCarriedStartWithdrawsHeldStartRequestAndAllowance(t *testing.T) {
	t.Parallel()
	owner := func(e *testEnv) carry.Caller { return carry.Caller{Member: e.member.ID, Person: true} }
	for name, allow := range map[string]bool{"waiting": false, "allowed": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := heldChild(t)
			e, ctx := h.e, t.Context()
			if allow {
				if err := e.db.DecideCarryRequest(ctx, h.request.ID, string(carry.RequestAllowed), e.member.ID, "", time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			h.ci.set("")
			if err := e.sched.Resume(ctx, h.child, e.member.ID); err != nil {
				t.Fatal(err)
			}
			if got := e.sched.confinementOf(h.child); !got.Confined {
				t.Fatalf("confinement %+v, want a carried session", got)
			}
			row, err := e.db.GetCarryRequest(ctx, h.request.ID)
			if err != nil || row.State != string(carry.RequestWithdrawn) {
				t.Fatalf("the request after the carried start: %+v, %v; want it withdrawn", row, err)
			}
			for in := range e.sched.InputOpened(h.child) {
				if in.ID == h.request.ID {
					t.Fatalf("the session still shows the request %s", h.request.ID)
				}
			}
			if ok, err := h.svc.TakeStart(ctx, h.child); err != nil || ok {
				t.Fatalf("TakeStart after the carried start = %v, %v; want no allowed start left", ok, err)
			}
		})
	}

	t.Run("answered while not held", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, nil)
		ctx := t.Context()
		svc := carry.NewService(e.db, marksOf{}, nil)
		svc.SetSessions(e.sched.CarrySessions())
		svc.SetStarter(e.sched)
		run, _ := e.launchFake(t, "fix it")
		id, err := svc.RequestStart(ctx, *run, reason.CIWrite)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = svc.Decide(ctx, run.ID, id, true, owner(e)); !errors.Is(err, carry.ErrNotWaiting) {
			t.Fatalf("allowing the request of a running session = %v, want it no longer waiting", err)
		}
		if row, err := e.db.GetCarryRequest(ctx, id); err != nil || row.State != string(carry.RequestWithdrawn) {
			t.Fatalf("the request: %+v, %v; want it withdrawn", row, err)
		}
	})
}

// TestOrdinaryStartAfterAHeldStartWithdrawsItsRequest holds that a held
// session that starts as an ordinary session, as its parent no longer runs
// carried, withdraws the start request of its held start.
func TestOrdinaryStartAfterAHeldStartWithdrawsItsRequest(t *testing.T) {
	t.Parallel()
	h := heldChild(t)
	e, ctx := h.e, t.Context()
	if err := h.confiner.Record(ctx, h.parent, carry.Confinement{Reason: reason.CIWrite, Sandbox: "sbx-parent-ordinary"}); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Resume(ctx, h.child, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.sched.confinementOf(h.child); got.Confined {
		t.Fatalf("confinement %+v, want an ordinary session", got)
	}
	row, err := e.db.GetCarryRequest(ctx, h.request.ID)
	if err != nil || row.State != string(carry.RequestWithdrawn) {
		t.Fatalf("the request after the ordinary start: %+v, %v; want it withdrawn", row, err)
	}
	if waiting, err := h.svc.Waiting(ctx, h.child); err != nil || len(waiting) != 0 {
		t.Fatalf("waiting requests %+v, %v; want none", waiting, err)
	}
	for in := range e.sched.InputOpened(h.child) {
		if in.ID == h.request.ID {
			t.Fatalf("the session still shows the request %s", h.request.ID)
		}
	}
	if ok, err := h.svc.TakeStart(ctx, h.child); err != nil || ok {
		t.Fatalf("TakeStart after the ordinary start = %v, %v; want no allowed start", ok, err)
	}
}

// unasked holds starts without asking their owner, as a server stopped
// between a hold and its request does.
type unasked struct{ CarryStarts }

func (unasked) RequestStart(context.Context, domain.Run, reason.Reason) (string, error) {
	return "", nil
}

// TestRestartAsksTheOwnerOfAnUnaskedHeldStart holds that a restart asks
// the owner of a session held for them with no request to start it, for
// the reason its row records, and that the request is pushed. A row that
// records no reason is asked with none.
func TestRestartAsksTheOwnerOfAnUnaskedHeldStart(t *testing.T) {
	t.Parallel()
	for name, recorded := range map[string]bool{"reason recorded": true, "no reason recorded": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := launchHeldChild(t, func(_ *testEnv, svc *carry.Service) CarryStarts { return unasked{svc} })
			e, ctx := h.e, t.Context()
			if waiting, err := h.svc.Waiting(ctx, h.child); err != nil || len(waiting) != 0 {
				t.Fatalf("waiting requests before the restart %+v, %v; want none", waiting, err)
			}
			row, err := e.db.GetRun(ctx, h.child)
			if err != nil || row.HeldForOwnerAt == nil || row.HeldReason != string(reason.CIWrite) {
				t.Fatalf("the session before the restart: %+v, %v; want it held for its owner for %s", row, err, reason.CIWrite)
			}
			want := reason.CIWrite
			if !recorded {
				want = ""
				if _, err = e.db.HoldRunForOwner(ctx, h.child, row.Status, row.Reason, row.Activity, nil, nil, ""); err != nil {
					t.Fatal(err)
				}
			}

			if err = e.sched.Close(); err != nil {
				t.Fatal(err)
			}
			next := e.newScheduler(t, e.rt, newFakePTY())
			svc := carry.NewService(e.db, marksOf{}, nil)
			svc.SetSessions(next.CarrySessions())
			next.SetCarryStarts(svc)
			sink := startPushOn(t, e, next)
			if err = next.recoverRuns(ctx); err != nil {
				t.Fatal(err)
			}
			waiting, err := svc.Waiting(ctx, h.child)
			if err != nil || len(waiting) != 1 || waiting[0].Kind != carry.RequestStart || waiting[0].Result != string(want) {
				t.Fatalf("waiting requests after the restart %+v, %v; want one to start the session for %q", waiting, err, want)
			}
			var title string
			for in := range next.InputOpened(h.child) {
				if in.ID == waiting[0].ID {
					title = in.Title
				}
			}
			if title == "" {
				t.Fatalf("the session shows %v, want the request %s", next.InputOpened(h.child), waiting[0].ID)
			}
			sink.expect(t, "need: "+title)
		})
	}
}

// TestMoveRefusedAfterRemovalAsksOwner holds that an account move refused
// after it removed the session's sandbox asks the session's owner to start
// it as an ordinary session, as a refused wake does, and that their answer
// starts it.
func TestMoveRefusedAfterRemovalAsksOwner(t *testing.T) {
	t.Parallel()
	e, _, _, _, second := newLoginMoveEnv(t, func(cfg *Config) {
		delete(cfg.Harnesses, "claude")
		cfg.Egress = fakeEgress{}
	})
	ctx := t.Context()
	ci := &ciReason{}
	svc := carry.NewService(e.db, marksOf{}, nil)
	svc.SetSessions(e.sched.CarrySessions())
	svc.SetStarter(e.sched)
	confiner := carry.NewConfiner(svc, e.db, noLFS{}, noForge{}, ci)
	e.sched.SetConfiner(confiner)
	e.sched.SetCarryStarts(svc)
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "sess-1"}); err != nil {
		t.Fatal(err)
	}
	if err = confiner.Record(ctx, run.ID, carry.Confinement{Confined: true, Sandbox: e.rt.byName(string(run.ID)).id}); err != nil {
		t.Fatal(err)
	}
	e.confine(run.ID, true)
	ci.after(reason.CIWrite)
	e.switchLogin(t, run.ID, second)
	var request carry.Request
	waitFor(t, "the request to start the session", func() bool {
		waiting, waitErr := svc.Waiting(ctx, run.ID)
		if waitErr != nil || len(waiting) != 1 {
			return false
		}
		request = waiting[0]
		return true
	})
	if request.Kind != carry.RequestStart || request.Result != string(reason.CIWrite) {
		t.Fatalf("the refused move raised %+v, want a request to start the session", request)
	}
	if row, rowErr := e.db.GetRun(ctx, run.ID); rowErr != nil || !domain.CarriedRefusal(row.Reason) || e.rt.byName(string(run.ID)) != nil {
		t.Fatalf("the session after the refused move: %+v, %v; want it held with no sandbox", row, rowErr)
	}

	if err = e.db.DecideCarryRequest(ctx, request.ID, string(carry.RequestAllowed), e.member.ID, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.StartAgain(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the allowed start's sandbox", func() bool { return e.rt.byName(string(run.ID)) != nil })
	if got := e.sched.confinementOf(run.ID); got.Confined || got.Reason != reason.CIWrite {
		t.Fatalf("confinement %+v, want an ordinary session for %s", got, reason.CIWrite)
	}
}

// TestNeverStartedOrdinarySessionResumesAsBefore holds that only a session
// held for its owner starts its agent on its task at a later start: an
// ordinary launch that failed before its agent started reopens as any
// ended session does.
func TestNeverStartedOrdinarySessionResumesAsBefore(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	svc := carry.NewService(e.db, marksOf{}, nil)
	svc.SetSessions(e.sched.CarrySessions())
	e.sched.SetCarryStarts(svc)
	e.rt.mu.Lock()
	e.rt.createErr = errors.New("no such image")
	e.rt.mu.Unlock()
	var launched domain.RunID
	if _, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchTUI, domain.LaunchOptions{
		Created: func(run domain.RunID) { launched = run },
	}); err == nil {
		t.Fatal("the launch succeeded despite the runtime failure")
	}
	row := e.waitStoreStatus(t, launched, domain.RunFailed)
	if row.StartedAt != nil {
		t.Fatalf("the failed launch is recorded started at %v", row.StartedAt)
	}
	e.rt.mu.Lock()
	e.rt.createErr = nil
	e.rt.mu.Unlock()
	if _, err := e.sched.Relaunch(ctx, launched, e.member.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the reopened session's sandbox", func() bool { return e.rt.byName(string(launched)) != nil })
	if command := strings.Join(e.rt.byName(string(launched)).spec.Command, " "); strings.Contains(command, "say pong") {
		t.Fatalf("the reopened session runs %q, want it reopened without its task", command)
	}
}

// TestAShownStartRequestReachesAnOpenDashboardAtOnce: showing a request to
// start a held session publishes the session's pending inputs with it, for
// its owner, so an open dashboard lists it with no read of its own.
func TestAShownStartRequestReachesAnOpenDashboardAtOnce(t *testing.T) {
	t.Parallel()
	h := heldChild(t)
	e, child, request := h.e, h.child, h.request
	ctx := t.Context()
	if err := e.sched.HideCarryRequest(ctx, child, request.ID); err != nil {
		t.Fatal(err)
	}
	sub, err := e.bus.Subscribe(ctx, events.SubscribeOptions{Buffer: 256})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sub.Close() }()
	if err = h.svc.ShowWaiting(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(10 * time.Second)
	for {
		select {
		case ev := <-sub.Events():
			p, ok := ev.Payload.(events.RunInputPayload)
			if !ok || ev.RunID != child {
				continue
			}
			if slices.ContainsFunc(p.PendingInputs, func(in domain.RunInputRequest) bool {
				return in.ID == request.ID && in.For == e.member.ID && in.SessionID == domain.CarrySessionID
			}) {
				return
			}
		case <-deadline:
			t.Fatal("no published pending inputs carried the start request")
		}
	}
}

// A waiting request shown again to another member, as the session's owner
// is now, is theirs alone.
func TestACarryRequestShownToAnotherMemberMovesToThem(t *testing.T) {
	t.Parallel()
	h := heldChild(t)
	e, child, request := h.e, h.child, h.request
	survivor := domain.MemberID("mem-survivor")
	if err := e.sched.ShowCarryRequest(t.Context(), child, request.ID, "Start it?", survivor, time.Now()); err != nil {
		t.Fatal(err)
	}
	var shown []domain.MemberID
	for _, in := range e.sched.PendingInputs(child) {
		if in.ID == request.ID {
			shown = append(shown, in.For)
		}
	}
	if !slices.Equal(shown, []domain.MemberID{survivor}) {
		t.Fatalf("the request is shown to %v; want only the member it was shown to last", shown)
	}
}
