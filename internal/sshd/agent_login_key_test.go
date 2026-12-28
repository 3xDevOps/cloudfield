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

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/signinfile"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// The fake returns a different ID to distinguish the settled login from
// fields supplied by the caller.
const requestedKeyLogin = "lgn-request000"

type namedKeySeam struct {
	codexKeySeam
	calls int
}

func (s *namedKeySeam) SignInCodexKey(_ context.Context, member domain.MemberID, name string, replace domain.LoginID, key string) (domain.AgentLogin, error) {
	s.calls++
	if key != "invented" || (name != "work" || replace != "") && (replace != requestedKeyLogin || name != "") {
		return domain.AgentLogin{}, errors.New("wrong named login")
	}
	return domain.AgentLogin{MemberID: member, Agent: "codex", Name: "work", ID: "lgn-work000000"}, nil
}

type codexKeySeam struct {
	fakeLoginSignIns
	stage func()
}

func (*fakeLoginSignIns) SignInCodexKey(context.Context, domain.MemberID, string, domain.LoginID, string) (domain.AgentLogin, error) {
	panic("unexpected named key login")
}
func (*fakeLoginSignIns) SupportsCodexAPIKey() bool { return false }
func (*codexKeySeam) SupportsCodexAPIKey() bool     { return true }
func (f *codexKeySeam) StageCodexAPIKey(_ context.Context, _ domain.MemberID, key string) ([]byte, error) {
	f.stage()
	return json.Marshal(map[string]string{"OPENAI_API_KEY": key})
}

func TestCodexKeyInPersonOnly(t *testing.T) {
	e := newLoginEnv(t)
	e.srv.cfg.LoginSignIns = &codexKeySeam{}
	member := e.member.ID
	ctx := t.Context()
	local := e.srv.Local(member)
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: member}, "con-test", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	for _, caller := range []struct {
		c   *Local
		ctx context.Context
	}{{e.srv.AssistantLocal(member), ctx}, {connector, ctx}, {local, domain.WithVia(ctx, "Slack")}} {
		for _, method := range []string{protocol.MethodAgentLoginAPIKey, protocol.MethodAgentLoginCheck} {
			raw := json.RawMessage(`{"agent":"codex"}`)
			if method == protocol.MethodAgentLoginAPIKey {
				raw = json.RawMessage(`{"agent":"codex","api_key":"fabricated-input","login_id":"lgn-request000","replace":true}`)
			}
			if _, perr := caller.c.Call(caller.ctx, method, raw); perr == nil || perr.Code != protocol.CodeDenied || strings.Contains(perr.Message, "fabricated-input") {
				t.Fatalf("%s did not refuse an indirect caller", method)
			}
		}
	}
	const marker = "fabricated-input"
	for _, raw := range []string{
		`{"agent":"claude","api_key":"fabricated-input"}`,
		`{"agent":"codex","api_key":"fabricated-input","account_member_id":"another"}`,
		`{"agent":"codex","api_key":"fabricated-input","login_id":"fabricated-input"}`,
		`{"agent":"codex","api_key":"fabricated-input","fabricated-input":true}`,
		`{"agent":"codex","api_key":"fabricated-input","replace":"fabricated-input"}`,
		`{"agent":"codex","api_key":"fabricated-input\nextra"}`,
		`{"agent":"codex","api_key":""}`,
		`{"agent":"codex","api_key":"` + strings.Repeat("x", 4097) + `"}`,
	} {
		if _, perr := local.Call(ctx, protocol.MethodAgentLoginAPIKey, json.RawMessage(raw)); perr == nil || perr.Code != protocol.CodeInvalidParams || strings.Contains(perr.Message, marker) {
			t.Fatal("invalid key request accepted or echoed")
		}
	}
	entries, err := e.db.ListAudit(ctx, store.AuditQuery{Member: member, Limit: 50})
	if err != nil || len(entries) == 0 {
		t.Fatal("missing login audit")
	}
	for _, entry := range entries {
		if entry.Method == MethodAgentLoginAdded || entry.Method == MethodAgentLoginReplaced || entry.Method == protocol.MethodAgentLoginAPIKey && (entry.Target != "" || entry.Security) {
			t.Fatal("a key request populated the audit target")
		}
	}
	_, other := addMember(t, e.testEnv, "Other", domain.RoleCollaborator, false)
	if listed, listErr := e.srv.ListAgents(ctx, member, other.ID); !errors.Is(listErr, permissions.ErrDenied) || len(listed) != 0 {
		t.Fatalf("another member's login methods: got %d entries, %v; want denied", len(listed), listErr)
	}
	agents, err := e.srv.ListAgents(ctx, member, member)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range agents {
		if a.APIKeyLogin != (a.Name == "codex") {
			t.Fatalf("wrong api_key_login on %s", a.Name)
		}
	}
}

