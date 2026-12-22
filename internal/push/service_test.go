package push

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/cost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

const testQuiet = 300 * time.Millisecond

type fakeRuns struct {
	mu     sync.Mutex
	inputs map[domain.RunID][]domain.RunInputRequest
	paused atomic.Bool
	// beforeInputs runs once, at the next PendingInputs, before it reads.
	beforeInputs atomic.Pointer[func()]
	// afterInputs runs once, at the next PendingInputs, after it read.
	afterInputs atomic.Pointer[func()]
	// afterState runs once, at the next InputState, after it read.
	afterState atomic.Pointer[func()]
	// readers is the function that made each InputState call.
	readers []string
}

func (f *fakeRuns) PendingInputs(run domain.RunID) []domain.RunInputRequest {
	if hook := f.beforeInputs.Swap(nil); hook != nil {
		(*hook)()
	}
	f.mu.Lock()
	inputs := f.inputs[run]
	f.mu.Unlock()
	if hook := f.afterInputs.Swap(nil); hook != nil {
		(*hook)()
	}
	return inputs
}

func (f *fakeRuns) InputState(run domain.RunID) ([]domain.RunInputRequest, bool) {
	if pc, _, _, ok := runtime.Caller(1); ok {
		f.mu.Lock()
		f.readers = append(f.readers, runtime.FuncForPC(pc).Name())
		f.mu.Unlock()
	}
	inputs, held := f.PendingInputs(run), f.paused.Load()
	if hook := f.afterState.Swap(nil); hook != nil {
		(*hook)()
	}
	return inputs, held
}

func (f *fakeRuns) set(run domain.RunID, inputs ...domain.RunInputRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inputs[run] = inputs
}

// device is a subscribed browser and the push service in front of it: what
// arrives is decrypted with the browser's keys before the test sees it.
type device struct {
	*browser
	service  *httptest.Server
	received chan notification
	topic    atomic.Value
	urgency  atomic.Value
	// url is the dashboard path the last notification opens.
	url atomic.Value
	// since is when the last notification's need began, in Unix
	// milliseconds, 0 when it carries none.
	since  atomic.Int64
	answer atomic.Int32
	// tries counts the messages sent to the push service, taken or not.
	tries atomic.Int32
	// While drop is set, the push service takes a message and drops the
	// connection without answering.
	drop atomic.Bool
	// While slow is set, the push service takes a message and answers only
	// once release is closed.
	slow    atomic.Bool
	release chan struct{}
}

func (d *device) endpoint() string { return d.service.URL + "/send/device" }

type harness struct {
	t     *testing.T
	ctx   context.Context
	db    *store.DB
	bus   *events.InProc
	runs  *fakeRuns
	costs *cost.Service
	svc   *Service
	ws    *domain.Workspace
	ada   *domain.Member
	bob   *domain.Member
	keys  int
	sink  Sink
	cards Cards
	holds Holds
	clock clock
	// holders is who controls each run, as the control service says.
	holders *fakeControl

	keyPath string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	ctx := context.Background()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "aether.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	bus, err := events.NewInProc(ctx, nil)
	if err != nil {
		t.Fatalf("bus: %v", err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	h := &harness{t: t, ctx: ctx, db: db, bus: bus, runs: &fakeRuns{inputs: map[domain.RunID][]domain.RunInputRequest{}}, holders: &fakeControl{}}
	h.ws = &domain.Workspace{Name: "proj", BaseBranch: domain.DefaultBaseBranch}
	if err = db.CreateWorkspace(ctx, h.ws); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	h.ada, h.bob = h.member("Ada"), h.member("Bob")

	h.keyPath = filepath.Join(t.TempDir(), "push", "vapid_key.pem")
	h.startCosts()
	h.start()
	return h
}

// startCosts runs a new cost service, which push reads budgets from.
func (h *harness) startCosts() {
	h.t.Helper()
	svc, err := cost.New(cost.Config{Store: h.db, Bus: h.bus})
	if err != nil {
		h.t.Fatalf("cost.New: %v", err)
	}
	if err = svc.Start(h.ctx); err != nil {
		h.t.Fatalf("cost Start: %v", err)
	}
	h.t.Cleanup(func() { _ = svc.Close() })
	h.costs = svc
}

// start runs a new Service on the harness's store, as a server start does.
func (h *harness) start() {
	h.t.Helper()
	// The fake push services are loopback, which the real client refuses,
	// and each presents its own self-signed certificate.
	insecure := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // test servers only
	}}
	svc, err := New(Config{Store: h.db, Bus: h.bus, Runs: h.runs, Control: h.holders, Budgets: h.costs, KeyPath: h.keyPath, Client: insecure, Quiet: testQuiet, Now: h.clock.now, Holds: h.holds})
	if err != nil {
		h.t.Fatalf("New: %v", err)
	}
	if h.sink != nil {
		svc.UseSink(h.sink)
	}
	if h.cards != nil {
		svc.UseCards(h.cards)
	}
	if err = svc.Start(h.ctx); err != nil {
		h.t.Fatalf("Start: %v", err)
	}
	h.t.Cleanup(func() { _ = svc.Close() })
	h.svc = svc
}

// level sets member's notification level.
func (h *harness) level(member *domain.Member, level string) {
	h.t.Helper()
	prefs, err := h.db.GetNotifyPrefs(h.ctx, member.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	prefs.Level = level
	if err := h.db.PutNotifyPrefs(h.ctx, member.ID, prefs); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) member(name string) *domain.Member {
	h.t.Helper()
	h.keys++
	m := &domain.Member{DisplayName: name, TailnetLogin: fmt.Sprintf("%s-%d@example.com", strings.ToLower(name), h.keys), Color: "#e6194b", Role: domain.RoleCollaborator}
	if err := h.db.CreateMember(h.ctx, m); err != nil {
		h.t.Fatalf("create member: %v", err)
	}
	if err := h.db.GrantWorkspace(h.ctx, h.ws.ID, m.ID, ""); err != nil {
		h.t.Fatalf("grant workspace: %v", err)
	}
	return m
}

// subscribe gives member a new device with notifications on.
func (h *harness) subscribe(member *domain.Member) *device {
	h.t.Helper()
	d := &device{browser: newBrowser(h.t), received: make(chan notification, 8), release: make(chan struct{})}
	d.answer.Store(http.StatusCreated)
	d.service = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.tries.Add(1)
		body, _ := io.ReadAll(r.Body)
		if status := int(d.answer.Load()); status != http.StatusCreated {
			http.Error(w, "unsubscribed", status)
			return
		}
		plain, err := d.open(body)
		if err != nil {
			h.t.Errorf("message does not decrypt with the subscription's keys: %v", err)
			return
		}
		var m message
		if err = json.Unmarshal(plain, &m); err != nil {
			h.t.Errorf("payload %q is not a notification: %v", plain, err)
			return
		}
		n := m.notification
		d.url.Store(m.URL)
		d.since.Store(m.Since)
		d.topic.Store(r.Header.Get("Topic"))
		d.urgency.Store(r.Header.Get("Urgency"))
		d.received <- n
		if d.drop.Load() {
			panic(http.ErrAbortHandler)
		}
		if d.slow.Load() {
			<-d.release
		}
		w.WriteHeader(http.StatusCreated)
	}))
	h.t.Cleanup(d.service.Close)
	if err := h.svc.Subscribe(h.ctx, member.ID, d.endpoint(), d.p256dh(), d.authKey()); err != nil {
		h.t.Fatalf("Subscribe: %v", err)
	}
	return d
}

