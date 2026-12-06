package scheduler

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// packedCopilot launches a running Standard Copilot session given a pack,
// and returns its instructions file's name.
func packedCopilot(t *testing.T) (*testEnv, *recordingCoordinator, *hookedMemory, packSeed, domain.RunID, string) {
	t.Helper()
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
	if got, ok := contextFile(rc.root, run.ID); !ok || !strings.Contains(got, seed.pinTitle) {
		t.Fatalf("context file after the launch %q (exists %v); want the pack", got, ok)
	}
	return e, rc, h, seed, run.ID, profile.InstructionsFile
}

// assertNoPack fails unless run's context file is gone and its
// instructions file holds the role card and no pack.
func assertNoPack(t *testing.T, rc *recordingCoordinator, run domain.RunID, name string, seed packSeed, why string) {
	t.Helper()
	file := rc.fileBody(run, name)
	if got, ok := contextFile(rc.root, run); ok || strings.Contains(file, "<cloudfield-context") || strings.Contains(file, seed.pinTitle) ||
		!strings.Contains(file, "You are Cloudfield session") {
		t.Fatalf("%s: context file %q (exists %v), instructions file %q; want no pack in either", why, got, ok, file)
	}
}

func purgePin(t *testing.T, e *testEnv, h *hookedMemory, seed packSeed) {
	t.Helper()
	if _, err := h.Remove(t.Context(), e.member.ID, protocol.MemoryRmParams{WorkspaceID: string(e.ws.ID), ID: seed.pin}); err != nil {
		t.Fatal(err)
	}
}

// A purge of a note a running session's pack holds, and a switch-off,
// take the pack out of its context file and its running instructions
// file.
func TestKnowledgeAWithdrawnPackLeavesTheRunningSessionsFiles(t *testing.T) {
	t.Run("purge", func(t *testing.T) {
		e, rc, h, seed, run, name := packedCopilot(t)
		purgePin(t, e, h, seed)
		e.sched.ClearWithdrawnPacks(t.Context(), "")
		assertNoPack(t, rc, run, name, seed, "after the purge")
	})
	t.Run("switch off", func(t *testing.T) {
		e, rc, _, _, run, name := packedCopilot(t)
		switchOff(t, e)
		e.sched.ClearWithdrawnPacks(t.Context(), e.ws.ID)
		file := rc.fileBody(run, name)
		if got, ok := contextFile(rc.root, run); ok || strings.Contains(file, "<cloudfield-context") {
			t.Fatalf("after the switch-off: context file %q (exists %v), instructions file %q; want no pack in either", got, ok, file)
		}
	})
	t.Run("purge whose caller left", func(t *testing.T) {
		e, rc, h, seed, run, name := packedCopilot(t)
		purgePin(t, e, h, seed)
		left, cancel := context.WithCancel(t.Context())
		cancel()
		e.sched.ClearWithdrawnPacks(left, "")
		assertNoPack(t, rc, run, name, seed, "after the purge whose caller left")
	})
	t.Run("pack still allowed", func(t *testing.T) {
		e, rc, _, seed, run, _ := packedCopilot(t)
		e.sched.ClearWithdrawnPacks(t.Context(), "")
		if got, ok := contextFile(rc.root, run); !ok || !strings.Contains(got, seed.pinTitle) {
			t.Fatalf("a sweep with nothing withdrawn left the context file %q (exists %v); want the pack", got, ok)
		}
	})
}

