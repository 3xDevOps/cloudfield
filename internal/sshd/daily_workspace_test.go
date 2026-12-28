package sshd

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	mirrorservice "github.com/cloudfield-ai/cloudfield/internal/mirror"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretstore"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// anyCard is a card with no facts: a call under it is held only to the
// rules its handler adds for the Assistant.
var anyCard = protocol.DailyCard{Title: "test"}

func workspaceCardEnv(t *testing.T) *testEnv {
	t.Helper()
	return newTestEnv(t, func(c *Config) {
		c.AssistantActions = true
		c.Secrets = secretstore.New(t.TempDir())
		c.Services.Mirrors = &mirrorRPCFake{}
	})
}

func setEnvironment(t *testing.T, e *testEnv, p protocol.WorkspaceEnvironmentSetParams) {
	t.Helper()
	p.WorkspaceID = string(e.ws.ID)
	if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodWorkspaceEnvironmentSet, repoParams(t, p)); perr != nil {
		t.Fatal(perr)
	}
}

func refusedWith(t *testing.T, what string, perr *protocol.Error, want string) {
	t.Helper()
	if perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, want) {
		t.Errorf("%s = %+v, want denied: %s", what, perr, want)
	}
}

func TestSteerOthersRefusedFromAssistant(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	ws := string(e.ws.ID)
	for _, params := range []map[string]any{
		{"workspace_id": ws, "steer_others": "admins_only"},
		{"workspace_id": ws, "steer_others": nil, "questions": true},
		{"workspace_id": ws, "STEER_OTHERS": "", "knowledge": true},
	} {
		_, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceSettings, params)
		refusedWith(t, "card", perr, steerOthersRefused)
		refusedWith(t, "the Assistant's call", runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceSettings, params, anyCard), steerOthersRefused)
	}
	if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodWorkspaceSettings, repoParams(t, map[string]any{"workspace_id": ws, "steer_others": "admins_only"})); perr != nil {
		t.Fatalf("a person's steer_others = %+v", perr)
	}
}

func TestAssistantSettingsChangeOnlyTheNamedSwitches(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	ws := string(e.ws.ID)
	if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodWorkspaceSettings, repoParams(t, map[string]any{"workspace_id": ws, "steer_others": "admins_only"})); perr != nil {
		t.Fatal(perr)
	}
	if _, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceSettings, map[string]any{"workspace_id": ws}); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("card that sets nothing = %+v, want refused", perr)
	}
	params := map[string]any{"workspace_id": ws, "questions": false, "branch_prefix": "team/"}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceSettings, params)
	if cardLine(card, "Questions") != "on → off" || cardLine(card, "Branch prefix") != `"cloudfield/" → "team/"` || cardLine(card, "Knowledge") != "" {
		t.Fatalf("card lines = %+v", card.Lines)
	}
	if card.Title != "Change "+e.ws.Name+" settings" || card.Confirm != "Save" {
		t.Fatalf("card of two changes = %q, %q", card.Title, card.Confirm)
	}
	if perr := runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceSettings, params, card); perr != nil {
		t.Fatal(perr)
	}
	w, err := e.db.GetWorkspace(t.Context(), e.ws.ID)
	if err != nil || w.Questions || w.BranchPrefix != "team/" || w.SteerOthers != domain.SteerOthersAdminsOnly {
		t.Fatalf("workspace = %+v, %v; want questions and the prefix set, steer_others kept", w, err)
	}
}

func TestWorkspaceSettingsCardRefusesChangedValue(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	params := protocol.WorkspaceSettingsParams{WorkspaceID: string(e.ws.ID), Knowledge: new(true)}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceSettings, params)
	if card.Title != "Turn Knowledge on in "+e.ws.Name || card.Confirm != "Turn Knowledge on" {
		t.Fatalf("card of one switch = %q, %q", card.Title, card.Confirm)
	}
	if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodWorkspaceSettings, repoParams(t, protocol.WorkspaceSettingsParams{WorkspaceID: string(e.ws.ID), Questions: new(false)})); perr != nil {
		t.Fatal(perr)
	}
	perr := runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceSettings, params, card)
	if perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "Questions changed after the card was made. It was on; it is now off.") {
		t.Fatalf("settings after another change = %+v, want refused", perr)
	}
	if w, _ := e.db.GetWorkspace(t.Context(), e.ws.ID); w.Knowledge {
		t.Fatal("knowledge was turned on")
	}
}

func TestSetupScriptChangedOnlyByAPerson(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	params := protocol.WorkspaceEnvironmentSetParams{WorkspaceID: string(e.ws.ID), SetupScript: new("make deps")}
	_, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, params)
	refusedWith(t, "card", perr, setupRefused)
	refusedWith(t, "the Assistant's call", runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, params, anyCard), setupRefused)
	add := protocol.WorkspaceAddParams{Name: "web", Environment: protocol.WorkspaceEnvironment{SetupPolicy: protocol.SetupPolicy{Script: "make deps"}}}
	_, perr = adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceAdd, add)
	refusedWith(t, "add card", perr, setupRefused)
	refusedWith(t, "the Assistant's add", runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceAdd, add, anyCard), setupRefused)
	setEnvironment(t, e, params)
}

