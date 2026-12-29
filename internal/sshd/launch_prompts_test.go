package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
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
		if want == "" && !in.RememberPermissionPrompts && opts.PermissionPromptsClient != "" {
			t.Fatalf("following member setting with a launch client %q", opts.PermissionPromptsClient)
		}
	}
	launch(nil, p, "allow")
	launch(e.srv.Local(e.member.ID), p, "allow")
	launch(e.srv.Local(other.ID), p, "")
	launch(control, p, "allow")
	launch(write, p, "")
	launch(assistant, p, "")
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
	launch(write, p, "ask")
	launch(assistant, p, "ask")
	if _, perr := cliCall(t, e, e.member.ID, protocol.MethodRunLaunch, pick); perr != nil {
		t.Fatal(perr)
	}
	check("ask")
	once.PermissionPrompts = ""
	launch(e.srv.Local(e.member.ID), once, "")
	launch(nil, p, "")
	check("")

	pick.IdempotencyKey = ""
	for _, on := range []bool{false, true} {
		if err := e.db.SetMemberAutoAllow(ctx, store.AutoAllowRow{SetBy: e.member.ID, On: on, SetAt: time.Now(),
			Source: domain.AutoAllowSourceSettings, Client: domain.AutoAllowClientDashboard}); err != nil {
			t.Fatal(err)
		}
		launch(e.srv.Local(e.member.ID), pick, "allow")
		launch(write, p, "")
		launch(assistant, p, "")
		launch(control, p, "allow")
		if got, err := e.db.MemberAutoAllow(ctx, e.member.ID); err != nil || got.SetBy != e.member.ID || got.On != on {
			t.Fatalf("saved Allow changed the member setting (on=%v): %+v, %v", on, got, err)
		}
	}
}

type launchPromptStore struct {
	store.Store
	srv *Server
	t   *testing.T
}

func (s launchPromptStore) SetLaunchPrompts(ctx context.Context, member domain.MemberID, choice domain.PermissionPrompts, requested time.Time) error {
	if s.srv.authorizationMu.TryLock() {
		s.srv.authorizationMu.Unlock()
		s.t.Error("saved launch choice outside admission")
	}
	return s.Store.SetLaunchPrompts(ctx, member, choice, requested)
}

func TestRememberLaunchPromptsOnlyWhenStarted(t *testing.T) {
	e := newWaitEnv(t)
	e.srv.cfg.Store = launchPromptStore{Store: e.srv.cfg.Store, srv: e.srv, t: t}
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
	if replay, replayErr := e.launch(e.member.ID, pick); replayErr != nil || !replay.Replayed || replay.Run.ID != first.Waiting.ID {
		t.Fatalf("replayed queued launch = %+v, %v", replay, replayErr)
	}
	if got, err := e.db.LaunchPrompts(ctx, e.member.ID); err != nil || got != "" {
		t.Fatalf("launch override after Settings and replay = %q, %v", got, err)
	}
}

type saveAskDuringCapture struct {
	*fakeRuns
	db     *store.DB
	member domain.MemberID
}

func (r saveAskDuringCapture) CaptureLaunchBase(ctx context.Context, workspace domain.WorkspaceID, cached string) (domain.LaunchBase, error) {
	if err := r.db.SetLaunchPrompts(ctx, r.member, domain.PermissionPromptsAsk, time.Now()); err != nil {
		return domain.LaunchBase{}, err
	}
	return r.fakeRuns.CaptureLaunchBase(ctx, workspace, cached)
}

