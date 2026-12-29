package scheduler

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// unwindEnv is an Enhanced Claude Code session with a turn for each message.
func unwindEnv(t *testing.T, messages ...string) (*testEnv, *acpRuntime, domain.RunID) {
	t.Helper()
	e, rt := newACPEnv(t)
	installInHome(t, e, "claude-agent-acp")
	return e, rt, e.converse(t, "claude", messages...)
}

// converse launches an Enhanced session of agent with a turn for each message.
func (e *testEnv) converse(t *testing.T, agent string, messages ...string) domain.RunID {
	t.Helper()
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, messages[0], agent, domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, run.ID)
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	for i, m := range messages[1:] {
		e.say(t, run.ID, m, i+2)
	}
	return run.ID
}

// say sends text and waits for the log's nth finished turn.
func (e *testEnv) say(t *testing.T, run domain.RunID, text string, nth int) {
	t.Helper()
	if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: text}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run, "the turn of "+text, turnEnded("end_turn", nth))
}

func (e *testEnv) seqOf(t *testing.T, run domain.RunID, match func(acphost.Item) bool) int64 {
	t.Helper()
	page, err := e.sched.ACPHistory(run, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range slices.Backward(page.Items) {
		if match(it) {
			return it.Seq
		}
	}
	t.Fatal("no such item")
	return 0
}

func prompted(text string) func(acphost.Item) bool {
	return func(it acphost.Item) bool {
		return it.Message != nil && it.Message.Role == "user" && it.Message.Text == text
	}
}

func isUnwind(it acphost.Item) bool { return it.Kind == acphost.KindUnwind }

func lastExec(rt *acpRuntime) *acpExec { all := rt.all(); return all[len(all)-1] }

// The agent goes on in a copy of its conversation that ends before the
// message, its old process gone, and the undo puts the original back.
func TestUnwindGoesOnInACopyAndUndoes(t *testing.T) {
	t.Parallel()
	e, rt, run := unwindEnv(t, "say pong", "second", "third")
	original := e.sched.acp.session(run).SessionID()
	first := lastExec(rt)
	sub := e.subscribe(t)
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, prompted("second")), false, false, admitNow); err != nil {
		t.Fatal(err)
	}
	if !first.exited() {
		t.Fatal("the unwound agent still runs")
	}
	fork := e.sched.acp.session(run).SessionID()
	if !strings.HasPrefix(fork, "fork-") || !slices.Contains(lastExec(rt).agent.Methods(), acp.AgentMethodSessionResume) {
		t.Fatalf("the session is on %q after %v, want a resumed copy", fork, lastExec(rt).agent.Methods())
	}
	if row, err := e.db.GetRun(t.Context(), run); err != nil || row.HarnessSessionID != fork {
		t.Fatalf("the session records %q, %v, want %s", row.HarnessSessionID, err, fork)
	}
	if note := agentNote(t, sub, run, "unwound the conversation"); !strings.Contains(note, "by 2 messages") {
		t.Fatalf("the timeline says %q", note)
	}
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, isUnwind), true, false, admitNow); err != nil {
		t.Fatal(err)
	}
	if got := e.sched.acp.session(run).SessionID(); got != original {
		t.Fatalf("after the undo the session is on %q, want %s", got, original)
	}
	e.say(t, run, "fourth", 4)
	if sent := textOf(lastExec(rt).wire.prompts(t)[0]); !slices.Equal(sent, []string{"fourth"}) {
		t.Fatalf("the first message after the undo is %q, want it alone", sent)
	}
}

// Unwound to its first message, the session has a new conversation that is
// told nothing of what was removed, and is not sent its task again.
func TestUnwindToTheFirstMessageStartsClean(t *testing.T) {
	t.Parallel()
	e, rt, run := unwindEnv(t, "say pong", "second")
	rt.fixture.SessionNew = json.RawMessage(`{"sessionId":"clean"}`)
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, prompted("say pong")), false, false, admitNow); err != nil {
		t.Fatal(err)
	}
	if got := e.sched.acp.session(run).SessionID(); got != "clean" {
		t.Fatalf("the session is on %q, want a new conversation", got)
	}
	if n := len(lastExec(rt).wire.prompts(t)); n != 0 {
		t.Fatalf("the new conversation was sent %d prompts, want none", n)
	}
	e.say(t, run, "start over", 3)
	if sent := textOf(lastExec(rt).wire.prompts(t)[0]); !slices.Equal(sent, []string{"start over"}) {
		t.Fatalf("the first prompt is %q, want the message with nothing of the removed ones", sent)
	}
}

