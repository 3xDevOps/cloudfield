package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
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
	got, err := e.sched.resolvePack(t.Context(), run, channelSystemPrompt, func(p *contextPack) error {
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
// block as before the pack existed.
func TestKnowledgePackRidesItsOwnBlock(t *testing.T) {
	for _, on := range []bool{true, false} {
		t.Run(map[bool]string{true: "on", false: "off"}[on], func(t *testing.T) {
			h := &hookedMemory{}
			e := newSwitchEnv(t, withHookedMemory(t, h))
			seedKnowledge(t, e.testEnv, h.Service, on)
			run := e.launch(t, "say pong", domain.LaunchACP)
			items := waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
			prompts := e.rt.all()[0].wire.prompts(t)
			text := func(b acp.ContentBlock) string {
				if b.Text == nil {
					return ""
				}
				return b.Text.Text
			}
			first := prompts[0]
			if on {
				if len(first) != 2 || text(first[0]) != "say pong" || !strings.Contains(text(first[1]), "<cloudfield-context session=") {
					t.Fatalf("first prompt %+v, want the task and the instructions in two blocks", first)
				}
				i := slices.IndexFunc(items, func(it acphost.Item) bool { return it.Message != nil && it.Message.Role == "user" })
				if i < 0 || !strings.HasPrefix(items[i].Message.Text, "say pong\n\nYou are Cloudfield session") {
					t.Fatalf("recorded user message %+v, want the task, a blank line, then the instructions", items)
				}
				return
			}
			if len(first) != 1 || !strings.HasPrefix(text(first[0]), "say pong\n\n") || !strings.Contains(text(first[0]), "<team-memory") {
				t.Fatalf("first prompt %+v, want the task and the brief in one block", first)
			}
		})
	}
}

// A launch reads the knowledge switch once: turned off or on while the
// launch provisions, the task still carries what the launch began with.
func TestKnowledgeSwitchReadOncePerLaunch(t *testing.T) {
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
			if on != strings.Contains(got, "<cloudfield-context session=") || on == strings.Contains(got, "<team-memory") {
				t.Fatalf("task %q, want the %s", got, map[bool]string{true: "context pack", false: "team memory brief"}[on])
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
			quoted, _ := json.Marshal(d.Body)
			indexed := strings.Contains(d.Body, "## Not shown (over budget)")
			if agent == "codex" && (len(quoted)-2 > protocol.KnowledgeArgvBytes || !indexed) {
				t.Fatalf("codex route is %d bytes quoted, indexed %v; want it within %d with rules indexed", len(quoted)-2, indexed, protocol.KnowledgeArgvBytes)
			}
			if agent == "claude" && indexed {
				t.Fatalf("claude route indexed rules at %d bytes raw", len(d.Body))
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
		!strings.Contains(prompt, d.Body) {
		t.Fatalf("first prompt %q, delivery %+v; want the new owner's pack without %q", prompt, d, seed.ruleText)
	}
}