func (h *harness) run(owner *domain.Member, task string, mode domain.LaunchMode) *domain.Run {
	h.t.Helper()
	run := &domain.Run{
		WorkspaceID: h.ws.ID, MemberID: owner.ID, Task: task, Harness: "claude",
		Mode: mode, ACP: mode == domain.LaunchACP, Status: domain.RunRunning,
	}
	if err := h.db.CreateRun(h.ctx, run); err != nil {
		h.t.Fatalf("create run: %v", err)
	}
	return run
}

// status moves the run the way the scheduler does: the row, then the event.
func (h *harness) status(run *domain.Run, to domain.RunStatus, activity domain.RunActivity, reason string) {
	h.t.Helper()
	if _, err := h.db.UpdateRunStatus(h.ctx, run.ID, to, reason, activity, nil, nil); err != nil {
		h.t.Fatalf("UpdateRunStatus: %v", err)
	}
	h.publish(run, events.RunStatusPayload{To: to, Reason: reason, Activity: activity})
}

func (h *harness) publish(run *domain.Run, payload events.Payload) {
	h.t.Helper()
	if _, err := h.bus.Publish(h.ctx, events.Event{WorkspaceID: run.WorkspaceID, RunID: run.ID, Payload: payload}); err != nil {
		h.t.Fatalf("publish: %v", err)
	}
}

func (d *device) expect(t *testing.T, want notification) {
	t.Helper()
	select {
	case got := <-d.received:
		if got != want {
			t.Fatalf("notification = %+v, want %+v", got, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("no notification arrived, want %+v", want)
	}
}

func (d *device) expectNone(t *testing.T, within time.Duration) {
	t.Helper()
	select {
	case got := <-d.received:
		t.Fatalf("unexpected notification %+v", got)
	case <-time.After(within):
	}
}

func TestOwnerIsNotifiedOnceWhileANeedStands(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone, laptop, bobs := h.subscribe(h.ada), h.subscribe(h.ada), h.subscribe(h.bob)
	run := h.run(h.ada, "Fix the login redirect\n\nIt loops on Safari.", domain.LaunchACP)
	want := notification{Title: "Fix the login redirect", Body: "which region?", Run: string(run.ID)}
	cleared := notification{Title: "Fix the login redirect", Body: clearedBody, Run: string(run.ID), Clear: true}

	// A turn end, a stall and a wait on workers need nobody.
	h.status(run, domain.RunNeedsAttention, domain.ActivityIdle, "agent idle")
	h.status(run, domain.RunNeedsAttention, domain.ActivityIdle, "stalled: no output or file changes for 10m0s")
	h.status(run, domain.RunNeedsAttention, domain.ActivityWaitingAgents, "waiting on 3 workers")
	h.status(run, domain.RunRunning, domain.ActivityWaitingTools, "working in background: 1 task")
	phone.expectNone(t, testQuiet)

	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: which region?")
	phone.expect(t, want)
	laptop.expect(t, want)

	// The same standing state, published again.
	h.publish(run, events.RunStatusPayload{From: domain.RunNeedsAttention, To: domain.RunNeedsAttention, Reason: "needs input: which region?"})
	phone.expectNone(t, testQuiet)

	h.status(run, domain.RunRunning, domain.ActivityWorking, "agent resumed")
	phone.expect(t, cleared)
	laptop.expect(t, cleared)
	bobs.expectNone(t, testQuiet)
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "blocked: need the staging API key")
	want.Body = "Blocked: need the staging API key"
	phone.expect(t, want)

	// A handoff moves the notifications with the run, starting with what it
	// needs as it changes hands.
	if err := h.db.TransferRun(h.ctx, run.ID, h.bob.ID); err != nil {
		t.Fatalf("TransferRun: %v", err)
	}
	h.publish(run, events.TimelinePayload{Kind: events.TimelineHandoff, Message: string(h.bob.ID)})
	bobs.expect(t, want)
	// Ada's device stops saying it needs her.
	phone.expect(t, cleared)
	h.status(run, domain.RunRunning, domain.ActivityWorking, "agent resumed")
	bobs.expect(t, cleared)
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: which region?")
	want.Body = "which region?"
	bobs.expect(t, want)
	phone.expectNone(t, testQuiet)
}

type sink struct {
	heard chan string
	// fail is how many of the next needs the sink refuses.
	fail atomic.Int32
	// stays is what the last clear left shown.
	stays atomic.Value
}

func (s *sink) Need(_ context.Context, run *domain.Run, n Need) error {
	s.heard <- fmt.Sprintf("%s needs %q, answered by %q", run.ID, n.Body, n.Answer)
	if s.fail.Add(-1) >= 0 {
		return errors.New("slack is down")
	}
	return nil
}

func (s *sink) Clear(_ context.Context, run domain.RunID, stays string) error {
	s.stays.Store(stays)
	s.heard <- string(run) + " needs nothing"
	return nil
}

func (s *sink) Notice(_ context.Context, member domain.MemberID, n Notice) error {
	s.heard <- fmt.Sprintf("%s hears %q", member, n.Body)
	return nil
}

// expect skips the clears a sink hears on every read of a run needing
// nothing.
func (s *sink) expect(t *testing.T, want string) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case got := <-s.heard:
			if got == want {
				return
			}
			if !strings.HasSuffix(got, " needs nothing") {
				t.Fatalf("sink heard %q, want %q", got, want)
			}
		case <-deadline:
			t.Fatalf("sink did not hear %q", want)
		}
	}
}

