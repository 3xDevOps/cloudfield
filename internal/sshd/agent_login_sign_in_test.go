package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/fallback"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
	"golang.org/x/crypto/ssh"
)

// signInSeam is a sign-in seam whose sign-in is reserved and running; it
// records what reached it.
type signInSeam struct {
	fakeLoginSignIns
	added     func(domain.AgentLogin)
	running   *protocol.AgentLoginSignIn
	reached   []string
	shared    []bool
	console   []bool
	cancelErr error
	// settle, when set, adds the running sign-in's login during
	// RunningLoginSignIn: before or after it reads the running sign-in.
	settle           func()
	settleBeforeRead bool
	// defaultSandbox and defaultRefused are what DefaultSignIn answers.
	defaultSandbox bool
	defaultRefused string
}

func (f *signInSeam) DefaultSignIn(context.Context, domain.MemberID, string) (bool, string) {
	return f.defaultSandbox, f.defaultRefused
}

func (f *signInSeam) BeginLoginSignIn(_ context.Context, _ domain.MemberID, _, name string, shared, console bool, added func(domain.AgentLogin)) (domain.LoginID, error) {
	f.reached = append(f.reached, protocol.MethodAgentLoginAdd)
	f.shared = append(f.shared, shared)
	f.console = append(f.console, console)
	f.added = added
	f.running = &protocol.AgentLoginSignIn{LoginID: "lgn-signin0000", Name: name, Console: console, EndsAt: time.Unix(1700000000, 0).UTC()}
	return "lgn-signin0000", nil
}

func (f *signInSeam) BeginLoginReplace(_ context.Context, _ domain.MemberID, _ string, replaces domain.LoginID, console bool, replaced func(domain.AgentLogin)) (domain.LoginID, error) {
	f.reached = append(f.reached, "replace "+string(replaces))
	f.console = append(f.console, console)
	f.added = replaced
	f.running = &protocol.AgentLoginSignIn{LoginID: "lgn-signin0000", Name: "work", Replaces: string(replaces), Console: console, EndsAt: time.Unix(1700000000, 0).UTC()}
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
	if f.settle != nil && f.settleBeforeRead {
		f.settle()
	}
	running := f.running
	if f.settle != nil && !f.settleBeforeRead {
		f.settle()
	}
	return running
}

var signInParams = map[string]json.RawMessage{
	protocol.MethodAgentLoginList:   json.RawMessage(`{"agent":"claude"}`),
	protocol.MethodAgentLoginAdd:    json.RawMessage(`{"agent":"claude","name":"work"}`),
	protocol.MethodAgentLoginResult: json.RawMessage(`{"agent":"claude","login_id":"lgn-signin0000"}`),
	protocol.MethodAgentLoginCancel: json.RawMessage(`{"agent":"claude","login_id":"lgn-signin0000"}`),
	protocol.MethodAgentLoginCheck:  json.RawMessage(`{"agent":"claude"}`),
}

var replaceParams = json.RawMessage(`{"agent":"claude","replace":"lgn-work000000"}`)

// Only the member signs an agent in: a connector holding every scope can
// call no agent.login method and open no terminal, and the assistant is
// refused add, result, cancel, check and the sign-in terminal with words of their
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

	for _, method := range []string{protocol.MethodAgentLoginAdd, protocol.MethodAgentLoginResult, protocol.MethodAgentLoginCancel, protocol.MethodAgentLoginCheck} {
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

// A list read while the sign-in adds its login shows the sign-in or the
// login, once, whichever side of the addition its reads fall.
func TestAgentLoginListDuringASettlingSignInShowsItOnce(t *testing.T) {
	for _, before := range []bool{true, false} {
		e := newLoginEnv(t)
		seam := &signInSeam{settleBeforeRead: before}
		e.srv.cfg.LoginSignIns = seam
		if _, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginAdd, protocol.AgentLoginAddParams{Agent: "claude", Name: "next"}); perr != nil {
			t.Fatal(perr)
		}
		seam.settle = func() {
			seam.settle = nil
			e.seed(t, e.member.ID, "lgn-signin0000", "next", "ada@next.example.test")
			if before {
				seam.running = nil
			}
		}
		out, raw := e.list(t, e.member.ID)
		if got := ids(out.Logins); got != "default,next" || out.SignIn != nil {
			t.Fatalf("settling before the sign-in is read %v: list = %s; want the added login and no sign-in", before, raw)
		}
	}
}

