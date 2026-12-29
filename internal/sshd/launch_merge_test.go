package sshd

import (
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A member merge brings the absorbed member's launch receipts to the
// survivor: a retry of the same launch is answered with the session it
// started, and another request under the key is still refused.
func TestARetryAfterAMergeReplaysTheAbsorbedMembersLaunch(t *testing.T) {
	e, whois := mergeEnv(t, nil)
	e.runs.admitInto = e.store
	tina := addTailnetMember(t, e, "tina@example.com", domain.RoleCollaborator)
	tc := tailnetDial(t, e, whois, tina.TailnetLogin)
	admin := controlClient(t, e)
	params := protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Task: "task X", Harness: "claude", Mode: "tui", IdempotencyKey: "k-plain"}
	var first protocol.RunLaunchResult
	if err := tc.Call(protocol.MethodRunLaunch, params, &first); err != nil {
		t.Fatalf("tina's launch: %v", err)
	}
	if _, err := e.store.UpdateRunStatus(t.Context(), domain.RunID(first.Run.ID), domain.RunCompleted, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	proposal := mustPropose(t, tc, mergeStart(t, admin), string(e.member.ID))
	if _, err := mergeAccept(admin, proposal, true); err != nil {
		t.Fatalf("member.merge.accept: %v", err)
	}

	var retry protocol.RunLaunchResult
	if err := admin.Call(protocol.MethodRunLaunch, params, &retry); err != nil || !retry.Replayed || retry.Run.ID != first.Run.ID {
		t.Fatalf("the survivor's retry = session %q, replayed %v, error %v; want session %s, replayed", retry.Run.ID, retry.Replayed, err, first.Run.ID)
	}
	other := params
	other.Task = "task Y"
	var pe *protocol.Error
	var got protocol.RunLaunchResult
	if err := admin.Call(protocol.MethodRunLaunch, other, &got); !errors.As(err, &pe) || pe.Code != protocol.CodeConflict {
		t.Fatalf("another request under the key = session %q, error %v; want a conflict", got.Run.ID, err)
	}
}

// A launch whose receipt is reserved, and its session not yet created, when
// its member is merged is a launch with no session to the survivor: its
// retry launches once, and the receipt is the survivor's, never the
// tombstone's.
func TestALaunchReservedAtAMergeIsTheSurvivorsToRetry(t *testing.T) {
	e, whois := mergeEnv(t, nil)
	e.runs.admitInto = e.store
	tina := addTailnetMember(t, e, "tina@example.com", domain.RoleCollaborator)
	params := protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Task: "task X", Harness: "claude", Mode: "tui"}
	fingerprint, err := launchFingerprint(protocol.MethodRunLaunch, params)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.store.ReserveLaunchReceipt(t.Context(), tina.ID, "k-reserved", fingerprint); err != nil {
		t.Fatal(err)
	}
	admin := controlClient(t, e)
	proposal := mustPropose(t, tailnetDial(t, e, whois, tina.TailnetLogin), mergeStart(t, admin), string(e.member.ID))
	if _, err = mergeAccept(admin, proposal, true); err != nil {
		t.Fatalf("member.merge.accept: %v", err)
	}
	if err = e.store.CompleteLaunchReceipt(t.Context(), tina.ID, "k-reserved", "run-late"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the reserved launch binding its session as the absorbed member = %v, want ErrNotFound", err)
	}

	params.IdempotencyKey = "k-reserved"
	var launched, retry protocol.RunLaunchResult
	if err = admin.Call(protocol.MethodRunLaunch, params, &launched); err != nil || launched.Replayed {
		t.Fatalf("the survivor's retry = %+v, %v; want a new session", launched, err)
	}
	if err = admin.Call(protocol.MethodRunLaunch, params, &retry); err != nil || !retry.Replayed || retry.Run.ID != launched.Run.ID {
		t.Fatalf("the survivor's second retry = session %q, replayed %v, error %v; want session %s, replayed", retry.Run.ID, retry.Replayed, err, launched.Run.ID)
	}
}
