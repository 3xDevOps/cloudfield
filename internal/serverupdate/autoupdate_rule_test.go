package serverupdate

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate/releasetest"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func (e *env) noPhase(t *testing.T) {
	t.Helper()
	select {
	case ev := <-e.sub.Events():
		t.Fatalf("event = %+v, want none", ev.Payload)
	case <-time.After(200 * time.Millisecond):
	}
}

func (e *env) status(t *testing.T) protocol.ServerUpdateStatusResult {
	t.Helper()
	st, err := e.svc.Status(t.Context(), protocol.ServerUpdateStatusParams{})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// A server that has not chosen never updates itself: it prompts once for a
// release, and again only for the next one.
func TestAutomaticUpdatesOffPromptsOncePerRelease(t *testing.T) {
	e := autoEnv(t, "")
	if err := e.db.SetReleaseChannel(t.Context(), selfupdate.ChannelNightly); err != nil {
		t.Fatal(err)
	}
	if st := e.status(t); st.AutoUpdate != protocol.AutoUpdateOff || st.Prompt != "" {
		t.Fatalf("status = %+v, want automatic updates off by default and no prompt before a check", st)
	}
	e.svc.checkAndSchedule(t.Context())
	e.wantPending(t, "", "")
	if p := e.phase(t); p.Phase != events.ServerUpdateAvailable || p.Version != "v0.9.0-nightly.13" || p.Rule != protocol.AutoUpdateOff || p.ActorID != ServerActor {
		t.Fatalf("phase = %+v, want the server's prompt for nightly.13 under the off rule", p)
	}
	if st := e.status(t); st.Prompt != "v0.9.0-nightly.13" {
		t.Fatalf("prompt = %q, want nightly.13", st.Prompt)
	}
	e.svc.checkAndSchedule(t.Context())
	e.noPhase(t)
	e.svc.Tick(t.Context())
	if got := e.read(t, e.self); got != "the old binary" {
		t.Fatal("a server with automatic updates off updated itself")
	}

	publishPointer(t, e.rel, "nightly", pointer("nightly", "v0.9.0-nightly.14", 414), releasetest.NightlyKey)
	e.now = e.now.Add(checkInterval + time.Minute)
	e.svc.checkAndSchedule(t.Context())
	if p := e.phase(t); p.Phase != events.ServerUpdateAvailable || p.Version != "v0.9.0-nightly.14" {
		t.Fatalf("phase = %+v, want a prompt for the release that superseded the first", p)
	}
	if st := e.status(t); st.Prompt != "v0.9.0-nightly.14" {
		t.Fatalf("prompt = %q, want nightly.14", st.Prompt)
	}

	// A member's update when idle is the prompt's own action: it applies.
	if _, _, err := e.svc.Update(t.Context(), "mem_a", protocol.ServerUpdateParams{When: protocol.ServerUpdateIdle}); err != nil {
		t.Fatal(err)
	}
	if st := e.status(t); st.Prompt != "" || st.Pending == nil || st.Pending.Rule != "" {
		t.Fatalf("status = %+v, want the member's pending update in place of the prompt, under no rule", st)
	}
}

// A release the admins turned down is not prompted for again.
func TestAutomaticUpdatesOffDoesNotPromptForADeclinedRelease(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.setAutoUpdate(t, store.AutoUpdateOff)
	if err := e.db.RaiseDeclinedServerUpdate(t.Context(), store.DeclinedServerUpdate{Version: "v0.9.0-nightly.13", Build: 413}); err != nil {
		t.Fatal(err)
	}
	e.svc.checkAndSchedule(t.Context())
	e.noPhase(t)
	if st := e.status(t); st.Prompt != "" {
		t.Fatalf("prompt = %q, want none for a declined release", st.Prompt)
	}
}

// Under "available" the server applies its update while sessions work,
// terminals are attached and SSH is connected, but not while a session is
// starting, which the restart would fail.
func TestAvailableRuleAppliesWhileSessionsWorkButWaitsForAStart(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.setAutoUpdate(t, store.AutoUpdateAvailable)
	e.busy = domain.ServerBusy{Runs: 3, Shells: 2, Starting: 1}
	e.svc.checkAndSchedule(t.Context())
	e.wantPending(t, "v0.9.0-nightly.13", ServerActor)
	if p := e.phase(t); p.Phase != events.ServerUpdateScheduled || p.Rule != protocol.AutoUpdateAvailable {
		t.Fatalf("phase = %+v, want scheduled under the available rule", p)
	}
	e.svc.Tick(t.Context())
	if got := e.read(t, e.self); got != "the old binary" {
		t.Fatal("the update applied while a session was starting")
	}
	st := e.status(t)
	if st.Pending == nil || st.Pending.Rule != protocol.AutoUpdateAvailable || st.Waiting == nil || st.Waiting.Starting != 1 {
		t.Fatalf("status = %+v, want it waiting for the 1 starting session under the available rule", st)
	}

	e.busy, e.underSystemd = domain.ServerBusy{Runs: 3, Shells: 2}, true
	if st = e.status(t); st.Waiting != nil {
		t.Fatalf("waiting = %+v, want nothing holding the update once every session has started", st.Waiting)
	}
	e.svc.Tick(t.Context())
	if got := e.read(t, e.self); got != newServerBinary {
		t.Fatal("the update did not apply while sessions were working")
	}
	for _, want := range []events.ServerUpdatePhase{events.ServerUpdatePreflight, events.ServerUpdateApplying, events.ServerUpdateRestarting} {
		if p := e.phase(t); p.Phase != want || p.Rule != protocol.AutoUpdateAvailable {
			t.Fatalf("phase = %+v, want %s under the available rule", p, want)
		}
	}
	rec, err := loadRecord(e.state)
	if err != nil || rec == nil || rec.Rule != protocol.AutoUpdateAvailable {
		t.Fatalf("swap record = %+v (%v), want it to name the available rule", rec, err)
	}
	// The new binary's start records the outcome with the rule; the old
	// process's exit is what frees the update lock.
	e.svc.release()
	trial := &Trial{dir: e.state, rec: rec}
	if err = trial.Commit(t.Context(), e.db, e.bus); err != nil {
		t.Fatal(err)
	}
	if p := e.phase(t); p.Phase != events.ServerUpdateApplied || p.Rule != protocol.AutoUpdateAvailable {
		t.Fatalf("phase = %+v, want applied under the available rule", p)
	}
	if st = e.status(t); st.Last == nil || st.Last.Rule != protocol.AutoUpdateAvailable {
		t.Fatalf("last = %+v, want it to name the available rule", st.Last)
	}
}

// A session that starts during the download holds the update: the swap is
// undone and the update stays pending.
func TestAvailableRuleUndoesTheSwapWhenASessionStartsDuringTheDownload(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.setAutoUpdate(t, store.AutoUpdateAvailable)
	e.svc.checkAndSchedule(t.Context())
	pending := e.pending(t)
	calls := 0
	e.svc.cfg.Busy = func(context.Context) domain.ServerBusy {
		calls++
		if calls == 1 {
			return domain.ServerBusy{Runs: 1}
		}
		return domain.ServerBusy{Runs: 2, Starting: 1}
	}
	e.svc.Tick(t.Context())
	if got := e.read(t, e.self); got != "the old binary" {
		t.Fatal("the swap was not undone for a session that started during the download")
	}
	e.wantPending(t, pending.Version, ServerActor)
}

// Waiting is a pending update that applies at this poll: none while nothing
// is pending, a session is starting, release checks or automatic updates
// are off, or the pause after an undo lasts.
func TestWaitingIsAnUpdateThatAppliesAtThisPoll(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.setAutoUpdate(t, store.AutoUpdateAvailable)
	e.busy = domain.ServerBusy{Runs: 3, Shells: 2}
	if e.svc.Waiting(t.Context()) {
		t.Fatal("waiting with nothing pending")
	}
	e.svc.checkAndSchedule(t.Context())
	e.wantPending(t, "v0.9.0-nightly.13", ServerActor)
	e.busy.Starting = 1
	if e.svc.Waiting(t.Context()) {
		t.Fatal("waiting while a session is starting")
	}
	e.busy.Starting = 0
	if !e.svc.Waiting(t.Context()) {
		t.Fatal("not waiting with the server's update pending under available")
	}
	e.hold = "Sysbox is installing"
	if e.svc.Waiting(t.Context()) {
		t.Fatal("waiting while the server is held")
	}
	e.hold = ""
	if err := saveRecord(e.state, &swapRecord{Phase: recordSwapping, ToVersion: "v0.9.0-nightly.13", Binaries: []string{e.self}, At: e.now}); err != nil {
		t.Fatal(err)
	}
	if e.svc.Waiting(t.Context()) {
		t.Fatal("waiting with a swap that was not undone")
	}
	if err := removeRecord(e.state); err != nil {
		t.Fatal(err)
	}

	e.setAutoUpdate(t, store.AutoUpdateIdle)
	if e.svc.Waiting(t.Context()) {
		t.Fatal("waiting under idle while sessions work")
	}
	e.busy = domain.ServerBusy{Paused: 1}
	if !e.svc.Waiting(t.Context()) {
		t.Fatal("not waiting under idle on an idle server")
	}

	t.Setenv(selfupdate.OptOutEnv, "1")
	if e.svc.Waiting(t.Context()) {
		t.Fatal("waiting with release checks off")
	}
	t.Setenv(selfupdate.OptOutEnv, "")
	e.setAutoUpdate(t, store.AutoUpdateOff)
	if e.svc.Waiting(t.Context()) {
		t.Fatal("waiting with automatic updates off")
	}

	e.setAutoUpdate(t, store.AutoUpdateAvailable)
	e.svc.checkAndSchedule(t.Context())
	e.wantPending(t, "v0.9.0-nightly.13", ServerActor)
	calls := 0
	e.svc.cfg.Busy = func(context.Context) domain.ServerBusy {
		calls++
		if calls == 1 {
			return domain.ServerBusy{}
		}
		return domain.ServerBusy{Starting: 1}
	}
	e.svc.Tick(t.Context())
	if got := e.read(t, e.self); got != "the old binary" || calls != 2 {
		t.Fatalf("binary %q after %d looks; want the swap undone for a start", got, calls)
	}
	if e.svc.Waiting(t.Context()) {
		t.Fatal("waiting during the pause after the swap was undone")
	}
	e.now = e.now.Add(retryPause)
	e.svc.cfg.Busy = nil
	if !e.svc.Waiting(t.Context()) {
		t.Fatal("not waiting once the pause passed")
	}
}

// A member's update when idle keeps waiting for an idle server whatever the
// server's own rule is.
func TestAvailableRuleDoesNotApplyAMembersIdleUpdateEarly(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.setAutoUpdate(t, store.AutoUpdateAvailable)
	if _, _, err := e.svc.Update(t.Context(), "mem_a", protocol.ServerUpdateParams{Version: "v0.9.0-nightly.13", When: protocol.ServerUpdateIdle}); err != nil {
		t.Fatal(err)
	}
	e.busy = domain.ServerBusy{Runs: 1}
	e.svc.checkAndSchedule(t.Context())
	e.wantPending(t, "v0.9.0-nightly.13", "mem_a")
	e.svc.Tick(t.Context())
	if got := e.read(t, e.self); got != "the old binary" {
		t.Fatal("a member's update when idle applied on a busy server")
	}
}

// An update under "available" never starts while another is applying, and
// the off switch and the hold still stop it.
func TestAvailableRuleKeepsTheOtherChecks(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.setAutoUpdate(t, store.AutoUpdateAvailable)
	e.svc.checkAndSchedule(t.Context())
	pending := e.pending(t)

	if !e.svc.claim("v0.9.0-nightly.12") {
		t.Fatal("claim the update slot")
	}
	if _, err := e.svc.apply(t.Context(), *pending, false, true, store.AutoUpdateAvailable); !errors.Is(err, ErrBusy) {
		t.Fatalf("apply during another update = %v, want ErrBusy", err)
	}
	e.svc.Tick(t.Context())
	e.svc.release()

	e.hold = "Sysbox is installing; update again when it finishes"
	e.svc.Tick(t.Context())
	e.hold = ""

	t.Setenv(selfupdate.OptOutEnv, "1")
	e.svc.Tick(t.Context())
	if got := e.read(t, e.self); got != "the old binary" {
		t.Fatal("the update applied during another update, under a hold or with release checks off")
	}
	e.wantPending(t, pending.Version, ServerActor)
}

// A release that rolled back under "available" is declined: the next check
// does not schedule it again.
func TestAvailableRuleDoesNotRetryARolledBackRelease(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.setAutoUpdate(t, store.AutoUpdateAvailable)
	trial := &Trial{dir: e.state, rec: &swapRecord{
		Phase: recordRolledBack, FromVersion: "v0.9.0-nightly.12", ToVersion: "v0.9.0-nightly.13", ToBuild: 413,
		RequestedBy: string(ServerActor), Rule: store.AutoUpdateAvailable, Error: "did not start", At: e.now,
	}}
	if err := saveRecord(e.state, trial.rec); err != nil {
		t.Fatal(err)
	}
	if err := trial.Commit(t.Context(), e.db, e.bus); err != nil {
		t.Fatal(err)
	}
	if p := e.phase(t); p.Phase != events.ServerUpdateRolledBack || p.Rule != protocol.AutoUpdateAvailable {
		t.Fatalf("phase = %+v, want rolled back under the available rule", p)
	}
	for range 3 {
		e.now = e.now.Add(checkInterval + time.Minute)
		e.svc.checkAndSchedule(t.Context())
		e.wantPending(t, "", "")
	}
	e.noPhase(t)
	if st := e.status(t); st.Declined == nil || st.Declined.Build != 413 || st.Last == nil || st.Last.Rule != protocol.AutoUpdateAvailable {
		t.Fatalf("status = %+v, want nightly.13 declined and the rollback recorded under the available rule", st)
	}
}

// Turning automatic updates off clears the update the server scheduled
// itself without declining it, leaves a member's alone, and refuses an
// unknown value.
func TestSetAutoUpdate(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.busy = domain.ServerBusy{Runs: 1}
	e.svc.checkAndSchedule(t.Context())
	e.wantPending(t, "v0.9.0-nightly.13", ServerActor)
	e.phase(t)

	if _, err := e.svc.SetAutoUpdate(t.Context(), "mem_a", protocol.ServerAutoUpdateSetParams{AutoUpdate: "nightly"}); !errors.Is(err, ErrBadAutoUpdate) {
		t.Fatalf("set an unknown value = %v, want ErrBadAutoUpdate", err)
	}
	out, err := e.svc.SetAutoUpdate(t.Context(), "mem_a", protocol.ServerAutoUpdateSetParams{AutoUpdate: protocol.AutoUpdateOff})
	if err != nil {
		t.Fatal(err)
	}
	if out.Previous != protocol.AutoUpdateIdle || out.AutoUpdate != protocol.AutoUpdateOff || out.Retired != "v0.9.0-nightly.13" {
		t.Fatalf("result = %+v, want idle to off retiring nightly.13", out)
	}
	e.wantPending(t, "", "")
	if p := e.phase(t); p.Phase != events.ServerUpdateCancelled || p.ActorID != "mem_a" || p.Detail != "automatic updates were turned off" {
		t.Fatalf("phase = %+v, want the member's cancel with its reason", p)
	}
	if st := e.status(t); st.Declined != nil {
		t.Fatalf("declined = %+v, want the retired release still offered", st.Declined)
	}
	e.svc.checkAndSchedule(t.Context())
	if p := e.phase(t); p.Phase != events.ServerUpdateAvailable {
		t.Fatalf("phase = %+v, want a prompt for the retired release", p)
	}

	if _, _, err = e.svc.Update(t.Context(), "mem_a", protocol.ServerUpdateParams{Version: "v0.9.0-nightly.13", When: protocol.ServerUpdateIdle}); err != nil {
		t.Fatal(err)
	}
	e.phase(t)
	if out, err = e.svc.SetAutoUpdate(t.Context(), "mem_a", protocol.ServerAutoUpdateSetParams{AutoUpdate: protocol.AutoUpdateOff}); err != nil || out.Retired != "" {
		t.Fatalf("result = %+v (%v), want a member's pending update left alone", out, err)
	}
	e.wantPending(t, "v0.9.0-nightly.13", "mem_a")
}

// Changing the setting acts on the release the last check found, without
// another check: an off server that prompted schedules it once set to idle.
func TestSetAutoUpdateTakesTheKnownReleaseWithoutCheckingAgain(t *testing.T) {
	e := autoEnv(t, selfupdate.ChannelNightly)
	e.setAutoUpdate(t, store.AutoUpdateOff)
	e.busy = domain.ServerBusy{Runs: 1}
	e.svc.checkAndSchedule(t.Context())
	e.wantPending(t, "", "")
	e.phase(t)
	checks := e.svc.checkRuns.Load()
	if err := e.svc.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.svc.Close() })
	if _, err := e.svc.SetAutoUpdate(t.Context(), "mem_a", protocol.ServerAutoUpdateSetParams{AutoUpdate: protocol.AutoUpdateIdle}); err != nil {
		t.Fatal(err)
	}
	if p := e.phase(t); p.Phase != events.ServerUpdateScheduled || p.Rule != protocol.AutoUpdateIdle || p.Version != "v0.9.0-nightly.13" {
		t.Fatalf("phase = %+v, want nightly.13 scheduled under the idle rule", p)
	}
	e.wantPending(t, "v0.9.0-nightly.13", ServerActor)
	if got := e.svc.checkRuns.Load(); got != checks {
		t.Fatalf("release checks = %d, want %d: the setting change checked again", got, checks)
	}
}
