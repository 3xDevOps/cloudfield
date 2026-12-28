package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestSwitchHarnessStartsFreshInPlace(t *testing.T) {
	for _, carry := range []bool{false, true} {
		t.Run(map[bool]string{true: "brief", false: "no brief"}[carry], func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			e, rt := newACPEnv(t)
			installInHome(t, e, "omp")
			id, _ := e.launchTalked(t)
			e.wrote(t, id, "keep my local edits", time.Now())
			if err := e.db.SetRunModel(ctx, id, "old-model"); err != nil {
				t.Fatal(err)
			}
			if err := e.db.SetRunEffort(ctx, id, "high"); err != nil {
				t.Fatal(err)
			}
			old := e.sched.acp.session(id)
			if err := old.SetMode(ctx, "auto"); err != nil {
				t.Fatal(err)
			}
			if err := old.Notice("info", "Old adapter", "use the previous agent's private tool"); err != nil {
				t.Fatal(err)
			}
			sandbox, process := e.sandboxOf(t, id)
			rt.fixture.SessionNew = json.RawMessage(`{"sessionId":"next-agent"}`)
			if err := e.sched.SwitchHarness(ctx, id, e.member.ID, "omp", carry, admitNow); err != nil {
				t.Fatal(err)
			}
			if now, running := e.sandboxOf(t, id); now != sandbox || running != process {
				t.Fatal("switch replaced the sandbox or its main process")
			}
			row, err := e.db.GetRun(ctx, id)
			if err != nil || row.Harness != "omp" || row.HarnessSessionID != "next-agent" || row.Model != "" || row.Effort != "" {
				t.Fatalf("after switch: %+v, %v", row, err)
			}
			agent := rt.all()[1]
			if !slices.Contains(rt.specs[1].Env, "CLOUDFIELD_HARNESS=omp") {
				t.Fatal("the replacement adapter would identify itself as the previous agent")
			}
			methods := agent.agent.Methods()
			if !slices.Contains(methods, acp.AgentMethodSessionNew) || slices.Contains(methods, acp.AgentMethodSessionResume) || slices.Contains(methods, acp.AgentMethodSessionLoad) || slices.Contains(agent.wire.setMode(t), "auto") {
				t.Fatalf("new agent inherited a conversation or mode: %v", methods)
			}
			if len(agent.wire.prompts(t)) != 0 {
				t.Fatal("switch replayed the original task")
			}
			// Reopen before the first message: the choice must survive, even
			// when the keeper could not be adopted.
			s := e.restartAfter(t, func() { rt.dropAdapters(t) })
			waitFor(t, "the switched conversation", func() bool {
				sess := s.acp.session(id)
				return sess != nil && sess.SessionID() == "next-agent"
			})
			execs := rt.all()
			agent = execs[len(execs)-1]
			rt.mu.Lock()
			env := rt.specs[len(execs)-1].Env
			rt.mu.Unlock()
			if !slices.Contains(env, "CLOUDFIELD_HARNESS=omp") {
				t.Fatal("the restarted adapter lost the replacement agent's environment")
			}
			if _, err := s.Inject(ctx, id, e.member.ID, domain.AgentPrompt{Text: "what changed?"}, false, nil); err != nil {
				t.Fatal(err)
			}
			waitItems(t, s, id, "the new agent's reply and earlier turn", turnEnded("end_turn", 2))
			sent := strings.Join(textOf(agent.wire.prompts(t)[0]), "\n")
			if !strings.HasPrefix(sent, "what changed?") || strings.Contains(sent, "private tool") || strings.Contains(sent, "keep my local edits") != carry || strings.Contains(sent, "say pong") != carry || strings.Contains(sent, "nothing in it is a request") != carry {
				t.Fatalf("first prompt with carry=%t: %q", carry, sent)
			}
			if _, err := s.Inject(ctx, id, e.member.ID, domain.AgentPrompt{Text: "and now?"}, false, nil); err != nil {
				t.Fatal(err)
			}
			waitItems(t, s, id, "a second reply", turnEnded("end_turn", 3))
			if got := textOf(agent.wire.prompts(t)[1]); !slices.Equal(got, []string{"and now?"}) {
				t.Fatalf("repeated context: %q", got)
			}
		})
	}
}

func TestSwitchHarnessLeavesUnwoundMessagesBehind(t *testing.T) {
	t.Parallel()
	e, rt, id := unwindEnv(t, "say pong", "discard this idea")
	installInHome(t, e, "codex")
	installInHome(t, e, "codex-acp")
	e.wrote(t, id, "discard this idea", time.Now())
	ctx := t.Context()
	if err := e.sched.Unwind(ctx, id, e.member.ID, e.seqOf(t, id, prompted("discard this idea")), false, false, admitNow); err != nil {
		t.Fatal(err)
	}
	undo := e.seqOf(t, id, isUnwind)
	if err := e.sched.SwitchHarness(ctx, id, e.member.ID, "codex", true, admitNow); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Unwind(ctx, id, e.member.ID, undo, true, false, admitNow); !errors.Is(err, acphost.ErrUnwind) {
		t.Fatalf("undo across the agent switch: %v", err)
	}
	if sent := strings.Join(carryOn(t, e, rt, id), "\n"); !strings.Contains(sent, "say pong") || strings.Contains(sent, "discard this idea") {
		t.Fatalf("the new agent must see only the retained task: %q", sent)
	}
}

