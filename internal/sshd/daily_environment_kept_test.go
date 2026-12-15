package sshd

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const (
	madeUpInstallOutput = "made-up-install-output"
	madeUpSignIn        = "made-up-sign-in-0123"
)

// homeFile writes a made-up file at rel in member's home.
func homeFile(t *testing.T, homes *memberhome.Manager, member domain.MemberID, rel, content string) {
	t.Helper()
	home, err := homes.Path(member)
	if err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(home, filepath.FromSlash(rel))
	if err = os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// defineAgent stores member's own definition of name, as a person's
// agent.register would.
func defineAgent(t *testing.T, e *testEnv, name, def string) {
	t.Helper()
	if err := e.db.UpsertHarnessDefinition(t.Context(), &store.HarnessDefinition{MemberID: e.member.ID, Name: name, Definition: []byte(def)}); err != nil {
		t.Fatal(err)
	}
}

// TestDailyEnvironmentCardNeverShowsASecret: a card that would show text
// shaped like a secret, such as a drafted recipe line, is refused without
// the text.
func TestDailyEnvironmentCardNeverShowsASecret(t *testing.T) {
	t.Parallel()
	e, runs, _ := newEnvironmentEnv(t)
	runs.set(true, recipeA+"export API_TOKEN=sk-made-up-000000000000000000000000\n")
	_, perr := envCard(t, e, e.member.ID, protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentDraftRecipe})
	if perr == nil || perr.Code != protocol.CodeDenied || strings.Contains(perr.Message, "sk-made-up") {
		t.Fatalf("recipe holding a key = %+v, want refused without it", perr)
	}
}

// installedClaude plants an executable ~/.local/bin/claude in member's
// home, so the home holds an installed Claude Code.
func installedClaude(t *testing.T, homes *memberhome.Manager, member domain.MemberID) {
	t.Helper()
	homeFile(t, homes, member, ".local/bin/claude", "#!/bin/sh\n")
	home, err := homes.Path(member)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(filepath.Join(home, ".local/bin/claude"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// TestDailyInstallTimeoutDropsOutput: an install that fails or runs out of
// time answers a status that holds none of the command's output.
func TestDailyInstallTimeoutDropsOutput(t *testing.T) {
	t.Parallel()
	e, runs, _ := newEnvironmentEnv(t)
	install := protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentAgentInstall, Agent: "claude"}
	runs.mu.Lock()
	runs.installErr = errors.New("agent install: did not finish within 10m0s; the end of its output:\n" + madeUpInstallOutput)
	runs.mu.Unlock()
	if _, perr := runEnvCard(t, e, e.member.ID, mustEnvCard(t, e, install)); perr == nil || strings.Contains(perr.Message, madeUpInstallOutput) {
		t.Errorf("install past its time = %+v, want refused without its output", perr)
	}
	runs.mu.Lock()
	runs.installErr, runs.installOut, runs.installCode = nil, madeUpInstallOutput, 2
	runs.mu.Unlock()
	out, perr := runEnvCard(t, e, e.member.ID, mustEnvCard(t, e, install))
	raw, _ := json.Marshal(out)
	if perr != nil || strings.Contains(string(raw), madeUpInstallOutput) || out.Error == "" {
		t.Errorf("failed install = %s, %+v, want a status without its output", raw, perr)
	}
}

// TestDailyResetAndStopRejectReplacement: a stop or reset card acts only on
// the container it was made for, never on one that replaced it.
func TestDailyResetAndStopRejectReplacement(t *testing.T) {
	t.Parallel()
	e, runs, _ := newEnvironmentEnv(t)
	for _, action := range []string{protocol.DailyEnvironmentStop, protocol.DailyEnvironmentReset} {
		card := mustEnvCard(t, e, protocol.DailyEnvironmentParams{Action: action})
		runs.mu.Lock()
		runs.current = "container-2"
		runs.mu.Unlock()
		if _, perr := runEnvCard(t, e, e.member.ID, card); perr == nil || perr.Code != protocol.CodeConflict {
			t.Errorf("%s once the container was replaced = %+v, want refused", action, perr)
		}
		runs.mu.Lock()
		runs.container = "container-2"
		runs.mu.Unlock()
		if _, perr := runEnvCard(t, e, e.member.ID, card); perr == nil || perr.Code != protocol.CodeConflict {
			t.Errorf("%s card for the old container = %+v, want refused", action, perr)
		}
		runs.mu.Lock()
		runs.container, runs.current = "container-1", "container-1"
		runs.mu.Unlock()
	}
	if got := append(runsRecorded(e, "terminal-stop"), runsRecorded(e, "env-reset")...); len(got) != 0 {
		t.Fatalf("a replaced environment was acted on: %v", got)
	}
	if _, perr := runEnvCard(t, e, e.member.ID, mustEnvCard(t, e, protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentStop})); perr != nil {
		t.Fatalf("stop of the same container = %+v", perr)
	}
}

// TestEnvironmentCardsRenderAndMatch: every environment card holds the
// shape the dashboard reads: lists, never null, and known kinds.
func TestEnvironmentCardsRenderAndMatch(t *testing.T) {
	t.Parallel()
	e, _, homes := newEnvironmentEnv(t)
	installedClaude(t, homes, e.member.ID)
	defineAgent(t, e, "mine", `{"Name":"mine","Executable":"mine","TUIArgs":["mine"],"HeadlessArgs":["mine"]}`)
	bodies := []string{protocol.DailyBodyText, protocol.DailyBodyDiff, protocol.DailyBodyCommand, protocol.DailyBodyTable}
	for _, p := range []protocol.DailyEnvironmentParams{
		{Action: protocol.DailyEnvironmentStop},
		{Action: protocol.DailyEnvironmentReset},
		{Action: protocol.DailyEnvironmentDraftRecipe},
		{Action: protocol.DailyEnvironmentAgentInstall, Agent: "claude"},
		{Action: protocol.DailyEnvironmentAgentRemove, Agent: "claude"},
		{Action: protocol.DailyEnvironmentAgentRemove, Agent: "mine"},
	} {
		card := mustEnvCard(t, e, p)
		raw, err := json.Marshal(card.Card)
		if err != nil {
			t.Fatal(err)
		}
		var shape struct {
			Title  string           `json:"title"`
			Target map[string]any   `json:"target"`
			Lines  []map[string]any `json:"lines"`
			Facts  []map[string]any `json:"facts"`
			Body   *struct {
				Kind string      `json:"kind"`
				Rows *[][]string `json:"rows"`
			} `json:"body"`
		}
		if err = json.Unmarshal(raw, &shape); err != nil {
			t.Fatal(err)
		}
		switch {
		case shape.Title == "", shape.Target["kind"] != protocol.DailyTargetEnvironment, shape.Lines == nil, shape.Facts == nil:
			t.Errorf("%s %s card = %s, want a title, the environment, and lists of lines and facts", p.Action, p.Agent, raw)
		case shape.Body != nil && (!slices.Contains(bodies, shape.Body.Kind) || shape.Body.Kind == protocol.DailyBodyTable && shape.Body.Rows == nil):
			t.Errorf("%s %s card body = %s", p.Action, p.Agent, raw)
		}
	}
}

// TestRecipeNeverStartsAndSurvivesMinuteChange: a recipe is drafted only in
// an environment already running, never by starting one, and the run
// drafts it as of the card, so an unchanged recipe runs whatever the time.
func TestRecipeNeverStartsAndSurvivesMinuteChange(t *testing.T) {
	t.Parallel()
	e, runs, homes := newEnvironmentEnv(t)
	recipe := protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentDraftRecipe}
	runs.set(false, recipeA)
	if _, perr := envCard(t, e, e.member.ID, recipe); perr == nil {
		t.Fatal("recipe card in a stopped environment, want refused")
	}
	runs.set(true, recipeA)
	card := mustEnvCard(t, e, recipe)
	time.Sleep(time.Millisecond)
	if _, perr := runEnvCard(t, e, e.member.ID, card); perr != nil {
		t.Fatalf("unchanged recipe later = %+v, want saved", perr)
	}
	if read, err := homes.HomeRead(t.Context(), e.member.ID, protocol.EnvRecipePath); err != nil || !strings.Contains(string(read.Content), "ripgrep") {
		t.Fatalf("recipe = %q, %v", read.Content, err)
	}
	if got := runsRecorded(e, "env-draft-start"); len(got) != 0 {
		t.Fatalf("drafting started the environment: %v", got)
	}
}

