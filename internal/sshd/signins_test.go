package sshd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"filippo.io/age"
	"filippo.io/age/armor"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/linear/api"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/portable"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/push"
	"github.com/3xDevOps/cloudfield/internal/signinfile"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// informPush is a PushService that records what Inform was told. While
// failing is set it cannot reach the member's devices from its store, and
// while slackFailing is set Slack refuses the notice.
type informPush struct {
	PushService
	mu           sync.Mutex
	told         []push.Notice
	failing      bool
	slackFailing bool
}

func (p *informPush) Inform(_ context.Context, _ domain.MemberID, topic string, n push.Notice) (sinkErr, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failing {
		return nil, errors.New("push service unreachable in this test")
	}
	p.told = append(p.told, push.Notice{Title: topic + ": " + n.Title, Body: n.Body})
	if p.slackFailing {
		return errors.New("slack unreachable in this test"), nil
	}
	return nil, nil
}

func (p *informPush) notices() []push.Notice {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.told)
}

func writeFixture(t *testing.T, dir, rel, content string) {
	t.Helper()
	path := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A member's sign-ins file holds the named fields of the logins at their
// own login places and nothing else of those files, encrypted to their
// passphrase at work factor 18. A Console sign-in, another agent's login,
// a Console added login and the placeholder of a teammate's shared account
// are left out or skipped. Only the member in person, with the right to
// launch sessions, gets one; each file is audited by its SHA-256 as a
// security entry and announced to the member before it is returned, and
// no error of a failed export holds the passphrase.
func TestMemberSignInsExportCarriesNamedFieldsOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	data := t.TempDir()
	homes, err := memberhome.New(filepath.Join(data, "homes"), filepath.Join(data, "caches"), nil)
	if err != nil {
		t.Fatal(err)
	}
	logins, err := memberhome.NewLogins(filepath.Join(data, "logins"))
	if err != nil {
		t.Fatal(err)
	}
	keys := api.NewKeys(filepath.Join(data, "linear"))
	notices := &informPush{}
	e := newTestEnv(t, func(c *Config) {
		c.Homes, c.Logins = homes, logins
		c.Services.Linear = &api.Service{Keys: keys}
		c.Services.Push = notices
	})
	aliceKey, alice := addMember(t, e, "Alice", domain.RoleCollaborator, false)
	bobKey, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	caraKey, cara := addMember(t, e, "Cara", domain.RoleCollaborator, false)
	vicKey, _ := addMember(t, e, "Vic", domain.RoleViewer, false)

	home, err := homes.Path(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, home, ".claude/.credentials.json", `{"claudeAiOauth":{"accessToken":"made-up-claude-access","refreshToken":"made-up-claude-refresh",`+
		`"subscriptionType":"max","SubscriptionType":"made-up-variant","scopes":["user:inference"],"rateLimitTier":{"made-up-nested":"x"},"gatewayUrl":"https://made-up-gateway-url.example"},"mcpOAuth":{"srv":{"accessToken":"made-up-mcp"}}}`)
	writeFixture(t, home, ".claude.json", `{"oauthAccount":{"emailAddress":"alice@example.com","organizationUuid":"org-test","organizationName":"Test Org"}}`)
	writeFixture(t, home, ".config/anthropic/configs/default.json", `{"authentication":{"type":"user_oauth"}}`)
	writeFixture(t, home, ".config/anthropic/credentials/default.json", `{"refresh_token":"made-up-console"}`)
	writeFixture(t, home, ".codex/auth.json", `{"auth_mode":"apikey","OPENAI_API_KEY":"made-up-codex-key","tokens":{"refresh_token":"made-up-codex-refresh"},`+
		`"last_refresh":["made-up-nested-codex"],"model_provider":"made-up-gateway"}`)
	writeFixture(t, home, ".config/gh/hosts.yml", "github.com:\n  user: octo-test\n  oauth_token: made-up-gh\n  git_protocol: https\n  extra_key: made-up-extra\n"+
		"ghe.example.com:\n  user: other\n  oauth_token: made-up-ghe\n")
	writeFixture(t, home, ".copilot/config.json", `{"made-up":"copilot"}`)
	if err = keys.Put(alice.ID, "made-up-linear"); err != nil {
		t.Fatal(err)
	}
	for name, def := range map[string]string{"cursor-test": `{"CredentialPaths":["~/.cursor-test/auth.json"]}`, "nologin-test": `{}`} {
		if err = e.db.UpsertHarnessDefinition(ctx, &store.HarnessDefinition{MemberID: alice.ID, Name: name, Definition: []byte(def)}); err != nil {
			t.Fatal(err)
		}
	}
	added := func(id domain.LoginID, name, credentials string, identity memberhome.LoginIdentity) string {
		dir, addErr := logins.Add(alice.ID, signinfile.Claude, id)
		if addErr != nil {
			t.Fatal(addErr)
		}
		writeFixture(t, dir, memberhome.LoginCredentials, credentials)
		if addErr = logins.Settle(alice.ID, signinfile.Claude, id, identity); addErr != nil {
			t.Fatal(addErr)
		}
		if _, addErr = e.db.AddAgentLogin(ctx, domain.AgentLogin{MemberID: alice.ID, Agent: signinfile.Claude, ID: id, Name: name, CreatedAt: time.Now()}, ""); addErr != nil {
			t.Fatal(addErr)
		}
		return dir
	}
	work := added("lgn-work", "work", `{"claudeAiOauth":{"refreshToken":"made-up-work-refresh","clientId":"made-up-client"},"pluginSecrets":"made-up-plugin"}`,
		memberhome.LoginIdentity{Kind: memberhome.LoginSubscription, Plan: "team", Email: "alice@example.com", OrganizationID: "org-work", OrganizationName: "Work Org"})
	writeFixture(t, work+".replaced", "lgn-old/credentials.json", `{"claudeAiOauth":{"refreshToken":"made-up-replaced"}}`)
	added("lgn-ops", "ops", "", memberhome.LoginIdentity{Kind: memberhome.LoginConsole})
	bobHome, err := homes.Path(bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, bobHome, ".claude/.credentials.json", "")
	writeFixture(t, bobHome, ".codex/auth.json", `{"auth_mode":"bedrock_iam","tokens":{"refresh_token":"made-up-bedrock"}}`)

	aliceC := controlAs(t, e, aliceKey)
	var dry protocol.MemberSignInsExportResult
	if err = aliceC.Call(protocol.MethodMemberSignInsExport, protocol.MemberSignInsExportParams{DryRun: true}, &dry); err != nil {
		t.Fatal(err)
	}
	wantSignIns := []protocol.MemberSignIn{
		{Agent: "claude", Login: "default", Kind: "subscription", Account: "max, alice@example.com, Test Org", Moves: true, Dropped: 4},
		{Agent: "claude", Login: "work", Kind: "subscription", Account: "team, alice@example.com, Work Org", Moves: true, Dropped: 1},
		{Agent: "codex", Login: "default", Kind: "API key", Dropped: 3},
		{Agent: "github", Login: "octo-test", Kind: "gh token", Dropped: 2},
		{Agent: "linear", Login: "default", Kind: "API key"},
	}
	if dry.Content != nil || dry.SHA256 != "" || !slices.Equal(dry.SignIns, wantSignIns) {
		t.Fatalf("dry run = %+v, want sign-ins %+v", dry, wantSignIns)
	}
	var leftOut []string
	for _, l := range dry.LeftOut {
		leftOut = append(leftOut, l.Item)
		if l.Item == `Claude Code login "ops"` && !strings.HasPrefix(l.Reason, "a Console sign-in") {
			t.Fatalf("the Console login is left out as %q", l.Reason)
		}
	}
	if want := []string{"Claude Code Console sign-in", `Claude Code login "ops"`, "cursor-test", "copilot", "your assistant's sign-in, if any", "your commit signing key"}; !slices.Equal(leftOut, want) {
		t.Fatalf("left out %q, want %q", leftOut, want)
	}
	if len(notices.notices()) != 0 {
		t.Fatalf("a dry run told the member %+v", notices.notices())
	}

	const short = "made-up-short"
	if err = aliceC.Call(protocol.MethodMemberSignInsExport, protocol.MemberSignInsExportParams{Passphrase: short}, nil); rpcCode(err) != protocol.CodeInvalidParams || strings.Contains(err.Error(), short) {
		t.Fatalf("a 13-character passphrase = %v, want invalid params without it", err)
	}
	const pass = "made-up-passphrase-for-this-test"
	notices.mu.Lock()
	notices.failing = true
	notices.mu.Unlock()
	err = aliceC.Call(protocol.MethodMemberSignInsExport, protocol.MemberSignInsExportParams{Passphrase: pass}, nil)
	if err == nil || strings.Contains(err.Error(), pass) || !strings.Contains(err.Error(), "push service unreachable") {
		t.Fatalf("an export the member cannot be told of = %v, want refused without the passphrase", err)
	}
	notices.mu.Lock()
	notices.failing, notices.slackFailing = false, true
	notices.mu.Unlock()
	e.srv.sealing <- struct{}{}
	var res protocol.MemberSignInsExportResult
	done := make(chan error, 1)
	go func() {
		done <- aliceC.Call(protocol.MethodMemberSignInsExport, protocol.MemberSignInsExportParams{Passphrase: pass}, &res)
	}()
	for e.srv.sealWaiting.Load() != 1 {
		select {
		case err = <-done:
			t.Fatalf("an export while another is encrypted = %v, want it to wait its turn", err)
		case <-time.After(time.Millisecond):
		}
	}
	if len(e.srv.sealing) != 1 {
		t.Fatal("an export took the encryption slot it should have waited for")
	}
	<-e.srv.sealing
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(res.Content)
	if res.SHA256 != hex.EncodeToString(sum[:]) || res.Size != len(res.Content) || !bytes.HasPrefix(res.Content, []byte(armor.Header)) ||
		!slices.Equal(res.SignIns, wantSignIns) || res.SlackError != "slack unreachable in this test" {
		t.Fatalf("export while Slack fails = %+v, want the file and Slack's error", res)
	}
	id, err := age.NewScryptIdentity(pass)
	if err != nil {
		t.Fatal(err)
	}
	id.SetMaxWorkFactor(signinfile.WorkFactor)
	r, err := age.Decrypt(armor.NewReader(bytes.NewReader(res.Content)), id)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	var payload signinfile.Payload
	if err = json.Unmarshal(plain, &payload); err != nil || payload.Format != signinfile.Format || len(payload.SignIns) != 5 {
		t.Fatalf("payload %s, %v", plain, err)
	}
	for _, want := range []string{"made-up-claude-refresh", `"scopes":["user:inference"]`, "made-up-work-refresh", "made-up-client", "made-up-codex-key", "made-up-gh", "made-up-linear", "Work Org", `"slot":"work"`} {
		if !strings.Contains(string(plain), want) {
			t.Errorf("the payload lacks %s:\n%s", want, plain)
		}
	}
	for _, leak := range []string{"made-up-variant", "made-up-codex-refresh", "made-up-nested", "made-up-mcp", "made-up-plugin", "made-up-gateway", "made-up-ghe", "made-up-replaced", "made-up-console", "made-up-gateway-url", "made-up-extra", "copilot", string(alice.ID), home, data} {
		if strings.Contains(string(plain), leak) {
			t.Errorf("the payload holds %q:\n%s", leak, plain)
		}
	}
	if told := notices.notices(); len(told) != 1 || told[0].Title != "sign-ins: Your sign-ins were exported" ||
		!strings.Contains(told[0].Body, "from a cloudfield client (the CLI, the desktop app or cloudfield gui)") {
		t.Fatalf("told %+v, want one notice of the export", told)
	}

	var none protocol.MemberSignInsExportResult
	if err = controlAs(t, e, bobKey).Call(protocol.MethodMemberSignInsExport, protocol.MemberSignInsExportParams{DryRun: true}, &none); err != nil || len(none.SignIns) != 0 || len(none.LeftOut) != 3 ||
		none.LeftOut[0] != (portable.LeftOut{Item: "codex", Reason: "its auth_mode is neither chatgpt nor apikey; " + signInAgain}) {
		t.Fatalf("a placeholder for a shared account and an unsupported Codex mode = %+v, %v; want no sign-in, Codex and the fixed two left out", none, err)
	}
	if err = controlAs(t, e, caraKey).Call(protocol.MethodMemberSignInsExport, protocol.MemberSignInsExportParams{DryRun: true}, &none); err != nil || len(none.SignIns) != 0 {
		t.Fatalf("a member with no home = %+v, %v; want no sign-in", none, err)
	}
	if _, err = os.Lstat(filepath.Join(data, "homes", string(cara.ID))); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a dry run made a home: %v", err)
	}
	if err = controlAs(t, e, vicKey).Call(protocol.MethodMemberSignInsExport, protocol.MemberSignInsExportParams{DryRun: true}, nil); rpcCode(err) != protocol.CodeDenied {
		t.Fatalf("a viewer's export = %v, want denied", err)
	}
	raw := json.RawMessage(`{"passphrase":"` + pass + `"}`)
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: alice.ID}, "con-test", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	for name, call := range map[string]func() *protocol.Error{
		"a connector": func() *protocol.Error {
			_, perr := connector.Call(ctx, protocol.MethodMemberSignInsExport, raw)
			return perr
		},
		"an app": func() *protocol.Error {
			_, perr := e.srv.Local(alice.ID).Call(domain.WithVia(ctx, "Slack"), protocol.MethodMemberSignInsExport, raw)
			return perr
		},
		"the assistant": func() *protocol.Error {
			_, perr := e.srv.AssistantLocal(alice.ID).Call(ctx, protocol.MethodMemberSignInsExport, raw)
			return perr
		},
	} {
		if perr := call(); perr == nil || perr.Code != protocol.CodeDenied || strings.Contains(perr.Message, pass) {
			t.Fatalf("an export by %s = %v, want denied", name, perr)
		}
	}
	if len(notices.notices()) != 1 {
		t.Fatalf("refused exports told the member %+v", notices.notices())
	}

	entries, err := e.db.ListAudit(ctx, store.AuditQuery{Member: alice.ID, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	var got []*store.AuditEntry
	for _, entry := range entries {
		if entry.Method == protocol.MethodMemberSignInsExport {
			if strings.Contains(entry.Target, pass) {
				t.Fatalf("an audit entry holds the passphrase: %+v", entry)
			}
			got = append(got, entry)
		}
	}
	// Newest first: the assistant's, the app's and the connector's
	// refusals, the file, the refusal the member could not be told of, the
	// short passphrase and the dry run.
	if len(got) != 7 || got[3].Target != res.SHA256 || !got[3].Security || got[3].Via != ViaCLI || got[3].Code != 0 ||
		slices.ContainsFunc(slices.Delete(slices.Clone(got), 3, 4), func(a *store.AuditEntry) bool { return a.Security || a.Target != "" }) {
		t.Fatalf("audit entries = %+v, want seven, the file's alone a security entry by its SHA-256", got)
	}
}

// auditFails is a store whose audit history refuses every entry.
type auditFails struct {
	store.Store
	store.HandoffOutboxStore
}

func (auditFails) AddAudit(context.Context, *store.AuditEntry) error {
	return errors.New("audit history unwritable in this test")
}

func (auditFails) ListAudit(context.Context, store.AuditQuery) ([]*store.AuditEntry, error) {
	return nil, nil
}

// A sign-ins file whose security entry cannot be written is not returned.
func TestMemberSignInsExportNeedsItsAuditEntry(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	homes, err := memberhome.New(filepath.Join(data, "homes"), filepath.Join(data, "caches"), nil)
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t, func(c *Config) {
		c.Homes = homes
		c.Store = auditFails{Store: c.Store, HandoffOutboxStore: c.Store.(store.HandoffOutboxStore)}
	})
	key, alice := addMember(t, e, "Alice", domain.RoleCollaborator, false)
	home, err := homes.Path(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, home, signinfile.ClaudeFile, `{"claudeAiOauth":{"refreshToken":"made-up-refresh"}}`)
	const pass = "made-up-passphrase-for-this-test"
	var res protocol.MemberSignInsExportResult
	err = controlAs(t, e, key).Call(protocol.MethodMemberSignInsExport, protocol.MemberSignInsExportParams{Passphrase: pass}, &res)
	if err == nil || !strings.Contains(err.Error(), "audit history unwritable") || strings.Contains(err.Error(), pass) || res.Content != nil {
		t.Fatalf("an export with no audit entry = %v, %d bytes; want refused, no file", err, len(res.Content))
	}
}

