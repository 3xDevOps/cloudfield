package codexapp_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/codexapp"
	"github.com/3xDevOps/cloudfield/internal/codexapp/codexmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

type statusChange struct {
	thread string
	status codexapp.Status
}

func dial(t *testing.T, srv *codexmock.Server, session string) (*codexapp.Client, <-chan statusChange) {
	t.Helper()
	toServer, clientOut := io.Pipe()
	clientIn, fromServer := io.Pipe()
	go srv.Serve(toServer, fromServer)
	changes := make(chan statusChange, 16)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c, err := codexapp.Dial(ctx, clientIn, clientOut, codexapp.Config{
		Session:  session,
		OnStatus: func(thread string, status codexapp.Status) { changes <- statusChange{thread, status} },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(); _ = fromServer.Close() })
	return c, changes
}

func next(t *testing.T, changes <-chan statusChange) statusChange {
	t.Helper()
	select {
	case c := <-changes:
		return c
	case <-time.After(5 * time.Second):
		t.Fatal("no status change")
		return statusChange{}
	}
}

func TestClientClosesWhenAStatusIsNotHandled(t *testing.T) {
	srv := codexmock.New()
	toServer, clientOut := io.Pipe()
	clientIn, fromServer := io.Pipe()
	go func() {
		srv.Serve(toServer, fromServer)
		_ = fromServer.Close()
	}()
	c, err := codexapp.Dial(t.Context(), clientIn, clientOut, codexapp.Config{
		OnStatus: func(string, codexapp.Status) { panic("status not handled") },
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.StartThread("main", false, "")
	srv.SetStatus("main", "active")
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the client did not close")
	}
	if got := c.Thread(); got != "main" {
		t.Fatalf("Thread() = %q, want main", got)
	}
}

func TestClientReportsTheTerminalThreadOnly(t *testing.T) {
	srv := codexmock.New()
	c, changes := dial(t, srv, "")
	srv.StartThread("title", true, "")
	srv.StartThread("main", false, "")
	srv.StartThread("subagent", false, "main")
	srv.SetStatus("title", "active")
	srv.SetStatus("subagent", "active")
	srv.SetStatus("main", "active")
	srv.SetStatus("main", "active", "waitingOnUserInput")
	srv.SetStatus("main", "systemError")
	srv.SetStatus("main", "idle")
	for _, want := range []statusChange{{"main", codexapp.Working}, {"main", codexapp.Asking}, {"main", codexapp.Failed}, {"main", codexapp.Idle}} {
		if got := next(t, changes); got != want {
			t.Fatalf("status change = %+v, want %+v", got, want)
		}
	}
	if got := c.Thread(); got != "main" {
		t.Fatalf("Thread() = %q, want main", got)
	}
}

// A new thread in the terminal keeps the client on it while the old one goes
// idle and unloads.
func TestClientStaysOnTheTerminalsNewThread(t *testing.T) {
	srv := codexmock.New()
	c, changes := dial(t, srv, "")
	srv.StartThread("first", false, "")
	srv.SetStatus("first", "active")
	next(t, changes)
	srv.StartThread("second", false, "")
	srv.SetStatus("first", "idle")
	srv.SetStatus("second", "active")
	if got := next(t, changes); got != (statusChange{"second", codexapp.Working}) {
		t.Fatalf("status change = %+v, want the new thread working", got)
	}
	if got := c.Thread(); got != "second" {
		t.Fatalf("Thread() = %q, want second", got)
	}
}

// A terminal that resumes another conversation while idle moves the client
// to it, and back again to one it left and unloaded.
func TestClientFollowsAConversationTheTerminalResumes(t *testing.T) {
	srv := codexmock.New()
	c, changes := dial(t, srv, "")
	srv.StartThread("first", false, "")
	srv.SetStatus("first", "idle")
	next(t, changes)
	srv.LoadThread("saved", false, "", 0)
	srv.SetStatus("saved", "idle")
	srv.SetStatus("first", "notLoaded")
	if got := next(t, changes); got != (statusChange{"saved", codexapp.Idle}) {
		t.Fatalf("status change = %+v, want the resumed conversation", got)
	}
	srv.SetStatus("first", "idle")
	if got := next(t, changes); got != (statusChange{"first", codexapp.Idle}) {
		t.Fatalf("status change = %+v, want the conversation resumed again", got)
	}
	if got := c.Thread(); got != "first" {
		t.Fatalf("Thread() = %q, want first", got)
	}
}

// A terminal that resumes a session loads its thread without announcing it.
func TestClientFollowsAResumedThread(t *testing.T) {
	srv := codexmock.New()
	c, changes := dial(t, srv, "")
	srv.LoadThread("resumed", false, "", 0)
	srv.SetStatus("resumed", "idle")
	if got := next(t, changes); got != (statusChange{"resumed", codexapp.Idle}) {
		t.Fatalf("status change = %+v", got)
	}
	if got := c.Thread(); got != "resumed" {
		t.Fatalf("Thread() = %q, want resumed", got)
	}
}

func TestDialFindsTheLoadedTerminalThread(t *testing.T) {
	for _, tc := range []struct{ session, want string }{{"", "newer"}, {"older", "older"}} {
		srv := codexmock.New()
		srv.LoadThread("title", true, "", 9)
		srv.LoadThread("older", false, "", 1)
		srv.LoadThread("newer", false, "", 2)
		c, _ := dial(t, srv, tc.session)
		if got := c.Thread(); got != tc.want {
			t.Errorf("session %q: Thread() = %q, want %q", tc.session, got, tc.want)
		}
	}
}

func TestSendStartsATurnOrSteersTheRunningOne(t *testing.T) {
	srv := codexmock.New()
	c, _ := dial(t, srv, "")
	ctx := t.Context()
	if err := c.Send(ctx, "before any thread"); err == nil {
		t.Fatal("Send before the terminal opened a thread succeeded")
	}
	srv.StartThread("main", false, "")
	waitThread(t, c)
	for _, text := range []string{"first", "mid-turn"} {
		if err := c.Send(ctx, text); err != nil {
			t.Fatalf("Send(%q): %v", text, err)
		}
	}
	srv.EndTurn("main", "completed")
	if err := c.Send(ctx, "next"); err != nil {
		t.Fatal(err)
	}
	if got := texts(t, srv.Requests("turn/start")); !slices.Equal(got, []string{"first", "next"}) {
		t.Fatalf("turn/start inputs = %q", got)
	}
	steers := srv.Requests("turn/steer")
	if got := texts(t, steers); !slices.Equal(got, []string{"mid-turn"}) {
		t.Fatalf("turn/steer inputs = %q", got)
	}
	var steer struct {
		ExpectedTurnID string `json:"expectedTurnId"`
	}
	if err := json.Unmarshal(steers[0], &steer); err != nil || steer.ExpectedTurnID != "turn-1" {
		t.Fatalf("steer = %s, want expectedTurnId turn-1", steers[0])
	}
}

// The last message is a completed turn's last agent message: a turn cut off
// with Esc has none and reads as interrupted, and a list the app-server
// refuses is an error. It is read from the thread asked for, whichever one
// the terminal shows.
func TestLastMessageNeedsACompletedTurn(t *testing.T) {
	srv := codexmock.New()
	c, _ := dial(t, srv, "")
	srv.StartThread("main", false, "")
	waitThread(t, c)
	ctx := t.Context()
	if got, _, err := c.LastMessage(ctx, "main"); err == nil {
		t.Fatalf("last message before any turn = %q, want the app-server's refusal", got)
	}
	for _, tc := range []struct {
		status, want string
		interrupted  bool
	}{{"interrupted", "", true}, {"completed", "done", false}} {
		if err := c.Send(ctx, "go"); err != nil {
			t.Fatal(err)
		}
		srv.EndTurn("main", tc.status, "looking", "done")
		if got, interrupted, err := c.LastMessage(ctx, "main"); err != nil || got != tc.want || interrupted != tc.interrupted {
			t.Fatalf("last message of a turn that %s = %q, interrupted %v, %v; want %q, %v", tc.status, got, interrupted, err, tc.want, tc.interrupted)
		}
	}
	srv.StartThread("second", false, "")
	for deadline := time.Now().Add(5 * time.Second); c.Thread() != "second"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the client never followed the terminal's new thread")
		}
	}
	if got, _, err := c.LastMessage(ctx, "main"); err != nil || got != "done" {
		t.Fatalf("last message of the thread the terminal left = %q, %v; want done", got, err)
	}
}

