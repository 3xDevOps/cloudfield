package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// An Enhanced launch, and a launch that claims a spare, build their pack
// before the launch returns: one that cannot be built refuses the launch.
func TestKnowledgePackErrorFailsAnEnhancedLaunch(t *testing.T) {
	t.Run("cold", func(t *testing.T) {
		e, _ := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho aether\n")), func(cfg *Config) { cfg.Memory = failingMemory{} })
		withCoordination(t, e)
		if err := e.db.SetWorkspaceKnowledge(t.Context(), e.ws.ID, true); err != nil {
			t.Fatal(err)
		}
		for _, agent := range []string{"claude", "omp"} {
			installInHome(t, e, agent)
			_, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", agent, domain.LaunchACP)
			if err == nil || !strings.Contains(err.Error(), "build the context pack: knowledge.context: database is locked") {
				t.Fatalf("Enhanced %s launch error = %v, want the pack's error", agent, err)
			}
		}
	})
	t.Run("claimed spare", func(t *testing.T) {
		h := &hookedMemory{}
		e, _ := newSpareEnv(t, withHookedMemory(t, h))
		seedKnowledge(t, e, h.Service, true)
		e.launchClaude(t, "say pong", domain.LaunchOptions{})
		spare := e.waitSpare(t)
		h.fail.Store(true)
		_, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong again", "claude", domain.LaunchACP, domain.LaunchOptions{})
		if err == nil || !strings.Contains(err.Error(), "session "+string(spare)+" failed: claim the spare session: build the context pack: knowledge.context: database is locked") {
			t.Fatalf("launch claiming spare %s = %v, want the pack's error", spare, err)
		}
	})
}

// A note purged after a pack is recorded and before the store records its
// write is never given: the write's record is refused, and the pack is
// resolved again without the note.
func TestKnowledgePackWrittenThenFenced(t *testing.T) {
	e, h, seed, run := launchPacked(t)
	addRule(t, e, h.Service)
	var first *store.KnowledgeDelivery
	got, err := e.sched.resolvePack(t.Context(), run, launchRoute(channelSystemPrompt), func(p *contextPack) error {
		if first == nil {
			first = p.delivery
			if _, err := h.Remove(context.WithoutCancel(t.Context()), e.member.ID, protocol.MemoryRmParams{WorkspaceID: string(e.ws.ID), ID: seed.pin}); err != nil {
				t.Error(err)
			}
		}
		return nil
	})
	if err != nil || got.delivery == nil || first == nil || got.delivery.ID == first.ID || strings.Contains(got.text, seed.pinTitle) {
		t.Fatalf("launch = %+v, %v after first delivery %+v; want a pack resolved again without the pin", got, err, first)
	}
	if d, _ := e.db.GetKnowledgeDelivery(t.Context(), first.ID); d.File == store.KnowledgeFileWritten {
		t.Fatalf("the purged pack's delivery %+v is recorded as written", d)
	}
	if d := latestDelivery(t, e, run.ID); d.ID != got.delivery.ID || d.File != store.KnowledgeFileWritten || strings.Contains(d.Body, seed.pinTitle) {
		t.Fatalf("delivery %+v; want the pack resolved again, written", d)
	}
}

// With the switch on, an Enhanced agent with no system prompt gets its
// task and its instructions in blocks of their own; with it off, in one
// block as before the pack existed. A taskless session's first message
// takes them in a block of its own. The transcript records the task or
// the message alone, and what reaches the agent carries no mark.
func TestKnowledgePackRidesItsOwnBlock(t *testing.T) {
	for _, on := range []bool{true, false} {
		for _, task := range []string{"say pong", ""} {
			t.Run(fmt.Sprintf("switch on %v, task %q", on, task), func(t *testing.T) {
				h := &hookedMemory{}
				e := newSwitchEnv(t, withHookedMemory(t, h))
				seedKnowledge(t, e.testEnv, h.Service, on)
				run := e.launch(t, task, domain.LaunchACP)
				said := task
				if task == "" {
					said = "say hello"
					waitFor(t, "the agent's session", func() bool { return e.sched.acp.session(run.ID) != nil && !e.sched.acp.starting(run.ID) })
					if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: said}, false, nil); err != nil {
						t.Fatal(err)
					}
				}
				items := waitItems(t, e.sched, run.ID, "the first turn", turnEnded("end_turn", 1))
				wire := &e.rt.all()[0].wire
				first := textOf(wire.prompts(t)[0])
				held, blocks := "<team-memory", 2
				if on {
					held = "<cloudfield-context session="
				} else if task != "" {
					blocks = 1
				}
				sent := strings.Join(first, "")
				if len(first) != blocks || !strings.HasPrefix(first[0], said) || !strings.HasPrefix(sent, said+"\n\nYou are Cloudfield session") || !strings.Contains(sent, held) {
					t.Fatalf("first prompt %q, want %q then the instructions with %s, in %d blocks", first, said, held, blocks)
				}
				if got := userMessages(items); !slices.Equal(got, []string{said}) {
					t.Fatalf("recorded user messages %q, want %q alone", got, said)
				}
				wire.mu.Lock()
				raw := wire.data.String()
				wire.mu.Unlock()
				if strings.Contains(raw, "cloudfield.recorded") {
					t.Fatalf("the agent received a mark: %s", raw)
				}
			})
		}
	}
}

