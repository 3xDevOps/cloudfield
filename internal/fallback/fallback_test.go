package fallback

import (
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
)

func TestRejectAnotherMembersLoginBeforeReadingUsage(t *testing.T) {
	ctx := t.Context()
	const actor = "launcher"
	other := domain.AccountOf("other")
	model := ModelLaunch{Model: "opus", Payer: func() (string, error) {
		t.Fatal("reached login lookup")
		return "", nil
	}}
	if err := model.Check(ctx, nil, actor, other, "claude"); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("foreign account: %v", err)
	}
	if _, err := Policy([]string{"other"}, false); err == nil {
		t.Fatal("accepted a stale list of accounts")
	}
	run := &domain.Run{MemberID: actor, HomeMemberID: actor, AccountMemberID: other.Member, Harness: "claude"}
	if err := ResolveRunLogin(ctx, nil, actor, run, nil); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("historical run with another member's login: %v", err)
	}
	if _, err := ResolveRunResume(ctx, nil, actor, run, nil, &other); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("resume on foreign login: %v", err)
	}
	own := domain.AccountOf(actor)
	if got, err := ResolveRunResume(ctx, nil, actor, run, nil, &own); err != nil || got != own {
		t.Fatalf("resume on owner login: %v, %v", got, err)
	}
}
