package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// keptVMGit is vmCheckoutGit with the part of rule 5 an end relies on: a
// check that finds the VM there and not running records that it did not
// run, and the gate then keeps the checkout.
type keptVMGit struct {
	*vmCheckoutGit
	unchecked atomic.Bool
}

func (g *keptVMGit) CheckUncarried(_ context.Context, run domain.RunID) error {
	if !g.rt.serves(run) && g.rt.byName(string(run)) != nil {
		g.unchecked.Store(true)
	}
	return nil
}

func (g *keptVMGit) RemoveRunCheckout(ctx context.Context, run domain.RunID) error {
	if g.unchecked.Load() {
		return fmt.Errorf("the check did not run in the VM: %w", gitengine.ErrCheckoutKept)
	}
	return g.vmCheckoutGit.RemoveRunCheckout(ctx, run)
}

// bootTries is how many boots for its end host memory refused run.
func (e *testEnv) bootTries(run domain.RunID) (int, bool) {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	entry := e.sched.runs[run]
	if entry == nil || entry.end == nil {
		return 0, false
	}
	return entry.end.BootTries, true
}

// A saved VM that will not boot for the end's commit, or that host memory
// never admits, takes the no-boot exit: the VM goes, the checkout disk
// stays with the boot error on the timeline, and nothing is committed.
func TestTheNoBootExitKeepsTheCheckoutDisk(t *testing.T) {
	t.Parallel()
	for _, cause := range []string{"boot fails", "memory never admits it"} {
		t.Run(cause, func(t *testing.T) {
			t.Parallel()
			clock, advance := movableClock()
			var kg *keptVMGit
			var short atomic.Bool
			e, vr, _, _ := newVMEnv(t, func(cfg *Config) {
				cfg.Now = clock
				cfg.captureAnswer = 50 * time.Millisecond
				cfg.hostMemory = func() (uint64, uint64, error) {
					if short.Load() {
						return 32 << 30, 1 << 20, nil
					}
					return 32 << 30, 24 << 30, nil
				}
				kg = &keptVMGit{vmCheckoutGit: cfg.Git.(*vmCheckoutGit)}
				cfg.Git = kg
			})
			sub := e.subscribe(t)
			run := e.launchACP(t, "say pong")
			waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
			e.sleepRun(t, run.ID)
			want := "no space left on device"
			if cause == "boot fails" {
				vr.mu.Lock()
				vr.bootErr = errors.New("boot: " + want)
				vr.mu.Unlock()
			} else {
				short.Store(true)
				want = ErrMemoryPressure.Error()
			}
			if err := e.end(t, run.ID, "close"); err != nil {
				t.Fatalf("close: %v", err)
			}
			for tries := 1; cause != "boot fails"; tries++ {
				waitFor(t, "the next refused boot", func() bool {
					e.sched.drainOne(t.Context())
					got, ending := e.bootTries(run.ID)
					return !ending || got >= tries
				})
				if _, ending := e.bootTries(run.ID); !ending {
					break
				}
				advance(cleanupRetryMax)
			}
			e.waitEnded(t, run.ID)
			row := e.waitTerminal(t, run.ID)
			if _, err := os.Stat(row.Worktree); err != nil || row.Status != domain.RunAbandoned {
				t.Fatalf("checkout %v, status %s; want the checkout kept and the session abandoned", err, row.Status)
			}
			if e.rt.byName(string(run.ID)) != nil || !kg.unchecked.Load() || len(e.git.commitsFor(run.ID)) != 0 {
				t.Fatalf("VM kept %v, check asked of the stopped VM %v, commits %q; want the VM gone after the check and no commit",
					e.rt.byName(string(run.ID)) != nil, kg.unchecked.Load(), e.git.commitsFor(run.ID))
			}
			for {
				ev := waitTimelineEvent(t, sub, run.ID, events.TimelineNote)
				if msg := ev.Payload.(events.TimelinePayload).Message; strings.Contains(msg, "could not boot") && strings.Contains(msg, want) {
					break
				}
			}
		})
	}
}