func TestASinkHearsNeedsWithoutDevicesUntilItTakesThem(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	heard := &sink{heard: make(chan string, 64)}
	heard.fail.Store(1)
	h.sink = heard
	h.start()
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)

	h.runs.set(run.ID, domain.RunInputRequest{ID: "q1", SessionID: "s1", Kind: "question"})
	question := fmt.Sprintf("%s needs %q, answered by %q", run.ID, "Question from the agent", "q1")
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	heard.expect(t, question)
	// Refused, so the next read offers it again.
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	heard.expect(t, question)

	h.runs.set(run.ID)
	h.publish(run, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{}})
	heard.expect(t, string(run.ID)+" needs nothing")

	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "blocked: need the staging API key")
	heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, "Blocked: need the staging API key", ""))
}

// failingNeedSink fails at run time on the needs of a run titled "failing"
// while failing is set.
type failingNeedSink struct {
	*sink
	failing atomic.Bool
}

func (s *failingNeedSink) Need(ctx context.Context, run *domain.Run, n Need) error {
	if s.failing.Load() && run.Task == "failing" {
		s.heard <- "failure"
		panic("need not handled")
	}
	return s.sink.Need(ctx, run, n)
}

func TestARunWhoseNeedIsNotHandledIsReadAgainAtItsNextEvent(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	heard := &failingNeedSink{sink: &sink{heard: make(chan string, 64)}}
	heard.failing.Store(true)
	h.sink = heard
	h.start()
	failing, other := h.run(h.ada, "failing", domain.LaunchACP), h.run(h.ada, "other", domain.LaunchACP)
	needs := func(run *domain.Run) string {
		return fmt.Sprintf("%s needs %q, answered by %q", run.ID, "Blocked: need the staging API key", "")
	}
	const reason = "blocked: need the staging API key"
	h.status(failing, domain.RunNeedsAttention, domain.ActivityNeedsYou, reason)
	heard.expect(t, "failure")
	h.status(other, domain.RunNeedsAttention, domain.ActivityNeedsYou, reason)
	heard.expect(t, needs(other))
	heard.failing.Store(false)
	h.publish(failing, events.RunStatusPayload{From: domain.RunNeedsAttention, To: domain.RunNeedsAttention, Reason: reason})
	heard.expect(t, needs(failing))
}

// A need back after a request was answered is shown in the sink again,
// since the sink showed the request last.
func TestASinkShowsANeedAgainAfterARequestIsAnswered(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	heard := &sink{heard: make(chan string, 64)}
	h.sink = heard
	h.start()
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)
	blocked := fmt.Sprintf("%s needs %q, answered by %q", run.ID, "Blocked: need the staging API key", "")

	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "blocked: need the staging API key")
	heard.expect(t, blocked)
	h.runs.set(run.ID, domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"})
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, "Permission requested", "p1"))
	h.runs.set(run.ID)
	h.publish(run, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{}})
	heard.expect(t, blocked)
}

func TestRequestsAndReportedFinishesAreAnnounced(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.level(h.ada, protocol.NotifyAll)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)
	id := string(run.ID)

	h.runs.set(run.ID, domain.RunInputRequest{ID: "q1", SessionID: "s1", Kind: "question"})
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	phone.expect(t, notification{Title: "Upgrade the linter", Body: "Question from the agent", Run: id})
	cleared := notification{Title: "Upgrade the linter", Body: clearedBody, Run: id, Clear: true}

	// Answered, then the turn ends: the question is withdrawn, then the new
	// need is announced.
	h.runs.set(run.ID)
	h.publish(run, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{}})
	phone.expect(t, cleared)
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: which region?")
	phone.expect(t, notification{Title: "Upgrade the linter", Body: "which region?", Run: id})

	h.status(run, domain.RunRunning, domain.ActivityWorking, "agent resumed")
	phone.expect(t, cleared)
	finished := time.Now().UTC()
	if _, err := h.db.FinishRunReported(h.ctx, run.ID, domain.RunCompleted, "agent reported success", "", nil, &finished); err != nil {
		t.Fatalf("FinishRunReported: %v", err)
	}
	h.publish(run, events.RunStatusPayload{From: domain.RunRunning, To: domain.RunCompleted, OutcomeUnseen: true})
	phone.expect(t, notification{Title: "Upgrade the linter", Body: "Finished: review the result", Run: id})
	stamp, _, err := h.db.SetRunReview(h.ctx, run.ID, domain.ReviewAccepted, domain.ReviewReady)
	if err != nil {
		t.Fatalf("SetRunReview: %v", err)
	}
	h.publish(run, events.RunReviewPayload{Review: stamp.Review, StatusSeq: stamp.StatusSeq})
	phone.expect(t, notification{Title: "Upgrade the linter", Body: clearedFinishedBody, Run: id, Clear: true})
	if got := phone.urgency.Load(); got != urgencyNormal {
		t.Errorf("cleared urgency = %v, want %s", got, urgencyNormal)
	}
	if got, want := phone.topic.Load(), topicOf(id); got != want {
		t.Errorf("cleared topic = %v, want the session's %s", got, want)
	}
	phone.expectNone(t, testQuiet)

	// A member closing a run of their own is not news to them.
	closed := h.run(h.ada, "Try the other approach", domain.LaunchTUI)
	if _, err := h.db.FinishRunByMember(h.ctx, closed.ID, domain.RunAbandoned, "", "", nil, &finished); err != nil {
		t.Fatalf("FinishRunByMember: %v", err)
	}
	h.publish(closed, events.RunStatusPayload{From: domain.RunRunning, To: domain.RunAbandoned})
	phone.expectNone(t, testQuiet)
}

