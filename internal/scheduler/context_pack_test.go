package scheduler

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memory"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// hookedMemory is team memory whose context pack fails while fail is set,
// which counts the packs it resolves in calls, and which runs rendered,
// once, after the first pack it renders.
type hookedMemory struct {
	*memory.Service
	fail     *atomic.Bool
	calls    *atomic.Int32
	rendered func()
	once     *atomic.Bool
}

func (h hookedMemory) KnowledgePack(ctx context.Context, reader domain.MemberID, p protocol.KnowledgeContextParams, quoted bool, version func(string) int) (protocol.KnowledgeContextResult, protocol.KnowledgeContextResult, error) {
	h.calls.Add(1)
	if h.fail.Load() {
		return protocol.KnowledgeContextResult{}, protocol.KnowledgeContextResult{}, errors.New("knowledge.context: database is locked")
	}
	pack, route, err := h.Service.KnowledgePack(ctx, reader, p, quoted, version)
	if err == nil && h.rendered != nil && h.once.CompareAndSwap(false, true) {
		h.rendered()
	}
	return pack, route, err
}

// withHookedMemory serves real team memory through a hookedMemory.
func withHookedMemory(t *testing.T, h *hookedMemory) func(*Config) {
	return func(cfg *Config) {
		withTeamMemory(t)(cfg)
		h.Service, h.fail, h.calls, h.once = cfg.Memory.(*memory.Service), new(atomic.Bool), new(atomic.Int32), new(atomic.Bool)
		cfg.Memory = h
	}
}

// packSeed is what a workspace with the knowledge switch on holds: a rule
// for the member's sessions and a pinned note.
type packSeed struct {
	rule, ruleText, pin, pinTitle string
}

