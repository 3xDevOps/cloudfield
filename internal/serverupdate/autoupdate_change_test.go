package serverupdate

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A super admin who sets "idle" while an update downloads under "available"
// keeps the sessions the old rule would have restarted under: the swap is
// undone and the update waits for the next poll, which judges it as idle.
func TestSettingChangedDuringTheDownloadIsHonoured(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.setAutoUpdate(t, store.AutoUpdateAvailable)
	e.svc.checkAndSchedule(t.Context())
	e.phase(t)
	calls := 0
	e.svc.cfg.Busy = func(context.Context) domain.ServerBusy {
		calls++
		if calls == 2 {
			e.setAutoUpdate(t, store.AutoUpdateIdle)
		}
		return domain.ServerBusy{Runs: 3, Shells: 1}
	}
	e.svc.Tick(t.Context())
	if calls < 2 {
		t.Fatalf("busy was read %d times, want the re-check after the download", calls)
	}
	if got := e.read(t, e.self); got != "the old binary" {
		t.Fatal("the update restarted working sessions after the setting changed to idle")
	}
	e.wantPending(t, "v0.9.0-nightly.13", ServerActor)
	e.svc.Tick(t.Context())
	if got := e.read(t, e.self); got != "the old binary" {
		t.Fatal("the update applied under the idle rule on a busy server")
	}
	if st := e.status(t); st.Pending == nil || st.Pending.Rule != protocol.AutoUpdateIdle || st.Waiting == nil {
		t.Fatalf("status = %+v, want the update waiting under the idle rule", st)
	}
}

// The failure of the server's own update does not clear an update a member
// scheduled in its place during the preflight.
func TestFailedScheduledUpdateLeavesItsReplacementPending(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.svc.checkAndSchedule(t.Context())
	e.phase(t)
	server := *e.pending(t)
	replacement := store.PendingServerUpdate{Version: "v0.9.0-nightly.14", RequestedBy: "mem_a", RequestedAt: e.now.Add(time.Minute)}
	if err := e.db.SetPendingServerUpdate(t.Context(), &replacement); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.fail(t.Context(), server, true, ErrPreflight); err == nil {
		t.Fatal("fail returned no error")
	}
	e.wantPending(t, "v0.9.0-nightly.14", "mem_a")
	if p := e.phase(t); p.Phase != events.ServerUpdateFailed || p.Version != server.Version || p.Rule != protocol.AutoUpdateIdle {
		t.Fatalf("phase = %+v, want the server's update failed under the idle rule", p)
	}
}

// Nothing is scheduled or prompted behind an update that is past its last
// cancel and about to restart the server.
func TestNothingIsScheduledBehindACommittedUpdate(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	if !e.svc.claim("v0.9.0-nightly.13") {
		t.Fatal("claim the update slot")
	}
	e.svc.setCommitted()
	e.svc.checkAndSchedule(t.Context())
	e.wantPending(t, "", "")
	e.noPhase(t)
	e.svc.release()
}

// An off server's prompt is what its check would still take: a release
// whose update a member tried and failed is not prompted for again, and a
// server with release checks off prompts for nothing. A prompted release
// costs no second preflight.
func TestPromptFollowsWhatTheServerWouldTake(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.setAutoUpdate(t, store.AutoUpdateOff)
	e.svc.checkAndSchedule(t.Context())
	e.phase(t)
	if st := e.status(t); st.Prompt != "v0.9.0-nightly.13" {
		t.Fatalf("prompt = %q, want nightly.13", st.Prompt)
	}

	// The release's assets become unreachable: a prompted release is not
	// preflighted again, so nothing fails and nothing is declined.
	e.setUnavailable("cloudfield-linux-arm64")
	for range maxRetries + 1 {
		e.now = e.now.Add(checkInterval + time.Minute)
		e.svc.checkAndSchedule(t.Context())
	}
	if st := e.status(t); st.Prompt != "v0.9.0-nightly.13" || st.Declined != nil || st.ScheduleError != "" {
		t.Fatalf("status = %+v, want the prompt kept with nothing declined", st)
	}
	e.heal()

	t.Setenv(selfupdate.OptOutEnv, "1")
	if st := e.status(t); st.Prompt != "" {
		t.Fatalf("prompt with release checks off = %q, want none", st.Prompt)
	}
	t.Setenv(selfupdate.OptOutEnv, "")

	if err := e.db.SetLastServerUpdate(t.Context(), store.ServerUpdateAttempt{Version: "v0.9.0-nightly.13", Outcome: store.ServerUpdateFailed, Detail: "x", At: e.now}); err != nil {
		t.Fatal(err)
	}
	if st := e.status(t); st.Prompt != "" {
		t.Fatalf("prompt after the release failed to apply = %q, want none", st.Prompt)
	}
}