// TestWorkspaceCardNeverSetsASignInVariable: a variable that chooses or
// makes a session's sign-in is set, changed and removed only by a person.
func TestWorkspaceCardNeverSetsASignInVariable(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	setEnvironment(t, e, protocol.WorkspaceEnvironmentSetParams{Set: []protocol.WorkspaceVariable{{Name: "CLAUDE_CODE_USE_BEDROCK", Value: "1"}}})
	ws := string(e.ws.ID)
	want := signInSentence
	for name, params := range map[string]protocol.WorkspaceEnvironmentSetParams{
		"ANTHROPIC_BASE_URL":      {WorkspaceID: ws, Set: []protocol.WorkspaceVariable{{Name: "MODE", Value: "dev"}, {Name: "ANTHROPIC_BASE_URL", Value: "https://llm.example.com"}}},
		"CLAUDE_CODE_USE_BEDROCK": {WorkspaceID: ws, Set: []protocol.WorkspaceVariable{{Name: "CLAUDE_CODE_USE_BEDROCK", Value: "0"}}},
		"CLAUDE_CODE_USE_VERTEX":  {WorkspaceID: ws, Set: []protocol.WorkspaceVariable{{Name: "CLAUDE_CODE_USE_VERTEX", Value: "1"}}},
		"OPENAI_BASE_URL":         {WorkspaceID: ws, Set: []protocol.WorkspaceVariable{{Name: "OPENAI_BASE_URL", Value: "https://llm.example.com"}}},
		"ANTHROPIC_PROFILE":       {WorkspaceID: ws, Set: []protocol.WorkspaceVariable{{Name: "ANTHROPIC_PROFILE", Value: "console"}}},
		"ANTHROPIC_CONFIG_DIR":    {WorkspaceID: ws, Set: []protocol.WorkspaceVariable{{Name: "ANTHROPIC_CONFIG_DIR", Value: "/tmp/a"}}},
		"CLAUDE_CONFIG_DIR":       {WorkspaceID: ws, Set: []protocol.WorkspaceVariable{{Name: "CLAUDE_CONFIG_DIR", Value: "/tmp/c"}}},
		"COPILOT_HOME":            {WorkspaceID: ws, Set: []protocol.WorkspaceVariable{{Name: "COPILOT_HOME", Value: "/tmp/h"}}},
		"OMP_AUTH_BROKER_URL":     {WorkspaceID: ws, Set: []protocol.WorkspaceVariable{{Name: "OMP_AUTH_BROKER_URL", Value: "http://127.0.0.1:1"}}},
		"HOME":                    {WorkspaceID: ws, Set: []protocol.WorkspaceVariable{{Name: "HOME", Value: "/tmp/h"}}},
	} {
		_, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, params)
		refusedWith(t, "card setting "+name, perr, want(name))
		refusedWith(t, "the Assistant setting "+name, runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, params, anyCard), want(name))
	}
	remove := protocol.WorkspaceEnvironmentSetParams{WorkspaceID: ws, Unset: []string{"CLAUDE_CODE_USE_BEDROCK"}}
	_, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, remove)
	refusedWith(t, "card removing", perr, want("CLAUDE_CODE_USE_BEDROCK"))
	refusedWith(t, "the Assistant removing", runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, remove, anyCard), want("CLAUDE_CODE_USE_BEDROCK"))

	env := protocol.WorkspaceEnvironment{Variables: map[string]string{"MODE": "dev", "ANTHROPIC_API_KEY": "plain"}}
	add := protocol.WorkspaceAddParams{Name: "web", Environment: env}
	_, perr = adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceAdd, add)
	refusedWith(t, "add card", perr, want("ANTHROPIC_API_KEY"))
	refusedWith(t, "the Assistant's add", runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceAdd, add, anyCard), want("ANTHROPIC_API_KEY"))
	imp := protocol.WorkspaceImportParams{Name: "web", SourceURL: "https://example.com/acme/web.git", BaseBranch: "main", Auth: string(domain.MirrorAuthPublic), Environment: env}
	_, perr = adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceImport, imp)
	refusedWith(t, "import card", perr, want("ANTHROPIC_API_KEY"))
	refusedWith(t, "the Assistant's import", runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceImport, imp, anyCard), want("ANTHROPIC_API_KEY"))

	setEnvironment(t, e, remove)
}

