package sshd

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// envRuns is fakeRuns with an environment that runs or not and drafts
// recipe. Its status names container, its generation and saved; current
// is the container the scheduler holds when a stop or reset runs.
type envRuns struct {
	*fakeRuns
	mu          sync.Mutex
	running     bool
	recipe      string
	container   string
	current     string
	saved       string
	installErr  error
	installOut  string
	installCode int
}

func (f *fakeRuns) DraftRunningEnvironment(ctx context.Context, member domain.MemberID, _ time.Time) (string, error) {
	return f.DraftEnvironment(ctx, member)
}

func (f *fakeRuns) StopTerminalOf(ctx context.Context, member domain.MemberID, _ string) error {
	return f.StopTerminal(ctx, member)
}

func (f *fakeRuns) ResetEnvironmentOf(ctx context.Context, member domain.MemberID, _ string) error {
	return f.ResetEnvironment(ctx, member)
}

func (r *envRuns) set(running bool, recipe string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.running, r.recipe = running, recipe
}

func (r *envRuns) TerminalStatus(context.Context, domain.MemberID) (domain.TerminalStatus, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return domain.TerminalStatus{Running: r.running, SavedImage: r.saved, Tabs: []string{"main"}, Container: r.container, Generation: envGeneration(r.container)}, nil
}

// DraftEnvironment starts the environment when it is not running.
func (r *envRuns) DraftEnvironment(_ context.Context, member domain.MemberID) (string, error) {
	if err := r.record("env-draft-start:" + string(member)); err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.recipe, nil
}

func (r *envRuns) DraftRunningEnvironment(_ context.Context, member domain.MemberID, at time.Time) (string, error) {
	r.mu.Lock()
	running := r.running
	r.mu.Unlock()
	if !running {
		return "", scheduler.ErrTerminalNotRunning
	}
	if err := r.record("env-draft:" + string(member)); err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.recipe + "# drafted " + at.Format(time.RFC3339Nano) + "\n", nil
}

func (r *envRuns) StopTerminalOf(_ context.Context, member domain.MemberID, generation string) error {
	if envGeneration(r.held()) != generation {
		return scheduler.ErrEnvironmentChanged
	}
	return r.record("terminal-stop:" + string(member))
}

func (r *envRuns) ResetEnvironmentOf(_ context.Context, member domain.MemberID, generation string) error {
	if envGeneration(r.held()) != generation {
		return scheduler.ErrEnvironmentChanged
	}
	return r.record("env-reset:" + string(member))
}

// envGeneration is the generation of the environment in container, 26
// characters as the scheduler's are.
func envGeneration(container string) string {
	sum := sha256.Sum256([]byte(container))
	return base32.StdEncoding.EncodeToString(sum[:])[:26]
}

func (r *envRuns) held() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.current
}

func (r *envRuns) AgentInstallOutput(member domain.MemberID, offset int64, _ string) protocol.AgentInstallOutputResult {
	return protocol.AgentInstallOutputResult{Name: string(member), Offset: offset}
}

func (r *envRuns) InstallAgent(_ context.Context, member domain.MemberID, _ harness.Profile, command string) (string, int, error) {
	if err := r.record("agent-install:" + string(member) + ":" + command); err != nil {
		return "", 0, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.installErr != nil {
		return "", 0, r.installErr
	}
	return r.installOut, r.installCode, nil
}

func (r *envRuns) LoginProblem(member, account domain.MemberID, agent string, profile harness.Profile) (string, bool, error) {
	return "", false, r.record("login-problem:" + agent)
}

// containerA and containerB are container ids as Docker writes them.
const (
	containerA = "e1dca451e46313e58d36ee949cd0ef142e5b2a68cf9cf3fea014fb5263249734"
	containerB = "5e759af9531528801713a055c9a09540ae8fe61a26cc22e7a68285fb800a37c3"
)

const recipeA = "#!/bin/sh\nset -e\nsudo apt-get install -y ripgrep\n"

func newEnvironmentEnv(t *testing.T) (*testEnv, *envRuns, *memberhome.Manager) {
	t.Helper()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	runs := &envRuns{running: true, recipe: recipeA, container: containerA, current: containerA, saved: "cloudfield/member-mem-ada:x7kq2m4vnp6rt3wz5yb8cd9fgh"}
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
	if card.Card.Lost != "deletes the sandbox, unsaved changes and your saved image." {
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

// TestEnvironmentCardShowsEachValueOnce: the stop and reset cards show
// each value they pin once, as a fact and not again as a line, and are
// refused when a value they show is shaped like a secret.
func TestEnvironmentCardShowsEachValueOnce(t *testing.T) {
	t.Parallel()
	e, runs, _ := newEnvironmentEnv(t)
	for _, action := range []string{protocol.DailyEnvironmentStop, protocol.DailyEnvironmentReset} {
		card := mustEnvCard(t, e, protocol.DailyEnvironmentParams{Action: action})
		for _, l := range card.Card.Lines {
			if slices.ContainsFunc(card.Card.Facts, func(f protocol.DailyFact) bool { return f.Value == l.Value }) {
				t.Errorf("%s card shows %q twice: line %+v, facts %+v", action, l.Value, card.Card.Lines, card.Card.Facts)
			}
		}
	}
	runs.mu.Lock()
	runs.saved = "env:key=" + madeUpKey
	runs.mu.Unlock()
	if _, perr := envCard(t, e, e.member.ID, protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentReset}); perr == nil || strings.Contains(perr.Message, madeUpKey) {
		t.Fatalf("reset card of a secret-shaped image = %+v, want refused without it", perr)
	}
}

// TestEnvironmentCardShowsAContainerIDItCanShow: stop and reset cards for a
// container with a 64-hex-digit id show it as its first 32 hex digits, so
// nothing on them is a run the secret screen refuses, and they run.
func TestEnvironmentCardShowsAContainerIDItCanShow(t *testing.T) {
	t.Parallel()
	e, _, _ := newEnvironmentEnv(t)
	for _, action := range []string{protocol.DailyEnvironmentStop, protocol.DailyEnvironmentReset} {
		card := mustEnvCard(t, e, protocol.DailyEnvironmentParams{Action: action})
		showsNoLongRun(t, action, card.Card)
		if !slices.Contains(card.Card.Facts, protocol.DailyFact{Name: "container", Label: "Container", Value: containerA[:32]}) {
			t.Errorf("%s card facts = %+v, want the container's first 32 hex digits", action, card.Card.Facts)
		}
		if _, perr := runEnvCard(t, e, e.member.ID, card); perr != nil {
			t.Fatalf("approved %s = %+v", action, perr)
		}
	}
	if got := append(runsRecorded(e, "terminal-stop"), runsRecorded(e, "env-reset")...); len(got) != 2 {
		t.Fatalf("approved stop and reset ran %v", got)
	}
}

// TestRecipeCardDraftsOnlyInARunningEnvironment:a recipe is drafted only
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

// TestEnvironmentCardButtonsNameTheEnvironment: the stop and reset buttons
// name what they act on, apart from the Assistant's own Stop.
func TestEnvironmentCardButtonsNameTheEnvironment(t *testing.T) {
	t.Parallel()
	e, _, _ := newEnvironmentEnv(t)
	for action, want := range map[string]string{protocol.DailyEnvironmentStop: "Stop environment", protocol.DailyEnvironmentReset: "Reset environment"} {
		if got := mustEnvCard(t, e, protocol.DailyEnvironmentParams{Action: action}).Card.Confirm; got != want {
			t.Errorf("%s card button = %q, want %q", action, got, want)
		}
	}
}