func TestRememberLaunchPromptsKeepsRequestTimeAcrossRetries(t *testing.T) {
	e := newWaitEnv(t)
	ctx := t.Context()
	e.srv.cfg.Runs = saveAskDuringCapture{e.runs, e.db, e.member.ID}
	p := protocol.RunLaunchParams{Task: "test", Client: protocol.ClientDashboard, RememberPermissionPrompts: true, PermissionPrompts: "allow", Wait: true, IdempotencyKey: "pick"}
	first, perr := e.launch(e.member.ID, p)
	if perr != nil || first.Waiting == nil {
		t.Fatalf("waiting launch = %+v, %v", first, perr)
	}
	id := first.Waiting.ID
	if again, perr := e.launch(e.member.ID, p); perr != nil || again.Waiting == nil || again.Waiting.ID != id {
		t.Fatalf("retry of the same request = %+v, %v", again, perr)
	}
	queued := e.intent(id).CreatedAt
	e.srv.startWaitingLaunches(ctx, queued.Add(launchRetryEvery))
	if in := e.intent(id); in.State != domain.IntentWaiting || in.Attempts != 1 {
		t.Fatalf("after retry without room = %+v", in)
	}
	e.setRoom(true)
	e.srv.startWaitingLaunches(ctx, queued.Add(2*launchRetryEvery))
	// Admission precedes saving. The audit entry follows the completed call.
	eventually(t, "the queued launch to finish", func() bool {
		entries, err := e.db.ListAudit(ctx, store.AuditQuery{Member: e.member.ID, Method: protocol.MethodRunLaunch, Limit: 1})
		return err == nil && len(entries) == 1 && entries[0].Target == id && entries[0].Code == 0
	})
	if got, err := e.db.LaunchPrompts(ctx, e.member.ID); err != nil || got != domain.PermissionPromptsAsk {
		t.Fatalf("queued launch replaced a newer Ask: %q, %v", got, err)
	}
}

func TestRememberLaunchPromptsChecksDisplayedChoiceAtAdmission(t *testing.T) {
	e := newWaitEnv(t)
	ctx := t.Context()
	if err := e.db.SetLaunchPrompts(ctx, e.member.ID, domain.PermissionPromptsAsk, time.Now()); err != nil {
		t.Fatal(err)
	}
	p := protocol.RunLaunchParams{Task: "test", ExpectedPermissionPrompts: "ask", Wait: true, IdempotencyKey: "follow"}
	first, perr := e.launch(e.member.ID, p)
	if perr != nil || first.Waiting == nil {
		t.Fatalf("waiting launch = %+v, %v", first, perr)
	}
	if err := e.db.SetLaunchPrompts(ctx, e.member.ID, domain.PermissionPromptsAllow, time.Now()); err != nil {
		t.Fatal(err)
	}
	e.setRoom(true)
	tried := e.launches()
	p.IdempotencyKey = ""
	if _, perr = e.launch(e.member.ID, p); perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(string(perr.Data), "permission_prompts_changed") {
		t.Fatalf("stale Ask = %v, want a conflict", perr)
	}
	id := first.Waiting.ID
	e.srv.startWaitingLaunches(ctx, e.intent(id).CreatedAt.Add(launchRetryEvery))
	if in := e.intent(id); in.State != domain.IntentRefused || !strings.Contains(in.Refusal, "permission prompts changed") || tried != e.launches() {
		t.Fatalf("stale queued Ask = %+v, want refusal before launch", in)
	}
	p.ExpectedPermissionPrompts = "allow"
	if _, perr = e.launch(e.member.ID, p); perr != nil {
		t.Fatal(perr)
	}
	p.Client, p.RememberPermissionPrompts, p.ExpectedPermissionPrompts = protocol.ClientDashboard, true, "auto"
	if _, perr = e.launch(e.member.ID, p); perr != nil {
		t.Fatal(perr)
	}
	if _, perr = callJSON(t, e.testEnv, e.member.ID, protocol.MethodPermissionPromptsSet, protocol.PermissionPromptsSetParams{
		State: "ask", Was: "allow", Client: protocol.ClientDashboard}); perr != nil {
		t.Fatal(perr)
	}
	if _, perr = e.launch(e.member.ID, p); perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatalf("reset after a Settings change = %v, want a conflict", perr)
	}
}

func TestRememberLaunchPromptsAuditsSaveAndReset(t *testing.T) {
	e := newWaitEnv(t)
	e.setRoom(true)
	for _, choice := range []string{"allow", ""} {
		p := protocol.RunLaunchParams{Task: "test", Client: protocol.ClientDashboard, RememberPermissionPrompts: true, PermissionPrompts: choice}
		result, perr := e.launch(e.member.ID, p)
		if perr != nil {
			t.Fatal(perr)
		}
		entries, err := e.db.ListAudit(t.Context(), store.AuditQuery{Member: e.member.ID, Method: protocol.MethodRunLaunch, Limit: 1})
		if err != nil || len(entries) != 1 || entries[0].Target != result.Run.ID || entries[0].Code != 0 || entries[0].Via != ViaDashboard {
			t.Fatalf("audit of saved %q for %s = %+v, %v", choice, result.Run.ID, entries, err)
		}
	}
}