func seedKnowledge(t *testing.T, e *testEnv, mem *memory.Service, on bool) packSeed {
	t.Helper()
	ctx := t.Context()
	if err := e.db.SetWorkspaceKnowledge(ctx, e.ws.ID, on); err != nil {
		t.Fatal(err)
	}
	seed := packSeed{ruleText: "Run make fmt-check before every commit:\n\t1. make fmt-check\n\t2. make vet", pinTitle: "Use bun in web/; never npm."}
	rule, err := mem.KnowledgeWrite(ctx, e.member.ID, protocol.KnowledgeWriteParams{WorkspaceID: string(e.ws.ID), Type: "rule",
		Text: seed.ruleText, Scope: "member", ScopeRef: string(e.member.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if rule.Item.State != "active" {
		t.Fatalf("rule %+v, want it active", rule.Item)
	}
	pin, err := mem.Add(ctx, e.member.ID, protocol.MemoryAddParams{WorkspaceID: string(e.ws.ID), Kind: "convention", Text: seed.pinTitle, Pin: true})
	if err != nil {
		t.Fatal(err)
	}
	seed.rule, seed.pin = rule.Item.ID, pin.Item.ID
	return seed
}

// addRule writes another rule for the member's sessions, which changes
// their packs' hash.
func addRule(t *testing.T, e *testEnv, mem *memory.Service) {
	t.Helper()
	if _, err := mem.KnowledgeWrite(t.Context(), e.member.ID, protocol.KnowledgeWriteParams{WorkspaceID: string(e.ws.ID), Type: "rule",
		Text: "Never push to main.", Scope: "member", ScopeRef: string(e.member.ID)}); err != nil {
		t.Fatal(err)
	}
}

func latestDelivery(t *testing.T, e *testEnv, run domain.RunID) *store.KnowledgeDelivery {
	t.Helper()
	latest, err := e.db.LatestKnowledgeDelivery(t.Context(), run)
	if err != nil || latest == nil {
		t.Fatalf("latest context delivery of %s = %+v, %v", run, latest, err)
	}
	got, err := e.db.GetKnowledgeDelivery(t.Context(), latest.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func shows(d *store.KnowledgeDelivery, item string, version int, shown string) bool {
	return slices.ContainsFunc(d.Lines, func(l store.KnowledgePackLine) bool {
		return l.ItemID == item && l.Version == version && l.Shown == shown
	})
}

func recordingCoordination(t *testing.T, e *testEnv) *recordingCoordinator {
	rc := &recordingCoordinator{
		fakeCoordinator: fakeCoordinator{root: filepath.Join(t.TempDir(), "coord")},
		files:           make(map[domain.RunID]map[string][]byte),
	}
	e.sched.UseCoordination(rc, filepath.Join(t.TempDir(), "bin"), true)
	return rc
}

// launchText is what a Standard launch of agent carries its instructions
// in.
func launchText(t *testing.T, e *testEnv, rc *recordingCoordinator, run *domain.Run, agent, task string) string {
	t.Helper()
	argv := e.rt.byName(string(run.ID)).spec.Command
	profile, _ := harness.Lookup(agent)
	switch agent {
	case "claude":
		return argAfter(argv, "--append-system-prompt", "")
	case "codex":
		got, err := harness.ConfiguredInstructions([]byte(argAfter(argv, "", "developer_instructions=")))
		if err != nil {
			t.Fatalf("decode developer_instructions from %v: %v", argv, err)
		}
		return got
	case "copilot":
		return string(rc.file(run.ID, profile.InstructionsFile))
	}
	if task == "" {
		return strings.Join(argv, " ")
	}
	return argAfter(argv, "", "--prompt-interactive="+task)
}

// liveCount is the brief's count of live sessions, which grows once the
// launch it was built for creates its session.
var liveCount = regexp.MustCompile(`[0-9]+ live sessions?`)

// With the switch off, a launch carries the team memory brief as it did
// before the pack existed, and no pack is resolved or recorded.
func TestKnowledgeSwitchOffKeepsTheBrief(t *testing.T) {
	for _, agent := range []string{"claude", "gemini"} {
		t.Run(agent, func(t *testing.T) {
			h := &hookedMemory{}
			e := newTestEnv(t, func(cfg *Config) {
				withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
				withHookedMemory(t, h)(cfg)
			})
			rc := recordingCoordination(t, e)
			seed := seedKnowledge(t, e, h.Service, false)
			run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", agent, domain.LaunchTUI)
			if err != nil {
				t.Fatal(err)
			}
			got := launchText(t, e, rc, run, agent, "fix the login")
			self := run.ID
			if agent == "gemini" {
				// The task route builds its instructions before the session exists.
				self = ""
			}
			brief, err := h.Brief(t.Context(), e.ws.ID, e.member.ID, e.member.ID, self)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasSuffix(liveCount.ReplaceAllString(got, "N live"), "\n\n"+liveCount.ReplaceAllString(brief, "N live")) || !strings.Contains(brief, seed.pin+" convention (Ada): "+seed.pinTitle) {
				t.Fatalf("instructions %q do not end with the brief %q naming the pin", got, brief)
			}
			if strings.Contains(got, "<cloudfield-") || strings.Contains(got, seed.ruleText) {
				t.Fatalf("instructions %q carry the context pack or the rule", got)
			}
			if d, err := e.db.LatestKnowledgeDelivery(t.Context(), run.ID); err != nil || d != nil {
				t.Fatalf("delivery %+v, %v; want none", d, err)
			}
		})
	}
}

// With the switch on, every Standard route carries the pack in the
// brief's slot and records the launch's delivery with the bytes it gives.
// A launch whose agent has no route gives what it gives with the switch
// off and records nothing.
func TestKnowledgeSwitchOnCarriesThePack(t *testing.T) {
	for _, tc := range []struct{ agent, task, channel string }{
		{"claude", "fix the login", channelSystemPrompt},
		{"codex", "fix the login", channelDeveloper},
		{"copilot", "fix the login", channelFile},
		{"gemini", "fix the login", channelFirstMessage},
		{"gemini", "", ""},
	} {
		t.Run(tc.agent+"/"+tc.channel, func(t *testing.T) {
			h := &hookedMemory{}
			e := newTestEnv(t, func(cfg *Config) {
				withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
				withHookedMemory(t, h)(cfg)
			})
			rc := recordingCoordination(t, e)
			seed := seedKnowledge(t, e, h.Service, true)
			run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, tc.task, tc.agent, domain.LaunchTUI)
			if err != nil {
				t.Fatal(err)
			}
			got := launchText(t, e, rc, run, tc.agent, tc.task)
			if tc.channel == "" {
				if d, err := e.db.LatestKnowledgeDelivery(t.Context(), run.ID); err != nil || d != nil || strings.Contains(got, "<cloudfield-") {
					t.Fatalf("taskless argv %q, delivery %+v, %v; want no pack and none recorded", got, d, err)
				}
				return
			}
			d := latestDelivery(t, e, run.ID)
			if d.Event != store.KnowledgeLaunch || d.Channel != tc.channel || d.Attempt != launchAttempt || d.Notice != store.KnowledgeNoticeNone {
				t.Fatalf("delivery %+v, want a launch on %q owing no notice", d, tc.channel)
			}
			if !shows(d, seed.rule, 1, "full") || !shows(d, seed.pin, 1, "title") ||
				!strings.Contains(d.Body, seed.ruleText) || !strings.Contains(d.Body, `<cloudfield-context session="`+string(run.ID)+`" version="1" hash="`) {
				t.Fatalf("pack %q, lines %+v; want the rule in full and the pin by title", d.Body, d.Lines)
			}
			if !strings.Contains(got, coordhooks.Named(coAuthorInstruction(coordtransport.CloudfieldMountDir), coordhooks.NewCLI)) ||
				!strings.HasSuffix(strings.TrimRight(got, "\n"), "\n\n"+strings.TrimRight(d.InlineBody, "\n")) || strings.Contains(got, "<team-memory") {
				t.Fatalf("instructions %q, want the pack in the brief's slot", got)
			}
		})
	}
}

// A launch whose pack cannot be built is refused with the real error, and
// never falls back to the brief.
func TestKnowledgePackErrorFailsTheLaunch(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) {
		withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
		cfg.Memory = failingMemory{}
	})
	withCoordination(t, e)
	if err := e.db.SetWorkspaceKnowledge(t.Context(), e.ws.ID, true); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"claude", "gemini"} {
		_, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", name, domain.LaunchTUI)
		if err == nil || !strings.Contains(err.Error(), "build the context pack: knowledge.context: database is locked") {
			t.Fatalf("%s launch error = %v, want the pack's error", name, err)
		}
	}
}

// An Enhanced launch carries the pack in its first prompt. A switch to
// Standard is an open: its terminal gets the team memory brief as with
// the switch off, and no delivery is recorded.
func TestKnowledgePackAtLaunchOnly(t *testing.T) {
	h := &hookedMemory{}
	e := newSwitchEnv(t, withHookedMemory(t, h))
	seed := seedKnowledge(t, e.testEnv, h.Service, true)
	run := e.launch(t, "say pong", domain.LaunchACP)
	waitItems(t, e.sched, run.ID, "the task's turn", assistantSaid("pong"))
	launch := latestDelivery(t, e.testEnv, run.ID)
	if launch.Event != store.KnowledgeLaunch || launch.Channel != channelFirstMessage || !strings.Contains(launch.Body, seed.ruleText) {
		t.Fatalf("launch delivery %+v", launch)
	}
	if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow); err != nil {
		t.Fatalf("switch to Standard: %v", err)
	}
	if bodies := e.sup.ran(); len(bodies) != 1 || strings.Contains(bodies[0], "<cloudfield-context") || !strings.Contains(bodies[0], "<team-memory") {
		t.Fatalf("terminal command %q, want the brief and no pack", bodies)
	}
	if d := latestDelivery(t, e.testEnv, run.ID); d.ID != launch.ID {
		t.Fatalf("latest delivery %+v, want only the launch's %d", d, launch.ID)
	}
}