// The clean conversation stays clean when the agent starts again before its
// first message.
func TestAnUnwindToTheFirstMessageStaysCleanAfterARestart(t *testing.T) {
	t.Parallel()
	e, rt, run := unwindEnv(t, "say pong")
	rt.fixture.SessionNew = json.RawMessage(`{"sessionId":"clean"}`)
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, prompted("say pong")), false, false, admitNow); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.acp.stopAdapter(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	e.sched.acp.connect(t.Context(), e.sched.runs[run], openRestore)
	e.say(t, run, "start over", 2)
	if sent := textOf(lastExec(rt).wire.prompts(t)[0]); !slices.Equal(sent, []string{"start over"}) {
		t.Fatalf("the first prompt is %q, want the message alone", sent)
	}
}

// The agent stored nothing for the clean conversation, so an undo that does
// not open must start one again, not restore it.
func TestAFailedUndoOfAnUnwindToTheFirstMessageKeepsTheAgentOpen(t *testing.T) {
	t.Parallel()
	e, rt, run := unwindEnv(t, "say pong")
	rt.fixture.SessionNew = json.RawMessage(`{"sessionId":"clean"}`)
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, prompted("say pong")), false, false, admitNow); err != nil {
		t.Fatal(err)
	}
	rt.fixture.LoseSessions = new(atomic.Bool)
	rt.fixture.LoseSessions.Store(true)
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, isUnwind), true, false, admitNow); err == nil {
		t.Fatal("the undo succeeded")
	}
	if e.sched.acp.session(run) == nil {
		t.Fatal("the session has no agent after the failed undo")
	}
}

func TestUndoOfAnUnwindToTheFirstMessage(t *testing.T) {
	t.Parallel()
	e, rt, run := unwindEnv(t, "say pong")
	original := e.sched.acp.session(run).SessionID()
	rt.fixture.SessionNew = json.RawMessage(`{"sessionId":"clean"}`)
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, prompted("say pong")), false, false, admitNow); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, isUnwind), true, false, admitNow); err != nil {
		t.Fatal(err)
	}
	if got := e.sched.acp.session(run).SessionID(); got != original {
		t.Fatalf("after the undo the session is on %q, want %s", got, original)
	}
}

// A copy the agent then does not open leaves the session on the conversation
// it had, with nothing removed.
func TestAnUnwindThatDoesNotOpenPutsTheConversationBack(t *testing.T) {
	t.Parallel()
	e, rt, run := unwindEnv(t, "say pong", "second")
	original := e.sched.acp.session(run).SessionID()
	sub := e.subscribe(t)
	rt.fixture.LoseSessions = new(atomic.Bool)
	var opens atomic.Int32
	rt.fixture.OnRequest = func(method string, _ json.RawMessage) {
		if method == acp.AgentMethodInitialize {
			rt.fixture.LoseSessions.Store(opens.Add(1) == 1)
		}
	}
	err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, prompted("second")), false, false, admitNow)
	if err == nil || !strings.Contains(err.Error(), "Session not found") {
		t.Fatalf("unwind = %v, want the agent's error", err)
	}
	agentNote(t, sub, run, "stopped the agent to unwind the conversation")
	if got := e.sched.acp.session(run).SessionID(); got != original {
		t.Fatalf("the session is on %q, want %s back", got, original)
	}
	e.seqOf(t, run, func(it acphost.Item) bool { return it.Unwind != nil && it.Unwind.Undo })
	if removed, err := e.sched.unwoundFrom(run); err != nil || removed.Prompt("second") {
		t.Fatalf("the message counts as removed: %+v, %v", removed, err)
	}
}

