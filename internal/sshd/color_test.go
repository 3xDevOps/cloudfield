package sshd

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestMemberColor(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	bobSigner, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	bobC := controlAs(t, e, bobSigner)
	adminC := controlClient(t, e)
	sub, err := e.bus.Subscribe(context.Background(), events.SubscribeOptions{
		Filter: events.Filter{Types: []events.Type{events.TypeMemberChanged}},
	})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer sub.Close() //nolint:errcheck
	changed := func(want protocol.Member) {
		t.Helper()
		select {
		case ev := <-sub.Events():
			p, ok := ev.Payload.(events.MemberChangedPayload)
			if !ok || string(p.MemberID) != want.ID || p.DisplayName != want.DisplayName || p.Color != want.Color ||
				p.ColorDark != want.ColorDark || p.ColorChosen != want.ColorChosen || ev.ActorID != bob.ID || ev.WorkspaceID != events.ServerScope {
				t.Fatalf("member.changed = %+v %+v, want %+v by Bob under the server scope", ev, ev.Payload, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no member.changed event")
		}
	}

	// Self recolor: allowed, normalized to lowercase with #, chosen on both themes.
	var res protocol.MemberColorResult
	if err = bobC.Call(protocol.MethodMemberColor, protocol.MemberColorParams{Color: "F58231"}, &res); err != nil {
		t.Fatalf("self member.color: %v", err)
	}
	if res.Member.ID != string(bob.ID) || res.Member.Color != "#f58231" || res.Member.ColorDark != "#f58231" || !res.Member.ColorChosen {
		t.Errorf("self recolor = %+v, want id %s color #f58231 chosen on both themes", res.Member, bob.ID)
	}
	changed(res.Member)
	got, err := e.store.GetMember(context.Background(), bob.ID)
	if err != nil {
		t.Fatalf("get member: %v", err)
	}
	if got.Color != "#f58231" || !got.ColorChosen {
		t.Errorf("persisted color = %q chosen %v, want #f58231 chosen", got.Color, got.ColorChosen)
	}

	// Back to automatic: the server draws a color per theme.
	var auto protocol.MemberColorResult
	if err = bobC.Call(protocol.MethodMemberColor, protocol.MemberColorParams{Automatic: true}, &auto); err != nil {
		t.Fatalf("automatic member.color: %v", err)
	}
	if auto.Member.ColorChosen || auto.Member.ColorDark == "" || auto.Member.Color == auto.Member.ColorDark || auto.Member.Color == "#f58231" {
		t.Errorf("automatic = %+v, want colors drawn per theme", auto.Member)
	}
	changed(auto.Member)

	// An older client reads only color: the one drawn to read on both
	// themes, not the dark theme's.
	var list struct {
		Members []map[string]any `json:"members"`
	}
	if err = bobC.Call(protocol.MethodMemberList, nil, &list); err != nil {
		t.Fatalf("member.list: %v", err)
	}
	at := slices.IndexFunc(list.Members, func(m map[string]any) bool { return m["id"] == string(bob.ID) })
	if at < 0 {
		t.Fatalf("member.list = %v, want Bob", list.Members)
	}
	if m := list.Members[at]; m["color"] != auto.Member.Color || m["color_dark"] != auto.Member.ColorDark || m["color_light"] != nil {
		t.Errorf("Bob on the wire = %v, want color %s, color_dark %s and no color_light", m, auto.Member.Color, auto.Member.ColorDark)
	}

	// Non-admin recoloring someone else: denied.
	var pe *protocol.Error
	err = bobC.Call(protocol.MethodMemberColor, protocol.MemberColorParams{
		MemberID: string(e.member.ID), Color: "#911eb4",
	}, nil)
	if !errors.As(err, &pe) || pe.Code != protocol.CodeDenied {
		t.Fatalf("non-admin recolor other = %v, want CodeDenied", err)
	}

	// An admin may not recolor another member; a super admin may.
	err = adminC.Call(protocol.MethodMemberColor, protocol.MemberColorParams{
		MemberID: string(bob.ID), Color: "#911EB4",
	}, nil)
	if !errors.As(err, &pe) || pe.Code != protocol.CodeDenied {
		t.Fatalf("admin recolor other = %v, want CodeDenied", err)
	}
	setRole(t, e, domain.RoleSuperAdmin)
	if aerr := adminC.Call(protocol.MethodMemberColor, protocol.MemberColorParams{
		MemberID: string(bob.ID), Color: "#911EB4",
	}, &res); aerr != nil {
		t.Fatalf("admin member.color: %v", aerr)
	}
	if res.Member.ID != string(bob.ID) || res.Member.Color != "#911eb4" {
		t.Errorf("admin recolor = %+v, want id %s color #911eb4", res.Member, bob.ID)
	}

	// Bad hex, or a color with automatic: rejected with invalid params.
	err = bobC.Call(protocol.MethodMemberColor, protocol.MemberColorParams{Color: "red"}, nil)
	if !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidParams {
		t.Fatalf("bad hex = %v, want CodeInvalidParams", err)
	}
	err = bobC.Call(protocol.MethodMemberColor, protocol.MemberColorParams{Color: "#123456", Automatic: true}, nil)
	if !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidParams {
		t.Fatalf("color with automatic = %v, want CodeInvalidParams", err)
	}

	// Explicit self by ID does not require admin.
	if err := bobC.Call(protocol.MethodMemberColor, protocol.MemberColorParams{
		MemberID: string(bob.ID), Color: "#46f0f0",
	}, &res); err != nil {
		t.Fatalf("explicit self member.color: %v", err)
	}
	if res.Member.Color != "#46f0f0" {
		t.Errorf("explicit self recolor = %q, want #46f0f0", res.Member.Color)
	}
}

// An admin edits the profile of a member below admin, never a super
// admin's: their name, color and commit identity are theirs.
func TestAdminCannotEditASuperAdminsProfile(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	_, super := addMember(t, e, "Sam", domain.RoleSuperAdmin, false)
	adminC := controlClient(t, e)
	id := string(super.ID)
	wantDenied(t, adminC.Call(protocol.MethodMemberRename, protocol.MemberRenameParams{MemberID: id, DisplayName: "Mallory"}, nil), "admin member.rename of a super admin")
	wantDenied(t, adminC.Call(protocol.MethodMemberColor, protocol.MemberColorParams{MemberID: id, Color: "#911eb4"}, nil), "admin member.color of a super admin")
	wantDenied(t, adminC.Call(protocol.MethodMemberGit, protocol.MemberGitParams{MemberID: id, Name: "Mallory", Email: "mallory@example.com"}, nil), "admin member.git of a super admin")
	got, err := e.store.GetMember(context.Background(), super.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.DisplayName != "Sam" || got.Color != "#3cb44b" || got.GitName != "" || got.GitEmail != "" {
		t.Fatalf("super admin after refused edits = %+v, want unchanged", got)
	}
}