// A paused Enhanced session resumed after a purge thaws on files that
// hold none of the purged text.
func TestKnowledgeAResumeAfterAPurgeLeavesNoPurgedText(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seed := seedKnowledge(t, e.testEnv, h.Service, true)
	run := e.launch(t, "say pong", domain.LaunchACP)
	waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
	if got, ok := contextFile(e.coord.root, run.ID); !ok || !strings.Contains(got, seed.pinTitle) {
		t.Fatalf("context file after the launch %q (exists %v); want the pack", got, ok)
	}
	if err := e.sched.Pause(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	purgePin(t, e.testEnv, h, seed)
	var atThaw string
	e.rt.resumeHook = func() { atThaw, _ = contextFile(e.coord.root, run.ID) }
	if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if strings.Contains(atThaw, seed.pinTitle) {
		t.Fatalf("context file as the sandbox thawed %q; want no purged text", atThaw)
	}
}

// A session whose context file cannot be taken out after a purge gets
// the error in its timeline, and its instructions file still loses the
// pack; the purge stands.
func TestKnowledgeAPackThatCannotLeaveIsReported(t *testing.T) {
	e, rc, h, seed, run, name := packedCopilot(t)
	sub := e.subscribe(t)
	rc.failRemove = failContextRemoval
	purgePin(t, e, h, seed)
	e.sched.ClearWithdrawnPacks(t.Context(), "")
	for {
		msg := waitTimelineEvent(t, sub, run, events.TimelineNote).Payload.(events.TimelinePayload).Message
		if !strings.HasPrefix(msg, "context pack not taken out of the session's files: ") {
			continue
		}
		if !strings.Contains(msg, "permission denied") || strings.Contains(msg, seed.pinTitle) {
			t.Fatalf("timeline note %q; want the removal's error and no pack text", msg)
		}
		break
	}
	if d := latestDelivery(t, e, run); !d.Purged {
		t.Fatalf("delivery after the purge %+v; want its text purged", d)
	}
	if file := rc.fileBody(run, name); strings.Contains(file, seed.pinTitle) {
		t.Fatalf("instructions file after the purge %q; want no pack", file)
	}
}

// assertNoText fails unless none of texts is in run's next-command file,
// in its instruction argument value or in its context file.
func assertNoText(t *testing.T, files sessionFiles, run domain.RunID, why string, texts ...string) {
	t.Helper()
	for _, name := range []string{coordtransport.NextCommandName, coordtransport.InstructionArgName, coordtransport.ContextName} {
		body := files.fileBody(run, name)
		for _, text := range texts {
			if strings.Contains(body, text) {
				t.Fatalf("%s %s %q; want no %q", name, why, body, text)
			}
		}
	}
}

// After a switch to Standard the agent ran with the pack, which the
// next-command file never holds: its command reads the instruction
// argument's value, which a switch-off then rewrites without the pack.
func TestKnowledgeTheNextCommandNeverHoldsThePack(t *testing.T) {
	for _, off := range []bool{false, true} {
		t.Run(map[bool]string{false: "switch to Standard", true: "switch off after"}[off], func(t *testing.T) {
			h := &hookedMemory{}
			e := newSwitchEnv(t, withHookedMemory(t, h))
			seed := seedKnowledge(t, e.testEnv, h.Service, true)
			run := e.launch(t, "say pong", domain.LaunchACP)
			waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
			if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow); err != nil {
				t.Fatalf("switch to Standard: %v", err)
			}
			if ran := e.sup.ran(); len(ran) != 1 || !strings.Contains(ran[0], "make fmt-check") {
				t.Fatalf("the swap ran %q; want the agent's command with the pack", ran)
			}
			next := e.coord.fileBody(run.ID, coordtransport.NextCommandName)
			if strings.Contains(next, "make fmt-check") || strings.Contains(next, seed.pinTitle) || !strings.Contains(next, coordtransport.InstructionArgName) {
				t.Fatalf("next-command file after the switch %q; want the command reading its value, no pack", next)
			}
			if off {
				switchOff(t, e.testEnv)
				e.sched.ClearWithdrawnPacks(t.Context(), e.ws.ID)
				assertNoText(t, e.coord, run.ID, "after the switch-off", "<cloudfield-context", "make fmt-check")
			}
		})
	}
}

// sessionFiles reads a file of a session's coordination directory.
type sessionFiles interface {
	fileBody(run domain.RunID, name string) string
}