// A turn that ends between the turn lookup and the steer takes the text as
// a new turn.
func TestSendStartsATurnWhenTheSteerMisses(t *testing.T) {
	srv := codexmock.New()
	c, _ := dial(t, srv, "")
	srv.StartThread("main", false, "")
	waitThread(t, c)
	if err := c.Send(t.Context(), "first"); err != nil {
		t.Fatal(err)
	}
	srv.FailSteers()
	if err := c.Send(t.Context(), "late"); err != nil {
		t.Fatal(err)
	}
	if got := texts(t, srv.Requests("turn/start")); !slices.Equal(got, []string{"first", "late"}) {
		t.Fatalf("turn/start inputs = %q", got)
	}
}

func TestSteerOnlyDropsIdleAndLateOverlaps(t *testing.T) {
	srv := codexmock.New()
	c, _ := dial(t, srv, "")
	srv.StartThread("main", false, "")
	waitThread(t, c)
	if err := c.SteerOnly(t.Context(), "idle"); err == nil {
		t.Fatal("accepted an overlap without a turn")
	}
	if err := c.Send(t.Context(), "first"); err != nil {
		t.Fatal(err)
	}
	srv.FailSteers()
	if err := c.SteerOnly(t.Context(), "late"); err == nil {
		t.Fatal("reported a missed steer as delivered")
	}
	if got := texts(t, srv.Requests("turn/start")); !slices.Equal(got, []string{"first"}) {
		t.Fatalf("overlap started a turn: %q", got)
	}
}

