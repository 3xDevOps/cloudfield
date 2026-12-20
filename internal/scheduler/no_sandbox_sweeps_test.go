package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// watchedRuntime notes every call that names a sandbox, and holds a Start
// while hold is set.
type watchedRuntime struct {
	*fakeRuntime
	mu      sync.Mutex
	calls   []string
	hold    chan struct{}
	reached chan runtime.ID
}

func (r *watchedRuntime) note(op string, id runtime.ID) {
	r.mu.Lock()
	r.calls = append(r.calls, fmt.Sprintf("%s(%q)", op, id))
	r.mu.Unlock()
}

// taken returns the calls noted since the last one and forgets them.
func (r *watchedRuntime) taken() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	calls := r.calls
	r.calls = nil
	return calls
}

func (r *watchedRuntime) Start(ctx context.Context, id runtime.ID) error {
	r.mu.Lock()
	hold, reached := r.hold, r.reached
	r.mu.Unlock()
	if hold != nil {
		reached <- id
		<-hold
	}
	return r.fakeRuntime.Start(ctx, id)
}

func (r *watchedRuntime) Pause(ctx context.Context, id runtime.ID) error {
	r.note("Pause", id)
	return r.fakeRuntime.Pause(ctx, id)
}

func (r *watchedRuntime) Resume(ctx context.Context, id runtime.ID) error {
	r.note("Resume", id)
	return r.fakeRuntime.Resume(ctx, id)
}

func (r *watchedRuntime) Stop(ctx context.Context, id runtime.ID, grace time.Duration) error {
	r.note("Stop", id)
	return r.fakeRuntime.Stop(ctx, id, grace)
}

func (r *watchedRuntime) Destroy(ctx context.Context, id runtime.ID) error {
	r.note("Destroy", id)
	return r.fakeRuntime.Destroy(ctx, id)
}

func (r *watchedRuntime) Signal(ctx context.Context, id runtime.ID, sig syscall.Signal) error {
	r.note("Signal", id)
	return r.fakeRuntime.Signal(ctx, id, sig)
}

func (r *watchedRuntime) Exec(ctx context.Context, id runtime.ID, argv []string, workDir string) (int, string, string, error) {
	r.note("Exec", id)
	return r.fakeRuntime.Exec(ctx, id, argv, workDir)
}

func (r *watchedRuntime) ExecTTY(ctx context.Context, id runtime.ID, argv []string, workDir string, cols, rows uint) (runtime.Attachment, error) {
	r.note("ExecTTY", id)
	return r.fakeRuntime.ExecTTY(ctx, id, argv, workDir, cols, rows)
}

func (r *watchedRuntime) Inspect(ctx context.Context, id runtime.ID) (runtime.ContainerInfo, error) {
	if id == "" {
		r.note("Inspect", id)
	}
	return r.fakeRuntime.Inspect(ctx, id)
}

func (r *watchedRuntime) Wait(ctx context.Context, id runtime.ID) (runtime.ExitStatus, error) {
	if id == "" {
		r.note("Wait", id)
	}
	return r.fakeRuntime.Wait(ctx, id)
}

// growingDisks fails the test when the disk guard stops a VM.
type growingDisks struct{ t *testing.T }

func (growingDisks) DiskUse(context.Context) (map[runtime.ID]runtime.DiskParts, error) {
	return nil, nil
}

func (d growingDisks) HoldDisks(_ context.Context, id runtime.ID) error {
	d.t.Errorf("the disk guard stopped VM %q", id)
	return nil
}

// sandboxFacts is everything a sweep could change of a session with no
// sandbox it can use.
type sandboxFacts struct {
	record  string
	row     domain.Run
	sandbox SandboxState
	busy    domain.ServerBusy
}

func factsOf(t *testing.T, e *testEnv, run domain.RunID) sandboxFacts {
	t.Helper()
	record, err := os.ReadFile(e.sched.sidecarPath(run))
	if err != nil {
		t.Fatal(err)
	}
	row, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	// When the session was last used is no fact of its sandbox.
	row.LastUsedAt = nil
	return sandboxFacts{record: string(record), row: *row, sandbox: e.sched.Sandbox(run), busy: e.sched.Busy(t.Context())}
}

