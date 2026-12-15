package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// resumeCaller answers the reads the resume list and status make: the
// accounts shared with the member, the workspaces they reach and the
// agents.
type resumeCaller struct {
	mu     sync.Mutex
	shared bool
	// down fails the account read, as a server that cannot list accounts
	// does.
	down  bool
	reach []protocol.Workspace
}

func (c *resumeCaller) share(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.shared = on
}

func (c *resumeCaller) reachOnly(ws ...protocol.Workspace) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reach = ws
}

func (c *resumeCaller) Call(_ context.Context, method string, _ json.RawMessage) (json.RawMessage, *protocol.Error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch method {
	case protocol.MethodAccountList:
		if c.down {
			return nil, &protocol.Error{Code: protocol.CodeInternal, Message: "accounts are unreadable"}
		}
		if c.shared {
			return json.RawMessage(`{"accounts":[{"id":"m2","display_name":"Dana"}]}`), nil
		}
		return json.RawMessage(`{"accounts":[]}`), nil
	case protocol.MethodWorkspaceList:
		raw, err := json.Marshal(protocol.WorkspaceListResult{Workspaces: append([]protocol.Workspace{}, c.reach...)})
		if err != nil {
			return nil, &protocol.Error{Code: protocol.CodeInternal, Message: err.Error()}
		}
		return raw, nil
	case protocol.MethodAgentList:
		return json.RawMessage(`{"agents":[]}`), nil
	}
	return nil, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: method}
}

type resumeWorld struct {
	t      *testing.T
	db     *store.DB
	svc    *Service
	caller *resumeCaller
	member domain.MemberID
	ws     domain.WorkspaceID
}

