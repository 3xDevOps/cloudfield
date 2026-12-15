package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	grants "github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	profilesvc "github.com/3xDevOps/cloudfield/internal/profile"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// envRuns is fakeRuns with an environment that runs or not and drafts
// recipe.
type envRuns struct {
	*fakeRuns
	mu      sync.Mutex
	running bool
	recipe  string
}

func (r *envRuns) set(running bool, recipe string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.running, r.recipe = running, recipe
}

func (r *envRuns) TerminalStatus(context.Context, domain.MemberID) (domain.TerminalStatus, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return domain.TerminalStatus{Running: r.running, SavedImage: "cloudfield-env:saved-1", Tabs: []string{"main"}}, nil
}

func (r *envRuns) DraftEnvironment(_ context.Context, member domain.MemberID) (string, error) {
	if err := r.record("env-draft:" + string(member)); err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.recipe, nil
}

const recipeA = "#!/bin/sh\nset -e\nsudo apt-get install -y ripgrep\n"

func newEnvironmentEnv(t *testing.T) (*testEnv, *envRuns, *memberhome.Manager) {
	t.Helper()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	runs := &envRuns{running: true, recipe: recipeA}
	e := newTestEnv(t, func(c *Config) {
		withProfiles(t)(c)
		c.Homes, c.Config, c.AssistantActions = homes, NewConfigBackend(homes, c.Store), true
		runs.fakeRuns = c.Runs.(*fakeRuns)
		c.Runs = runs
	})
	return e, runs, homes
}

func envCard(t *testing.T, e *testEnv, member domain.MemberID, p any) (protocol.DailyEnvironmentCardResult, *protocol.Error) {
	t.Helper()
	var card protocol.DailyEnvironmentCardResult
	raw, perr := e.srv.AssistantLocal(member).Call(t.Context(), protocol.MethodDailyEnvironmentCard, repoParams(t, p))
	if perr == nil {
		if err := json.Unmarshal(raw, &card); err != nil {
			t.Fatal(err)
		}
	}
	return card, perr
}

func mustEnvCard(t *testing.T, e *testEnv, p any) protocol.DailyEnvironmentCardResult {
	t.Helper()
	card, perr := envCard(t, e, e.member.ID, p)
	if perr != nil {
		t.Fatalf("card for %v: %+v", p, perr)
	}
	return card
}

