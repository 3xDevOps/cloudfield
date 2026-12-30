package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// heard returns every request the server wrote to the agent, as its method
// and parameters, with the session IDs names replaces read as their names.
func (w *acpWire) heard(t *testing.T, names *strings.Replacer) []string {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	var requests []string
	for line := range bytes.SplitSeq(w.data.Bytes(), []byte("\n")) {
		var request struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(line, &request) != nil || request.Method == "" {
			continue
		}
		requests = append(requests, names.Replace(request.Method+" "+string(request.Params)))
	}
	return requests
}

// settled is heard once the agent has also heard the server look up its
// conversation's title, which the server does acpTitleLookupDelay after the
// task: a list read before that lacks the request one read after it has.
func (w *acpWire) settled(t *testing.T, names *strings.Replacer) []string {
	t.Helper()
	waitFor(t, "the agent to hear the title lookup", func() bool {
		return slices.ContainsFunc(w.heard(t, names), func(request string) bool {
			return strings.HasPrefix(request, acp.AgentMethodSessionList+" ")
		})
	})
	return w.heard(t, names)
}

// sandboxEnv returns the environment of run's sandbox, with the session IDs
// names replaces read as their names.
func (e *testEnv) sandboxEnv(t *testing.T, run domain.RunID, names *strings.Replacer) map[string]string {
	t.Helper()
	env := maps.Clone(e.container(t, run).spec.Env)
	for name, value := range env {
		env[name] = names.Replace(value)
	}
	return env
}

