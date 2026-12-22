package adapter

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type fakeRuns struct {
	mu   sync.Mutex
	runs map[domain.RunID]*domain.Run
}

func (f *fakeRuns) GetRun(_ context.Context, id domain.RunID) (*domain.Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.runs[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := *r
	return &cp, nil
}

func (f *fakeRuns) ListActiveRuns(context.Context) ([]*domain.Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.Run
	for _, r := range f.runs {
		if !r.Status.Terminal() {
			cp := *r
			out = append(out, &cp)
		}
	}
	return out, nil
}

// fakeTap serves each run's canned PTY output once, refusing a later tap as
// ptyhost.Host does for a session already read to its end, and records which
// runs were tapped.
type fakeTap struct {
	mu     sync.Mutex
	output map[domain.RunID][]byte
	tapped map[domain.RunID]int
}

func (f *fakeTap) TapOutput(run domain.RunID) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tapped == nil {
		f.tapped = make(map[domain.RunID]int)
	}
	f.tapped[run]++
	if f.tapped[run] > 1 {
		return nil, ptyhost.ErrSessionEnded
	}
	return io.NopCloser(bytes.NewReader(f.output[run])), nil
}

func (f *fakeTap) taps(run domain.RunID) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tapped[run]
}

func newTestBus(t *testing.T) *events.InProc {
	t.Helper()
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatalf("NewInProc: %v", err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	return bus
}

type fakeResults struct {
	mu       sync.Mutex
	ended    map[domain.RunID]string
	sessions map[domain.RunID]string
	credits  []string
	// failFor makes AgentSession fail for a run; unhandled is what
	// SessionUnhandled was told.
	failFor   domain.RunID
	unhandled chan string
}

func (f *fakeResults) SessionUnhandled(run domain.RunID, part string, err error) {
	f.unhandled <- fmt.Sprintf("%s %s: %v", run, part, err)
}

func (f *fakeResults) UsageCredits(account domain.Account, agent string, using bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.credits = append(f.credits, fmt.Sprintf("%s %s %t", account, agent, using))
}

func (f *fakeResults) creditReports() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.credits)
}

func (f *fakeResults) AgentSession(run domain.RunID, account domain.Account, session string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if run == f.failFor {
		panic("session not handled")
	}
	if f.sessions == nil {
		f.sessions = make(map[domain.RunID]string)
	}
	f.sessions[run] = account.String() + " " + session
}

func (f *fakeResults) session(run domain.RunID) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sessions[run]
}

func (f *fakeResults) TurnEnded(run domain.RunID, message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ended == nil {
		f.ended = make(map[domain.RunID]string)
	}
	f.ended[run] = message
}

func (f *fakeResults) result(run domain.RunID) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	message, ok := f.ended[run]
	return message, ok
}

func startManager(t *testing.T, bus events.Bus, runs RunLookup, tap OutputTap) *fakeResults {
	t.Helper()
	results := &fakeResults{failFor: "run_failing", unhandled: make(chan string, 1)}
	m := NewManager(bus, runs, tap, results)
	if err := m.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return results
}

func publishRunning(t *testing.T, bus events.Bus, run domain.RunID) {
	t.Helper()
	_, err := bus.Publish(t.Context(), events.Event{
		WorkspaceID: "ws_1",
		RunID:       run,
		Payload:     events.RunStatusPayload{From: domain.RunProvisioning, To: domain.RunRunning},
	})
	if err != nil {
		t.Fatalf("publish session status: %v", err)
	}
}

// collect drains sub until want events arrived or the deadline passed.
func collect(t *testing.T, sub events.Subscription, want int, deadline time.Duration) []events.Event {
	t.Helper()
	var got []events.Event
	timeout := time.After(deadline)
	for len(got) < want {
		select {
		case e, ok := <-sub.Events():
			if !ok {
				t.Fatalf("subscription closed after %d of %d events", len(got), want)
			}
			got = append(got, e)
		case <-timeout:
			t.Fatalf("timed out with %d of %d events", len(got), want)
		}
	}
	return got
}