// plantNote stores a pinned workspace note holding text straight in the
// store, past the checks memory.add makes, and returns its id.
func plantNote(t *testing.T, e *testEnv, text string) string {
	t.Helper()
	note := &store.Memory{WorkspaceID: e.ws.ID, Kind: store.MemoryKind(protocol.MemoryKindConvention), Source: store.MemoryFromMember, Body: text, AuthorID: e.member.ID}
	if _, err := e.db.InsertMemory(t.Context(), note, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.PinMemory(t.Context(), e.ws.ID, note.ID, e.member.ID, "", nil); err != nil {
		t.Fatal(err)
	}
	return note.ID
}

// A removed note leaves no copy of its text in a live session's files:
// not in a Standard Copilot session's context file or instructions file,
// and not in a switched session's context file, next-command file or
// instruction argument value.
func TestKnowledgeARemovedNoteLeavesNoCopyInTheSessionsFiles(t *testing.T) {
	// The gitleaks generic-api-key sample internal/memory's tests use.
	const value = "QmFzZTY0c2VjcmV0LWFldGhlci10ZXN0LTQy"
	text := "Configure the client with token=" + value
	remove := func(t *testing.T, e *testEnv, h *hookedMemory, note string) {
		t.Helper()
		if _, err := h.Remove(t.Context(), e.member.ID, protocol.MemoryRmParams{WorkspaceID: string(e.ws.ID), ID: note}); err != nil {
			t.Fatal(err)
		}
		e.sched.ClearWithdrawnPacks(t.Context(), "")
	}
	files := func(t *testing.T, rc sessionFiles, run domain.RunID, names ...string) {
		t.Helper()
		for _, name := range append(names, coordtransport.ContextName) {
			if body := rc.fileBody(run, name); strings.Contains(body, value) {
				t.Fatalf("%s after the note was removed %q; want none of its text", name, body)
			}
		}
	}
	t.Run("Standard Copilot", func(t *testing.T) {
		h := &hookedMemory{}
		e := newTestEnv(t, func(cfg *Config) {
			withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
			withHookedMemory(t, h)(cfg)
		})
		rc := recordingCoordination(t, e)
		seedKnowledge(t, e, h.Service, true)
		note := plantNote(t, e, text)
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "copilot", domain.LaunchTUI)
		if err != nil {
			t.Fatal(err)
		}
		profile, _ := harness.Lookup("copilot")
		if got := rc.fileBody(run.ID, profile.InstructionsFile); !strings.Contains(got, value) {
			t.Fatalf("instructions file after the launch %q; want the note in its pack", got)
		}
		remove(t, e, h, note)
		files(t, rc, run.ID, profile.InstructionsFile)
	})
	t.Run("switched to Standard", func(t *testing.T) {
		h := &hookedMemory{}
		e := newSwitchEnv(t, withHookedMemory(t, h))
		seedKnowledge(t, e.testEnv, h.Service, true)
		note := plantNote(t, e.testEnv, text)
		run := e.launch(t, "say pong", domain.LaunchACP)
		waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
		if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow); err != nil {
			t.Fatalf("switch to Standard: %v", err)
		}
		if got, _ := contextFile(e.coord.root, run.ID); !strings.Contains(got, value) {
			t.Fatalf("context file after the switch %q; want the note in its pack", got)
		}
		remove(t, e.testEnv, h, note)
		files(t, e.coord, run.ID, coordtransport.NextCommandName, coordtransport.InstructionArgName)
	})
}

// wokenStandard starts a closed Standard session's VM again from its
// disk, which leaves in the next-command file the command that starts a
// new conversation, reading the pack from the instruction argument's
// value, in case reopening the old one fails.
func wokenStandard(t *testing.T) (*switchEnv, *hookedMemory, packSeed, *domain.Run) {
	t.Helper()
	h := &hookedMemory{}
	var sr *saveRuntime
	e := newSwitchEnv(t, withHookedMemory(t, h), func(cfg *Config) {
		sr = &saveRuntime{acpRuntime: cfg.Runtime.(*acpRuntime), saved: map[runtime.ID]string{}}
		cfg.Runtime = sr
	})
	seed := seedKnowledge(t, e.testEnv, h.Service, true)
	run := e.launch(t, "fix the flaky test", domain.LaunchTUI)
	waitFor(t, "the container running", func() bool { return containerState(e.container(t, run.ID)) == "running" })
	e.sched.mu.Lock()
	e.sched.runs[run.ID].agentSessionID = "sess-1"
	e.sched.mu.Unlock()
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Relaunch: %v", err)
	}
	before := e.coord.fileBody(run.ID, coordtransport.NextCommandName)
	if ran := ranCommand(before, filepath.Join(e.coord.root, string(run.ID))); strings.Contains(before, seed.pinTitle) || !strings.Contains(ran, seed.pinTitle) {
		t.Fatalf("fallback command after the start %q; want it to read the pack from its value", before)
	}
	return e, h, seed, run
}