// runEnvCard runs card's params as member's Assistant under a running
// card of those params.
func runEnvCard(t *testing.T, e *testEnv, member domain.MemberID, card protocol.DailyEnvironmentCardResult) (protocol.DailyEnvironmentResult, *protocol.Error) {
	t.Helper()
	shown, err := json.Marshal(protocol.AssistantConfirmation{Method: protocol.MethodDailyEnvironment, Params: card.Params, Daily: &card.Card})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	id := fmt.Sprintf("card-%d", now.UnixNano())
	if err = e.db.AddAssistantCard(t.Context(), &store.AssistantCard{ID: id, MemberID: member, Method: protocol.MethodDailyEnvironment, Params: string(card.Params),
		Card: string(shown), Origin: "{}", State: protocol.AssistantCardRunning, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	var out protocol.DailyEnvironmentResult
	raw, perr := e.srv.AssistantLocal(member).Call(grants.WithVoucher(t.Context(), grants.Voucher{Card: id}), protocol.MethodDailyEnvironment, card.Params)
	if perr == nil {
		if err = json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
	}
	return out, perr
}

func runsRecorded(e *testEnv, prefix string) []string {
	e.runs.mu.Lock()
	defer e.runs.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(e.runs.calls), func(c string) bool { return !strings.HasPrefix(c, prefix) })
}

func configFile(t *testing.T, homes *memberhome.Manager, member domain.MemberID, rel, content string) {
	t.Helper()
	old := ""
	if read, err := homes.ConfigRead(t.Context(), member, "claude", ".claude", rel, nil); err == nil {
		old = read.Revision
	}
	if _, err := homes.ConfigWrite(t.Context(), member, "claude", ".claude", rel, []byte(content), old, nil); err != nil {
		t.Fatal(err)
	}
}

func configContent(t *testing.T, homes *memberhome.Manager, member domain.MemberID) string {
	t.Helper()
	read, err := homes.ConfigRead(t.Context(), member, "claude", ".claude", "settings.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	return string(read.Content)
}

// TestDailyConfigCredentialPathRefused: a config or profile path where the
// home keeps a sign-in, by its place or by any shipped agent's credential
// name, is refused before any card.
func TestDailyConfigCredentialPathRefused(t *testing.T) {
	t.Parallel()
	e, _, _ := newEnvironmentEnv(t)
	if err := e.db.UpsertHarnessDefinition(t.Context(), &store.HarnessDefinition{MemberID: e.member.ID, Name: "homecfg",
		Definition: []byte(`{"Name":"homecfg","Executable":"homecfg","TUIArgs":["homecfg"],"HeadlessArgs":["homecfg"],"ProfileRoot":"/root"}`)}); err != nil {
		t.Fatal(err)
	}
	type target struct{ agent, path string }
	var cases []target
	for _, p := range memberhome.HomeCredentialPaths() {
		if strings.HasSuffix(p, "/") {
			p += "id_test"
		}
		cases = append(cases, target{"homecfg", p})
	}
	for _, name := range memberhome.ShippedDenyNames() {
		cases = append(cases, target{"claude", name}, target{"claude", "nested/" + name})
	}
	content := "made-up"
	for _, c := range cases {
		calls := map[string]protocol.DailyEnvironmentParams{
			"config_write": {Action: protocol.DailyEnvironmentConfigWrite, Agent: c.agent, Path: c.path, Content: &content},
		}
		if c.agent == "claude" {
			calls["profile_push"] = protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentProfilePush, Agent: c.agent,
				Files: []protocol.DailyEnvironmentFile{{Path: c.path, Content: content}}}
		}
		for action, p := range calls {
			_, perr := envCard(t, e, e.member.ID, p)
			if perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, c.path+" is where a sign-in is kept") {
				t.Errorf("%s of %s %s = %+v, want refused as a sign-in", action, c.agent, c.path, perr)
			}
		}
	}
}

// TestDailyProfilePushAllowSecretRefused: a profile push from the
// Assistant takes no allow_secret, paths or blobs, and a file the scanner
// flags is refused.
func TestDailyProfilePushAllowSecretRefused(t *testing.T) {
	t.Parallel()
	e, _, _ := newEnvironmentEnv(t)
	files := []map[string]any{{"path": "settings.json", "content": "{}\n"}}
	for field, value := range map[string]any{
		"allow_secret": []string{"settings.json"},
		"paths":        []map[string]any{{"path": "settings.json", "digest": "00"}},
		"blobs":        []map[string]any{{"digest": "00", "content": "e30K"}},
	} {
		_, perr := envCard(t, e, e.member.ID, map[string]any{"action": "profile_push", "agent": "claude", "files": files, field: value})
		if perr == nil || !strings.Contains(perr.Message, field) && !strings.Contains(perr.Message, "allowed to hold a secret") {
			t.Errorf("profile_push with %s = %+v, want refused", field, perr)
		}
	}
	_, perr := envCard(t, e, e.member.ID, map[string]any{"action": "profile_push", "agent": "claude", "allow_secret": []string{"settings.json"}, "files": files})
	if perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "Push it yourself with `cloudfield profile push --allow-secret`") {
		t.Errorf("allow_secret = %+v, want the person's command named", perr)
	}
	flagged := "-----BEGIN OPENSSH PRIVATE KEY-----\nmade-up\n-----END OPENSSH PRIVATE KEY-----\n"
	_, perr = envCard(t, e, e.member.ID, protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentProfilePush, Agent: "claude",
		Files: []protocol.DailyEnvironmentFile{{Path: "notes.md", Content: flagged}}})
	if perr == nil {
		t.Error("a profile push of a file the scanner flags made a card")
	}
}

