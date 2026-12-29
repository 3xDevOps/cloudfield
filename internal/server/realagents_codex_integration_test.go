//go:build integration

package server

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestIntegrationRealCodexEnhancedSession reads what the real Enhanced
// Codex adapter offers a session without a model's help, its sign-in
// methods and model list, then asks for an approval in a mode that is not
// full access.
func TestIntegrationRealCodexEnhancedSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	r := startRealAgents(ctx, t, nil)
	a := &realAgentRun{srv: r.srv, ctrl: r.ctrl, model: r.model, workspace: string(r.e.ws.ID), agent: "codex", mode: domain.LaunchACP, marker: "real-agent-codex-enhanced-session"}
	gate := a.marker + "/gate"
	r.model.script(gate, step{command: realAgentCommand})
	r.launch(t, a, tagged(gate)+" run the command, then stop.")
	a.waitFor(ctx, t, "the tool call's output", func() bool { return r.model.saw(tagged(gate), realAgentOutput) })
	a.waitIdle(ctx, t, 0)
	run := domain.RunID(a.run.ID)
	sched := r.srv.srv.sched
	state := func() acphost.State {
		stream, err := sched.ACPSubscribe(run, 0)
		if err != nil {
			t.Fatalf("ACP subscribe: %v", err)
		}
		stream.Cancel()
		if stream.State == nil {
			t.Fatal("no live session")
		}
		return *stream.State
	}

	t.Run("sign-in methods", func(t *testing.T) {
		var methods []struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(state().AuthMethods, &methods); err != nil {
			t.Fatalf("auth methods %s: %v", state().AuthMethods, err)
		}
		var ids []string
		for _, m := range methods {
			ids = append(ids, m.ID)
		}
		// codex-acp src/CodexAuthMethod.ts getCodexAuthMethods: no chat-gpt
		// under the NO_BROWSER=1 the session's keeper sets, and the device
		// code method for a client that declares URL elicitation.
		if want := []string{"api-key", "chat-gpt-device-code"}; !slices.Equal(ids, want) {
			t.Errorf("auth methods %q, want %q", ids, want)
		}
	})

	t.Run("model list", func(t *testing.T) {
		values := optionValues(t, state().ConfigOptions, "model")
		// codex-rs/models-manager/models.json at rust-v0.172.0, the default
		// provider's catalog when the mock answers no /models.
		for _, want := range []string{"gpt-6.2-sol", "gpt-6.2-astra", "gpt-6.1-terra"} {
			if !slices.Contains(values, want) {
				t.Errorf("model option values %q lack %s", values, want)
			}
		}
	})

	t.Run("approval", func(t *testing.T) {
		options := func() (ids []string, mode any) {
			var options []struct {
				ID           string `json:"id"`
				CurrentValue any    `json:"currentValue"`
			}
			_ = json.Unmarshal(state().ConfigOptions, &options)
			for _, o := range options {
				ids = append(ids, o.ID)
				if o.ID == "mode" {
					mode = o.CurrentValue
				}
			}
			slices.Sort(ids)
			return ids, mode
		}
		before, _ := options()
		if err := sched.ACPSetOption(ctx, run, "mode", "read-only"); err != nil {
			t.Fatalf("set the read-only mode: %v", err)
		}
		a.waitFor(ctx, t, "the read-only mode", func() bool {
			_, mode := options()
			return mode == "read-only"
		})
		// codex-acp 2.13.0 answers a change with the whole option list
		// (b7ac0bf), which replaces the session's.
		if after, _ := options(); !slices.Equal(after, before) {
			t.Errorf("options after the mode change %q, want the same as before, %q", after, before)
		}
		const command = "echo cloudfield-approved"
		turn := a.marker + "/approval"
		r.model.script(turn, step{command: command, escalated: true}, step{command: reportCommand("answered", turn)})
		if err := r.ctrl.Call(protocol.MethodRunInject, protocol.RunInjectParams{
			RunID: a.run.ID, Message: tagged(turn) + " do the scripted steps.", IdempotencyKey: turn,
		}, nil); err != nil {
			t.Fatalf("run.inject: %v", err)
		}
		var asked acphost.Request
		// The run's Needs you follows the request on its own callback.
		a.waitFor(ctx, t, "the approval request with the run needing you", func() bool {
			for _, req := range state().Pending {
				if req.Kind == acphost.RequestPermission {
					asked = req
					return needsYou(a.get(t))
				}
			}
			return false
		})
		// codex-acp 2.13.0 CommandReporter.ts: a command not yet started is
		// titled by the command; 2.1.1 titled it "Run command".
		if !strings.HasPrefix(asked.Title, command) || asked.Auto != nil {
			t.Errorf("approval %+v, want one titled %q a person answers", asked, command)
		}
		allow := ""
		for _, o := range asked.Options {
			if o.Kind == "allow_once" {
				allow = o.ID
			}
		}
		if allow == "" {
			t.Fatalf("approval options %+v offer no allow_once", asked.Options)
		}
		if err := sched.ACPAnswer(run, asked.ID, allow, nil); err != nil {
			t.Fatalf("answer: %v", err)
		}
		a.waitFor(ctx, t, "the approved command's output", func() bool { return r.model.saw(tagged(turn), "cloudfield-approved\\n") })
	})
}

// optionValues are the values a session's config option offers, from the
// options of each of its groups or from its own.
func optionValues(t *testing.T, raw json.RawMessage, id string) []string {
	t.Helper()
	var options []struct {
		ID      string          `json:"id"`
		Options json.RawMessage `json:"options"`
	}
	if err := json.Unmarshal(raw, &options); err != nil {
		t.Fatalf("config options %s: %v", raw, err)
	}
	type value struct {
		Value   string  `json:"value"`
		Options []value `json:"options"`
	}
	var out []string
	for _, o := range options {
		if o.ID != id {
			continue
		}
		var values []value
		if err := json.Unmarshal(o.Options, &values); err != nil {
			t.Fatalf("option %s values %s: %v", id, o.Options, err)
		}
		for _, v := range values {
			if v.Value != "" {
				out = append(out, v.Value)
			}
			for _, g := range v.Options {
				out = append(out, g.Value)
			}
		}
	}
	if len(out) == 0 {
		t.Fatalf("no %s option in %s", id, raw)
	}
	return out
}