// TestManagerEndToEnd feeds the TTY-mangled fixture bytes through
// manager -> normalizer -> adapter -> bus and asserts the published
// envelopes: the full typed event sequence, scoped to the run's
// workspace and run IDs.
func TestManagerEndToEnd(t *testing.T) {
	data, err := os.ReadFile("testdata/claude_tty.jsonl")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	const (
		workspace = domain.WorkspaceID("ws_1")
		run       = domain.RunID("run_1")
	)
	bus := newTestBus(t)
	runs := &fakeRuns{runs: map[domain.RunID]*domain.Run{
		run: {ID: run, WorkspaceID: workspace, Harness: "claude", Mode: domain.LaunchHeadless, Status: domain.RunRunning},
	}}
	tap := &fakeTap{output: map[domain.RunID][]byte{run: data}}

	sub, err := bus.Subscribe(t.Context(), events.SubscribeOptions{
		Filter: events.Filter{Types: []events.Type{events.TypeAgentEvent, events.TypeRunCost}},
	})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer func() { _ = sub.Close() }()

	startManager(t, bus, runs, tap)
	publishRunning(t, bus, run)

	want := fixturePayloads()
	got := collect(t, sub, len(want), 5*time.Second)
	for i, e := range got {
		if e.WorkspaceID != workspace || e.RunID != run {
			t.Errorf("event %d scoped to %s/%s, want %s/%s", i, e.WorkspaceID, e.RunID, workspace, run)
		}
	}
	var payloads []events.Payload
	for _, e := range got {
		payloads = append(payloads, e.Payload)
	}
	assertPayloads(t, payloads, want)
}

