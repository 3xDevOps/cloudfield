package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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

// importSeam answers what an import asks of the scheduler: the sessions on
// the member's home or default login, and the added logins it imports,
// refusing the names in kept as the scheduler refuses a login the member
// has.
type importSeam struct {
	LoginSignIns
	mu    sync.Mutex
	use   scheduler.HomeUse
	kept  map[string]bool
	added []importedLogin
	// asked counts HomeInUse calls; from the busyFrom-th on, a session
	// run-made-up-late mounts the home too.
	asked, busyFrom int
}

func (f *importSeam) HomeInUse(context.Context, domain.MemberID) (scheduler.HomeUse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++
	if f.busyFrom > 0 && f.asked >= f.busyFrom {
		return scheduler.HomeUse{Sessions: map[domain.RunID]domain.MemberID{"run-made-up-late": "mem-made-up"}}, nil
	}
	return f.use, nil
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

// importEnv is a server with homes, added logins, Linear behind a
// stand-in API that accepts any key, and notices, for one member.
type importEnv struct {
	*testEnv
	homes   *memberhome.Manager
	keys    *api.Keys
	notices *informPush
	seam    *importSeam
	member  *domain.Member
	home    string
	c       *protocol.Client
	// linearCheck runs while Linear checks a key.
	linearCheck atomic.Pointer[func()]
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
	env := &importEnv{}
	linearAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hook := env.linearCheck.Load(); hook != nil {
			(*hook)()
		}
		_, _ = w.Write([]byte(`{"data":{"viewer":{"name":"Alice L","organization":{"name":"Acme","urlKey":"acme"},"assignedIssues":{"nodes":[]}}}}`))
	}))
	t.Cleanup(linearAPI.Close)
	keys := api.NewKeys(filepath.Join(data, "linear"))
	notices, seam := &informPush{}, &importSeam{kept: map[string]bool{}}
	e := newTestEnv(t, func(c *Config) {
		c.Homes, c.Logins, c.LoginSignIns = homes, logins, seam
		c.Services.Linear = &api.Service{Keys: keys, Client: &api.Client{URL: linearAPI.URL, HTTP: linearAPI.Client()}}
		c.Services.Push = notices
	})
	key, alice := addMember(t, e, "Alice", domain.RoleCollaborator, false)
	home, err := homes.Path(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	*env = importEnv{testEnv: e, homes: homes, keys: keys, notices: notices, seam: seam, member: alice, home: home, c: controlAs(t, e, key)}
	return env
}

// preview is the server's preview of importing content.
const importPass = "made-up-passphrase-for-this-test"

