package sshd

import (
	"context"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestDailyAdminCannotReenableAnotherOwnersSubsessions: when it runs,
// run.children.allow from the Assistant only turns another member's
// session's subsessions off, and never leaves the member's own on.
func TestDailyAdminCannotReenableAnotherOwnersSubsessions(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	if err := e.db.PutChildSettings(ctx, e.member.ID, store.ChildSettings{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		member domain.MemberID
		value  string
		want   string
	}{
		{"mem-other", domain.ChildrenOn, protocol.ChildrenOthersOffOnly},
		{"mem-other", "", protocol.ChildrenOthersOffOnly},
		{e.member.ID, domain.ChildrenOn, protocol.ChildrenOnByHand},
		{e.member.ID, "", protocol.ChildrenDefaultOnByHand},
		{"mem-other", domain.ChildrenOff, ""},
		{e.member.ID, domain.ChildrenOff, ""},
	} {
		perr := e.srv.assistantChildren(ctx, tc.member, e.run.ID, tc.value)
		if tc.want == "" {
			if perr != nil {
				t.Errorf("%s sets %q = %v, want it run", tc.member, tc.value, perr)
			}
			continue
		}
		if want := protocol.MethodRunChildrenAllow + ": " + tc.want; perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want {
			t.Errorf("%s sets %q = %v, want %q", tc.member, tc.value, perr, want)
		}
	}
	if err := e.db.PutChildSettings(ctx, e.member.ID, store.ChildSettings{Enabled: false}); err != nil {
		t.Fatal(err)
	}
	if perr := e.srv.assistantChildren(ctx, e.member.ID, e.run.ID, ""); perr != nil {
		t.Errorf("own session back to a setting that is off = %v, want it run", perr)
	}
}
