package sshd

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A session whose VM holds a helper keeps its owner: the handoff is refused
// with that reason before anything of the session changes.
func TestAHandoffOfASessionThatSharesItsVMIsRefused(t *testing.T) {
	e := newTestEnv(t, func(*Config) {})
	_, om := addMember(t, e, "Omar", domain.RoleCollaborator, false)
	helper := &domain.Run{WorkspaceID: e.run.WorkspaceID, MemberID: e.member.ID, Mode: domain.LaunchACP, Status: domain.RunQueued}
	if err := e.db.CreateRun(t.Context(), helper); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.PlaceHelper(t.Context(), helper.ID, e.run.ID, 0, "life", 8, time.Now()); err != nil {
		t.Fatal(err)
	}
	revoked := false
	e.runs.mu.Lock()
	e.runs.onRevoke = func(domain.RunID) error { revoked = true; return nil }
	e.runs.mu.Unlock()
	err := controlAs(t, e, e.signer).Call(protocol.MethodRunHandoff, protocol.RunHandoffParams{
		RunID: string(e.run.ID), ToMemberID: string(om.ID),
	}, nil)
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "shares its VM with a subsession") {
		t.Fatalf("handoff = %v; want a refusal that names the shared VM", err)
	}
	if got, gerr := e.store.GetRun(t.Context(), e.run.ID); gerr != nil || got.MemberID != e.member.ID {
		t.Fatalf("owner after the refusal = %v (%v); want %s", got, gerr, e.member.ID)
	}
	if pending, lerr := e.db.ListPendingHandoffOutbox(t.Context(), 10); lerr != nil || len(pending) != 0 {
		t.Fatalf("handoff outbox after the refusal = %v (%v); want none", pending, lerr)
	}
	if revoked {
		t.Fatal("the refused handoff took the context pack out of the session's files")
	}
}