// assertPackFreeFallback fails unless the next-command file is before, as
// the wake wrote it, and neither it nor the instruction argument's value
// holds the pack.
func assertPackFreeFallback(t *testing.T, e *switchEnv, run domain.RunID, seed packSeed, before, why string) {
	t.Helper()
	if after := e.coord.fileBody(run, coordtransport.NextCommandName); after != before {
		t.Fatalf("fallback command %s %q; want the wake's %q", why, after, before)
	}
	assertNoText(t, e.coord, run, why, "<cloudfield-context", firstLine(seed.ruleText))
}

// The command a Standard VM's wake leaves to start a new conversation, in
// case reopening the old one fails, starts it without the pack once the
// switch is turned off. A mode switch since then replaced it with its
// own, which holds no pack either.
func TestKnowledgeAWakesFallbackCommandLosesItsPack(t *testing.T) {
	for _, switched := range []bool{false, true} {
		t.Run(map[bool]string{false: "fallback", true: "switched since"}[switched], func(t *testing.T) {
			e, _, seed, run := wokenStandard(t)
			before := e.coord.fileBody(run.ID, coordtransport.NextCommandName)
			if switched {
				if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchACP, admitNow); err != nil {
					t.Fatalf("switch to Enhanced: %v", err)
				}
				before = e.coord.fileBody(run.ID, coordtransport.NextCommandName)
			}
			switchOff(t, e.testEnv)
			e.sched.ClearWithdrawnPacks(t.Context(), e.ws.ID)
			assertPackFreeFallback(t, e, run.ID, seed, before, "after the switch-off")
		})
	}
}

// A server that restarted after the wake holds nothing of it in memory: a
// purge once recovery's opens are done still takes the purged text out of
// what the wake's fallback command reads and out of the session's context
// file, and leaves the fallback command as the wake wrote it.
func TestKnowledgeAPurgeAfterARestartTakesThePackOutOfTheFallback(t *testing.T) {
	e, h, seed, run := wokenStandard(t)
	before := e.coord.fileBody(run.ID, coordtransport.NextCommandName)
	woke := latestDelivery(t, e.testEnv, run.ID).ID
	s2 := e.restart(t, func(s *Scheduler) { s.UseCoordination(e.coord, e.bin) })
	select {
	case <-s2.RecoveryReady():
	case <-time.After(waitTimeout):
		t.Fatal("recovery never finished")
	}
	if latestDelivery(t, e.testEnv, run.ID).ID == woke {
		t.Fatal("recovery opened the surviving agent with no pack recorded")
	}
	purgePin(t, e.testEnv, h, seed)
	s2.ClearWithdrawnPacks(t.Context(), "")
	why := "after the restart and the purge"
	if after := e.coord.fileBody(run.ID, coordtransport.NextCommandName); after != before {
		t.Fatalf("fallback command %s %q; want the wake's %q", why, after, before)
	}
	assertNoText(t, e.coord, run.ID, why, seed.pinTitle)
}