func TestManagerReadsOnWhenOneRunsOutputFails(t *testing.T) {
	data, err := os.ReadFile("testdata/claude_clean.jsonl")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	const failing, other = domain.RunID("run_failing"), domain.RunID("run_other")
	bus := newTestBus(t)
	runs := &fakeRuns{runs: map[domain.RunID]*domain.Run{}}
	tap := &fakeTap{output: map[domain.RunID][]byte{failing: data, other: data}}
	for _, run := range []domain.RunID{failing, other} {
		runs.runs[run] = &domain.Run{ID: run, WorkspaceID: "ws_1", MemberID: "mem_1", Harness: "claude", Mode: domain.LaunchHeadless, Status: domain.RunRunning}
	}
	results := startManager(t, bus, runs, tap)
	publishRunning(t, bus, failing)
	if got, want := <-results.unhandled, "run_failing agent output: session not handled"; got != want {
		t.Errorf("told %q, want %q", got, want)
	}
	publishRunning(t, bus, other)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := results.result(other); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the other run's result was not handed over")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A supervisor keeps the PTY open after the agent exits. The session the
// agent named goes to the scheduler too, with the login it ran on, for a
// resume to take up.
func TestManagerHandsOverTheResultWhileThePTYStaysOpen(t *testing.T) {
	data, err := os.ReadFile("testdata/claude_clean.jsonl")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	const run = domain.RunID("run_1")
	output, input := io.Pipe()
	t.Cleanup(func() { _ = input.Close() })
	go func() { _, _ = input.Write(data) }()
	bus := newTestBus(t)
	runs := &fakeRuns{runs: map[domain.RunID]*domain.Run{
		run: {ID: run, WorkspaceID: "ws_1", MemberID: "mem_1", AccountLogin: "work", Harness: "claude", Mode: domain.LaunchHeadless, Status: domain.RunRunning},
	}}
	results := startManager(t, bus, runs, &pipeTap{r: output})
	publishRunning(t, bus, run)
	waitFor(t, "the session's result", func() bool {
		message, ok := results.result(run)
		return ok && message == "Fixed the backoff reset; the test suite passes."
	})
	if got, want := results.session(run), "mem_1/work b3e29e5a-0f1c-4c8e-a9d2-7f6e5d4c3b2a"; got != want {
		t.Fatalf("session handed over = %q, want %q", got, want)
	}
}

// TestManagerGracefulDegradation: runs without an adapter (unknown
// harness) and non-headless runs produce zero adapter events and are
// never tapped.
func TestManagerGracefulDegradation(t *testing.T) {
	const workspace = domain.WorkspaceID("ws_1")
	bus := newTestBus(t)
	runs := &fakeRuns{runs: map[domain.RunID]*domain.Run{
		"run_codex": {ID: "run_codex", WorkspaceID: workspace, Harness: "codex", Mode: domain.LaunchHeadless, Status: domain.RunRunning},
		"run_tui":   {ID: "run_tui", WorkspaceID: workspace, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning},
	}}
	tap := &fakeTap{output: map[domain.RunID][]byte{}}

	sub, err := bus.Subscribe(t.Context(), events.SubscribeOptions{
		Filter: events.Filter{Types: []events.Type{events.TypeAgentEvent, events.TypeRunCost}},
	})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer func() { _ = sub.Close() }()

	startManager(t, bus, runs, tap)
	publishRunning(t, bus, "run_codex")
	publishRunning(t, bus, "run_tui")
	publishRunning(t, bus, "run_gone") // unknown run: logged, not fatal

	select {
	case e := <-sub.Events():
		t.Fatalf("unexpected adapter event %#v", e)
	case <-time.After(200 * time.Millisecond):
	}
	if n := tap.taps("run_codex") + tap.taps("run_tui") + tap.taps("run_gone"); n != 0 {
		t.Errorf("%d taps opened, want 0", n)
	}
}

// TestManagerAttachesOnce: repeated running transitions (stall recovery)
// reuse the original tap while its pump is live.
func TestManagerAttachesOnce(t *testing.T) {
	const (
		workspace = domain.WorkspaceID("ws_1")
		run       = domain.RunID("run_1")
	)
	bus := newTestBus(t)
	runs := &fakeRuns{runs: map[domain.RunID]*domain.Run{
		run: {ID: run, WorkspaceID: workspace, Harness: "claude", Mode: domain.LaunchHeadless, Status: domain.RunRunning},
	}}
	// A tap that never ends: the pump stays live across transitions.
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	tap := &pipeTap{r: pr}

	startManager(t, bus, runs, tap)
	publishRunning(t, bus, run)
	waitFor(t, "first tap", func() bool { return tap.taps() == 1 })
	publishRunning(t, bus, run)

	time.Sleep(100 * time.Millisecond)
	if n := tap.taps(); n != 1 {
		t.Errorf("taps = %d, want 1", n)
	}
}

// TestManagerStartupScan: a headless run already running at Start (server
// restart reattaches sessions without republishing a running transition)
// is tapped by the startup store scan, with no run-status event at all.
func TestManagerStartupScan(t *testing.T) {
	data, err := os.ReadFile("testdata/claude_tty.jsonl")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	const (
		workspace = domain.WorkspaceID("ws_1")
		run       = domain.RunID("run_1")
	)
	bus := newTestBus(t)
	runs := &fakeRuns{runs: map[domain.RunID]*domain.Run{
		run:        {ID: run, WorkspaceID: workspace, Harness: "claude", Mode: domain.LaunchHeadless, Status: domain.RunRunning},
		"run_prov": {ID: "run_prov", WorkspaceID: workspace, Harness: "claude", Mode: domain.LaunchHeadless, Status: domain.RunProvisioning},
		"run_done": {ID: "run_done", WorkspaceID: workspace, Harness: "claude", Mode: domain.LaunchHeadless, Status: domain.RunFailed},
	}}
	tap := &fakeTap{output: map[domain.RunID][]byte{run: data}}

	sub, err := bus.Subscribe(t.Context(), events.SubscribeOptions{
		Filter: events.Filter{Types: []events.Type{events.TypeAgentEvent, events.TypeRunCost}},
	})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer func() { _ = sub.Close() }()

	startManager(t, bus, runs, tap) // no running event published

	want := fixturePayloads()
	got := collect(t, sub, len(want), 5*time.Second)
	var payloads []events.Payload
	for _, e := range got {
		payloads = append(payloads, e.Payload)
	}
	assertPayloads(t, payloads, want)
	if n := tap.taps("run_prov") + tap.taps("run_done"); n != 0 {
		t.Errorf("non-running sessions tapped %d times, want 0", n)
	}
}

// movedTap is a run's output across an account move: the old session's
// reader, then nothing once that session is stopped, then the replacement
// session's reader once it exists.
type movedTap struct {
	mu          sync.Mutex
	old         io.ReadCloser
	replacement io.ReadCloser
}

func (m *movedTap) TapOutput(domain.RunID) (io.ReadCloser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.old
	m.old = nil
	if next == nil {
		next, m.replacement = m.replacement, nil
	}
	if next == nil {
		return nil, io.ErrClosedPipe
	}
	return next, nil
}

// TestManagerScanTapsTheReplacementAfterALostAccountEvent: a move stops the
// old session, whose tap ends, and starts the replacement later. When its
// run.account event is lost, the next scan sees the run on another account
// than the one it was tapped on and taps the replacement.
func TestManagerScanTapsTheReplacementAfterALostAccountEvent(t *testing.T) {
	data, err := os.ReadFile("testdata/claude_tty.jsonl")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	const (
		workspace = domain.WorkspaceID("ws_1")
		run       = domain.RunID("run_1")
	)
	bus := newTestBus(t)
	runs := &fakeRuns{runs: map[domain.RunID]*domain.Run{
		run: {ID: run, WorkspaceID: workspace, MemberID: "mem_a", Harness: "claude", Mode: domain.LaunchHeadless, Status: domain.RunRunning},
	}}
	oldR, oldW := io.Pipe()
	tap := &movedTap{old: oldR}
	sub, err := bus.Subscribe(t.Context(), events.SubscribeOptions{
		Filter: events.Filter{Types: []events.Type{events.TypeAgentEvent, events.TypeRunCost}},
	})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer func() { _ = sub.Close() }()
	m := NewManager(bus, runs, tap, &fakeResults{})
	if err = m.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })

	_ = oldW.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		m.mu.Lock()
		ended := m.active[run] == nil
		m.mu.Unlock()
		if ended {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the old session's tap did not end")
		}
		time.Sleep(time.Millisecond)
	}
	// Scanned before the replacement exists, and again on the same account:
	// nothing to tap.
	m.scan(t.Context())
	runs.mu.Lock()
	runs.runs[run].AccountMemberID = "mem_b"
	runs.mu.Unlock()
	tap.mu.Lock()
	tap.replacement = io.NopCloser(bytes.NewReader(data))
	tap.mu.Unlock()
	m.scan(t.Context())

	want := fixturePayloads()
	var payloads []events.Payload
	for _, e := range collect(t, sub, len(want), 5*time.Second) {
		payloads = append(payloads, e.Payload)
	}
	assertPayloads(t, payloads, want)
}