func (e *importEnv) preview(t *testing.T, content []byte, overwrite bool) protocol.MemberSignInsImportResult {
	t.Helper()
	var out protocol.MemberSignInsImportResult
	if err := e.c.Call(protocol.MethodMemberSignInsImport, protocol.MemberSignInsImportParams{Content: content, Passphrase: importPass, Overwrite: overwrite, DryRun: true}, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// confirm imports content with the plan of a preview.
func (e *importEnv) confirm(content []byte, overwrite bool, plan string) (protocol.MemberSignInsImportResult, error) {
	var out protocol.MemberSignInsImportResult
	err := e.c.Call(protocol.MethodMemberSignInsImport, protocol.MemberSignInsImportParams{Content: content, Passphrase: importPass, Overwrite: overwrite, Plan: plan}, &out)
	return out, err
}

// spareDrops counts the calls that ended the spares of a member.
func (e *importEnv) spareDrops() int {
	e.runs.mu.Lock()
	defer e.runs.mu.Unlock()
	n := 0
	for _, call := range e.runs.calls {
		if strings.HasPrefix(call, "drop-spares:") {
			n++
		}
	}
	return n
}

func signInOutcomes(res protocol.MemberSignInsImportResult) []string {
	var out []string
	for _, s := range res.SignIns {
		out = append(out, s.Agent+" "+s.Login+" "+s.Outcome+" "+s.Reason)
	}
	return out
}

// A file cloudfield export --logins made on one server imports on another:
// each home login is written at its place, an added Claude Code login is
// only added, Linear is connected, and a sign-in already there is kept.
// Nothing is written before the confirmed call, which carries the
// preview's plan; the member is told, and the import audited as a security
// entry by the file's SHA-256, before anything is written.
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
	writeFixture(t, to.home, signinfile.GitHubFile, "ghe.example.com:\n    user: other\n    oauth_token: made-up-ghe\n")
	if err = to.c.Call(protocol.MethodMemberSignInsImport, protocol.MemberSignInsImportParams{Content: exported.Content, Passphrase: "made-up-wrong-passphrase", DryRun: true}, nil); rpcCode(err) != protocol.CodeInvalidParams ||
		!strings.Contains(err.Error(), signinfile.ErrOpen.Error()) || strings.Contains(err.Error(), "made-up") {
		t.Fatalf("a wrong passphrase = %v, want refused without it", err)
	}
	preview := to.preview(t, exported.Content, false)
	want := []string{
		"claude default write ",
		"claude work add ",
		"codex default skip you are signed in here; --overwrite replaces it",
		"github octo-test write ",
		"linear default connect ",
	}
	if got := signInOutcomes(preview); !slices.Equal(got, want) || preview.SHA256 != exported.SHA256 || len(preview.Plan) != 64 ||
		preview.SignIns[1].Account != "team, alice@example.com, Work Org" || !preview.SignIns[0].Moves || preview.SignIns[2].Moves {
		t.Fatalf("preview = %q (%+v), want %q", got, preview, want)
	}
	if _, err = os.Stat(filepath.Join(to.home, signinfile.ClaudeFile)); !os.IsNotExist(err) || len(to.seam.added) != 0 || len(to.notices.notices()) != 0 {
		t.Fatalf("a preview wrote: %v, added %+v, told %+v", err, to.seam.added, to.notices.notices())
	}

	res, err := to.confirm(exported.Content, false, preview.Plan)
	if err != nil {
		t.Fatal(err)
	}
	if got := signInOutcomes(res); !slices.Equal(got, want) {
		t.Fatalf("import = %q, want %q", got, want)
	}
	claude, err := os.ReadFile(filepath.Join(to.home, signinfile.ClaudeFile))
	if err != nil || !strings.Contains(string(claude), "made-up-claude-refresh") || strings.Contains(string(claude), "made-up-mcp") {
		t.Fatalf("~/%s = %s, %v; want the named fields alone", signinfile.ClaudeFile, claude, err)
	}
	if info, statErr := os.Stat(filepath.Join(to.home, signinfile.ClaudeFile)); statErr != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("a new login file: %v, %v; want mode 0600", info, statErr)
	}
	if codex, _ := os.ReadFile(filepath.Join(to.home, signinfile.CodexFile)); string(codex) != codexHere {
		t.Fatalf("the Codex login here became %s; want it kept", codex)
	}
	hosts, err := os.ReadFile(filepath.Join(to.home, signinfile.GitHubFile))
	if err != nil || !strings.Contains(string(hosts), "made-up-gh") || !strings.Contains(string(hosts), "made-up-ghe") {
		t.Fatalf("hosts.yml = %s, %v; want github.com set and the other host kept", hosts, err)
	}
	if key, keyErr := to.keys.Get(to.member.ID); keyErr != nil || key != "made-up-linear" {
		t.Fatalf("Linear key = %q, %v", key, keyErr)
	}
	if len(to.seam.added) != 1 || to.seam.added[0].name != "work" || !strings.Contains(to.seam.added[0].credentials, "made-up-work-refresh") ||
		to.seam.added[0].recorded != (memberhome.LoginIdentity{Email: work.Email, OrganizationID: work.OrganizationID, OrganizationName: work.OrganizationName}) {
		t.Fatalf("added %+v, want login work with the file's account", to.seam.added)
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
		protocol.MethodMemberSignInsImport + " " + exported.SHA256 + " true 0",
		protocol.MethodMemberSignInsImport + " " + exported.SHA256 + " false 0",
		protocol.MethodMemberSignInsImport + " " + exported.SHA256 + " false " + fmt.Sprint(protocol.CodeInvalidParams),
	}
	if !slices.Equal(got, wantAudit) {
		t.Fatalf("audit = %q, want %q", got, wantAudit)
	}

	again := signInOutcomes(to.preview(t, exported.Content, false))
	if want := []string{
		"claude default skip you are signed in here; --overwrite replaces it",
		`claude work skip you have a login named "work": ` + scheduler.ErrLoginKept.Error(),
		"codex default skip you are signed in here; --overwrite replaces it",
		"github octo-test skip you are signed in here; --overwrite replaces it",
		"linear default skip you connected Linear here; --overwrite replaces the key",
	}; !slices.Equal(again, want) {
		t.Fatalf("the same file again = %q, want %q", again, want)
	}
}