// A boot for the end that host memory refuses is tried again once its
// backoff passes, and then saves the work.
func TestAnEndRetriesAfterARefusalForMemory(t *testing.T) {
	t.Parallel()
	clock, advance := movableClock()
	var short atomic.Bool
	e, vr, _, _ := newVMEnv(t, func(cfg *Config) {
		cfg.Now = clock
		cfg.captureAnswer = 50 * time.Millisecond
		cfg.hostMemory = func() (uint64, uint64, error) {
			if short.Load() {
				return 32 << 30, 1 << 20, nil
			}
			return 32 << 30, 24 << 30, nil
		}
	})
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	short.Store(true)
	if err := e.end(t, run.ID, "close"); err != nil {
		t.Fatalf("close: %v", err)
	}
	waitFor(t, "the refused boot recorded", func() bool {
		got, _ := e.bootTries(run.ID)
		return got == 1
	})
	// The end waits with its job stopped, so nothing holds the session.
	waitFor(t, "the end to wait", func() bool { return e.sched.Sandbox(run.ID).Step == protocol.SandboxStepWaitForMemory })
	e.sched.mu.Lock()
	retryAt := e.sched.runs[run.ID].end.RetryAt.UTC().Format(time.RFC3339)
	e.sched.mu.Unlock()
	if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxEnding || !strings.Contains(got.Error, ErrMemoryPressure.Error()) || got.RetryAt != retryAt || vr.boots.Load() != 0 {
		t.Fatalf("sandbox %+v after %d boots; want it ending with no boot, the refusal and its next try at %s", got, vr.boots.Load(), retryAt)
	}
	short.Store(false)
	e.sched.drainOne(t.Context())
	if got, _ := e.bootTries(run.ID); got != 1 || vr.boots.Load() != 0 {
		t.Fatalf("%d refused boots, %d boots before the backoff passed; want the end left waiting", got, vr.boots.Load())
	}
	advance(cleanupRetryBase)
	waitFor(t, "the end run again", func() bool {
		e.sched.drainOne(t.Context())
		_, ending := e.bootTries(run.ID)
		return !ending
	})
	e.waitEnded(t, run.ID)
	if row := e.waitTerminal(t, run.ID); row.Status != domain.RunAbandoned || len(e.git.commitsFor(run.ID)) != 1 || vr.boots.Load() != 1 || e.rt.byName(string(run.ID)) != nil {
		t.Fatalf("status %s, commits %q, %d boots, VM kept %v; want the work committed by one boot and the VM gone",
			row.Status, e.git.commitsFor(run.ID), vr.boots.Load(), e.rt.byName(string(run.ID)) != nil)
	}
}

// An end whose boot host memory refuses makes room as a wake does, by
// saving a session VM nobody uses, and boots at once.
func TestAnEndMakesRoomForItsBoot(t *testing.T) {
	t.Parallel()
	floor := memoryFloor(32 << 30)
	var (
		tight atomic.Bool
		other atomic.Value
		vr    *checkoutVMs
	)
	e, vms, _, _ := newVMEnv(t, func(cfg *Config) {
		cfg.captureAnswer = 50 * time.Millisecond
		cfg.hostMemory = func() (uint64, uint64, error) {
			if cid, _ := other.Load().(runtime.ID); tight.Load() && !vr.isSaved(cid) {
				return 32 << 30, floor + startupMemoryBytes - 1, nil
			}
			return 32 << 30, 24 << 30, nil
		}
	})
	vr = vms
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	idle := e.launchACP(t, "say pong")
	waitItems(t, e.sched, idle.ID, "the other task's turn", turnEnded("end_turn", 1))
	cid := e.cid(t, idle.ID)
	waitFor(t, "the other session idle, its guest let go", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.liveFactsLocked(e.sched.runs[idle.ID]).busy == "" && e.sched.guestsNeeded[cid] == 0
	})
	other.Store(cid)
	tight.Store(true)
	if err := e.end(t, run.ID, "close"); err != nil {
		t.Fatalf("close: %v", err)
	}
	waitFor(t, "the end to finish or wait", func() bool {
		_, ending := e.bootTries(run.ID)
		return !ending || e.sched.Sandbox(run.ID).Step == protocol.SandboxStepWaitForMemory
	})
	if tries, ending := e.bootTries(run.ID); ending {
		t.Fatalf("the end waits after %d refused boots; want it to make room and boot", tries)
	}
	e.waitEnded(t, run.ID)
	if len(e.git.commitsFor(run.ID)) != 1 || vr.boots.Load() != 1 || !vr.isSaved(cid) || e.rt.byName(string(run.ID)) != nil {
		t.Fatalf("commits %q, %d boots, idle VM saved %v, VM kept %v; want the idle VM saved, one boot, the work committed and the VM gone",
			e.git.commitsFor(run.ID), vr.boots.Load(), vr.isSaved(cid), e.rt.byName(string(run.ID)) != nil)
	}
}

