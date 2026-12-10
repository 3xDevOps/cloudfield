package scheduler

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// At the live session limit a launch is refused, and so is the relaunch of
// a closed session, before the relaunch changes anything of it. A session
// whose sandbox is gone does not count.
func TestLiveSessionLimitRefusesLaunchAndRelaunch(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) { cfg.RunContainerTTL = time.Hour })
	ctx := t.Context()
	closed, _ := e.launchFake(t, "closed")
	if err := e.sched.CloseRun(ctx, closed.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, closed.ID, domain.RunMerged)
	open, _ := e.launchFake(t, "open")
	if err := e.db.SetMaxLiveSessionsPerMember(ctx, "", 1); err != nil {
		t.Fatal(err)
	}

	const want = "Ada has 1 live session, the limit; close one or ask a super admin"
	if _, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "one more", "fake", domain.LaunchTUI); err == nil || err.Error() != want {
		t.Fatalf("Launch at the limit = %v; want %q", err, want)
	}
	if _, err := e.sched.Relaunch(ctx, closed.ID, e.member.ID); err == nil || err.Error() != want {
		t.Fatalf("Relaunch at the limit = %v; want %q", err, want)
	}
	e.sched.mu.Lock()
	relaunched := e.sched.runs[closed.ID].relaunchedAt
	e.sched.mu.Unlock()
	if !relaunched.IsZero() {
		t.Fatalf("the refused relaunch marked the session relaunched at %s", relaunched)
	}
	if r, err := e.db.GetRun(ctx, closed.ID); err != nil || r.Status != domain.RunMerged {
		t.Fatalf("closed session after the refused relaunch = %+v, %v; want it still merged", r, err)
	}

	if err := e.db.SetRunSandboxReleased(ctx, open.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if r, err := e.sched.Relaunch(ctx, closed.ID, e.member.ID); err != nil || r.Status != domain.RunNeedsAttention {
		t.Fatalf("Relaunch beside a session with no sandbox = %+v, %v; want it open", r, err)
	}
}

// limitRaceStore lets every check before the row's own pass, as when an
// admin lowers the limit just after them, and has launches waiting.
type limitRaceStore struct {
	store.Store
}

func (limitRaceStore) CheckLiveSessionLimit(context.Context, domain.MemberID) error { return nil }

func (limitRaceStore) OpenLaunchIntents(context.Context) (int, error) { return 1, nil }

// A claim of the spare that the limit refuses ends the launch with the
// limit, and never sends it to wait behind other launches.
func TestTheLimitRefusingASpareClaimRefusesTheLaunch(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	if err := e.db.SetMaxLiveSessionsPerMember(t.Context(), "", 1); err != nil {
		t.Fatal(err)
	}
	e.sched.cfg.Store = limitRaceStore{Store: e.sched.cfg.Store}
	_, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong again", "claude", domain.LaunchACP, domain.LaunchOptions{Queue: true})
	var limit *store.LiveSessionLimitError
	if !errors.As(err, &limit) {
		t.Fatalf("launch whose spare claim the limit refused = %v; want the limit", err)
	}
	waitFor(t, "the refused spare to go", func() bool {
		_, err := e.db.WithSpares().GetRun(t.Context(), spare)
		return errors.Is(err, store.ErrNotFound)
	})
}

// A relaunch the row's own check refuses leaves the closed session as it
// was: no relaunch time, and its waits still on.
func TestARelaunchTheRowRefusesLeavesTheSessionAsItWas(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) { cfg.RunContainerTTL = time.Hour })
	ctx := t.Context()
	waits := &recordedWaits{}
	e.sched.UseRunWaits(waits)
	closed, _ := e.launchFake(t, "closed")
	if err := e.sched.CloseRun(ctx, closed.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, closed.ID, domain.RunMerged)
	e.launchFake(t, "open")
	if err := e.db.SetMaxLiveSessionsPerMember(ctx, "", 1); err != nil {
		t.Fatal(err)
	}
	e.sched.cfg.Store = limitRaceStore{Store: e.db}
	var limit *store.LiveSessionLimitError
	if _, err := e.sched.Relaunch(ctx, closed.ID, e.member.ID); !errors.As(err, &limit) {
		t.Fatalf("Relaunch the row refuses = %v; want the limit", err)
	}
	e.sched.mu.Lock()
	relaunched := e.sched.runs[closed.ID].relaunchedAt
	e.sched.mu.Unlock()
	if !relaunched.IsZero() {
		t.Fatalf("the refused relaunch left the session relaunched at %s", relaunched)
	}
	if sc, err := e.sched.readSidecar(closed.ID); err != nil || sc.RelaunchedAt != nil {
		t.Fatalf("sidecar after the refused relaunch = %+v, %v; want no relaunch time", sc.RelaunchedAt, err)
	}
	if ended := waits.ended(); len(ended) != 0 {
		t.Fatalf("the refused relaunch ended the waits of %v", ended)
	}
}

type recordedWaits struct {
	mu   sync.Mutex
	runs []domain.RunID
}

func (w *recordedWaits) EndRunWaits(_ context.Context, run domain.RunID, _ string, _ time.Time) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.runs = append(w.runs, run)
	return nil
}

func (w *recordedWaits) ended() []domain.RunID {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.runs
}
