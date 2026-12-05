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

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/coord"
	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const packFailure = "Cloudfield could not build your context: knowledge.context: database is locked."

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

// At an open whose pack cannot be built, context.md holds the failure
// line, never the pack of the session's earlier owner; once the switch is
// off, it says so, never the last pack.
func TestKnowledgeReopenReplacesTheOldFile(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seed := seedKnowledge(t, e.testEnv, h.Service, true)
	run := e.launch(t, "say pong", domain.LaunchACP)
	waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
	if got := e.coord.fileBody(run.ID, coord.ContextName); !strings.Contains(got, seed.ruleText) {
		t.Fatalf("context.md %q, want the owner's rule", got)
	}
	bob := newSteerer(t, e.testEnv, "Bob", "Bob Steer", "bob@example.com")
	if err := e.db.TransferRun(t.Context(), run.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	e.sched.RecordHandoff(t.Context(), run.ID, e.member.ID)
	h.fail.Store(true)
	if err := e.sched.SwitchMode(t.Context(), run.ID, bob.ID, domain.LaunchTUI, admitNow); err != nil {
		t.Fatalf("switch to Standard: %v", err)
	}
	if got := e.coord.fileBody(run.ID, coord.ContextName); strings.Contains(got, seed.ruleText) || !strings.HasPrefix(got, packFailure) {
		t.Fatalf("context.md after a failed open %q, want the failure line alone", got)
	}

	h.fail.Store(false)
	if err := e.db.SetWorkspaceKnowledge(t.Context(), e.ws.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.SwitchMode(t.Context(), run.ID, bob.ID, domain.LaunchACP, admitNow); err != nil {
		t.Fatalf("switch to Enhanced: %v", err)
	}
	if got := e.coord.fileBody(run.ID, coord.ContextName); got != packOffLine {
		t.Fatalf("context.md with the switch off %q, want %q", got, packOffLine)
	}
}

// A note purged after a pack is recorded and before the store records its
// write is never given: the write's record is refused, and the pack is
// resolved again without the note and written over the first.
func TestKnowledgePackWrittenThenFenced(t *testing.T) {
	e, h, seed, run := launchPacked(t)
	publish := e.sched.writePackFile(run.ID, coordhooks.NewCLI)
	var first *store.KnowledgeDelivery
	got, err := e.sched.resolvePack(t.Context(), run, openRoute(channelSystemPrompt, false), func(p *contextPack) error {
		if first == nil {
			first = p.delivery
			if _, err := h.Remove(context.WithoutCancel(t.Context()), e.member.ID, protocol.MemoryRmParams{WorkspaceID: string(e.ws.ID), ID: seed.pin}); err != nil {
				t.Error(err)
			}
		}
		return publish(p)
	})
	if err != nil || got.delivery == nil || first == nil || got.delivery.ID == first.ID || strings.Contains(got.text, seed.pinTitle) {
		t.Fatalf("open = %+v, %v after first delivery %+v; want a pack resolved again without the pin", got, err, first)
	}
	if d, _ := e.db.GetKnowledgeDelivery(t.Context(), first.ID); d.File == store.KnowledgeFileWritten {
		t.Fatalf("the purged pack's delivery %+v is recorded as written", d)
	}
	body := e.sched.coordinationSeam().svc.(*fakeCoordinator).fileBody(run.ID, coord.ContextName)
	if d := latestDelivery(t, e, run.ID); body != d.Body || d.File != store.KnowledgeFileWritten || strings.Contains(body, seed.pinTitle) {
		t.Fatalf("context.md %q, delivery %+v; want the pack resolved again, written", body, d)
	}
}

// A Standard agent a server restart leaves running gets no prompt; its
// context.md gets the pack it would get now, on an open that owes it a
// notice.
func TestKnowledgePackRefreshedAfterAStandardRecovery(t *testing.T) {
	h := &hookedMemory{}
	e := newTestEnv(t, func(cfg *Config) {
		withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
		withHookedMemory(t, h)(cfg)
	})
	fc, bin := withCoordination(t, e)
	seedKnowledge(t, e, h.Service, true)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	launch := latestDelivery(t, e, run.ID)
	if err = e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	addRule(t, e, h.Service)
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	s2.UseCoordination(fc, bin)
	startScheduler(t, s2)
	waitFor(t, "the recovered session's open", func() bool {
		d, _ := e.db.LatestKnowledgeDelivery(t.Context(), run.ID)
		return d != nil && d.ID != launch.ID
	})
	d := latestDelivery(t, e, run.ID)
	if d.Event != store.KnowledgeOpen || d.Channel != channelNone || d.Notice != store.KnowledgeNoticeOwed || !strings.Contains(d.Body, "Never push to main.") {
		t.Fatalf("delivery after the restart %+v, want an open on no route owing a notice", d)
	}
	waitFor(t, "context.md rewritten", func() bool { return fc.fileBody(run.ID, coord.ContextName) == d.Body })
}

// A Standard VM restored from memory gets an open on no route the same way.
func TestKnowledgePackRefreshedAfterAMemoryRestore(t *testing.T) {
	h := &hookedMemory{}
	e, _, sr := newSaveEnv(t, false, withServerBinary(fakeServerBinary(t, "brief cli")), withHookedMemory(t, h))
	fc, _ := withCoordination(t, e)
	seedKnowledge(t, e, h.Service, true)
	t.Setenv(fakeAgentEnv, "fake-agent {task}")
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the container running", func() bool { return containerState(e.container(t, run.ID)) == "running" })
	launch := latestDelivery(t, e, run.ID)
	e.sched.mu.Lock()
	e.sched.runs[run.ID].activity = domain.ActivityAnswered
	e.sched.mu.Unlock()
	e.sleepRun(t, run.ID)
	addRule(t, e, h.Service)
	if err = e.sched.Wake(t.Context(), run.ID, "mail"); err != nil {
		t.Fatalf("Wake: %v", err)
	}
	if sr.restores != 1 {
		t.Fatal("the wake did not restore the VM from memory")
	}
	d := latestDelivery(t, e, run.ID)
	if d.ID == launch.ID || d.Event != store.KnowledgeOpen || d.Channel != channelNone || d.Notice != store.KnowledgeNoticeOwed ||
		fc.fileBody(run.ID, coord.ContextName) != d.Body {
		t.Fatalf("delivery after the restore %+v, want an open on no route owing a notice, in context.md", d)
	}
}

// A switch to Standard whose terminal never starts leaves the Enhanced
// agent on its earlier pack, so the reopened agent owes a notice when the
// pack changed, and none when it did not.
func TestKnowledgeFailedRouteOwesTheNotice(t *testing.T) {
	for _, changed := range []bool{true, false} {
		t.Run(map[bool]string{true: "changed", false: "unchanged"}[changed], func(t *testing.T) {
			h := &hookedMemory{}
			e := newSwitchEnv(t, withHookedMemory(t, h))
			seedKnowledge(t, e.testEnv, h.Service, true)
			run := e.launch(t, "say pong", domain.LaunchACP)
			waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
			if changed {
				addRule(t, e.testEnv, h.Service)
			}
			failed := false
			e.coord.failWrite = func(files map[string][]byte) error {
				if _, ok := files[coordtransport.NextCommandName]; ok && !failed {
					failed = true
					return errors.New("disk full")
				}
				return nil
			}
			if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow); err == nil || !strings.Contains(err.Error(), "disk full") {
				t.Fatalf("switch to Standard = %v, want the failed write", err)
			}
			want := store.KnowledgeNoticeNone
			if changed {
				want = store.KnowledgeNoticeOwed
			}
			if d := latestDelivery(t, e.testEnv, run.ID); d.Event != store.KnowledgeOpen || d.Channel != channelFirstMessage || d.Notice != want {
				t.Fatalf("the reopened agent's delivery %+v, want an open on the first message, notice %s", d, want)
			}
		})
	}
}

// An Enhanced agent with no system prompt whose session answered nothing
// yet gets a reopened pack with its next prompt, so the open reaches it
// and owes no notice.
func TestKnowledgeReopenBeforeAnAnswerReachesTheAgent(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seedKnowledge(t, e.testEnv, h.Service, true)
	run := e.launch(t, "", domain.LaunchACP)
	waitFor(t, "the agent's session", func() bool {
		got, _ := e.db.GetRun(t.Context(), run.ID)
		return got.HarnessSessionID != ""
	})
	addRule(t, e.testEnv, h.Service)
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
	s2.UseCoordination(e.coord, t.TempDir())
	startScheduler(t, s2)
	waitFor(t, "the reopened session's delivery", func() bool {
		d, _ := e.db.LatestKnowledgeDelivery(t.Context(), run.ID)
		return d != nil && d.Event == store.KnowledgeOpen
	})
	if d := latestDelivery(t, e.testEnv, run.ID); d.Channel != channelFirstMessage || d.Notice != store.KnowledgeNoticeNone {
		t.Fatalf("delivery %+v, want an open on the first message owing no notice", d)
	}
}

// A Standard VM started from its disk resolves its pack once: the command
// that resumes the conversation, the one that starts a new one, and
// context.md carry the same pack.
func TestKnowledgeDiskWakeResolvesOnce(t *testing.T) {
	h := &hookedMemory{}
	var sr *saveRuntime
	e := newSwitchEnv(t, withHookedMemory(t, h), func(cfg *Config) {
		sr = &saveRuntime{acpRuntime: cfg.Runtime.(*acpRuntime), saved: map[runtime.ID]string{}}
		cfg.Runtime = sr
	})
	seedKnowledge(t, e.testEnv, h.Service, true)
	run := e.launch(t, "fix the flaky test", domain.LaunchTUI)
	waitFor(t, "the container running", func() bool { return containerState(e.container(t, run.ID)) == "running" })
	e.sched.mu.Lock()
	e.sched.runs[run.ID].agentSessionID = "sess-1"
	e.sched.mu.Unlock()
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	before := h.calls.Load()
	if _, err := e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Relaunch: %v", err)
	}
	if n := h.calls.Load() - before; n != 1 {
		t.Fatalf("the wake resolved %d packs, want one", n)
	}
	d := latestDelivery(t, e.testEnv, run.ID)
	command := sr.command(e.cid(t, run.ID))
	next, err := os.ReadFile(filepath.Join(e.coord.root, string(run.ID), coordtransport.NextCommandName))
	if err != nil {
		t.Fatal(err)
	}
	header := d.InlineBody[:strings.Index(d.InlineBody, ">")+1]
	if !strings.Contains(command[len(command)-1], header) || !strings.Contains(string(next), header) || e.coord.fileBody(run.ID, coord.ContextName) != d.Body {
		t.Fatalf("resume %q, new conversation %q; want both with %q, context.md with its file form", command[len(command)-1], next, header)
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
			waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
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

// A command an administrator set with no place for the task gets the pack
// on no route: it is only written to context.md.
func TestKnowledgePackOnACommandWithoutATask(t *testing.T) {
	h := &hookedMemory{}
	e := newTestEnv(t, func(cfg *Config) {
		withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
		withHookedMemory(t, h)(cfg)
	})
	rc := recordingCoordination(t, e)
	seedKnowledge(t, e, h.Service, true)
	e.sched.harnesses["fake"] = HarnessSpec{TUIArgs: []string{"fake-agent"}}
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	d := latestDelivery(t, e, run.ID)
	if d.Channel != channelNone || d.InlineBody != "" || string(rc.file(run.ID, coord.ContextName)) != d.Body {
		t.Fatalf("delivery %+v, want the pack on no route, in context.md alone", d)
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
	e.rt.fixture.RefuseNext = new(atomic.Int32)
	e.rt.fixture.RefuseNext.Store(1)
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

// A Standard agent a restart leaves running whose pack cannot be built
// reads the failure line in context.md, never its earlier pack.
func TestKnowledgeFailedRecoveryRefreshReplacesTheFile(t *testing.T) {
	h := &hookedMemory{}
	e := newTestEnv(t, func(cfg *Config) {
		withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
		withHookedMemory(t, h)(cfg)
	})
	fc, bin := withCoordination(t, e)
	seedKnowledge(t, e, h.Service, true)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if body := fc.fileBody(run.ID, coord.ContextName); !strings.Contains(body, "<cloudfield-context") {
		t.Fatalf("context.md after the launch %q, want the pack", body)
	}
	if err = e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	h.fail.Store(true)
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	s2.UseCoordination(fc, bin)
	startScheduler(t, s2)
	waitFor(t, "context.md replaced with the failure line", func() bool {
		return strings.Contains(fc.fileBody(run.ID, coord.ContextName), packFailure)
	})
	if body := fc.fileBody(run.ID, coord.ContextName); strings.Contains(body, "<cloudfield-context") {
		t.Fatalf("context.md %q still holds a pack", body)
	}
}
