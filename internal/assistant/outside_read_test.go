package assistant

import (
	"context"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// testRead is a read only accessTiers lists, for the tests.
const testRead = "test.read"

// newAccessWorld is a cardWorld whose server has assistant-access on, and
// whose tool socket serves testRead.
func newAccessWorld(t *testing.T) *cardWorld {
	t.Helper()
	t.Cleanup(tools.AccessMethodForTest(testRead, false, secretscreen.Shape{Fields: []string{"title"}}))
	w := newCardWorld(t)
	w.access = true
	w.restart()
	return w
}

// passes calls method on the tool socket and reports whether it reached
// the server without a card; a card that shows instead is declined.
func (w *cardWorld) passes(method string, params any) bool {
	w.t.Helper()
	for _, id := range pendingIDs(w) {
		if err := w.svc.Confirm(w.t.Context(), w.member, id, false); err != nil {
			w.t.Fatal(err)
		}
	}
	before, ran := len(pendingIDs(w)), w.caller.count(method)
	ctx, cancel := context.WithCancel(w.t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- coordtransport.Call(ctx, w.sock, method, params, nil) }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		select {
		case <-done:
			return w.caller.count(method) > ran
		default:
		}
		if len(pendingIDs(w)) > before {
			return false
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("%s neither ran nor raised a card", method)
		}
	}
}

func (w *cardWorld) read() {
	w.t.Helper()
	if err := coordtransport.Call(w.t.Context(), w.sock, testRead, struct{}{}, nil); err != nil {
		w.t.Fatalf("%s = %v", testRead, err)
	}
}

func (w *cardWorld) autoApprove() {
	w.t.Helper()
	on := true
	if _, err := w.svc.setSettings(w.t.Context(), w.member, protocol.AssistantSettingsParams{AutoApprove: &on}); err != nil {
		w.t.Fatal(err)
	}
}

var run1 = protocol.RunIDParams{RunID: "run-1"}

// count counts the calls of method.
func (c *countingCaller) count(method string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for call, times := range c.runs {
		if strings.HasPrefix(call, method+" ") {
			n += times
		}
	}
	return n
}

