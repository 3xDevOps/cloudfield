package assistant

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// withLoaded gives m a live session whose MEMORY.md loaded the rules ids.
func withLoaded(t *testing.T, svc *Service, m *member, ids ...string) *memoryContext {
	t.Helper()
	fix, err := acpmock.Load("claude")
	if err != nil {
		t.Fatal(err)
	}
	agentIn, hostOut := io.Pipe()
	hostIn, agentOut := io.Pipe()
	go acpmock.New(fix).Serve(agentIn, agentOut)
	sess, err := acphost.Start(t.Context(), hostIn, hostOut, acphost.Config{LogPath: svc.logPath(m.id), Cwd: t.TempDir(), Logger: slog.Default()})
	if err != nil {
		t.Fatal(err)
	}
	mc := &memoryContext{loaded: map[string]bool{}}
	for _, id := range ids {
		mc.loaded[id] = true
	}
	m.mu.Lock()
	m.sess = &session{acp: sess, ended: make(chan struct{}), memory: mc}
	m.mu.Unlock()
	t.Cleanup(func() {
		m.mu.Lock()
		m.sess = nil
		m.mu.Unlock()
	})
	return mc
}

func judgedRule(id string, ws domain.WorkspaceID) store.MemberRule {
	return store.MemberRule{ID: id, Member: "m1", State: "active", Enforcement: protocol.MemberRuleJudged, Direction: "narrow",
		Words: "ask me before touching " + id, Workspace: ws, CreatedAt: time.Now()}
}

func TestNarrowingOverflowHold(t *testing.T) {
	left := judgedRule("rul-left", "ws-shop")
	pref := judgedRule("rul-pref", "")
	pref.FromPreference = true
	elsewhere := judgedRule("rul-elsewhere", "ws-other")
	svc, m, st, _ := newNarrowingService(t, left, pref, elsewhere)
	autoApproves(st)
	withLoaded(t, svc, m)
	card, _ := confirmCall(t, svc, m, inject())
	if card == nil || card.AskedBy == nil || card.AskedBy.RuleID != "rul-left" || !card.AskedBy.Overflow ||
		card.AskedBy.Words != left.Words {
		t.Fatalf("card = %+v; want the left-out rule in the call's workspace, named by its words", card)
	}
	if st.applied["rul-left"] != 1 {
		t.Fatalf("applied = %v", st.applied)
	}
}

func TestOverflowUsesContextLoadedSet(t *testing.T) {
	svc, m, st, _ := newNarrowingService(t, judgedRule("rul-new", ""))
	autoApproves(st)
	withLoaded(t, svc, m, "rul-new")
	if card, err := confirmCall(t, svc, m, inject()); card != nil || err != nil {
		t.Fatalf("a context that loaded the rule: card %+v, err %v; want it passed", card, err)
	}
	withLoaded(t, svc, m)
	if card, _ := confirmCall(t, svc, m, inject()); card == nil || card.AskedBy == nil || !card.AskedBy.Overflow {
		t.Fatalf("a context that did not load the rule: card %+v; want a hold", card)
	}
}

// markedRules is ruleStore whose member's conversation read a private note.
type markedRules struct{ *ruleStore }

func (markedRules) PrivateRead(context.Context, domain.MemberID) (bool, error) { return true, nil }

func TestGateOrderPinned(t *testing.T) {
	st := &ruleStore{memStore: newMemStore(), rules: []store.MemberRule{narrowRule("rul-msg", `{"capability":"act.message"}`)},
		applied: map[string]int{}}
	autoApproves(st)
	svc := New(Config{Dir: t.TempDir(), Store: markedRules{st}, Host: &fakeHost{}, Rules: st, Snapshots: &fakeSnapshots{}, Memory: true,
		Caller: func(domain.MemberID) tools.Caller { return &actionServer{} }})
	t.Cleanup(func() { _ = svc.Close() })
	m := inTurn(svc.member("m1"))
	card, _ := confirmCall(t, svc, m, inject())
	if card == nil || card.PrivateRead == "" || card.AskedBy != nil || st.applied["rul-msg"] != 0 {
		t.Fatalf("card = %+v, applied %v; want the private-read card first, the narrowing neither asking nor counted", card, st.applied)
	}
	svc.cfg.Memory = false
	card, _ = confirmCall(t, svc, m, inject())
	if card == nil || card.AskedBy == nil || card.AskedBy.RuleID != "rul-msg" || st.applied["rul-msg"] != 1 {
		t.Fatalf("with no private-read gate: card = %+v, applied %v; want the narrowing before auto-approval", card, st.applied)
	}
}
