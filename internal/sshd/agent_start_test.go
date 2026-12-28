package sshd

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

// Starting a Standard session's stopped agent ends the shell its terminal
// runs, so it yields to another member who controls the session, as the
// other calls that take no lease do. With the agent running, or in the
// controller's own hands, nothing is refused.
func TestStartingAStoppedAgentYieldsToAnotherMembersControl(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.Control = control.New(control.Config{}) })
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunNeedsAttention}
	if err := e.store.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.srv.cfg.Control.Acquire(string(run.ID), string(bob.ID), "bob-tab", false); err != nil {
		t.Fatal(err)
	}
	calls := map[string]func(domain.MemberID) *protocol.Error{
		protocol.MethodRunResume: func(member domain.MemberID) *protocol.Error {
			_, perr := callJSON(t, e, member, protocol.MethodRunResume, protocol.RunIDParams{RunID: string(run.ID)})
			return perr
		},
		protocol.MethodRunConversation: func(member domain.MemberID) *protocol.Error {
			_, perr := callJSON(t, e, member, protocol.MethodRunConversation, protocol.RunConversationParams{RunID: string(run.ID), Action: protocol.RunConversationNew})
			return perr
		},
	}
	for method, call := range calls {
		if perr := call(e.member.ID); perr != nil {
			t.Fatalf("%s while the agent runs = %+v, want it to reach the scheduler", method, perr)
		}
	}
	e.runs.mu.Lock()
	e.runs.conversationErrs = map[domain.RunID]string{run.ID: "the agent exited with code 0"}
	e.runs.calls = nil
	e.runs.mu.Unlock()
	for method, call := range calls {
		perr := call(e.member.ID)
		var data struct {
			Reason   string `json:"reason"`
			MemberID string `json:"member_id"`
		}
		want := fmt.Sprintf("%s: Bob controls session %s, so the shell in its agent's terminal is theirs to end; ask them, or take control in the dashboard", method, run.ID)
		if perr == nil || perr.Code != protocol.CodeConflict || perr.Message != want || json.Unmarshal(perr.Data, &data) != nil ||
			data.Reason != protocol.ErrorReasonControlHeld || data.MemberID != string(bob.ID) {
			t.Fatalf("%s while Bob controls the session = %+v, want %q", method, perr, want)
		}
	}
	if got := e.runs.Calls(); len(got) != 0 {
		t.Fatalf("the refused calls reached the scheduler: %v", got)
	}
	for method, call := range calls {
		if perr := call(bob.ID); perr != nil {
			t.Fatalf("%s from the controller's member = %+v", method, perr)
		}
	}
	want := []string{fmt.Sprintf("conversation:%s:%s:true", run.ID, bob.ID), fmt.Sprintf("resume:%s:%s", run.ID, bob.ID)}
	if got := slices.Sorted(slices.Values(e.runs.Calls())); !slices.Equal(got, want) {
		t.Fatalf("the controller's calls = %v, want %v", got, want)
	}
}

// The session's record can be behind its terminal, so the scheduler checks
// control again where it starts the agent. Its refusal reads as the
// handler's own.
func TestTheSchedulersRefusalOfAStartNamesTheController(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.Control = control.New(control.Config{}) })
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.store.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	e.runs.setErr(&scheduler.ControlHeldError{Holder: bob.ID})
	for method, params := range map[string]any{
		protocol.MethodRunResume:       protocol.RunIDParams{RunID: string(run.ID)},
		protocol.MethodRunConversation: protocol.RunConversationParams{RunID: string(run.ID), Action: protocol.RunConversationNew},
	} {
		_, perr := callJSON(t, e, e.member.ID, method, params)
		var data struct {
			Reason   string `json:"reason"`
			MemberID string `json:"member_id"`
		}
		want := fmt.Sprintf("%s: Bob controls session %s, so the shell in its agent's terminal is theirs to end; ask them, or take control in the dashboard", method, run.ID)
		if perr == nil || perr.Code != protocol.CodeConflict || perr.Message != want || json.Unmarshal(perr.Data, &data) != nil ||
			data.Reason != protocol.ErrorReasonControlHeld || data.MemberID != string(bob.ID) {
			t.Fatalf("%s the scheduler refused for Bob's control = %+v, want %q", method, perr, want)
		}
	}
}
