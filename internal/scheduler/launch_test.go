package scheduler

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// Two launches by one member provision at once: the launcher's admission
// lock is released when the run is admitted, and the member's cache lock once
// the container is published, so neither waits for the other's attach.
func TestLaunchesOverlapAfterAdmission(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()

	arrived := make(chan struct{}, 2)
	both := make(chan struct{})
	var bothOnce sync.Once
	e.git.watchHook = func(domain.RunID) {
		arrived <- struct{}{}
		if len(arrived) == 2 {
			bothOnce.Do(func() { close(both) })
		}
		select {
		case <-both:
		case <-time.After(10 * time.Second):
		}
	}
	// admission stands in for sshd's authorizationMu.
	var admission sync.Mutex
	launch := func(task string) error {
		admission.Lock()
		unlock := sync.OnceFunc(admission.Unlock)
		defer unlock()
		_, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, task, "fake", domain.LaunchTUI, domain.LaunchOptions{Admitted: unlock})
		return err
	}
	errs := make(chan error, 2)
	for _, task := range []string{"first", "second"} {
		go func() { errs <- launch(task) }()
	}
	select {
	case <-both:
	case <-time.After(10 * time.Second):
		t.Fatal("the second launch did not provision while the first was still provisioning")
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatalf("launch: %v", err)
		}
	}
}

// A Kill that lands the moment a launch is admitted, after its launcher let
// go of the admission lock and before any provisioning, stops the launch; the
// run is already among the active runs a revocation lists.
func TestKillAtAdmissionStopsTheLaunch(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()

	var admitted *domain.Run
	kill := func() {
		active, err := e.db.ListActiveRuns(ctx)
		if err != nil || len(active) != 1 {
			t.Errorf("active sessions at admission = %v, %v; want the admitted run", active, err)
			return
		}
		admitted = active[0]
		if err := e.sched.Kill(ctx, admitted.ID, e.member.ID); err != nil {
			t.Errorf("Kill at admission: %v", err)
		}
	}
	if _, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "killed at admission", "fake", domain.LaunchTUI, domain.LaunchOptions{Admitted: kill}); err == nil {
		t.Fatal("a launch killed at admission succeeded")
	}
	if admitted == nil {
		t.Fatal("the launch was never admitted")
	}
	if admitted.Status != domain.RunQueued {
		t.Fatalf("admitted run status = %s, want queued", admitted.Status)
	}
	if r := e.waitStoreStatus(t, admitted.ID, domain.RunAbandoned); r.Reason != "killed" {
		t.Fatalf("abandoned reason = %q, want killed", r.Reason)
	}
	waitFor(t, "container destroyed", func() bool { return e.rt.byName(string(admitted.ID)) == nil })
}

// A parent's stop that lands while its child is still being admitted asks
// whether the child is still the parent's; a refusal records nothing and
// the launch goes on.
func TestRefusedStopForParentAtAdmissionLetsTheLaunchFinish(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()

	detached := errors.New("handed off meanwhile")
	var stopErr error
	killed := true
	stop := func() {
		active, err := e.db.ListActiveRuns(ctx)
		if err != nil || len(active) != 1 {
			t.Errorf("active sessions at admission = %v, %v; want the admitted run", active, err)
			return
		}
		stopErr = e.sched.StopForParent(ctx, active[0].ID, "run-parent", func() error { return detached })
		e.sched.mu.Lock()
		killed = e.sched.pending[active[0].ID].killRequested
		e.sched.mu.Unlock()
	}
	run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "child at admission", "fake", domain.LaunchTUI, domain.LaunchOptions{Admitted: stop})
	if err != nil {
		t.Fatalf("launch whose parent's stop was refused: %v", err)
	}
	if !errors.Is(stopErr, detached) {
		t.Fatalf("stop of a child handed off meanwhile = %v, want %v", stopErr, detached)
	}
	if killed {
		t.Fatal("a refused stop recorded a stop request")
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if got := e.git.commitsFor(run.ID); len(got) != 0 {
		t.Fatalf("commits = %v, want none", got)
	}
}