// An added login whose files cannot be read lists the error a launch on it
// fails with, and nothing of what the files hold.
func TestAgentLoginListShowsALoginItCannotRead(t *testing.T) {
	e := newLoginEnv(t)
	e.seed(t, e.member.ID, "lgn-torn000000", "torn", "ada@torn.example.test")
	dir, err := e.logins.Path(e.member.ID, "claude", "lgn-torn000000")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, memberhome.LoginCredentials), []byte(`{"claudeAiOauth":{"refreshToken":"test-refresh-torn"`), 0o600); err != nil {
		t.Fatal(err)
	}
	out, raw := e.list(t, e.member.ID)
	if !strings.Contains(out.Logins[1].Problem, "credentials.json is not valid JSON") || strings.Contains(raw, "test-refresh") {
		t.Fatalf("list = %s; want torn's problem naming its unreadable file and no credential", raw)
	}

	e.seed(t, e.member.ID, "lgn-bent000000", "bent", "ada@bent.example.test")
	bent, err := e.logins.Path(e.member.ID, "claude", "lgn-bent000000")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(bent, "identity.json"), []byte(`{"kind":"subscription","email":"ada@bent`), 0o600); err != nil {
		t.Fatal(err)
	}
	e.seed(t, e.member.ID, "lgn-gone000000", "gone", "ada@gone.example.test")
	gone, err := e.logins.Path(e.member.ID, "claude", "lgn-gone000000")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	out, raw = e.list(t, e.member.ID)
	problems := map[string]string{}
	for _, l := range out.Logins {
		problems[l.ID] = l.Problem
	}
	if !strings.Contains(problems["lgn-bent000000"], "identity.json is not valid JSON") || strings.Contains(raw, "ada@bent") {
		t.Fatalf("list = %s; want bent's problem naming identity.json and none of its content", raw)
	}
	if !strings.Contains(problems["lgn-gone000000"], "lgn-gone000000") || strings.Contains(raw, "test-refresh") {
		t.Fatalf("list = %s; want gone's problem naming its missing directory and no credential", raw)
	}
}

