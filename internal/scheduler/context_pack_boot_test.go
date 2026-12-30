package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A purge or a switch-off after a launch's provision wrote its pack leaves
// none of the removed note, or no pack, in what the agent gets: the first
// prompt or system prompt of an Enhanced agent, withdrawn as its container
// is created, as its agent starts or as it answers initialize, and
// the task a Standard agent's command carries, built again after the write
// as the launch builds it.
func TestKnowledgeALaunchPackWithdrawnAfterItsWriteIsNotGiven(t *testing.T) {
	withdraw := map[string]func(*testing.T, *testEnv, *hookedMemory, packSeed){
		"purge": func(t *testing.T, e *testEnv, h *hookedMemory, seed packSeed) {
			purgePin(t, e, h, seed)
		},
		"switch off": func(t *testing.T, e *testEnv, _ *hookedMemory, _ packSeed) {
			switchOff(t, e)
		},
	}
	for name, withdrawn := range withdraw {
		noPack := func(t *testing.T, got string, seed packSeed) {
			t.Helper()
			if !strings.Contains(got, "You are") ||
				name == "purge" && strings.Contains(got, seed.pinTitle) ||
				name == "switch off" && strings.Contains(got, "<cloudfield-context") {
				t.Fatalf("after a %s the agent got %q; want the instructions without the removed note, or without a pack", name, got)
			}
		}
		for _, c := range []struct{ agent, when string }{
			{"fake", "as its container is created"},
			{"fake", "while its agent starts"},
			{"omp", "as its container is created"},
			{"omp", "while its agent starts"},
			{"claude", "while its agent starts"},
			{"claude", "as its agent initializes"},
		} {
			t.Run(fmt.Sprintf("enhanced %s %s %s", c.agent, name, c.when), func(t *testing.T) {
				e := newHandoffEnv(t)
				e.rt.identifyAs(c.agent)
				withCoordination(t, e.testEnv)
				var once atomic.Bool
				switch c.when {
				case "as its container is created":
					// Keep the updater from consuming the session creation hook.
					e.sched.cfg.HarnessUpdateDisabled = true
					e.rt.createHook = func() {
						if d, err := e.db.GetKnowledgeDelivery(context.WithoutCancel(t.Context()), 1); err == nil && d.File == store.KnowledgeFileWritten && once.CompareAndSwap(false, true) {
							withdrawn(t, e.testEnv, e.mem, e.seed)
						}
					}
				case "as its agent initializes":
					e.rt.fixture.OnInitialize = func() {
						if once.CompareAndSwap(false, true) {
							withdrawn(t, e.testEnv, e.mem, e.seed)
						}
					}
				default:
					e.rt.onAttach = func() error {
						if once.CompareAndSwap(false, true) {
							withdrawn(t, e.testEnv, e.mem, e.seed)
						}
						return nil
					}
				}
				run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", c.agent, domain.LaunchACP)
				if err != nil {
					t.Fatal(err)
				}
				e.run = run
				switch c.agent {
				case "claude":
					waitFor(t, "the conversation", func() bool { return len(systemPrompts(t, e.rt)) == 1 })
					noPack(t, systemPrompts(t, e.rt)[0], e.seed)
				case "omp":
					noPack(t, e.instructionsFile(t), e.seed)
				default:
					waitFor(t, "the first prompt", func() bool { return len(e.rt.all()) > 0 && len(e.prompts(t)) == 1 })
					noPack(t, e.prompts(t)[0], e.seed)
				}
				if c.when == "as its container is created" {
					return
				}
				reason := map[string]string{"purge": "withdrawn: a purge deleted its text", "switch off": "withdrawn: the knowledge switch is off"}[name]
				if d := deliveries(t, e.testEnv, run.ID)[0]; d.FileError != reason {
					t.Fatalf("the launch's pack %+v; want it not written, %q", d, reason)
				}
			})
		}
		t.Run("standard "+name, func(t *testing.T) {
			h := &hookedMemory{}
			e := newTestEnv(t, func(cfg *Config) {
				withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
				withHookedMemory(t, h)(cfg)
			})
			rc := recordingCoordination(t, e)
			seed := seedKnowledge(t, e, h.Service, true)
			run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "gemini", domain.LaunchTUI)
			if err != nil {
				t.Fatal(err)
			}
			if got := launchText(t, e, rc, run, "gemini", "fix the login"); !strings.Contains(got, "<cloudfield-context") {
				t.Fatalf("the launch's task %q; want it to carry the pack", got)
			}
			withdrawn(t, e, h, seed)
			argv, _, _, err := e.sched.command(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "gemini", domain.LaunchTUI, true, run.Task, "", "")
			if err != nil {
				t.Fatal(err)
			}
			e.sched.mu.Lock()
			entry := e.sched.runs[run.ID]
			e.sched.mu.Unlock()
			got, err := e.sched.taskPack(t.Context(), entry, run, argv, true, true)
			if err != nil {
				t.Fatal(err)
			}
			noPack(t, strings.Join(got, " "), seed)
		})
	}
}