// detachedMeanwhile is the refusal of a parent's action on a child a
// handoff detached from it.
var detachedMeanwhile = &protocol.Error{Code: protocol.CodeDenied, Message: "handed off meanwhile"}

// handoffAfterStop is a parent's stop of the one active run, which a
// handoff then detaches from the parent.
func handoffAfterStop(t *testing.T, e *testEnv) func() {
	return stopThenAnswer(t, e, detachedMeanwhile)
}

// stopRecorded reports whether err answers a parent's stop that was
// recorded: at once, or, for a session still starting, as not ended yet.
func stopRecorded(err error) bool {
	var pe *protocol.Error
	return err == nil || errors.As(err, &pe) && pe.Code == protocol.CodeInvalidState && strings.Contains(pe.Message, "is still starting or finishing")
}

// stopThenAnswer is a parent's stop of the one active run, allowed when
// asked, whose check answers later each time it is asked again.
func stopThenAnswer(t *testing.T, e *testEnv, later error) func() {
	return func() {
		active, err := e.db.ListActiveRuns(t.Context())
		if err != nil || len(active) != 1 {
			t.Errorf("active sessions = %v, %v; want the launching run", active, err)
			return
		}
		asked := false
		if err := e.sched.StopForParent(t.Context(), active[0].ID, "run-parent", func() error {
			if asked {
				return later
			}
			return nil
		}); !stopRecorded(err) {
			t.Errorf("stop for parent: %v", err)
		}
		asked = true
	}
}

// A parent's stop whose later check cannot read the relation, as when the
// store fails, still ends the launch: the parent was told it stopped, and
// only a detachment takes that back.
func TestStopForParentStandsWhenItsLaterCheckFails(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	var id domain.RunID
	stop := stopThenAnswer(t, e, errors.New("store: context canceled"))
	admitted := func() {
		if active, err := e.db.ListActiveRuns(t.Context()); err == nil && len(active) == 1 {
			id = active[0].ID
		}
		stop()
	}
	if _, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "child", "fake", domain.LaunchTUI, domain.LaunchOptions{Admitted: admitted}); err == nil {
		t.Fatal("a launch its parent stopped succeeded")
	}
	e.waitStoreStatus(t, id, domain.RunAbandoned)
}

// A parent's stop whose runtime stop failed after the child's container
// was created, and whose child a handoff then detached, does not end the
// launch when it next checks for a stop.
func TestFailedStopForParentHandedOffBeforeTheChildRuns(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	unreachable := errors.New("daemon unreachable")
	e.git.watchHook = func(run domain.RunID) {
		e.rt.mu.Lock()
		e.rt.stopErr = unreachable
		e.rt.mu.Unlock()
		asked := false
		if err := e.sched.StopForParent(t.Context(), run, "run-parent", func() error {
			if asked {
				return detachedMeanwhile
			}
			return nil
		}); !errors.Is(err, unreachable) {
			t.Errorf("stop for parent with the runtime down = %v, want %v", err, unreachable)
		}
		asked = true
		e.rt.mu.Lock()
		e.rt.stopErr = nil
		e.rt.mu.Unlock()
	}
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "child", "fake", domain.LaunchTUI, domain.LaunchOptions{})
	if err != nil {
		t.Fatalf("launch of a child handed off after its parent's failed stop: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
}

// A parent's stop that already stopped its child's container is not taken
// back by a handoff after it: the child ends stopped by its parent.
func TestStopForParentThatStoppedTheContainerStands(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	var id domain.RunID
	e.git.watchHook = func(run domain.RunID) {
		id = run
		asked := false
		if err := e.sched.StopForParent(t.Context(), run, "run-parent", func() error {
			if asked {
				return detachedMeanwhile
			}
			return nil
		}); !stopRecorded(err) {
			t.Errorf("stop for parent: %v", err)
		}
		asked = true
	}
	_, _ = e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "child", "fake", domain.LaunchTUI, domain.LaunchOptions{})
	e.waitStoreStatus(t, id, domain.RunAbandoned)
}