// TestDailyAgentRegisterOverlapRefused: a definition whose profile_root
// or credential_paths is inside, or holds, a shipped agent's config folder
// or sign-in, or a credential the home keeps, is refused before any card.
func TestDailyAgentRegisterOverlapRefused(t *testing.T) {
	t.Parallel()
	e, _, _ := newEnvironmentEnv(t)
	def := func(root string, creds ...string) protocol.DailyEnvironmentParams {
		return protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentAgentRegister, Definition: &protocol.AgentDefinition{
			Name: "mine", Executable: "mine", TUIArgs: []string{"mine"}, HeadlessArgs: []string{"mine", "-p"}, ProfileRoot: root, CredentialPaths: creds}}
	}
	for _, tc := range []struct {
		p     protocol.DailyEnvironmentParams
		field string
	}{
		{def("/root/.claude"), "profile_root"},
		{def("/root/.claude/skills"), "profile_root"},
		{def("/root"), "profile_root"},
		{def("/root/.config"), "profile_root"},
		{def("/home/aether/.ssh"), "profile_root"},
		{def("", "/root/.ssh/id_made_up"), "credential_paths"},
		{def("", "/root/.netrc"), "credential_paths"},
	} {
		_, perr := envCard(t, e, e.member.ID, tc.p)
		if perr == nil || !strings.Contains(perr.Message, tc.field+" overlaps where") {
			t.Errorf("profile_root %q, credential_paths %v = %+v, want refused naming %s", tc.p.Definition.ProfileRoot, tc.p.Definition.CredentialPaths, perr, tc.field)
		}
	}
	card := mustEnvCard(t, e, def("/root/.mine", "/root/.mine/auth.json"))
	if card.Card.Title != "Define agent mine" || card.Card.Body == nil || card.Card.Body.Kind != protocol.DailyBodyTable {
		t.Fatalf("card of a definition apart from every agent = %+v", card.Card)
	}
}

// TestDailyEnvironmentRunsOnlyFromACard: the card read answers only the
// member's Assistant with assistant-actions on, and the change runs only
// for it, under a card a person approved.
func TestDailyEnvironmentRunsOnlyFromACard(t *testing.T) {
	t.Parallel()
	e, _, _ := newEnvironmentEnv(t)
	stop := protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentStop}
	card := mustEnvCard(t, e, stop)
	if _, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodDailyEnvironmentCard, repoParams(t, stop)); perr == nil || perr.Code != protocol.CodeDenied {
		t.Errorf("card read from the member's own client = %+v, want refused", perr)
	}
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	for _, method := range []string{protocol.MethodDailyEnvironmentCard, protocol.MethodDailyEnvironment} {
		if _, perr := connector.Call(t.Context(), method, card.Params); perr == nil {
			t.Errorf("%s from a connector passed", method)
		}
	}
	if _, perr := e.srv.dispatch(t.Context(), e.member.ID, protocol.MethodDailyEnvironment, card.Params); perr == nil || perr.Code != protocol.CodeDenied {
		t.Errorf("change from the member's own client = %+v, want refused", perr)
	}
	if _, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodDailyEnvironment, card.Params); perr == nil || perr.Code != protocol.CodeDenied {
		t.Errorf("change from the Assistant without a card = %+v, want refused", perr)
	}
	if got := runsRecorded(e, "terminal-stop"); len(got) != 0 {
		t.Fatalf("a refused stop ran: %v", got)
	}
	off, _, _ := newEnvironmentEnv(t)
	off.srv.cfg.AssistantActions = false
	if _, perr := envCard(t, off, off.member.ID, stop); perr == nil || perr.Code != protocol.CodeDenied {
		t.Errorf("card read with assistant-actions off = %+v, want refused", perr)
	}
	if _, perr := runEnvCard(t, e, e.member.ID, card); perr != nil {
		t.Fatalf("approved stop = %+v", perr)
	}
	if got := runsRecorded(e, "terminal-stop"); !slices.Equal(got, []string{"terminal-stop:" + string(e.member.ID)}) {
		t.Fatalf("approved stop ran %v", got)
	}
}