// A waiting spare's agent is started and initialized and was told of no
// conversation. The launch that claims it opens the first one, so the agent
// hears what a cold launch's agent hears, request for request: the
// conversation with its instructions and MCP server, the mode, the model, the
// effort and the task. Its sandbox has the cold launch's environment.
func TestAClaimedSparesAgentHearsWhatAColdLaunchsDoes(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	launch := domain.LaunchOptions{Model: "opus", Effort: "high"}
	cold := e.launchClaude(t, "say pong", launch)
	e.opened(t, cold.ID)
	spare := e.waitSpare(t)
	agent := e.agentOf(t, rt.all(), spare)
	waiting := agent.heard(t, strings.NewReplacer())
	if len(waiting) != 1 || !strings.HasPrefix(waiting[0], acp.AgentMethodInitialize+" ") {
		t.Fatalf("the waiting spare's agent heard %q, want initialize alone", waiting)
	}
	if row, err := e.sched.cfg.Store.GetRun(t.Context(), spare); err != nil || row.HarnessSessionID != "" {
		t.Fatalf("the waiting spare's row names agent session %q, %v; want none", row.HarnessSessionID, err)
	}
	if claimed := e.launchClaude(t, "say pong", launch); claimed.ID != spare {
		t.Fatalf("the second launch made %s, want the spare %s", claimed.ID, spare)
	}
	for _, run := range []domain.RunID{cold.ID, spare} {
		waitItems(t, e.sched, run, "the task's turn", turnEnded("end_turn", 1))
	}
	coldIs, spareIs := strings.NewReplacer(string(cold.ID), "RUN"), strings.NewReplacer(string(spare), "RUN")
	want, got := e.agentOf(t, rt.all(), cold.ID).settled(t, coldIs), agent.settled(t, spareIs)
	if !slices.Equal(got, want) {
		t.Fatalf("the claimed spare's agent heard\n%s\nand the cold launch's\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if opened := agent.conversations(); opened != 1 {
		t.Fatalf("the claimed spare's agent was told of %d conversations, want one", opened)
	}
	if want, got := e.sandboxEnv(t, cold.ID, coldIs), e.sandboxEnv(t, spare, spareIs); !maps.Equal(got, want) {
		t.Fatalf("the claimed spare's sandbox has the environment\n%v\nand the cold launch's\n%v", got, want)
	}
	row, err := e.db.GetRun(t.Context(), spare)
	if err != nil || row.HarnessSessionID == "" {
		t.Fatalf("the claimed session's row names agent session %q, %v; want the conversation the claim opened", row.HarnessSessionID, err)
	}
}

// A waiting agent that refuses the conversation the claim asks it for is
// started again in the spare's sandbox, as a cold launch starts its agent,
// and the new one gets the task.
func TestAClaimWhoseWaitingAgentRefusesAConversationStartsTheAgentAgain(t *testing.T) {
	t.Parallel()
	hook := &atomic.Pointer[func(domain.RunID)]{}
	h := &hookedMemory{}
	e, rt := newSpareEnv(t, withHookedMemory(t, h), func(cfg *Config) {
		cfg.Store = onGetRun{Unscoped: cfg.Store.(storetest.Unscoped), hook: hook}
	})
	seedKnowledge(t, e, h.Service, false)
	// A changed rule makes the retry resolve a different delivery.
	h.rendered = func() { addRule(t, e, h.Service) }
	refuse := new(atomic.Int32)
	rt.fixture.RefuseSessionsNext = refuse
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	agents := len(rt.all())
	// The claim has no pack. Turn knowledge on as the waiting agent opens.
	enable := func(id domain.RunID) {
		if id == spare && strings.Contains(string(debug.Stack()), ").openAgent(") && hook.Swap(nil) != nil {
			if err := e.db.SetWorkspaceKnowledge(t.Context(), e.ws.ID, true); err != nil {
				t.Error(err)
			}
		}
	}
	hook.Store(&enable)
	refuse.Store(1)
	if claimed := e.launchClaude(t, "say pong again", domain.LaunchOptions{}); claimed.ID != spare {
		t.Fatalf("the second launch made %s, want the spare %s", claimed.ID, spare)
	}
	waitItems(t, e.sched, spare, "the task's turn", turnEnded("end_turn", 1))
	execs := rt.all()
	if len(execs) != agents+1 || execs[agents].identity.ContainerID != e.cid(t, spare) {
		t.Fatalf("the claim started %d agents, want one more in the spare's sandbox", len(execs)-agents)
	}
	if prompts := execs[agents].wire.prompts(t); len(prompts) != 1 || !slices.Equal(textOf(prompts[0]), []string{"say pong again"}) {
		t.Fatalf("the new agent was prompted %v, want the launch's task", prompts)
	}
	all := deliveries(t, e, spare)
	if len(all) != 2 {
		t.Fatalf("got %d deliveries, want the refused and replacement packs", len(all))
	}
	if all[0].File != store.KnowledgeFileSuperseded || !strings.Contains(all[0].FileError, "session/new") || all[1].File != store.KnowledgeFileWritten {
		t.Fatalf("first delivery = %q (%q), replacement = %q; want session/new refusal then success", all[0].File, all[0].FileError, all[1].File)
	}
}

// A waiting agent that dies after the claim's open found it, and before the
// open asks it for the conversation, is started again in the spare's sandbox
// like one that refuses, and the new one gets the task.
func TestAClaimWhoseWaitingAgentDiesUnderItStartsTheAgentAgain(t *testing.T) {
	t.Parallel()
	hook := &atomic.Pointer[func(domain.RunID)]{}
	e, rt := newSpareEnv(t, func(cfg *Config) {
		cfg.Store = onGetRun{Unscoped: cfg.Store.(storetest.Unscoped), hook: hook}
	})
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	cid, agents := e.cid(t, spare), rt.all()
	waiting := agents[len(agents)-1]
	if waiting.identity.ContainerID != cid {
		t.Fatalf("the last agent started in %s, want the spare's sandbox %s", waiting.identity.ContainerID, cid)
	}
	d := e.sched.acp
	// openAgent loads the command after taking the waiting session and
	// before asking it to open the conversation.
	stop := func(id domain.RunID) {
		if id != spare || !strings.Contains(string(debug.Stack()), ").openAgent(") || hook.Swap(nil) == nil {
			return
		}
		waiting.exitCode.Store(137)
		_, _ = waiting.Stop(context.Background(), 0)
		waitFor(t, "the waiting agent to exit", func() bool {
			d.mu.Lock()
			defer d.mu.Unlock()
			return d.runs[spare] == nil || d.runs[spare].session == nil
		})
	}
	hook.Store(&stop)
	if claimed := e.launchClaude(t, "say pong again", domain.LaunchOptions{}); claimed.ID != spare {
		t.Fatalf("the second launch made %s, want the spare %s", claimed.ID, spare)
	}
	waitItems(t, e.sched, spare, "the task's turn", turnEnded("end_turn", 1))
	execs := rt.all()
	if len(execs) != len(agents)+1 || execs[len(agents)].identity.ContainerID != cid {
		t.Fatalf("the claim started %d agents, want one more in the spare's sandbox", len(execs)-len(agents))
	}
	if prompts := execs[len(agents)].wire.prompts(t); len(prompts) != 1 || !slices.Equal(textOf(prompts[0]), []string{"say pong again"}) {
		t.Fatalf("the new agent was prompted %v, want the launch's task", prompts)
	}
}
