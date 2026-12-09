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
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/linear/api"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/signinfile"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// importedLogin is one ImportLogin call that added a login.
type importedLogin struct {
	name        string
	credentials string
	recorded    memberhome.LoginIdentity
}

// importSeam answers what an import asks of the scheduler: the added
// logins it imports, refusing the names in kept as the scheduler refuses a
// login the member has.
type importSeam struct {
	LoginSignIns
	mu    sync.Mutex
	kept  map[string]bool
	added []importedLogin
}

func (f *importSeam) ImportLogin(_ context.Context, _ domain.MemberID, _, name string, credentials []byte, recorded memberhome.LoginIdentity, dryRun bool) (domain.AgentLogin, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.kept[name] {
		return domain.AgentLogin{}, fmt.Errorf("you have a login named %q: %w", name, scheduler.ErrLoginKept)
	}
	if !dryRun {
		f.added = append(f.added, importedLogin{name, string(credentials), recorded})
		f.kept[name] = true
	}
	return domain.AgentLogin{ID: domain.LoginID("lgn-" + name), Name: name}, nil
}

// importEnv is a server with homes, added logins, Linear keys and
// notices, for one member.
type importEnv struct {
	*testEnv
	homes   *memberhome.Manager
	keys    *api.Keys
	notices *informPush
	seam    *importSeam
	member  *domain.Member
	home    string
	c       *protocol.Client
}