// TestDailyEnvironmentResetRechecksMember: a reset runs on the
// environment of the member whose card it is, and another member's
// Assistant running the same params resets nothing.
func TestDailyEnvironmentResetRechecksMember(t *testing.T) {
	t.Parallel()
	e, _, _ := newEnvironmentEnv(t)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	card := mustEnvCard(t, e, protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentReset})
	if card.Card.Lost != "Deletes the sandbox, unsaved changes and your saved image." {
		t.Errorf("reset card lost = %q", card.Card.Lost)
	}
	if _, perr := runEnvCard(t, e, bob.ID, card); perr == nil || !strings.Contains(perr.Message, "Not run:") {
		t.Fatalf("Ada's reset card run by Bob's Assistant = %+v, want refused", perr)
	}
	if got := runsRecorded(e, "env-reset"); len(got) != 0 {
		t.Fatalf("a reset ran for another member: %v", got)
	}
	if _, perr := runEnvCard(t, e, e.member.ID, card); perr != nil {
		t.Fatal(perr)
	}
	if got := runsRecorded(e, "env-reset"); !slices.Equal(got, []string{"env-reset:" + string(e.member.ID)}) {
		t.Fatalf("approved reset ran %v", got)
	}
}

// TestDailyConfigWriteChangedBeforeConfirm: a config edit runs only on
// the file its card diffed; a hand edit in between refuses it and keeps
// the hand edit.
func TestDailyConfigWriteChangedBeforeConfirm(t *testing.T) {
	t.Parallel()
	e, _, homes := newEnvironmentEnv(t)
	configFile(t, homes, e.member.ID, "settings.json", "{\n  \"model\": \"opus\"\n}\n")
	edit := protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentConfigWrite, Agent: "claude", Path: "settings.json",
		Edits: []protocol.DailyEdit{{Old: `"opus"`, New: `"sonnet"`}}}
	card := mustEnvCard(t, e, edit)
	if card.Card.Title != "Edit claude config settings.json" || card.Card.Body == nil || !strings.Contains(card.Card.Body.Text, "-  \"model\": \"opus\"\n+  \"model\": \"sonnet\"\n") {
		t.Fatalf("config edit card = %+v", card.Card)
	}
	configFile(t, homes, e.member.ID, "settings.json", "{\n  \"model\": \"opus\",\n  \"theme\": \"dark\"\n}\n")
	if _, perr := runEnvCard(t, e, e.member.ID, card); perr == nil || perr.Message != "Not run: claude config changed after this card was made." {
		t.Fatalf("edit after a hand edit = %+v, want refused", perr)
	}
	if got := configContent(t, homes, e.member.ID); !strings.Contains(got, "dark") || strings.Contains(got, "sonnet") {
		t.Fatalf("settings.json = %q, want the hand edit kept", got)
	}
	card = mustEnvCard(t, e, edit)
	out, perr := runEnvCard(t, e, e.member.ID, card)
	if perr != nil {
		t.Fatal(perr)
	}
	if got := configContent(t, homes, e.member.ID); !strings.Contains(got, "sonnet") || out.Revision != sha256Hex([]byte(got)) {
		t.Fatalf("settings.json = %q, revision %s", got, out.Revision)
	}
}

// TestDailyEnvironmentCardNeverShowsASecret: a card whose diff would show
// text shaped like a secret is refused.
func TestDailyEnvironmentCardNeverShowsASecret(t *testing.T) {
	t.Parallel()
	e, _, homes := newEnvironmentEnv(t)
	configFile(t, homes, e.member.ID, "mcp.json", "{\n  \"api_key\": \"made-up-value\",\n  \"name\": \"docs\"\n}\n")
	_, perr := envCard(t, e, e.member.ID, protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentConfigWrite, Agent: "claude", Path: "mcp.json",
		Edits: []protocol.DailyEdit{{Old: `"docs"`, New: `"guides"`}}})
	if perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "shaped like a secret") || strings.Contains(perr.Message, "made-up-value") {
		t.Fatalf("edit beside an API key = %+v, want refused without the value", perr)
	}
}

// TestRecipeCardDraftsOnlyInARunningEnvironment: a recipe is drafted only
// in an environment already running; otherwise the card is refused and
// nothing is drafted.
func TestRecipeCardDraftsOnlyInARunningEnvironment(t *testing.T) {
	t.Parallel()
	e, runs, _ := newEnvironmentEnv(t)
	runs.set(false, recipeA)
	_, perr := envCard(t, e, e.member.ID, protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentDraftRecipe})
	if perr == nil || !strings.Contains(perr.Message, "your environment is not running. Start it first") {
		t.Fatalf("recipe in a stopped environment = %+v, want refused", perr)
	}
	if got := runsRecorded(e, "env-draft"); len(got) != 0 {
		t.Fatalf("a stopped environment was drafted: %v", got)
	}
}