// With the switch off, an Enhanced launch gives the team memory brief as
// it stands as its agent's conversation opens and its task is sent: a
// note removed as the agent initializes is not in it. A switch turned on
// meanwhile gives the pack, recorded as written.
func TestKnowledgeALaunchBriefIsBuiltAsTheAgentStarts(t *testing.T) {
	for _, agent := range []string{"claude", "omp", "fake"} {
		got := func(e *handoffEnv) string {
			if agent == "omp" {
				return e.instructionsFile(t)
			}
			if agent == "claude" {
				waitFor(t, "the conversation", func() bool { return len(systemPrompts(t, e.rt)) == 1 })
				return systemPrompts(t, e.rt)[0]
			}
			waitFor(t, "the first prompt", func() bool { return len(e.rt.all()) > 0 && len(e.prompts(t)) == 1 })
			return e.prompts(t)[0]
		}
		launch := func(t *testing.T, during func(*handoffEnv)) *handoffEnv {
			e := newHandoffEnv(t)
			e.rt.identifyAs(agent)
			withCoordination(t, e.testEnv)
			switchOff(t, e.testEnv)
			var once atomic.Bool
			e.rt.fixture.OnInitialize = func() {
				if once.CompareAndSwap(false, true) {
					during(e)
				}
			}
			run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", agent, domain.LaunchACP)
			if err != nil {
				t.Fatal(err)
			}
			e.run = run
			return e
		}
		t.Run(agent+" purge", func(t *testing.T) {
			e := launch(t, func(e *handoffEnv) { purgePin(t, e.testEnv, e.mem, e.seed) })
			if text := got(e); !strings.Contains(text, "You are") || strings.Contains(text, e.seed.pinTitle) {
				t.Fatalf("the agent got %q; want the brief without the removed note", text)
			}
		})
		t.Run(agent+" switch on", func(t *testing.T) {
			e := launch(t, func(e *handoffEnv) {
				if err := e.db.SetWorkspaceKnowledge(context.WithoutCancel(t.Context()), e.ws.ID, true); err != nil {
					t.Error(err)
				}
			})
			if text := got(e); !strings.Contains(text, "<cloudfield-context") {
				t.Fatalf("the agent got %q; want the pack", text)
			}
			waitFor(t, "the launch's pack written", func() bool {
				return deliveries(t, e.testEnv, e.run.ID)[0].File == store.KnowledgeFileWritten
			})
		})
	}
}

func TestKnowledgeAFreshRestoreDropsThePreviousInstructionFile(t *testing.T) {
	e := newFreshEnv(t)
	e.forget(t, e.sched)
	if err := e.coord.WriteFiles(e.run.ID, map[string][]byte{acpInstructionsFile: []byte("old instructions")}); err != nil {
		t.Fatal(err)
	}
	entry := e.entry(e.run.ID)
	if err := e.sched.acp.openRestored(t.Context(), entry, openRestore); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(entry.coordDir, acpInstructionsFile)); !os.IsNotExist(err) {
		t.Fatalf("previous instructions still readable alongside the restored system prompt: %v", err)
	}
}

// A restored Claude conversation gets its system prompt as it stands once
// its agent is initialized: a note removed as the agent initializes is in
// neither the pack, recorded as not written, nor the brief.
func TestKnowledgeARestoredConversationGetsItsSystemPromptAsItStands(t *testing.T) {
	for _, on := range []bool{true, false} {
		t.Run(map[bool]string{true: "switch on", false: "switch off"}[on], func(t *testing.T) {
			e := newFreshEnv(t)
			if !on {
				switchOff(t, e.testEnv)
			}
			var once atomic.Bool
			e.rt.fixture.OnInitialize = func() {
				if once.CompareAndSwap(false, true) {
					purgePin(t, e.testEnv, e.mem, e.seed)
				}
			}
			before := len(openedPrompts(t, e.rt))
			if err := e.sched.acp.openRestored(t.Context(), e.entry(e.run.ID), openSwitch); err != nil {
				t.Fatal(err)
			}
			got := openedPrompts(t, e.rt)
			if len(got) != before+1 || !strings.Contains(got[before], "You are") || strings.Contains(got[before], e.seed.pinTitle) {
				t.Fatalf("%d conversations restored, the last with %q; want one, without the removed note", len(got)-before, got[len(got)-1])
			}
			if d := latestDelivery(t, e.testEnv, e.run.ID); on && (d.Event != store.KnowledgeOpen || d.FileError != "withdrawn: a purge deleted its text") {
				t.Fatalf("the open's pack %+v; want it not written, withdrawn by the purge", d)
			}
		})
	}
}