// A parent's stop still stopping its child's container is not taken back
// by a handoff that lands meanwhile: the child ends stopped by its parent.
func TestStopForParentStandsWhileItStopsTheContainer(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	entered, release, stopped, launched := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.rt.stopHook = func() { once.Do(func() { close(entered); <-release }) }
	var detached atomic.Bool
	var id domain.RunID
	e.git.watchHook = func(run domain.RunID) {
		id = run
		go func() {
			defer close(stopped)
			if err := e.sched.StopForParent(context.Background(), run, "run-parent", func() error {
				if detached.Load() {
					return detachedMeanwhile
				}
				return nil
			}); !stopRecorded(err) {
				t.Errorf("stop for parent: %v", err)
			}
		}()
		<-entered
		detached.Store(true)
	}
	go func() {
		defer close(launched)
		_, _ = e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "child", "fake", domain.LaunchTUI, domain.LaunchOptions{})
	}()
	select {
	case <-launched:
	case <-time.After(2 * time.Second):
	}
	close(release)
	<-stopped
	e.waitStoreStatus(t, id, domain.RunAbandoned)
}

// A member's stop of a launching child stands when its parent's stop
// follows and a handoff then detaches the child.
func TestMembersStopStandsWhenAParentsStopFollows(t *testing.T) {
	t.Parallel()
	for _, at := range []string{"admission", "container create"} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			var id domain.RunID
			parent := handoffAfterStop(t, e)
			stops := func() {
				if active, err := e.db.ListActiveRuns(t.Context()); err == nil && len(active) == 1 {
					id = active[0].ID
					if err := e.sched.Kill(t.Context(), id, e.member.ID); err != nil {
						t.Errorf("member's stop: %v", err)
					}
				}
				parent()
			}
			var opts domain.LaunchOptions
			if at == "admission" {
				opts.Admitted = stops
			} else {
				e.rt.createHook = stops
			}
			if _, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "child", "fake", domain.LaunchTUI, opts); err == nil {
				t.Fatal("a launch its member stopped succeeded")
			}
			e.waitStoreStatus(t, id, domain.RunAbandoned)
		})
	}
}

// A parent's stop recorded while its child is admitted, or while its child
// provisions, ends the launch only if the child is still the parent's when
// the stop would end it; a handoff in between lets the launch go on.
func TestStopForParentHandedOffBeforeItEndsTheLaunch(t *testing.T) {
	t.Parallel()
	for _, at := range []string{"admission", "container create"} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			var opts domain.LaunchOptions
			if at == "admission" {
				opts.Admitted = handoffAfterStop(t, e)
			} else {
				e.rt.createHook = handoffAfterStop(t, e)
			}
			run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "child", "fake", domain.LaunchTUI, opts)
			if err != nil {
				t.Fatalf("launch of a child handed off after its parent's stop: %v", err)
			}
			e.waitStoreStatus(t, run.ID, domain.RunRunning)
			if got := e.git.commitsFor(run.ID); len(got) != 0 {
				t.Fatalf("commits = %v, want none", got)
			}
		})
	}
}

// A launch that fails after a parent's stop was recorded and the child was
// handed off fails on its own: it is not recorded as stopped by the parent
// and nothing is committed for that stop.
func TestFailedLaunchHandedOffAfterStopForParentIsNotTheParentsStop(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.rt.createErr = errors.New("no room")
	var id domain.RunID
	stop := handoffAfterStop(t, e)
	admitted := func() {
		if active, err := e.db.ListActiveRuns(t.Context()); err == nil && len(active) == 1 {
			id = active[0].ID
		}
		stop()
	}
	if _, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "child", "fake", domain.LaunchTUI, domain.LaunchOptions{Admitted: admitted}); err == nil {
		t.Fatal("a launch whose container cannot be created succeeded")
	}
	r, err := e.db.GetRun(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != domain.RunFailed || !strings.Contains(r.Reason, "no room") {
		t.Fatalf("session = %s (%q), want failed on its own error", r.Status, r.Reason)
	}
	if got := e.git.commitsFor(id); len(got) != 0 {
		t.Fatalf("commits = %v, want none", got)
	}
}