// TestDailyRecipeChangedRefused: a recipe is saved only as its card showed
// it; a draft that differs when the card runs saves nothing.
func TestDailyRecipeChangedRefused(t *testing.T) {
	t.Parallel()
	e, runs, homes := newEnvironmentEnv(t)
	recipe := protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentDraftRecipe}
	card := mustEnvCard(t, e, recipe)
	if card.Card.Body == nil || !strings.Contains(card.Card.Body.Text, "+sudo apt-get install -y ripgrep\n") {
		t.Fatalf("recipe card = %+v", card.Card)
	}
	runs.set(true, recipeA+"sudo apt-get install -y jq\n")
	if _, perr := runEnvCard(t, e, e.member.ID, card); perr == nil || perr.Message != "Not run: the drafted recipe changed after this card was made." {
		t.Fatalf("recipe after the draft changed = %+v, want refused", perr)
	}
	if _, err := homes.HomeRead(t.Context(), e.member.ID, protocol.EnvRecipePath); err == nil {
		t.Fatal("a refused recipe was written")
	}
	card = mustEnvCard(t, e, recipe)
	if _, perr := runEnvCard(t, e, e.member.ID, card); perr != nil {
		t.Fatal(perr)
	}
	read, err := homes.HomeRead(t.Context(), e.member.ID, protocol.EnvRecipePath)
	if err != nil || !strings.Contains(string(read.Content), "jq") {
		t.Fatalf("recipe = %q, %v", read.Content, err)
	}
}

// TestProfilePushCardDiffsAndPinsTheLiveFile: the push card diffs each
// file against the live config folder; a live file changed before the run
// refuses the push.
func TestProfilePushCardDiffsAndPinsTheLiveFile(t *testing.T) {
	t.Parallel()
	e, _, homes := newEnvironmentEnv(t)
	configFile(t, homes, e.member.ID, "settings.json", "{\"model\":\"opus\"}\n")
	push := protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentProfilePush, Agent: "claude", Files: []protocol.DailyEnvironmentFile{
		{Path: "settings.json", Content: "{\"model\":\"sonnet\"}\n"}, {Path: "commands/review.md", Content: "# review\n"}}}
	card := mustEnvCard(t, e, push)
	body := card.Card.Body
	if body == nil || !strings.Contains(body.Text, "-{\"model\":\"opus\"}\n+{\"model\":\"sonnet\"}\n") || !strings.Contains(body.Text, "+++ b/commands/review.md\n") {
		t.Fatalf("push card body = %+v", body)
	}
	configFile(t, homes, e.member.ID, "settings.json", "{\"model\":\"haiku\"}\n")
	if _, perr := runEnvCard(t, e, e.member.ID, card); perr == nil || !strings.Contains(perr.Message, "Not run: claude config changed") {
		t.Fatalf("push after a live edit = %+v, want refused", perr)
	}
	if got := configContent(t, homes, e.member.ID); got != "{\"model\":\"haiku\"}\n" {
		t.Fatalf("settings.json = %q, want the live edit kept", got)
	}
	card = mustEnvCard(t, e, push)
	out, perr := runEnvCard(t, e, e.member.ID, card)
	if perr != nil {
		t.Fatal(perr)
	}
	if got := configContent(t, homes, e.member.ID); got != "{\"model\":\"sonnet\"}\n" || out.SnapshotID == "" {
		t.Fatalf("settings.json = %q after push %+v", got, out)
	}
}