// helperBeside makes a subsession of the test's member with a place in the
// VM of the test's session.
func helperBeside(t *testing.T, e *testEnv) *domain.Run {
	t.Helper()
	helper := &domain.Run{WorkspaceID: e.run.WorkspaceID, MemberID: e.member.ID, Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err := e.db.CreateRun(t.Context(), helper); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.PlaceHelper(t.Context(), helper.ID, e.run.ID, 0, "life", 8, time.Now()); err != nil {
		t.Fatal(err)
	}
	return helper
}

// A subsession beside its session is moved out of that session's VM first
// and handed over only then, with the context pack taken out after the
// move.
func TestAHandoffOfASubsessionBesideItsSessionMovesItOutFirst(t *testing.T) {
	e := newTestEnv(t, func(*Config) {})
	_, om := addMember(t, e, "Omar", domain.RoleCollaborator, false)
	helper := helperBeside(t, e)
	var mu sync.Mutex
	var order []string
	did := func(what string, run domain.RunID) {
		mu.Lock()
		defer mu.Unlock()
		order = append(order, what+" "+string(run))
	}
	e.runs.mu.Lock()
	e.runs.onMove = func(run domain.RunID) error {
		did("move", run)
		return e.db.MoveHelperSlot(t.Context(), run, "life", store.HelperRemoved, time.Now(), store.HelperStarting)
	}
	e.runs.onRevoke = func(run domain.RunID) error {
		did("revoke", run)
		return nil
	}
	e.runs.mu.Unlock()
	if err := controlAs(t, e, e.signer).Call(protocol.MethodRunHandoff, protocol.RunHandoffParams{
		RunID: string(helper.ID), ToMemberID: string(om.ID),
	}, nil); err != nil {
		t.Fatalf("handoff of the subsession: %v", err)
	}
	mu.Lock()
	got := slices.Clone(order)
	mu.Unlock()
	if want := []string{"move " + string(helper.ID), "revoke " + string(helper.ID)}; !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	if run, err := e.store.GetRun(t.Context(), helper.ID); err != nil || run.MemberID != om.ID {
		t.Fatalf("owner after the handoff = %v (%v); want %s", run, err, om.ID)
	}
	if run, err := e.store.GetRun(t.Context(), e.run.ID); err != nil || run.MemberID != e.member.ID {
		t.Fatalf("owner of the session after the handoff = %v (%v); want %s", run, err, e.member.ID)
	}
}

// A handoff that its checks refuse moves nothing: the subsession stays
// beside its session.
func TestAHandoffRefusedByItsChecksMovesNothing(t *testing.T) {
	e := newTestEnv(t, func(*Config) {})
	signer, om := addMember(t, e, "Omar", domain.RoleCollaborator, false)
	_, viewer := addMember(t, e, "Vera", domain.RoleViewer, false)
	helper := helperBeside(t, e)
	var moved atomic.Bool
	e.runs.mu.Lock()
	e.runs.onMove = func(domain.RunID) error { moved.Store(true); return nil }
	e.runs.mu.Unlock()
	for name, handoff := range map[string]func() error{
		"a caller who is neither its owner nor an admin": func() error {
			return controlAs(t, e, signer).Call(protocol.MethodRunHandoff, protocol.RunHandoffParams{RunID: string(helper.ID), ToMemberID: string(om.ID)}, nil)
		},
		"a recipient who cannot own sessions": func() error {
			return controlAs(t, e, e.signer).Call(protocol.MethodRunHandoff, protocol.RunHandoffParams{RunID: string(helper.ID), ToMemberID: string(viewer.ID)}, nil)
		},
	} {
		var perr *protocol.Error
		if err := handoff(); !errors.As(err, &perr) || moved.Load() {
			t.Fatalf("handoff by %s = %v, moved %v; want it refused with nothing moved", name, err, moved.Load())
		}
	}
	if run, err := e.store.GetRun(t.Context(), helper.ID); err != nil || run.MemberID != e.member.ID {
		t.Fatalf("owner after the refusals = %v (%v); want %s", run, err, e.member.ID)
	}
}

// A move that fails, or that has not ended, refuses the handoff with its
// own words, and one that left the place is refused as a shared VM is:
// nothing of the subsession changes.
func TestAHandoffWhoseSubsessionDidNotLeaveIsRefused(t *testing.T) {
	for name, c := range map[string]struct {
		move error
		code int
		want string
	}{
		"failed":       {errors.New("subsession r could not be moved out of the sandbox of session s, so it was not handed off: park refused"), protocol.CodeDenied, "run.handoff: subsession r could not be moved out"},
		"still moving": {fmt.Errorf("subsession r is not out of the sandbox of session s yet: push refused; Cloudfield tries again from 2026-01-01T00:00:00Z; %w", scheduler.ErrHelperMoving), protocol.CodeUnavailable, "yet: push refused; Cloudfield tries again from 2026-01-01T00:00:00Z; hand it off again once it is out"},
		"place left":   {nil, protocol.CodeDenied, "shares its VM with a subsession"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTestEnv(t, func(*Config) {})
			_, om := addMember(t, e, "Omar", domain.RoleCollaborator, false)
			helper := helperBeside(t, e)
			revoked := false
			e.runs.mu.Lock()
			e.runs.onMove = func(domain.RunID) error { return c.move }
			e.runs.onRevoke = func(domain.RunID) error { revoked = true; return nil }
			e.runs.mu.Unlock()
			err := controlAs(t, e, e.signer).Call(protocol.MethodRunHandoff, protocol.RunHandoffParams{
				RunID: string(helper.ID), ToMemberID: string(om.ID),
			}, nil)
			var perr *protocol.Error
			if !errors.As(err, &perr) || perr.Code != c.code || !strings.Contains(perr.Message, c.want) {
				t.Fatalf("handoff = %v; want code %d and %q", err, c.code, c.want)
			}
			if got, gerr := e.store.GetRun(t.Context(), helper.ID); gerr != nil || got.MemberID != e.member.ID {
				t.Fatalf("owner after the refusal = %v (%v); want %s", got, gerr, e.member.ID)
			}
			if pending, lerr := e.db.ListPendingHandoffOutbox(t.Context(), 10); lerr != nil || len(pending) != 0 {
				t.Fatalf("handoff outbox after the refusal = %v (%v); want none", pending, lerr)
			}
			if revoked {
				t.Fatal("the refused handoff took the context pack out of the subsession's files")
			}
		})
	}
}

// Every check of a handoff is made again once the subsession has left: one
// whose recipient lost their place meanwhile is refused.
func TestAHandoffChecksAgainAfterTheMove(t *testing.T) {
	e := newTestEnv(t, func(*Config) {})
	_, om := addMember(t, e, "Omar", domain.RoleCollaborator, false)
	helper := helperBeside(t, e)
	e.runs.mu.Lock()
	e.runs.onMove = func(run domain.RunID) error {
		if err := e.db.MoveHelperSlot(t.Context(), run, "life", store.HelperRemoved, time.Now(), store.HelperStarting); err != nil {
			return err
		}
		_, err := e.db.SetMemberRole(t.Context(), om.ID, domain.RoleViewer, "")
		return err
	}
	e.runs.mu.Unlock()
	err := controlAs(t, e, e.signer).Call(protocol.MethodRunHandoff, protocol.RunHandoffParams{
		RunID: string(helper.ID), ToMemberID: string(om.ID),
	}, nil)
	var perr *protocol.Error
	if !errors.As(err, &perr) || !strings.Contains(perr.Message, "viewers cannot own sessions") {
		t.Fatalf("handoff = %v; want the refusal of a recipient who became a viewer", err)
	}
	if got, gerr := e.store.GetRun(t.Context(), helper.ID); gerr != nil || got.MemberID != e.member.ID {
		t.Fatalf("owner after the refusal = %v (%v); want %s", got, gerr, e.member.ID)
	}
}