// TestDailyTouchesNoOtherLogin: a recipe draft, an agent install and an
// agent remove read or delete nothing where a sign-in is kept: the recipe
// and links a definition declares as its login are refused before they are
// read, and an install checks only that the agent is installed.
func TestDailyTouchesNoOtherLogin(t *testing.T) {
	t.Parallel()
	e, _, homes := newEnvironmentEnv(t)
	installedClaude(t, homes, e.member.ID)
	homeFile(t, homes, e.member.ID, protocol.EnvRecipePath, madeUpSignIn)
	defineAgent(t, e, "mine", `{"Name":"mine","Executable":"mine","TUIArgs":["mine"],"HeadlessArgs":["mine"],"CredentialPaths":["/root/.aether/environment.sh","/root/.local/bin/claude"]}`)
	for _, p := range []protocol.DailyEnvironmentParams{
		{Action: protocol.DailyEnvironmentDraftRecipe},
		{Action: protocol.DailyEnvironmentAgentRemove, Agent: "claude"},
	} {
		if _, perr := envCard(t, e, e.member.ID, p); perr == nil || !strings.Contains(perr.Message, "is where a sign-in is kept") || strings.Contains(perr.Message, madeUpSignIn) {
			t.Errorf("%s over a declared login = %+v, want refused", p.Action, perr)
		}
	}
	if got := append(runsRecorded(e, "env-draft"), runsRecorded(e, "agent-remove")...); len(got) != 0 {
		t.Errorf("a declared login was read or removed: %v", got)
	}
	install := mustEnvCard(t, e, protocol.DailyEnvironmentParams{Action: protocol.DailyEnvironmentAgentInstall, Agent: "codex"})
	if _, perr := runEnvCard(t, e, e.member.ID, install); perr != nil {
		t.Fatal(perr)
	}
	if got := runsRecorded(e, "login-problem"); len(got) != 0 {
		t.Errorf("an install read an agent's login: %v", got)
	}
}