// The member's share choice for a new login starts on, is remembered from
// the last add that carried one, and is what an add without one uses. It is
// the member's own: another member's adds neither read nor change it, and
// the assistant cannot set it.
func TestTheShareChoiceIsRememberedForTheMembersNextAdd(t *testing.T) {
	e := newLoginEnv(t)
	seam := &signInSeam{}
	e.srv.cfg.LoginSignIns = seam
	ctx := context.Background()
	bo := &domain.Member{DisplayName: "Bo", PublicKey: string(ssh.MarshalAuthorizedKey(newSigner(t).PublicKey())), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(ctx, bo); err != nil {
		t.Fatal(err)
	}
	shareNew := func(member domain.MemberID) bool {
		t.Helper()
		out, raw := e.list(t, member)
		if !strings.Contains(raw, `"share_new":`) {
			t.Fatalf("agent.login.list = %s; want share_new", raw)
		}
		return out.ShareNew
	}
	add := func(member domain.MemberID, params string) {
		t.Helper()
		if _, perr := e.srv.dispatch(ctx, member, protocol.MethodAgentLoginAdd, json.RawMessage(params)); perr != nil {
			t.Fatalf("agent.login.add %s: %v", params, perr)
		}
	}

	raw, perr := e.call(t, e.member.ID, protocol.MethodServerInfo, struct{}{})
	var info protocol.ServerInfoResult
	if perr != nil || json.Unmarshal(raw, &info) != nil || !slices.Contains(info.Features, protocol.FeatureLoginsShareChoice) || !slices.Contains(info.Features, protocol.FeatureLoginsUsageCredits) || !slices.Contains(info.Features, protocol.FeatureLoginsUsageLimit) {
		t.Fatalf("server.info = %s, %v; want features %s, %s and %s", raw, perr, protocol.FeatureLoginsShareChoice, protocol.FeatureLoginsUsageCredits, protocol.FeatureLoginsUsageLimit)
	}
	if !shareNew(e.member.ID) {
		t.Fatal("share_new before any choice = false; want true")
	}
	if _, perr := e.srv.AssistantLocal(e.member.ID).Call(ctx, protocol.MethodAgentLoginAdd, json.RawMessage(`{"agent":"claude","name":"work","shared":false}`)); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("assistant agent.login.add with shared = %v; want refused", perr)
	}
	if !shareNew(e.member.ID) {
		t.Fatal("share_new after the assistant's refused add = false; want true")
	}

	add(e.member.ID, `{"agent":"claude","name":"work","shared":false}`)
	if shareNew(e.member.ID) {
		t.Fatal("share_new after an add chose off = true; want false")
	}
	add(e.member.ID, `{"agent":"claude","name":"next"}`)
	if !shareNew(bo.ID) {
		t.Fatal("Bo's share_new after Ada chose off = false; want true")
	}
	add(bo.ID, `{"agent":"claude","name":"bo"}`)
	add(bo.ID, `{"agent":"claude","name":"bo2","shared":true}`)
	if shareNew(e.member.ID) {
		t.Fatal("Ada's share_new after Bo chose on = true; want false")
	}
	add(e.member.ID, `{"agent":"claude","name":"last","shared":true,"console":true}`)
	if !shareNew(e.member.ID) {
		t.Fatal("share_new after an add chose on = false; want true")
	}
	if got, want := fmt.Sprint(seam.shared), "[false false true true true]"; got != want {
		t.Fatalf("the sign-ins began shared %s; want %s: Ada off, Ada's remembered off, Bo's default on, Bo on, Ada on", got, want)
	}
	if got, want := fmt.Sprint(seam.console), "[false false false false true]"; got != want {
		t.Fatalf("the sign-ins began console %s; want %s: only Ada's last chose the Console", got, want)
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

	raw, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginAdd, protocol.AgentLoginAddParams{Agent: "claude", Name: "Not A Name", Replace: "lgn-work000000", Console: true})
	if perr != nil || !strings.Contains(string(raw), "lgn-signin0000") || strings.Join(seam.reached, ",") != "replace lgn-work000000" {
		t.Fatalf("signing work in again = %s, %v, reached %v; want the sign-in's own id, the name ignored", raw, perr, seam.reached)
	}
	if out, listed := e.list(t, e.member.ID); out.SignIn == nil || out.SignIn.Replaces != "lgn-work000000" || !strings.Contains(listed, `"replaces":"lgn-work000000","console":true`) || fmt.Sprint(seam.console) != "[true]" {
		t.Fatalf("sign_in = %s, console %v; want it to name the login it replaces and the Console sign-in it runs", listed, seam.console)
	}

	work := domain.Account{Member: e.member.ID, Login: "lgn-work000000"}
	sibling := domain.AccountOf(e.member.ID)
	t.Cleanup(func() { fallback.ForgetRunOuts(e.member.ID, "claude") })
	fallback.NoteModelRunOut(work, "fable", nil, time.Now())
	fallback.NoteModelRunOut(sibling, "opus", nil, time.Now())
	seam.added(domain.AgentLogin{MemberID: e.member.ID, Agent: "claude", ID: work.Login, Name: "work"})
	if len(fallback.ModelRefusals(work)) != 0 || len(fallback.ModelRefusals(sibling)) != 1 {
		t.Fatal("a successful replacement must clear only its own refusals")
	}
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

// noAddedSignIns refuses every sign-in of a new login as a server that
// keeps no added logins does.
type noAddedSignIns struct{ fakeLoginSignIns }

func (*noAddedSignIns) BeginLoginSignIn(context.Context, domain.MemberID, string, string, bool, bool, func(domain.AgentLogin)) (domain.LoginID, error) {
	return "", scheduler.ErrNoAddedLogins
}

// On a server where no added login can start a session, agent.login.list
// says why before a name is asked, and agent.login.add is refused with the
// same words as a state of the server; elsewhere the list says nothing.
func TestAgentLoginListSaysWhenAddedLoginsCannotRun(t *testing.T) {
	e := newLoginEnv(t)
	e.srv.cfg.LoginSignIns = &fakeLoginSignIns{}
	if _, raw := e.list(t, e.member.ID); strings.Contains(raw, "added_refused") {
		t.Fatalf("agent.login.list where added logins run = %s; want no added_refused", raw)
	}
	reason := scheduler.ErrNoAddedLogins.Error()
	e.srv.cfg.LoginSignIns = &noAddedSignIns{fakeLoginSignIns{addedRefused: reason}}
	if out, raw := e.list(t, e.member.ID); out.AddedRefused != reason {
		t.Fatalf("agent.login.list on a server with no added logins = %s; want added_refused %q", raw, reason)
	}
	for _, name := range []string{"work", "Team"} {
		_, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginAdd, protocol.AgentLoginAddParams{Agent: "claude", Name: name})
		if perr == nil || perr.Code != protocol.CodeInvalidState || perr.Message != reason {
			t.Fatalf("agent.login.add %q on a server with no added logins = %v; want invalid state %q", name, perr, reason)
		}
	}
	e.srv.cfg.LoginSignIns = &fakeLoginSignIns{}
	if _, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginAdd, protocol.AgentLoginAddParams{Agent: "claude", Name: "Team"}); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("agent.login.add \"Team\" where added logins run = %v; want the name refused", perr)
	}
}

