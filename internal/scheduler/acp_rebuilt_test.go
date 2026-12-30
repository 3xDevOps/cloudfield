package scheduler

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// carryOn sends run's agent a message and returns the texts of the prompt
// the newest agent process got for it.
func carryOn(t *testing.T, e *testEnv, rt *acpRuntime, run domain.RunID) []string {
	t.Helper()
	if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "carry on"}, false, nil); err != nil {
		t.Fatal(err)
	}
	execs := rt.all()
	agent := execs[len(execs)-1]
	waitFor(t, "the message at the agent", func() bool { return len(agent.wire.prompts(t)) > 0 })
	prompts := agent.wire.prompts(t)
	return textOf(prompts[len(prompts)-1])
}

// startBuilt starts run's driver as the build of a new sandbox does.
func startBuilt(t *testing.T, e *testEnv, run domain.RunID, reopened gitengine.Reopened) {
	t.Helper()
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	cid := entry.containerID
	e.sched.mu.Unlock()
	att, err := e.sched.cfg.Runtime.Attach(t.Context(), cid)
	if err != nil {
		t.Fatal(err)
	}
	setIntent := func(intent *startIntent) {
		e.sched.mu.Lock()
		entry.starting = intent
		e.sched.mu.Unlock()
	}
	setIntent(&startIntent{Reopened: reopened})
	defer setIntent(nil)
	if err = e.sched.acp.Start(t.Context(), entry, att); err != nil {
		t.Fatalf("start the driver in the built sandbox: %v", err)
	}
}

// The agent of a sandbox built for a session that had one before restores
// the conversation the session records, and hears of the new sandbox once,
// with the next message it takes.
func TestABuiltSandboxRestoresTheConversationAndTellsTheAgentOnce(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, hostMemoryAvailable(16<<30))
	run, conversation := e.launchTalked(t)
	startBuilt(t, e, run, gitengine.Reopened{{Key: run, How: gitengine.ReopenAtTip, At: "0123456789abcdef", Published: "0123456789abcdef"}})
	if sess := e.sched.acp.session(run); sess == nil || sess.SessionID() != conversation || startedAnew(rt) != 1 {
		t.Fatalf("the built sandbox's agent was asked for %d new conversations, want %s restored", startedAnew(rt), conversation)
	}
	waitItems(t, e.sched, run, "the new sandbox in the transcript", hasNotice("New sandbox"))
	sent := carryOn(t, e, rt, run)
	if len(sent) != 2 || sent[0] != "carry on" || !strings.Contains(sent[1], "new sandbox") || !strings.Contains(sent[1], "at 0123456789ab.") || !strings.Contains(sent[1], "The conversation was restored.") {
		t.Fatalf("the first prompt in the built sandbox is %q, want the message, then the line about the new sandbox", sent)
	}
	if again := carryOn(t, e, rt, run); len(again) != 1 {
		t.Fatalf("the next prompt is %q, want the message alone", again)
	}
}

// An Isolated session's agent kept its conversation in a copy of the home
// that went with the sandbox: the one built next starts a new conversation
// by itself, told of the new sandbox and of what the earlier one did.
func TestABuiltIsolatedSandboxStartsANewConversationWithABrief(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, hostMemoryAvailable(16<<30), func(cfg *Config) { cfg.Egress = fakeEgress{} })
	launched, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{Permission: domain.PermissionIsolated})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	run := launched.ID
	e.opened(t, run)
	waitItems(t, e.sched, run, "the task's turn", turnEnded("end_turn", 1))
	conversation := e.sched.acp.session(run).SessionID()
	sub := e.subscribe(t)
	rt.fixture.SessionNew = json.RawMessage(`{"sessionId":"second"}`)
	startBuilt(t, e, run, gitengine.Reopened{{Key: run, How: gitengine.ReopenReused}})
	if sess := e.sched.acp.session(run); sess == nil || sess.SessionID() != "second" {
		t.Fatal("the built sandbox's agent holds no new conversation")
	}
	if note := agentNote(t, sub, run, conversation); !strings.Contains(note, "went with its sandbox") {
		t.Fatalf("the timeline says %q, want the conversation that went with the sandbox", note)
	}
	if state := e.sched.Sleep(run); state.ConversationError != "" {
		t.Fatalf("the session waits for a person with %q, want none", state.ConversationError)
	}
	sent := carryOn(t, e, rt, run)
	if len(sent) != 2 || !strings.Contains(sent[1], "new sandbox") || strings.Contains(sent[1], "was restored") || !strings.Contains(sent[1], "already worked on:\n    say pong") {
		t.Fatalf("the first prompt in the built sandbox is %q, want the message, then the new sandbox and the brief", sent)
	}
}

func TestRedeliveredMessagesCarryTheNewSandboxLineOnce(t *testing.T) {
	e, rt := newACPEnv(t, hostMemoryAvailable(16<<30))
	run, _ := e.launchTalked(t)
	var messages []*store.RoomMessage
	for _, body := range []string{"check the branch", "then check the tests"} {
		msg := &store.RoomMessage{WorkspaceID: e.ws.ID, RunID: run, ActorID: e.member.ID, Kind: store.RoomMessageSteerRequest, Body: body, IdempotencyKey: body}
		if _, err := e.db.CreateClaimedRoomMessage(t.Context(), msg); err != nil {
			t.Fatal(err)
		}
		if ok, err := e.db.MarkRoomMessageWaiting(t.Context(), msg.ID, time.Now(), store.CauseSandbox); err != nil || !ok {
			t.Fatalf("mark waiting = %t, %v", ok, err)
		}
		messages = append(messages, msg)
	}
	row, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	line := e.sched.newSandboxLine(row, gitengine.Reopened{{Key: run, How: gitengine.ReopenAtTip, At: "0123456789abcdef", Published: "0123456789abcdef"}}, true)
	if err := e.sched.acp.session(run).Notice("info", "New sandbox", strings.TrimPrefix(line, fromCloudfield)); err != nil {
		t.Fatal(err)
	}
	// The previous server logged the first prompt before its keeper saw it.
	log := e.sched.acp.session(run).Log()
	for _, item := range []acphost.Item{{Kind: acphost.KindTurnStart, Turn: 2}, {Kind: acphost.KindMessage, Turn: 2, Message: &acphost.Message{Role: "user", Text: messages[0].Body, PromptTag: messages[0].ID, Complete: true}}} {
		if err := log.Append(&item); err != nil {
			t.Fatal(err)
		}
	}
	s := e.restartACP(t)
	startRoom(t, e, s, run)
	for _, msg := range messages {
		roomDelivered(t, e, rt, msg.ID, msg.Body)
	}
	if got := agentsGot(rt, "at 0123456789ab."); got != 1 {
		t.Fatalf("sandbox line sent %d times, want once", got)
	}
}

func TestPendingSandboxLineStopsAtMissingMessage(t *testing.T) {
	const notice = `{"seq":1,"kind":"notice","notice":{"title":"New sandbox","description":"This session now runs in a new sandbox."}}`
	for name, record := range map[string]string{
		"absent": `{"seq":2,"kind":"message"}`,
		"null":   `{"seq":2,"kind":"message","message":null}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "run.items.jsonl")
			if err := os.WriteFile(path, []byte(notice+"\n"+record+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			log, err := acphost.OpenLogReadOnly(path)
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			if line, err := pendingSandboxLine(log, false, nil); err != nil || line != "" {
				t.Fatalf("pending sandbox line = %q, %v; want no line", line, err)
			}
		})
	}
}