// Opening a run bumps its status_seq, not its need: a teammate opening a
// failure, and a later event, must not push it to the owner again. A
// finished result does not wake the device; a failure does.
func TestAnOpenedNeedIsNotPushedAgain(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.level(h.ada, protocol.NotifyAll)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)
	id := string(run.ID)

	if _, err := h.db.FinishRunReported(h.ctx, run.ID, domain.RunNeedsAttention, "agent reported failure", domain.ActivityFailed, nil, nil); err != nil {
		t.Fatalf("FinishRunReported: %v", err)
	}
	h.publish(run, events.RunStatusPayload{To: domain.RunNeedsAttention, Activity: domain.ActivityFailed, OutcomeUnseen: true})
	phone.expect(t, notification{Title: "Upgrade the linter", Body: "Agent reported failure, review the result", Run: id})
	if got := phone.urgency.Load(); got != urgencyHigh {
		t.Errorf("failure urgency = %v, want %s", got, urgencyHigh)
	}

	if _, err := h.db.ClearRunFinishUnopened(h.ctx, run.ID); err != nil {
		t.Fatalf("ClearRunFinishUnopened: %v", err)
	}
	h.publish(run, events.RunOutcomeSeenPayload{})
	h.publish(run, events.TimelinePayload{Kind: events.TimelineSteer, Message: "look again"})
	phone.expectNone(t, testQuiet)

	h.status(run, domain.RunRunning, domain.ActivityWorking, "agent resumed")
	phone.expect(t, notification{Title: "Upgrade the linter", Body: clearedBody, Run: id, Clear: true})
	if _, err := h.db.FinishRunReported(h.ctx, run.ID, domain.RunNeedsAttention, "agent reported success", domain.ActivityFinished, nil, nil); err != nil {
		t.Fatalf("FinishRunReported: %v", err)
	}
	h.publish(run, events.RunStatusPayload{To: domain.RunNeedsAttention, Activity: domain.ActivityFinished, OutcomeUnseen: true})
	phone.expect(t, notification{Title: "Upgrade the linter", Body: "Finished: review the result", Run: id})
	if got := phone.urgency.Load(); got != urgencyNormal {
		t.Errorf("finished urgency = %v, want %s", got, urgencyNormal)
	}
}

// A need that stood before the server started, such as one the first start
// after an upgrade backfills a state for, was announced by the server before.
func TestARestartDoesNotAnnounceStandingNeeds(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: which region?")
	phone.expect(t, notification{Title: "Upgrade the linter", Body: "which region?", Run: string(run.ID)})

	if err := h.svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	h.start()
	h.publish(run, events.RunStatusPayload{To: domain.RunNeedsAttention, Activity: domain.ActivityNeedsYou, Reason: "needs input: which region?"})
	phone.expectNone(t, testQuiet)

	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "blocked: need the staging API key")
	phone.expect(t, notification{Title: "Upgrade the linter", Body: "Blocked: need the staging API key", Run: string(run.ID)})
}

// Every notification for a run replaces the last one on a device, so an
// older one must never arrive after a newer one, however slow a push service
// is.
func TestANewerNeedIsNeverOvertakenByAnOlderOne(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	slow, phone := h.subscribe(h.ada), h.subscribe(h.ada)
	slow.slow.Store(true)
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)
	idle := notification{Title: "Upgrade the linter", Body: "which region?", Run: string(run.ID)}
	permission := notification{Title: "Upgrade the linter", Body: "Permission requested", Run: string(run.ID)}

	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: which region?")
	slow.expect(t, idle)
	// The first device's push service has not answered yet when the run
	// asks for a permission.
	h.runs.set(run.ID, domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"})
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	phone.expectNone(t, testQuiet)
	slow.slow.Store(false)
	close(slow.release)

	slow.expect(t, permission)
	phone.expect(t, permission)
	phone.expectNone(t, testQuiet)
}

// A need that came and went while an older announcement was still being
// sent is not announced afterwards, and the older one, standing again,
// still reaches the remaining devices.
func TestANeedThatClearedBehindASlowSendIsNotSent(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	slow, phone := h.subscribe(h.ada), h.subscribe(h.ada)
	slow.slow.Store(true)
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)
	idle := notification{Title: "Upgrade the linter", Body: "which region?", Run: string(run.ID)}

	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: which region?")
	slow.expect(t, idle)
	h.runs.set(run.ID, domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"})
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	h.runs.set(run.ID)
	h.publish(run, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{}})
	phone.expectNone(t, testQuiet)
	slow.slow.Store(false)
	close(slow.release)

	phone.expect(t, idle)
	phone.expectNone(t, testQuiet)
	slow.expectNone(t, testQuiet)
}

func TestARequestClosedDuringAReadIsNotAnnouncedAsAStatusNeed(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	heard := &sink{heard: make(chan string, 64)}
	h.sink = heard
	if err := h.svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	h.start()
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)

	h.runs.set(run.ID, domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"})
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "")
	phone.expect(t, notification{Title: "Upgrade the linter", Body: "Permission requested", Run: string(run.ID)})
	heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, "Permission requested", "p1"))
	phone.expectNone(t, testQuiet)

	// The scheduler closes the request and moves the row in one step; it
	// lands after the read of the row and before the read of requests.
	closeRequest := func() {
		h.runs.set(run.ID)
		if _, err := h.db.UpdateRunStatus(h.ctx, run.ID, domain.RunRunning, "agent resumed", domain.ActivityWorking, nil, nil); err != nil {
			t.Errorf("UpdateRunStatus: %v", err)
		}
	}
	h.runs.beforeInputs.Store(&closeRequest)
	h.publish(run, events.RunStatusPayload{From: domain.RunNeedsAttention, To: domain.RunNeedsAttention, Activity: domain.ActivityNeedsYou})
	phone.expect(t, notification{Title: "Upgrade the linter", Body: clearedBody, Run: string(run.ID), Clear: true})
	if h.runs.beforeInputs.Load() != nil {
		t.Fatal("the read never reached the requests")
	}
	phone.expectNone(t, testQuiet)
	for len(heard.heard) > 0 {
		if got := <-heard.heard; got != string(run.ID)+" needs nothing" {
			t.Fatalf("sink heard %q, want only that the session needs nothing", got)
		}
	}
}