func TestInterruptStopsTheRunningTurn(t *testing.T) {
	srv := codexmock.New()
	c, changes := dial(t, srv, "")
	srv.StartThread("main", false, "")
	waitThread(t, c)
	if err := interrupt(t, c); err != nil {
		t.Fatalf("Interrupt with no turn running: %v", err)
	}
	if got := srv.Requests("turn/interrupt"); len(got) != 0 {
		t.Fatalf("turn/interrupt with no turn running = %s", got)
	}
	if err := c.Send(t.Context(), "first"); err != nil {
		t.Fatal(err)
	}
	if got := next(t, changes); got != (statusChange{"main", codexapp.Working}) {
		t.Fatalf("status change = %+v, want the turn working", got)
	}
	if err := interrupt(t, c); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	if got := next(t, changes); got != (statusChange{"main", codexapp.Idle}) {
		t.Fatalf("status change = %+v, want the thread idle", got)
	}
	interrupts := srv.Requests("turn/interrupt")
	if len(interrupts) != 1 || string(interrupts[0]) != `{"threadId":"main","turnId":"turn-1"}` {
		t.Fatalf("turn/interrupt = %s, want one for turn-1 of main", interrupts)
	}
}

func TestInterruptThatCannotFindTheRunningTurnShowsTheAppServersError(t *testing.T) {
	srv := codexmock.New()
	c, changes := dial(t, srv, "")
	srv.StartThread("main", false, "")
	srv.SetStatus("main", "active")
	next(t, changes)
	err := interrupt(t, c)
	if err == nil || !strings.Contains(err.Error(), "thread main is not materialized yet") {
		t.Fatalf("Interrupt of a working thread whose turns cannot be listed = %v, want the app-server's error", err)
	}
}

func TestInterruptOfATurnThatEndedFirstIsNotAFailure(t *testing.T) {
	srv := codexmock.New()
	c, changes := dial(t, srv, "")
	srv.StartThread("main", false, "")
	waitThread(t, c)
	if err := c.Send(t.Context(), "first"); err != nil {
		t.Fatal(err)
	}
	next(t, changes)
	srv.LateInterrupts()
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	stopped, err := c.Interrupt(ctx)
	if err != nil || ctx.Err() != nil {
		t.Fatalf("Interrupt of a turn that ended first = %v, context %v; want it back before the answer", err, ctx.Err())
	}
	if err = stopped(); err != nil {
		t.Fatalf("the answer to an interrupt of a turn that ended first: %v", err)
	}
	if len(srv.Requests("turn/interrupt")) != 1 || c.Busy() {
		t.Fatalf("turn/interrupt requests = %s, busy = %v; want one unanswered and the thread idle", srv.Requests("turn/interrupt"), c.Busy())
	}
}

