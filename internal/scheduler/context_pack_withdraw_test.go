package scheduler

import (
	"errors"
	"strings"
	"testing"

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

// After a switch to Standard, the next-command file keeps only its nonce:
// neither the agent's command nor the pack it carried stays in it, also
// once the switch is turned off.
func TestKnowledgeTheNextCommandKeepsNoPackAfterTheSwitch(t *testing.T) {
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
			if off {
				switchOff(t, e.testEnv)
				e.sched.ClearWithdrawnPacks(t.Context(), e.ws.ID)
			}
			next := e.coord.fileBody(run.ID, coordtransport.NextCommandName)
			nonce, body, _ := strings.Cut(next, "\n")
			if !strings.HasPrefix(nonce, "# ") || body != "" || strings.Contains(next, seed.pinTitle) {
				t.Fatalf("next-command file after the switch %q; want its nonce alone", next)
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
// and not in a switched session's context file or next-command file.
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
		files(t, e.coord, run.ID, coordtransport.NextCommandName)
	})
}

// wokenStandard starts a closed Standard session's VM again from its
// disk, which leaves in the next-command file the command that starts a
// new conversation, carrying the pack, in case reopening the old one
// fails.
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
	if before := e.coord.fileBody(run.ID, coordtransport.NextCommandName); !strings.Contains(before, "<cloudfield-context") {
		t.Fatalf("fallback command after the start %q; want the pack", before)
	}
	return e, h, seed, run
}

// assertPackFreeFallback fails unless the next-command file holds the
// command of before under its nonce, without the pack.
func assertPackFreeFallback(t *testing.T, e *switchEnv, run domain.RunID, seed packSeed, before, why string) {
	t.Helper()
	after := e.coord.fileBody(run, coordtransport.NextCommandName)
	nonce, _, _ := strings.Cut(before, "\n")
	if !strings.HasPrefix(after, nonce+"\n") || !strings.Contains(after, "exec ") || strings.Contains(after, "<cloudfield-context") ||
		strings.Contains(after, firstLine(seed.ruleText)) {
		t.Fatalf("fallback command %s %q; want nonce %q and the command without the pack", why, after, nonce)
	}
}

// The command a Standard VM's wake leaves to start a new conversation, in
// case reopening the old one fails, keeps its nonce and its command and
// loses its pack once the switch is turned off. A mode switch since then
// replaced it, and the sweep leaves the switch's file as it is.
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
			if switched {
				if after := e.coord.fileBody(run.ID, coordtransport.NextCommandName); after != before {
					t.Fatalf("next-command file after the sweep %q; want the switch's %q as it was", after, before)
				}
				return
			}
			assertPackFreeFallback(t, e, run.ID, seed, before, "after the switch-off")
		})
	}
}

// A server that restarted after the wake holds nothing of it in memory: a
// purge still takes the pack out of the wake's fallback command, and out
// of the session's context file.
func TestKnowledgeAPurgeAfterARestartTakesThePackOutOfTheFallback(t *testing.T) {
	e, h, seed, run := wokenStandard(t)
	before := e.coord.fileBody(run.ID, coordtransport.NextCommandName)
	woke := latestDelivery(t, e.testEnv, run.ID).ID
	s2 := e.restart(t, func(s *Scheduler) { s.UseCoordination(e.coord, e.bin) })
	waitFor(t, "the recovered agent's open", func() bool { return latestDelivery(t, e.testEnv, run.ID).ID != woke })
	if got := e.coord.fileBody(run.ID, coordtransport.NextCommandName); got != before {
		t.Fatalf("next-command file after the restart %q; want the wake's %q", got, before)
	}
	purgePin(t, e.testEnv, h, seed)
	s2.ClearWithdrawnPacks(t.Context(), "")
	assertPackFreeFallback(t, e, run.ID, seed, before, "after the restart and the purge")
	if after := e.coord.fileBody(run.ID, coordtransport.NextCommandName); strings.Contains(after, seed.pinTitle) {
		t.Fatalf("fallback command after the restart and the purge %q; want no purged text", after)
	}
	if got, ok := contextFile(e.coord.root, run.ID); ok {
		t.Fatalf("context file after the restart and the purge %q; want it gone", got)
	}
}

// A switch to Enhanced that fails brings the terminal back on a command
// that carries the pack, which leaves the next-command file once the
// terminal read it.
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
	next := e.coord.fileBody(run.ID, coordtransport.NextCommandName)
	if nonce, body, _ := strings.Cut(next, "\n"); !strings.HasPrefix(nonce, "# ") || body != "" || strings.Contains(next, seed.pinTitle) {
		t.Fatalf("next-command file after the failed switch %q; want its nonce alone", next)
	}
}

// A sweep while a switch to Standard waits on its swap leaves the switch's
// command, which reopens the conversation, to that switch.
func TestKnowledgeASweepLeavesASwitchInProgress(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seed := seedKnowledge(t, e.testEnv, h.Service, true)
	run := e.launch(t, "say pong", domain.LaunchACP)
	waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
	hold := make(chan struct{})
	e.sup.hold = hold
	done := make(chan error, 1)
	go func() { done <- e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow) }()
	waitFor(t, "the switch's command", func() bool {
		return strings.Contains(e.coord.fileBody(run.ID, coordtransport.NextCommandName), "'--resume=")
	})
	purgePin(t, e.testEnv, h, seed)
	e.sched.ClearWithdrawnPacks(t.Context(), "")
	close(hold)
	if err := <-done; err != nil {
		t.Fatalf("switch to Standard: %v", err)
	}
	if ran := e.sup.ran(); len(ran) != 1 || !strings.Contains(ran[0], "'--resume=") {
		t.Fatalf("the swap ran %q; want the switch's command that reopens the conversation", ran)
	}
}
