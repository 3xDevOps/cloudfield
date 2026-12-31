package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/ctxlock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

type roomNotes struct {
	mu     sync.Mutex
	bodies []string
}

func (n *roomNotes) post(_ context.Context, _ *domain.Run, body, _ string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.bodies = append(n.bodies, body)
	return nil
}

func (n *roomNotes) all() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.bodies)
}

func newSubscriptionEnv(t *testing.T, mutate func(*Config)) (*accountEnv, *acpRuntime, *roomNotes) {
	t.Helper()
	rt := newACPRuntime(t)
	e := newAccountEnv(t, func(cfg *Config) {
		cfg.Runtime = rt
		// The updater creates its container from a goroutine of its own,
		// which would land among the creates these tests count or time.
		cfg.HarnessUpdateDisabled = true
		mutate(cfg)
	})
	rt.images = e.rt.images
	e.rt = rt.fakeRuntime
	for _, name := range []string{"claude", "fake-claude", "acp-mock"} {
		installAgent(t, e.adaHome, name, ".local/bin/"+name, "")
	}
	notes := &roomNotes{}
	e.sched.UseSubscriptionServices(SubscriptionServices{
		AuthorizationMu: &ctxlock.Mutex{},
		Note:            notes.post,
	})
	return e, rt, notes
}

func enhancedClaude(cfg *Config) {
	cfg.Harnesses["claude"] = HarnessSpec{TUIArgs: []string{"fake-claude", "{task}"}, ACPArgs: []string{"acp-mock"}}
}

func TestUsageLimitKeepsPersonalLogin(t *testing.T) {
	t.Parallel()
	e, _, notes, usage, second := newLoginMoveEnv(t, enhancedClaude)
	first := domain.AccountOf(e.member.ID)
	usage.set(first, 100)
	usage.set(second, 10)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	sandbox := e.rt.byName(string(run.ID))
	if _, err = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptUsageLimit}, false, nil); err != nil && !usageLimited(err) {
		t.Fatal(err)
	}
	got := e.waitSpent(t, run.ID)
	if got.Reason != "Usage limit reached on Ada's account" || got.Account() != first || e.rt.byName(string(run.ID)) != sandbox || len(notes.all()) != 0 {
		t.Fatalf("after the usage limit: %+v, notes %v; want the original login and sandbox", got, notes.all())
	}
}

// droppingSub delivers one event after reporting that it dropped older ones.
type droppingSub struct{ ch chan events.Event }

func (d droppingSub) Events() <-chan events.Event { return d.ch }
func (droppingSub) Dropped() uint64               { return 1 }
func (droppingSub) Err() error                    { return nil }
func (droppingSub) Close() error                  { return nil }

// recordingBus answers every subscription with a dropping one and records
// the options it was asked for.
type recordingBus struct {
	events.Bus
	mu   sync.Mutex
	opts []events.SubscribeOptions
}

func (b *recordingBus) Subscribe(_ context.Context, opts events.SubscribeOptions) (events.Subscription, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.opts = append(b.opts, opts)
	sub := droppingSub{ch: make(chan events.Event, 1)}
	sub.ch <- events.Event{Seq: 50}
	return sub, nil
}

// A usage-limit stream that drops events before any was handled replays
// from where the log stood when the stream began, not from the next event.
func TestUsageLimitStreamReplaysADropBeforeTheFirstLimit(t *testing.T) {
	t.Parallel()
	bus := &recordingBus{}
	s := &Scheduler{cfg: Config{Bus: bus, EventSeq: func(context.Context) (uint64, error) { return 41, nil }}}
	first, err := bus.Subscribe(t.Context(), events.SubscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.watchUsageLimits(ctx, first, 41)
	}()
	waitFor(t, "the resubscription", func() bool {
		bus.mu.Lock()
		defer bus.mu.Unlock()
		return len(bus.opts) >= 2
	})
	cancel()
	<-done
	bus.mu.Lock()
	defer bus.mu.Unlock()
	if got := bus.opts[1]; !got.Replay || got.AfterSeq != 41 {
		t.Fatalf("resubscribed with %+v, want replay after 41", got)
	}
}

// A move owed for a usage limit that another move has since acted on does
// nothing: no claim and no report, so a run that already moved on is left
// alone.
func TestStaleUsageLimitMoveDoesNothing(t *testing.T) {
	t.Parallel()
	e, _, notes := newSubscriptionEnv(t, func(cfg *Config) { delete(cfg.Harnesses, "claude") })
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	e.sched.reportStandardLimit(entry, "You've hit your session limit · resets 3pm (UTC)")
	row, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil || row.Status != domain.RunRunning || row.AccountMemberID != e.member.ID || len(notes.all()) != 0 {
		t.Fatalf("run = %+v, %v, notes %v; want it untouched", row, err, notes.all())
	}
}

