package scheduler

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// contextFile is run's context file under root, and whether it exists.
func contextFile(root string, run domain.RunID) (string, bool) {
	body, err := os.ReadFile(filepath.Join(root, string(run), coordtransport.ContextName))
	return string(body), err == nil
}

// failContextRemoval makes every removal of the context file fail.
func failContextRemoval(name string) error {
	if name == coordtransport.ContextName {
		return errors.New("permission denied")
	}
	return nil
}

// The context file holds the whole pack a launch or open last recorded,
// and nothing once an open finds the switch off. A launch with the switch
// off writes none.
func TestKnowledgeTheContextFileHoldsTheLatestPack(t *testing.T) {
	t.Run("switch on, then off", func(t *testing.T) {
		h := &hookedMemory{}
		e := newSwitchEnv(t, withHookedMemory(t, h))
		seedKnowledge(t, e.testEnv, h.Service, true)
		run := e.launch(t, "say pong", domain.LaunchACP)
		waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
		launch := latestDelivery(t, e.testEnv, run.ID)
		if got, ok := contextFile(e.coord.root, run.ID); !ok || got != launch.Body {
			t.Fatalf("context file after the launch %q (exists %v); want the launch's whole pack %q", got, ok, launch.Body)
		}
		addRule(t, e.testEnv, h.Service)
		if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow); err != nil {
			t.Fatalf("switch to Standard: %v", err)
		}
		d := openDelivery(t, e.testEnv, run.ID, launch.ID, channelSystemPrompt)
		if got, _ := contextFile(e.coord.root, run.ID); got != d.Body || !strings.Contains(got, laterRule) {
			t.Fatalf("context file after the switch %q; want the open's whole pack %q", got, d.Body)
		}
		switchOff(t, e.testEnv)
		if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchACP, admitNow); err != nil {
			t.Fatalf("switch to Enhanced: %v", err)
		}
		if got, ok := contextFile(e.coord.root, run.ID); ok {
			t.Fatalf("context file after an open with the switch off %q; want none", got)
		}
	})
	t.Run("Enhanced restart with the switch off", func(t *testing.T) {
		h := &hookedMemory{}
		e := newSwitchEnv(t, withHookedMemory(t, h))
		seedKnowledge(t, e.testEnv, h.Service, true)
		run := e.launch(t, "say pong", domain.LaunchACP)
		waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
		switchOff(t, e.testEnv)
		if err := e.sched.Close(); err != nil {
			t.Fatal(err)
		}
		cfg := e.cfg
		cfg.PTY = newFakePTY()
		cfg.PTY.(*fakePTY).logDir = e.pty.logDir
		s2, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s2.Close() })
		s2.UseCoordination(e.coord, e.bin)
		startScheduler(t, s2)
		waitFor(t, "the session open again", func() bool { return s2.acp.session(run.ID) != nil })
		if got, ok := contextFile(e.coord.root, run.ID); ok {
			t.Fatalf("context file after a restart with the switch off %q; want none", got)
		}
	})
	t.Run("switch off at launch", func(t *testing.T) {
		h := &hookedMemory{}
		e := newSwitchEnv(t, withHookedMemory(t, h))
		seedKnowledge(t, e.testEnv, h.Service, false)
		run := e.launch(t, "say pong", domain.LaunchACP)
		waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
		if got, ok := contextFile(e.coord.root, run.ID); ok {
			t.Fatalf("context file with the switch off %q; want none", got)
		}
	})
}