// What the server would do is bound to the preview: a write whose plan no
// longer holds is refused and writes nothing. --overwrite replaces a home
// login in place only while no container mounts the member's logins.
func TestSignInsImportOverwritesOnlyWhatNothingMounts(t *testing.T) {
	t.Parallel()
	e := newImportEnv(t)
	sealed, err := signinfile.Seal(signinfile.Payload{Format: signinfile.Format, ExportedAt: time.Now(), SignIns: []signinfile.SignIn{
		{Agent: signinfile.Claude, Slot: signinfile.DefaultSlot, Fields: map[string]json.RawMessage{"claudeAiOauth": json.RawMessage(`{"refreshToken":"made-up-imported"}`)}},
	}}, importPass)
	if err != nil {
		t.Fatal(err)
	}
	here := `{"claudeAiOauth":{"refreshToken":"made-up-here"},"mcpOAuth":{"srv":"made-up-kept"}}`
	writeFixture(t, e.home, signinfile.ClaudeFile, here)
	file := filepath.Join(e.home, signinfile.ClaudeFile)
	// A container's mount of the file holds its inode as this does.
	mount, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mount.Close() }()
	stale := e.preview(t, sealed, true)
	e.seam.mu.Lock()
	e.seam.use = scheduler.HomeUse{
		Sessions: map[domain.RunID]domain.MemberID{"run-made-up-own": e.member.ID, "run-made-up-mate": "mem-made-up-mate"},
		SignIns:  []domain.LoginID{"lgn-made-up-signin"},
		Spares:   1,
	}
	e.seam.mu.Unlock()
	if _, err = e.confirm(sealed, true, stale.Plan); rpcCode(err) != protocol.CodeConflict {
		t.Fatalf("an import whose plan changed = %v, want a conflict", err)
	}
	mounted := e.preview(t, sealed, true)
	if got := signInOutcomes(mounted); !slices.Equal(got, []string{"claude default skip in use by your sessions run-made-up-own and the sign-in of your login lgn-made-up-signin and 1 of your teammates' sessions on your account; end them to overwrite it"}) {
		t.Fatalf("an overwrite while sessions mount the login = %q", got)
	}
	if _, err = e.confirm(sealed, true, mounted.Plan); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(file); string(data) != here || len(e.notices.notices()) != 1 {
		t.Fatalf("~/%s = %s after an import that skipped it", signinfile.ClaudeFile, data)
	}

	// A spare does not block the preview; the write ends it first.
	e.seam.mu.Lock()
	e.seam.use = scheduler.HomeUse{Spares: 1}
	e.seam.mu.Unlock()
	free := e.preview(t, sealed, true)
	if got := signInOutcomes(free); !slices.Equal(got, []string{"claude default write "}) || e.spareDrops() != 0 {
		t.Fatalf("an overwrite only a spare mounts = %q, %d spare drops; want a write and none dropped by a preview", got, e.spareDrops())
	}
	// A session that starts to mount the home after the plan is seen under
	// the lock: the write leaves the login as it is.
	e.seam.mu.Lock()
	e.seam.use, e.seam.busyFrom = scheduler.HomeUse{}, e.seam.asked+2
	e.seam.mu.Unlock()
	late, err := e.confirm(sealed, true, free.Plan)
	if err != nil || len(late.SignIns) != 1 || late.SignIns[0].Outcome != protocol.SignInFailed || !strings.HasSuffix(late.SignIns[0].Reason, ": in use by 1 of your teammates' sessions on your account; end them to overwrite it") {
		t.Fatalf("an overwrite of a login mounted after the plan = %+v, %v; want it failed as in use", late.SignIns, err)
	}
	if data, _ := os.ReadFile(file); string(data) != here || e.spareDrops() != 1 {
		t.Fatalf("~/%s = %s, %d spare drops; want it kept and the spares ended once", signinfile.ClaudeFile, data, e.spareDrops())
	}
	e.seam.mu.Lock()
	e.seam.busyFrom = 0
	e.seam.mu.Unlock()
	free = e.preview(t, sealed, true)
	if _, err = e.confirm(sealed, true, free.Plan); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(io.NewSectionReader(mount, 0, 1<<20))
	if err != nil || !strings.Contains(string(data), "made-up-imported") || !strings.Contains(string(data), "made-up-kept") || strings.Contains(string(data), "made-up-here") {
		t.Fatalf("the mounted ~/%s reads %s, %v; want the imported login written into the same file, its other fields kept", signinfile.ClaudeFile, data, err)
	}
}

// A file naming a field not on the lists is refused whole before anything
// is written, as is one over 1 MiB, which is not decrypted at all. Only
// the member in person, with the right to launch sessions, imports.
func TestSignInsImportRefusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newImportEnv(t)
	sealed, err := signinfile.Seal(signinfile.Payload{Format: signinfile.Format, ExportedAt: time.Now(), SignIns: []signinfile.SignIn{
		{Agent: signinfile.Linear, Slot: signinfile.DefaultSlot, Fields: map[string]json.RawMessage{"api_key": json.RawMessage(`"made-up-linear"`)}},
		{Agent: signinfile.Claude, Slot: signinfile.DefaultSlot, Fields: map[string]json.RawMessage{"claudeAiOauth": json.RawMessage(`{"refreshToken":"made-up","gatewayUrl":"made-up-url"}`)}},
	}}, importPass)
	if err != nil {
		t.Fatal(err)
	}
	for _, dry := range []bool{true, false} {
		err = e.c.Call(protocol.MethodMemberSignInsImport, protocol.MemberSignInsImportParams{Content: sealed, Passphrase: importPass, DryRun: dry, Plan: "made-up-plan"}, nil)
		if rpcCode(err) != protocol.CodeInvalidParams || !strings.Contains(err.Error(), `field "claudeAiOauth.gatewayUrl"`) || strings.Contains(err.Error(), "made-up") {
			t.Fatalf("a file with a gateway URL (dry run %v) = %v, want refused by the field's name", dry, err)
		}
	}
	if _, err = e.keys.Get(e.member.ID); err == nil || len(e.notices.notices()) != 0 {
		t.Fatal("a refused file connected Linear or told the member")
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