// TestDailyWorkspaceLeavesProviderIdentityAndRoutingToPeople: a variable
// that chooses a provider's credentials, profile, project, region,
// endpoint or proxy is set, removed, added and imported only by a person.
func TestDailyWorkspaceLeavesProviderIdentityAndRoutingToPeople(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	ws := string(e.ws.ID)
	want := signInSentence
	for _, name := range []string{"AWS_PROFILE", "AWS_ACCESS_KEY_ID", "AWS_REGION", "AWS_BEARER_TOKEN_BEDROCK", "ANTHROPIC_BEDROCK_BASE_URL",
		"ANTHROPIC_VERTEX_PROJECT_ID", "ANTHROPIC_VERTEX_BASE_URL", "CLOUD_ML_REGION", "GOOGLE_APPLICATION_CREDENTIALS", "GOOGLE_CLOUD_PROJECT",
		"CLOUDSDK_CORE_PROJECT", "CLAUDE_CODE_SKIP_BEDROCK_AUTH", "NEW_AGENT_BASE_URL", "HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "ALL_PROXY", "NO_PROXY", "no_proxy"} {
		set := protocol.WorkspaceEnvironmentSetParams{WorkspaceID: ws, Set: []protocol.WorkspaceVariable{{Name: name, Value: "x"}}}
		_, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, set)
		refusedWith(t, "card setting "+name, perr, want(name))
		refusedWith(t, "the Assistant setting "+name, runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, set, anyCard), want(name))
		setEnvironment(t, e, set)
		unset := protocol.WorkspaceEnvironmentSetParams{WorkspaceID: ws, Unset: []string{name}}
		_, perr = adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, unset)
		refusedWith(t, "card removing "+name, perr, want(name))
		setEnvironment(t, e, unset)
		env := protocol.WorkspaceEnvironment{Variables: map[string]string{name: "x"}}
		_, perr = adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceAdd, protocol.WorkspaceAddParams{Name: "web", Environment: env})
		refusedWith(t, "add card "+name, perr, want(name))
		imp := protocol.WorkspaceImportParams{Name: "web", SourceURL: "https://example.com/acme/web.git", BaseBranch: "main", Auth: string(domain.MirrorAuthPublic), Environment: env}
		_, perr = adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceImport, imp)
		refusedWith(t, "import card "+name, perr, want(name))
	}
	plain := protocol.WorkspaceEnvironmentSetParams{WorkspaceID: ws, Set: []protocol.WorkspaceVariable{{Name: "MODE", Value: "dev"}}}
	if _, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, plain); perr != nil {
		t.Fatalf("a plain variable was refused: %v", perr)
	}
}

func signInSentence(name string) string {
	return "The Assistant does not set variables that choose a provider, an endpoint or a key. Set " + name + " yourself in the workspace's environment settings."
}

// TestDailySignInRefusalNamesTheVariable: the refusal of a sign-in variable
// is the one sentence naming the first such variable in name order, on a
// set, a removal, an add and an import; a name shaped like a secret is
// not shown, and the refusal is the card's fixed sentence.
func TestDailySignInRefusalNamesTheVariable(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	ws := string(e.ws.ID)
	hidden := strings.Repeat("ab12", 13) + "_BASE_URL"
	exactly := func(what string, perr *protocol.Error, want string) {
		t.Helper()
		if perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want {
			t.Errorf("%s = %+v, want denied: %s", what, perr, want)
		}
	}
	for want, vars := range map[string][]string{
		signInSentence("AWS_PROFILE"): {"MODE", "OPENAI_BASE_URL", "AWS_PROFILE"},
		protocol.MethodWorkspaceEnvironmentSet + ": the card would show text shaped like a secret, so the Assistant cannot make this change. Make it yourself.": {hidden},
	} {
		set := protocol.WorkspaceEnvironmentSetParams{WorkspaceID: ws}
		env := protocol.WorkspaceEnvironment{Variables: map[string]string{}}
		for _, name := range vars {
			set.Set = append(set.Set, protocol.WorkspaceVariable{Name: name, Value: "x"})
			env.Variables[name] = "x"
		}
		_, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, set)
		exactly("set card", perr, want)
		exactly("the Assistant's set", runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, set, anyCard), want)
		unset := protocol.WorkspaceEnvironmentSetParams{WorkspaceID: ws, Unset: vars}
		_, perr = adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, unset)
		exactly("removal card", perr, want)
		exactly("the Assistant's removal", runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, unset, anyCard), want)
		for _, method := range []string{protocol.MethodWorkspaceAdd, protocol.MethodWorkspaceImport} {
			var params any = protocol.WorkspaceAddParams{Name: "web", Environment: env}
			if method == protocol.MethodWorkspaceImport {
				params = protocol.WorkspaceImportParams{Name: "web", SourceURL: "https://example.com/acme/web.git", BaseBranch: "main", Auth: string(domain.MirrorAuthPublic), Environment: env}
			}
			wantHere := strings.Replace(want, protocol.MethodWorkspaceEnvironmentSet+":", method+":", 1)
			_, perr = adminCardFor(t, e, e.member.ID, method, params)
			exactly(method+" card", perr, wantHere)
			exactly("the Assistant's "+method, runAdminCard(t, e, e.member.ID, method, params, anyCard), wantHere)
		}
	}
}