// TestDailyProfileRollbackHeadMovedRefused: a rollback runs only while the
// head snapshot is the one its card showed.
func TestDailyProfileRollbackHeadMovedRefused(t *testing.T) {
	t.Parallel()
	e, _, _ := newEnvironmentEnv(t)
	svc := e.srv.cfg.Profiles.(*profilesvc.Service)
	push := func(content string) domain.ProfileSnapshot {
		snap, err := svc.Stage(t.Context(), string(e.member.ID), "claude", []profilesvc.File{{Path: "settings.json", Mode: 0o644, Content: []byte(content)}})
		if err != nil {
			t.Fatal(err)
		}
		if err = svc.Publish(t.Context(), snap); err != nil {
			t.Fatal(err)
		}
		return snap
	}
	first := push("{\"model\":\"opus\"}\n")
	push("{\"model\":\"sonnet\"}\n")
	card := mustEnvCard(t, e, protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentProfileRollback, Agent: "claude", SnapshotID: string(first.ID)})
	push("{\"model\":\"haiku\"}\n")
	if _, perr := runEnvCard(t, e, e.member.ID, card); perr == nil || !strings.Contains(perr.Message, "Not run: claude config changed") {
		t.Fatalf("rollback after the head moved = %+v, want refused", perr)
	}
	head, err := svc.Latest(t.Context(), string(e.member.ID), "claude")
	if err != nil || head.ID == first.ID {
		t.Fatalf("head = %s, %v; want the refused rollback to leave it", head.ID, err)
	}
}

// TestDefineAgentCardListsTheRulesThatLaunchIt: the define-agent card
// lists every approval rule naming the agent and says they launch the new
// definition; a rule added before the run refuses it.
func TestDefineAgentCardListsTheRulesThatLaunchIt(t *testing.T) {
	t.Parallel()
	e, _, _ := newEnvironmentEnv(t)
	if _, err := e.db.AddAssistantRule(t.Context(), e.member.ID, store.AssistantRuleKey{Method: protocol.MethodRunLaunch, WorkspaceID: string(e.ws.ID), Agent: "mine"},
		"Always launch mine in proj", "Launch mine"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.AddAssistantRule(t.Context(), e.member.ID, store.AssistantRuleKey{Method: protocol.MethodRunLaunch, WorkspaceID: string(e.ws.ID), Agent: "claude"},
		"Always launch Claude Code in proj", "Launch claude"); err != nil {
		t.Fatal(err)
	}
	define := protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentAgentRegister, Definition: &protocol.AgentDefinition{
		Name: "mine", Executable: "mine", TUIArgs: []string{"mine"}, HeadlessArgs: []string{"mine", "-p"}}}
	card := mustEnvCard(t, e, define)
	if card.Card.Warning != rulesLaunchIt || len(card.Card.Lines) != 1 || card.Card.Lines[0].Value != "Always launch mine in proj" {
		t.Fatalf("define card = %+v, want the one rule naming mine", card.Card)
	}
	if _, err := e.db.AddAssistantRule(t.Context(), e.member.ID, store.AssistantRuleKey{Method: protocol.MethodRunLaunch, Agent: "mine"},
		"Always launch mine anywhere", "Launch mine"); err != nil {
		t.Fatal(err)
	}
	if _, perr := runEnvCard(t, e, e.member.ID, card); perr == nil || perr.Message != "Not run: agent mine changed after this card was made." {
		t.Fatalf("define after a rule was added = %+v, want refused", perr)
	}
	card = mustEnvCard(t, e, define)
	if _, perr := runEnvCard(t, e, e.member.ID, card); perr != nil {
		t.Fatal(perr)
	}
	if _, err := e.db.GetHarnessDefinition(t.Context(), e.member.ID, "mine"); err != nil {
		t.Fatalf("mine not defined: %v", err)
	}
}

// TestDailyAgentInstallCardShowsTheCommand: the install card shows the
// command it runs whole and where; the reply holds no install output.
func TestDailyAgentInstallCardShowsTheCommand(t *testing.T) {
	t.Parallel()
	e, _, _ := newEnvironmentEnv(t)
	card := mustEnvCard(t, e, protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentAgentInstall, Agent: "codex"})
	body := card.Card.Body
	if body == nil || body.Kind != protocol.DailyBodyCommand || !strings.HasPrefix(body.Text, "if command -v npm") || card.Card.Lines[0].Value != runsInYourEnvironment {
		t.Fatalf("install card = %+v", card.Card)
	}
	out, perr := runEnvCard(t, e, e.member.ID, card)
	if perr != nil {
		t.Fatal(perr)
	}
	if got := runsRecorded(e, "agent-install"); len(got) != 1 || !strings.HasSuffix(got[0], body.Text) {
		t.Fatalf("install ran %v, want the card's command", got)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), "log_tail") || strings.Contains(string(raw), "installed\"") && out.Installed == nil {
		t.Fatalf("install reply = %s", raw)
	}
}
