package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// TestGrantBackstop: an Assistant call that changes state, with no running
// turn and no approved card behind it, is refused once the member uses
// grants, and passes as on main before.
func TestGrantBackstop(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	assistant := e.srv.AssistantLocal(e.member.ID)
	run := json.RawMessage(`{"run_id":"` + string(e.run.ID) + `"}`)

	if _, perr := assistant.Call(ctx, protocol.MethodRunPause, run); perr != nil {
		t.Fatalf("run.pause with no grants: %v", perr)
	}
	if _, perr := assistant.Call(ctx, protocol.MethodRunResume, run); perr != nil {
		t.Fatalf("run.resume with no grants: %v", perr)
	}

	if _, err := e.db.SetGrant(ctx, store.GrantChange{Member: e.member.ID, Workspace: e.run.WorkspaceID,
		Capabilities: []store.GrantCapability{store.CapObserve}, Writer: store.GrantWriter{By: e.member.ID, Via: "dashboard"}}); err != nil {
		t.Fatal(err)
	}
	_, perr := assistant.Call(ctx, protocol.MethodRunPause, run)
	if perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "no running turn") {
		t.Fatalf("run.pause with no turn = %v; want it refused", perr)
	}
	if _, perr = assistant.Call(ctx, protocol.MethodRunGet, run); perr != nil {
		t.Fatalf("run.get with no turn: %v", perr)
	}
	if _, perr = assistant.Call(grants.WithVoucher(ctx, grants.Voucher{Turn: "entry-1"}), protocol.MethodRunPause, run); perr != nil {
		t.Fatalf("run.pause from a running turn: %v", perr)
	}

	card := func(id, state, params string) context.Context {
		now := time.Now()
		if err := e.db.AddAssistantCard(ctx, &store.AssistantCard{ID: id, MemberID: e.member.ID, Method: protocol.MethodRunResume,
			Params: params, Card: "{}", Origin: "{}", State: state, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		return grants.WithVoucher(ctx, grants.Voucher{Card: id})
	}
	for _, c := range []struct{ id, state, params string }{
		{"card-pending", protocol.AssistantCardPending, string(run)},
		{"card-other-params", protocol.AssistantCardRunning, `{"run_id":"run-other"}`},
	} {
		if _, perr = assistant.Call(card(c.id, c.state, c.params), protocol.MethodRunResume, run); perr == nil || perr.Code != protocol.CodeDenied {
			t.Fatalf("run.resume vouched by %s = %v; want it refused", c.id, perr)
		}
	}
	if _, perr = assistant.Call(card("card-running", protocol.AssistantCardRunning, string(run)), protocol.MethodRunResume, run); perr != nil {
		t.Fatalf("run.resume of an approved card: %v", perr)
	}

	entries, err := e.db.ListAudit(ctx, store.AuditQuery{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	var refused int
	for _, a := range entries {
		if a.Via == ViaAssistant && a.Code == protocol.CodeDenied {
			refused++
		}
	}
	if refused != 3 {
		t.Fatalf("audit has %d refused Assistant calls, want 3: %+v", refused, entries)
	}
}

type cardReadFault struct{ storetest.Unscoped }

func (cardReadFault) AssistantCard(context.Context, domain.MemberID, string) (*store.AssistantCard, error) {
	return nil, errors.New("disk I/O error")
}

// TestGrantBackstopShowsACardReadFault: once the member uses grants, a call
// an approved card vouches for is refused with the store's error, not as if
// no card vouched for it; before, the fault changes nothing.
func TestGrantBackstopShowsACardReadFault(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.Store = cardReadFault{c.Store.(storetest.Unscoped)} })
	ctx := grants.WithVoucher(context.Background(), grants.Voucher{Card: "card-1"})
	assistant := e.srv.AssistantLocal(e.member.ID)
	run := json.RawMessage(`{"run_id":"` + string(e.run.ID) + `"}`)
	if _, perr := assistant.Call(ctx, protocol.MethodRunPause, run); perr != nil {
		t.Fatalf("run.pause with no grants when its card cannot be read: %v", perr)
	}
	if _, err := e.db.SetGrant(ctx, store.GrantChange{Member: e.member.ID, Workspace: e.run.WorkspaceID,
		Capabilities: []store.GrantCapability{store.CapObserve}, Writer: store.GrantWriter{By: e.member.ID, Via: "dashboard"}}); err != nil {
		t.Fatal(err)
	}
	_, perr := assistant.Call(ctx, protocol.MethodRunResume, run)
	if perr == nil || perr.Code != protocol.CodeInternal || !strings.Contains(perr.Message, "read the approved card card-1: disk I/O error") {
		t.Fatalf("run.resume when its card cannot be read = %v; want the store's error", perr)
	}
}