func newResumeWorld(t *testing.T) *resumeWorld {
	t.Helper()
	dir := t.TempDir()
	db, err := storetest.Open(filepath.Join(dir, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ada := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.com", Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err = db.CreateMember(t.Context(), ada); err != nil {
		t.Fatal(err)
	}
	ws := &domain.Workspace{Name: "api"}
	if err = db.CreateWorkspace(t.Context(), ws); err != nil {
		t.Fatal(err)
	}
	w := &resumeWorld{t: t, db: db, member: ada.ID, ws: ws.ID,
		caller: &resumeCaller{shared: true, reach: []protocol.Workspace{{ID: string(ws.ID), Name: ws.Name}}}}
	w.svc = New(Config{Dir: filepath.Join(dir, "assistant"), Store: db, Host: &fakeHost{},
		Caller: func(domain.MemberID) tools.Caller { return w.caller }})
	t.Cleanup(func() { _ = w.svc.Close() })
	return w
}

func (w *resumeWorld) use(on bool) {
	w.t.Helper()
	if _, err := w.svc.SetSettings(w.t.Context(), w.member, protocol.AssistantSettingsParams{UseAssistant: &on}); err != nil {
		w.t.Fatalf("turn the Assistant on=%v: %v", on, err)
	}
}

func (w *resumeWorld) offAndOn() {
	w.t.Helper()
	w.use(false)
	w.use(true)
}

func (w *resumeWorld) rule(account string) store.AssistantRule {
	w.t.Helper()
	r, err := w.db.AddAssistantRule(w.t.Context(), w.member, store.AssistantRuleKey{Method: protocol.MethodRunLaunch, Agent: "claude",
		AccountMemberID: account}, "Always approve launches of Claude Code on Dana's account", "Launch claude")
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func (w *resumeWorld) grant(base int) *store.Grant {
	w.t.Helper()
	g, err := w.db.SetGrant(w.t.Context(), store.GrantChange{Member: w.member, Workspace: w.ws,
		Capabilities: []store.GrantCapability{store.CapObserve, store.CapAnswerQuestions}, BaseVersion: base,
		Writer: store.GrantWriter{By: w.member, Via: "dashboard"}})
	if err != nil {
		w.t.Fatal(err)
	}
	return g
}

func (w *resumeWorld) autoApprove() {
	w.t.Helper()
	st, err := w.db.AssistantSettings(w.t.Context(), w.member)
	if err != nil {
		w.t.Fatal(err)
	}
	st.AutoApprove = true
	if err = w.db.PutAssistantSettings(w.t.Context(), w.member, st); err != nil {
		w.t.Fatal(err)
	}
}

func (w *resumeWorld) list() protocol.AssistantResume {
	w.t.Helper()
	list, held, err := w.svc.ResumeList(w.t.Context(), w.member)
	if err != nil || !held {
		w.t.Fatalf("resume list = %+v, held %v, %v; want held", list, held, err)
	}
	return list
}

func (w *resumeWorld) held() bool {
	w.t.Helper()
	held, err := w.svc.Held(w.t.Context(), w.member)
	if err != nil {
		w.t.Fatal(err)
	}
	return held
}

func (w *resumeWorld) statusResume() *protocol.AssistantResume {
	w.t.Helper()
	st, err := w.svc.Status(w.t.Context(), w.member)
	if err != nil {
		w.t.Fatal(err)
	}
	return st.Resume
}

func (w *resumeWorld) resume(digest string) (bool, error) {
	return w.svc.ResumeHold(w.t.Context(), w.member, digest, store.GrantWriter{By: w.member, Via: "dashboard"})
}

func TestResumeListNamesRulesGrantsAndAutoApproval(t *testing.T) {
	w := newResumeWorld(t)
	r, g := w.rule("m2"), w.grant(0)
	w.autoApprove()
	w.offAndOn()
	list := w.list()
	want := map[string]protocol.AssistantResumeItem{
		protocol.AssistantResumeAutoApprove: {Kind: protocol.AssistantResumeAutoApprove, ID: protocol.AssistantResumeAutoApprove, Wording: autoApproveWording},
		protocol.AssistantResumeRule:        {Kind: protocol.AssistantResumeRule, ID: r.ID, Wording: r.Wording},
		protocol.AssistantResumeGrant: {Kind: protocol.AssistantResumeGrant, ID: g.ID, Version: 1, Workspace: string(w.ws),
			Wording: "In api: answer your own sessions' questions with one of their options (grant v1)"},
	}
	if len(list.Items) != len(want) || list.Digest == "" || list.HeldSince == "" {
		t.Fatalf("resume list = %+v; want auto-approval, the rule and the grant", list)
	}
	for _, it := range list.Items {
		if it != want[it.Kind] {
			t.Errorf("%s item = %+v; want %+v", it.Kind, it, want[it.Kind])
		}
	}
	st, err := w.svc.Status(t.Context(), w.member)
	if err != nil || st.Resume == nil || st.Resume.Digest != list.Digest {
		t.Fatalf("status resume = %+v, %v; want the list", st.Resume, err)
	}
}

func TestResumeLiftsTheHold(t *testing.T) {
	w := newResumeWorld(t)
	w.rule("")
	w.offAndOn()
	if !w.held() {
		t.Fatal("turning on with a rule kept lifted the hold")
	}
	if ok, err := w.resume(w.list().Digest); err != nil || !ok {
		t.Fatalf("ResumeHold = %v, %v; want resumed", ok, err)
	}
	if w.held() {
		t.Fatal("still held after the resume")
	}
	if r := w.statusResume(); r != nil {
		t.Fatalf("status resume after the resume = %+v; want none", r)
	}
	if _, held, err := w.svc.ResumeList(t.Context(), w.member); held || err != nil {
		t.Fatalf("resume list after the resume: held %v, %v", held, err)
	}
	if ok, err := w.resume("any"); ok || err != nil {
		t.Fatalf("ResumeHold with nothing held = %v, %v; want false", ok, err)
	}
}

func TestResumeRefusedWhenTheListChanged(t *testing.T) {
	w := newResumeWorld(t)
	g := w.grant(0)
	w.offAndOn()
	shown := w.list()
	w.grant(g.Version)
	ok, err := w.resume(shown.Digest)
	var changed *ResumeChangedError
	if ok || !errors.As(err, &changed) {
		t.Fatalf("resume after a grant changed = %v, %v; want ResumeChangedError", ok, err)
	}
	if len(changed.List.Items) != 1 || changed.List.Items[0].Version != 2 || changed.List.Digest == shown.Digest {
		t.Fatalf("new list = %+v; want the grant at version 2", changed.List)
	}
	if !w.held() {
		t.Fatal("a refused resume lifted the hold")
	}
}

func TestResumeBindsToHoldGeneration(t *testing.T) {
	w := newResumeWorld(t)
	w.rule("")
	w.offAndOn()
	first := w.list().Digest
	if ok, err := w.resume(first); err != nil || !ok {
		t.Fatalf("first resume = %v, %v", ok, err)
	}
	w.offAndOn()
	ok, err := w.resume(first)
	var changed *ResumeChangedError
	if ok || !errors.As(err, &changed) || changed.List.Digest == first || len(changed.List.Items) != 1 {
		t.Fatalf("resume with the earlier hold's digest = %v, %v; want refused with the new list", ok, err)
	}
	if !w.held() {
		t.Fatal("the earlier hold's digest lifted the new hold")
	}
}

func TestResumeListHoldsInactiveRules(t *testing.T) {
	w := newResumeWorld(t)
	r := w.rule("m2")
	w.caller.share(false)
	w.offAndOn()
	if !w.held() {
		t.Fatal("turning on lifted a hold that keeps an inactive rule")
	}
	list := w.list()
	if len(list.Items) != 1 || list.Items[0].ID != r.ID || list.Items[0].Inactive != "account m2 is no longer shared with you" {
		t.Fatalf("resume list = %+v; want the rule, inactive", list.Items)
	}
	w.caller.share(true)
	again := w.list()
	if len(again.Items) != 1 || again.Items[0].Inactive != "" || again.Digest != list.Digest || !w.held() {
		t.Fatalf("resume list once shared again = %+v; want the rule active, the same digest, still held", again)
	}
	if ok, err := w.resume(list.Digest); err != nil || !ok {
		t.Fatalf("resume covering the inactive rule = %v, %v", ok, err)
	}
}

// A rule whose check fails is listed with the error as its reason, and
// the list, which status carries, still shows.
func TestResumeListShowsARuleItCouldNotCheck(t *testing.T) {
	w := newResumeWorld(t)
	r := w.rule("m2")
	w.offAndOn()
	w.caller.mu.Lock()
	w.caller.down = true
	w.caller.mu.Unlock()
	list := w.list()
	if len(list.Items) != 1 || list.Items[0].ID != r.ID ||
		!strings.HasPrefix(list.Items[0].Inactive, "could not check whether it applies now: ") ||
		!strings.Contains(list.Items[0].Inactive, "accounts are unreadable") {
		t.Fatalf("resume list = %+v; want the rule with the read's error", list.Items)
	}
}

func TestTurningOnWithNothingToResumeLiftsTheHold(t *testing.T) {
	w := newResumeWorld(t)
	w.use(false)
	if !w.held() {
		t.Fatal("turning off wrote no hold")
	}
	if _, err := w.resume("any"); !errors.Is(err, ErrOff) {
		t.Fatalf("resume while off = %v; want ErrOff", err)
	}
	if r := w.statusResume(); r != nil {
		t.Fatalf("status resume while off = %+v; want none", r)
	}
	w.use(true)
	if w.held() {
		t.Fatal("turning on with no rule, grant or auto-approval kept the hold")
	}
	w.autoApprove()
	w.offAndOn()
	if !w.held() {
		t.Fatal("turning on with auto-approval on lifted the hold")
	}
	if items := w.list().Items; len(items) != 1 || !strings.HasPrefix(items[0].Wording, "Act without asking") {
		t.Fatalf("resume list = %+v; want auto-approval", items)
	}
}

func TestResumeListsAGrantOutOfReachWithoutItsWorkspace(t *testing.T) {
	w := newResumeWorld(t)
	g := w.grant(0)
	w.offAndOn()
	in := w.list()
	w.caller.reachOnly()
	out := w.list()
	want := protocol.AssistantResumeItem{Kind: protocol.AssistantResumeGrant, ID: g.ID, Version: 1,
		Wording: "In a workspace you no longer reach: answer your own sessions' questions with one of their options (grant v1)"}
	if len(out.Items) != 1 || out.Items[0] != want || out.Digest == in.Digest {
		t.Fatalf("resume list out of reach = %+v; want %+v and another digest", out, want)
	}
	if ok, err := w.resume(in.Digest); ok || !errors.As(err, new(*ResumeChangedError)) {
		t.Fatalf("resume with the in-reach digest once out of reach = %v, %v; want ResumeChangedError", ok, err)
	}
	if ok, err := w.resume(out.Digest); err != nil || !ok {
		t.Fatalf("resume of the list out of reach = %v, %v; want resumed", ok, err)
	}
}

func TestResumeListsRevokedAndObserveOnlyGrants(t *testing.T) {
	w := newResumeWorld(t)
	g := w.grant(0)
	gone, err := w.db.RevokeGrant(t.Context(), w.member, w.ws, store.GrantWriter{By: w.member, Via: "dashboard"})
	if err != nil {
		t.Fatal(err)
	}
	w.offAndOn()
	if !w.held() {
		t.Fatal("turning on lifted a hold that keeps a revoked grant")
	}
	if items := w.list().Items; len(items) != 1 || items[0].ID != g.ID || items[0].Wording != fmt.Sprintf("In api: revoked (grant v%d)", gone.Version) {
		t.Fatalf("resume list = %+v; want the revoked grant", items)
	}
	if _, err = w.db.SetGrant(t.Context(), store.GrantChange{Member: w.member, Workspace: w.ws, Capabilities: []store.GrantCapability{store.CapObserve},
		BaseVersion: gone.Version, Writer: store.GrantWriter{By: w.member, Via: "dashboard"}}); err != nil {
		t.Fatal(err)
	}
	if items := w.list().Items; len(items) != 1 || items[0].Wording != fmt.Sprintf("In api: observe only (grant v%d)", gone.Version+1) {
		t.Fatalf("resume list = %+v; want the observe-only grant", items)
	}
}

func (*memStore) AssistantHold(context.Context, domain.MemberID, []domain.WorkspaceID) (store.AssistantHold, error) {
	return store.AssistantHold{}, nil
}

func (*memStore) AssistantHeld(context.Context, domain.MemberID) (bool, error) { return false, nil }

func (*memStore) ResumeAssistantHold(context.Context, domain.MemberID, string, []domain.WorkspaceID, store.GrantWriter) (store.AssistantHold, bool, error) {
	return store.AssistantHold{}, false, nil
}