// A handoff and a permission request land between the read of the row and
// the read of its requests. Neither moves status_seq: the run needed its
// owner before and after. The permission is the new owner's alone; the
// former owner's device only stops saying the run needs them.
func TestAPermissionOpenedDuringAHandoffGoesOnlyToTheNewOwner(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone, bobs := h.subscribe(h.ada), h.subscribe(h.bob)
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)
	question := domain.RunInputRequest{ID: "q1", SessionID: "s1", Kind: "question"}

	h.runs.set(run.ID, question)
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "")
	phone.expect(t, notification{Title: "Upgrade the linter", Body: "Question from the agent", Run: string(run.ID)})
	phone.expectNone(t, testQuiet)

	handOff := func() {
		if err := h.db.TransferRun(h.ctx, run.ID, h.bob.ID); err != nil {
			t.Errorf("TransferRun: %v", err)
		}
		h.runs.set(run.ID, question, domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"})
	}
	h.runs.beforeInputs.Store(&handOff)
	h.publish(run, events.RunStatusPayload{From: domain.RunNeedsAttention, To: domain.RunNeedsAttention, Activity: domain.ActivityNeedsYou})
	bobs.expect(t, notification{Title: "Upgrade the linter", Body: "Permission requested", Run: string(run.ID)})
	if h.runs.beforeInputs.Load() != nil {
		t.Fatal("the read never reached the requests")
	}
	phone.expect(t, notification{Title: "Upgrade the linter", Body: clearedBody, Run: string(run.ID), Clear: true})
	phone.expectNone(t, testQuiet)
	bobs.expectNone(t, testQuiet)
}

// The last request closes and the row moves to working after the requests
// were read: the device that was told of the request is cleared.
func TestARequestClosedAfterItWasReadIsCleared(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)

	h.runs.set(run.ID, domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"})
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "")
	phone.expect(t, notification{Title: "Upgrade the linter", Body: "Permission requested", Run: string(run.ID)})
	phone.expectNone(t, testQuiet)

	closeRequest := func() {
		h.runs.set(run.ID)
		if _, err := h.db.UpdateRunStatus(h.ctx, run.ID, domain.RunRunning, "agent resumed", domain.ActivityWorking, nil, nil); err != nil {
			t.Errorf("UpdateRunStatus: %v", err)
		}
	}
	h.runs.afterInputs.Store(&closeRequest)
	h.publish(run, events.RunStatusPayload{From: domain.RunNeedsAttention, To: domain.RunNeedsAttention, Activity: domain.ActivityNeedsYou})
	phone.expect(t, notification{Title: "Upgrade the linter", Body: clearedBody, Run: string(run.ID), Clear: true})
	if h.runs.afterInputs.Load() != nil {
		t.Fatal("the read never reached the requests")
	}
	phone.expectNone(t, testQuiet)
}

// After the requests were read, the permission closes beside a standing
// question and the run is handed off. Neither moves status_seq. The former
// owner has no device to clear first, and the new owner hears only of the
// question.
func TestAPermissionClosedBeforeAHandoffIsNotSentToTheNewOwner(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	bobs := h.subscribe(h.bob)
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)
	question := domain.RunInputRequest{ID: "q1", SessionID: "s1", Kind: "question"}

	h.runs.set(run.ID, question, domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"})
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "")
	bobs.expectNone(t, testQuiet)

	handOff := func() {
		h.runs.set(run.ID, question)
		if err := h.db.TransferRun(h.ctx, run.ID, h.bob.ID); err != nil {
			t.Errorf("TransferRun: %v", err)
		}
	}
	h.runs.afterInputs.Store(&handOff)
	h.publish(run, events.RunStatusPayload{From: domain.RunNeedsAttention, To: domain.RunNeedsAttention, Activity: domain.ActivityNeedsYou})
	bobs.expect(t, notification{Title: "Upgrade the linter", Body: "Question from the agent", Run: string(run.ID)})
	if h.runs.afterInputs.Load() != nil {
		t.Fatal("the read never reached the requests")
	}
	bobs.expectNone(t, testQuiet)
}

// A handoff commits while the former owner's first device is still being
// sent to: their other devices get nothing more, and the new owner is told
// what the run needs.
func TestAHandedOffRunNotifiesOnlyItsNewOwner(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	slow, phone, bobs := h.subscribe(h.ada), h.subscribe(h.ada), h.subscribe(h.bob)
	slow.slow.Store(true)
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)
	idle := notification{Title: "Upgrade the linter", Body: "which region?", Run: string(run.ID)}

	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: which region?")
	slow.expect(t, idle)
	if err := h.db.TransferRun(h.ctx, run.ID, h.bob.ID); err != nil {
		t.Fatalf("TransferRun: %v", err)
	}
	h.publish(run, events.TimelinePayload{Kind: events.TimelineHandoff, Message: string(h.bob.ID)})
	slow.slow.Store(false)
	close(slow.release)

	phone.expectNone(t, testQuiet)
	bobs.expect(t, idle)
	bobs.expectNone(t, testQuiet)
}

// The owner comes back to a dashboard while a slow push service holds their
// first device: the rest wait until the owner has left it alone again, and
// the first is not sent the same need twice.
func TestAnOwnerWhoCameBackIsNotInterruptedBehindASlowSend(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	slow, phone := h.subscribe(h.ada), h.subscribe(h.ada)
	slow.slow.Store(true)
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)
	idle := notification{Title: "Upgrade the linter", Body: "which region?", Run: string(run.ID)}

	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: which region?")
	slow.expect(t, idle)
	h.svc.Active(h.ada.ID)
	slow.slow.Store(false)
	close(slow.release)
	phone.expectNone(t, testQuiet/2)

	phone.expect(t, idle)
	phone.expectNone(t, testQuiet)
	slow.expectNone(t, testQuiet)
}

// A paused run needs nobody, even with a question open; resumed, it needs
// its owner again.
func TestAResumedRunIsAnnounced(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login redirect", domain.LaunchTUI)

	h.runs.paused.Store(true)
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "blocked: need the staging API key")
	phone.expectNone(t, testQuiet)
	h.runs.paused.Store(false)
	h.publish(run, events.TimelinePayload{Kind: events.TimelineResume})
	phone.expect(t, notification{Title: "Fix the login redirect", Body: "Blocked: need the staging API key", Run: string(run.ID)})
}

func TestNotificationWaitsWhileTheOwnerUsesADashboard(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	stopped := h.run(h.ada, "Stopped by hand", domain.LaunchTUI)
	answered := h.run(h.ada, "Answered straight away", domain.LaunchTUI)

	h.svc.Active(h.ada.ID)
	// The dashboard reports the owner's use until they leave it, so the
	// quiet window starts after the clear however slowly the test runs.
	leave, left := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(left)
		for using := true; using; {
			select {
			case <-leave:
				using = false
			case <-time.After(testQuiet / 10):
			}
			h.svc.Active(h.ada.ID)
		}
	}()
	stop := sync.OnceFunc(func() { close(leave); <-left })
	t.Cleanup(stop)
	h.status(stopped, domain.RunNeedsAttention, domain.ActivityNeedsYou, "blocked: need a key")
	h.status(answered, domain.RunNeedsAttention, domain.ActivityNeedsYou, "blocked: need a key")
	phone.expectNone(t, testQuiet)
	// Cleared before the owner went quiet: never sent.
	h.status(answered, domain.RunRunning, domain.ActivityWorking, "agent resumed")
	stop()

	phone.expect(t, notification{Title: "Stopped by hand", Body: "Blocked: need a key", Run: string(stopped.ID)})
	phone.expectNone(t, testQuiet)
}