// TestDailyEnvironmentScreensVariableNamesWithValues: a variable whose name
// is a secret's is shown on no card with its value; a card that would have
// to show its value is refused.
func TestDailyEnvironmentScreensVariableNamesWithValues(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	ws := string(e.ws.ID)
	const value = "hunter2"
	setEnvironment(t, e, protocol.WorkspaceEnvironmentSetParams{Set: []protocol.WorkspaceVariable{{Name: "DB_PASSWORD", Value: value}}})
	refused := protocol.MethodWorkspaceEnvironmentSet + ": the card would show text shaped like a secret"
	remove := protocol.WorkspaceEnvironmentSetParams{WorkspaceID: ws, Unset: []string{"DB_PASSWORD"}}
	card, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, remove)
	if perr != nil {
		t.Fatalf("remove card: %v", perr)
	}
	if shown, _ := json.Marshal(card); strings.Contains(string(shown), value) {
		t.Errorf("the remove card shows the value: %s", shown)
	}
	for _, name := range []string{"DB_PASSWORD", "apiToken", "SESSION_ID"} {
		set := protocol.WorkspaceEnvironmentSetParams{WorkspaceID: ws, Set: []protocol.WorkspaceVariable{{Name: name, Value: "plain"}}}
		_, perr = adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, set)
		refusedWith(t, "card setting "+name, perr, refused)
		env := protocol.WorkspaceEnvironment{Variables: map[string]string{"MODE": "dev", name: "plain"}}
		_, perr = adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceAdd, protocol.WorkspaceAddParams{Name: "web", Environment: env})
		refusedWith(t, "add card "+name, perr, protocol.MethodWorkspaceAdd+": the card would show text shaped like a secret")
		imp := protocol.WorkspaceImportParams{Name: "web", SourceURL: "https://example.com/acme/web.git", BaseBranch: "main", Auth: string(domain.MirrorAuthPublic), Environment: env}
		_, perr = adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceImport, imp)
		refusedWith(t, "import card "+name, perr, protocol.MethodWorkspaceImport+": the card would show text shaped like a secret")
	}
}

// TestDailyEnvironmentPinsSecretNamedVariableByNameAlone: a removal card
// shows a variable named like a secret as "set, not shown" and pins only
// that it is set. Its card, reply and changed-message are the same for any
// value; a changed value is removed as approved, and a removed variable
// runs nothing.
func TestDailyEnvironmentPinsSecretNamedVariableByNameAlone(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	ws := string(e.ws.ID)
	params := protocol.WorkspaceEnvironmentSetParams{WorkspaceID: ws, Unset: []string{"DB_PASSWORD", "MODE"}}
	cardWith := func(value string) protocol.DailyCard {
		t.Helper()
		setEnvironment(t, e, protocol.WorkspaceEnvironmentSetParams{Set: []protocol.WorkspaceVariable{{Name: "DB_PASSWORD", Value: value}, {Name: "MODE", Value: "dev"}}})
		return mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, params)
	}
	type outcome struct{ card, reply, changed string }
	of := func(value string) outcome {
		t.Helper()
		card := cardWith(value)
		if card.Body == nil || strings.Join(card.Body.Rows[1], "|") != "remove|DB_PASSWORD|set, not shown|not set" {
			t.Fatalf("card body = %+v", card.Body)
		}
		shown, _ := json.Marshal(card)
		setEnvironment(t, e, protocol.WorkspaceEnvironmentSetParams{Unset: []string{"DB_PASSWORD"}})
		perr := runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, params, card)
		if perr == nil || perr.Code != protocol.CodeConflict {
			t.Fatalf("removal after DB_PASSWORD was removed = %+v, want refused", perr)
		}
		card = cardWith(value)
		setEnvironment(t, e, protocol.WorkspaceEnvironmentSetParams{Set: []protocol.WorkspaceVariable{{Name: "DB_PASSWORD", Value: value + "-changed"}}})
		reply, rerr := runAdminCardReply(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, params, card)
		if rerr != nil {
			t.Fatalf("removal after the value changed = %+v, want removed", rerr)
		}
		if w, _ := e.db.GetWorkspace(t.Context(), e.ws.ID); len(w.Environment.Variables) != 0 {
			t.Fatalf("variables = %v, want both removed", w.Environment.Variables)
		}
		o := outcome{string(shown), string(reply), perr.Message}
		if strings.Contains(o.card+o.reply+o.changed, value) {
			t.Errorf("the value shows: %+v", o)
		}
		return o
	}
	if a, b := of("swordfish"), of("hunter2"); a != b {
		t.Fatalf("outcome for one value = %+v\nfor another = %+v; want the same", a, b)
	}
}