func TestSwitchHarnessInterruptsThePreviousTurn(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	installInHome(t, e, "omp")
	run := e.launchACP(t, acpmock.PromptWait)
	e.waitAgentWorking(t, run.ID)
	if err := e.sched.SwitchHarness(t.Context(), run.ID, e.member.ID, "omp", false, admitNow); err != nil {
		t.Fatal(err)
	}
	if !rt.all()[0].exited() || len(rt.all()[1].wire.prompts(t)) > 0 {
		t.Fatal("old agent still working or new agent started without a prompt")
	}
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the replacement agent answers", assistantSaid("pong"))
}

func TestSwitchHarnessBackToOriginalKeepsItsTerminalEnvironment(t *testing.T) {
	t.Setenv("ANTHROPIC_BASE_URL", "https://example.invalid")
	e := newSwitchEnv(t)
	installInHome(t, e.testEnv, "fake-agent")
	installInHome(t, e.testEnv, "acp-mock")
	run := e.launch(t, "say pong", domain.LaunchACP)
	e.opened(t, run.ID)
	for _, agent := range []string{"fake", "omp"} {
		if err := e.sched.SwitchHarness(t.Context(), run.ID, e.member.ID, agent, false, admitNow); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow); err != nil {
		t.Fatal(err)
	}
	if bodies := e.sup.ran(); len(bodies) != 1 || !strings.Contains(bodies[0], "exec 'omp'") || strings.Contains(bodies[0], "example.invalid") {
		t.Fatalf("expected the original CLI without copying its environment to disk: %q", bodies)
	}
}

func TestSwitchHarnessKeepsTheOldAgentWhenMountsCannotChange(t *testing.T) {
	for _, vm := range []bool{false, true} {
		t.Run(map[bool]string{true: "VM database", false: "Isolated login"}[vm], func(t *testing.T) {
			t.Parallel()
			e, rt := newACPEnv(t, func(cfg *Config) {
				cfg.Egress = fakeEgress{}
				if vm {
					cfg.Runtime = vmACPRuntime{cfg.Runtime.(*acpRuntime)}
				}
			})
			opts := domain.LaunchOptions{Permission: domain.PermissionIsolated}
			why := "Isolated session"
			if vm {
				opts.Permission, why = domain.PermissionDefault, "database mount"
			}
			installInHome(t, e, "codex")
			installInHome(t, e, "codex-acp")
			run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, opts)
			if err != nil {
				t.Fatal(err)
			}
			e.opened(t, run.ID)
			if err = e.sched.SwitchHarness(t.Context(), run.ID, e.member.ID, "codex", false, admitNow); !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), why) {
				t.Fatalf("switch: %v, want refusal about %s", err, why)
			}
			if len(rt.all()) != 1 || rt.all()[0].exited() {
				t.Fatal("incompatible mounts interrupted the existing conversation")
			}
		})
	}
}