// TestOutsideReadStopsAutoApprovalForTheConversation: after a read behind
// assistant-access passes, neither auto-approval nor an approval rule
// passes a call in that conversation; each shows its card.
func TestOutsideReadStopsAutoApprovalForTheConversation(t *testing.T) {
	w := newAccessWorld(t)
	w.autoApprove()
	if !w.passes(protocol.MethodRunKill, run1) {
		t.Fatal("run.kill before any read raised a card, want it auto-approved")
	}
	w.read()
	if w.passes(protocol.MethodRunKill, run1) {
		t.Fatal("run.kill after a read passed without a card")
	}
	off := false
	if _, err := w.svc.setSettings(t.Context(), w.member, protocol.AssistantSettingsParams{AutoApprove: &off}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.AddAssistantRule(t.Context(), w.member, store.AssistantRuleKey{Method: protocol.MethodRunKill, WorkspaceID: "ws-1"}, "w", "s"); err != nil {
		t.Fatal(err)
	}
	if w.passes(protocol.MethodRunKill, run1) {
		t.Fatal("run.kill after a read passed by its approval rule")
	}
}

// TestOutsideReadRaisesReversibleCallsToACard: after a read, a pause,
// which runs at once before any read, shows its card.
func TestOutsideReadRaisesReversibleCallsToACard(t *testing.T) {
	w := newAccessWorld(t)
	if !w.passes(protocol.MethodRunPause, run1) {
		t.Fatal("run.pause before any read raised a card")
	}
	w.read()
	if w.passes(protocol.MethodRunPause, run1) {
		t.Fatal("run.pause after a read passed without a card")
	}
	cards := pendingCards(t, w.svc, w.m())
	if got := cards[len(cards)-1].Summary; got != `Pause session run-1 ("Fix login")` {
		t.Fatalf("pause card = %q", got)
	}
}

// TestConversationFromBeforeARestartCountsAsMarked: a conversation that
// had a turn before the server started is marked, read or not.
func TestConversationFromBeforeARestartCountsAsMarked(t *testing.T) {
	w := newAccessWorld(t)
	if err := w.db.PutAssistantSession(t.Context(), &store.AssistantSession{MemberID: w.member, Agent: "claude", HarnessSessionID: "harness-1"}); err != nil {
		t.Fatal(err)
	}
	w.restart()
	if w.passes(protocol.MethodRunPause, run1) {
		t.Fatal("run.pause in a conversation from before the restart passed without a card")
	}
}

// TestANewConversationIsUnmarked: a new conversation clears the mark.
func TestANewConversationIsUnmarked(t *testing.T) {
	w := newAccessWorld(t)
	w.read()
	if w.passes(protocol.MethodRunPause, run1) {
		t.Fatal("run.pause after a read passed without a card")
	}
	if _, err := w.svc.Reset(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	inTurn(w.m())
	if !w.passes(protocol.MethodRunPause, run1) {
		t.Fatal("run.pause in a new conversation raised a card")
	}
}

// TestAReadFinishingAfterAResetLeavesTheNewConversationUnmarked: a read a
// conversation admitted marks that conversation only, even when it
// finishes after a reset started the next.
func TestAReadFinishingAfterAResetLeavesTheNewConversationUnmarked(t *testing.T) {
	w := newAccessWorld(t)
	entered, release := make(chan struct{}), make(chan struct{})
	w.caller.mu.Lock()
	w.caller.entered, w.caller.release = entered, release
	w.caller.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- coordtransport.Call(t.Context(), w.sock, testRead, struct{}{}, nil) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the read did not reach the server")
	}
	if _, err := w.svc.Reset(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	inTurn(w.m())
	close(release)
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	if !w.passes(protocol.MethodRunPause, run1) {
		t.Fatal("run.pause in the new conversation raised a card after the old conversation's read finished")
	}
}

// TestOutsideReadRuleChangesNothingWhileAccessIsOff: with assistant-access
// off, a conversation from before a restart is not marked: auto-approval
// and reversible calls pass as they did.
func TestOutsideReadRuleChangesNothingWhileAccessIsOff(t *testing.T) {
	t.Cleanup(tools.AccessMethodForTest(testRead, false, secretscreen.Shape{Fields: []string{"title"}}))
	w := newCardWorld(t)
	if err := w.db.PutAssistantSession(t.Context(), &store.AssistantSession{MemberID: w.member, Agent: "claude", HarnessSessionID: "harness-1"}); err != nil {
		t.Fatal(err)
	}
	w.restart()
	w.autoApprove()
	if !w.passes(protocol.MethodRunPause, run1) || !w.passes(protocol.MethodRunKill, run1) {
		t.Fatal("with access off, a call in a conversation from before the restart raised a card")
	}
	if err := coordtransport.Call(t.Context(), w.sock, testRead, struct{}{}, nil); err == nil || !strings.Contains(err.Error(), "method not found") {
		t.Fatalf("%s with access off = %v, want method not found", testRead, err)
	}
}

// TestAResetRightAfterAReadWasAdmittedLeavesTheNewConversationUnmarked: a
// read belongs to the conversation its admission saw, so a reset that
// falls right after the admission leaves the next conversation unmarked.
func TestAResetRightAfterAReadWasAdmittedLeavesTheNewConversationUnmarked(t *testing.T) {
	w := newAccessWorld(t)
	srv := w.svc.toolServer(w.m())
	admit := srv.AdmitRead
	srv.AdmitRead = func(ctx context.Context, method string) (func(), *protocol.Error) {
		passed, refused := admit(ctx, method)
		if _, err := w.svc.Reset(context.Background(), w.member); err != nil {
			t.Error(err)
		}
		inTurn(w.m())
		return passed, refused
	}
	sock := filepath.Join(t.TempDir(), "reset.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(ctx, ln)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	if err = coordtransport.Call(t.Context(), sock, testRead, struct{}{}, nil); err != nil {
		t.Fatal(err)
	}
	if !w.passes(protocol.MethodRunPause, run1) {
		t.Fatal("run.pause in the new conversation raised a card after a read the old conversation admitted")
	}
}