func TestSecretValueRefusedFromAssistant(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	params := protocol.WorkspaceEnvironmentSetParams{WorkspaceID: string(e.ws.ID), Set: []protocol.WorkspaceVariable{{Name: "API_TOKEN", Value: "value-1", Secret: true}}}
	_, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, params)
	refusedWith(t, "card", perr, secretRefused)
	refusedWith(t, "the Assistant's call", runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, params, anyCard), secretRefused)
	setEnvironment(t, e, params)
}

func TestSecretNameNotOverwrittenFromAssistant(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	setEnvironment(t, e, protocol.WorkspaceEnvironmentSetParams{Set: []protocol.WorkspaceVariable{{Name: "API_TOKEN", Value: "value-1", Secret: true}}})
	for _, params := range []protocol.WorkspaceEnvironmentSetParams{
		{WorkspaceID: string(e.ws.ID), Set: []protocol.WorkspaceVariable{{Name: "API_TOKEN", Value: "plain"}}},
		{WorkspaceID: string(e.ws.ID), Unset: []string{"API_TOKEN"}},
	} {
		want := "API_TOKEN holds a secret; only you change or remove it."
		_, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, params)
		refusedWith(t, "card", perr, want)
		refusedWith(t, "the Assistant's call", runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, params, anyCard), want)
	}
	if secrets, err := e.srv.workspaceSecrets(e.ws.ID); err != nil || secrets["API_TOKEN"] != "value-1" {
		t.Fatalf("secrets = %v, %v; want the secret kept", secrets, err)
	}
}

func TestEnvironmentCardNeverShowsSecretValue(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	setEnvironment(t, e, protocol.WorkspaceEnvironmentSetParams{Set: []protocol.WorkspaceVariable{{Name: "API_TOKEN", Value: "value-of-the-secret", Secret: true}, {Name: "MODE", Value: "dev"}}})
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, protocol.WorkspaceEnvironmentSetParams{WorkspaceID: string(e.ws.ID),
		Set: []protocol.WorkspaceVariable{{Name: "MODE", Value: "test"}}, EgressAllow: []string{"example.com"}})
	raw, _ := json.Marshal(card)
	if strings.Contains(string(raw), "value-of-the-secret") || card.Body == nil || len(card.Body.Rows) != 3 || strings.Join(card.Body.Rows[1], "|") != "set|MODE|dev|test" {
		t.Fatalf("card = %s", raw)
	}
}

func TestEnvironmentCardRefusesChangedValue(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	setEnvironment(t, e, protocol.WorkspaceEnvironmentSetParams{Set: []protocol.WorkspaceVariable{{Name: "MODE", Value: "dev"}}})
	params := protocol.WorkspaceEnvironmentSetParams{WorkspaceID: string(e.ws.ID), Set: []protocol.WorkspaceVariable{{Name: "MODE", Value: "test"}}}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, params)
	setEnvironment(t, e, protocol.WorkspaceEnvironmentSetParams{Set: []protocol.WorkspaceVariable{{Name: "MODE", Value: "prod"}}})
	if perr := runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceEnvironmentSet, params, card); perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatalf("environment change after another = %+v, want refused", perr)
	}
	if w, _ := e.db.GetWorkspace(t.Context(), e.ws.ID); w.Environment.Variables["MODE"] != "prod" {
		t.Fatalf("MODE = %q, want the other change kept", w.Environment.Variables["MODE"])
	}
}

func TestOriginCardRefusesChangedOrigin(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	params := protocol.WorkspaceOriginParams{WorkspaceID: string(e.ws.ID), Origin: "https://example.com/acme/web.git"}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceOrigin, params)
	if cardLine(card, "Origin") != "none → https://example.com/acme/web.git" || card.Warning != pushesHere {
		t.Fatalf("card = %+v", card)
	}
	if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodWorkspaceOrigin, repoParams(t, protocol.WorkspaceOriginParams{WorkspaceID: string(e.ws.ID), Origin: "https://example.com/acme/other.git"})); perr != nil {
		t.Fatal(perr)
	}
	if again := mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceOrigin, params); factsStill(card.Facts, again.Facts) == nil {
		t.Fatalf("origin fact %q did not follow the origin", cardFact(again, "origin"))
	}
}

func TestImportAndMirrorFromAssistantArePublicOnly(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	for _, auth := range []string{"deploy-key", "github"} {
		want := "auth " + auth + ": a GitHub or deploy-key source is set up only by you, by hand"
		imp := protocol.WorkspaceImportParams{Name: "web", SourceURL: "git@example.com:acme/web.git", BaseBranch: "main", Auth: auth}
		_, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceImport, imp)
		refusedWith(t, "import card", perr, want)
		refusedWith(t, "the Assistant's import", runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceImport, imp, anyCard), want)
		conf := protocol.WorkspaceMirrorConfigureParams{WorkspaceID: string(e.ws.ID), SourceURL: "git@example.com:acme/web.git", Branch: "main", Auth: auth}
		_, perr = adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceMirrorConfigure, conf)
		refusedWith(t, "mirror card", perr, want)
		refusedWith(t, "the Assistant's mirror", runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceMirrorConfigure, conf, anyCard), want)
	}
	if _, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceMirrorConfigure, protocol.WorkspaceMirrorConfigureParams{
		WorkspaceID: string(e.ws.ID), SourceURL: "https://example.com/acme/web.git", Branch: "main", Auth: "public"}); perr != nil {
		t.Fatalf("public mirror card = %+v", perr)
	}
}

