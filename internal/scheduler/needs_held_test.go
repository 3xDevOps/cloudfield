package scheduler

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/cost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/push"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"github.com/cloudfield-ai/cloudfield/internal/watch"
)

// waitingNeed is the body a reader gives a needs-you row with no open
// request.
const waitingNeed = "Waiting for your reply"

// launchWithPermission launches a run whose agent has a permission request
// open, and waits for its row to need a member.
func launchWithPermission(t *testing.T, e *testEnv) (*domain.Run, *fakeContainer) {
	t.Helper()
	run, c := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if err := e.sched.ReportAgentState(t.Context(), run.ID, permissionInput("open")); err != nil {
		t.Fatal(err)
	}
	quietFor(t, e)
	if row := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention); row.Activity != domain.ActivityNeedsYou {
		t.Fatalf("activity = %s, want needs you", row.Activity)
	}
	return run, c
}

// exitInCommit exits c and returns once finalize is held in its commit of
// the results, with the row still the live one. release lets it go on.
func exitInCommit(t *testing.T, e *testEnv, c *fakeContainer) (release func()) {
	t.Helper()
	var entered sync.Once
	inCommit := make(chan struct{})
	held := make(chan struct{})
	e.git.commitHook = func(domain.RunID, string) {
		entered.Do(func() { close(inCommit) })
		<-held
	}
	c.exitNow(0)
	select {
	case <-inCommit:
	case <-time.After(waitTimeout):
		t.Fatal("finalize never reached its commit")
	}
	return sync.OnceFunc(func() { close(held) })
}

// A watched session whose only need is a permission request exits; while
// finalize commits its results, the row still needs a member and the
// request is gone. A watch evaluation then records nothing: nobody can
// answer.
func TestAWatchDuringAnExitRecordsNoReply(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, func(cfg *Config) { cfg.StallThreshold = time.Hour })
	ctx := t.Context()
	run, c := launchWithPermission(t, e)
	svc, err := watch.New(watch.Config{Store: storetest.Unscoped{DB: e.db}, Bus: e.bus, Runs: e.sched})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	created, err := svc.Create(ctx, e.member.ID, protocol.WatchCreateParams{
		Target:     protocol.WatchTarget{Kind: protocol.WatchTargetRun, RunID: string(run.ID)},
		Conditions: []string{protocol.WatchNeedsYou},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	notices := func() []string {
		got, gerr := svc.Get(ctx, e.member.ID, created.Watch.ID)
		if gerr != nil {
			t.Fatalf("Get: %v", gerr)
		}
		var bodies []string
		for _, n := range got.Notifications {
			bodies = append(bodies, n.Body)
		}
		return bodies
	}
	if got := notices(); !slices.Equal(got, []string{"Permission requested, answer in the terminal"}) {
		t.Fatalf("notices before the exit = %q", got)
	}

	release := exitInCommit(t, e, c)
	defer release()
	if row, gerr := e.db.GetRun(ctx, run.ID); gerr != nil || row.Activity != domain.ActivityNeedsYou {
		t.Fatalf("row in the exit = %+v, %v; want it still needing a member", row, gerr)
	}
	label := "evaluate in the exit"
	if _, err = svc.Update(ctx, e.member.ID, protocol.WatchUpdateParams{WatchID: created.Watch.ID, Label: &label}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got := notices(); slices.Contains(got, waitingNeed) {
		t.Fatalf("notices = %q: a reply was asked of a session whose agent had exited", got)
	}
	release()
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
}

// needSink is a push sink that records what it hears.
type needSink struct{ heard chan string }

func (s *needSink) Need(_ context.Context, _ *domain.Run, n push.Need) error {
	s.heard <- "need: " + n.Body
	return nil
}

func (s *needSink) Clear(context.Context, domain.RunID, string) error {
	s.heard <- "clear"
	return nil
}

func (s *needSink) Notice(context.Context, domain.MemberID, push.Notice) error { return nil }

// expect waits for want, failing on any need heard before it.
func (s *needSink) expect(t *testing.T, want string) {
	t.Helper()
	deadline := time.After(waitTimeout)
	for {
		select {
		case got := <-s.heard:
			if got == want {
				return
			}
			if strings.HasPrefix(got, "need: ") {
				t.Fatalf("push heard %q waiting for %q", got, want)
			}
		case <-deadline:
			t.Fatalf("push never heard %q", want)
		}
	}
}

func startPush(t *testing.T, e *testEnv) *needSink {
	t.Helper()
	return startPushOn(t, e, e.sched)
}

// startPushOn is startPush reading runs' requests.
func startPushOn(t *testing.T, e *testEnv, runs push.Runs) *needSink {
	t.Helper()
	costs, err := cost.New(cost.Config{Store: e.db, Bus: e.bus})
	if err != nil {
		t.Fatal(err)
	}
	if err = costs.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = costs.Close() })
	svc, err := push.New(push.Config{Store: storetest.Unscoped{DB: e.db}, Bus: e.bus, Runs: runs, Budgets: costs,
		KeyPath: filepath.Join(t.TempDir(), "vapid_key.pem"), Quiet: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	sink := &needSink{heard: make(chan string, 64)}
	svc.UseSink(sink)
	if err = svc.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return sink
}

// The owner's devices are not asked for a reply by a session whose agent
// exited with a request open: a read while finalize commits clears the
// request's notification.
func TestPushDuringAnExitAnnouncesNoReply(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, func(cfg *Config) { cfg.StallThreshold = time.Hour })
	sink := startPush(t, e)
	run, c := launchWithPermission(t, e)
	sink.expect(t, "need: Permission: answer in the terminal")

	release := exitInCommit(t, e, c)
	defer release()
	if _, err := e.bus.Publish(t.Context(), events.Event{WorkspaceID: e.ws.ID, RunID: run.ID, Payload: events.RunStatusPayload{
		From: domain.RunNeedsAttention, To: domain.RunNeedsAttention, Activity: domain.ActivityNeedsYou,
	}}); err != nil {
		t.Fatal(err)
	}
	sink.expect(t, "clear")
	release()
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	for len(sink.heard) > 0 {
		if got := <-sink.heard; strings.HasPrefix(got, "need: ") {
			t.Fatalf("push heard %q after the exit", got)
		}
	}
}