func newImportEnv(t *testing.T) *importEnv {
	t.Helper()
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
	notices, seam := &informPush{}, &importSeam{kept: map[string]bool{}}
	e := newTestEnv(t, func(c *Config) {
		c.Homes, c.Logins, c.LoginSignIns = homes, logins, seam
		c.Services.Linear = &api.Service{Keys: keys}
		c.Services.Push = notices
		c.revalidateInterval = time.Hour
	})
	key, alice := addMember(t, e, "Alice", domain.RoleCollaborator, false)
	home, err := homes.Path(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	return &importEnv{testEnv: e, homes: homes, keys: keys, notices: notices, seam: seam, member: alice, home: home, c: controlAs(t, e, key)}
}

// preview is the server's preview of importing content.
const importPass = "made-up-passphrase-for-this-test"

func (e *importEnv) preview(t *testing.T, content []byte) protocol.MemberSignInsImportResult {
	t.Helper()
	var out protocol.MemberSignInsImportResult
	if err := e.c.Call(protocol.MethodMemberSignInsImport, protocol.MemberSignInsImportParams{Content: content, Passphrase: importPass, DryRun: true}, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// confirm imports content with the plan of a preview.
func (e *importEnv) confirm(content []byte, plan string) (protocol.MemberSignInsImportResult, error) {
	var out protocol.MemberSignInsImportResult
	err := e.c.Call(protocol.MethodMemberSignInsImport, protocol.MemberSignInsImportParams{Content: content, Passphrase: importPass, Plan: plan}, &out)
	return out, err
}

func signInOutcomes(res protocol.MemberSignInsImportResult) []string {
	var out []string
	for _, s := range res.SignIns {
		out = append(out, s.Agent+" "+s.Login+" "+s.Outcome+" "+s.Reason)
	}
	return out
}

// A file cloudfield export --logins made on one server imports on another:
// each Claude Code sign-in, the default one too, is only added as an added
// login, the Linear key is saved, and nothing in the home is written: Codex
// and GitHub are left out to be signed in again. Nothing is added before the
// confirmed call, which carries the preview's plan; the member is told,
// and the import audited as a security entry by the file's SHA-256, before
// anything is added.
func TestSignInsFileImportsOnAnotherServer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	from := newImportEnv(t)
	writeFixture(t, from.home, signinfile.ClaudeFile, `{"claudeAiOauth":{"refreshToken":"made-up-claude-refresh","subscriptionType":"max"},"mcpOAuth":{"srv":"made-up-mcp"}}`)
	writeFixture(t, from.home, ".claude.json", `{"oauthAccount":{"emailAddress":"alice@example.com","organizationUuid":"org-test","organizationName":"Test Org"}}`)
	writeFixture(t, from.home, signinfile.CodexFile, `{"auth_mode":"apikey","OPENAI_API_KEY":"made-up-codex-key"}`)
	writeFixture(t, from.home, signinfile.GitHubFile, "github.com:\n  user: octo-test\n  oauth_token: made-up-gh\n  git_protocol: https\n")
	if err := from.keys.Put(from.member.ID, "made-up-linear"); err != nil {
		t.Fatal(err)
	}
	dir, err := from.srv.cfg.Logins.Add(from.member.ID, signinfile.Claude, "lgn-work")
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, dir, memberhome.LoginCredentials, `{"claudeAiOauth":{"refreshToken":"made-up-work-refresh","subscriptionType":"team"}}`)
	work := memberhome.LoginIdentity{Kind: memberhome.LoginSubscription, Plan: "team", Email: "alice@example.com", OrganizationID: "org-work", OrganizationName: "Work Org"}
	if err = from.srv.cfg.Logins.Settle(from.member.ID, signinfile.Claude, "lgn-work", work); err != nil {
		t.Fatal(err)
	}
	if _, err = from.db.AddAgentLogin(ctx, domain.AgentLogin{MemberID: from.member.ID, Agent: signinfile.Claude, ID: "lgn-work", Name: "work", CreatedAt: time.Now()}, ""); err != nil {
		t.Fatal(err)
	}
	var dry, exported protocol.MemberSignInsExportResult
	if err = from.c.Call(protocol.MethodMemberSignInsExport, protocol.MemberSignInsExportParams{DryRun: true}, &dry); err != nil {
		t.Fatal(err)
	}
	if err = from.c.Call(protocol.MethodMemberSignInsExport, protocol.MemberSignInsExportParams{Passphrase: importPass, Inventory: dry.Inventory}, &exported); err != nil {
		t.Fatal(err)
	}

	to := newImportEnv(t)
	codexHere := `{"auth_mode":"chatgpt","tokens":{"refresh_token":"made-up-here"}}`
	writeFixture(t, to.home, signinfile.CodexFile, codexHere)
	hostsHere := "ghe.example.com:\n    user: other\n    oauth_token: made-up-ghe\n"
	writeFixture(t, to.home, signinfile.GitHubFile, hostsHere)
	if err = to.c.Call(protocol.MethodMemberSignInsImport, protocol.MemberSignInsImportParams{Content: exported.Content, Passphrase: "made-up-wrong-passphrase", DryRun: true}, nil); rpcCode(err) != protocol.CodeInvalidParams ||
		!strings.Contains(err.Error(), signinfile.ErrOpen.Error()) || strings.Contains(err.Error(), "made-up") {
		t.Fatalf("a wrong passphrase = %v, want refused without it", err)
	}
	preview := to.preview(t, exported.Content)
	want := []string{
		"claude imported add ",
		"claude work add ",
		"codex default skip " + "sign in again here: in cloudfield terminal, run codex login --with-api-key, which reads the key from stdin",
		"github octo-test skip " + "sign in again here: run cloudfield github connect",
		"linear default add ",
	}
	if got := signInOutcomes(preview); !slices.Equal(got, want) || preview.SHA256 != exported.SHA256 || len(preview.Plan) != 64 ||
		!slices.Equal(preview.SignInAgain, []string{signinfile.Codex, signinfile.GitHub}) ||
		preview.SignIns[1].Account != "team, alice@example.com, Work Org" || !preview.SignIns[0].Moves || preview.SignIns[2].Moves {
		t.Fatalf("preview = %q (%+v), want %q", got, preview, want)
	}
	if _, keyErr := to.keys.Get(to.member.ID); len(to.seam.added) != 0 || len(to.notices.notices()) != 0 || !errors.Is(keyErr, api.ErrNotConnected) {
		t.Fatalf("a preview added %+v, told %+v, Linear key read %v", to.seam.added, to.notices.notices(), keyErr)
	}

	res, err := to.confirm(exported.Content, preview.Plan)
	if err != nil {
		t.Fatal(err)
	}
	if got := signInOutcomes(res); !slices.Equal(got, want) {
		t.Fatalf("import = %q, want %q", got, want)
	}
	if _, err = os.Stat(filepath.Join(to.home, signinfile.ClaudeFile)); !os.IsNotExist(err) {
		t.Fatalf("~/%s was written: %v", signinfile.ClaudeFile, err)
	}
	if codex, _ := os.ReadFile(filepath.Join(to.home, signinfile.CodexFile)); string(codex) != codexHere {
		t.Fatalf("the Codex login here became %s; want it kept", codex)
	}
	if hosts, _ := os.ReadFile(filepath.Join(to.home, signinfile.GitHubFile)); string(hosts) != hostsHere {
		t.Fatalf("hosts.yml became %s; want it kept", hosts)
	}
	if key, keyErr := to.keys.Get(to.member.ID); key != "made-up-linear" || keyErr != nil {
		t.Fatalf("Linear key = %q, %v; want the file's imported", key, keyErr)
	}
	if len(to.seam.added) != 2 || to.seam.added[0].name != importedDefaultName || !strings.Contains(to.seam.added[0].credentials, "made-up-claude-refresh") ||
		strings.Contains(to.seam.added[0].credentials, "made-up-mcp") ||
		to.seam.added[0].recorded != (memberhome.LoginIdentity{Email: "alice@example.com", OrganizationID: "org-test", OrganizationName: "Test Org"}) ||
		to.seam.added[1].name != "work" || !strings.Contains(to.seam.added[1].credentials, "made-up-work-refresh") ||
		to.seam.added[1].recorded != (memberhome.LoginIdentity{Email: work.Email, OrganizationID: work.OrganizationID, OrganizationName: work.OrganizationName}) {
		t.Fatalf("added %+v, want the default login as %q and login work, each with the file's account and named fields alone", to.seam.added, importedDefaultName)
	}
	if told := to.notices.notices(); len(told) != 1 || told[0].Title != "sign-ins: Your sign-ins were imported" || !strings.Contains(told[0].Body, "from a cloudfield client. Not you?") ||
		len([]rune(told[0].Body)) > 240 {
		t.Fatalf("told %+v, want one notice of the import within 240 runes", told)
	}
	entries, err := to.db.ListAudit(ctx, store.AuditQuery{Member: to.member.ID, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, entry := range entries {
		if strings.Contains(entry.Target, importPass) {
			t.Fatalf("an audit entry holds the passphrase: %+v", entry)
		}
		got = append(got, fmt.Sprintf("%s %s %v %d", entry.Method, entry.Target, entry.Security, entry.Code))
	}
	wantAudit := []string{
		MethodAgentLoginAdded + " lgn-work true 0",
		MethodAgentLoginAdded + " lgn-imported true 0",
		protocol.MethodMemberSignInsImport + " " + exported.SHA256 + " true 0",
		protocol.MethodMemberSignInsImport + " " + exported.SHA256 + " false 0",
		protocol.MethodMemberSignInsImport + " " + exported.SHA256 + " false " + fmt.Sprint(protocol.CodeInvalidParams),
	}
	if !slices.Equal(got, wantAudit) {
		t.Fatalf("audit = %q, want %q", got, wantAudit)
	}

	again := signInOutcomes(to.preview(t, exported.Content))
	if want := []string{
		`claude imported skip you have a login named "imported": ` + scheduler.ErrLoginKept.Error(),
		`claude work skip you have a login named "work": ` + scheduler.ErrLoginKept.Error(),
		"codex default skip " + "sign in again here: in cloudfield terminal, run codex login --with-api-key, which reads the key from stdin",
		"github octo-test skip " + "sign in again here: run cloudfield github connect",
		"linear default skip " + linearKept,
	}; !slices.Equal(again, want) {
		t.Fatalf("the same file again = %q, want %q", again, want)
	}
}

// A file naming a field not on the lists is refused whole before anything
// is written, as is one over 1 MiB, which is not decrypted at all. Only
// the member in person, with the right to launch sessions, imports.
func TestSignInsImportRefusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newImportEnv(t)
	sealed := sealSignIns(t, signinfile.SignIn{Agent: signinfile.Claude, Slot: signinfile.DefaultSlot, Fields: map[string]json.RawMessage{"claudeAiOauth": json.RawMessage(`{"refreshToken":"made-up","gatewayUrl":"made-up-url"}`)}})
	var err error
	for _, dry := range []bool{true, false} {
		err = e.c.Call(protocol.MethodMemberSignInsImport, protocol.MemberSignInsImportParams{Content: sealed, Passphrase: importPass, DryRun: dry, Plan: "made-up-plan"}, nil)
		if rpcCode(err) != protocol.CodeInvalidParams || !strings.Contains(err.Error(), `field "claudeAiOauth.gatewayUrl"`) || strings.Contains(err.Error(), "made-up") {
			t.Fatalf("a file with a gateway URL (dry run %v) = %v, want refused by the field's name", dry, err)
		}
	}
	if len(e.notices.notices()) != 0 {
		t.Fatal("a refused file told the member")
	}
	if err = e.c.Call(protocol.MethodMemberSignInsImport, protocol.MemberSignInsImportParams{Content: make([]byte, signinfile.MaxFile+1), Passphrase: importPass, DryRun: true}, nil); rpcCode(err) != protocol.CodeInvalidParams ||
		!strings.Contains(err.Error(), "over the 1048576-byte limit") {
		t.Fatalf("a file over 1 MiB = %v, want refused", err)
	}

	vicKey, _ := addMember(t, e.testEnv, "Vic", domain.RoleViewer, false)
	raw := json.RawMessage(`{"passphrase":"` + importPass + `","dry_run":true}`)
	if err = controlAs(t, e.testEnv, vicKey).Call(protocol.MethodMemberSignInsImport, raw, nil); rpcCode(err) != protocol.CodeDenied {
		t.Fatalf("a viewer's import = %v, want denied", err)
	}
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	for name, call := range map[string]func() *protocol.Error{
		"a connector": func() *protocol.Error {
			_, perr := connector.Call(ctx, protocol.MethodMemberSignInsImport, raw)
			return perr
		},
		"an app": func() *protocol.Error {
			_, perr := e.srv.Local(e.member.ID).Call(domain.WithVia(ctx, "Slack"), protocol.MethodMemberSignInsImport, raw)
			return perr
		},
		"the assistant": func() *protocol.Error {
			_, perr := e.srv.AssistantLocal(e.member.ID).Call(ctx, protocol.MethodMemberSignInsImport, raw)
			return perr
		},
	} {
		if perr := call(); perr == nil || perr.Code != protocol.CodeDenied || strings.Contains(perr.Message, importPass) {
			t.Fatalf("an import by %s = %v, want denied", name, perr)
		}
	}
}
