package store

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/peer"
)

func TestPeerControlsRequireDeviceAndRevision(t *testing.T) {
	t.Parallel()
	f := newPeerPolicyFixture(t)
	ctx, ws := t.Context(), f.r.Workspace
	f.enroll(t)
	approved, err := f.DB.GetDevice(ctx, f.a.ID)
	if err != nil {
		t.Fatal(err)
	}
	pending := newDevice(t, &domain.Member{ID: f.a.Member}, approved.Subject, domain.DevicePending)
	pending.Provider = approved.Provider
	if err := f.DB.RegisterDevice(ctx, pending); err != nil {
		t.Fatal(err)
	}
	requireAccessCheck := func(d peer.Device) {
		t.Helper()
		if _, err := f.policy.Member(ctx, d, ws); err == nil {
			t.Error("member settings require the owner's active device")
		}
		if err := f.policy.SetMember(ctx, d, ws, 1, "ask", false); err == nil {
			t.Error("member edits require the owner's active device")
		}
		if _, err := f.policy.Mute(ctx, d, ws, f.r.To); err == nil {
			t.Error("mute settings require the owner's active device")
		}
		if err := f.policy.SetMute(ctx, d, ws, f.r.To, 0, true); err == nil {
			t.Error("mute edits require the owner's active device")
		}
	}
	for _, id := range []domain.DeviceID{"", pending.ID, f.bDevice.ID, f.admin.ID} {
		requireAccessCheck(peer.Device{Member: f.a.Member, ID: id})
	}
	if err := f.policy.SetMember(ctx, f.a, ws, 0, "off", false); !errors.Is(err, peer.ErrConflict) {
		t.Fatalf("expected revision conflict, got %v", err)
	}
	if _, err := f.DB.SetMemberRole(ctx, f.a.Member, domain.RoleViewer, ""); err != nil {
		t.Fatal(err)
	}
	requireAccessCheck(f.a)
	if _, err := f.DB.SetMemberRole(ctx, f.a.Member, domain.RoleCollaborator, ""); err != nil {
		t.Fatal(err)
	}
	if p, err := f.policy.Member(ctx, f.a, ws); err != nil || p.Revision != 1 || p.Mode != "automatic" {
		t.Fatalf("member policy = %+v, %v", p, err)
	}
	if err := f.DB.RevokeDevice(ctx, f.a.ID, domain.DeviceApproved); err != nil {
		t.Fatal(err)
	}
	requireAccessCheck(f.a)
}

func TestPeerEnrollmentRequiresPersonalSetup(t *testing.T) {
	t.Parallel()
	f := newPeerPolicyFixture(t)
	ctx, ws := t.Context(), f.r.Workspace
	requireUnenrolled := func() {
		t.Helper()
		if err := f.policy.SetMember(ctx, f.a, ws, 0, "automatic", false); err == nil {
			t.Fatal("member edits require enrollment")
		}
		if p, err := f.policy.Member(ctx, f.a, ws); err != nil || p != (peer.MemberPolicy{}) {
			t.Fatalf("initial policy = %+v, %v", p, err)
		}
	}
	requireUnenrolled()
	if err := f.policy.Enroll(ctx, peer.Device{Member: f.a.Member, ID: f.bDevice.ID}, ws); err == nil {
		t.Fatal("enrollment requires the owner's device")
	}
	if err := f.DB.PutAssistantSettings(ctx, f.a.Member, AssistantSettings{ApprovalChosen: true}); err != nil {
		t.Fatal(err)
	}
	requireUnenrolled()
	f.signed[f.a.Member] = false
	if err := f.policy.Enroll(ctx, f.a, ws); err == nil {
		t.Fatal("enrollment requires a verified sign-in")
	}
	f.signed[f.a.Member] = true
	requireUnenrolled()
	if err := f.DB.PutAssistantSettings(ctx, f.a.Member, AssistantSettings{Off: true}); err != nil {
		t.Fatal(err)
	}
	if err := f.policy.Enroll(ctx, f.a, ws); err == nil {
		t.Fatal("enrollment requires an enabled Assistant")
	}
	if err := f.DB.PutAssistantSettings(ctx, f.a.Member, AssistantSettings{}); err != nil {
		t.Fatal(err)
	}
	f.enroll(t)
	p, err := f.policy.Member(ctx, f.a, ws)
	if err != nil || p.Mode != "automatic" || p.Responder || p.Revision != 1 || !p.EnrolledAt.Equal(f.now) {
		t.Fatalf("enrollment = %+v, %v", p, err)
	}
	if err := f.policy.SetMember(ctx, f.a, ws, 1, "other", false); !errors.Is(err, peer.ErrInvalid) {
		t.Fatalf("invalid mode = %v", err)
	}
	for _, mode := range []string{"ask", "off"} {
		if err := f.policy.SetMember(ctx, f.a, ws, 1, mode, true); err == nil {
			t.Fatal("responding requires automatic mode")
		}
	}
	f.signed[f.a.Member] = false
	if err := f.policy.SetMember(ctx, f.a, ws, 1, "automatic", true); err == nil {
		t.Fatal("responding requires a verified sign-in")
	}
	f.signed[f.a.Member] = true
	if err := f.policy.SetMember(ctx, f.a, ws, 1, "ask", false); err != nil {
		t.Fatal(err)
	}
	if err := f.policy.Enroll(ctx, f.a, ws); err != nil {
		t.Fatal(err)
	}
	if got, err := f.policy.Member(ctx, f.a, ws); err != nil || got.Mode != "ask" || got.Revision != 2 || !got.EnrolledAt.Equal(p.EnrolledAt) {
		t.Fatalf("retained policy = %+v, %v", got, err)
	}
}

