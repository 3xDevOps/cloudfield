package store

import (
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/peer"
)

func (f *peerPolicyFixture) expectDecision(t *testing.T, kind string, responder bool) {
	t.Helper()
	got, err := f.decision(t)
	want := peer.Decision{Kind: kind, Responder: responder}
	var wantErr error
	if kind == "" {
		wantErr = peer.ErrUnavailable
	}
	if got != want || !errors.Is(err, wantErr) {
		t.Fatalf("decision for %s from %s to %s = %+v, %v, want %+v, %v", f.r.Kind, f.b.Member, f.r.To, got, err, want, wantErr)
	}
}

func TestPeerPersonalSetupEnablesBothDirections(t *testing.T) {
	f := newPeerPolicyFixture(t)
	f.expectDecision(t, "", false)
	if err := f.policy.Enroll(t.Context(), f.a, f.r.Workspace); err != nil {
		t.Fatal(err)
	}
	f.expectDecision(t, "", false)
	f.b.Member, f.r.To = f.r.To, f.b.Member
	f.expectDecision(t, "", false)
	if err := f.policy.Enroll(t.Context(), f.bDevice, f.r.Workspace); err != nil {
		t.Fatal(err)
	}
	f.expectDecision(t, "working_on", false)
	f.b.Member, f.r.To = f.r.To, f.b.Member
	f.expectDecision(t, "working_on", false)
	ws := &domain.Workspace{Name: "atlas"}
	if err := f.DB.CreateWorkspace(t.Context(), ws); err != nil {
		t.Fatal(err)
	}
	for _, d := range []peer.Device{f.a, f.bDevice} {
		if err := f.DB.GrantWorkspace(t.Context(), ws.ID, d.Member, ""); err != nil {
			t.Fatal(err)
		}
	}
	f.r.Workspace = ws.ID
	f.expectDecision(t, "", false)
}

func TestPeerRequiresBothSignInsAndRespectsPause(t *testing.T) {
	f := newPeerPolicyFixture(t)
	f.enroll(t)
	for _, d := range []peer.Device{f.a, f.bDevice} {
		for _, kind := range []string{"working_on", "ask_person"} {
			f.r.Kind = kind
			f.signed[d.Member] = false
			f.expectDecision(t, "", false)
			f.signed[d.Member] = true
			f.expectDecision(t, kind, false)
		}
		f.r.Kind = "ask_person"
		writer := GrantWriter{By: d.Member, Via: "dashboard", Device: string(d.ID)}
		if _, err := f.DB.PauseDelegates(t.Context(), d.Member, writer); err != nil {
			t.Fatal(err)
		}
		f.expectDecision(t, "", false)
		f.r.Kind = "working_on"
		f.expectDecision(t, "", false)
		if _, err := f.DB.ResumeDelegates(t.Context(), d.Member, writer); err != nil {
			t.Fatal(err)
		}
		f.expectDecision(t, "working_on", false)
	}
}

func TestPeerAssistantOffAllowsOnlyExplicitQuestionsToParticipants(t *testing.T) {
	f := newPeerPolicyFixture(t)
	ctx, ws := t.Context(), f.r.Workspace
	if err := f.policy.Enroll(ctx, f.a, ws); err != nil {
		t.Fatal(err)
	}
	f.r.Kind = "ask_person"
	f.expectDecision(t, "", false)
	if err := f.policy.Enroll(ctx, f.bDevice, ws); err != nil {
		t.Fatal(err)
	}
	if err := f.policy.SetMember(ctx, f.bDevice, ws, 1, "ask", false); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"working_on", "decision", "why", "fyi", "hold"} {
		f.r.Kind = kind
		if kind == "hold" {
			f.r.Subject.Until = f.now.Add(time.Hour).UnixNano()
		}
		f.expectDecision(t, "ask_person", false)
	}
	f.r.Subject.Until = 0
	if err := f.DB.PutAssistantSettings(ctx, f.r.To, AssistantSettings{Off: true}); err != nil {
		t.Fatal(err)
	}
	f.r.Kind = "working_on"
	f.expectDecision(t, "", false)
	f.r.Kind = "ask_person"
	f.expectDecision(t, "ask_person", false)
	f.b.Member, f.r.To = f.r.To, f.b.Member
	f.expectDecision(t, "", false)
}

func TestPeerLookupSwitchesApplyToBothKindsOfContact(t *testing.T) {
	f := newPeerPolicyFixture(t)
	f.enroll(t)
	ctx, ws := t.Context(), f.r.Workspace
	check := func(enabled bool) {
		t.Helper()
		for _, kind := range []string{"working_on", "ask_person"} {
			f.r.Kind = kind
			if enabled {
				f.expectDecision(t, kind, false)
			} else {
				f.expectDecision(t, "", false)
			}
		}
	}
	for _, d := range []peer.Device{f.a, f.bDevice} {
		if err := f.policy.SetMember(ctx, d, ws, 1, "off", false); err != nil {
			t.Fatal(err)
		}
		check(false)
		if err := f.policy.SetMember(ctx, d, ws, 2, "automatic", false); err != nil {
			t.Fatal(err)
		}
		check(true)
	}
	if err := f.policy.SetWorkspace(ctx, f.admin, ws, 0, false); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := f.policy.SetWorkspace(ctx, f.admin, ws, 1, true); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := f.policy.SetMute(ctx, f.bDevice, ws, f.a.Member, 0, true); err != nil {
		t.Fatal(err)
	}
	check(false)
	f.b.Member, f.r.To = f.r.To, f.b.Member
	check(true)
}

func TestPeerResponderRequiresRecipientOptIn(t *testing.T) {
	f := newPeerPolicyFixture(t)
	f.enroll(t)
	f.r.Kind = "why"
	f.expectDecision(t, "why", false)
	if err := f.policy.SetMember(t.Context(), f.bDevice, f.r.Workspace, 1, "automatic", true); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"why", "prefers", "doing"} {
		f.r.Kind = kind
		f.expectDecision(t, kind, true)
	}
	for _, kind := range []string{"working_on", "decision", "preference", "ask_person", "fyi"} {
		f.r.Kind = kind
		f.expectDecision(t, kind, false)
	}
	f.r.Kind = "why"
	f.b.Member, f.r.To = f.r.To, f.b.Member
	f.expectDecision(t, "why", false)
}