// Who stops a subsession, how far it is, and when a handoff detaches it from
// its parent. A member's stop always stands. A parent's stands once its
// effect has begun: the launch ending, or the container stopping. One that
// has not begun on a detached subsession is refused and leaves no trace.
// Stages: admitted; creating (in Runtime.Create); created (the container
// exists, before running); in flight (Runtime.Stop entered); stopped
// (Runtime.Stop returned); running. A handoff lands before the stop is
// recorded, between its record and its effect, or after its effect began.
func TestStopOutcomes(t *testing.T) {
	t.Parallel()
	const (
		parentStands = "parent's stop stands"
		memberStands = "member's stop stands"
		refused      = "refused, no trace"
	)
	type cell struct{ who, stage, handoff, want string }
	var cells []cell
	for _, stage := range []string{"admitted", "creating", "created", "running"} {
		cells = append(cells, cell{"member", stage, "any", memberStands})
		for _, handoff := range []string{"before", "between", "after"} {
			cells = append(cells, cell{"member then parent", stage, handoff, memberStands})
			// With a container, the parent's stop has stopped it before
			// the member's is made.
			want := memberStands
			if (stage == "created" || stage == "running") && handoff != "before" {
				want = parentStands
			}
			cells = append(cells, cell{"parent then member", stage, handoff, want})
		}
	}
	cells = append(cells,
		cell{"parent", "admitted", "before", refused},
		cell{"parent", "admitted", "between", refused},
		cell{"parent", "admitted", "after", parentStands},
		cell{"parent", "creating", "before", refused},
		cell{"parent", "creating", "between", refused},
		cell{"parent", "creating", "after", parentStands},
		cell{"parent", "created", "before", refused},
		cell{"parent", "created", "between", parentStands},
		cell{"parent", "in flight", "after", parentStands},
		cell{"parent", "stopped", "after", parentStands},
		cell{"parent", "running", "before", refused},
		cell{"parent", "running", "between", parentStands},
		cell{"parent", "running", "after", parentStands},
		cell{"member", "create fails", "any", memberStands},
		cell{"parent", "create fails", "after", parentStands},
	)
	for _, c := range cells {
		t.Run(c.who+"/"+c.stage+"/"+c.handoff, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			sub := e.subscribe(t)
			ctx := t.Context()
			var detached, armed atomic.Bool
			// A pending launch's stop is asked once as it is recorded, a
			// supervised one's twice; "between" detaches right after.
			recordAsks := int32(2)
			if c.stage == "admitted" {
				recordAsks = 1
			}
			var asks atomic.Int32
			check := func() error {
				if n := asks.Add(1); c.handoff == "between" && n > recordAsks {
					detached.Store(true)
				}
				if detached.Load() {
					return detachedMeanwhile
				}
				return nil
			}
			destroyed, entered := make(chan struct{}), make(chan struct{})
			var destroyOnce, enterOnce sync.Once
			e.rt.destroyHook = func(runtime.ID) {
				if armed.Load() && c.handoff == "after" {
					detached.Store(true)
					destroyOnce.Do(func() { close(destroyed) })
				}
			}
			e.rt.stopHook = func() {
				if !armed.Load() || c.handoff != "after" || c.stage == "admitted" || c.stage == "creating" || c.stage == "stopped" {
					return
				}
				detached.Store(true)
				if c.stage == "in flight" {
					enterOnce.Do(func() { close(entered) })
					select {
					case <-destroyed:
					case <-time.After(10 * time.Second):
						t.Error("the launch did not end while the parent's stop was in flight")
					}
				}
			}
			var answer error
			answered := false
			parentStop := func(run domain.RunID) {
				armed.Store(true)
				answer, answered = e.sched.StopForParent(context.Background(), run, "run-parent", check), true
			}
			memberStop := func(run domain.RunID) {
				if err := e.sched.Kill(ctx, run, e.member.ID); err != nil {
					t.Errorf("member's stop: %v", err)
				}
			}
			var id domain.RunID
			stop := func(run domain.RunID) {
				id = run
				if c.handoff == "before" {
					detached.Store(true)
				}
				switch c.who {
				case "member":
					memberStop(run)
				case "parent":
					parentStop(run)
				case "member then parent":
					memberStop(run)
					parentStop(run)
				case "parent then member":
					parentStop(run)
					memberStop(run)
				}
				if c.stage == "stopped" {
					detached.Store(true)
				}
			}
			activeRun := func() domain.RunID {
				active, err := e.db.ListActiveRuns(ctx)
				if err != nil || len(active) != 1 {
					t.Errorf("active sessions = %v, %v; want the launching run", active, err)
					return ""
				}
				return active[0].ID
			}
			var opts domain.LaunchOptions
			inFlight := make(chan struct{})
			switch c.stage {
			case "admitted":
				opts.Admitted = func() { stop(activeRun()) }
			case "creating":
				var once sync.Once
				e.rt.createHook = func() { once.Do(func() { stop(activeRun()) }) }
			case "create fails":
				e.rt.createHook = func() {
					stop(activeRun())
					e.rt.mu.Lock()
					e.rt.createErr = errors.New("create failed")
					e.rt.mu.Unlock()
				}
			case "created", "stopped":
				e.git.watchHook = stop
			case "in flight":
				e.git.watchHook = func(run domain.RunID) {
					go func() {
						defer close(inFlight)
						stop(run)
					}()
					select {
					case <-entered:
					case <-time.After(10 * time.Second):
						t.Error("the parent's stop did not reach the container")
					}
				}
			}
			run, launchErr := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "child", "fake", domain.LaunchTUI, opts)
			if c.stage == "running" {
				if launchErr != nil {
					t.Fatalf("launch: %v", launchErr)
				}
				e.waitStoreStatus(t, run.ID, domain.RunRunning)
				stop(run.ID)
			}
			if c.stage == "in flight" {
				<-inFlight
			}
			if c.who != "member" {
				if !answered {
					t.Fatal("the parent's stop was never made")
				}
				switch {
				case c.handoff == "before" && !errors.Is(answer, detachedMeanwhile):
					t.Fatalf("parent's stop = %v, want the refusal %v", answer, detachedMeanwhile)
				case c.stage == "admitted" && answer == nil:
					t.Fatal("parent's stop at admission answered ok; want it told the session is still starting")
				case c.handoff != "before" && !stopRecorded(answer):
					t.Fatalf("parent's stop = %v, want it recorded", answer)
				}
			}
			if c.want == refused {
				if launchErr != nil {
					t.Fatalf("launch after a refused stop: %v", launchErr)
				}
				e.waitStoreStatus(t, run.ID, domain.RunRunning)
				if got := e.git.commitsFor(run.ID); len(got) != 0 {
					t.Fatalf("commits = %v, want none", got)
				}
				for ev := range sub.Events() {
					if p, ok := ev.Payload.(events.TimelinePayload); ok && ev.RunID == run.ID && p.Kind == events.TimelineKill {
						t.Fatal("a refused stop shows on the timeline")
					}
					if p, ok := ev.Payload.(events.RunStatusPayload); ok && ev.RunID == run.ID && p.To == domain.RunRunning {
						break
					}
				}
				return
			}
			waitTimelineEvent(t, sub, id, events.TimelineKill)
			if c.stage != "running" && launchErr == nil {
				t.Fatal("a launch whose stop stands succeeded")
			}
			var r *domain.Run
			waitFor(t, "the session ends", func() bool {
				var err error
				r, err = e.db.GetRun(ctx, id)
				return err == nil && r.Status.Terminal()
			})
			wantStatus, wantReason := domain.RunAbandoned, "killed"
			if c.want == parentStands {
				wantReason = stoppedByParentReason + "run-parent"
				if c.stage == "running" {
					wantStatus = domain.RunCompleted
				}
			}
			if r.Status != wantStatus || r.Reason != wantReason {
				t.Fatalf("session = %s (%q), want %s (%q)", r.Status, r.Reason, wantStatus, wantReason)
			}
			if n := killEntries(t, e, sub, id); n != 0 {
				t.Fatalf("stop entries after the first = %d, want none", n)
			}
		})
	}
}

