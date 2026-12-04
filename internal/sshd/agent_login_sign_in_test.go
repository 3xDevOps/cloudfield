package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// signInSeam is a sign-in seam whose sign-in is reserved and running; it
// records what reached it.
type signInSeam struct {
	fakeLoginSignIns
	added     func(domain.AgentLogin)
	running   *protocol.AgentLoginSignIn
	reached   []string
	cancelErr error
}

func (f *signInSeam) BeginLoginSignIn(_ context.Context, _ domain.MemberID, _, name string, added func(domain.AgentLogin)) (domain.LoginID, error) {
	f.reached = append(f.reached, protocol.MethodAgentLoginAdd)
	f.added = added
	f.running = &protocol.AgentLoginSignIn{LoginID: "lgn-signin0000", Name: name, EndsAt: time.Unix(1700000000, 0).UTC()}
	return "lgn-signin0000", nil
}

func (f *signInSeam) BeginLoginReplace(_ context.Context, _ domain.MemberID, _ string, replaces domain.LoginID, replaced func(domain.AgentLogin)) (domain.LoginID, error) {
	f.reached = append(f.reached, "replace "+string(replaces))
	f.added = replaced
	f.running = &protocol.AgentLoginSignIn{LoginID: "lgn-signin0000", Name: "work", Replaces: string(replaces), EndsAt: time.Unix(1700000000, 0).UTC()}
	return "lgn-signin0000", nil
}

func (f *signInSeam) StartLoginSignIn(context.Context, domain.MemberID, domain.LoginID, uint, uint) (ptyhost.SessionKey, error) {
	f.reached = append(f.reached, "terminal")
	return "", errors.New("test: the sign-in terminal was reached")
}

func (f *signInSeam) LoginSignInResult(context.Context, domain.MemberID, string, domain.LoginID) (domain.AgentLogin, error) {
	f.reached = append(f.reached, protocol.MethodAgentLoginResult)
	return domain.AgentLogin{}, errors.New("test: nothing was added")
}

func (f *signInSeam) CancelLoginSignIn(context.Context, domain.MemberID, string, domain.LoginID) error {
	f.reached = append(f.reached, protocol.MethodAgentLoginCancel)
	return f.cancelErr
}

func (f *signInSeam) RunningLoginSignIn(domain.MemberID, string) *protocol.AgentLoginSignIn {
	return f.running
}

var signInParams = map[string]json.RawMessage{
	protocol.MethodAgentLoginList:   json.RawMessage(`{"agent":"claude"}`),
	protocol.MethodAgentLoginAdd:    json.RawMessage(`{"agent":"claude","name":"work"}`),
	protocol.MethodAgentLoginResult: json.RawMessage(`{"agent":"claude","login_id":"lgn-signin0000"}`),
	protocol.MethodAgentLoginCancel: json.RawMessage(`{"agent":"claude","login_id":"lgn-signin0000"}`),
}

var replaceParams = json.RawMessage(`{"agent":"claude","replace":"lgn-work000000"}`)

