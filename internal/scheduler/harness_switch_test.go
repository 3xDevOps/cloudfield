package scheduler

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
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