// Codex's kind is the login Codex uses, and needs that login's key or
// token.
func TestCodexKindFollowsCodex(t *testing.T) {
	for file, want := range map[string]string{
		`{"auth_mode":"apikey","OPENAI_API_KEY":"made-up-key","tokens":{}}`:     "API key",
		`{"OPENAI_API_KEY":"made-up-key","tokens":{}}`:                          "API key",
		`{"OPENAI_API_KEY":"made-up-key","tokens":{"refresh_token":"made-up"}}`: "API key",
		`{"auth_mode":"chatgpt","OPENAI_API_KEY":"made-up-key","tokens":{}}`:    "",
		`{"auth_mode":"chatgpt","tokens":{"refresh_token":"made-up"}}`:          "ChatGPT sign-in",
		`{"tokens":{"access_token":"made-up"}}`:                                 "ChatGPT sign-in",
		`{"auth_mode":"apikey","tokens":{"refresh_token":"made-up"}}`:           "",
		`{"tokens":{}}`: "",
	} {
		fields, _, err := signinfile.Keep([]byte(file), signinfile.Fields[signinfile.CodexFile])
		if err != nil {
			t.Fatal(err)
		}
		unused := map[string]string{"API key": "tokens", "ChatGPT sign-in": "OPENAI_API_KEY"}[want]
		if got, moves, other := codexKind(fields); got != want || moves != (want == "ChatGPT sign-in") || other != unused {
			t.Errorf("%s = %q, %v, %q; want %q, unused %q", file, got, moves, other, want, unused)
		}
	}
}
