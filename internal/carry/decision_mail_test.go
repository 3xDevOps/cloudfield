package carry_test

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A decision that leaves the agent work to do is keyed as one, so it
// reopens a session whose success stands. One that only tells it what
// happened is not.
func TestADecisionThatLeavesWorkIsKeyedAsOne(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		kind  carry.RequestKind
		allow bool
		work  bool
	}{
		{"force push allowed", carry.RequestForcePush, true, true},
		{"force push denied", carry.RequestForcePush, false, true},
		{"merged", carry.RequestMerge, true, false},
		{"merge denied", carry.RequestMerge, false, false},
		{"publish denied", carry.RequestPublish, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			r := f.confined(t, f.owner.ID)
			id, err := f.svc.Raise(ctx, carry.Request{RunID: r.ID, WorkspaceID: f.ws.ID, Kind: tc.kind, Ref: "refs/heads/fix-login-form", Old: "o1", New: "n1",
				PRNumber: 7, Base: "main", Repository: "acme/app", Head: "n1", Login: "ada-gh", MergeMethod: "squash", Rewritten: 2})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.svc.Decide(ctx, r.ID, id, tc.allow, person(f.owner)); err != nil {
				t.Fatal(err)
			}
			msgs := f.sessions.Messages()
			if len(msgs) != 1 || strings.HasPrefix(msgs[0].Key, domain.DecisionMailPrefix) != tc.work {
				t.Fatalf("messages %+v, want one keyed as a decision: %v", msgs, tc.work)
			}
		})
	}
}