// A handoff takes the previous owner's pack out of the context file
// without waiting for the session's ownership; the first message after it
// writes the new owner's.
func TestKnowledgeAHandoffTakesThePreviousOwnersPackOut(t *testing.T) {
	e := newHandoffEnv(t)
	c, _ := withCoordination(t, e.testEnv)
	e.launch(t)
	if got, _ := contextFile(c.root, e.run.ID); !strings.Contains(got, e.seed.ruleText) {
		t.Fatalf("context file after the launch %q; want the launcher's pack", got)
	}
	if err := e.db.TransferRun(t.Context(), e.run.ID, e.to.ID); err != nil {
		t.Fatal(err)
	}
	release := e.hold(t)
	done := make(chan error, 1)
	go func() {
		done <- e.sched.RecordHandoffOperation(t.Context(), e.run.ID, e.member.ID, "handoff-1", time.Now())
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RecordHandoffOperation: %v", err)
		}
	case <-time.After(waitTimeout):
		t.Fatal("the handoff's file removal waited for the session's ownership")
	}
	release()
	if got, ok := contextFile(c.root, e.run.ID); ok {
		t.Fatalf("context file after the handoff %q; want none", got)
	}
	e.prompt(t, e.sched, e.run.ID, "hello")
	var d *store.KnowledgeDelivery
	waitFor(t, "the new owner's pack", func() bool { d = latestDelivery(t, e.testEnv, e.run.ID); return d.Member == e.to.ID })
	if got, _ := contextFile(c.root, e.run.ID); got != d.Body || strings.Contains(got, e.seed.ruleText) {
		t.Fatalf("context file after the first message %q; want the new owner's pack %q", got, d.Body)
	}
}

// One session's packs are recorded and put in its files one at a time, so
// a pack recorded later never lands under an earlier one, and a pack the
// store refuses at its fence, after a purge, is replaced by the pack
// resolved again before anyone else writes.
func TestKnowledgePackFilesAreWrittenOneAtATime(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seed := seedKnowledge(t, e.testEnv, h.Service, true)
	run := e.launch(t, "say pong", domain.LaunchACP)
	waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
	stored, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	before := len(deliveries(t, e.testEnv, run.ID))
	entered, hold := make(chan struct{}), make(chan struct{})
	first := true
	e.coord.failWrite = func(files map[string][]byte) error {
		if _, ok := files[coordtransport.ContextName]; ok && first {
			first = false
			// A purge after the first pack was recorded.
			if _, err := h.Remove(t.Context(), e.member.ID, protocol.MemoryRmParams{WorkspaceID: string(e.ws.ID), ID: seed.pin}); err != nil {
				return err
			}
			close(entered)
			<-hold
		}
		return nil
	}
	resolved := make(chan error, 2)
	go func() {
		_, err := e.sched.resolvePack(t.Context(), stored, openRoute(channelFirstMessage, true), nil)
		resolved <- err
	}()
	<-entered
	go func() {
		_, err := e.sched.resolvePack(t.Context(), stored, openRoute(channelFirstMessage, true), nil)
		resolved <- err
	}()
	time.Sleep(200 * time.Millisecond)
	if got := len(deliveries(t, e.testEnv, run.ID)); got != before+1 {
		t.Fatalf("%d deliveries while the first pack's write is held; want only its own recorded", got-before)
	}
	close(hold)
	for range 2 {
		if err := <-resolved; err != nil {
			t.Fatalf("resolve: %v", err)
		}
	}
	d := latestDelivery(t, e.testEnv, run.ID)
	if got, _ := contextFile(e.coord.root, run.ID); got != d.Body || strings.Contains(got, seed.pinTitle) || d.File != store.KnowledgeFileWritten {
		t.Fatalf("context file %q with delivery %+v; want the newest pack, without the purged note, written", got, d)
	}
}

// A context file that cannot be taken out refuses a mode switch before
// either agent stops, leaving the session as it was.
func TestKnowledgeAContextFileThatCannotChangeKeepsTheSession(t *testing.T) {
	t.Run("file not removed", func(t *testing.T) {
		h := &hookedMemory{}
		e := newSwitchEnv(t, withHookedMemory(t, h))
		seedKnowledge(t, e.testEnv, h.Service, true)
		run := e.launch(t, "say pong", domain.LaunchACP)
		waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
		e.coord.failRemove = failContextRemoval
		err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow)
		if err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Fatalf("switch to Standard = %v; want it refused with the removal's error", err)
		}
		e.sched.mu.Lock()
		mode := e.sched.runs[run.ID].launchMode
		e.sched.mu.Unlock()
		if mode != domain.LaunchACP || len(e.sup.ran()) != 0 || e.sched.acp.session(run.ID) == nil {
			t.Fatalf("after the refused switch the session is %s with terminal commands %q; want it Enhanced, its agent untouched", mode, e.sup.ran())
		}
	})
}