// failingSub ends at once with an error, as a replay whose log read fails.
type failingSub struct{ ch chan events.Event }

func (f failingSub) Events() <-chan events.Event { return f.ch }
func (failingSub) Dropped() uint64               { return 0 }
func (failingSub) Err() error                    { return errors.New("read the event log: disk I/O error") }
func (failingSub) Close() error                  { return nil }

type failingBus struct {
	events.Bus
	mu    sync.Mutex
	count int
}

func (b *failingBus) Subscribe(context.Context, events.SubscribeOptions) (events.Subscription, error) {
	b.mu.Lock()
	b.count++
	b.mu.Unlock()
	ch := make(chan events.Event)
	close(ch)
	return failingSub{ch: ch}, nil
}

// A usage-limit stream that keeps failing is retried with a growing delay,
// not in a hot loop.
func TestFailingUsageLimitStreamBacksOff(t *testing.T) {
	t.Parallel()
	bus := &failingBus{}
	s := &Scheduler{cfg: Config{Bus: bus, EventSeq: func(context.Context) (uint64, error) { return 7, nil }}}
	first, err := bus.Subscribe(t.Context(), events.SubscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	s.watchUsageLimits(ctx, first, 7)
	bus.mu.Lock()
	defer bus.mu.Unlock()
	if bus.count > 6 {
		t.Fatalf("%d subscriptions in half a second; want a growing delay between them", bus.count)
	}
}

func TestStartStoppedDuringTheEventLogReadIsClean(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		read func(context.Context, context.CancelFunc) (uint64, error)
		want string
	}{
		{"shutdown", func(ctx context.Context, cancel context.CancelFunc) (uint64, error) {
			cancel()
			return 0, fmt.Errorf("events: read last seq: %w", ctx.Err())
		}, ""},
		{"failed read", func(context.Context, context.CancelFunc) (uint64, error) {
			return 0, errors.New("events: read last seq: disk I/O error")
		}, "scheduler: read the event log's position: events: read last seq: disk I/O error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			e := newTestEnv(t, func(cfg *Config) {
				cfg.EventSeq = func(ctx context.Context) (uint64, error) { return tc.read(ctx, cancel) }
			})
			err := e.sched.Start(ctx)
			if got := fmt.Sprint(err); (tc.want == "" && err != nil) || (tc.want != "" && got != tc.want) {
				t.Fatalf("Start = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestStandardLimitAfterProbe(t *testing.T) {
	for _, action := range []string{"turn", "recheck"} {
		t.Run(action, func(t *testing.T) {
			e, _, _ := newSubscriptionEnv(t, func(cfg *Config) { delete(cfg.Harnesses, "claude") })
			run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", domain.LaunchTUI)
			if err != nil {
				t.Fatal(err)
			}
			s := e.sched
			s.mu.Lock()
			entry := s.runs[run.ID]
			entry.usageLimit = "limit"
			if action == "recheck" {
				entry.finalizing, entry.moving, entry.moveFrom = true, true, entry.containerID
			}
			s.mu.Unlock()
			if action == "turn" {
				if _, err := s.applyAgentReport(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, TurnStart: true}); err != nil {
					t.Fatal(err)
				}
			}
			s.applyStandardLimit(entry, "limit", "stopped")
			s.mu.Lock()
			defer s.mu.Unlock()
			if action == "turn" && (entry.agentReport.State != agentstatus.Working || entry.usageLimit != "") {
				t.Fatal("old limit stopped a newer turn")
			}
			if action == "recheck" {
				entry.moving, entry.finalizing = false, false
				if entry.usageHeld == nil || entry.usageHeld.Reason != "limit" {
					t.Fatal("recheck lost the limit")
				}
			}
		})
	}
}

func TestHeadlessLimitDuringRecheck(t *testing.T) {
	e := newTestEnv(t, nil)
	s := e.sched
	entry := &supervised{runID: "run-test", launchMode: domain.LaunchHeadless, moving: true, rechecking: true}
	s.mu.Lock()
	s.runs[entry.runID] = entry
	s.mu.Unlock()
	s.markUsageLimit(entry.runID, events.RunUsageLimitPayload{Message: "limit"})
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.runs, entry.runID)
	if entry.usageLimit != "limit" {
		t.Fatal("recheck lost the headless limit")
	}
}