func TestNamedCodexKeyWire(t *testing.T) {
	e := newLoginEnv(t)
	member := e.member.ID
	home, err := e.srv.cfg.Homes.Path(member)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, home, ".local/bin/codex", "fixture")
	if err = os.Chmod(filepath.Join(home, ".local/bin/codex"), 0700); err != nil {
		t.Fatal(err)
	}
	seam := &namedKeySeam{}
	e.srv.cfg.LoginSignIns = seam
	local := e.srv.Local(member)
	ctx := t.Context()
	for _, extra := range []string{`"name":null`, `"name":""`, `"login_id":"","replace":true`, `"login_id":"default","replace":true`, `"name":"work","replace":true`, `"login_id":"missing","replace":true`, `"login_id":"lgn-work000000","replace":true,"name":"work"`} {
		raw := json.RawMessage(`{"agent":"codex","api_key":"invented",` + extra + `}`)
		if _, perr := local.Call(ctx, protocol.MethodAgentLoginAPIKey, raw); perr == nil || strings.Contains(perr.Message, "invented") {
			t.Fatal("unsafe key request")
		}
	}
	if seam.calls != 0 {
		t.Fatal("invalid target reached sign-in")
	}
	const id = "lgn-work000000"
	dir, err := e.logins.Add(member, "codex", id)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, dir, ".codex/auth.json", `{"OPENAI_API_KEY":"invented"}`)
	identity, err := e.logins.Inspect(member, "codex", id)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.logins.Settle(member, "codex", id, identity); err != nil {
		t.Fatal(err)
	}
	query := store.AuditQuery{Member: member, Limit: 50}
	before, err := e.db.ListAudit(ctx, query)
	if err != nil || len(before) == 0 {
		t.Fatal("expected invalid requests to be audited")
	}
	for _, entry := range before {
		if entry.Target != "" || entry.Security || entry.Method != protocol.MethodAgentLoginAPIKey || entry.Code == 0 {
			t.Fatal("invalid request recorded a login or a change")
		}
	}
	for _, p := range []protocol.AgentLoginAPIKeyParams{{Agent: "codex", Name: "work", APIKey: "invented"}, {Agent: "codex", LoginID: requestedKeyLogin, Replace: true, APIKey: "invented"}} {
		if p.Replace {
			if _, err = e.db.AddAgentLogin(ctx, domain.AgentLogin{MemberID: member, Agent: "codex", ID: requestedKeyLogin, Name: "work", CreatedAt: time.Now()}, ""); err != nil {
				t.Fatal(err)
			}
		}
		raw, _ := json.Marshal(p)
		// The strict decoder used before named logins must refuse either shape.
		type priorRequest struct {
			Agent       string `json:"agent"`
			APIKey      string `json:"api_key"`
			Replace     bool   `json:"replace"`
			GatewayLink string `json:"gateway_link"`
		}
		if _, perr := decodeLaunchParams[priorRequest](raw); perr == nil {
			t.Fatal("old server would save the default")
		}
		out, perr := local.Call(ctx, protocol.MethodAgentLoginAPIKey, raw)
		var result protocol.AgentLogin
		if perr != nil || json.Unmarshal(out, &result) != nil || result.ID != id || !result.PerUse || strings.Contains(string(out), "invented") {
			t.Fatal("incorrect key result")
		}
		entries, listErr := e.db.ListAudit(ctx, query)
		if listErr != nil || len(entries) != len(before)+1 {
			t.Fatal("expected one audit entry per settled login")
		}
		want := MethodAgentLoginAdded
		if p.Replace {
			want = MethodAgentLoginReplaced
		}
		entry := entries[0]
		if entry.Method != want || entry.Target != result.ID || entry.Member != member || entry.Via != ViaDashboard || !entry.Security || entry.Code != 0 {
			t.Error("wrong named login audit event or target")
		}
		if data, marshalErr := json.Marshal(entry); marshalErr != nil || strings.Contains(string(data), p.APIKey) || strings.Contains(string(data), requestedKeyLogin) || strings.Contains(string(data), `"work"`) {
			t.Error("audit contains request data")
		}
		before = entries
	}
	if seam.calls != 2 {
		t.Fatal("wrong key sign-in count")
	}
	if got, err := e.srv.cfg.Homes.ReadExistingCredential(member, signinfile.CodexFile, signInFileLimit); err != nil || len(got) != 0 {
		t.Fatal("default was written")
	}
}

