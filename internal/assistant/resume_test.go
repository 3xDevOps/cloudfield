package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// resumeSentinel is the error every call but agent.list returns: the
// resume list and its digest are read from the store alone.
const resumeSentinel = "sentinel: unrelated read failed"

// resumeCaller records each method called.
type resumeCaller struct {
	mu    sync.Mutex
	calls []string
}

// took returns the methods called since the last take.
func (c *resumeCaller) took() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.calls
	c.calls = nil
	return out
}

func (c *resumeCaller) Call(_ context.Context, method string, _ json.RawMessage) (json.RawMessage, *protocol.Error) {
	c.mu.Lock()
	c.calls = append(c.calls, method)
	c.mu.Unlock()
	if method == protocol.MethodAgentList {
		return json.RawMessage(`{"agents":[]}`), nil
	}
	return nil, &protocol.Error{Code: protocol.CodeInternal, Message: resumeSentinel}
}

type resumeWorld struct {
	t      *testing.T
	db     *store.DB
	svc    *Service
	member domain.MemberID
	dana   domain.MemberID
	ws     *domain.Workspace
	caller *resumeCaller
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
	dana := &domain.Member{DisplayName: "Dana", TailnetLogin: "dana@example.com", Color: "#4363d8", Role: domain.RoleCollaborator}
	for _, m := range []*domain.Member{ada, dana} {
		if err = db.CreateMember(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	w := &resumeWorld{t: t, db: db, member: ada.ID, dana: dana.ID, caller: &resumeCaller{}}
	w.ws = w.workspace("api")
	w.share(true)
	w.svc = New(Config{Dir: filepath.Join(dir, "assistant"), Store: db, Host: &fakeHost{}, Wake: true,
		Caller: func(domain.MemberID) tools.Caller { return w.caller }})
	t.Cleanup(func() { _ = w.svc.Close() })
	return w
}

// workspace creates a workspace the member reaches.
func (w *resumeWorld) workspace(name string) *domain.Workspace {
	w.t.Helper()
	ws := &domain.Workspace{Name: name}
	if err := w.db.CreateWorkspace(w.t.Context(), ws); err != nil {
		w.t.Fatal(err)
	}
	w.reach(ws.ID, true)
	return ws
}

func (w *resumeWorld) reach(ws domain.WorkspaceID, on bool) {
	w.t.Helper()
	var err error
	if on {
		err = w.db.GrantWorkspace(w.t.Context(), ws, w.member, "")
	} else {
		err = w.db.RevokeWorkspaceGrant(w.t.Context(), ws, w.member, "")
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *resumeWorld) share(on bool) {
	w.t.Helper()
	var err error
	if on {
		_, err = w.db.ShareAccount(w.t.Context(), w.dana, w.member)
	} else {
		_, err = w.db.RevokeAccountShare(w.t.Context(), w.dana, w.member)
	}
	if err != nil {
		w.t.Fatal(err)
	}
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

// launchRule is a rule for launches on Dana's account, in no workspace.
func (w *resumeWorld) launchRule() store.AssistantRule {
	w.t.Helper()
	r, err := w.db.AddAssistantRule(w.t.Context(), w.member, store.AssistantRuleKey{Method: protocol.MethodRunLaunch, Agent: "claude",
		AccountMemberID: string(w.dana)}, "Always approve launches of Claude Code on Dana's account", "Launch claude")
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

// killRule is a rule for stopping sessions in ws, whose wording names it.
func (w *resumeWorld) killRule(ws *domain.Workspace) store.AssistantRule {
	w.t.Helper()
	r, err := w.db.AddAssistantRule(w.t.Context(), w.member, store.AssistantRuleKey{Method: protocol.MethodRunKill, WorkspaceID: string(ws.ID)},
		"Always approve stopping your own sessions in "+ws.Name, "Stop")
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func (w *resumeWorld) setGrant(c store.GrantChange) *store.Grant {
	w.t.Helper()
	c.Member, c.Writer = w.member, store.GrantWriter{By: w.member, Via: "dashboard"}
	g, err := w.db.SetGrant(w.t.Context(), c)
	if err != nil {
		w.t.Fatal(err)
	}
	return g
}

func (w *resumeWorld) grant(base int) *store.Grant {
	w.t.Helper()
	return w.setGrant(store.GrantChange{Workspace: w.ws.ID, Capabilities: []store.GrantCapability{store.CapObserve, store.CapAnswerQuestions}, BaseVersion: base})
}

func (w *resumeWorld) revoke(ws domain.WorkspaceID) *store.Grant {
	w.t.Helper()
	g, err := w.db.RevokeGrant(w.t.Context(), w.member, ws, store.GrantWriter{By: w.member, Via: "dashboard"})
	if err != nil {
		w.t.Fatal(err)
	}
	return g
}

func (w *resumeWorld) pause() {
	w.t.Helper()
	if _, err := w.db.PauseDelegates(w.t.Context(), w.member, store.GrantWriter{By: w.member, Via: "dashboard"}); err != nil {
		w.t.Fatal(err)
	}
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

// changed resumes with digest and requires a refusal that keeps the hold,
// returning the list the refusal carries.
func (w *resumeWorld) changed(digest string) protocol.AssistantResume {
	w.t.Helper()
	ok, err := w.resume(digest)
	var changed *ResumeChangedError
	if ok || !errors.As(err, &changed) {
		w.t.Fatalf("resume = %v, %v; want ResumeChangedError", ok, err)
	}
	if !w.held() {
		w.t.Fatal("a refused resume lifted the hold")
	}
	return changed.List
}

func byID(items []protocol.AssistantResumeItem) map[string]protocol.AssistantResumeItem {
	out := map[string]protocol.AssistantResumeItem{}
	for _, it := range items {
		out[it.ID] = it
	}
	return out
}

func TestResumeListNamesRulesGrantsAndAutoApproval(t *testing.T) {
	w := newResumeWorld(t)
	r, g := w.launchRule(), w.grant(0)
	w.autoApprove()
	w.offAndOn()
	list := w.list()
	want := map[string]protocol.AssistantResumeItem{
		protocol.AssistantResumeAutoApprove: {Kind: protocol.AssistantResumeAutoApprove, ID: protocol.AssistantResumeAutoApprove, Wording: autoApproveWording},
		r.ID:                                {Kind: protocol.AssistantResumeRule, ID: r.ID, Wording: r.Wording},
		g.ID: {Kind: protocol.AssistantResumeGrant, ID: g.ID, Version: 1, Workspace: string(w.ws.ID),
			Wording: "In api: answer your own sessions' questions with one of their options (grant v1)"},
	}
	if len(list.Items) != len(want) || list.Digest == "" || list.HeldSince == "" {
		t.Fatalf("resume list = %+v; want auto-approval, the rule and the grant", list)
	}
	for _, it := range list.Items {
		if it != want[it.ID] {
			t.Errorf("%s item = %+v; want %+v", it.Kind, it, want[it.ID])
		}
	}
	if st := w.statusResume(); st == nil || st.Digest != list.Digest {
		t.Fatalf("status resume = %+v; want the list", st)
	}
}

func TestResumeLiftsTheHold(t *testing.T) {
	w := newResumeWorld(t)
	w.launchRule()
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
	list := w.changed(shown.Digest)
	if len(list.Items) != 1 || list.Items[0].Version != 2 || list.Digest == shown.Digest {
		t.Fatalf("new list = %+v; want the grant at version 2", list)
	}
}

func TestResumeBindsToHoldGeneration(t *testing.T) {
	w := newResumeWorld(t)
	w.launchRule()
	w.offAndOn()
	first := w.list().Digest
	if ok, err := w.resume(first); err != nil || !ok {
		t.Fatalf("first resume = %v, %v", ok, err)
	}
	w.offAndOn()
	if list := w.changed(first); list.Digest == first || len(list.Items) != 1 {
		t.Fatalf("list after the earlier hold's digest = %+v; want the new hold's", list)
	}
}

// A rule's state is part of the digest: the digest of a list that showed
// a rule inactive is refused once the rule is active, and resumes while
// the rule is unchanged.
func TestResumeDigestCoversTheRuleState(t *testing.T) {
	w := newResumeWorld(t)
	r := w.launchRule()
	w.share(false)
	w.offAndOn()
	inactive := w.list()
	if len(inactive.Items) != 1 || inactive.Items[0].ID != r.ID || inactive.Items[0].Inactive != unsharedReason {
		t.Fatalf("resume list = %+v; want the rule, unshared", inactive.Items)
	}
	w.share(true)
	active := w.changed(inactive.Digest)
	if len(active.Items) != 1 || active.Items[0].Inactive != "" || active.Digest == inactive.Digest {
		t.Fatalf("list once shared again = %+v; want the rule active with another digest", active)
	}
	w.share(false)
	if ok, err := w.resume(inactive.Digest); err != nil || !ok {
		t.Fatalf("resume of the unchanged inactive rule = %v, %v; want resumed", ok, err)
	}
}

// Every reason the list gives comes from the store: a read outside it that
// fails changes neither the list, its digest nor the resume.
func TestResumeListReadsNoOtherMethod(t *testing.T) {
	w := newResumeWorld(t)
	w.launchRule()
	w.killRule(w.ws)
	w.grant(0)
	w.offAndOn()
	w.caller.took()
	list := w.list()
	stale := w.changed("stale")
	if calls := w.caller.took(); len(calls) != 0 {
		t.Fatalf("list and conflict called %q; want no method", calls)
	}
	status := w.statusResume()
	if calls := w.caller.took(); !slices.Equal(calls, []string{protocol.MethodAgentList}) {
		t.Fatalf("status called %q; want agent.list only", calls)
	}
	for name, v := range map[string]any{"list": list, "conflict": stale, "status": status} {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "sentinel") {
			t.Fatalf("%s carries an unrelated read's error: %s", name, raw)
		}
	}
	for _, it := range list.Items {
		if it.Inactive != "" {
			t.Fatalf("item %+v inactive; want every rule active", it)
		}
	}
	if ok, err := w.resume(list.Digest); err != nil || !ok {
		t.Fatalf("resume = %v, %v; want resumed", ok, err)
	}
	if calls := w.caller.took(); len(calls) != 0 {
		t.Fatalf("resume called %q; want no method", calls)
	}
}

func TestTurningOnWithNothingToResumeLiftsTheHold(t *testing.T) {
	w := newResumeWorld(t)
	if ok, err := w.resume("any"); ok || err != nil {
		t.Fatalf("resume with nothing held = %v, %v; want false", ok, err)
	}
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

// Of a workspace the member no longer reaches, neither its name nor its id
// is listed, for a grant or a rule in it.
func TestResumeListsAWorkspaceOutOfReachByNeitherNameNorID(t *testing.T) {
	w := newResumeWorld(t)
	g := w.grant(0)
	r := w.killRule(w.ws)
	w.offAndOn()
	in := w.list()
	w.reach(w.ws.ID, false)
	stale := w.changed(in.Digest)
	out := w.list()
	if out.Digest != stale.Digest || out.Digest == in.Digest {
		t.Fatalf("digest out of reach = %s, conflict %s, in reach %s; want a new one", out.Digest, stale.Digest, in.Digest)
	}
	items := byID(out.Items)
	wantGrant := protocol.AssistantResumeItem{Kind: protocol.AssistantResumeGrant, ID: g.ID, Version: 1,
		Wording: "In a workspace you no longer reach: answer your own sessions' questions with one of their options (grant v1)"}
	wantRule := protocol.AssistantResumeItem{Kind: protocol.AssistantResumeRule, ID: r.ID,
		Wording: "A rule that approves run.kill in a workspace you no longer reach", Inactive: unreachedReason}
	if len(items) != 2 || items[g.ID] != wantGrant || items[r.ID] != wantRule {
		t.Fatalf("resume list out of reach = %+v; want %+v and %+v", out.Items, wantGrant, wantRule)
	}
	for name, v := range map[string]any{"list": out, "conflict": stale, "status": w.statusResume()} {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), string(w.ws.ID)) || strings.Contains(strings.ToLower(string(raw)), "in api") {
			t.Fatalf("%s names the workspace out of reach: %s", name, raw)
		}
	}
	if ok, err := w.resume(out.Digest); err != nil || !ok {
		t.Fatalf("resume of the list out of reach = %v, %v; want resumed", ok, err)
	}
}

func TestResumeListsRevokedAndObserveOnlyGrants(t *testing.T) {
	w := newResumeWorld(t)
	g := w.grant(0)
	gone := w.revoke(w.ws.ID)
	w.offAndOn()
	if !w.held() {
		t.Fatal("turning on lifted a hold that keeps a revoked grant")
	}
	if items := w.list().Items; len(items) != 1 || items[0].ID != g.ID || items[0].Wording != fmt.Sprintf("In api: revoked (grant v%d)", gone.Version) {
		t.Fatalf("resume list = %+v; want the revoked grant", items)
	}
	w.setGrant(store.GrantChange{Workspace: w.ws.ID, Capabilities: []store.GrantCapability{store.CapObserve}, BaseVersion: gone.Version})
	if items := w.list().Items; len(items) != 1 || items[0].Wording != fmt.Sprintf("In api: observe only (grant v%d)", gone.Version+1) {
		t.Fatalf("resume list = %+v; want the observe-only grant", items)
	}
}

// A revoked grant stops the rules of its own workspace only, reached or
// not; a Pause stops every rule, grant and auto-approval, with or without
// a grant.
func TestResumeListGivesThePauseAndARevokedGrantAsReasons(t *testing.T) {
	w := newResumeWorld(t)
	lib := w.workspace("lib")
	inAPI, inLib := w.killRule(w.ws), w.killRule(lib)
	w.setGrant(store.GrantChange{Workspace: lib.ID, Capabilities: []store.GrantCapability{store.CapAnswerQuestions}})
	w.revoke(lib.ID)
	w.offAndOn()
	items := byID(w.list().Items)
	if items[inAPI.ID].Inactive != "" || items[inLib.ID].Inactive != "your grant in its workspace is revoked, so its calls there show a card" {
		t.Fatalf("resume list = %+v; want only the rule in lib stopped by its revoked grant", items)
	}
	shown := w.list()
	w.reach(lib.ID, false)
	stale := w.changed(shown.Digest)
	items = byID(stale.Items)
	if items[inAPI.ID].Inactive != "" ||
		items[inLib.ID].Inactive != "you no longer reach its workspace; your grant in its workspace is revoked, so its calls there show a card" {
		t.Fatalf("resume list without lib = %+v; want the rule in lib with both reasons", items)
	}
	for name, v := range map[string]any{"list": w.list(), "conflict": stale} {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), string(lib.ID)) || strings.Contains(string(raw), "lib") {
			t.Fatalf("%s names the workspace out of reach: %s", name, raw)
		}
	}

	p := newResumeWorld(t)
	r, k := p.launchRule(), p.killRule(p.ws)
	g := p.grant(0)
	p.autoApprove()
	p.pause()
	p.offAndOn()
	items = byID(p.list().Items)
	if auto := items[protocol.AssistantResumeAutoApprove]; auto.Inactive != "paused until cfd grant resume" || !auto.Paused {
		t.Fatalf("auto-approval item = %+v; want it paused", auto)
	}
	for _, id := range []string{r.ID, k.ID} {
		if items[id].Inactive != "paused until cfd grant resume" {
			t.Fatalf("rule item = %+v; want it paused", items[id])
		}
	}
	if it := items[g.ID]; !it.Paused || !strings.HasSuffix(it.Wording, " · paused until cfd grant resume") {
		t.Fatalf("grant item = %+v; want it paused", it)
	}
}

func TestResumeDigestCoversTheWorkspaceName(t *testing.T) {
	w := newResumeWorld(t)
	w.grant(0)
	w.offAndOn()
	shown := w.list()
	w.ws.Name = "api-renamed"
	if err := w.db.UpdateWorkspace(t.Context(), w.ws); err != nil {
		t.Fatal(err)
	}
	if list := w.changed(shown.Digest); !strings.HasPrefix(list.Items[0].Wording, "In api-renamed: ") {
		t.Fatalf("list after a rename = %+v; want the new name", list.Items)
	}
}

func TestResumeDigestCoversExpiry(t *testing.T) {
	w := newResumeWorld(t)
	at := time.Now().Add(1500 * time.Millisecond)
	w.setGrant(store.GrantChange{Workspace: w.ws.ID, Capabilities: []store.GrantCapability{store.CapAnswerQuestions}, ExpiresAt: &at})
	w.offAndOn()
	before := w.list()
	if !strings.Contains(before.Items[0].Wording, ", expires ") {
		t.Fatalf("list before expiry = %+v", before.Items)
	}
	time.Sleep(time.Until(at) + 100*time.Millisecond)
	if after := w.changed(before.Digest); !strings.Contains(after.Items[0].Wording, ", expired ") {
		t.Fatalf("list after expiry = %+v; want it expired", after.Items)
	}
}

// A grant's wording says expired or expires as the hold read it, however
// late it is rendered.
func TestGrantWordingFollowsTheHoldNotTheClock(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	hg := store.HeldGrant{Grant: &store.Grant{ID: "g", Version: 1, Capabilities: []store.GrantCapability{store.CapAnswerQuestions}, ExpiresAt: &past},
		Reached: true, WorkspaceName: "api"}
	if got := grantWording(hg, false); !strings.Contains(got, ", expires ") {
		t.Fatalf("wording of a hold read before expiry = %q; want expires", got)
	}
	hg.Expired = true
	if got := grantWording(hg, false); !strings.Contains(got, ", expired ") {
		t.Fatalf("wording of a hold read after expiry = %q; want expired", got)
	}
}

func (*memStore) AssistantHold(context.Context, domain.MemberID) (store.AssistantHold, error) {
	return store.AssistantHold{}, nil
}

func (*memStore) AssistantHeld(context.Context, domain.MemberID) (bool, error) { return false, nil }

func (*memStore) ResumeAssistantHold(context.Context, domain.MemberID, string, store.GrantWriter) (store.AssistantHold, bool, error) {
	return store.AssistantHold{}, false, nil
}