// A note unpinned after the wake leaves the next open's pack while the
// wake's fallback was written with it; once the note is removed, neither
// the fallback nor what it reads holds its text.
func TestKnowledgeAnUnpinnedThenRemovedNoteLeavesTheFallback(t *testing.T) {
	e, h, seed, run := wokenStandard(t)
	if _, err := h.Unpin(t.Context(), e.member.ID, protocol.MemoryUnpinParams{WorkspaceID: string(e.ws.ID), ID: seed.pin}); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Pause(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	purgePin(t, e.testEnv, h, seed)
	if d := latestDelivery(t, e.testEnv, run.ID); d.Purged {
		t.Fatalf("latest delivery after the removal %+v; want the resume's, which the removal kept", d)
	}
	e.sched.ClearWithdrawnPacks(t.Context(), "")
	assertNoText(t, e.coord, run.ID, "after the unpinned note's removal", seed.pinTitle)
}

// A switch to Enhanced that fails brings the terminal back on the pack,
// which the next-command file does not hold.
func TestKnowledgeAFailedSwitchToEnhancedLeavesNoPackInTheNextCommand(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seed := seedKnowledge(t, e.testEnv, h.Service, true)
	run := e.launch(t, "fix the bug", domain.LaunchTUI)
	if err := e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "tui-session"}); err != nil {
		t.Fatal(err)
	}
	e.rt.startErr = errors.New("exec: no such file")
	if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchACP, admitNow); err == nil {
		t.Fatal("switch to Enhanced succeeded; want the adapter's failure")
	}
	if ran := e.sup.ran(); len(ran) != 2 || !strings.Contains(ran[1], "'--resume=tui-session'") || !strings.Contains(ran[1], "make fmt-check") {
		t.Fatalf("the supervisor ran %q; want the shell, then the terminal back with the pack", ran)
	}
	if next := e.coord.fileBody(run.ID, coordtransport.NextCommandName); strings.Contains(next, "make fmt-check") || strings.Contains(next, seed.pinTitle) {
		t.Fatalf("next-command file after the failed switch %q; want no pack", next)
	}
}

// A purge while a switch to Standard waits on its swap, which then fails,
// leaves none of the purged text in the session's files.
func TestKnowledgeAPurgeDuringAFailingSwitchLeavesNoText(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seed := seedKnowledge(t, e.testEnv, h.Service, true)
	run := e.launch(t, "say pong", domain.LaunchACP)
	waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
	hold := make(chan struct{})
	e.sup.mu.Lock()
	e.sup.hold, e.sup.faults = hold, []string{"down"}
	e.sup.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow) }()
	waitFor(t, "the switch's command", func() bool {
		return strings.Contains(e.coord.fileBody(run.ID, coordtransport.NextCommandName), "'--resume=")
	})
	purgePin(t, e.testEnv, h, seed)
	e.sched.ClearWithdrawnPacks(t.Context(), "")
	e.sup.mu.Lock()
	e.sup.hold = nil
	e.sup.mu.Unlock()
	close(hold)
	if err := <-done; err == nil {
		t.Fatal("a switch whose terminal never started succeeded")
	}
	assertNoText(t, e.coord, run.ID, "after the purge and the failed switch", seed.pinTitle)
}

// A purge sweep, or an open that records a newer pack, that falls between
// a switch's open recording its pack and the switch writing its command
// waits for that write: the instruction argument's value then holds no
// purged text and no pack older than the session's last.
func TestKnowledgeTheCommandFilesAreWrittenUnderTheFileLock(t *testing.T) {
	for _, between := range []string{"purge", "newer pack"} {
		t.Run(between, func(t *testing.T) {
			h := &hookedMemory{}
			e := newSwitchEnv(t, withHookedMemory(t, h))
			seed := seedKnowledge(t, e.testEnv, h.Service, true)
			run := e.launch(t, "say pong", domain.LaunchACP)
			waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
			launch := latestDelivery(t, e.testEnv, run.ID).ID
			var once sync.Once
			done := make(chan struct{})
			e.rt.mu.Lock()
			e.rt.inspectHook = func(runtime.ID) {
				if latestDelivery(t, e.testEnv, run.ID).ID == launch {
					return
				}
				once.Do(func() {
					go func() {
						defer close(done)
						if between == "purge" {
							purgePin(t, e.testEnv, h, seed)
							e.sched.ClearWithdrawnPacks(t.Context(), "")
							return
						}
						addRule(t, e.testEnv, h.Service)
						owned, err := e.db.GetRun(t.Context(), run.ID)
						if err != nil {
							t.Error(err)
							return
						}
						if _, err := e.sched.openPack(t.Context(), owned, openRoute(channelSystemPrompt, true)); err != nil {
							t.Error(err)
						}
					}()
					// Long enough for the purge or the open to finish first where
					// nothing makes it wait.
					select {
					case <-done:
					case <-time.After(300 * time.Millisecond):
					}
				})
			}
			e.rt.mu.Unlock()
			if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow); err != nil {
				t.Fatalf("switch to Standard: %v", err)
			}
			<-done
			value := e.coord.fileBody(run.ID, coordtransport.InstructionArgName)
			if between == "purge" {
				assertNoText(t, e.coord, run.ID, "after a purge during the switch", seed.pinTitle)
			} else if value != "" && !strings.Contains(value, laterRule) {
				t.Fatalf("instruction argument value after a newer pack during the switch %q; want none, or the newer pack", value)
			}
		})
	}
}