// A Standard session resumed after a pause runs again only on files that
// hold its owner's pack: the resume is an open that rewrites them before
// the agent thaws, and one whose files cannot be set right stays paused.
func TestKnowledgeAResumeSetsTheFilesBeforeTheAgentRuns(t *testing.T) {
	launch := func(t *testing.T, agent string) (*testEnv, *recordingCoordinator, *hookedMemory, *domain.Run) {
		t.Helper()
		h := &hookedMemory{}
		e := newTestEnv(t, func(cfg *Config) {
			withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
			withHookedMemory(t, h)(cfg)
		})
		rc := recordingCoordination(t, e)
		seedKnowledge(t, e, h.Service, true)
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", agent, domain.LaunchTUI)
		if err != nil {
			t.Fatal(err)
		}
		if err = e.sched.Pause(t.Context(), run.ID, e.member.ID); err != nil {
			t.Fatalf("Pause: %v", err)
		}
		return e, rc, h, run
	}
	t.Run("rule added while paused", func(t *testing.T) {
		e, rc, h, run := launch(t, "copilot")
		launched := latestDelivery(t, e, run.ID)
		addRule(t, e, h.Service)
		if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err != nil {
			t.Fatalf("Resume: %v", err)
		}
		d := latestDelivery(t, e, run.ID)
		if d.ID == launched.ID || d.Channel != channelFile || d.File != store.KnowledgeFileWritten {
			t.Fatalf("delivery after the resume %+v; want the open's, written", d)
		}
		if got, _ := contextFile(rc.root, run.ID); got != d.Body || !strings.Contains(got, laterRule) {
			t.Fatalf("context file after the resume %q; want the open's pack", got)
		}
	})
	t.Run("switch off while paused", func(t *testing.T) {
		e, rc, _, run := launch(t, "copilot")
		switchOff(t, e)
		if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err != nil {
			t.Fatalf("Resume: %v", err)
		}
		if got, ok := contextFile(rc.root, run.ID); ok {
			t.Fatalf("context file after a resume with the switch off %q; want none", got)
		}
	})
	t.Run("handoff in progress", func(t *testing.T) {
		e, rc, _, run := launch(t, "copilot")
		release, err := e.sched.tryHoldOwnership(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		resumed := make(chan error, 1)
		go func() { resumed <- e.sched.Resume(t.Context(), run.ID, e.member.ID) }()
		select {
		case err = <-resumed:
		case <-time.After(waitTimeout):
			t.Fatal("the resume waited for the ownership a handoff holds")
		}
		if err != nil {
			t.Fatalf("Resume: %v", err)
		}
		profile, _ := harness.Lookup("copilot")
		if got, ok := contextFile(rc.root, run.ID); ok || strings.Contains(rc.fileBody(run.ID, profile.InstructionsFile), "<cloudfield-context") {
			t.Fatalf("after a resume during a handoff the context file is %q (exists %v); want no pack in either file", got, ok)
		}
	})
	t.Run("pack not built", func(t *testing.T) {
		e, rc, h, run := launch(t, "claude")
		if _, ok := contextFile(rc.root, run.ID); !ok {
			t.Fatal("the launch wrote no context file")
		}
		h.fail.Store(true)
		if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err != nil {
			t.Fatalf("Resume: %v", err)
		}
		if got, ok := contextFile(rc.root, run.ID); ok {
			t.Fatalf("context file after an open that built no pack %q; want none", got)
		}
	})
	t.Run("Enhanced, file not removed", func(t *testing.T) {
		h := &hookedMemory{}
		e := newSwitchEnv(t, withHookedMemory(t, h))
		seedKnowledge(t, e.testEnv, h.Service, true)
		run := e.launch(t, "say pong", domain.LaunchACP)
		waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
		if err := e.sched.Pause(t.Context(), run.ID, e.member.ID); err != nil {
			t.Fatalf("Pause: %v", err)
		}
		switchOff(t, e.testEnv)
		e.coord.failRemove = failContextRemoval
		if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err == nil || !strings.Contains(err.Error(), "stays paused") {
			t.Fatalf("Resume = %v; want it refused, paused", err)
		}
		e.sched.mu.Lock()
		paused := e.sched.runs[run.ID].paused
		e.sched.mu.Unlock()
		if !paused {
			t.Fatal("the session whose context file stayed did not stay paused")
		}
	})
}

// A halted VM is run again only once its files hold no pack it must not
// read: while a handoff holds the session's ownership, which the wake
// tries once, its context file is taken out and its instructions file
// carries the role card alone. One whose context file cannot be taken
// out stays halted, as it was.
func TestKnowledgeAHaltedWakeClearsTheFilesFirst(t *testing.T) {
	launch := func(t *testing.T) (*testEnv, *haltRuntime, *recordingCoordinator, domain.RunID, string) {
		t.Helper()
		h := &hookedMemory{}
		var hr *haltRuntime
		e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
			hr = &haltRuntime{memoryRuntime: mr}
			return hr
		}, withServerBinary(fakeServerBinary(t, "brief cli")), withHookedMemory(t, h), func(cfg *Config) {
			cfg.VMSleepAfter, cfg.VMUnloadAfter = time.Nanosecond, time.Hour
		})
		rc := recordingCoordination(t, e)
		seedKnowledge(t, e, h.Service, true)
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "copilot", domain.LaunchTUI)
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the container running", func() bool { return containerState(e.container(t, run.ID)) == "running" })
		e.sched.mu.Lock()
		e.sched.runs[run.ID].activity = domain.ActivityAnswered
		e.sched.mu.Unlock()
		e.sleepRun(t, run.ID)
		if !hr.Halted(t.Context(), e.cid(t, run.ID)) {
			t.Fatal("the sleeping Standard VM is not halted in memory")
		}
		profile, _ := harness.Lookup("copilot")
		return e, hr, rc, run.ID, profile.InstructionsFile
	}
	t.Run("handoff in progress", func(t *testing.T) {
		e, hr, rc, run, name := launch(t)
		release, err := e.sched.tryHoldOwnership(run)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		var file, ctxFile string
		var ctxExists bool
		hr.onUnhalt = func() {
			file = rc.fileBody(run, name)
			ctxFile, ctxExists = contextFile(rc.root, run)
		}
		woke := make(chan error, 1)
		go func() { woke <- e.sched.Wake(t.Context(), run, "mail") }()
		select {
		case err = <-woke:
		case <-time.After(waitTimeout):
			t.Fatal("the wake waited for the ownership a handoff holds")
		}
		if err != nil && !errors.Is(err, domain.ErrWakeHeld) {
			t.Fatalf("Wake: %v", err)
		}
		if hr.unhalts.Load() != 1 {
			t.Fatalf("the wake ran %d unhalts; want the halted VM run again", hr.unhalts.Load())
		}
		if ctxExists || strings.Contains(file, "<cloudfield-context") || !strings.Contains(file, "You are Cloudfield session") {
			t.Fatalf("as the VM ran again its context file was %q (exists %v) and its instructions file %q; want no pack in either", ctxFile, ctxExists, file)
		}
	})
	t.Run("file not removed", func(t *testing.T) {
		e, hr, rc, run, _ := launch(t)
		switchOff(t, e)
		rc.failRemove = failContextRemoval
		if err := e.sched.Wake(t.Context(), run, "mail"); err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Fatalf("Wake = %v; want the removal's error", err)
		}
		if hr.unhalts.Load() != 0 || !hr.Halted(t.Context(), e.cid(t, run)) || e.sched.Sleep(run).AsleepSince == nil {
			t.Fatalf("after the failed wake: %d unhalts, halted %v; want the VM halted as it was", hr.unhalts.Load(), hr.Halted(t.Context(), e.cid(t, run)))
		}
	})
}