// sweeps is every call the supervisor makes on its poll and on its hourly
// tick, and what the disk, memory and CPU watchers do on theirs.
func sweeps(e *testEnv, run domain.RunID) map[string]func(context.Context) {
	s := e.sched
	return map[string]func(context.Context){
		"checkStalls":               s.checkStalls,
		"sleepIdle":                 s.sleepIdle,
		"sweepSpares":               func(context.Context) { s.sweepSpares() },
		"refreshActivities":         s.refreshActivities,
		"finishOverdueReports":      func(context.Context) { s.finishOverdueReports() },
		"sweepRetained":             s.sweepRetained,
		"flushLastUsed":             s.flushLastUsed,
		"drainEvidencePublications": s.drainEvidencePublications,
		"tickUpdates":               s.tickUpdates,
		"checkOOMKills":             s.checkOOMKills,
		"leaveRevokedAccounts":      func(ctx context.Context) { s.leaveRevokedAccounts(ctx, nil) },
		"reclaimDiskLocked": func(ctx context.Context) {
			capacity := s.cfg.filesystemCapacity
			var free atomic.Uint64
			free.Store(1 << 30)
			setFreeBytes(e, &free)
			s.reclaimMu.Lock()
			s.reclaimDiskLocked(ctx, "", false)
			s.reclaimMu.Unlock()
			s.cfg.filesystemCapacity = capacity
		},
		"retryKept":               func(ctx context.Context) { s.sweepKept(e.t, ctx) },
		"drainOne":                s.drainOne,
		"cleanupTerminalSidecars": s.cleanupTerminalSidecars,
		"releaseIdle":             s.releaseIdle,
		"sweepScratch":            s.sweepScratch,
		"sweepBrowsers":           s.sweepBrowsers,
		"sweepCaches":             func(ctx context.Context) { s.sweepCaches(ctx, false) },
		"disk watcher": func(ctx context.Context) {
			s.guardVMDisks(ctx)
			s.releaseHeldVMs(ctx)
			s.mu.Lock()
			cid := s.runs[run].containerID
			s.mu.Unlock()
			s.holdGrowingVMs(ctx, growingDisks{e.t}, map[runtime.ID]int64{cid: 1 << 30}, map[runtime.ID]int64{cid: 0})
		},
		"memory watcher": func(ctx context.Context) {
			s.guardVMMemory(ctx)
			if got := s.memoryCandidates(ctx); len(got) != 0 {
				e.t.Errorf("the memory guard would save %d sessions; want none", len(got))
			}
			s.wakeSavedForMemory(ctx, 1<<40)
		},
		"CPU watcher": func(context.Context) {
			if held := s.Held(run); !reflect.DeepEqual(held, domain.RunHeld{}) {
				e.t.Errorf("held = %+v; want nothing said of a session with no sandbox", held)
			}
		},
	}
}

// ageRecord makes run's session quiet and unused for two days, as its row
// records, which is due every sweep that judges a sandbox by its quiet time
// or its last use.
func ageRecord(e *testEnv, run domain.RunID) {
	old := time.Now().UTC().Add(-48 * time.Hour)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	entry.startedAt, entry.quietFrom, entry.lastUsed = old, old, old
	e.sched.mu.Unlock()
	e.sched.flushLastUsed(e.t.Context())
}

// noSandboxEnv leaves a session open with no sandbox after a start that
// failed, on a runtime that notes the calls naming a sandbox.
func noSandboxEnv(t *testing.T) (*testEnv, *watchedRuntime, *domain.Run) {
	t.Helper()
	var rt *watchedRuntime
	e := newTestEnv(t, func(cfg *Config) {
		rt = &watchedRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime)}
		cfg.Runtime = rt
		cfg.Control = control.New(control.Config{})
		cfg.RunSleepAfter, cfg.VMSleepAfter, cfg.VMUnloadAfter = time.Minute, time.Minute, time.Minute
		cfg.RunReleaseAfter = time.Hour
	})
	run, _ := e.launchFake(t, "open with no sandbox")
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	waitFor(t, "the ended session's sandbox removed", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID] == nil && e.rt.byName(string(run.ID)) == nil
	})
	failedStart(t, e, run.ID)
	waitFor(t, "the failed build to end", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID].waking == nil
	})
	return e, rt, run
}

// holdStart makes the next build wait once it has made its sandbox, and
// returns the channel that names that sandbox and the build's release.
func (r *watchedRuntime) holdStart() (reached chan runtime.ID, release func()) {
	hold := make(chan struct{})
	r.mu.Lock()
	r.hold, r.reached = hold, make(chan runtime.ID, 1)
	reached = r.reached
	r.mu.Unlock()
	return reached, func() {
		r.mu.Lock()
		r.hold = nil
		r.mu.Unlock()
		close(hold)
	}
}