// Only the member signs an agent in: a connector holding every scope can
// call no agent.login method and open no terminal, and the assistant is
// refused add, result, cancel and the sign-in terminal with words of their
// own, while the member's own dashboard reaches each of them.
func TestSigningAnAgentInIsTheMembersInPerson(t *testing.T) {
	e := newLoginEnv(t)
	seam := &signInSeam{}
	e.srv.cfg.LoginSignIns = seam
	e.seed(t, e.member.ID, "lgn-work000000", "work", "ada@work.example.test")
	ctx := context.Background()
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	assistant := e.srv.AssistantLocal(e.member.ID)
	terminal := protocol.TerminalRequest{AgentLogin: "lgn-signin0000", Cols: 80, Rows: 24}

	for method, params := range signInParams {
		if _, perr := connector.Call(ctx, method, params); perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "cannot call this method; no connector can") {
			t.Errorf("connector %s = %v; want refused as no connector's", method, perr)
		}
	}
	if _, perr := connector.Call(ctx, protocol.MethodAgentLoginAdd, replaceParams); perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "cannot call this method; no connector can") {
		t.Errorf("connector sign-in again = %v; want refused as no connector's", perr)
	}
	want := protocol.MethodAgentLoginAdd + ": only you sign an agent in, from the Cloudfield app or the cloudfield CLI; the assistant cannot"
	if _, perr := assistant.Call(ctx, protocol.MethodAgentLoginAdd, replaceParams); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want {
		t.Errorf("assistant sign-in again = %v; want %q", perr, want)
	}
	if _, _, err := connector.Terminal(ctx, terminal); err == nil || !strings.Contains(err.Error(), "calls methods only and opens no stream") {
		t.Errorf("connector sign-in terminal = %v; want refused", err)
	}

	for _, method := range []string{protocol.MethodAgentLoginAdd, protocol.MethodAgentLoginResult, protocol.MethodAgentLoginCancel} {
		want := method + ": only you sign an agent in, from the Cloudfield app or the cloudfield CLI; the assistant cannot"
		if _, perr := assistant.Call(ctx, method, signInParams[method]); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want {
			t.Errorf("assistant %s = %v; want %q", method, perr, want)
		}
	}
	if _, ack, err := assistant.Terminal(ctx, terminal); err == nil || ack.Code != protocol.CodeDenied || ack.Error != "agent sign-in terminal: only you sign an agent in, from the Cloudfield app or the cloudfield CLI; the assistant cannot" {
		t.Errorf("assistant sign-in terminal = %+v, %v; want refused in its own words", ack, err)
	}
	if len(seam.reached) != 0 {
		t.Fatalf("the seam was reached by %v; want nothing", seam.reached)
	}

	dashboard := e.srv.Local(e.member.ID)
	for _, method := range []string{protocol.MethodAgentLoginAdd, protocol.MethodAgentLoginResult, protocol.MethodAgentLoginCancel} {
		_, _ = dashboard.Call(ctx, method, signInParams[method])
	}
	if _, _, err := dashboard.Terminal(ctx, terminal); err == nil || !strings.Contains(err.Error(), "test: the sign-in terminal was reached") {
		t.Errorf("dashboard sign-in terminal = %v; want it to reach the sign-in", err)
	}
	if _, perr := dashboard.Call(ctx, protocol.MethodAgentLoginAdd, replaceParams); perr != nil {
		t.Errorf("dashboard sign-in again = %v", perr)
	}
	if got := strings.Join(seam.reached, ","); got != "agent.login.add,agent.login.result,agent.login.cancel,terminal,replace lgn-work000000" {
		t.Fatalf("the dashboard reached %s; want add, result, cancel, the terminal and sign-in again", got)
	}
}