func TestGoneSubscriptionIsForgotten(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	gone, phone := h.subscribe(h.ada), h.subscribe(h.ada)
	gone.answer.Store(http.StatusGone)
	run := h.run(h.ada, "Fix the login redirect", domain.LaunchTUI)

	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: which region?")
	phone.expect(t, notification{Title: "Fix the login redirect", Body: "which region?", Run: string(run.ID)})
	deadline := time.Now().Add(10 * time.Second)
	for {
		subscribed, err := h.svc.Subscribed(h.ctx, h.ada.ID, gone.endpoint())
		if err != nil {
			t.Fatalf("Subscribed: %v", err)
		}
		if !subscribed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the subscription the push service reported gone is still stored")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if subscribed, err := h.svc.Subscribed(h.ctx, h.ada.ID, phone.endpoint()); err != nil || !subscribed {
		t.Fatalf("the working device's subscription = %v, %v; want it kept", subscribed, err)
	}
}

// Only a device that took a need is told it ended: one the push service
// refused never showed it.
func TestAClearGoesOnlyToDevicesThatTookTheNeed(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	refused, phone := h.subscribe(h.ada), h.subscribe(h.ada)
	refused.answer.Store(http.StatusInternalServerError)
	run := h.run(h.ada, "Fix the login redirect", domain.LaunchTUI)

	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: which region?")
	phone.expect(t, notification{Title: "Fix the login redirect", Body: "which region?", Run: string(run.ID)})
	refused.answer.Store(http.StatusCreated)
	h.status(run, domain.RunRunning, domain.ActivityWorking, "agent resumed")
	phone.expect(t, notification{Title: "Fix the login redirect", Body: clearedBody, Run: string(run.ID), Clear: true})
	refused.expectNone(t, testQuiet)
}

func TestARunHandedBackNotifiesItsOwnerAgain(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone, bobs := h.subscribe(h.ada), h.subscribe(h.bob)
	run := h.run(h.ada, "Fix the login redirect", domain.LaunchACP)
	want := notification{Title: "Fix the login redirect", Body: "which region?", Run: string(run.ID)}
	cleared := notification{Title: "Fix the login redirect", Body: clearedBody, Run: string(run.ID), Clear: true}

	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: which region?")
	phone.expect(t, want)
	for _, to := range []*domain.Member{h.bob, h.ada} {
		if err := h.db.TransferRun(h.ctx, run.ID, to.ID); err != nil {
			t.Fatalf("TransferRun: %v", err)
		}
		h.publish(run, events.TimelinePayload{Kind: events.TimelineHandoff, Message: string(to.ID)})
		if to == h.bob {
			bobs.expect(t, want)
			phone.expect(t, cleared)
		}
	}
	bobs.expect(t, cleared)
	phone.expect(t, want)
}

// A device that cannot be told a need ended does not hold back the sink.
func TestTheSinkClearsWhileADeviceCannotBeTold(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	heard := &sink{heard: make(chan string, 64)}
	h.sink = heard
	h.start()
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login redirect", domain.LaunchACP)

	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: which region?")
	phone.expect(t, notification{Title: "Fix the login redirect", Body: "which region?", Run: string(run.ID)})
	heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, "which region?", ""))
	phone.answer.Store(http.StatusInternalServerError)
	h.status(run, domain.RunRunning, domain.ActivityWorking, "agent resumed")
	heard.expect(t, string(run.ID)+" needs nothing")
}

// A device whose push service may have taken the need, its answer lost, is
// told the need ended too.
func TestAClearReachesADeviceWhoseAnswerWasLost(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	phone.drop.Store(true)
	run := h.run(h.ada, "Fix the login redirect", domain.LaunchTUI)

	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: which region?")
	phone.expect(t, notification{Title: "Fix the login redirect", Body: "which region?", Run: string(run.ID)})
	phone.drop.Store(false)
	h.status(run, domain.RunRunning, domain.ActivityWorking, "agent resumed")
	phone.expect(t, notification{Title: "Fix the login redirect", Body: clearedBody, Run: string(run.ID), Clear: true})
}

func TestTestSendsNowAndReturnsTheRealError(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)

	h.svc.Active(h.ada.ID)
	if err := h.svc.Test(h.ctx, h.ada.ID, phone.endpoint()); err != nil {
		t.Fatalf("Test: %v", err)
	}
	phone.expect(t, notification{Title: "Cloudfield", Body: "Notifications work on this device."})

	if err := h.svc.Test(h.ctx, h.bob.ID, phone.endpoint()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("testing another member's device = %v, want ErrNotFound", err)
	}

	phone.answer.Store(http.StatusForbidden)
	host := strings.TrimPrefix(phone.service.URL, "https://")
	err := h.svc.Test(h.ctx, h.ada.ID, phone.endpoint())
	if want := "push: the push service did not take the notification: " + host + " answered 403 Forbidden: unsubscribed"; !errors.Is(err, ErrDelivery) || err.Error() != want {
		t.Fatalf("Test against a refusing push service = %v, want %q", err, want)
	}
	// A device nothing was sent to yet, so no open connection can carry the
	// request and it has to dial.
	unreachable := h.subscribe(h.ada)
	unreachable.service.Close()
	host = strings.TrimPrefix(unreachable.service.URL, "https://")
	err = h.svc.Test(h.ctx, h.ada.ID, unreachable.endpoint())
	if !errors.Is(err, ErrDelivery) || !strings.Contains(err.Error(), host+": dial tcp") {
		t.Fatalf("Test against an unreachable push service = %v, want the dial error", err)
	}
}

