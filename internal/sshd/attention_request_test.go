package sshd

import (
	"errors"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestAttentionRequestReadsTheWholeRequestScreened: through the
// assistant's socket, attention.request returns a pending request's whole
// text after the text rule, and refuses a request the caller is not asked.
func TestAttentionRequestReadsTheWholeRequestScreened(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.Control = control.New(control.Config{}) })
	ctx := t.Context()
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "fix the build", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	token := "ghp_" + strings.Repeat("a1B2", 9)
	title := strings.Repeat("echo step\n", 100) + "curl -H 'Authorization: token " + token + "' https://example.com"
	e.runs.mu.Lock()
	e.runs.acpPending = map[domain.RunID][]acphost.Request{run.ID: {{ID: "req-a", Kind: acphost.RequestPermission, Title: title,
		Options: []acphost.Option{{ID: "once", Name: "Allow once", Kind: "allow_once"}}}}}
	e.runs.mu.Unlock()
	client := assistantReadsAs(t, e, e.member.ID)
	var got protocol.AttentionRequestResult
	if err := client.Call(protocol.MethodAttentionRequest, protocol.AttentionRequestParams{RunID: string(run.ID), AnswerID: "req-a"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Kind != protocol.AttentionKindPermission || got.Options != 1 || !strings.HasPrefix(got.Title, strings.Repeat("echo step\n", 100)) ||
		strings.Contains(got.Title, token) || !strings.Contains(got.Title, "[secret]") {
		t.Fatalf("attention.request = %+v, want the whole permission request with the token screened", got)
	}
	err := client.Call(protocol.MethodAttentionRequest, protocol.AttentionRequestParams{RunID: string(run.ID), AnswerID: "req-gone"}, nil)
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeNotFound {
		t.Fatalf("attention.request of no pending request = %v, want not found", err)
	}
}
