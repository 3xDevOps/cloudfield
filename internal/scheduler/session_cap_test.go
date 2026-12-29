package scheduler

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// At the live session limit a launch is refused, and so is the relaunch of
// a closed session, before the relaunch changes anything of it. A session
// whose sandbox is gone does not count.
func TestLiveSessionLimitRefusesLaunchAndRelaunch(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	closed, _ := e.launchFake(t, "closed")
	if err := e.sched.CloseRun(ctx, closed.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, closed.ID, domain.RunMerged)
	waitEnded(t, e.sched, closed.ID)
	open, _ := e.launchFake(t, "open")
	if err := e.db.SetMaxLiveSessionsPerMember(ctx, "", 1); err != nil {
		t.Fatal(err)
	}

	const want = "Ada has 1 live session, the limit; close one or ask a super admin"
	if _, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "one more", "fake", domain.LaunchTUI); err == nil || err.Error() != want {
		t.Fatalf("Launch at the limit = %v; want %q", err, want)
	}
	var limit *store.LiveSessionLimitError
	if _, err := e.sched.Relaunch(ctx, closed.ID, e.member.ID); !errors.As(err, &limit) || !strings.HasSuffix(err.Error(), want) {
		t.Fatalf("Relaunch at the limit = %v; want %q", err, want)
	}
	refusedChangedNothing(t, e, closed.ID)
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
	e := newTestEnv(t, nil)
	ctx := t.Context()
	waits := &recordedWaits{}
	e.sched.UseRunWaits(waits)
	closed, _ := e.launchFake(t, "closed")
	if err := e.sched.CloseRun(ctx, closed.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, closed.ID, domain.RunMerged)
	waitEnded(t, e.sched, closed.ID)
	e.launchFake(t, "open")
	if err := e.db.SetMaxLiveSessionsPerMember(ctx, "", 1); err != nil {
		t.Fatal(err)
	}
	e.sched.cfg.Store = limitRaceStore{Store: e.db}
	var limit *store.LiveSessionLimitError
	if _, err := e.sched.Relaunch(ctx, closed.ID, e.member.ID); !errors.As(err, &limit) {
		t.Fatalf("Relaunch the row refuses = %v; want the limit", err)
	}
	refusedChangedNothing(t, e, closed.ID)
	if ended := waits.ended(); len(ended) != 0 {
		t.Fatalf("the refused relaunch ended the waits of %v", ended)
	}
}

// refusedChangedNothing checks that a refused relaunch left run with no
// record, in memory or on disk.
func refusedChangedNothing(t *testing.T, e *testEnv, run domain.RunID) {
	t.Helper()
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	e.sched.mu.Unlock()
	if _, err := os.Stat(e.sched.sidecarPath(run)); entry != nil || !os.IsNotExist(err) {
		t.Fatalf("after the refused relaunch: record %v, record file %v; want neither", entry, err)
	}
}

type recordedWaits struct {
	mu     sync.Mutex
	runs   []domain.RunID
	exited []domain.RunID
	line   string
	told   []domain.RunID
}

func (w *recordedWaits) TerminalExited(run domain.RunID) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.exited = append(w.exited, run)
}

func (w *recordedWaits) EndRunWaits(_ context.Context, run domain.RunID, _ string, _ time.Time) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.runs = append(w.runs, run)
	return nil
}

func (w *recordedWaits) HeldLine(context.Context, domain.RunID) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.line, nil
}

func (w *recordedWaits) hold(line string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.line = line
}

func (w *recordedWaits) PromptAccepted(_ context.Context, run domain.RunID) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.told = append(w.told, run)
	return nil
}

func (w *recordedWaits) prompted() []domain.RunID {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.told)
}

func (w *recordedWaits) ended() []domain.RunID {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.runs
}