// A server restart that cannot rewrite a surviving agent's instructions
// file takes the file out, so the agent no longer reads its launch's
// pack. One that cannot take it out either keeps the container and
// leaves the session to the next start, saying why.
func TestKnowledgeARestartNeverLeavesTheLaunchPackInTheFile(t *testing.T) {
	for _, removable := range []bool{true, false} {
		t.Run(map[bool]string{true: "file removed", false: "file not removed"}[removable], func(t *testing.T) {
			h := &hookedMemory{}
			e := newTestEnv(t, func(cfg *Config) {
				withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
				withHookedMemory(t, h)(cfg)
			})
			rc := recordingCoordination(t, e)
			seed := seedKnowledge(t, e, h.Service, true)
			run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "copilot", domain.LaunchTUI)
			if err != nil {
				t.Fatal(err)
			}
			profile, _ := harness.Lookup("copilot")
			name := profile.InstructionsFile
			sub := e.subscribe(t)
			if err = e.sched.Close(); err != nil {
				t.Fatal(err)
			}
			rc.failWrite = func(files map[string][]byte) error {
				if _, ok := files[name]; ok {
					return errors.New("no space left on device")
				}
				return nil
			}
			if !removable {
				rc.failRemove = func(string) error { return errors.New("read-only file system") }
			}
			s2 := e.newScheduler(t, e.rt, newFakePTY())
			s2.UseCoordination(rc, t.TempDir(), true)
			startScheduler(t, s2)
			want := "instructions file not rewritten: "
			if !removable {
				want = "session not taken up after the restart: "
			}
			for {
				msg := waitTimelineEvent(t, sub, run.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message
				if !strings.HasPrefix(msg, want) {
					continue
				}
				if strings.Contains(msg, seed.ruleText) {
					t.Fatalf("timeline note %q; want no pack text", msg)
				}
				break
			}
			body, readErr := os.ReadFile(filepath.Join(rc.root, string(run.ID), name))
			s2.mu.Lock()
			entry := s2.runs[run.ID]
			s2.mu.Unlock()
			if removable {
				if readErr == nil {
					t.Fatalf("instructions file after a restart that could not rewrite it %q; want it taken out", body)
				}
				return
			}
			if containerState(e.rt.byName(string(run.ID))) != "running" || entry == nil || entry.destroyPending {
				t.Fatal("a restart whose file could not be taken out destroyed the surviving container")
			}
		})
	}
}

// A retained Enhanced session is relaunched only once its context file
// holds no pack it must not read: one that cannot be taken out rolls the
// relaunch back before the sandbox runs again.
func TestKnowledgeAnEnhancedRelaunchClearsTheFileFirst(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h), func(cfg *Config) { cfg.RunContainerTTL = time.Hour })
	seedKnowledge(t, e.testEnv, h.Service, true)
	run := e.launch(t, "say pong", domain.LaunchACP)
	waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	switchOff(t, e.testEnv)
	e.coord.failRemove = failContextRemoval
	closed := containerState(e.container(t, run.ID))
	if _, err := e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("Relaunch = %v; want the removal's error", err)
	}
	if got, err := e.db.GetRun(t.Context(), run.ID); err != nil || !got.Status.Terminal() {
		t.Fatalf("session after the refused relaunch %+v, %v; want it still closed", got, err)
	}
	if state := containerState(e.container(t, run.ID)); state != closed {
		t.Fatalf("container after the refused relaunch is %s; want it %s, as the session closed", state, closed)
	}
}