// killEntries counts run's stop entries sub has seen and sees up to a note
// published now, after every publish that came before it.
func killEntries(t *testing.T, e *testEnv, sub events.Subscription, run domain.RunID) int {
	t.Helper()
	const end = "end of the count"
	if _, err := e.bus.Publish(t.Context(), events.Event{WorkspaceID: e.ws.ID, RunID: run, Payload: events.TimelinePayload{Kind: events.TimelineNote, Message: end}}); err != nil {
		t.Fatal(err)
	}
	kills := 0
	deadline := time.After(waitTimeout)
	for {
		select {
		case ev, ok := <-sub.Events():
			if !ok {
				t.Fatal("event stream closed while counting stop entries")
			}
			p, isTL := ev.Payload.(events.TimelinePayload)
			switch {
			case !isTL || ev.RunID != run:
			case p.Kind == events.TimelineKill:
				kills++
			case p.Kind == events.TimelineNote && p.Message == end:
				return kills
			}
		case <-deadline:
			t.Fatalf("timed out counting stop entries on run %s", run)
		}
	}
}

// A stop made while a launch retries with an older image, after the
// container it first created would not start, shows once.
func TestStopWhileALaunchRetriesAnOlderImage(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) { cfg.StandardImage = "standard:latest" })
	if _, err := e.sched.EnsureTerminal(t.Context(), e.member.ID); err != nil {
		t.Fatalf("EnsureTerminal: %v", err)
	}
	saved := e.saveTimes(t, 2)
	e.failImageStarts(map[string]string{saved[1]: eoverflowErr})
	sub := e.subscribe(t)
	var run domain.RunID
	creates := 0
	e.rt.createHook = func() {
		if creates++; creates != 2 {
			return
		}
		active, err := e.db.ListActiveRuns(t.Context())
		if err != nil || len(active) != 1 {
			t.Errorf("active sessions = %v, %v; want the launching run", active, err)
			return
		}
		run = active[0].ID
		if err := e.sched.Kill(t.Context(), run, e.member.ID); err != nil {
			t.Errorf("stop: %v", err)
		}
	}
	if _, _, err := e.launchFromSaved(t); err == nil {
		t.Fatal("a launch whose stop stands succeeded")
	}
	waitFor(t, "the session ends", func() bool {
		r, err := e.db.GetRun(t.Context(), run)
		return err == nil && r.Status.Terminal()
	})
	if n := killEntries(t, e, sub, run); n != 1 {
		t.Fatalf("stop entries = %d, want 1", n)
	}
}