func TestEverySweepLeavesARecordWithNoSandboxAlone(t *testing.T) {
	t.Parallel()
	e, rt, run := noSandboxEnv(t)
	ctx := t.Context()
	// The session's agent was mid-turn, and the disk guard held the
	// session, when its sandbox went.
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	if err := e.sched.transitionLocked(ctx, run.ID, e.ws.ID, entry.status, domain.RunRunning, "", ""); err != nil {
		t.Fatal(err)
	}
	entry.diskHeld, entry.paused = true, true
	e.sched.mu.Unlock()
	e.sched.releaseHeldVMs(ctx)
	e.sched.mu.Lock()
	if entry.diskHeld || entry.diskRetries != 0 {
		t.Errorf("disk hold %v after %d tries to resume; want the hold of a sandbox that is gone dropped untried", entry.diskHeld, entry.diskRetries)
	}
	entry.paused, entry.conversationErr = false, ""
	if err := e.sched.writeSidecar(entry.sidecar()); err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Unlock()
	ageRecord(e, run.ID)
	rt.taken()

	check := func(t *testing.T, state string, before sandboxFacts, sandbox runtime.ID) {
		t.Helper()
		// A sweep may hand its work to a goroutine.
		time.Sleep(20 * time.Millisecond)
		named := fmt.Sprintf("(%q)", sandbox)
		if calls := slices.DeleteFunc(rt.taken(), func(call string) bool { return !strings.HasSuffix(call, named) }); len(calls) != 0 {
			t.Errorf("runtime calls for a session whose sandbox is %s: %v", state, calls)
		}
		after := factsOf(t, e, run.ID)
		if after.record != before.record {
			t.Errorf("record changed:\n before %s\n after  %s", before.record, after.record)
		}
		if !reflect.DeepEqual(after.row, before.row) {
			t.Errorf("row changed:\n before %+v\n after  %+v", before.row, after.row)
		}
		if !reflect.DeepEqual(after.sandbox, before.sandbox) || after.busy != before.busy {
			t.Errorf("sandbox %+v, busy %+v; want %+v, %+v", after.sandbox, after.busy, before.sandbox, before.busy)
		}
	}

	if none := factsOf(t, e, run.ID); none.sandbox.State != protocol.SandboxNone || none.sandbox.Error == "" || none.row.Status != domain.RunRunning {
		t.Fatalf("before the sweeps: sandbox %+v, status %s; want no sandbox, the start error, and the session running", none.sandbox, none.row.Status)
	}
	for name, sweep := range sweeps(e, run.ID) {
		t.Run("none/"+name, func(t *testing.T) {
			before := factsOf(t, e, run.ID)
			sweep(ctx)
			check(t, "none", before, "")
			if c := e.rt.byName(string(run.ID)); c != nil {
				t.Errorf("a sandbox exists after the sweep: %+v", c.spec.Name)
			}
		})
	}

	// The same sweeps while a build has made the sandbox and not started it.
	reached, release := rt.holdStart()
	resumed := make(chan error, 1)
	go func() { resumed <- e.sched.Resume(ctx, run.ID, e.member.ID) }()
	built := <-reached
	ageRecord(e, run.ID)
	rt.taken()
	if starting := e.sched.Sandbox(run.ID); starting.State != protocol.SandboxStarting {
		t.Fatalf("sandbox during the build = %+v; want it starting", starting)
	}
	for name, sweep := range sweeps(e, run.ID) {
		t.Run("starting/"+name, func(t *testing.T) {
			before := factsOf(t, e, run.ID)
			sweep(ctx)
			check(t, "starting", before, built)
			if _, err := e.rt.get(built); err != nil {
				t.Errorf("the sandbox being built after the sweep: %v", err)
			}
		})
	}
	release()
	if err := <-resumed; err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitAwake(t, e.sched, run.ID)

	// The same sweeps while a release saves the session's work.
	releasing, releaseCommits := e.holdCommits()
	ageRecord(e, run.ID)
	e.releasePasses(t, run.ID)
	<-releasing
	ageRecord(e, run.ID)
	released := e.entryOf(run.ID).containerID
	rt.taken()
	if state := e.sched.Sandbox(run.ID); state.State != protocol.SandboxReleasing {
		t.Fatalf("sandbox during the release = %+v; want it releasing", state)
	}
	for name, sweep := range sweeps(e, run.ID) {
		t.Run("releasing/"+name, func(t *testing.T) {
			before := factsOf(t, e, run.ID)
			sweep(ctx)
			check(t, "releasing", before, released)
		})
	}
	releaseCommits()
	waitFor(t, "the release to leave the session with no sandbox", func() bool {
		return e.sched.Sandbox(run.ID).State == protocol.SandboxNone
	})
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Resume after the release: %v", err)
	}
	waitAwake(t, e.sched, run.ID)

	// The same sweeps while an end saves the session's work.
	saving, releaseEnd := e.holdCommits()
	done, err := e.sched.startEnd(e.entryOf(run.ID), endIntent{Outcome: domain.RunMerged, Reason: "closed", Actor: e.member.ID, Cause: causeMember, Prefix: completedCommitPrefix}, nil)
	if err != nil {
		t.Fatalf("start the end: %v", err)
	}
	<-saving
	ageRecord(e, run.ID)
	ended := e.entryOf(run.ID).containerID
	rt.taken()
	if ending := e.sched.Sandbox(run.ID); ending.State != protocol.SandboxEnding {
		t.Fatalf("sandbox during the end = %+v; want it ending", ending)
	}
	for name, sweep := range sweeps(e, run.ID) {
		t.Run("ending/"+name, func(t *testing.T) {
			before := factsOf(t, e, run.ID)
			sweep(ctx)
			check(t, "ending", before, ended)
		})
	}
	releaseEnd()
	<-done
	if row := e.waitTerminal(t, run.ID); row.Status != domain.RunMerged {
		t.Fatalf("status after the end = %s; want merged", row.Status)
	}
}