func TestCodexKeySaveRechecksAccountAndLogin(t *testing.T) {
	e := newLoginEnv(t)
	member := e.member.ID
	home, err := e.srv.cfg.Homes.Path(member)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, home, ".local/bin/codex", "fixture")
	if err := os.Chmod(filepath.Join(home, ".local/bin/codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, other := addMember(t, e.testEnv, "Other", domain.RoleCollaborator, false)
	seam := &codexKeySeam{}
	e.srv.cfg.LoginSignIns = seam
	p := protocol.AgentLoginAPIKeyParams{Agent: "codex", APIKey: "fabricated-input"}
	call := func(want string) {
		t.Helper()
		out, perr := e.call(t, member, protocol.MethodAgentLoginAPIKey, p)
		if want == "" {
			if perr != nil || string(out) != "{}" {
				t.Fatalf("save failed or returned data, error %v", perr)
			}
		} else if perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, want) {
			t.Fatalf("wanted conflict containing %q", want)
		}
	}
	checkFile := func(want string) {
		t.Helper()
		got, err := e.srv.cfg.Homes.ReadExistingCredential(member, signinfile.CodexFile, signInFileLimit)
		if err != nil || string(got) != want {
			t.Fatal("wrong credential saved")
		}
	}
	seam.inUseErr = errors.New("unread kept session")
	if _, perr := e.call(t, member, protocol.MethodAgentLoginAPIKey, p); perr == nil || perr.Message != "unread kept session" {
		t.Fatal("unread kept session should stop sign-in")
	}
	seam.inUseErr = nil
	writeFixture(t, home, signinfile.CodexFile, "")
	seam.stage = func() { seam.inUse = map[domain.RunID]domain.MemberID{"run-borrowing": member} }
	call("your Codex login path is in use by your sessions run-borrowing")
	checkFile("")
	seam.stage = func() { t.Fatal("staged while the mount was in use") }
	call("run-borrowing")
	seam.inUse = nil
	seam.stage = func() {}
	call("")
	const saved = `{"OPENAI_API_KEY":"fabricated-input"}`
	checkFile(saved)
	entries, listErr := e.db.ListAudit(t.Context(), store.AuditQuery{Member: member, Limit: 1})
	if listErr != nil || len(entries) != 1 || entries[0].Method != protocol.MethodAgentLoginAPIKey || entries[0].Target != "" || !entries[0].Security {
		t.Fatal("wrong default key audit")
	}
	p.APIKey = "next"
	seam.stage = func() { t.Fatal("vendor called before consent") }
	call("--replace")
	p.Replace = true
	seam.stage = func() { seam.inUse = map[domain.RunID]domain.MemberID{"run-teammate": other.ID} }
	call("in use")
	checkFile(saved)
	if _, perr := e.call(t, member, protocol.MethodAgentLoginCheck, protocol.AgentLoginParams{Agent: "codex"}); perr == nil || perr.Code != protocol.CodeConflict || strings.Contains(perr.Message, "run-teammate") || seam.agents[len(seam.agents)-1] != "codex" {
		t.Fatal("check must protect Codex without naming a teammate's session")
	}
	seam.inUse = nil
	seam.stage = func() { writeFixture(t, home, signinfile.CodexFile, "different") }
	call("changed")
	checkFile("different")
	seam.stage = func() {}
	call("")
	checkFile(`{"OPENAI_API_KEY":"next"}`)
}

func TestCodexSavedLoginKind(t *testing.T) {
	e := newLoginEnv(t)
	e.srv.cfg.LoginSignIns = &codexKeySeam{}
	member := e.member.ID
	_, other := addMember(t, e.testEnv, "Other", domain.RoleCollaborator, false)
	home, err := e.srv.cfg.Homes.Path(member)
	if err != nil {
		t.Fatal(err)
	}
	check := func(ctx context.Context, caller domain.MemberID, want string) {
		t.Helper()
		agents, listErr := e.srv.ListAgents(ctx, caller, member)
		if listErr != nil {
			t.Fatal(listErr)
		}
		raw, marshalErr := json.Marshal(agents)
		if marshalErr != nil || strings.Contains(string(raw), "fixture-marker") {
			t.Fatal("invalid or unsafe agent list")
		}
		if strings.Contains(string(raw), `"saved_login_kind"`) != (want != "") {
			t.Error("wrong presence of saved_login_kind")
		}
		found := false
		for _, row := range agents {
			if row.Name == "codex" {
				found = true
				if row.LoginKind != "device" || row.SavedLoginKind != want {
					t.Errorf("expected device login method and saved label %q", want)
				}
			} else if row.SavedLoginKind != "" {
				t.Error("unexpected saved login label")
			}
		}
		if !found {
			t.Error("missing Codex")
		}
	}
	ctx := t.Context()
	check(ctx, member, "")
	for _, tc := range []struct{ file, want string }{
		{`{"auth_mode":"fixture-marker","OPENAI_API_KEY":"fixture-marker"}`, ""},
		{`{"auth_mode":true,"OPENAI_API_KEY":"fixture-marker"}`, ""},
		{`{"auth_mode":"apikey","OPENAI_API_KEY":null}`, ""},
		{`{"auth_mode":"chatgpt","OPENAI_API_KEY":null,"tokens":{"access_token":"fixture-marker","refresh_token":"fixture-marker"}}`, "ChatGPT sign-in"},
		{`{"auth_mode":"apikey","OPENAI_API_KEY":"fixture-marker","tokens":null}`, "API key"},
	} {
		writeFixture(t, home, signinfile.CodexFile, tc.file)
		check(ctx, member, tc.want)
	}
	if agents, listErr := e.srv.ListAgents(ctx, other.ID, member); !errors.Is(listErr, permissions.ErrDenied) || len(agents) != 0 {
		t.Fatalf("another member's agents: got %d entries, %v; want denied", len(agents), listErr)
	}
	check(domain.WithVia(ctx, "Slack"), member, "")
}