// Setting the value it already has runs nothing, and a release whose
// schedule is failing keeps to its backoff whatever the setting changes to.
func TestSetAutoUpdateDoesNotBypassTheBackoff(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.setUnavailable("cloudfield-linux-arm64")
	e.svc.checkAndSchedule(t.Context())
	if st := e.status(t); st.ScheduleError == "" {
		t.Fatal("the unreachable asset did not fail the schedule")
	}
	if err := e.svc.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.svc.Close() })
	for _, mode := range []string{protocol.AutoUpdateAvailable, protocol.AutoUpdateIdle, protocol.AutoUpdateAvailable, protocol.AutoUpdateIdle} {
		if _, err := e.svc.SetAutoUpdate(t.Context(), "mem_a", protocol.ServerAutoUpdateSetParams{AutoUpdate: mode}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if st := e.status(t); st.Declined != nil || !strings.Contains(st.ScheduleError, "v0.9.0-nightly.13") {
		t.Fatalf("status = %+v, want the one failure kept and nothing declined", st)
	}
}

// After a starting session undid an attempt under "available", the feed is
// told the update is scheduled again, and the next attempt waits 5 minutes
// so a server that launches all the time does not download every poll.
func TestAvailableRulePausesAfterAStartingSessionUndidAnAttempt(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.setAutoUpdate(t, store.AutoUpdateAvailable)
	e.svc.checkAndSchedule(t.Context())
	e.phase(t)
	calls := 0
	e.svc.cfg.Busy = func(context.Context) domain.ServerBusy {
		calls++
		if calls == 2 {
			return domain.ServerBusy{Runs: 1, Starting: 1}
		}
		return domain.ServerBusy{}
	}
	e.svc.Tick(t.Context())
	for _, want := range []events.ServerUpdatePhase{events.ServerUpdatePreflight, events.ServerUpdateApplying, events.ServerUpdateScheduled} {
		if p := e.phase(t); p.Phase != want || p.Rule != protocol.AutoUpdateAvailable {
			t.Fatalf("phase = %+v, want %s under the available rule", p, want)
		}
	}
	e.underSystemd = true
	e.svc.Tick(t.Context())
	e.noPhase(t)
	if got := e.read(t, e.self); got != "the old binary" || calls != 2 {
		t.Fatalf("binary %q after %d busy reads, want no attempt during the pause", got, calls)
	}
	if st := e.status(t); st.Waiting == nil || st.Waiting.RetryAt != e.now.Add(retryPause).UTC().Format(time.RFC3339) {
		t.Fatalf("waiting = %+v, want the next attempt 5 minutes out", st.Waiting)
	}
	// A second undone attempt doubles the pause.
	e.now = e.now.Add(retryPause + time.Second)
	calls = 0
	e.svc.Tick(t.Context())
	for range 3 {
		e.phase(t)
	}
	if st := e.status(t); st.Waiting == nil || st.Waiting.RetryAt != e.now.Add(2*retryPause).UTC().Format(time.RFC3339) {
		t.Fatalf("waiting = %+v, want the next attempt 10 minutes out", st.Waiting)
	}
	e.now = e.now.Add(2*retryPause + time.Second)
	calls = 3
	e.svc.Tick(t.Context())
	if got := e.read(t, e.self); got != newServerBinary {
		t.Fatal("the update did not apply after the pause")
	}
}

// The pause belongs to the request whose attempt was taken back: a member's
// request for the same release is not held by the server's own pause.
func TestPauseDoesNotHoldAMembersRequestForTheSameRelease(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.setAutoUpdate(t, store.AutoUpdateAvailable)
	e.svc.checkAndSchedule(t.Context())
	e.phase(t)
	calls := 0
	e.svc.cfg.Busy = func(context.Context) domain.ServerBusy {
		calls++
		if calls == 2 {
			return domain.ServerBusy{Runs: 1, Starting: 1}
		}
		return domain.ServerBusy{}
	}
	e.svc.Tick(t.Context())
	for range 3 {
		e.phase(t)
	}
	if st := e.status(t); st.Waiting == nil || st.Waiting.RetryAt == "" {
		t.Fatalf("waiting = %+v, want the server's own update paused", st.Waiting)
	}
	if _, _, err := e.svc.Update(t.Context(), "mem_a", protocol.ServerUpdateParams{Version: "v0.9.0-nightly.13", When: protocol.ServerUpdateIdle}); err != nil {
		t.Fatal(err)
	}
	e.wantPending(t, "v0.9.0-nightly.13", "mem_a")
	if st := e.status(t); st.Waiting != nil {
		t.Fatalf("waiting = %+v, want nothing holding the member's update on an idle server", st.Waiting)
	}
	e.underSystemd = true
	e.svc.Tick(t.Context())
	if got := e.read(t, e.self); got != newServerBinary {
		t.Fatalf("binary = %q, want the member's update applied at the next poll", got)
	}
}

// The pause after an undone attempt is capped at retryPauseMax however
// many attempts in a row a starting session has undone.
func TestAvailableRulePauseStaysAtTheCapAfterManyUndoneAttempts(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.setAutoUpdate(t, store.AutoUpdateAvailable)
	e.svc.checkAndSchedule(t.Context())
	e.phase(t)
	calls := 0
	e.svc.cfg.Busy = func(context.Context) domain.ServerBusy {
		calls++
		if calls == 2 {
			return domain.ServerBusy{Runs: 1, Starting: 1}
		}
		return domain.ServerBusy{}
	}
	pending := *e.pending(t)
	e.svc.mu.Lock()
	e.svc.pauses, e.svc.pausedFor = 25, pending
	e.svc.mu.Unlock()
	e.svc.Tick(t.Context())
	e.svc.mu.Lock()
	until := e.svc.pausedUntil
	e.svc.mu.Unlock()
	if want := e.now.Add(retryPauseMax); !until.Equal(want) {
		t.Fatalf("pausedUntil = %v, want %v, the cap after 25 undone attempts", until, want)
	}
}

// An update under the idle rule that finds the server busy after the
// download is undone without closing admission for the length of the undo.
func TestIdleRuleUndoneByABusyServerNeverClosesStarts(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.svc.checkAndSchedule(t.Context())
	e.phase(t)
	calls := 0
	e.svc.cfg.Busy = func(context.Context) domain.ServerBusy {
		calls++
		if calls == 2 {
			return domain.ServerBusy{Runs: 1}
		}
		return domain.ServerBusy{}
	}
	closer := &startsCloser{busy: domain.ServerBusy{Runs: 1}}
	e.svc.cfg.CloseStarts = closer.closeStarts
	e.svc.Tick(t.Context())
	if got := e.read(t, e.self); got != "the old binary" {
		t.Fatal("the idle update applied to a busy server")
	}
	if len(closer.forces) != 0 {
		t.Fatalf("CloseStarts forces %v, want no call for an update a first look holds back", closer.forces)
	}
}

// A launch the scheduler has admitted, with no session yet, holds an update
// that waits for an idle server too.
func TestIdleRuleWaitsForAnAdmittedLaunch(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.busy = domain.ServerBusy{Starting: 1}
	e.svc.checkAndSchedule(t.Context())
	e.svc.Tick(t.Context())
	if got := e.read(t, e.self); got != "the old binary" {
		t.Fatal("the idle update restarted under an admitted launch")
	}
}

// The start that records an update's outcome leaves alone an update for
// another release that a member scheduled meanwhile, or that a host upgrade
// found pending; one for the release just applied is cleared.
func TestRecordingAnOutcomeKeepsAnUnrelatedPendingUpdate(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	commit := func() {
		t.Helper()
		trial := &Trial{dir: e.state, rec: &swapRecord{
			Phase: recordVerifying, FromVersion: "v0.9.0-nightly.12", ToVersion: "v0.9.0-nightly.13", ToBuild: 413,
			RequestedBy: "mem_a", At: e.now,
		}}
		if err := saveRecord(e.state, trial.rec); err != nil {
			t.Fatal(err)
		}
		if err := trial.Commit(t.Context(), e.db, e.bus); err != nil {
			t.Fatal(err)
		}
	}
	other := store.PendingServerUpdate{Version: "v0.9.0-nightly.14", RequestedBy: "mem_b", RequestedAt: e.now}
	if err := e.db.SetPendingServerUpdate(t.Context(), &other); err != nil {
		t.Fatal(err)
	}
	commit()
	e.wantPending(t, "v0.9.0-nightly.14", "mem_b")

	same := store.PendingServerUpdate{Version: "v0.9.0-nightly.13", RequestedBy: "mem_b", RequestedAt: e.now}
	if err := e.db.SetPendingServerUpdate(t.Context(), &same); err != nil {
		t.Fatal(err)
	}
	commit()
	e.wantPending(t, "", "")
}

// A channel change that could not check the pending update keeps it. If it
// lands during the download, the release the new channel does not take is
// not installed.
func TestChannelChangedDuringTheDownloadIsNotInstalled(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.svc.checkAndSchedule(t.Context())
	e.phase(t)
	calls := 0
	e.svc.cfg.Busy = func(context.Context) domain.ServerBusy {
		calls++
		if calls == 2 {
			if err := e.db.SetReleaseChannel(t.Context(), selfupdate.ChannelStable); err != nil {
				t.Error(err)
			}
		}
		return domain.ServerBusy{}
	}
	e.svc.Tick(t.Context())
	if calls < 2 {
		t.Fatalf("busy was read %d times, want the re-check after the download", calls)
	}
	if got := e.read(t, e.self); got != "the old binary" {
		t.Fatal("a nightly release was installed on a server set to stable during the download")
	}
}

// startsCloser stands in for the scheduler's CloseStarts: it reports busy
// and counts the calls and the reopens.
type startsCloser struct {
	busy    domain.ServerBusy
	forces  []bool
	reopens int
	onClose func()
}

func (c *startsCloser) closeStarts(_ context.Context, force bool) (domain.ServerBusy, func()) {
	c.forces = append(c.forces, force)
	if c.onClose != nil {
		c.onClose()
	}
	return c.busy, func() { c.reopens++ }
}

// A scheduled update closes starts without force as it commits and leaves
// them closed for the restart; one that finds a start under way is undone
// and admits starts again.
func TestScheduledUpdateClosesStartsWithoutForceAndKeepsThemClosed(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.setAutoUpdate(t, store.AutoUpdateAvailable)
	e.underSystemd = true
	closer := &startsCloser{busy: domain.ServerBusy{Runs: 1, Starting: 1}}
	e.svc.cfg.CloseStarts = closer.closeStarts
	e.svc.checkAndSchedule(t.Context())
	e.svc.Tick(t.Context())
	if got := e.read(t, e.self); got != "the old binary" {
		t.Fatal("the update applied with a session starting")
	}
	if len(closer.forces) != 1 || closer.forces[0] || closer.reopens != 1 {
		t.Fatalf("CloseStarts forces %v, reopens %d; want one call without force and the starts reopened by the undo", closer.forces, closer.reopens)
	}

	closer.busy, closer.forces, closer.reopens = domain.ServerBusy{Runs: 1}, nil, 0
	e.now = e.now.Add(2*retryPause + time.Second)
	e.svc.Tick(t.Context())
	if got := e.read(t, e.self); got != newServerBinary {
		t.Fatal("the update did not apply once nothing was starting")
	}
	if len(closer.forces) != 1 || closer.forces[0] || closer.reopens != 0 {
		t.Fatalf("CloseStarts forces %v, reopens %d; want one call without force and the starts left closed", closer.forces, closer.reopens)
	}
}

// An update that closed starts and then finds it was cancelled or replaced
// during the download admits starts again, once.
func TestUpdateThatClosedStartsAndDoesNotRestartReopensThem(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.svc.checkAndSchedule(t.Context())
	e.phase(t)
	closer := &startsCloser{onClose: func() {
		if err := e.db.SetReleaseChannel(t.Context(), selfupdate.ChannelStable); err != nil {
			t.Error(err)
		}
	}}
	e.svc.cfg.CloseStarts = closer.closeStarts
	e.svc.Tick(t.Context())
	if got := e.read(t, e.self); got != "the old binary" {
		t.Fatal("a nightly release was installed on a server set to stable during the download")
	}
	if len(closer.forces) != 1 || closer.reopens != 1 {
		t.Fatalf("CloseStarts calls %v, reopens %d; want one call and one reopen", closer.forces, closer.reopens)
	}
}

// An update a member applies now closes starts whatever is starting, and
// restarts only once the launches and wakes under way have started.
func TestUpdateNowClosesStartsWithForceAndWaitsForTheStartsUnderWay(t *testing.T) {
	e := newEnv(t, false)
	closer := &startsCloser{busy: domain.ServerBusy{Starting: 2}}
	e.svc.cfg.CloseStarts = closer.closeStarts
	var reads atomic.Int32
	e.svc.cfg.Busy = func(context.Context) domain.ServerBusy {
		if reads.Add(1) <= 3 {
			return domain.ServerBusy{Starting: 1}
		}
		return domain.ServerBusy{}
	}
	_, restart, err := e.svc.Update(t.Context(), "mem_admin", protocol.ServerUpdateParams{Version: "v0.2.0", When: protocol.ServerUpdateNow})
	if err != nil || restart == nil {
		t.Fatalf("Update = restart set %v, %v; want a restart", restart != nil, err)
	}
	if len(closer.forces) != 1 || !closer.forces[0] {
		t.Fatalf("CloseStarts forces %v, want one call with force", closer.forces)
	}
	if got := reads.Load(); got != 0 {
		t.Fatalf("busy read %d times before the restart ran, want none", got)
	}
	// The fake exec returns, so the restart goes on to undo: it must end
	// before the next test replaces the build it reads.
	restarted := make(chan struct{})
	go func() {
		defer close(restarted)
		restart()
	}()
	t.Cleanup(func() { <-restarted })
	select {
	case <-e.execs:
	case <-time.After(10 * time.Second):
		t.Fatal("the server never restarted once nothing was starting")
	}
	if got := reads.Load(); got < 4 {
		t.Fatalf("restarted after %d busy reads, want it to wait until a read showed nothing starting", got)
	}
}

func TestUpdateNowWaitsForStartsOnlyUntilTwoMinutesAfterAdmissionClosed(t *testing.T) {
	e := newEnv(t, false)
	closer := &startsCloser{busy: domain.ServerBusy{Starting: 2}}
	e.svc.cfg.CloseStarts = closer.closeStarts
	e.svc.cfg.Busy = func(context.Context) domain.ServerBusy { return domain.ServerBusy{Starting: 1} }
	_, restart, err := e.svc.Update(t.Context(), "mem_admin", protocol.ServerUpdateParams{Version: "v0.2.0", When: protocol.ServerUpdateNow})
	if err != nil || restart == nil {
		t.Fatalf("Update = restart set %v, %v; want a restart", restart != nil, err)
	}
	e.svc.mu.Lock()
	e.svc.closedAt = time.Now().Add(-startsBound - time.Second)
	e.svc.mu.Unlock()
	// The fake exec returns, so the restart goes on to undo: it must end
	// before the next test replaces the build it reads.
	restarted := make(chan struct{})
	go func() {
		defer close(restarted)
		restart()
	}()
	t.Cleanup(func() { <-restarted })
	select {
	case <-e.execs:
	case <-time.After(5 * time.Second):
		t.Fatal("the server kept waiting for starts after the bound counted from when admission closed")
	}
}

// The pause after an undone attempt belongs to the release it was for: a
// pending update for another release is not held by it, and starts over at
// the first pause.
func TestAvailableRulePauseBelongsToItsRelease(t *testing.T) {
	setup := func(t *testing.T) *env {
		e := autoEnv(t, selfupdate.ChannelNightly)
		e.setAutoUpdate(t, store.AutoUpdateAvailable)
		e.svc.checkAndSchedule(t.Context())
		e.phase(t)
		e.underSystemd = true
		e.svc.mu.Lock()
		e.svc.pauses, e.svc.pausedFor = 3, store.PendingServerUpdate{Version: "v0.9.0-nightly.12"}
		e.svc.pausedUntil = e.now.Add(retryPauseMax)
		e.svc.mu.Unlock()
		return e
	}

	t.Run("not held back", func(t *testing.T) {
		e := setup(t)
		e.svc.Tick(t.Context())
		if got := e.read(t, e.self); got != newServerBinary {
			t.Fatal("a pause for another release held the update back")
		}
	})

	t.Run("status shows no retry time", func(t *testing.T) {
		e := setup(t)
		if st := e.status(t); st.Pending == nil || (st.Waiting != nil && st.Waiting.RetryAt != "") {
			t.Fatalf("status = pending %+v, waiting %+v, want a pending update with no retry time from another release's pause", st.Pending, st.Waiting)
		}
	})

	t.Run("starts over", func(t *testing.T) {
		e := setup(t)
		calls := 0
		e.svc.cfg.Busy = func(context.Context) domain.ServerBusy {
			calls++
			if calls == 2 {
				return domain.ServerBusy{Runs: 1, Starting: 1}
			}
			return domain.ServerBusy{}
		}
		e.svc.Tick(t.Context())
		e.svc.mu.Lock()
		until := e.svc.pausedUntil
		e.svc.mu.Unlock()
		if want := e.now.Add(retryPause); !until.Equal(want) {
			t.Fatalf("pausedUntil = %v, want %v, the first pause for this release", until, want)
		}
	})
}

// A server that cannot update itself does not prompt for an update.
func TestIncapableServerShowsNoPrompt(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.setAutoUpdate(t, store.AutoUpdateOff)
	e.svc.checkAndSchedule(t.Context())
	e.phase(t)
	if st := e.status(t); st.Prompt == "" {
		t.Fatal("the capable server did not prompt")
	}
	e.svc.incapable = noHost
	if st := e.status(t); st.Prompt != "" {
		t.Fatalf("prompt = %q on a server that cannot update itself, want none", st.Prompt)
	}
}
