package sshd

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestRememberLaunchPrompts(t *testing.T) {
	e, live := newACPEnv(t)
	ctx := t.Context()
	e.runs.admitInto = e.store
	_, other := addMember(t, e, "Other", domain.RoleCollaborator, false)
	if err := e.db.SetRunAutoAllow(ctx, store.AutoAllowRow{RunID: live.ID, SetBy: e.member.ID,
		SetAt: time.Now(), Source: domain.AutoAllowSourceLaunch, Client: domain.AutoAllowClientDashboard}); err != nil {
		t.Fatal(err)
	}
	p := protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Harness: "claude", Task: "test", Mode: "acp"}
	pick := p
	pick.RememberPermissionPrompts, pick.Client, pick.PermissionPrompts = true, protocol.ClientDashboard, protocol.PermissionPromptsAllow
	pick.IdempotencyKey = "first"
	if _, perr := cliCall(t, e, e.member.ID, protocol.MethodRunLaunch, pick); perr != nil {
		t.Fatal(perr)
	}
	check := func(want string) {
		t.Helper()
		raw, perr := callJSON(t, e, e.member.ID, protocol.MethodLaunchDefaultsGet, struct{}{})
		if perr != nil {
			t.Fatal(perr)
		}
		var got protocol.LaunchDefaultsResult
		if err := json.Unmarshal(raw, &got); err != nil || got.LaunchPermissionPrompts != want || got.PermissionPrompts.SetAt != "" || got.Revision != 0 {
			t.Fatalf("launch choice = %+v, %v, want %q with live setting and saved defaults untouched", got, err, want)
		}
		if a := autoAllowOf(t, e, live.ID); a.On || a.From != domain.AutoAllowSession {
			t.Fatalf("live Ask changed: %+v", a)
		}
	}
	check("allow")
	write := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-write", "Example", []string{ConnectorScopeRead, ConnectorScopeWrite})
	control := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-control", "Example", []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	assistant := e.srv.AssistantLocal(e.member.ID)
	launch := func(c *Local, in protocol.RunLaunchParams, want domain.PermissionPrompts) {
		t.Helper()
		raw, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		if c == nil {
			if _, perr := cliCall(t, e, e.member.ID, protocol.MethodRunLaunch, in); perr != nil {
				t.Fatal(perr)
			}
		} else if _, perr := c.Call(ctx, protocol.MethodRunLaunch, raw); perr != nil {
			t.Fatal(perr)
		}
		calls := e.runs.LaunchOptions()
		opts := calls[len(calls)-1]
		if opts.PermissionPrompts != want || (in.PermissionPrompts == "" && want != "" && opts.PermissionPromptsClient != domain.AutoAllowClientDashboard) {
			t.Fatalf("launch prompts = %q from %q, want %q", opts.PermissionPrompts, opts.PermissionPromptsClient, want)
		}
	}
	launch(nil, p, "allow")
	launch(e.srv.Local(e.member.ID), p, "allow")
	launch(e.srv.Local(other.ID), p, "")
	launch(control, p, "allow")
	launch(write, p, "ask")
	launch(assistant, p, "ask")
	once := p
	once.PermissionPrompts = "ask"
	launch(nil, once, "ask")
	launch(control, once, "ask")
	check("allow")
	for _, caller := range []*Local{control, write, assistant} {
		for _, choice := range []string{"ask", ""} {
			spoof := pick
			spoof.PermissionPrompts = choice
			raw, _ := json.Marshal(spoof)
			if _, perr := caller.Call(ctx, protocol.MethodRunLaunch, raw); perr == nil || perr.Code != protocol.CodeDenied {
				t.Fatalf("remember as dashboard = %v, want denied", perr)
			}
		}
	}
	once.RememberPermissionPrompts = true
	if _, perr := cliCall(t, e, e.member.ID, protocol.MethodRunLaunch, once); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("CLI remember = %v, want denied", perr)
	}
	check("allow")
	once.Client = protocol.ClientDashboard
	launch(e.srv.Local(e.member.ID), once, "ask")
	launch(nil, p, "ask")
	if _, perr := cliCall(t, e, e.member.ID, protocol.MethodRunLaunch, pick); perr != nil {
		t.Fatal(perr)
	}
	check("ask")
	once.PermissionPrompts = ""
	launch(e.srv.Local(e.member.ID), once, "")
	launch(nil, p, "")
	check("")
}

func TestRememberLaunchPromptsOnlyWhenStarted(t *testing.T) {
	e := newWaitEnv(t)
	ctx := t.Context()
	pick := protocol.RunLaunchParams{Task: "test", Client: protocol.ClientDashboard, RememberPermissionPrompts: true, PermissionPrompts: "allow"}
	if _, perr := e.launch(e.member.ID, pick); perr == nil {
		t.Fatal("expected a capacity refusal")
	}
	e.setRoom(true)
	e.runs.failAdmitted = errors.New("provisioning failed")
	if _, perr := e.launch(e.member.ID, pick); perr == nil {
		t.Fatal("expected a failure after admission")
	}
	e.runs.failAdmitted = nil
	e.setRoom(false)
	pick.Wait, pick.IdempotencyKey = true, "waiting"
	first, perr := e.launch(e.member.ID, pick)
	if perr != nil || first.Waiting == nil {
		t.Fatalf("expected a waiting launch, got %v", perr)
	}
	if got, err := e.db.LaunchPrompts(ctx, e.member.ID); err != nil || got != "" {
		t.Fatalf("choice after a refusal, failed provisioning and waiting = %q, %v", got, err)
	}
	e.setRoom(true)
	e.srv.startWaitingLaunches(ctx, e.intent(first.Waiting.ID).CreatedAt.Add(launchRetryEvery))
	eventually(t, "started launch to save its choice", func() bool {
		got, err := e.db.LaunchPrompts(ctx, e.member.ID)
		return err == nil && got == domain.PermissionPromptsAllow
	})
	if _, perr := callJSON(t, e.testEnv, e.member.ID, protocol.MethodPermissionPromptsSet, protocol.PermissionPromptsSetParams{
		State: "ask", Was: "allow", Client: protocol.ClientDashboard}); perr != nil {
		t.Fatal(perr)
	}
	if got, err := e.db.LaunchPrompts(ctx, e.member.ID); err != nil || got != "" {
		t.Fatalf("Settings left a launch override = %q, %v", got, err)
	}
}