// agent.login.list carries the caller's running sign-in, and an added
// login's signed-out reason; cancel answers with what the seam could not
// remove.
func TestAgentLoginListShowsTheRunningSignInAndASignedOutLogin(t *testing.T) {
	e := newLoginEnv(t)
	seam := &signInSeam{}
	e.srv.cfg.LoginSignIns = seam
	e.seed(t, e.member.ID, "lgn-work000000", "work", "ada@work.example.test")
	e.seed(t, e.member.ID, "lgn-gone000000", "gone", "ada@gone.example.test")
	dir, err := e.logins.Path(e.member.ID, "claude", "lgn-gone000000")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, memberhome.LoginCredentials), []byte(`{"claudeAiOauth":{"accessToken":"","refreshToken":"test-refresh-gone"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	out, raw := e.list(t, e.member.ID)
	if out.SignIn != nil || strings.Contains(raw, "sign_in") {
		t.Fatalf("list before a sign-in = %s; want no sign_in", raw)
	}
	if out.Logins[1].Problem != "" || out.Logins[2].Problem != "Claude OAuth access token is missing or invalid" {
		t.Fatalf("problems = %q, %q; want none for work and the launch refusal's for gone", out.Logins[1].Problem, out.Logins[2].Problem)
	}
	if strings.Contains(raw, "test-refresh") {
		t.Fatalf("agent.login.list carries a credential: %s", raw)
	}

	if _, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginAdd, protocol.AgentLoginAddParams{Agent: "claude", Name: "next"}); perr != nil {
		t.Fatal(perr)
	}
	if out, _ = e.list(t, e.member.ID); out.SignIn == nil || *out.SignIn != *seam.running {
		t.Fatalf("sign_in = %+v; want %+v", out.SignIn, seam.running)
	}

	seam.cancelErr = errors.New("test: its login directory could not be removed")
	if _, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginCancel, protocol.AgentLoginParams{Agent: "claude", LoginID: "lgn-signin0000"}); perr == nil || !strings.Contains(perr.Message, "its login directory could not be removed") {
		t.Fatalf("cancel = %v; want what could not be removed", perr)
	}
}

// A login added, renamed and removed is audited by its id once each, the
// addition when the sign-in adds it; no entry holds its name or account.
func TestAgentLoginChangesAreAuditedByLoginID(t *testing.T) {
	e := newLoginEnv(t)
	seam := &signInSeam{}
	e.srv.cfg.LoginSignIns = seam
	e.seed(t, e.member.ID, "lgn-work000000", "work", "ada@work.example.test")
	audited := func() []*store.AuditEntry {
		t.Helper()
		entries, err := e.db.ListAudit(context.Background(), store.AuditQuery{Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		return entries
	}

	if _, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginAdd, protocol.AgentLoginAddParams{Agent: "claude", Name: "next"}); perr != nil {
		t.Fatal(perr)
	}
	if got := audited(); len(got) != 0 {
		t.Fatalf("audit after agent.login.add returned = %+v; want nothing until the sign-in adds the login", got[0])
	}
	seam.added(domain.AgentLogin{MemberID: e.member.ID, Agent: "claude", ID: "lgn-signin0000", Name: "next"})
	for _, step := range []struct {
		method string
		params any
	}{
		{protocol.MethodAgentLoginRename, protocol.AgentLoginRenameParams{Agent: "claude", LoginID: "lgn-work000000", Name: "job"}},
		{protocol.MethodAgentLoginRemove, protocol.AgentLoginParams{Agent: "claude", LoginID: "lgn-work000000"}},
	} {
		if _, perr := e.call(t, e.member.ID, step.method, step.params); perr != nil {
			t.Fatalf("%s: %v", step.method, perr)
		}
	}

	var got []string
	for _, entry := range audited() {
		got = append([]string{entry.Method + " " + entry.Target + " " + entry.Via}, got...)
		if entry.Member != e.member.ID || !entry.Security || entry.Code != 0 {
			t.Errorf("entry %+v; want the member's, a security entry, no error", entry)
		}
	}
	want := "agent.login.added lgn-signin0000 dashboard,agent.login.rename lgn-work000000 dashboard,agent.login.remove lgn-work000000 dashboard"
	if strings.Join(got, ",") != want {
		t.Fatalf("audit = %q; want %q", strings.Join(got, ","), want)
	}
}

// Sign in again names one of the caller's own added logins, never another
// member's or the default login, and ignores a name: the login keeps its
// own. The running sign-in names the login it replaces, and the login
// signed in again is audited by its id alone.
func TestSignInAgainIsOfTheCallersOwnAddedLogin(t *testing.T) {
	e := newLoginEnv(t)
	seam := &signInSeam{}
	e.srv.cfg.LoginSignIns = seam
	_, grace := addMember(t, e.testEnv, "Grace", domain.RoleCollaborator, false)
	e.seed(t, grace.ID, "lgn-grace00000", "grace", "grace@work.example.test")
	e.seed(t, e.member.ID, "lgn-work000000", "work", "ada@work.example.test")

	if _, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginAdd, protocol.AgentLoginAddParams{Agent: "claude", Replace: "lgn-grace00000"}); perr == nil || perr.Code != protocol.CodeNotFound || perr.Message != `you have no login "lgn-grace00000"` {
		t.Fatalf("signing another member's login in again = %v; want not found", perr)
	}
	if _, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginAdd, protocol.AgentLoginAddParams{Agent: "claude", Replace: "default"}); perr == nil || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, "sign it in again with cloudfield agent login claude") {
		t.Fatalf("signing the default login in again here = %v; want refused with the command that does", perr)
	}
	if len(seam.reached) != 0 {
		t.Fatalf("the seam was reached by %v; want nothing", seam.reached)
	}

	raw, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginAdd, protocol.AgentLoginAddParams{Agent: "claude", Name: "Not A Name", Replace: "lgn-work000000"})
	if perr != nil || !strings.Contains(string(raw), "lgn-signin0000") || strings.Join(seam.reached, ",") != "replace lgn-work000000" {
		t.Fatalf("signing work in again = %s, %v, reached %v; want the sign-in's own id, the name ignored", raw, perr, seam.reached)
	}
	if out, listed := e.list(t, e.member.ID); out.SignIn == nil || out.SignIn.Replaces != "lgn-work000000" || !strings.Contains(listed, `"replaces":"lgn-work000000"`) {
		t.Fatalf("sign_in = %s; want it to name the login it replaces", listed)
	}

	seam.added(domain.AgentLogin{MemberID: e.member.ID, Agent: "claude", ID: "lgn-work000000", Name: "work"})
	entries, err := e.db.ListAudit(context.Background(), store.AuditQuery{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Method != "agent.login.replaced" || entries[0].Target != "lgn-work000000" || !entries[0].Security || entries[0].Via != ViaDashboard {
		t.Fatalf("audit = %+v; want agent.login.replaced of lgn-work000000 alone", entries)
	}
	if data, _ := json.Marshal(entries); strings.Contains(string(data), "ada@work.example.test") || strings.Contains(string(data), "org-work") {
		t.Fatalf("the audit entry holds the account: %s", data)
	}
}