func TestACallThatNeedsASandboxAnswersTheStateOfASessionWithNone(t *testing.T) {
	t.Parallel()
	e, rt, run := noSandboxEnv(t)
	ctx := t.Context()
	member := control.Principal{Kind: control.PrincipalMember, MemberID: e.member.ID}
	start := func() error {
		_, err := e.sched.CallDevelopment(ctx, run.ID, member, protocol.MethodDevTerminalStart, json.RawMessage(`{}`), func() error { return nil })
		return err
	}
	answers := func(what string, err error, want string) {
		t.Helper()
		if !errors.Is(err, ErrNoLiveEnvironment) || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s = %v; want no live environment: %s", what, err, want)
		}
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	failure := entry.startErr
	e.sched.mu.Unlock()

	// After a failed start only a person's Resume tries again.
	_, err := e.sched.ResolveLiveRun(ctx, run.ID, false)
	answers("the door after a failed start", err, "the session has no sandbox; resume it first")
	answers("a terminal after a failed start", start(), "did not start; resume the session to try again: "+failure)
	e.sched.mu.Lock()
	entry.startErr, entry.personPaused = "", true
	e.sched.mu.Unlock()
	if err = start(); !errors.Is(err, ErrRunPaused) {
		t.Fatalf("a terminal for a paused session with no sandbox = %v; want %v", err, ErrRunPaused)
	}
	if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxNone {
		t.Fatalf("sandbox after the refused calls = %+v; want none started", got)
	}

	// The first use of a session with no sandbox starts its build and is
	// answered before the build ends.
	e.sched.mu.Lock()
	entry.personPaused = false
	e.sched.mu.Unlock()
	reached, release := rt.holdStart()
	answers("the call that starts the build", start(), "the session's sandbox is starting")
	built := <-reached
	answers("a second call during the build", start(), "the session's sandbox is starting")
	live, err := e.sched.ResolveLiveRun(ctx, run.ID, true)
	answers("the door during the build", err, "the session's sandbox is starting")
	if live.ContainerID != "" {
		t.Fatalf("the door gave sandbox %q, which is still being built", live.ContainerID)
	}
	if _, err = e.sched.OpenConversation(ctx, run.ID, e.member.ID, false); !errors.Is(err, errStarting) {
		t.Fatalf("a conversation call during the build = %v; want %v", err, errStarting)
	}
	e.sched.mu.Lock()
	err = e.sched.switchableLocked(entry, domain.LaunchACP)
	e.sched.mu.Unlock()
	if !errors.Is(err, errStarting) {
		t.Fatalf("a mode switch during the build = %v; want %v", err, errStarting)
	}
	release()
	waitAwake(t, e.sched, run.ID)
	if live, err = e.sched.ResolveLiveRun(ctx, run.ID, false); err != nil || live.ContainerID != built {
		t.Fatalf("the door after the build = %q, %v; want sandbox %q", live.ContainerID, err, built)
	}
}

func TestASessionOwnsACacheOnlyWhileItHasASandbox(t *testing.T) {
	t.Parallel()
	e, rt, run := noSandboxEnv(t)
	ctx := t.Context()
	owns := func() bool {
		t.Helper()
		owners, err := e.sched.cacheOwnershipSnapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return owners.runs[cacheKey(e.member.ID, memberhome.CachePoolRuns)]
	}
	if owns() {
		t.Fatal("a session with no sandbox owns its member's cache")
	}
	reached, release := rt.holdStart()
	resumed := make(chan error, 1)
	go func() { resumed <- e.sched.Resume(ctx, run.ID, e.member.ID) }()
	<-reached
	if !owns() {
		t.Fatal("a session whose sandbox is being built does not own its member's cache")
	}
	release()
	if err := <-resumed; err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if !owns() {
		t.Fatal("a session with a sandbox does not own its member's cache")
	}
}