// TestDeployKeyRefusedFromAssistant: a deploy key is a credential the
// server holds; the Assistant sets up none, even for a super admin.
func TestDeployKeyRefusedFromAssistant(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	conf := protocol.WorkspaceMirrorConfigureParams{WorkspaceID: string(e.ws.ID), SourceURL: "git@example.com:acme/web.git", Branch: "main", Auth: "deploy-key"}
	refusedWith(t, "the Assistant's mirror", runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceMirrorConfigure, conf, anyCard), "deploy-key")
	if calls := e.srv.cfg.Services.Mirrors.(*mirrorRPCFake).calls; len(calls) != 0 {
		t.Fatalf("mirror service called: %v", calls)
	}
}

// deleteEnv is an ended workspace "web" with two ended sessions: one with
// commits on no merged branch, one with an open pull request.
func deleteEnv(t *testing.T) (*testEnv, *domain.Workspace, []*domain.Run) {
	t.Helper()
	e := workspaceCardEnv(t)
	w := &domain.Workspace{Name: "web", BaseBranch: "main", OwnerID: e.member.ID}
	if err := e.db.CreateWorkspace(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	var runs []*domain.Run
	for i, title := range []string{"Fix login", "Add search", "Tidy docs"} {
		r := &domain.Run{WorkspaceID: w.ID, MemberID: e.member.ID, Task: title, Title: title, Harness: "claude", Mode: domain.LaunchTUI,
			Status: domain.RunCompleted, Branch: "cf/" + title, CreatedAt: time.Now().Add(time.Duration(i) * time.Minute)}
		if i == 0 {
			r.BaseCommit, r.LastCommit, r.LastCommitAt = "aaaa", "bbbb", time.Now().Add(-time.Hour)
		}
		if err := e.db.CreateRun(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		runs = append(runs, r)
	}
	if err := e.db.RecordRunPullRequest(t.Context(), &store.RunPullRequest{RunID: runs[1].ID, Repository: "acme/web", Number: 12,
		URL: "https://github.com/acme/web/pull/12", State: "open", ObservedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	return e, w, runs
}

func TestDeleteCardCountsSessionsAndUnmergedWork(t *testing.T) {
	t.Parallel()
	e, w, runs := deleteEnv(t)
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceDelete, protocol.WorkspaceDeleteParams{WorkspaceID: string(w.ID)})
	if card.Lines[0].Label != "Unmerged work" || card.Lines[0].Value != "2 sessions have work on no branch the server knows is merged." ||
		cardLine(card, "Sessions it deletes") != "3, all ended" || card.Confirm != "Delete web" || card.Keep != "Keep it" || !strings.Contains(card.Lost, "its 3 sessions") {
		t.Fatalf("card = %+v", card)
	}
	if card.Body == nil || len(card.Body.Rows) != 4 {
		t.Fatalf("body = %+v, want a row for every session", card.Body)
	}
	if row := card.Body.Rows[3]; row[0] != string(runs[0].ID) || !strings.Contains(row[2], "Commits on cf/Fix login are not merged") {
		t.Errorf("oldest row = %v", row)
	}
	if row := card.Body.Rows[1]; row[0] != string(runs[2].ID) || row[2] != "none" {
		t.Errorf("newest row = %v", row)
	}
}

func TestDeleteCardCountsOpenPullRequestsAsUnmerged(t *testing.T) {
	t.Parallel()
	e, w, runs := deleteEnv(t)
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceDelete, protocol.WorkspaceDeleteParams{WorkspaceID: string(w.ID)})
	if row := card.Body.Rows[2]; row[0] != string(runs[1].ID) || !strings.Contains(row[2], "Pull request acme/web#12 was open, not merged") {
		t.Fatalf("pull request row = %v", row)
	}
}

func TestDeleteCardRefusesLiveSession(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	_, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceDelete, protocol.WorkspaceDeleteParams{WorkspaceID: string(e.ws.ID)})
	want := "Session " + string(e.run.ID) + " is running; close or stop unfinished sessions before deleting the workspace."
	if perr == nil || perr.Code != protocol.CodeConflict || perr.Message != want {
		t.Fatalf("card = %+v, want %q", perr, want)
	}
}

func TestDeleteCardRefusesNewSession(t *testing.T) {
	t.Parallel()
	e, w, _ := deleteEnv(t)
	params := protocol.WorkspaceDeleteParams{WorkspaceID: string(w.ID)}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceDelete, params)
	if err := e.db.CreateRun(t.Context(), &domain.Run{WorkspaceID: w.ID, MemberID: e.member.ID, Task: "late", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunCompleted}); err != nil {
		t.Fatal(err)
	}
	perr := runAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceDelete, params, card)
	if perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "Sessions in the workspace changed after the card was made.") {
		t.Fatalf("delete after a session was added = %+v, want refused", perr)
	}
	if _, err := e.db.GetWorkspace(t.Context(), w.ID); err != nil {
		t.Fatalf("workspace gone: %v", err)
	}
}