func TestEnhancedSystemPromptCarriesThePack(t *testing.T) {
	h := &hookedMemory{}
	e, rt := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho aether\n")), withHookedMemory(t, h))
	withCoordination(t, e)
	seed := seedKnowledge(t, e, h.Service, true)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	meta, _ := rt.all()[0].wire.sessionNew(t)
	system, _ := meta["systemPrompt"].(map[string]any)
	got, _ := system["append"].(string)
	d := latestDelivery(t, e, run.ID)
	if d.Event != store.KnowledgeLaunch || d.Channel != channelSystemPrompt || !strings.Contains(d.Body, seed.ruleText) ||
		!strings.HasSuffix(got, "\n\n"+d.InlineBody) || strings.Contains(got, "<team-memory") {
		t.Fatalf("systemPrompt.append %q with delivery %+v, want the recorded pack in the brief's slot", got, d)
	}
}

// launchPacked launches a Standard claude session in a workspace whose
// switch selects the pack.
func launchPacked(t *testing.T) (*testEnv, *hookedMemory, packSeed, *domain.Run) {
	t.Helper()
	h := &hookedMemory{}
	e := newTestEnv(t, func(cfg *Config) {
		withServerBinary(fakeServerBinary(t, "brief cli"))(cfg)
		withHookedMemory(t, h)(cfg)
	})
	withCoordination(t, e)
	seed := seedKnowledge(t, e, h.Service, true)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	return e, h, seed, run
}