// An undo the agent then does not open leaves the message removed, and can be
// tried again.
func TestAnUndoThatDoesNotOpenKeepsTheUnwind(t *testing.T) {
	t.Parallel()
	e, rt, run := unwindEnv(t, "say pong", "second")
	original := e.sched.acp.session(run).SessionID()
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, prompted("second")), false, false, admitNow); err != nil {
		t.Fatal(err)
	}
	fork := e.sched.acp.session(run).SessionID()
	rt.fixture.LoseSessions = new(atomic.Bool)
	var opens atomic.Int32
	rt.fixture.OnRequest = func(method string, _ json.RawMessage) {
		if method == acp.AgentMethodInitialize {
			rt.fixture.LoseSessions.Store(opens.Add(1) == 1)
		}
	}
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, isUnwind), true, false, admitNow); err == nil {
		t.Fatal("the undo succeeded")
	}
	if got := e.sched.acp.session(run).SessionID(); got != fork {
		t.Fatalf("the session is on %q, want %s", got, fork)
	}
	if removed, err := e.sched.unwoundFrom(run); err != nil || !removed.Prompt("second") {
		t.Fatalf("the message does not count as removed: %+v, %v", removed, err)
	}
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, isUnwind), true, false, admitNow); err != nil {
		t.Fatal(err)
	}
	if got := e.sched.acp.session(run).SessionID(); got != original {
		t.Fatalf("after the second undo the session is on %q, want %s", got, original)
	}
	if removed, err := e.sched.unwoundFrom(run); err != nil || removed.Prompt("second") {
		t.Fatalf("the message still counts as removed: %+v, %v", removed, err)
	}
}

// A recorded unwind holds although the log went on before the agent opened
// its conversation.
func TestAnUnwindIsRecordedBeforeItsConversationOpens(t *testing.T) {
	t.Parallel()
	e, rt, run := unwindEnv(t, "say pong", "second")
	recorded := make(chan string, 1)
	var opens atomic.Int32
	rt.fixture.OnRequest = func(method string, _ json.RawMessage) {
		if method == acp.AgentMethodInitialize && opens.Add(1) == 1 {
			row, err := e.db.GetRun(t.Context(), run)
			if err != nil {
				t.Error(err)
			}
			recorded <- row.HarnessSessionID
		}
	}
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, prompted("second")), false, false, admitNow); err != nil {
		t.Fatal(err)
	}
	if got := <-recorded; !strings.HasPrefix(got, "fork-") {
		t.Fatalf("the session recorded %q while its agent started, want the copy", got)
	}
}

// A server that stopped between recording the unwind and opening its
// conversation opens it when it is back.
func TestARestartFinishesAnUnwind(t *testing.T) {
	t.Parallel()
	e, _, run := unwindEnv(t, "say pong", "second")
	from := e.seqOf(t, run, prompted("second")) - 1
	if err := e.sched.acp.stopAdapter(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if err := acphost.AppendUnwind(e.sched.cfg.PTY.ItemLogPath(run), false, acphost.Unwind{From: from, Messages: 1, Conversation: "fork-made", Previous: "original"}); err != nil {
		t.Fatal(err)
	}
	e.sched.acp.connect(t.Context(), e.sched.runs[run], openRestore)
	if got := e.sched.acp.session(run).SessionID(); got != "fork-made" {
		t.Fatalf("the session is on %q, want the unwind's copy", got)
	}
	if row, err := e.db.GetRun(t.Context(), run); err != nil || row.HarnessSessionID != "fork-made" {
		t.Fatalf("the session records %q, %v", row.HarnessSessionID, err)
	}
}

func TestUnwindRefusals(t *testing.T) {
	t.Parallel()
	e, rt, run := unwindEnv(t, "say pong", "second")
	seq := e.seqOf(t, run, prompted("second"))
	execs := len(rt.all())
	if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "wait"}, false, nil); err != nil {
		t.Fatal(err)
	}
	e.waitAgentWorking(t, run)
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, seq, false, false, admitNow); !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), "interrupt it first") {
		t.Fatalf("unwind mid-turn = %v", err)
	}
	if err := e.sched.ACPCancel(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run, "the interrupted turn", turnEnded("cancelled", 1))
	denied := errors.New("denied")
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, seq, false, false, func(func() error) error { return denied }); !errors.Is(err, denied) {
		t.Fatalf("unwind without admission = %v", err)
	}
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, seq+1000, false, false, admitNow); !errors.Is(err, acphost.ErrUnwind) {
		t.Fatalf("unwind to no message = %v", err)
	}
	if len(rt.all()) != execs || e.sched.Switching(run) != "" {
		t.Fatal("a refused unwind replaced the agent or left the session switching")
	}
	fake := e.launchACP(t, "say pong")
	if err := e.sched.Unwind(t.Context(), fake.ID, e.member.ID, 1, false, false, admitNow); !errors.Is(err, ErrNotUnwindable) {
		t.Fatalf("unwind of an agent without it = %v", err)
	}
}