func TestPeerMemberRevisionAllowsOneWriter(t *testing.T) {
	t.Parallel()
	f := newPeerPolicyFixture(t)
	f.enroll(t)
	ctx, ws := t.Context(), f.r.Workspace
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, mode := range []string{"ask", "off"} {
		go func() {
			<-start
			results <- f.policy.SetMember(ctx, f.a, ws, 1, mode, false)
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, peer.ErrConflict) {
		t.Fatalf("expected one write and one conflict, got %v and %v", first, second)
	}
	if p, err := f.policy.Member(ctx, f.a, ws); err != nil || p.Revision != 2 || (p.Mode != "ask" && p.Mode != "off") {
		t.Fatalf("committed policy = %+v, %v", p, err)
	}
}

func TestPeerWorkspaceWritesRequireCurrentAdmin(t *testing.T) {
	t.Parallel()
	f := newPeerPolicyFixture(t)
	ctx, ws := t.Context(), f.r.Workspace
	if p, err := f.policy.Workspace(ctx, f.admin, ws); err != nil || !p.Enabled || p.Revision != 0 {
		t.Fatalf("workspace default = %+v, %v", p, err)
	}
	if err := f.policy.SetWorkspace(ctx, f.a, ws, 0, false); err == nil {
		t.Fatal("workspace edits require an admin")
	}
	if _, err := f.DB.SetMemberRole(ctx, f.a.Member, domain.RoleAdmin, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.DB.SetWorkspaceOwner(ctx, ws, f.a.Member, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.policy.SetWorkspace(ctx, f.a, ws, 0, false); err != nil {
		t.Fatal(err)
	}
	if err := f.policy.SetWorkspace(ctx, f.a, ws, 0, true); !errors.Is(err, peer.ErrConflict) {
		t.Fatalf("workspace revision conflict = %v", err)
	}
	if _, err := f.DB.SetWorkspaceOwner(ctx, ws, f.admin.Member, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.policy.SetWorkspace(ctx, f.a, ws, 1, true); err == nil {
		t.Fatal("workspace edits require a current workspace admin")
	}
	if p, err := f.policy.Workspace(ctx, f.admin, ws); err != nil || p.Enabled || p.Revision != 1 {
		t.Fatalf("workspace policy = %+v, %v", p, err)
	}
}

func TestPeerMuteFollowsRecipientAcrossWorkspaces(t *testing.T) {
	t.Parallel()
	f := newPeerPolicyFixture(t)
	ctx, ws := t.Context(), f.r.Workspace
	other := &domain.Workspace{Name: "secondary"}
	if err := f.DB.CreateWorkspace(ctx, other); err != nil {
		t.Fatal(err)
	}
	f.enroll(t)
	if err := f.DB.GrantWorkspace(ctx, other.ID, f.bDevice.Member, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.policy.Enroll(ctx, f.bDevice, other.ID); err != nil {
		t.Fatal(err)
	}
	for _, target := range []domain.MemberID{f.bDevice.Member, f.a.Member} {
		if err := f.policy.SetMute(ctx, f.bDevice, other.ID, target, 0, true); err == nil {
			t.Fatal("mute requires a distinct member in scope")
		}
	}
	if err := f.policy.SetMute(ctx, f.bDevice, ws, f.a.Member, 0, true); err != nil {
		t.Fatal(err)
	}
	if p, err := f.policy.Mute(ctx, f.a, ws, f.bDevice.Member); err != nil || p.Muted || p.Revision != 0 {
		t.Fatalf("reverse mute = %+v, %v", p, err)
	}
	if err := f.DB.GrantWorkspace(ctx, other.ID, f.a.Member, ""); err != nil {
		t.Fatal(err)
	}
	if p, err := f.policy.Mute(ctx, f.bDevice, other.ID, f.a.Member); err != nil || !p.Muted || p.Revision != 1 {
		t.Fatalf("mute in second workspace = %+v, %v", p, err)
	}
	if err := f.policy.SetMute(ctx, f.bDevice, other.ID, f.a.Member, 0, false); !errors.Is(err, peer.ErrConflict) {
		t.Fatalf("mute revision conflict = %v", err)
	}
	if err := f.policy.SetMute(ctx, f.bDevice, other.ID, f.a.Member, 1, false); err != nil {
		t.Fatal(err)
	}
	if p, err := f.policy.Mute(ctx, f.bDevice, ws, f.a.Member); err != nil || p.Muted || p.Revision != 2 {
		t.Fatalf("lifted mute = %+v, %v", p, err)
	}
}

func TestPeerControlAuditIsAtomicAndContentFree(t *testing.T) {
	t.Parallel()
	f := newPeerPolicyFixture(t)
	ctx, ws := t.Context(), f.r.Workspace
	f.enroll(t)
	id := f.reserve(t)
	if _, err := f.DB.db.ExecContext(ctx, "CREATE TRIGGER require_audit BEFORE INSERT ON audit BEGIN SELECT RAISE(ABORT, 'audit unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	if err := f.policy.SetMember(ctx, f.bDevice, ws, 1, "off", false); err == nil {
		t.Fatal("policy edits require an audit entry")
	}
	if p, err := f.policy.Member(ctx, f.bDevice, ws); err != nil || p.Revision != 1 || p.Mode != "automatic" {
		t.Fatalf("retained policy = %+v, %v", p, err)
	}
	if r, err := f.Result(ctx, f.b, id); err != nil || r.State != "pending" {
		t.Fatalf("retained request = %+v, %v", r, err)
	}
	if _, err := f.DB.db.ExecContext(ctx, "DROP TRIGGER require_audit"); err != nil {
		t.Fatal(err)
	}
	q := AuditQuery{Member: f.bDevice.Member, Limit: 20}
	before, err := f.DB.ListAudit(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.policy.SetMember(ctx, f.bDevice, ws, 1, "off", false); err != nil {
		t.Fatal(err)
	}
	after, err := f.DB.ListAudit(ctx, q)
	if err != nil || len(after) != len(before)+1 {
		t.Fatalf("expected one member audit entry, got %d, %v", len(after)-len(before), err)
	}
	if e := after[0]; e.Via != "device" || !strings.HasPrefix(e.Method, "assistant.peer.") || e.Target != "" || e.WorkspaceID != "" {
		t.Fatal("policy audit requires private device metadata")
	}
	entry := fmt.Sprintf("%+v", *after[0])
	for _, content := range []string{f.r.Topic, string(f.r.Subject.Run), f.r.Key} {
		if strings.Contains(entry, content) {
			t.Fatal("policy audit must contain only metadata")
		}
	}
}