// recordUpdate records a pack for run as an update would, replacing its
// newest delivery.
func recordUpdate(t *testing.T, e *testEnv, run domain.RunID) *store.KnowledgeDelivery {
	t.Helper()
	ctx := context.WithoutCancel(t.Context())
	gen, err := e.db.MarkKnowledgeResolve(ctx, run, "test")
	if err != nil {
		t.Fatal(err)
	}
	latest, err := e.db.LatestKnowledgeDelivery(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	d, err := e.db.RecordKnowledgePack(ctx, &store.KnowledgePack{RunID: run, After: latest.ID, Resolve: gen, Seq: latest.Seq + 1, Hash: "sha256:update", Member: e.member.ID,
		Event: store.KnowledgeUpdate, Channel: "file", Body: "update"})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestKnowledgePackRetries(t *testing.T) {
	t.Run("the same attempt records once", func(t *testing.T) {
		e, _, _, run := launchPacked(t)
		first := latestDelivery(t, e, run.ID)
		again, err := e.sched.resolvePack(t.Context(), run, launchRoute(channelSystemPrompt), nil)
		if err != nil || again.delivery == nil || again.delivery.ID != first.ID {
			t.Fatalf("retried launch = %+v, %v; want delivery %d again", again, err, first.ID)
		}
	})
	t.Run("a superseded attempt resolves nothing more", func(t *testing.T) {
		e, _, _, run := launchPacked(t)
		update := recordUpdate(t, e, run.ID)
		got, err := e.sched.resolvePack(t.Context(), run, launchRoute(channelSystemPrompt), nil)
		if got != nil || !errors.Is(err, store.ErrKnowledgeAttemptSuperseded) {
			t.Fatalf("retried launch = %+v, %v; want no pack and the attempt superseded", got, err)
		}
		if latest := latestDelivery(t, e, run.ID); latest.ID != update.ID {
			t.Fatalf("latest delivery %+v, want the update %d", latest, update.ID)
		}
	})
}

// A note purged between rendering a pack and recording it is never
// recorded as given: the pack is resolved again without it.
func TestKnowledgePackResolvedAgainAfterAPurge(t *testing.T) {
	e, h, seed, run := launchPacked(t)
	if !shows(latestDelivery(t, e, run.ID), seed.pin, 1, "title") {
		t.Fatal("the launch's pack lacks the pin")
	}
	h.rendered = func() {
		if _, err := h.Remove(context.WithoutCancel(t.Context()), e.member.ID, protocol.MemoryRmParams{WorkspaceID: string(e.ws.ID), ID: seed.pin}); err != nil {
			t.Error(err)
		}
	}
	got, err := e.sched.resolvePack(t.Context(), run, launchRoute(channelSystemPrompt), nil)
	if err != nil || got.delivery == nil {
		t.Fatalf("launch resolved again = %+v, %v", got, err)
	}
	d := latestDelivery(t, e, run.ID)
	if strings.Contains(d.Body, seed.pinTitle) || slices.ContainsFunc(d.Lines, func(l store.KnowledgePackLine) bool { return l.ItemID == seed.pin || l.Shown == "purged" }) {
		t.Fatalf("pack %q, lines %+v; want the purged pin left out", d.Body, d.Lines)
	}
}
