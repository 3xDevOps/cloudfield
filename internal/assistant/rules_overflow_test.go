package assistant

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// withLoaded gives m a live session whose MEMORY.md loaded the rules ids.
func withLoaded(t *testing.T, svc *Service, m *member, ids ...string) {
	t.Helper()
	mc := &memoryContext{loaded: map[string]bool{}}
	for _, id := range ids {
		mc.loaded[id] = true
	}
	withContext(t, svc, m, mc)
}

// withContext gives m a live session with the view of MEMORY.md mc.
func withContext(t *testing.T, svc *Service, m *member, mc *memoryContext) {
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
	m.mu.Lock()
	m.sess = &session{acp: sess, ended: make(chan struct{}), memory: mc}
	m.mu.Unlock()
	t.Cleanup(func() {
		m.mu.Lock()
		m.sess = nil
		m.mu.Unlock()
	})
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
	if n := st.applied["rul-left"]; n != 0 {
		t.Fatalf("applied = %d; want a judged rule never counted", n)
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
	unmarked := New(Config{Dir: t.TempDir(), Store: st, Host: &fakeHost{}, Rules: st, Snapshots: &fakeSnapshots{}, Memory: true,
		Caller: func(domain.MemberID) tools.Caller { return &actionServer{} }})
	t.Cleanup(func() { _ = unmarked.Close() })
	card, _ = confirmCall(t, unmarked, inTurn(unmarked.member("m1")), inject())
	if card == nil || card.AskedBy == nil || card.AskedBy.RuleID != "rul-msg" || st.applied["rul-msg"] != 1 {
		t.Fatalf("with no private-read mark: card = %+v, applied %v; want the narrowing before auto-approval", card, st.applied)
	}

	t.Run("authority first", func(t *testing.T) {
		unattended := svc.member("m1")
		unattended.mu.Lock()
		unattended.running = ""
		unattended.mu.Unlock()
		defer inTurn(unattended)
		c := inject()
		c.OtherMember = true
		err := svc.approver(unattended)(t.Context(), c)
		var pe *protocol.Error
		if !errors.As(err, &pe) || pe.Code != protocol.CodeDenied || !strings.HasPrefix(pe.Message, protocol.MethodRunInject+" was not run: ") {
			t.Fatalf("a call authority refuses = %v; want the refusal, not a card", err)
		}
		if n := pendingCount(t, svc, unattended); n != 0 || st.applied["rul-msg"] != 1 {
			t.Fatalf("a refusal raised %d cards, applied %v", n, st.applied)
		}
	})
	t.Run("level before private-read", func(t *testing.T) {
		t.Skip("the context-level gate is release W's (W-17); its row joins this test when W merges")
	})
}

// The rules the overflow hold holds are exactly the rules MEMORY.md left
// out, as the Rules page reads them: one definition of what fits.
func TestOverflowHoldIsWhatMemoryLeftOut(t *testing.T) {
	f := newStoreMemFixture(t)
	ctx := t.Context()
	f.svc.cfg.Rules = f.db
	member := f.a.m.id
	for i := range 90 {
		words := fmt.Sprintf("rule %02d: ask me before you touch anything about the %s", i, strings.Repeat("billing ledger ", 12))
		if _, err := f.db.AddMemberRule(ctx, store.RuleWrite{Member: member, Words: words, Source: "settings", SaidAt: time.Now(),
			Actor: store.RuleActor{Via: "dashboard"}}); err != nil {
			t.Fatal(err)
		}
	}
	conv, err := f.files(t).open(ctx, member, false, "open")
	if err != nil {
		t.Fatal(err)
	}
	_, left, err := f.db.RulesForMemory(ctx, member, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	withContext(t, f.svc, f.a.m, conv)
	held, err := f.svc.overflowRules(ctx, f.a.m)
	if err != nil {
		t.Fatal(err)
	}
	heldIDs := make([]string, 0, len(held))
	for _, r := range held {
		heldIDs = append(heldIDs, r.ID)
	}
	slices.Sort(heldIDs)
	slices.Sort(left)
	if len(left) == 0 || len(left) == 90 || !slices.Equal(heldIDs, left) {
		t.Fatalf("held %v, left out of MEMORY.md %v; want the same, some but not all", heldIDs, left)
	}
}

// A judged rule the person turned Off holds nothing: it is not in force,
// so MEMORY.md leaving it out is not an overflow.
func TestOverflowHoldSkipsARuleTurnedOff(t *testing.T) {
	f := newStoreMemFixture(t)
	ctx := t.Context()
	f.svc.cfg.Rules = f.db
	member := f.a.m.id
	r, err := f.db.AddMemberRule(ctx, store.RuleWrite{Member: member, Words: "ask me before touching the billing ledger", Source: "settings",
		SaidAt: time.Now(), Actor: store.RuleActor{Via: "dashboard"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.db.SetMemberRuleState(ctx, member, r.ID, r.ChangedAt, "off", store.RuleActor{Via: "dashboard"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	conv, err := f.files(t).open(ctx, member, false, "open")
	if err != nil {
		t.Fatal(err)
	}
	withContext(t, f.svc, f.a.m, conv)
	held, err := f.svc.overflowRules(ctx, f.a.m)
	if err != nil || len(held) != 0 {
		t.Fatalf("overflow = %+v, %v; want none for a rule turned off", held, err)
	}
}