// TestManagerScanTapsTheReplacementAfterALostLoginMove: a move between two
// logins of one member whose run.account event is lost, scanned while the
// old session's tap still reads, replaces that tap with the replacement's.
func TestManagerScanTapsTheReplacementAfterALostLoginMove(t *testing.T) {
	data, err := os.ReadFile("testdata/claude_tty.jsonl")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	const (
		workspace = domain.WorkspaceID("ws_1")
		run       = domain.RunID("run_1")
	)
	bus := newTestBus(t)
	runs := &fakeRuns{runs: map[domain.RunID]*domain.Run{
		run: {ID: run, WorkspaceID: workspace, MemberID: "mem_a", Harness: "claude", Mode: domain.LaunchHeadless, Status: domain.RunRunning},
	}}
	oldR, oldW := io.Pipe()
	defer func() { _ = oldW.Close() }()
	tap := &movedTap{old: oldR}
	sub, err := bus.Subscribe(t.Context(), events.SubscribeOptions{
		Filter: events.Filter{Types: []events.Type{events.TypeAgentEvent, events.TypeRunCost}},
	})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer func() { _ = sub.Close() }()
	m := NewManager(bus, runs, tap, &fakeResults{})
	if err = m.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })

	runs.mu.Lock()
	runs.runs[run].AccountLogin = "lgn-second0000"
	runs.mu.Unlock()
	tap.mu.Lock()
	tap.replacement = io.NopCloser(bytes.NewReader(data))
	tap.mu.Unlock()
	m.scan(t.Context())

	want := fixturePayloads()
	var payloads []events.Payload
	for _, e := range collect(t, sub, len(want), 5*time.Second) {
		payloads = append(payloads, e.Payload)
	}
	assertPayloads(t, payloads, want)
}