func TestLaunchStoresTheLinearIssue(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	const link = "https://linear.app/acme/issue/ENG-123"
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix it", "fake", domain.LaunchTUI, domain.LaunchOptions{LinearIssueURL: link})
	if err != nil {
		t.Fatalf("LaunchWithOptions: %v", err)
	}
	got, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil || got.LinearIssueURL != link {
		t.Fatalf("stored linear issue = %q, %v; want %q", got.LinearIssueURL, err, link)
	}
}

// A handoff and a protection committed while an admitted launch provisions
// survive it: provisioning writes only the columns it owns.
func TestHandoffAndProtectionDuringProvisioningSurvive(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	to := &domain.Member{DisplayName: "Grace", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(ctx, to); err != nil {
		t.Fatalf("create member: %v", err)
	}
	e.git.createHook = func(run domain.RunID) {
		if err := e.db.TransferRun(ctx, run, to.ID); err != nil {
			t.Errorf("transfer run: %v", err)
		}
		if err := e.db.SetRunProtected(ctx, run, true); err != nil {
			t.Errorf("protect run: %v", err)
		}
	}
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "handed off", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	got, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if got.MemberID != to.ID || !got.Protected || got.Worktree == "" || got.Branch == "" {
		t.Fatalf("run after provisioning = owner %s, protected %t, worktree %q, branch %q; want owner %s, protected, and the checkout",
			got.MemberID, got.Protected, got.Worktree, got.Branch, to.ID)
	}
}

// A session a person launches while the server's startup recovery runs is
// theirs, not one the last server left: it starts and keeps running, and is
// never shown as ended on the way, whether recovery lists its row as soon as
// the row is written or once the launch is admitted.
func TestLaunchDuringStartupRecoveryKeepsRunning(t *testing.T) {
	t.Parallel()
	t.Run("from its row", func(t *testing.T) {
		t.Parallel()
		launchDuringRecovery(t, func(o *domain.LaunchOptions, recover func()) { o.Created = func(domain.RunID) { recover() } })
	})
	t.Run("once admitted", func(t *testing.T) {
		t.Parallel()
		launchDuringRecovery(t, func(o *domain.LaunchOptions, recover func()) { o.Admitted = recover })
	})
}

func launchDuringRecovery(t *testing.T, at func(*domain.LaunchOptions, func())) {
	t.Helper()
	e := newTestEnv(t, nil)
	sub := e.subscribe(t)
	var opts domain.LaunchOptions
	at(&opts, func() {
		startScheduler(t, e.sched)
		select {
		case <-e.sched.RecoveryReady():
		case <-time.After(waitTimeout):
			t.Error("startup recovery did not finish")
		}
	})
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix tests", "fake", domain.LaunchTUI, opts)
	if err != nil {
		t.Fatalf("launch during startup recovery: %v", err)
	}
	deadline := time.After(waitTimeout)
	for {
		var ev events.Event
		select {
		case ev = <-sub.Events():
		case <-deadline:
			t.Fatal("timed out waiting for the session's status events")
		}
		p, isStatus := ev.Payload.(events.RunStatusPayload)
		if !isStatus || ev.RunID != run.ID {
			continue
		}
		if p.To.Terminal() {
			t.Fatalf("session launched during startup recovery went %s -> %s (%q) before it ran", p.From, p.To, p.Reason)
		}
		if p.To == domain.RunRunning {
			break
		}
	}
	got, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if got.Status != domain.RunRunning || got.FinishedAt != nil {
		t.Fatalf("session launched during startup recovery is %s (%q), finished at %v; want %s, not finished", got.Status, got.Reason, got.FinishedAt, domain.RunRunning)
	}
	if c := e.rt.byName(string(run.ID)); c == nil || c.currentState() != "running" {
		t.Fatalf("container of the session launched during startup recovery = %v, want running", c)
	}
}

// A launch recovery left to its own start, whose caller goes away before
// the session starts provisioning, ends the session it wrote as any failed
// launch does: no session is left queued with nobody to start it.
func TestLaunchCancelledDuringStartupRecoveryEndsItsSession(t *testing.T) {
	t.Parallel()
	for name, at := range map[string]func(*domain.LaunchOptions, func()){
		"from its row":  func(o *domain.LaunchOptions, f func()) { o.Created = func(domain.RunID) { f() } },
		"once admitted": func(o *domain.LaunchOptions, f func()) { o.Admitted = f },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var id domain.RunID
			var opts domain.LaunchOptions
			at(&opts, func() {
				startScheduler(t, e.sched)
				select {
				case <-e.sched.RecoveryReady():
				case <-time.After(waitTimeout):
					t.Error("startup recovery did not finish")
				}
				cancel()
			})
			created := opts.Created
			opts.Created = func(run domain.RunID) {
				id = run
				if created != nil {
					created(run)
				}
			}
			if _, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "fix tests", "fake", domain.LaunchTUI, opts); err == nil {
				t.Fatal("a launch whose caller went away started")
			}
			got, err := e.db.GetRun(t.Context(), id)
			if err != nil {
				t.Fatalf("GetRun: %v", err)
			}
			if got.Status != domain.RunFailed || !strings.HasPrefix(got.Reason, "provisioning: ") {
				t.Fatalf("session of a launch whose caller went away is %s (%q); want %s with the launch's error", got.Status, got.Reason, domain.RunFailed)
			}
		})
	}
}