func interrupt(t *testing.T, c *codexapp.Client) error {
	t.Helper()
	stopped, err := c.Interrupt(t.Context())
	if err != nil {
		return err
	}
	return stopped()
}

func waitThread(t *testing.T, c *codexapp.Client) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for c.Thread() == "" {
		if time.Now().After(deadline) {
			t.Fatal("the client never followed the started thread")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func texts(t *testing.T, params []json.RawMessage) []string {
	t.Helper()
	var out []string
	for _, raw := range params {
		var p struct {
			Input []struct {
				Text string `json:"text"`
			} `json:"input"`
		}
		if err := json.Unmarshal(raw, &p); err != nil || len(p.Input) != 1 {
			t.Fatalf("params = %s", raw)
		}
		out = append(out, p.Input[0].Text)
	}
	return out
}

// A message reaches only the one main conversation loaded in the app-server:
// with none, or two, it is refused before anything is written, whichever
// one the client follows or the run recorded.
func TestSendNeedsExactlyOneMainConversation(t *testing.T) {
	srv := codexmock.New()
	c, _ := dial(t, srv, "main")
	ctx := t.Context()
	sent := func() int { return len(srv.Requests("turn/start")) + len(srv.Requests("turn/steer")) }
	if err := c.Send(ctx, "before any thread"); !errors.Is(err, codexapp.ErrNoConversation) || !errors.Is(err, domain.ErrPromptNotSent) {
		t.Fatalf("Send with no conversation = %v, want ErrNoConversation, not sent", err)
	}
	srv.StartThread("main", false, "")
	srv.StartThread("title", true, "")
	srv.StartThread("subagent", false, "main")
	waitThread(t, c)
	if err := c.Send(ctx, "first"); err != nil {
		t.Fatalf("Send to the one main conversation: %v", err)
	}
	srv.EndTurn("main", "completed")
	srv.LoadThread("other", false, "", 9)
	for _, send := range []func(context.Context, string) error{c.Send, c.StartTurn} {
		if err := send(ctx, "which one"); !errors.Is(err, codexapp.ErrNoConversation) {
			t.Fatalf("Send with two main conversations loaded = %v, want ErrNoConversation", err)
		}
	}
	if got := sent(); got != 1 {
		t.Fatalf("%d turns reached the app-server, want only the first", got)
	}
	srv.SetStatus("other", "notLoaded")
	if err := c.Send(ctx, "again"); err != nil {
		t.Fatalf("Send once the other conversation unloaded: %v", err)
	}
	var start struct {
		ThreadID string `json:"threadId"`
	}
	starts := srv.Requests("turn/start")
	if len(starts) != 2 || json.Unmarshal(starts[1], &start) != nil || start.ThreadID != "main" {
		t.Fatalf("turn/start = %s, want the last on main", starts)
	}
}

// A main conversation is any loaded thread that is not ephemeral, a
// subagent's or an attached side chat, whatever its status: one whose last
// turn failed is still the one, and the others never count as a second.
func TestTheMainConversationIsCountedByKindNotStatus(t *testing.T) {
	srv := codexmock.New()
	c, _ := dial(t, srv, "")
	srv.StartThread("main", false, "")
	for id, field := range map[string]string{"side": "attachedToThreadId", "nickname": "agentNickname", "role": "agentRole"} {
		srv.LoadThread(id, false, "", 0)
		srv.SetField(id, field, "main")
	}
	srv.LoadThread("spawned", false, "", 0)
	srv.SetField("spawned", "source", map[string]any{"subAgent": map[string]any{"thread_spawn": map[string]any{}}})
	srv.SetStatus("main", "systemError")
	waitThread(t, c)
	if err := c.Send(t.Context(), "try again"); err != nil {
		t.Fatalf("Send to the one main conversation beside subagents and a side chat: %v", err)
	}
	srv.EndTurn("main", "completed")
	srv.LoadThread("other", false, "", 0)
	if err := c.Send(t.Context(), "which one"); !errors.Is(err, codexapp.ErrNoConversation) {
		t.Fatalf("Send with two main conversations loaded = %v, want ErrNoConversation", err)
	}
}

// A refusal after a failed read says only the error's code, never Codex's
// message or data, which can name paths and people.
func TestARefusalShowsOnlyTheCodeOfCodexsError(t *testing.T) {
	srv := codexmock.New()
	c, _ := dial(t, srv, "")
	srv.StartThread("main", false, "")
	waitThread(t, c)
	srv.FailReads(map[string]any{"code": -32001, "message": "failed to read thread: /home/alice/.codex/sessions/rollout.jsonl", "data": map[string]any{"member": "alice"}})
	err := c.Send(t.Context(), "hello")
	if want := codexapp.ErrNoConversation.Error() + ": Codex answered error -32001"; err == nil || err.Error() != want || !errors.Is(err, codexapp.ErrNoConversation) {
		t.Fatalf("Send after a failed read = %v, want %q", err, want)
	}
}

// A turn Codex refuses was not sent, and the refusal names only its code,
// not Codex's message with the thread.
func TestATurnCodexRefusesIsNotSentAndNamesOnlyItsCode(t *testing.T) {
	srv := codexmock.New()
	c, _ := dial(t, srv, "")
	srv.StartThread("main", false, "")
	waitThread(t, c)
	srv.FailStarts()
	err := c.Send(t.Context(), "hello")
	if want := codexapp.ErrNoConversation.Error() + ": Codex answered error -32600"; err == nil || err.Error() != want || !errors.Is(err, domain.ErrPromptNotSent) {
		t.Fatalf("Send of a turn Codex refuses = %v, want %q", err, want)
	}
}

// A steer whose answer the closing connection loses may have reached Codex,
// so it does not read as not sent.
func TestASteerCutOffByTheConnectionIsNotNotSent(t *testing.T) {
	srv := codexmock.New()
	toServer, clientOut := io.Pipe()
	clientIn, fromServer := io.Pipe()
	go srv.Serve(toServer, fromServer)
	c, err := codexapp.Dial(t.Context(), clientIn, clientOut, codexapp.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	srv.StartThread("main", false, "")
	waitThread(t, c)
	if err = c.Send(t.Context(), "first"); err != nil {
		t.Fatal(err)
	}
	srv.SilentSteers()
	sent := make(chan error, 1)
	go func() { sent <- c.Send(t.Context(), "mid-turn") }()
	for deadline := time.Now().Add(5 * time.Second); len(srv.Requests("turn/steer")) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the steer never reached the app-server")
		}
	}
	_ = fromServer.Close()
	if err = <-sent; err == nil || errors.Is(err, domain.ErrPromptNotSent) {
		t.Fatalf("Send whose steer lost its answer = %v, want an error that is not ErrPromptNotSent", err)
	}
}

// A frozen app-server holds a send up for one bound, also for a caller
// that sets none, and nothing is sent.
func TestSendToAFrozenAppServerTimesOutNotSent(t *testing.T) {
	codexapp.ShortSendTimeout(t, 200*time.Millisecond)
	srv := codexmock.New()
	c, _ := dial(t, srv, "")
	srv.StartThread("main", false, "")
	waitThread(t, c)
	srv.SilentLists(0)
	sent := make(chan error, 1)
	go func() { sent <- c.Send(context.Background(), "hello") }()
	select {
	case err := <-sent:
		if want := codexapp.ErrNoConversation.Error() + ": timed out"; err == nil || err.Error() != want {
			t.Fatalf("Send to a frozen app-server = %v, want %q", err, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Send to a frozen app-server never returned")
	}
}

// A caller that left before the turn is sent has had nothing sent, and the
// error says so: the message is then stored not sent, not uncertain.
func TestSendForACallerThatLeftSendsNothingAndIsNotSent(t *testing.T) {
	srv := codexmock.New()
	c, _ := dial(t, srv, "")
	srv.StartThread("main", false, "")
	waitThread(t, c)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := c.Send(ctx, "too late")
	if !errors.Is(err, domain.ErrPromptNotSent) || !errors.Is(err, context.Canceled) {
		t.Fatalf("Send for a caller that left = %v, want the prompt not sent with the cause", err)
	}
	if got := len(srv.Requests("turn/start")) + len(srv.Requests("turn/steer")); got != 0 {
		t.Fatalf("%d turns reached the app-server, want none", got)
	}
}