func TestSubscribeValidatesAndBoundsDevices(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := newBrowser(t)

	if err := h.svc.Subscribe(h.ctx, h.ada.ID, "http://push.example/x", phone.p256dh(), phone.authKey()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("subscribing a plain-http endpoint = %v, want ErrInvalid", err)
	}
	for i := range store.MaxPushSubscriptions {
		if err := h.svc.Subscribe(h.ctx, h.ada.ID, fmt.Sprintf("https://push.example/%d", i), phone.p256dh(), phone.authKey()); err != nil {
			t.Fatalf("Subscribe device %d: %v", i, err)
		}
	}
	if err := h.svc.Subscribe(h.ctx, h.ada.ID, "https://push.example/one-more", phone.p256dh(), phone.authKey()); !errors.Is(err, store.ErrLimit) {
		t.Fatalf("subscribing past the bound = %v, want ErrLimit", err)
	}
	if err := h.svc.Subscribe(h.ctx, h.ada.ID, "https://push.example/0", phone.p256dh(), phone.authKey()); err != nil {
		t.Fatalf("subscribing a known device again at the bound: %v", err)
	}
	if err := h.svc.Unsubscribe(h.ctx, h.ada.ID, "https://push.example/0"); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}
	if subscribed, err := h.svc.Subscribed(h.ctx, h.ada.ID, "https://push.example/0"); err != nil || subscribed {
		t.Fatalf("Subscribed after Unsubscribe = %v, %v; want false", subscribed, err)
	}
	if err := h.svc.Unsubscribe(h.ctx, h.ada.ID, "https://push.example/0"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unsubscribing twice = %v, want ErrNotFound", err)
	}
}

func TestNotifyUsesTheRunTopicAndWaitsForTheQuietWindow(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	other := h.subscribe(h.bob)
	run := h.run(h.ada, "Fix the login redirect", domain.LaunchACP)
	// The quiet window starts at Active, so the wait is measured from
	// before it, not after.
	started := time.Now()
	h.svc.Active(h.ada.ID)

	if err := h.svc.Notify(h.ctx, h.ada.ID, `Session "Fix the login redirect" finished`, "All green", run.ID, true, nil, nil); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	phone.expect(t, notification{Title: `Session "Fix the login redirect" finished`, Body: "All green", Run: string(run.ID), Notice: true})
	if waited := time.Since(started); waited < testQuiet {
		t.Fatalf("sent after %v, want it held for the %v quiet window", waited, testQuiet)
	}
	other.expectNone(t, testQuiet/2)

	// The topic is the one needOf notifications use, so a device collapses them.
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: which region?")
	phone.expect(t, notification{Title: "Fix the login redirect", Body: "which region?", Run: string(run.ID)})
	if got, want := phone.topic.Load(), topicOf(string(run.ID)); got != want {
		t.Fatalf("needs topic = %v, want %v", got, want)
	}
	if err := h.svc.Notify(h.ctx, h.ada.ID, "Again", "body", run.ID, true, nil, nil); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	phone.expect(t, notification{Title: "Again", Body: "body", Run: string(run.ID), Notice: true})
	if got, want := phone.topic.Load(), topicOf(string(run.ID)); got != want {
		t.Fatalf("notify topic = %v, want %v", got, want)
	}
}

// An assistant's notice of a need is replaced when the need clears; only its
// news stays.
func TestNotifyMarksOnlyNewsAsANotice(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login redirect", domain.LaunchACP)
	stands := func(context.Context) bool { return true }
	if err := h.svc.Notify(h.ctx, h.ada.ID, "Bob's session needs Bob", "which region?", run.ID, true, nil, stands); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	phone.expect(t, notification{Title: "Bob's session needs Bob", Body: "which region?", Run: string(run.ID)})
}

func TestNotifyReturnsTheDeviceError(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	gone := h.subscribe(h.ada)
	gone.answer.Store(http.StatusGone)
	run := h.run(h.ada, "Task", domain.LaunchACP)
	if err := h.svc.Notify(h.ctx, h.ada.ID, "t", "b", run.ID, true, nil, nil); !errors.Is(err, ErrDelivery) {
		t.Fatalf("Notify = %v, want ErrDelivery", err)
	}
}

func TestNotifySkipsANeedThatClearedWhileItWaited(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Task", domain.LaunchACP)
	h.svc.Active(h.ada.ID)
	var asked atomic.Bool
	if err := h.svc.Notify(h.ctx, h.ada.ID, "t", "b", run.ID, true, nil, func(context.Context) bool {
		asked.Store(true)
		return false
	}); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if !asked.Load() {
		t.Fatal("the need was not checked again")
	}
	phone.expectNone(t, testQuiet)
}

func TestNotifyFlushEndsTheQuietWaitButKeepsTheRecheck(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Task", domain.LaunchACP)
	h.svc.Active(h.ada.ID)
	flush := make(chan struct{})
	done := make(chan error, 2)
	go func() { done <- h.svc.Notify(h.ctx, h.ada.ID, "kept", "b", run.ID, true, flush, nil) }()
	go func() {
		done <- h.svc.Notify(h.ctx, h.ada.ID, "dropped", "b", run.ID, true, flush, func(context.Context) bool { return false })
	}()
	phone.expectNone(t, testQuiet/3)
	start := time.Now()
	close(flush)
	phone.expect(t, notification{Title: "kept", Body: "b", Run: string(run.ID), Notice: true})
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if time.Since(start) > testQuiet {
		t.Fatalf("flush took %v, want it to skip the %v quiet window", time.Since(start), testQuiet)
	}
	phone.expectNone(t, testQuiet/3)
}

type failingReads struct {
	*store.DB
	fail atomic.Bool
}

func (f *failingReads) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	if f.fail.Load() {
		return nil, errors.New("database is locked")
	}
	return f.DB.GetRun(ctx, id)
}

// A run that could not be read is not taken for one that needs nothing.
func TestAFailedReadDoesNotClearTheSink(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	reads := &failingReads{DB: h.db}
	svc, err := New(Config{Store: reads, Bus: h.bus, Runs: h.runs, Budgets: h.costs, KeyPath: h.keyPath, Quiet: testQuiet})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	heard := &sink{heard: make(chan string, 64)}
	svc.UseSink(heard)
	if err = svc.Start(h.ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)

	h.runs.set(run.ID, domain.RunInputRequest{ID: "q1", SessionID: "s1", Kind: "question"})
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, "Question from the agent", "q1"))

	reads.fail.Store(true)
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	select {
	case got := <-heard.heard:
		t.Fatalf("after a failed read the sink heard %q, want nothing", got)
	case <-time.After(testQuiet):
	}
}

