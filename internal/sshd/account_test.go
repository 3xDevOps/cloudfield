package sshd

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/quota"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func setRunLoginOwner(t *testing.T, st store.Store, id domain.RunID, member domain.MemberID) {
	t.Helper()
	run, err := st.GetRun(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	run.AccountMemberID = member
	if err := st.UpdateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
}

type relaunchRunLookupGate struct {
	store.Store
	store.HandoffOutboxStore
	started chan struct{}
	release <-chan struct{}
	mu      sync.Mutex
	blocked bool
}

func (g *relaunchRunLookupGate) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	g.mu.Lock()
	first := !g.blocked
	if first {
		g.blocked = true
	}
	g.mu.Unlock()
	if first {
		close(g.started)
		<-g.release
	}
	return g.Store.GetRun(ctx, id)
}

// A launcher can still steer the session they handed off until the new owner protects it.
func handedOffRun(t *testing.T, e *testEnv, launcher domain.MemberID) {
	t.Helper()
	e.run.HomeMemberID, e.run.AccountMemberID = launcher, launcher
	if err := e.store.UpdateRun(t.Context(), e.run); err != nil {
		t.Fatal(err)
	}
}
func launchParams(t *testing.T, workspace domain.WorkspaceID, account domain.MemberID) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(protocol.RunLaunchParams{
		WorkspaceID: string(workspace), Harness: "claude", AccountMemberID: string(account),
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestAccountListAndLaunchArePrivate(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	grantee := &domain.Member{
		DisplayName: "Grace", TailnetLogin: "grace@example.com",
		Color: "#3cb44b", Role: domain.RoleCollaborator,
	}
	if err := e.store.CreateMember(ctx, grantee); err != nil {
		t.Fatal(err)
	}

	if _, perr := e.srv.runLaunch(ctx, grantee.ID, launchParams(t, e.ws.ID, e.member.ID)); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("launch on another account = %+v, want denied", perr)
	}
	listed, perr := e.srv.accountList(ctx, grantee.ID, nil)
	if perr != nil {
		t.Fatalf("account.list: %+v", perr)
	}
	accounts := listed.(protocol.AccountListResult).Accounts
	if len(accounts) != 1 || accounts[0].ID != string(grantee.ID) {
		t.Fatalf("accounts = %+v, want self only", accounts)
	}
}

func TestRelaunchAfterHandoffCannotUseTheLaunchersLogin(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	if _, err := e.store.UpdateRunStatus(ctx, e.run.ID, domain.RunMerged, "closed", "", nil, nil); err != nil {
		t.Fatalf("end the session: %v", err)
	}
	_, grantee := addMember(t, e, "Grace", domain.RoleCollaborator, false)
	if err := e.store.TransferRun(ctx, e.run.ID, grantee.ID); err != nil {
		t.Fatalf("transfer run: %v", err)
	}
	params, err := json.Marshal(protocol.RunIDParams{RunID: string(e.run.ID)})
	if err != nil {
		t.Fatal(err)
	}

	if _, perr := e.srv.runRelaunch(ctx, grantee.ID, params); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("relaunch after handoff = %+v, want denied", perr)
	}
	if calls := e.runs.Calls(); len(calls) != 0 {
		t.Fatalf("scheduler calls after denied relaunch = %v, want none", calls)
	}
}

// Once relaunch admission enters Runs.Relaunch, a steering-policy revoke
// waits for that admission boundary instead of returning while it is in flight.
func TestRelaunchAdmissionSerializesWorkspaceSteerRevocation(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	if _, err := e.store.UpdateRunStatus(ctx, e.run.ID, domain.RunMerged, "closed", "", nil, nil); err != nil {
		t.Fatalf("end the session: %v", err)
	}
	params, err := json.Marshal(protocol.RunIDParams{RunID: string(e.run.ID)})
	if err != nil {
		t.Fatal(err)
	}
	started, release := e.runs.blockRelaunch()
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()

	relaunchDone := make(chan *protocol.Error, 1)
	go func() {
		_, perr := e.srv.runRelaunch(ctx, e.member.ID, params)
		relaunchDone <- perr
	}()
	select {
	case <-started:
	case perr := <-relaunchDone:
		t.Fatalf("relaunch returned before scheduler admission: %+v", perr)
	}

	settingsParams, err := json.Marshal(protocol.WorkspaceSettingsParams{
		WorkspaceID: string(e.ws.ID), SteerOthers: new(domain.SteerOthersAdminsOnly),
	})
	if err != nil {
		t.Fatal(err)
	}
	attempted := make(chan struct{})
	settingsDone := make(chan *protocol.Error, 1)
	go func() {
		close(attempted)
		_, perr := e.srv.workspaceSettings(ctx, e.member.ID, settingsParams)
		settingsDone <- perr
	}()
	<-attempted
	select {
	case perr := <-settingsDone:
		t.Fatalf("workspace steer revoke returned before relaunch admission: %+v", perr)
	case <-time.After(100 * time.Millisecond):
	}

	close(release)
	released = true
	if perr := <-relaunchDone; perr != nil {
		t.Fatalf("relaunch: %+v", perr)
	}
	if perr := <-settingsDone; perr != nil {
		t.Fatalf("workspace settings: %+v", perr)
	}
}

type claudeUsage map[domain.MemberID]float64

func (u claudeUsage) Read(_ context.Context, account domain.MemberID, _ bool) ([]quota.Provider, error) {
	resets := time.Now().Add(time.Hour)
	return []quota.Provider{{Provider: "claude", Status: "ok", Windows: []quota.Window{
		{ID: "five_hour", UsedPercent: u[account], ResetsAt: &resets},
	}}}, nil
}

func TestRunLaunchNeverChangesAccounts(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	_, grantee := addMember(t, e, "Grace", domain.RoleCollaborator, false)
	usage := claudeUsage{grantee.ID: 96, e.member.ID: 10}
	e.srv.cfg.Services.Usage = usage
	result, perr := e.srv.runLaunch(ctx, grantee.ID, launchParams(t, e.ws.ID, ""))
	if perr != nil {
		t.Fatalf("run.launch: %+v", perr)
	}
	run := result.(protocol.RunLaunchResult).Run
	if run.AccountMemberID != string(grantee.ID) || run.RequestedAccountMemberID != "" {
		t.Fatalf("session account/requested = %s/%s, want %s/none", run.AccountMemberID, run.RequestedAccountMemberID, grantee.ID)
	}
	both, err := json.Marshal(protocol.RunLaunchParams{
		WorkspaceID: string(e.ws.ID), Harness: "claude", FallbackAccountMemberIDs: []string{string(e.member.ID)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, perr := e.srv.runLaunch(ctx, grantee.ID, both); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("launch with a fallback order = %+v, want invalid params", perr)
	}
}