func TestAccessRevokeCardNamesPerson(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	params := protocol.WorkspaceAccessRevokeParams{WorkspaceID: string(e.ws.ID), MemberID: string(bob.ID)}
	if _, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceAccessRevoke, params); perr == nil || perr.Code != protocol.CodeNotFound {
		t.Fatalf("card for a member with no grant = %+v, want not found", perr)
	}
	if err := e.db.GrantWorkspace(t.Context(), e.ws.ID, bob.ID, ""); err != nil {
		t.Fatal(err)
	}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceAccessRevoke, params)
	if card.Title != "Remove Bob from proj" || card.Confirm != "Remove Bob" || cardLine(card, "Member") != "Bob ("+string(bob.ID)+"), collaborator" || card.Warning != "Bob loses access to proj. Their sessions there must be ended first." {
		t.Fatalf("card = %+v", card)
	}
	if err := e.db.CreateRun(t.Context(), &domain.Run{WorkspaceID: e.ws.ID, MemberID: bob.ID, Task: "x", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}); err != nil {
		t.Fatal(err)
	}
	if _, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceAccessRevoke, params); perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "Bob still has session ") {
		t.Fatalf("card while Bob has a session = %+v, want refused", perr)
	}
}

// TestMirrorAdoptCardPinsGeneration: an adopt card is made only for the
// mirror's candidate in its generation, and shows a SHA-256 repository's
// commits as their first 40 hex digits, under the secret screen's run.
func TestMirrorAdoptCardPinsGeneration(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	fake := e.srv.cfg.Services.Mirrors.(*mirrorRPCFake)
	commit := strings.Repeat("c", 64)
	fake.result = mirrorservice.Result{Mirror: domain.WorkspaceMirror{WorkspaceID: e.ws.ID, SourceURL: "https://example.com/acme/web.git", Branch: "main",
		Auth: domain.MirrorAuthPublic, Generation: 3, ObservedCommit: commit, AcceptedCommit: strings.Repeat("a", 64)}}
	params := protocol.WorkspaceMirrorAdoptParams{WorkspaceID: string(e.ws.ID), Generation: 3, ExpectedCommit: commit}
	card := mustAdminCard(t, e, e.member.ID, protocol.MethodWorkspaceMirrorAdopt, params)
	if card.Title != "Use commit cccccccccccc as proj's base" || cardLine(card, "Generation") != "3" ||
		cardLine(card, "Commit") != strings.Repeat("c", 40) || cardLine(card, "Replaces") != strings.Repeat("a", 40) {
		t.Fatalf("card = %+v", card)
	}
	showsNoLongRun(t, protocol.MethodWorkspaceMirrorAdopt, card)
	params.Generation = 2
	if _, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceMirrorAdopt, params); perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatalf("card for an old generation = %+v, want refused", perr)
	}
	params.Generation = 3
	fake.result.Mirror.Generation = 4
	fake.result.Mirror.ObservedCommit = commit
	if _, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceMirrorAdopt, params); perr == nil {
		t.Fatal("card after the generation moved was made")
	}
}

func TestWorkspaceCardRefusesLostRole(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	_, bob := addMember(t, e, "Bob", domain.RoleSuperAdmin, false)
	_, cody := addMember(t, e, "Cody", domain.RoleSuperAdmin, false)
	params := protocol.WorkspaceSettingsParams{WorkspaceID: string(e.ws.ID), Questions: new(false)}
	card := mustAdminCard(t, e, bob.ID, protocol.MethodWorkspaceSettings, params)
	if _, err := e.db.SetMemberRole(t.Context(), bob.ID, domain.RoleCollaborator, cody.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.db.GrantWorkspace(t.Context(), e.ws.ID, bob.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, perr := adminCardFor(t, e, bob.ID, protocol.MethodWorkspaceSettings, params); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("card after Bob lost his role = %+v, want denied", perr)
	}
	if perr := runAdminCard(t, e, bob.ID, protocol.MethodWorkspaceSettings, params, card); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("call after Bob lost his role = %+v, want denied", perr)
	}
}