// A release whose VM does not boot says the checkout is kept, and never
// that the work is on the branch.
func TestAReleaseWithNoBootSaysTheCheckoutIsKept(t *testing.T) {
	t.Parallel()
	e, vr, _, _ := newVMEnv(t, func(cfg *Config) {
		cfg.captureAnswer = 50 * time.Millisecond
		cfg.RunReleaseAfter = time.Hour
	})
	sub := e.subscribe(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	vr.mu.Lock()
	vr.bootErr = errors.New("boot: no space left on device")
	vr.mu.Unlock()
	e.unused(run.ID)
	e.releasePasses(t, run.ID)
	noBoot := false
	for {
		msg := waitTimelineEvent(t, sub, run.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message
		if strings.Contains(msg, "committed") || strings.Contains(msg, "its work is on branch") {
			t.Fatalf("a release whose VM did not boot notes %q", msg)
		}
		noBoot = noBoot || strings.Contains(msg, "could not boot")
		if strings.HasPrefix(msg, "Released this session's sandbox") {
			if !strings.Contains(msg, "keeps its checkout") {
				t.Fatalf("the release notes %q; want it to say the checkout is kept", msg)
			}
			break
		}
	}
	if !noBoot {
		t.Fatal("the release did not note the failed boot")
	}
	if row, err := e.db.GetRun(t.Context(), run.ID); err != nil || !row.Status.Live() || e.rt.byName(string(run.ID)) != nil {
		t.Fatalf("row %+v, %v, VM kept %v; want the session open and its VM gone", row, err, e.rt.byName(string(run.ID)) != nil)
	}
}

// A delete of a session whose end waits for host memory is answered at
// once with the refusal, and a delete again spends no boot try.
func TestADeleteWhileTheEndWaitsForMemoryAnswersAtOnce(t *testing.T) {
	t.Parallel()
	var short atomic.Bool
	e, _, _, _ := newVMEnv(t, func(cfg *Config) {
		cfg.captureAnswer = 50 * time.Millisecond
		cfg.hostMemory = func() (uint64, uint64, error) {
			if short.Load() {
				return 32 << 30, 1 << 20, nil
			}
			return 32 << 30, 24 << 30, nil
		}
	})
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	short.Store(true)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for range 2 {
		if err := e.sched.DeleteRun(ctx, run.ID, e.member.ID); !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), ErrMemoryPressure.Error()) {
			t.Fatalf("DeleteRun while the end waits for memory = %v; want the refusal naming it", err)
		}
	}
	if tries, ending := e.bootTries(run.ID); !ending || tries != 1 {
		t.Fatalf("after two deletes: ending %v after %d refused boots; want the end's one", ending, tries)
	}
	if _, err := e.db.GetRun(ctx, run.ID); err != nil {
		t.Fatalf("the session's row after the refused deletes: %v", err)
	}
}

// A resume whose first step host memory refuses the boot it needs ends the
// session again as it was and says so; the end it leaves saves the work
// once its backoff passes.
func TestAResumeRefusedMemoryForItsSaveEndsAsBefore(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	clock, advance := movableClock()
	var short atomic.Bool
	e, vr, _, _ := newVMEnv(t, func(cfg *Config) {
		cfg.Now = clock
		cfg.hostMemory = func() (uint64, uint64, error) {
			if short.Load() {
				return 32 << 30, 1 << 20, nil
			}
			return 32 << 30, 24 << 30, nil
		}
	})
	sub := e.subscribe(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	// As recovery adopts the sandbox an earlier server kept.
	if _, err := e.db.UpdateRunStatus(ctx, run.ID, domain.RunMerged, "closed", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	entry.status, entry.reason, entry.finalizing = domain.RunMerged, "closed", true
	entry.end = &endIntent{Kind: endKindEnding, Outcome: domain.RunMerged, Reason: "closed", Prefix: commitPrefix(domain.RunMerged), Step: protocol.SandboxStepSave}
	e.sched.mu.Unlock()
	short.Store(true)
	if _, err := e.sched.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	for {
		ev := waitTimelineEvent(t, sub, run.ID, events.TimelineNote)
		if strings.Contains(ev.Payload.(events.TimelinePayload).Message, "did not resume") {
			break
		}
	}
	row := e.waitStoreStatus(t, run.ID, domain.RunMerged)
	if tries, ending := e.bootTries(run.ID); row.Reason != "closed" || !ending || tries != 1 || vr.boots.Load() != 0 || e.rt.byName(string(run.ID)) == nil {
		t.Fatalf("after the refused resume: reason %q, ending %v after %d refused boots, %d boots, VM kept %v; want the session ended as before with its VM and its end waiting",
			row.Reason, ending, tries, vr.boots.Load(), e.rt.byName(string(run.ID)) != nil)
	}
	short.Store(false)
	advance(cleanupRetryBase)
	waitFor(t, "the end run again", func() bool {
		e.sched.drainOne(ctx)
		_, ending := e.bootTries(run.ID)
		return !ending
	})
	e.waitEnded(t, run.ID)
	if got := e.waitTerminal(t, run.ID); got.Status != domain.RunMerged || len(e.git.commitsFor(run.ID)) != 1 || e.rt.byName(string(run.ID)) != nil {
		t.Fatalf("status %s, commits %q, VM kept %v; want the work committed once and the VM gone",
			got.Status, e.git.commitsFor(run.ID), e.rt.byName(string(run.ID)) != nil)
	}
}
