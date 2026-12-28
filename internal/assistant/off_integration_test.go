//go:build integration && linux

package assistant

import (
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/assistanttest"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestIntegrationTurningTheAssistantOffAfterAPrompt runs the acpmock agent
// in a real Docker container: after a prompt the next adapter waits in a
// fresh container, and turning the assistant off destroys that container,
// with which Docker forgets the adapter's exec. Turning off returns no
// error and forgets the adapter, a prompt is refused while off, and once on
// again a prompt runs.
func TestIntegrationTurningTheAssistantOffAfterAPrompt(t *testing.T) {
	server := assistanttest.BuildBinary(t, "./cmd/cloudfield-server", "cloudfield-server")
	agent := assistanttest.BuildBinary(t, "./internal/acphost/acpmock/agent", "agent")
	r := newBackgroundRig(t, server, agent)
	if e := r.turn(t, "run echo one", false); e.State != protocol.AssistantQueueDone || e.Reply != "one\n" {
		t.Fatalf("first prompt = %s %q, want done with one", e.State, e.Reply)
	}
	first := r.host.Container("m1")
	deadline := time.Now().Add(60 * time.Second)
	for {
		row, err := r.svc.cfg.Store.GetAssistantSession(t.Context(), "m1")
		if err != nil {
			t.Fatal(err)
		}
		if row.ExecIdentity != "" && r.host.Container("m1") != first {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the next adapter did not start in a fresh container after the turn")
		}
		time.Sleep(50 * time.Millisecond)
	}

	use := func(on bool) {
		t.Helper()
		got, err := r.svc.SetSettings(t.Context(), "m1", protocol.AssistantSettingsParams{UseAssistant: &on})
		if err != nil || got.UseAssistant != on {
			t.Fatalf("turn the assistant %v = %+v, %v; want no error", on, got, err)
		}
	}
	use(false)
	if r.host.Container("m1") != "" {
		t.Fatal("the assistant's container outlived turning it off")
	}
	row, err := r.svc.cfg.Store.GetAssistantSession(t.Context(), "m1")
	if err != nil || row.ExecIdentity != "" {
		t.Fatalf("session after turning off = %+v, %v; want no adapter recorded", row, err)
	}
	if _, err = r.svc.Prompt(t.Context(), "m1", "run echo off", "key-off", nil, Door(protocol.AssistantDoorDashboard)); !errors.Is(err, ErrOff) {
		t.Fatalf("prompt while off = %v, want ErrOff", err)
	}

	use(true)
	if e := r.turn(t, "run echo two", false); e.State != protocol.AssistantQueueDone || e.Reply != "two\n" {
		t.Fatalf("prompt after turning it on = %s %q, want done with two", e.State, e.Reply)
	}
}