// offAtRender turns the knowledge switch off as the next pack is rendered:
// after the open read the switch, before its write.
func offAtRender(t *testing.T, e *testEnv, h *hookedMemory) {
	h.rendered = func() {
		if err := e.db.SetWorkspaceKnowledge(context.Background(), e.ws.ID, false); err != nil {
			t.Error(err)
		}
	}
}

// A switch-off that lands between an open's read of the switch and its
// write leaves no pack in any of the session's files: the write reads the
// switch again under the session's pack files.
func TestKnowledgeASwitchOffBeforeTheWriteLeavesNoPack(t *testing.T) {
	t.Run("Copilot launch", func(t *testing.T) {
		h := &hookedMemory{}
		e := newTestEnv(t, func(cfg *Config) {
			withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
			withHookedMemory(t, h)(cfg)
		})
		rc := recordingCoordination(t, e)
		seedKnowledge(t, e, h.Service, true)
		e.git.createHook = func(domain.RunID) {
			if err := e.db.SetWorkspaceKnowledge(t.Context(), e.ws.ID, false); err != nil {
				t.Error(err)
			}
		}
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "copilot", domain.LaunchTUI)
		if err != nil {
			t.Fatal(err)
		}
		profile, _ := harness.Lookup("copilot")
		file := rc.fileBody(run.ID, profile.InstructionsFile)
		if got, ok := contextFile(rc.root, run.ID); ok || strings.Contains(file, "<cloudfield-context") || !strings.Contains(file, "You are Cloudfield session") {
			t.Fatalf("context file %q (exists %v), instructions file %q; want the card and no pack", got, ok, file)
		}
	})
	t.Run("Copilot relaunch given the pack once a handoff lets go", func(t *testing.T) {
		h := &hookedMemory{}
		e := newTestEnv(t, func(cfg *Config) {
			withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
			withHookedMemory(t, h)(cfg)
			cfg.RunContainerTTL = time.Hour
		})
		rc := recordingCoordination(t, e)
		seedKnowledge(t, e, h.Service, true)
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "copilot", domain.LaunchTUI)
		if err != nil {
			t.Fatal(err)
		}
		profile, _ := harness.Lookup("copilot")
		launch := latestDelivery(t, e, run.ID).ID
		if err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
			t.Fatal(err)
		}
		release, err := e.sched.tryHoldOwnership(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
			t.Fatalf("Relaunch: %v", err)
		}
		offAtRender(t, e, h)
		release()
		var d *store.KnowledgeDelivery
		waitFor(t, "the open's write recorded", func() bool {
			d = latestDelivery(t, e, run.ID)
			return d.ID != launch && (d.File == store.KnowledgeFileWritten || d.File == store.KnowledgeFileFailed)
		})
		file := rc.fileBody(run.ID, profile.InstructionsFile)
		got, ok := contextFile(rc.root, run.ID)
		if ok || strings.Contains(file, "<cloudfield-context") || d.FileError != "withdrawn: the knowledge switch is off" {
			t.Fatalf("context file %q (exists %v), instructions file %q, delivery %+v; want no pack, the pack withdrawn", got, ok, file, d)
		}
	})
	t.Run("switch to Standard", func(t *testing.T) {
		h := &hookedMemory{}
		e := newSwitchEnv(t, withHookedMemory(t, h))
		seed := seedKnowledge(t, e.testEnv, h.Service, true)
		run := e.launch(t, "say pong", domain.LaunchACP)
		waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
		offAtRender(t, e.testEnv, h)
		if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow); err != nil {
			t.Fatalf("switch to Standard: %v", err)
		}
		if ran := e.sup.ran(); len(ran) != 1 || strings.Contains(ran[0], "<cloudfield-context") {
			t.Fatalf("terminal command %q; want it without the pack", ran)
		}
		assertNoText(t, e.coord, run.ID, "after a switch-off during the switch", "<cloudfield-context", firstLine(seed.ruleText))
	})
	t.Run("Enhanced reopen after a restart", func(t *testing.T) {
		h := &hookedMemory{}
		e := newSwitchEnv(t, withHookedMemory(t, h))
		seedKnowledge(t, e.testEnv, h.Service, true)
		run := e.launch(t, "say pong", domain.LaunchACP)
		waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
		launch := latestDelivery(t, e.testEnv, run.ID).ID
		offAtRender(t, e.testEnv, h)
		e.restart(t, func(s *Scheduler) { s.UseCoordination(e.coord, e.bin) })
		var d *store.KnowledgeDelivery
		waitFor(t, "the reopen's pack not given", func() bool {
			d = latestDelivery(t, e.testEnv, run.ID)
			return d.ID != launch && d.File == store.KnowledgeFileFailed
		})
		if got, ok := contextFile(e.coord.root, run.ID); ok || d.FileError != "withdrawn: the knowledge switch is off" {
			t.Fatalf("context file %q (exists %v) with the reopen's delivery %+v; want no file, the pack withdrawn", got, ok, d)
		}
	})
}