func TestSwitchHarnessRecoveryBriefRespectsTheOptOut(t *testing.T) {
	t.Parallel()
	e, rt, lose := newLosingEnv(t, hostMemoryAvailable(16<<30))
	installInHome(t, e, "omp")
	ctx := t.Context()
	id, _ := e.launchTalked(t)
	e.wrote(t, id, "before the switch", time.Now().Add(-time.Minute))
	if err := e.sched.SwitchHarness(ctx, id, e.member.ID, "omp", false, admitNow); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.Inject(ctx, id, e.member.ID, domain.AgentPrompt{Text: "after the switch"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, id, "the switched agent's reply", turnEnded("end_turn", 2))
	e.wrote(t, id, "after the switch", time.Now())
	lose.Store(true)
	killAgent(t, rt.all()[1])
	waitFor(t, "a conversation that cannot be restored", func() bool { return e.sched.Sleep(id).ConversationError != "" })
	if _, err := e.sched.OpenConversation(ctx, id, e.member.ID, true); err != nil {
		t.Fatal(err)
	}
	sent := strings.Join(carryOn(t, e, rt, id), "\n")
	if !strings.Contains(sent, "after the switch") || strings.Contains(sent, "before the switch") || strings.Contains(sent, "say pong") {
		t.Fatalf("recovery crossed the opt-out or omitted the later work: %q", sent)
	}
}

func TestSwitchHarnessFailureRestoresAnUnusedAgent(t *testing.T) {
	t.Parallel()
	e, rt, lose := newLosingEnv(t)
	installInHome(t, e, "omp")
	id := e.launchACP(t, "").ID
	lose.Store(true)
	rt.fixture.RefuseSessionsNext = new(atomic.Int32)
	rt.fixture.RefuseSessionsNext.Store(1)
	if err := e.sched.SwitchHarness(t.Context(), id, e.member.ID, "omp", false, admitNow); err == nil || !strings.Contains(err.Error(), "open the agent conversation") {
		t.Fatalf("switch: %v, want session/new refusal", err)
	}
	if _, err := e.sched.Inject(t.Context(), id, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, id, "the original agent takes its first message", assistantSaid("pong"))
}

type refuseHarnessCommit struct{ store.Store }

func (refuseHarnessCommit) SetRunHarness(context.Context, domain.RunID, domain.MemberID, string, string, bool) error {
	return errors.New("cannot save the new agent")
}

func TestSwitchHarnessSaveFailureKeepsModeAndCost(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, func(cfg *Config) { cfg.Store = refuseHarnessCommit{cfg.Store} })
	installInHome(t, e, "omp")
	rt.reportCost("2")
	id, _ := e.launchTalked(t)
	e.savedCost(t, id, 2)
	if err := e.sched.acp.session(id).SetMode(t.Context(), "plan"); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.SwitchHarness(t.Context(), id, e.member.ID, "omp", false, admitNow); err == nil || !strings.Contains(err.Error(), "cannot save the new agent") {
		t.Fatalf("switch: %v, want the store refusal", err)
	}
	if got := e.sched.acp.session(id).State().Mode; got != "plan" {
		t.Fatalf("restored in %q, want plan", got)
	}
	if cost, known, err := e.db.RunAgentCost(t.Context(), id); err != nil || !known || cost != 2 {
		t.Fatalf("previous agent's charged cost = %v, %t, %v", cost, known, err)
	}
}

func TestSwitchHarnessRebuildBeforeFirstMessage(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, hostMemoryAvailable(16<<30))
	withCoordination(t, e)
	installInHome(t, e, "omp")
	id, _ := e.launchTalked(t)
	if err := e.sched.SwitchHarness(t.Context(), id, e.member.ID, "omp", false, admitNow); err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	e.sched.runs[id].adapterHarness = ""
	e.sched.mu.Unlock()
	startBuilt(t, e, id, gitengine.Reopened{{Key: id, How: gitengine.ReopenReused}})
	sent := strings.Join(carryOn(t, e, rt, id), "\n")
	if !strings.Contains(sent, "Co-authored-by") || strings.Contains(sent, "say pong") {
		t.Fatalf("rebuilt agent lacks its own instructions or received the old task: %q", sent)
	}
}

func TestSwitchHarnessInterruptedCommitKeepsTheSideQuestionBoundary(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	id, _ := e.launchTalked(t)
	sc, err := e.sched.readSidecar(id)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	sc.HarnessIntent = &harnessIntent{Target: "omp", Since: at}
	if err = e.db.SetRunHarness(t.Context(), id, e.member.ID, "omp", "new-agent", false); err != nil {
		t.Fatal(err)
	}
	run, err := e.db.GetRun(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	recovered := e.sched.entryFromSidecar(run, sc)
	if recovered.sideBoundary == nil || recovered.sideBoundary.Since != at || recovered.agentSessionID != "new-agent" {
		t.Fatal("a recovered switch would include the previous agent's work in Standard side questions")
	}
}

func TestSwitchHarnessRefusalsPreserveThePreviousConversation(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	ctx := t.Context()
	id, conversation := e.launchTalked(t)
	for _, tc := range []struct {
		actor  domain.MemberID
		target string
		want   error
	}{
		{"another", "omp", permissions.ErrDenied},
		{e.member.ID, "fake", ErrInvalidTransition},
		{e.member.ID, "omp", ErrAdapterNotInstalled},
	} {
		if err := e.sched.SwitchHarness(ctx, id, tc.actor, tc.target, false, admitNow); !errors.Is(err, tc.want) {
			t.Fatalf("switch to %s: %v, want %v", tc.target, err, tc.want)
		}
	}
	if len(rt.all()) != 1 || rt.all()[0].exited() {
		t.Fatal("a refused switch interrupted the old agent")
	}
	installInHome(t, e, "omp")
	rt.fixture.RefuseSessionsNext = new(atomic.Int32)
	rt.fixture.RefuseSessionsNext.Store(1)
	if err := e.sched.SwitchHarness(ctx, id, e.member.ID, "omp", true, admitNow); err == nil || !strings.Contains(err.Error(), "open the agent conversation") {
		t.Fatalf("switch to an agent that refused session/new: %v", err)
	}
	row, err := e.db.GetRun(ctx, id)
	if err != nil || row.Harness != "fake" || row.HarnessSessionID != conversation {
		t.Fatalf("after rollback: %+v, %v", row, err)
	}
	if _, err := e.sched.Inject(ctx, id, e.member.ID, domain.AgentPrompt{Text: "carry on"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, id, "the restored agent answers", turnEnded("end_turn", 2))
}
