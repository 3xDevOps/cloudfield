package sshd

import (
	"context"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// TestDailyAdditionsToSharedMethodsFollowTheSwitch: a handler refuses the
// Assistant an addition behind assistant-actions while the option is off,
// and a person never.
func TestDailyAdditionsToSharedMethodsFollowTheSwitch(t *testing.T) {
	t.Parallel()
	assistant := context.WithValue(context.Background(), assistantCallKey{}, true)
	off := newTestEnv(t, nil)
	perr := off.srv.dailyAddition(assistant, protocol.MethodRunLaunch, "permission_prompts")
	want := "run.launch: permission_prompts needs the server option assistant-actions, which is off"
	if perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want {
		t.Fatalf("the Assistant's addition with actions off = %v, want %q", perr, want)
	}
	if perr = off.srv.dailyAddition(context.Background(), protocol.MethodRunLaunch, "permission_prompts"); perr != nil {
		t.Fatalf("a person's call with actions off = %v", perr)
	}
	on := newTestEnv(t, func(c *Config) { c.AssistantActions = true })
	if perr = on.srv.dailyAddition(assistant, protocol.MethodRunLaunch, "permission_prompts"); perr != nil {
		t.Fatalf("the Assistant's addition with actions on = %v", perr)
	}
}
