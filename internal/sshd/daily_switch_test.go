package sshd

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestDailyAdditionsToSharedMethodsFollowTheSwitch: run.launch refuses the
// Assistant branch and permission_prompts while assistant-actions
// is off, and a person never.
func TestDailyAdditionsToSharedMethodsFollowTheSwitch(t *testing.T) {
	t.Parallel()
	off := newDailyEnv(t, false)
	on := newDailyEnv(t, true)
	for field, change := range map[string]func(*protocol.RunLaunchParams){
		"branch":             func(p *protocol.RunLaunchParams) { p.Branch = "fix/login-flake" },
		"permission_prompts": func(p *protocol.RunLaunchParams) { p.PermissionPrompts = protocol.PermissionPromptsAsk },
	} {
		want := "run.launch: " + field + " needs the server option assistant-actions, which is off"
		raw := dailyLaunch(t, off, change)
		_, perr := off.srv.AssistantLocal(off.member.ID).Call(t.Context(), protocol.MethodRunLaunch, raw)
		if perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want {
			t.Fatalf("the Assistant's launch with %s and the option off = %v, want %q", field, perr, want)
		}
		if _, perr = off.srv.Local(off.member.ID).Call(t.Context(), protocol.MethodRunLaunch, raw); perr != nil && perr.Message == want {
			t.Fatalf("a person's launch with %s and the option off = %v", field, perr)
		}
		raw = dailyLaunch(t, on, change)
		if _, perr = on.srv.AssistantLocal(on.member.ID).Call(t.Context(), protocol.MethodRunLaunch, raw); perr != nil && perr.Message == "run.launch: "+field+" needs the server option assistant-actions, which is off" {
			t.Fatalf("the Assistant's launch with %s and the option on = %v", field, perr)
		}
	}
}