// A launch writes a pack only under the knowledge switch as it is at the
// write: turned off while the launch provisions, the task carries the
// team memory brief and no context file is left; turned on, the task
// carries what the launch began with.
func TestKnowledgeALaunchWritesThePackUnderTheSwitchAsItIs(t *testing.T) {
	for _, on := range []bool{true, false} {
		t.Run(map[bool]string{true: "on then off", false: "off then on"}[on], func(t *testing.T) {
			h := &hookedMemory{}
			e := newTestEnv(t, func(cfg *Config) {
				withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
				withHookedMemory(t, h)(cfg)
			})
			rc := recordingCoordination(t, e)
			seedKnowledge(t, e, h.Service, on)
			e.git.createHook = func(domain.RunID) {
				if err := e.db.SetWorkspaceKnowledge(context.WithoutCancel(t.Context()), e.ws.ID, !on); err != nil {
					t.Error(err)
				}
			}
			run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "gemini", domain.LaunchTUI)
			if err != nil {
				t.Fatal(err)
			}
			got := launchText(t, e, rc, run, "gemini", "fix the login")
			if strings.Contains(got, "<cloudfield-context session=") || !strings.Contains(got, "<team-memory") {
				t.Fatalf("task %q, want the team memory brief", got)
			}
			if body, ok := contextFile(rc.root, run.ID); ok {
				t.Fatalf("context file %q; want none", body)
			}
		})
	}
}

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
			{"omp", "as its container is created"},
			{"omp", "while its agent starts"},
			{"claude", "while its agent starts"},
			{"claude", "as its agent initializes"},
		} {
			t.Run(fmt.Sprintf("enhanced %s %s %s", c.agent, name, c.when), func(t *testing.T) {
				e := newHandoffEnv(t)
				withCoordination(t, e.testEnv)
				var once atomic.Bool
				switch c.when {
				case "as its container is created":
					// Other containers are created before the provision.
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
				if c.agent == "claude" {
					waitFor(t, "the conversation", func() bool { return len(systemPrompts(t, e.rt)) == 1 })
					noPack(t, systemPrompts(t, e.rt)[0], e.seed)
				} else {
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
			got, err := e.sched.taskPack(t.Context(), entry, run, argv, true)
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
	for _, agent := range []string{"claude", "omp"} {
		got := func(e *handoffEnv) string {
			if agent == "claude" {
				waitFor(t, "the conversation", func() bool { return len(systemPrompts(t, e.rt)) == 1 })
				return systemPrompts(t, e.rt)[0]
			}
			waitFor(t, "the first prompt", func() bool { return len(e.rt.all()) > 0 && len(e.prompts(t)) == 1 })
			return e.prompts(t)[0]
		}
		launch := func(t *testing.T, during func(*handoffEnv)) *handoffEnv {
			e := newHandoffEnv(t)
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

// A command an administrator set with no place for the task has no route
// for the pack: its launch gives what it gives with the switch off and
// records nothing.
func TestKnowledgePackOnACommandWithoutATask(t *testing.T) {
	h := &hookedMemory{}
	e := newTestEnv(t, func(cfg *Config) {
		withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
		withHookedMemory(t, h)(cfg)
	})
	recordingCoordination(t, e)
	seedKnowledge(t, e, h.Service, true)
	e.sched.harnesses["fake"] = HarnessSpec{TUIArgs: []string{"fake-agent"}}
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if d, err := e.db.LatestKnowledgeDelivery(t.Context(), run.ID); err != nil || d != nil {
		t.Fatalf("delivery %+v, %v; want none", d, err)
	}
	if argv := e.rt.byName(string(run.ID)).spec.Command; strings.Contains(strings.Join(argv, " "), "<cloudfield-context") {
		t.Fatalf("argv %q carries the pack", argv)
	}
}

// With the switch on, an Enhanced launch whose agent refuses its first
// prompt fails: no agent holds the launch's pack. The failure names the
// refusal and carries none of the pack.
func TestKnowledgeRefusedFirstPromptFailsTheLaunch(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seed := seedKnowledge(t, e.testEnv, h.Service, true)
	e.rt.fixture.FailPromptsAfter = time.Millisecond
	run := e.launch(t, "say pong", domain.LaunchACP)
	items := waitItems(t, e.sched, run.ID, "the failed launch", noticeTitled("Enhanced agent failed"))
	for _, it := range items {
		if it.Kind != acphost.KindNotice || it.Notice.Title != "Enhanced agent failed" {
			continue
		}
		if d := it.Notice.Description; !strings.Contains(d, "send the task to the agent:") ||
			strings.Contains(d, "<cloudfield-context") || strings.Contains(d, "make fmt-check") || strings.Contains(d, seed.pinTitle) {
			t.Fatalf("failure %q, want the refusal without the pack", d)
		}
	}
}

// A restart before an Enhanced launch's first conversation was recorded
// owes the launch's pack: one that cannot be built fails the run, records
// the failed resolve, and never sends the task.
func TestKnowledgeRestartBeforeTheFirstSessionFailsWithoutAPack(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seedKnowledge(t, e.testEnv, h.Service, true)
	e.rt.fixture.RefuseSessionsNext = new(atomic.Int32)
	e.rt.fixture.RefuseSessionsNext.Store(1)
	run := e.launch(t, "say pong", domain.LaunchACP)
	waitItems(t, e.sched, run.ID, "the refused first conversation", noticeTitled("Enhanced agent failed"))
	if got, _ := e.db.GetRun(t.Context(), run.ID); got.HarnessSessionID != "" {
		t.Fatalf("session %q recorded, want none", got.HarnessSessionID)
	}
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	h.fail.Store(true)
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	s2.UseCoordination(e.coord, t.TempDir())
	startScheduler(t, s2)
	waitItems(t, s2, run.ID, "the failed pack", noticed("Enhanced agent failed", "build the context pack: knowledge.context: database is locked"))
	pending, err := e.db.PendingKnowledgeDeliveries(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(pending, func(p *store.KnowledgePending) bool {
		return p.RunID == run.ID && p.Resolve != nil && strings.Contains(p.Resolve.Error, "database is locked")
	}) {
		t.Fatalf("pending %+v, want the failed resolve recorded", pending)
	}
	for _, x := range e.rt.all() {
		if n := len(x.wire.prompts(t)); n != 0 {
			t.Fatalf("an agent got %d prompts, want the task never sent", n)
		}
	}
}

// Codex takes its instructions as a quoted string, so its route keeps the
// pack within 12 KiB once quoted; Claude's, passed as is, keeps it whole.
func TestKnowledgeCodexRouteMeasuredQuoted(t *testing.T) {
	for _, agent := range []string{"codex", "claude"} {
		t.Run(agent, func(t *testing.T) {
			h := &hookedMemory{}
			e := newTestEnv(t, func(cfg *Config) {
				withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
				withHookedMemory(t, h)(cfg)
			})
			withCoordination(t, e)
			seedKnowledge(t, e, h.Service, true)
			for i := range 3 {
				if _, err := h.KnowledgeWrite(t.Context(), e.member.ID, protocol.KnowledgeWriteParams{WorkspaceID: string(e.ws.ID), Type: "rule",
					Text: fmt.Sprintf("Escaped rule %d\n%s", i, strings.Repeat("A&&&B. ", 280)), Scope: "member", ScopeRef: string(e.member.ID)}); err != nil {
					t.Fatal(err)
				}
			}
			run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", agent, domain.LaunchTUI)
			if err != nil {
				t.Fatal(err)
			}
			d := latestDelivery(t, e, run.ID)
			quoted, _ := json.Marshal(d.InlineBody)
			indexed := strings.Contains(d.InlineBody, "## Not shown (over budget)")
			if agent == "codex" && (len(quoted)-2 > protocol.KnowledgeArgvBytes || !indexed) {
				t.Fatalf("codex route is %d bytes quoted, indexed %v; want it within %d with rules indexed", len(quoted)-2, indexed, protocol.KnowledgeArgvBytes)
			}
			if agent == "claude" && indexed {
				t.Fatalf("claude route indexed rules at %d bytes raw", len(d.InlineBody))
			}
		})
	}
}

// sentTaskFailure reports whether items hold the failure of a launch whose
// agent refused its first prompt.
func sentTaskFailure(items []acphost.Item) bool {
	return slices.ContainsFunc(items, func(it acphost.Item) bool {
		return it.Kind == acphost.KindNotice && strings.Contains(it.Notice.Description, "send the task to the agent:")
	})
}

// A usage limit or a refused sign-in on a packed launch's first prompt
// fails nothing: the move or the restart that follows takes the session
// on.
func TestKnowledgeUsageOrSignInRefusalKeepsTheLaunch(t *testing.T) {
	launch := func(t *testing.T, task string, opts ...func(*acpRuntime)) (*testEnv, *domain.Run) {
		h := &hookedMemory{}
		e, rt := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho aether\n")), withHookedMemory(t, h))
		for _, o := range opts {
			o(rt)
		}
		withCoordination(t, e)
		seedKnowledge(t, e, h.Service, true)
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, task, "claude", domain.LaunchACP)
		if err != nil {
			t.Fatal(err)
		}
		return e, run
	}
	t.Run("usage limit", func(t *testing.T) {
		e, run := launch(t, acpmock.PromptUsageLimit)
		waitFor(t, "the usage limit", func() bool {
			e.sched.mu.Lock()
			defer e.sched.mu.Unlock()
			return e.sched.runs[run.ID] != nil && e.sched.runs[run.ID].usageLimit != ""
		})
		if items := waitItems(t, e.sched, run.ID, "the session's items", func([]acphost.Item) bool { return true }); sentTaskFailure(items) {
			t.Fatalf("items %+v, want the launch kept", items)
		}
	})
	t.Run("sign-in", func(t *testing.T) {
		e, run := launch(t, "say pong", func(rt *acpRuntime) {
			rt.fixture.RefuseNext = new(atomic.Int32)
			rt.fixture.RefuseNext.Store(1)
		})
		items := waitItems(t, e.sched, run.ID, "the sign-in restart", noticeTitled("Sign-in refused"))
		if sentTaskFailure(items) {
			t.Fatalf("items %+v, want the launch kept", items)
		}
	})
}

// A first prompt the agent refuses only after it was taken as sent still
// fails the packed launch.
func TestKnowledgeLateRefusalFailsTheLaunch(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seedKnowledge(t, e.testEnv, h.Service, true)
	e.rt.fixture.FailPromptsAfter = 2 * time.Second
	run := e.launch(t, "say pong", domain.LaunchACP)
	waitItems(t, e.sched, run.ID, "the failed launch", sentTaskFailure)
	if e.sched.acp.session(run.ID) != nil {
		t.Fatal("the refused agent still has a session")
	}
}

// A session handed to another member after its launch resolved its pack,
// before its first conversation, gives that conversation the new owner's
// pack, never the launcher's member rules.
func TestKnowledgeHandoffBeforeTheFirstConversation(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seed := seedKnowledge(t, e.testEnv, h.Service, true)
	ctx := t.Context()
	to := &domain.Member{DisplayName: "Grace", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(ctx, to); err != nil {
		t.Fatal(err)
	}
	if err := e.db.GrantWorkspace(ctx, e.ws.ID, to.ID, ""); err != nil {
		t.Fatal(err)
	}
	var run domain.RunID
	e.git.createHook = func(r domain.RunID) { run = r }
	h.rendered = func() {
		if err := e.db.TransferRun(context.WithoutCancel(ctx), run, to.ID); err != nil {
			t.Error(err)
		}
	}
	launched := e.launch(t, "say pong", domain.LaunchACP)
	waitItems(t, e.sched, launched.ID, "the task's turn", assistantSaid("pong"))
	if run != launched.ID {
		t.Fatalf("handed off %s, launched %s", run, launched.ID)
	}
	d := latestDelivery(t, e.testEnv, launched.ID)
	prompt := strings.Join(textOf(e.rt.all()[0].wire.prompts(t)[0]), "")
	if strings.Contains(d.Body, "make fmt-check") || strings.Contains(prompt, "make fmt-check") ||
		!strings.Contains(prompt, d.InlineBody) {
		t.Fatalf("first prompt %q, delivery %+v; want the new owner's pack without %q", prompt, d, seed.ruleText)
	}
}

// An agent killed while its packed first prompt waits to be taken
// refused nothing: the exit is handled as with the switch off, so the
// agent restarts and the launch stands.
func TestKnowledgeAgentExitDuringTheFirstPromptIsNoRefusal(t *testing.T) {
	for _, on := range []bool{false, true} {
		t.Run(map[bool]string{true: "on", false: "off"}[on], func(t *testing.T) {
			h := &hookedMemory{}
			e, rt := newACPEnv(t, hostMemoryAvailable(16<<30), withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho aether\n")), withHookedMemory(t, h))
			withCoordination(t, e)
			seedKnowledge(t, e, h.Service, on)
			rt.fixture.FailPromptsAfter = time.Minute
			killed := make(chan struct{})
			go func() {
				defer close(killed)
				for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
					if execs := rt.all(); len(execs) > 0 && len(execs[0].wire.prompts(t)) > 0 {
						execs[0].exitCode.Store(137)
						_, _ = execs[0].Stop(context.WithoutCancel(t.Context()), 0)
						return
					}
				}
			}()
			run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP)
			if err != nil {
				t.Fatal(err)
			}
			<-killed
			items := waitItems(t, e.sched, run.ID, "the killed agent's notice", hasNotice("Agent killed"))
			if sentTaskFailure(items) {
				t.Fatalf("items %+v, want the exit handled as one, not as a refusal", items)
			}
		})
	}
}

// A first prompt still waiting on its agent after the grace keeps a
// watcher for a late refusal; a server shutting down does not wait for it.
func TestKnowledgeLateRefusalWatchDoesNotHoldShutdown(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seedKnowledge(t, e.testEnv, h.Service, true)
	e.rt.fixture.FailPromptsAfter = time.Minute
	e.launch(t, "say pong", domain.LaunchACP)
	waitFor(t, "the first prompt", func() bool { return len(e.rt.all()) > 0 && len(e.rt.all()[0].wire.prompts(t)) > 0 })
	// Past the 1.5 s grace in which the prompt waits to be taken.
	time.Sleep(2 * time.Second)
	closed := make(chan error, 1)
	go func() { closed <- e.sched.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the server's shutdown waits on the first prompt's late refusal watch")
	}
}

// grace adds a member who may own sessions in e's workspace, to hand them
// to.
func grace(t *testing.T, e *testEnv) *domain.Member {
	t.Helper()
	to := &domain.Member{DisplayName: "Grace", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(t.Context(), to); err != nil {
		t.Fatal(err)
	}
	if err := e.db.GrantWorkspace(t.Context(), e.ws.ID, to.ID, ""); err != nil {
		t.Fatal(err)
	}
	return to
}

// handOff transfers run to to as a handoff does, under the session's
// ownership, which it tries again, as a person would, while a launch's
// first delivery holds it, and reports whether the agent had its first
// delivery by then.
func handOff(t *testing.T, s *Scheduler, e *testEnv, run domain.RunID, to domain.MemberID, delivered func() bool) <-chan bool {
	done := make(chan bool, 1)
	go func() {
		release, ok := s.TryHoldOwnership(run)
		for deadline := time.Now().Add(10 * time.Second); !ok && time.Now().Before(deadline); release, ok = s.TryHoldOwnership(run) {
			time.Sleep(time.Millisecond)
		}
		if !ok {
			t.Error("the session's ownership was never let go")
			done <- false
			return
		}
		defer release()
		first := delivered()
		if err := e.db.TransferRun(context.WithoutCancel(t.Context()), run, to); err != nil {
			t.Error(err)
		}
		done <- first
	}()
	return done
}

// A handoff that comes while a launch gives its pack is refused until the
// agent has its first delivery, so the pack is always that of the member
// who owned the session when the agent got it.
func TestKnowledgeHandoffLandsOnlyAfterTheFirstDelivery(t *testing.T) {
	t.Run("standard", func(t *testing.T) {
		h := &hookedMemory{}
		e := newTestEnv(t, func(cfg *Config) {
			withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
			withHookedMemory(t, h)(cfg)
		})
		withCoordination(t, e)
		seed := seedKnowledge(t, e, h.Service, true)
		to := grace(t, e)
		e.rt.startDelay = 300 * time.Millisecond
		var run domain.RunID
		e.git.createHook = func(r domain.RunID) { run = r }
		var handed <-chan bool
		h.rendered = func() {
			handed = handOff(t, e.sched, e, run, to.ID, func() bool {
				c := e.rt.byName(string(run))
				return c != nil && containerState(c) == "running"
			})
		}
		launched, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "claude", domain.LaunchTUI)
		if err != nil {
			t.Fatal(err)
		}
		if started := <-handed; !started {
			t.Fatal("the handoff landed before the agent started with the launcher's pack")
		}
		if d := latestDelivery(t, e, launched.ID); !strings.Contains(d.Body, seed.ruleText) {
			t.Fatalf("delivery %q; want the launcher's pack, whose session it was at the start", d.Body)
		}
	})
	t.Run("enhanced", func(t *testing.T) {
		h := &hookedMemory{}
		e := newSwitchEnv(t, withHookedMemory(t, h))
		seedKnowledge(t, e.testEnv, h.Service, true)
		to := grace(t, e.testEnv)
		e.rt.fixture.SessionNewDelay = 300 * time.Millisecond
		var run domain.RunID
		e.git.createHook = func(r domain.RunID) { run = r }
		handed := make(chan bool, 1)
		go func() {
			for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
				if execs := e.rt.all(); len(execs) > 0 && slices.Contains(execs[0].agent.Methods(), acp.AgentMethodSessionNew) {
					handed <- <-handOff(t, e.sched, e.testEnv, run, to.ID, func() bool { return len(e.rt.all()[0].wire.prompts(t)) > 0 })
					return
				}
			}
			handed <- false
		}()
		launched := e.launch(t, "say pong", domain.LaunchACP)
		if prompted := <-handed; !prompted {
			t.Fatal("the handoff landed before the first prompt carried the launcher's pack")
		}
		waitItems(t, e.sched, launched.ID, "the task's turn", assistantSaid("pong"))
	})
}

// A taskless Enhanced agent with no system prompt gets its instructions
// with its first message: handed to another member before that message,
// it gets the new owner's pack; after a surviving session's open, the
// pack resolved then, or what the switch off gives once it is off.
func TestKnowledgePendingInstructionsFollowTheirOwner(t *testing.T) {
	firstMessage := func(t *testing.T, e *switchEnv, run domain.RunID) string {
		t.Helper()
		e.prompt(t, e.sched, run, "hello")
		waitFor(t, "the first message", func() bool { return len(e.rt.all()[0].wire.prompts(t)) > 0 })
		return strings.Join(textOf(e.rt.all()[0].wire.prompts(t)[0]), "")
	}
	t.Run("handoff", func(t *testing.T) {
		h := &hookedMemory{}
		e := newSwitchEnv(t, withHookedMemory(t, h))
		seed := seedKnowledge(t, e.testEnv, h.Service, true)
		to := grace(t, e.testEnv)
		run := e.launch(t, "", domain.LaunchACP)
		waitFor(t, "the agent's session", func() bool { return e.sched.acp.session(run.ID) != nil })
		<-handOff(t, e.sched, e.testEnv, run.ID, to.ID, func() bool { return true })
		got := firstMessage(t, e, run.ID)
		d := latestDelivery(t, e.testEnv, run.ID)
		if strings.Contains(got, seed.ruleText) || !strings.Contains(got, d.InlineBody) || strings.Contains(d.InlineBody, seed.ruleText) {
			t.Fatalf("first message %q, delivery %q; want the new owner's pack without the launcher's rule", got, d.InlineBody)
		}
	})
	surviving := func(t *testing.T, during func(*switchEnv, *hookedMemory)) (*switchEnv, domain.RunID, string) {
		t.Helper()
		h := &hookedMemory{}
		e := newSwitchEnv(t, withHookedMemory(t, h))
		seedKnowledge(t, e.testEnv, h.Service, true)
		run := e.launch(t, "", domain.LaunchACP)
		waitFor(t, "the agent's session", func() bool { return e.sched.acp.session(run.ID) != nil })
		sess := e.sched.acp.session(run.ID)
		if err := e.sched.Pause(t.Context(), run.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
		during(e, h)
		if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
		if e.sched.acp.session(run.ID) != sess {
			t.Fatal("the resume opened another session")
		}
		return e, run.ID, firstMessage(t, e, run.ID)
	}
	t.Run("surviving open", func(t *testing.T) {
		e, run, got := surviving(t, func(e *switchEnv, h *hookedMemory) { addRule(t, e.testEnv, h.Service) })
		d := latestDelivery(t, e.testEnv, run)
		if d.Event != store.KnowledgeOpen || !strings.Contains(d.InlineBody, "Never push to main.") || !strings.HasSuffix(got, "\n\n"+d.InlineBody) {
			t.Fatalf("first message %q, delivery %+v; want the pack the resume resolved", got, d)
		}
		waitFor(t, "the open's pack given", func() bool { return firstMessageIs(t, e.testEnv, run, store.KnowledgeFirstMessageGiven, "") })
		if launch := deliveries(t, e.testEnv, run)[0]; launch.FirstMessage != store.KnowledgeFirstMessageNotGiven || launch.FirstMessageReason != "a newer pack replaced it before the first message" {
			t.Fatalf("the launch's pack is %q (%q); want it not given, replaced", launch.FirstMessage, launch.FirstMessageReason)
		}
	})
	t.Run("surviving open with the switch turned off", func(t *testing.T) {
		_, _, got := surviving(t, func(e *switchEnv, _ *hookedMemory) { switchOff(t, e.testEnv) })
		if strings.Contains(got, "<cloudfield-context") || !strings.Contains(got, "<team-memory") {
			t.Fatalf("first message %q; want the brief the switch off gives, not the launch's pack", got)
		}
	})
}

// An opencode or copilot launch gives the pack in its instructions file.
// An open whose agent process survives, a server restart, a VM wake or the
// relaunch of a frozen session, rewrites that file with the pack resolved
// for its owner then and records it as given; with the switch off, with
// what provision writes then, recording nothing. A restart that cannot
// rewrite it keeps the agent running and says so.
func TestKnowledgeSurvivingOpenRewritesTheInstructionsFile(t *testing.T) {
	// launchCopilot launches copilot in the env newEnv builds with the
	// config it is given, then writes a rule its launch did not have.
	launchCopilot := func(t *testing.T, newEnv func(func(*Config)) *testEnv) (*testEnv, *recordingCoordinator, *domain.Run, string) {
		t.Helper()
		h := &hookedMemory{}
		e := newEnv(func(cfg *Config) {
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
		if got := string(rc.file(run.ID, profile.InstructionsFile)); !strings.Contains(got, seed.ruleText) {
			t.Fatalf("instructions file %q; want the launch's pack", got)
		}
		addRule(t, e, h.Service)
		return e, rc, run, profile.InstructionsFile
	}
	restored := func(t *testing.T, e *testEnv, rc *recordingCoordinator, run *domain.Run, name string, launch int64) {
		t.Helper()
		var got []byte
		waitFor(t, "the instructions file rewritten", func() bool {
			got, _ = os.ReadFile(filepath.Join(rc.root, string(run.ID), name))
			return strings.Contains(string(got), laterRule) && latestDelivery(t, e, run.ID).File == store.KnowledgeFileWritten
		})
		d := latestDelivery(t, e, run.ID)
		if d.ID == launch || d.Event != store.KnowledgeOpen || d.Channel != channelFile || d.Unreached || d.File != store.KnowledgeFileWritten ||
			!strings.Contains(string(got), d.InlineBody) || strings.Contains(string(got), "<team-memory") {
			t.Fatalf("instructions file %q with delivery %+v; want the open's pack, given", got, d)
		}
	}
	plain := func(t *testing.T, opts ...func(*Config)) func(func(*Config)) *testEnv {
		return func(base func(*Config)) *testEnv {
			return newTestEnv(t, func(cfg *Config) {
				base(cfg)
				for _, o := range opts {
					o(cfg)
				}
			})
		}
	}
	t.Run("restart", func(t *testing.T) {
		e, rc, run, name := launchCopilot(t, plain(t))
		launch := latestDelivery(t, e, run.ID).ID
		if err := e.sched.Close(); err != nil {
			t.Fatal(err)
		}
		s2 := e.newScheduler(t, e.rt, newFakePTY())
		s2.UseCoordination(rc, t.TempDir(), true)
		startScheduler(t, s2)
		restored(t, e, rc, run, name, launch)
	})
	t.Run("restart with the switch off", func(t *testing.T) {
		e, rc, run, name := launchCopilot(t, plain(t))
		launch := latestDelivery(t, e, run.ID).ID
		switchOff(t, e)
		if err := e.sched.Close(); err != nil {
			t.Fatal(err)
		}
		s2 := e.newScheduler(t, e.rt, newFakePTY())
		s2.UseCoordination(rc, t.TempDir(), true)
		startScheduler(t, s2)
		var got []byte
		waitFor(t, "the instructions file rewritten", func() bool {
			got, _ = os.ReadFile(filepath.Join(rc.root, string(run.ID), name))
			return strings.Contains(string(got), "<team-memory")
		})
		if strings.Contains(string(got), "<cloudfield-context") {
			t.Fatalf("instructions file %q; want what the switch off gives", got)
		}
		if d := latestDelivery(t, e, run.ID); d.ID != launch {
			t.Fatalf("latest delivery %+v; want only the launch's %d", d, launch)
		}
	})
	t.Run("frozen relaunch", func(t *testing.T) {
		e, rc, run, name := launchCopilot(t, plain(t, func(cfg *Config) { cfg.RunContainerTTL = time.Hour }))
		launch := latestDelivery(t, e, run.ID).ID
		if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
			t.Fatal(err)
		}
		if _, err := e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
			t.Fatalf("Relaunch: %v", err)
		}
		restored(t, e, rc, run, name, launch)
	})
	t.Run("restart that cannot rewrite", func(t *testing.T) {
		e, rc, run, name := launchCopilot(t, plain(t))
		sub := e.subscribe(t)
		if err := e.sched.Close(); err != nil {
			t.Fatal(err)
		}
		rc.failWrite = func(files map[string][]byte) error {
			if _, ok := files[name]; ok {
				return errors.New("read-only file system")
			}
			return nil
		}
		s2 := e.newScheduler(t, e.rt, newFakePTY())
		s2.UseCoordination(rc, t.TempDir(), true)
		startScheduler(t, s2)
		for {
			msg := waitTimelineEvent(t, sub, run.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message
			if !strings.HasPrefix(msg, "instructions file not rewritten: ") {
				continue
			}
			if !strings.Contains(msg, "read-only file system") || strings.Contains(msg, "<cloudfield-context") || strings.Contains(msg, "make fmt-check") {
				t.Fatalf("timeline note %q; want the error and no pack text", msg)
			}
			break
		}
		if containerState(e.rt.byName(string(run.ID))) != "running" || s2.Sleep(run.ID).AsleepSince != nil {
			t.Fatal("the session the restart left running did not stay running")
		}
		s2.mu.Lock()
		supervised := s2.runs[run.ID] != nil
		s2.mu.Unlock()
		if got, _ := e.db.GetRun(t.Context(), run.ID); !supervised || got.Status != domain.RunRunning {
			t.Fatalf("session %+v, supervised %v; want it running", got, supervised)
		}
	})
	t.Run("VM restored from its save", func(t *testing.T) {
		var sr *saveRuntime
		e, rc, run, name := launchCopilot(t, func(base func(*Config)) *testEnv {
			e, _, saves := newSaveEnv(t, false, base)
			sr = saves
			return e
		})
		launch := latestDelivery(t, e, run.ID).ID
		waitFor(t, "the container running", func() bool { return containerState(e.container(t, run.ID)) == "running" })
		e.sched.mu.Lock()
		e.sched.runs[run.ID].activity = domain.ActivityAnswered
		e.sched.mu.Unlock()
		e.sleepRun(t, run.ID)
		if err := e.sched.Wake(t.Context(), run.ID, "mail"); err != nil && !errors.Is(err, domain.ErrWakeHeld) {
			t.Fatalf("Wake: %v", err)
		}
		if e.sched.Sleep(run.ID).AsleepSince != nil || sr.restores != 1 {
			t.Fatal("the wake did not restore the VM from its save")
		}
		restored(t, e, rc, run, name, launch)
	})
	// The guest of a restored VM never reads a pack it may not have: after
	// a handoff, while one holds the session, or once knowledge is off, its
	// file loses the pack before the guest runs again. After a handoff the
	// reattach gives the new owner's pack.
	for _, why := range []string{"handoff done", "handoff in progress", "knowledge off"} {
		t.Run("VM restored from its save, "+why, func(t *testing.T) {
			var sr *saveRuntime
			e, rc, run, name := launchCopilot(t, func(base func(*Config)) *testEnv {
				e, _, saves := newSaveEnv(t, false, base)
				sr = saves
				return e
			})
			waitFor(t, "the container running", func() bool { return containerState(e.container(t, run.ID)) == "running" })
			e.sched.mu.Lock()
			e.sched.runs[run.ID].activity = domain.ActivityAnswered
			e.sched.mu.Unlock()
			e.sleepRun(t, run.ID)
			var lin *domain.Member
			switch why {
			case "handoff done":
				lin = &domain.Member{DisplayName: "Lin", PublicKey: testPublicKey(t), Color: "#4363d8", Role: domain.RoleCollaborator}
				if err := e.db.CreateMember(t.Context(), lin); err != nil {
					t.Fatal(err)
				}
				if err := e.db.GrantWorkspace(t.Context(), e.ws.ID, lin.ID, ""); err != nil {
					t.Fatal(err)
				}
				if err := e.db.TransferRunWithHandoff(t.Context(), &store.HandoffOutbox{ID: "handoff-asleep", WorkspaceID: e.ws.ID, RunID: run.ID,
					ActorID: e.member.ID, FromMemberID: e.member.ID, ToMemberID: lin.ID,
					EvidenceState: store.HandoffEvidencePending, PublicationState: store.HandoffPublicationPending}); err != nil {
					t.Fatal(err)
				}
			case "knowledge off":
				switchOff(t, e)
			default:
				release, err := e.sched.tryHoldOwnership(run.ID)
				if err != nil {
					t.Fatal(err)
				}
				defer release()
			}
			var atRestore []byte
			sr.onRestore = func(runtime.ID) { atRestore, _ = os.ReadFile(filepath.Join(rc.root, string(run.ID), name)) }
			if err := e.sched.Wake(t.Context(), run.ID, "mail"); err != nil && !errors.Is(err, domain.ErrWakeHeld) {
				t.Fatalf("Wake: %v", err)
			}
			if sr.restores != 1 {
				t.Fatal("the wake did not restore the VM from its save")
			}
			if got := string(atRestore); strings.Contains(got, "<cloudfield-context") || !strings.Contains(got, "You are Cloudfield session") {
				t.Fatalf("instructions file as the guest resumed %q; want no pack", got)
			}
			if lin != nil {
				var d *store.KnowledgeDelivery
				waitFor(t, "the new owner's pack written", func() bool {
					d = latestDelivery(t, e, run.ID)
					return d.Member == lin.ID && d.File == store.KnowledgeFileWritten
				})
				if got := rc.fileBody(run.ID, name); !strings.Contains(got, d.InlineBody) {
					t.Fatalf("instructions file after the reattach %q; want the new owner's pack %q", got, d.InlineBody)
				}
			}
		})
	}
	t.Run("halted VM wake", func(t *testing.T) {
		var hr *haltRuntime
		e, rc, run, name := launchCopilot(t, func(base func(*Config)) *testEnv {
			e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
				hr = &haltRuntime{memoryRuntime: mr}
				return hr
			}, base, func(cfg *Config) { cfg.VMSleepAfter, cfg.VMUnloadAfter = time.Nanosecond, time.Hour })
			return e
		})
		launch := latestDelivery(t, e, run.ID).ID
		waitFor(t, "the container running", func() bool { return containerState(e.container(t, run.ID)) == "running" })
		e.sched.mu.Lock()
		e.sched.runs[run.ID].activity = domain.ActivityAnswered
		e.sched.mu.Unlock()
		e.sleepRun(t, run.ID)
		if !hr.Halted(t.Context(), e.cid(t, run.ID)) {
			t.Fatal("the sleeping Standard VM is not halted in memory")
		}
		if err := e.sched.Wake(t.Context(), run.ID, "mail"); err != nil && !errors.Is(err, domain.ErrWakeHeld) {
			t.Fatalf("Wake: %v", err)
		}
		if hr.unhalts.Load() != 1 || hr.restores != 0 {
			t.Fatalf("the wake ran %d unhalts and %d restores; want the halted VM run again", hr.unhalts.Load(), hr.restores)
		}
		restored(t, e, rc, run, name, launch)
	})
}
