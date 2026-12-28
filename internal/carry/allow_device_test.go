package carry_test

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
)

// TestAllowingAForcePushOrAMergeNeedsASignedInDevice: the tree's owner
// allows a carried session's force push or merge only from a signed-in
// device; with no device the request still waits, and the owner may keep
// the history or leave the merge from anywhere.
func TestAllowingAForcePushOrAMergeNeedsASignedInDevice(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		kind    carry.RequestKind
		request carry.Request
		message string
	}{
		{carry.RequestForcePush, carry.Request{Kind: carry.RequestForcePush, Ref: "refs/heads/feature", Old: "1111111", New: "2222222"},
			"run.input.respond: only you can allow a carried session's force push, from the Cloudfield app or the cloudfield CLI on a signed-in device"},
		{carry.RequestMerge, carry.Request{Kind: carry.RequestMerge, PRNumber: 7, Repository: "acme/app", Base: "main"},
			"run.input.respond: only you can allow a carried session's merge, from the Cloudfield app or the cloudfield CLI on a signed-in device"},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			f := newFixture(t)
			r := f.confined(t, f.owner.ID)
			raise := func() string {
				t.Helper()
				req := tc.request
				req.RunID, req.WorkspaceID = r.ID, f.ws.ID
				id, err := f.svc.Raise(ctx, req)
				if err != nil {
					t.Fatal(err)
				}
				return id
			}
			id := raise()
			unsigned := person(f.owner)
			unsigned.Device = ""
			var refusal *carry.RefusedError
			if _, err := f.svc.Decide(ctx, r.ID, id, true, unsigned); !errors.As(err, &refusal) || !errors.Is(err, carry.ErrNotPerson) || refusal.Message != tc.message {
				t.Fatalf("the owner allows with no device = %v, want %q", err, tc.message)
			}
			if waiting, err := f.svc.Waiting(ctx, r.ID); err != nil || len(waiting) != 1 || waiting[0].ID != id {
				t.Fatalf("waiting %+v, %v; want the request still waiting", waiting, err)
			}
			if got, err := f.svc.Decide(ctx, r.ID, id, false, unsigned); err != nil || got.State != carry.RequestDenied {
				t.Fatalf("the owner declines with no device = %+v, %v; want it declined", got, err)
			}
			id = raise()
			if got, err := f.svc.Decide(ctx, r.ID, id, true, person(f.owner)); err != nil || got.State == carry.RequestWaiting || got.State == carry.RequestDenied {
				t.Fatalf("the owner allows from a signed-in device = %+v, %v; want it allowed", got, err)
			}
		})
	}
}