// TestWorkspaceAdditionsLeaveAPersonsCallsAlone: the rules the Assistant's
// workspace calls follow refuse nothing a person sends, with the option on
// or off.
func TestWorkspaceAdditionsLeaveAPersonsCallsAlone(t *testing.T) {
	t.Parallel()
	for _, actions := range []bool{false, true} {
		e := workspaceCardEnv(t)
		e.srv.cfg.AssistantActions = actions
		setEnvironment(t, e, protocol.WorkspaceEnvironmentSetParams{SetupScript: new("make"), Set: []protocol.WorkspaceVariable{{Name: "T", Value: "v", Secret: true}}})
		setEnvironment(t, e, protocol.WorkspaceEnvironmentSetParams{Unset: []string{"T"}})
		for method, params := range map[string]any{
			protocol.MethodWorkspaceSettings:        map[string]any{"workspace_id": string(e.ws.ID), "steer_others": nil},
			protocol.MethodWorkspaceAdd:             protocol.WorkspaceAddParams{Name: "web", Environment: protocol.WorkspaceEnvironment{SetupPolicy: protocol.SetupPolicy{Script: "make"}}},
			protocol.MethodWorkspaceMirrorConfigure: protocol.WorkspaceMirrorConfigureParams{WorkspaceID: string(e.ws.ID), SourceURL: "git@example.com:a/b.git", Branch: "main", Auth: "deploy-key"},
		} {
			if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), method, repoParams(t, params)); perr != nil && strings.Contains(perr.Message, "only you") {
				t.Errorf("a person's %s with assistant-actions %v = %+v", method, actions, perr)
			}
		}
	}
}

type settingsChildren struct {
	ChildService
	now protocol.ChildSettings
}

func (c settingsChildren) Settings(context.Context, domain.MemberID) (protocol.ChildSettings, error) {
	return c.now, nil
}

func (c settingsChildren) SetSettings(context.Context, domain.MemberID, protocol.ChildSettingsParams) (protocol.ChildSettings, error) {
	return c.now, nil
}

// TestSubsessionsCardOnlyTurnsOff: subsessions may cost money, so the
// Assistant only turns them off; turning them or a choice on is refused
// before any card and in the handler.
func TestSubsessionsCardOnlyTurnsOff(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	e.srv.cfg.Services.Children = settingsChildren{now: protocol.ChildSettings{Enabled: true}}
	off := mustAdminCard(t, e, e.member.ID, protocol.MethodChildSettings, protocol.ChildSettingsParams{Enabled: new(false)})
	if cardLine(off, "Subsessions") != "on → off" {
		t.Fatalf("off card = %+v", off)
	}
	mustAdminCard(t, e, e.member.ID, protocol.MethodChildSettings, protocol.ChildSettingsParams{Choice: &protocol.ChildChoiceSetting{Harness: "claude"}})
	foreign := protocol.ChildSettingsParams{Choice: &protocol.ChildChoiceSetting{Harness: "claude", AccountMemberID: "other"}}
	if _, perr := adminCardFor(t, e, e.member.ID, protocol.MethodChildSettings, foreign); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("foreign choice card = %v, want denied", perr)
	}
	if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodChildSettings, repoParams(t, foreign)); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("foreign choice = %v, want denied", perr)
	}
	const want = "child.settings: only you turn subsessions on, in Settings → Subsessions; the Assistant turns them off"
	for _, p := range []protocol.ChildSettingsParams{
		{Enabled: new(true)},
		{Choice: &protocol.ChildChoiceSetting{Harness: "claude", On: true}},
		{Enabled: new(false), Choice: &protocol.ChildChoiceSetting{Harness: "codex", On: true}},
	} {
		_, perr := adminCardFor(t, e, e.member.ID, protocol.MethodChildSettings, p)
		refusedWith(t, "card", perr, want)
		refusedWith(t, "call", runAdminCard(t, e, e.member.ID, protocol.MethodChildSettings, p, anyCard), want)
		if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodChildSettings, repoParams(t, p)); perr != nil {
			t.Errorf("%+v by hand: %v", p, perr)
		}
	}
}

// TestDeleteCardRefusesWhatACardCannotList: a delete card lists every
// session it deletes; when the list does not fit a card, the refusal says
// to delete the workspace from its page in the dashboard.
func TestDeleteCardRefusesWhatACardCannotList(t *testing.T) {
	t.Parallel()
	e := workspaceCardEnv(t)
	w := &domain.Workspace{Name: "web", BaseBranch: "main", OwnerID: e.member.ID}
	if err := e.db.CreateWorkspace(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	title := strings.Repeat("a long session title ", 50)
	for range 40 {
		if err := e.db.CreateRun(t.Context(), &domain.Run{WorkspaceID: w.ID, MemberID: e.member.ID, Task: "x", Title: title, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunCompleted}); err != nil {
			t.Fatal(err)
		}
	}
	_, perr := adminCardFor(t, e, e.member.ID, protocol.MethodWorkspaceDelete, protocol.WorkspaceDeleteParams{WorkspaceID: string(w.ID)})
	want := "A delete card lists every session it deletes, and the 40 sessions of web do not fit on one. Delete web from its page in the dashboard."
	if perr == nil || perr.Code != protocol.CodeConflict || perr.Message != want {
		t.Fatalf("card = %+v, want %q", perr, want)
	}
}