type pipeTap struct {
	mu sync.Mutex
	n  int
	r  io.ReadCloser
}

func (p *pipeTap) TapOutput(domain.RunID) (io.ReadCloser, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.n++
	return p.r, nil
}

func (p *pipeTap) taps() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.n
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// A usage limit read from a session's output names the account and login
// that session was tapped on, so the scheduler can drop one a replaced
// container reports after a move.
func TestManagerNamesTheLoginAUsageLimitWasReportedOn(t *testing.T) {
	data, err := os.ReadFile("testdata/claude_usage_limit.jsonl")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	const run = domain.RunID("run_1")
	bus := newTestBus(t)
	runs := &fakeRuns{runs: map[domain.RunID]*domain.Run{
		run: {ID: run, WorkspaceID: "ws_1", Harness: "claude", Mode: domain.LaunchHeadless, Status: domain.RunRunning,
			AccountMemberID: "mem_a", AccountLogin: "lgn-second0000"},
	}}
	sub, err := bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRunUsageLimit}}})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer func() { _ = sub.Close() }()
	startManager(t, bus, runs, &fakeTap{output: map[domain.RunID][]byte{run: data}})
	publishRunning(t, bus, run)
	limit, ok := collect(t, sub, 1, 5*time.Second)[0].Payload.(events.RunUsageLimitPayload)
	if !ok || limit.Account != "mem_a" || limit.Login != "lgn-second0000" || limit.Message == "" {
		t.Fatalf("usage limit = %+v; want it on mem_a's lgn-second0000", limit)
	}
}

// A Background session's rate limit reports say whether it spends usage
// credits, on the account and login its output was tapped on.
func TestManagerReportsUsageCredits(t *testing.T) {
	const run = domain.RunID("run_1")
	const output = `{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","overageStatus":"allowed","isUsingOverage":true},"session_id":"s1"}
{"type":"assistant","message":{"content":[]}}
{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","isUsingOverage":false},"session_id":"s1"}
`
	bus := newTestBus(t)
	runs := &fakeRuns{runs: map[domain.RunID]*domain.Run{
		run: {ID: run, WorkspaceID: "ws_1", Harness: "claude", Mode: domain.LaunchHeadless, Status: domain.RunRunning,
			AccountMemberID: "mem_a", AccountLogin: "lgn-second0000"},
	}}
	results := startManager(t, bus, runs, &fakeTap{output: map[domain.RunID][]byte{run: []byte(output)}})
	publishRunning(t, bus, run)
	want := []string{"mem_a/lgn-second0000 claude true", "mem_a/lgn-second0000 claude false"}
	waitFor(t, "both reports", func() bool { return len(results.creditReports()) >= len(want) })
	if got := results.creditReports(); !slices.Equal(got, want) {
		t.Fatalf("reports = %q; want %q", got, want)
	}
}
