package assistant

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// knowledgeServer is the server a member's Assistant calls: it writes a
// proposal's card with the text trimmed, reads its facts with the
// workspace's knowledge switch, and records each proposal with the card it ran from.
type knowledgeServer struct {
	mu       sync.Mutex
	off      bool
	proposed []sessionRan
}

func (f *knowledgeServer) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch method {
	case protocol.MethodDailyKnowledgeCard:
		c, _ := protocol.DecodeParams[protocol.DailyKnowledgeCardParams](params)
		if c.Facts {
			on := map[bool]string{true: "off", false: "on"}[f.off]
			raw, _ := json.Marshal(protocol.DailyKnowledgeCardResult{Params: c.Proposal, Card: protocol.DailyCard{
				Facts: []protocol.DailyFact{{Name: "knowledge_switch", Label: "Knowledge in the workspace", Value: on}}}})
			return raw, nil
		}
		p := c.Proposal
		p.Text, p.Scope = strings.TrimSpace(p.Text), "workspace"
		raw, _ := json.Marshal(protocol.DailyKnowledgeCardResult{Params: p, Card: protocol.DailyCard{Title: "Propose a team rule",
			Target: protocol.DailyTarget{Kind: protocol.DailyTargetWorkspace, ID: "ws-1", Label: "shop"},
			Body:   &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Rule text", Text: p.Text}, Confirm: "Propose rule"}})
		return raw, nil
	case protocol.MethodDailyKnowledgePropose:
		f.proposed = append(f.proposed, sessionRan{method, string(params), grant.VoucherOf(ctx).Card})
		return json.RawMessage(`{"item":{"id":"k-9","state":"proposed","version":1}}`), nil
	}
	return json.RawMessage(`{}`), nil
}

func (f *knowledgeServer) switchOff() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.off = true
}

func (f *knowledgeServer) calls() []sessionRan {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sessionRan(nil), f.proposed...)
}

// newKnowledgeWorld is a member's assistant with both options on, in a
// turn, serving its tool socket over server.
func newKnowledgeWorld(t *testing.T, server *knowledgeServer) *sessionWorld {
	t.Helper()
	dir := t.TempDir()
	db, err := storetest.Open(filepath.Join(dir, "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.com", Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err = db.CreateMember(t.Context(), ada); err != nil {
		t.Fatal(err)
	}
	w := &sessionWorld{t: t, db: db, member: ada.ID}
	w.svc = New(Config{Dir: filepath.Join(dir, "assistant"), Store: db, Host: &fakeHost{},
		Caller: func(domain.MemberID) tools.Caller { return server }, Access: true, Actions: true})
	if err = w.svc.Resume(t.Context()); err != nil {
		t.Fatal(err)
	}
	inTurn(w.svc.member(w.member))
	sockDir, err := os.MkdirTemp("", "knowledge-")
	if err != nil {
		t.Fatal(err)
	}
	w.sock = filepath.Join(sockDir, "a.sock")
	ln, err := net.Listen("unix", w.sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	srv := w.svc.toolServer(w.svc.member(w.member))
	go func() { done <- srv.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		<-done
		_ = os.RemoveAll(sockDir)
		_ = w.svc.Close()
	})
	return w
}

// TestKnowledgeProposalRunsOnceFromItsCard: a proposal runs nothing while
// its card waits, and runs once, with the params the card pinned and the
// card it was approved on, when it is approved.
func TestKnowledgeProposalRunsOnceFromItsCard(t *testing.T) {
	server := &knowledgeServer{}
	w := newKnowledgeWorld(t, server)
	c, done := w.call(protocol.MethodDailyKnowledgePropose, `{"workspace_id":"ws-1","type":"rule","text":"  Run the tests.\n"}`)
	if got := server.calls(); len(got) != 0 {
		t.Fatalf("the proposal ran %v before its card was approved", got)
	}
	if err := w.approve(c.ID); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, done); err != nil {
		t.Fatalf("approved proposal = %v", err)
	}
	pinned := `{"workspace_id":"ws-1","type":"rule","text":"Run the tests.","scope":"workspace"}`
	if got := server.calls(); len(got) != 1 || got[0].params != pinned || got[0].card != c.ID {
		t.Fatalf("approved proposal ran %+v, want once with %s from card %s", got, pinned, c.ID)
	}
	records := actions(t, w.svc, w.svc.member(w.member))
	if len(records) != 1 || records[0][0].Approval != "card" || records[0][0].ConfirmationID != c.ID || records[0][0].Method != protocol.MethodDailyKnowledgePropose {
		t.Fatalf("records = %+v, want the proposal approved on card %s", records, c.ID)
	}
}

// TestKnowledgeProposalFailsWhenTheSwitchTurnedOff: a proposal approved
// after the workspace's knowledge switch went off runs nothing, and its
// card names the change.
func TestKnowledgeProposalFailsWhenTheSwitchTurnedOff(t *testing.T) {
	server := &knowledgeServer{}
	w := newKnowledgeWorld(t, server)
	c, done := w.call(protocol.MethodDailyKnowledgePropose, `{"workspace_id":"ws-1","type":"rule","text":"Run the tests."}`)
	server.switchOff()
	if err := w.approve(c.ID); err != nil {
		t.Fatal(err)
	}
	want := "Nothing was run: Knowledge in the workspace changed after the card was made. It was on; it is now off."
	if err := wait(t, done); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("approved after knowledge went off = %v, want %q", err, want)
	}
	if got := server.calls(); len(got) != 0 {
		t.Fatalf("the proposal ran %+v", got)
	}
	if row := w.settled(c.ID); row.State != protocol.AssistantCardFailed {
		t.Errorf("card = %s, want failed", row.State)
	}
}