// A server that signs the default login in in a sandbox of its own says so
// in agent.list and reserves that sign-in through agent.login.add with
// replace "default"; one that signs the agent in nowhere gives its reason
// in both, and reserves nothing.
func TestTheDefaultLoginSignsInThroughAddWhereTheServerSaysSo(t *testing.T) {
	e := newLoginEnv(t)
	seam := &signInSeam{defaultRefused: "test: this server signs claude in nowhere"}
	e.srv.cfg.LoginSignIns = seam
	add := protocol.AgentLoginAddParams{Agent: "claude", Replace: "default"}
	listed := func() protocol.AgentInfo {
		t.Helper()
		raw, perr := e.call(t, e.member.ID, protocol.MethodAgentList, protocol.AgentListParams{})
		if perr != nil {
			t.Fatal(perr)
		}
		var out protocol.AgentListResult
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		for _, agent := range out.Agents {
			if agent.Name == "claude" {
				return agent
			}
		}
		t.Fatalf("agent.list has no claude: %s", raw)
		return protocol.AgentInfo{}
	}

	if _, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginAdd, add); perr == nil || perr.Code != protocol.CodeInvalidState || perr.Message != seam.defaultRefused {
		t.Fatalf("a default sign-in the server refuses = %v; want its reason", perr)
	}
	if agent := listed(); agent.SignInSandbox || agent.SignInRefused != seam.defaultRefused {
		t.Fatalf("agent.list gives sign_in_sandbox %v, sign_in_refused %q; want the reason alone", agent.SignInSandbox, agent.SignInRefused)
	}

	seam.defaultSandbox, seam.defaultRefused = true, ""
	if agent := listed(); !agent.SignInSandbox || agent.SignInRefused != "" {
		t.Fatalf("agent.list gives sign_in_sandbox %v, sign_in_refused %q; want the sandbox", agent.SignInSandbox, agent.SignInRefused)
	}
	named := add
	named.Name = "work"
	if _, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginAdd, named); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("a default sign-in with a name = %v; want invalid params", perr)
	}
	if len(seam.reached) != 0 {
		t.Fatalf("the seam was reached by %v; want nothing", seam.reached)
	}
	raw, perr := e.call(t, e.member.ID, protocol.MethodAgentLoginAdd, add)
	if perr != nil || !strings.Contains(string(raw), "lgn-signin0000") || strings.Join(seam.reached, ",") != "replace default" {
		t.Fatalf("a default sign-in = %s, %v, reached %v; want the sign-in's own id", raw, perr, seam.reached)
	}
	account := domain.AccountOf(e.member.ID)
	fallback.NoteModelRunOut(account, "opus", nil, time.Now())
	seam.added(domain.AgentLogin{MemberID: e.member.ID, Agent: "claude", ID: domain.DefaultLogin})
	if len(fallback.ModelRefusals(account)) != 0 {
		t.Fatal("new default sign-in kept the old refusal")
	}
}