// A Standard Copilot session launched with the switch off keeps no text
// of a note removed since in its instructions files, and none of its
// owner's own pins once a handoff takes them out.
func TestKnowledgeAnUnpackedStandardSessionsFilesHoldTheBriefAsItStands(t *testing.T) {
	const marker, own = "BRIEF-MARKER-3J8 name the lock", "OWN-MARKER-6T5 keep my notes"
	for _, name := range []string{"purge", "handoff"} {
		t.Run(name, func(t *testing.T) {
			h := &hookedMemory{}
			e := newTestEnv(t, func(cfg *Config) {
				withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
				withHookedMemory(t, h)(cfg)
			})
			rc := recordingCoordination(t, e)
			seedKnowledge(t, e, h.Service, false)
			add := func(text, scope string) string {
				res, err := h.Add(t.Context(), e.member.ID, protocol.MemoryAddParams{WorkspaceID: string(e.ws.ID), Kind: "convention", Text: text, Scope: scope, Pin: true})
				if err != nil {
					t.Fatal(err)
				}
				return res.Item.ID
			}
			note := add(marker, "workspace")
			add(own, "member")
			run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "copilot", domain.LaunchTUI)
			if err != nil {
				t.Fatal(err)
			}
			profile, _ := harness.Lookup("copilot")
			if got := rc.fileBody(run.ID, profile.InstructionsFile); !strings.Contains(got, "BRIEF-MARKER-3J8") || !strings.Contains(got, "OWN-MARKER-6T5") {
				t.Fatalf("instructions file after the launch %q; want the brief with both pins", got)
			}
			text := "BRIEF-MARKER-3J8"
			if name == "purge" {
				if _, err = h.Remove(t.Context(), e.member.ID, protocol.MemoryRmParams{WorkspaceID: string(e.ws.ID), ID: note}); err != nil {
					t.Fatal(err)
				}
				e.sched.ClearWithdrawnPacks(t.Context(), "")
			} else {
				text = "OWN-MARKER-6T5"
				if err = e.sched.RevokeHandedOffPack(t.Context(), run.ID); err != nil {
					t.Fatal(err)
				}
			}
			for _, file := range []string{profile.InstructionsFile, coordtransport.InstructionArgName} {
				if got := rc.fileBody(run.ID, file); strings.Contains(got, text) {
					t.Fatalf("%s after the %s %q; want none of %q", file, name, got, text)
				}
			}
			if got := rc.fileBody(run.ID, profile.InstructionsFile); !strings.Contains(got, "You are Cloudfield session") {
				t.Fatalf("instructions file after the %s %q; want the role card", name, got)
			}
		})
	}
}