// A subsession's failure is for its parent agent only: it is never pushed
// or shown in the sink, whatever the parent does.
// TestARefusedSubsessionIsClearedOnceOpenedOrArchived holds that a
// subsession refused at launch, which only a carried session could run, is
// pushed at once at any level until the person opens or archives it.
func TestARefusedSubsessionIsClearedOnceOpenedOrArchived(t *testing.T) {
	t.Parallel()
	refusal := domain.CarriedParentReasonPrefix + " and it cannot right now: a repository uses Git LFS. Fix that, or start a new session."
	for name, settle := range map[string]func(h *harness, child *domain.Run){
		"opened": func(h *harness, child *domain.Run) {
			if _, err := h.db.ClearRunFinishUnopened(h.ctx, child.ID); err != nil {
				h.t.Fatal(err)
			}
			h.publish(child, events.RunFinishOpenedPayload{})
		},
		"archived": func(h *harness, child *domain.Run) {
			at := time.Now()
			if _, err := h.db.SetRunArchived(h.ctx, child.ID, &at); err != nil {
				h.t.Fatal(err)
			}
			h.publish(child, events.RunArchivedPayload{})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			h.level(h.ada, protocol.NotifyBlockers)
			phone := h.subscribe(h.ada)
			parent := h.run(h.ada, "Lead the migration", domain.LaunchACP)
			reserved, _, err := h.db.ReserveChild(h.ctx, &domain.ChildReservation{
				ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID), WorkspaceID: h.ws.ID,
				OwnerID: h.ada.ID, AccountID: h.ada.ID, Harness: "claude", Mode: domain.LaunchACP, Task: "Port the schema",
				IdempotencyKey: "child", RequestHash: "child",
			})
			if err != nil {
				t.Fatal(err)
			}
			child := &domain.Run{ID: reserved.RunID, WorkspaceID: h.ws.ID, MemberID: h.ada.ID, Task: "Port the schema", Harness: "claude",
				Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning, ParentRunID: parent.ID}
			if err = h.db.CreateRunWithID(h.ctx, child); err != nil {
				t.Fatal(err)
			}
			h.status(child, domain.RunFailed, "", "provisioning: "+refusal)
			phone.expect(t, notification{Title: "Port the schema", Body: refusal, Run: string(child.ID)})
			phone.expectNone(t, testQuiet)
			settle(h, child)
			phone.expect(t, notification{Title: "Port the schema", Body: clearedBody, Run: string(child.ID), Clear: true})
		})
	}
}

// Opening an ordinary run, one push follows for its failure or one it does
// not follow, asks the scheduler nothing and changes nothing a device shows.
func TestOpeningAnOrdinaryRunReadsNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	heard := &sink{heard: make(chan string, 64)}
	h.sink = heard
	_ = h.svc.Close()
	h.start()
	h.level(h.ada, protocol.NotifyAll)
	phone := h.subscribe(h.ada)
	idle := h.run(h.ada, "Port the schema", domain.LaunchACP)
	failed := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)
	if _, err := h.db.FinishRunReported(h.ctx, failed.ID, domain.RunNeedsAttention, "agent reported failure", domain.ActivityFailed, nil, nil); err != nil {
		t.Fatal(err)
	}
	h.publish(failed, events.RunStatusPayload{To: domain.RunNeedsAttention, Activity: domain.ActivityFailed, OutcomeUnseen: true})
	phone.expect(t, notification{Title: "Upgrade the linter", Body: "Agent reported failure, review the result", Run: string(failed.ID)})
	// The sink takes the need after the watcher's last read: from then on
	// the watcher waits for an event.
	heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", failed.ID, "Agent reported failure, review the result", ""))
	h.runs.mu.Lock()
	before := len(h.runs.readers)
	h.runs.mu.Unlock()
	for _, run := range []*domain.Run{idle, failed} {
		if _, err := h.db.ClearRunFinishUnopened(h.ctx, run.ID); err != nil {
			t.Fatal(err)
		}
		h.publish(run, events.RunFinishOpenedPayload{})
	}
	phone.expectNone(t, testQuiet)
	h.runs.mu.Lock()
	defer h.runs.mu.Unlock()
	if after := len(h.runs.readers); after != before {
		t.Fatalf("opening asked the scheduler %d times: %v", after-before, h.runs.readers[before:])
	}
}

func TestASubsessionOutcomeIsNeverPushed(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	heard := &sink{heard: make(chan string, 64)}
	h.sink = heard
	_ = h.svc.Close()
	h.start()
	phone := h.subscribe(h.ada)
	parent := h.run(h.ada, "Lead the migration", domain.LaunchACP)
	h.status(parent, domain.RunNeedsAttention, domain.ActivityWaitingAgents, "waiting for 1 subsession")
	reserved, _, err := h.db.ReserveChild(h.ctx, &domain.ChildReservation{
		ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID), WorkspaceID: h.ws.ID,
		OwnerID: h.ada.ID, AccountID: h.ada.ID, Harness: "claude", Mode: domain.LaunchACP, Task: "Port the schema",
		IdempotencyKey: "child", RequestHash: "child",
	})
	if err != nil {
		t.Fatal(err)
	}
	child := &domain.Run{ID: reserved.RunID, WorkspaceID: h.ws.ID, MemberID: h.ada.ID, Task: "Port the schema", Harness: "claude",
		Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err = h.db.CreateRunWithID(h.ctx, child); err != nil {
		t.Fatal(err)
	}
	if _, err = h.db.FinishRunReported(h.ctx, child.ID, domain.RunNeedsAttention, "agent reported failure", domain.ActivityFailed, nil, nil); err != nil {
		t.Fatal(err)
	}
	h.publish(child, events.RunStatusPayload{To: domain.RunNeedsAttention, Activity: domain.ActivityFailed, OutcomeUnseen: true})
	h.status(parent, domain.RunNeedsAttention, domain.ActivityWaiting, "turn ended without a report")
	h.status(parent, domain.RunCompleted, "", "agent reported success")
	h.publish(child, events.RunStatusPayload{To: domain.RunNeedsAttention, Activity: domain.ActivityFailed, OutcomeUnseen: true})
	phone.expectNone(t, testQuiet)
	for {
		select {
		case got := <-heard.heard:
			if strings.HasPrefix(got, string(child.ID)+" ") && got != string(child.ID)+" needs nothing" {
				t.Fatalf("the sink heard the subsession's outcome: %s", got)
			}
		default:
			return
		}
	}
}
