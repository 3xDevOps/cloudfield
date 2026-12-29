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

// environmentServer makes the install card of codex on what installed
// reads and records each daily.environment with the card it ran from.
type environmentServer struct {
	mu        sync.Mutex
	installed string
	ran       []sessionRan
}

const installParams = `{"action":"agent_install","agent":"codex","pin":"card-digest"}`

func (f *environmentServer) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch method {
	case protocol.MethodDailyEnvironmentCard:
		card := protocol.DailyCard{Title: "Install Codex", Target: protocol.DailyTarget{Kind: protocol.DailyTargetEnvironment, ID: "m1", Label: "Codex"},
			Body:  &protocol.DailyBody{Kind: protocol.DailyBodyCommand, Label: "Command", Text: "npm install -g @openai/codex"},
			Facts: []protocol.DailyFact{{Name: "installed", Label: "Installed", Value: f.installed}}, Confirm: "Install"}
		raw, _ := json.Marshal(protocol.DailyEnvironmentCardResult{Params: json.RawMessage(installParams), Card: card})
		return raw, nil
	case protocol.MethodDailyEnvironment:
		f.ran = append(f.ran, sessionRan{method, string(params), grant.VoucherOf(ctx).Card})
		return json.RawMessage(`{"installed":true,"log_tail":"made-up output"}`), nil
	}
	return json.RawMessage(`{}`), nil
}

func (f *environmentServer) set(installed string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.installed = installed
}

func (f *environmentServer) runs() []sessionRan {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sessionRan(nil), f.ran...)
}

// newEnvironmentWorld is newSessionWorld's assistant calling server.
func newEnvironmentWorld(t *testing.T, server *environmentServer) *sessionWorld {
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
	sockDir, err := os.MkdirTemp("", "environment-")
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

// TestDailyApprovedCardChangesTheEnvironment: an environment change runs
// nothing while its card waits, runs once with the server's pinned params
// under that card when approved, and runs nothing when a fact its card
// showed changed before the approval.
func TestDailyApprovedCardChangesTheEnvironment(t *testing.T) {
	server := &environmentServer{installed: "no"}
	w := newEnvironmentWorld(t, server)
	c, done := w.call(protocol.MethodDailyEnvironment, `{"action":"agent_install","agent":"codex"}`)
	if got := server.runs(); len(got) != 0 {
		t.Fatalf("the install ran %v before its card was approved", got)
	}
	if err := w.approve(c.ID); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, done); err != nil {
		t.Fatalf("approved install = %v", err)
	}
	if got := server.runs(); len(got) != 1 || got[0].params != installParams || got[0].card != c.ID {
		t.Fatalf("approved install ran %+v, want once with %s from card %s", got, installParams, c.ID)
	}
	stale, done := w.call(protocol.MethodDailyEnvironment, `{"action":"agent_install","agent":"codex"}`)
	server.set("yes")
	if err := w.approve(stale.ID); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, done); err == nil || !strings.Contains(err.Error(), "Nothing was run: Installed changed after the card was made.") {
		t.Fatalf("install approved after Installed changed = %v, want refused", err)
	}
	if got := server.runs(); len(got) != 1 {
		t.Fatalf("a refused install ran: %+v", got)
	}
}