// A Background session restored into a new conversation before its turn
// ended is sent its task again with the brief as it stands once its agent
// is initialized: a note removed as the agent initializes is not in it.
func TestKnowledgeABackgroundRestoreSendsTheBriefAsItStands(t *testing.T) {
	h := &hookedMemory{}
	e, rt := newBackgroundEnv(t, enhancedAgent, true, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")), withHookedMemory(t, h))
	c, bin := withCoordination(t, e)
	seed := seedKnowledge(t, e, h.Service, false)
	// Its turn runs until it is cancelled.
	rt.fixture.FailPromptsAfter = time.Hour
	run := e.launchBackground(t, enhancedAgent, "say pong")
	waitFor(t, "the turn", func() bool {
		sess := e.sched.acp.session(run.ID)
		return sess != nil && sess.State().TurnInFlight
	})
	if first := strings.Join(textOf(rt.all()[0].wire.prompts(t)[0]), ""); !strings.Contains(first, seed.pinTitle) {
		t.Fatalf("the launch's task %q; want the brief with the pinned note", first)
	}
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	rt.dropAdapters(t)
	rt.fixture.Initialize = json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{}}`)
	var once atomic.Bool
	rt.fixture.OnInitialize = func() {
		if once.CompareAndSwap(false, true) {
			purgePin(t, e, h, seed)
		}
	}
	before := len(rt.all())
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	s2.UseCoordination(c, bin)
	startScheduler(t, s2)
	waitFor(t, "the task sent again", func() bool {
		all := rt.all()
		return len(all) > before && len(all[len(all)-1].wire.prompts(t)) > 0
	})
	all := rt.all()
	if got := strings.Join(textOf(all[len(all)-1].wire.prompts(t)[0]), ""); !strings.Contains(got, "You are") || strings.Contains(got, seed.pinTitle) {
		t.Fatalf("the restored session's task %q; want the brief without the removed note", got)
	}
	if err := s2.ACPCancel(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
}

// A purge while a session switches to Standard takes the removed note out
// of the files its terminal's command reads: a switchable agent's
// instruction argument value is removed, and none has an instructions
// file.
func TestKnowledgeAPurgeDuringASwitchToStandardLeavesNoTextInItsFiles(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seed := seedKnowledge(t, e.testEnv, h.Service, true)
	run := e.launch(t, "say pong", domain.LaunchACP)
	waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
	hold := make(chan struct{})
	e.sup.mu.Lock()
	e.sup.hold = hold
	e.sup.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow) }()
	waitFor(t, "the switch's command", func() bool {
		return strings.Contains(e.coord.fileBody(run.ID, coordtransport.NextCommandName), "'--resume=")
	})
	purgePin(t, e.testEnv, h, seed)
	e.sched.ClearWithdrawnPacks(t.Context(), "")
	assertNoText(t, e.coord, run.ID, "after the purge during the switch", seed.pinTitle)
	e.sup.mu.Lock()
	e.sup.hold = nil
	e.sup.mu.Unlock()
	close(hold)
	if err := <-done; err != nil {
		t.Fatalf("switch to Standard: %v", err)
	}
	assertNoText(t, e.coord, run.ID, "after the switch", seed.pinTitle)
}

// With the switch off, a note removed while a Standard launch provisions,
// before a sweep reaches the session, is not in its files.
func TestKnowledgeANoteRemovedAsAStandardLaunchProvisionsIsNotInItsFiles(t *testing.T) {
	h := &hookedMemory{}
	e := newTestEnv(t, func(cfg *Config) {
		withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
		withHookedMemory(t, h)(cfg)
	})
	rc := recordingCoordination(t, e)
	seed := seedKnowledge(t, e, h.Service, false)
	var once atomic.Bool
	rc.onProvision = func() {
		if once.CompareAndSwap(false, true) {
			purgePin(t, e, h, seed)
			e.sched.ClearWithdrawnPacks(context.WithoutCancel(t.Context()), "")
		}
	}
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "copilot", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	profile, _ := harness.Lookup("copilot")
	if got := rc.fileBody(run.ID, profile.InstructionsFile); !strings.Contains(got, "You are") {
		t.Fatalf("instructions file %q; want the instructions", got)
	}
	for _, file := range []string{profile.InstructionsFile, coordtransport.InstructionArgName} {
		if got := rc.fileBody(run.ID, file); strings.Contains(got, seed.pinTitle) {
			t.Fatalf("%s %q; want no %q", file, got, seed.pinTitle)
		}
	}
}

// With the switch off, a Standard task is built again as the container is
// created, with the brief as it stands.
func TestKnowledgeAStandardTaskWithTheSwitchOffCarriesTheBriefAsItStands(t *testing.T) {
	h := &hookedMemory{}
	e := newTestEnv(t, func(cfg *Config) {
		withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
		withHookedMemory(t, h)(cfg)
	})
	recordingCoordination(t, e)
	seed := seedKnowledge(t, e, h.Service, false)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "gemini", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	argv, _, _, err := e.sched.command(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "gemini", domain.LaunchTUI, false, run.Task, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(argv, " "), seed.pinTitle) {
		t.Fatalf("the task %q; want the brief with the pinned note", argv)
	}
	purgePin(t, e, h, seed)
	got, err := e.sched.taskPack(t.Context(), e.entry(run.ID), run, argv, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if text := strings.Join(got, " "); !strings.Contains(text, "fix the login") || strings.Contains(text, seed.pinTitle) {
		t.Fatalf("the task %q; want it without the removed note", text)
	}
}
