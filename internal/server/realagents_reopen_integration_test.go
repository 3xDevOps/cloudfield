//go:build integration

package server

import (
	"context"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
)

// unprovenReopen is why an agent with an Enhanced mode has no case in
// TestIntegrationReleasedAgentsReopenTheirConversation. The timed release
// holds its sessions.
var unprovenReopen = map[string]string{
	"cursor": "Cursor CLI asks only a server that speaks Cursor's own API, sign-in included, which the mock model does not",
}

// Every shipped agent with an Enhanced mode loses its sandbox to a release
// and goes on with its conversation in a new one: the model's next request
// carries what a command printed before, which no brief or transcript of
// Cloudfield's gives the agent. harness.Capabilities.Reopens says exactly
// which agents have a case here. The agents keep their databases where a
// session VM mounts the session's state disk.
func TestIntegrationReleasedAgentsReopenTheirConversation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	r := startRealAgents(ctx, t, nil)
	r.useVMStateDirs(ctx, t)
	r.configureMoreAgents(t)

	agents := r.reopenAgents()
	for _, p := range harness.Profiles() {
		if p.EnhancedSupport() == harness.EnhancedNone {
			continue
		}
		tested := slices.ContainsFunc(agents, func(ag realAgent) bool { return ag.harness == p.Name })
		if tested == (unprovenReopen[p.Name] != "") {
			t.Errorf("%s: has a case here: %v; want a case or a reason in unprovenReopen, and not both", p.Name, tested)
		}
		if p.Capabilities.Reopens != tested {
			t.Errorf("%s: Capabilities.Reopens = %v, want %v: whether it has a case here", p.Name, p.Capabilities.Reopens, tested)
		}
	}
	t.Run("agents", func(t *testing.T) {
		for _, ag := range agents {
			t.Run(ag.name, func(t *testing.T) {
				t.Parallel()
				a := r.told(ctx, t, ag, "released")
				before := r.conversation(ctx, t, a)
				r.releaseSandbox(ctx, t, a)
				r.resumeEnded(ctx, t, a)
				r.answersFromBefore(ctx, t, a)
				if after := r.conversation(ctx, t, a); after != before {
					t.Errorf("the session reopened conversation %q, want the recorded %q", after, before)
				}
			})
		}
	})
}

// reopenAgents are the agents a released session must come back with: the
// suite's, and the ones configureMoreAgents sets up.
func (r *realAgents) reopenAgents() []realAgent {
	agents := r.agents()
	for _, name := range []string{"pi", "omp", "copilot", "gemini"} {
		agents = append(agents, realAgent{name: name, harness: name, ctrl: r.ctrl, ssh: r.sshClient})
	}
	return agents
}

// conversation is the conversation id a's session has recorded, which the
// timed release asks for.
func (r *realAgents) conversation(ctx context.Context, t *testing.T, a *realAgentRun) string {
	t.Helper()
	row, err := a.srv.srv.db.GetRun(ctx, domain.RunID(a.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if !domain.ValidAgentSessionID(row.HarnessSessionID) {
		t.Fatalf("the session recorded conversation %q, not a valid id", row.HarnessSessionID)
	}
	return row.HarnessSessionID
}

// copilotModelEnv makes Copilot ask the provider in its environment for the
// mock model. Cloudfield passes only the provider's address and key.
var copilotModelEnv = map[string]string{"COPILOT_PROVIDER_TYPE": "anthropic", "COPILOT_MODEL": "mock-model"}

// useVMStateDirs lays the agents' databases out as a session VM does
// (scheduler.vmStateMounts and ompBrokerMount), in the home.
func (r *realAgents) useVMStateDirs(ctx context.Context, t *testing.T) {
	t.Helper()
	const home = "/root"
	env := map[string]string{
		"XDG_DATA_HOME": path.Join(home, ".local/share"), "XDG_STATE_HOME": path.Join(home, ".local/state"),
	}
	maps.Copy(env, copilotModelEnv)
	for _, p := range harness.Profiles() {
		for _, state := range p.VMState {
			for _, member := range []domain.MemberID{r.e.ada.id, r.e.bo.id} {
				if err := os.MkdirAll(filepath.Join(r.e.dataDir, "homes", string(member), state.Dir), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if state.Env != "" {
				env[state.Env] = path.Join(home, state.Dir, state.File)
			}
		}
	}
	if err := r.srv.srv.db.SetWorkspaceEnvironment(ctx, r.e.ws.ID, domain.WorkspaceEnvironment{Variables: env}); err != nil {
		t.Fatal(err)
	}
}

// configureMoreAgents points pi, omp, Copilot and Gemini CLI, in Ada's home,
// at the mock model.
func (r *realAgents) configureMoreAgents(t *testing.T) {
	t.Helper()
	modelURL := os.Getenv("ANTHROPIC_BASE_URL")
	t.Setenv("COPILOT_PROVIDER_BASE_URL", modelURL)
	t.Setenv("COPILOT_PROVIDER_API_KEY", realAgentKey)
	t.Setenv("GOOGLE_GEMINI_BASE_URL", modelURL)
	t.Setenv("GEMINI_API_KEY", realAgentKey)
	for name, body := range map[string]string{
		".pi/agent/models.json":   `{"providers":{"mock":{"baseUrl":"` + modelURL + `","api":"anthropic-messages","apiKey":"` + realAgentKey + `","models":[{"id":"mock-model"}]}}}`,
		".pi/agent/settings.json": `{"defaultProvider":"mock","defaultModel":"mock-model"}`,
		".omp/agent/models.yml":   "providers:\n  mock:\n    baseUrl: " + modelURL + "\n    api: anthropic-messages\n    apiKey: " + realAgentKey + "\n    models:\n      - id: mock-model\n",
		".omp/agent/config.yml":   "modelRoles:\n  default: mock/mock-model\n",
		".gemini/settings.json":   `{"security":{"auth":{"selectedType":"gemini-api-key"}}}`,
	} {
		file := filepath.Join(r.e.dataDir, "homes", string(r.e.ada.id), name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
