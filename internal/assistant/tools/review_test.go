package tools

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/ops"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func assistantOp(t *testing.T, name string) ops.Op {
	t.Helper()
	i := slices.IndexFunc(ops.Ops, func(o ops.Op) bool { return o.Name == name })
	if i < 0 {
		t.Fatalf("no op %s", name)
	}
	return ops.Ops[i]
}

// TestMarkReviewedIsACardAndRestricted: run.review is behind
// assistant-access, always shows its card, outlasts it, and no grant,
// approval rule or auto-approval passes it.
func TestMarkReviewedIsACardAndRestricted(t *testing.T) {
	if tier := accessTiers[protocol.MethodRunReview]; tier != tierConfirmed {
		t.Fatalf("accessTiers[%s] = %q, want %q", protocol.MethodRunReview, tier, tierConfirmed)
	}
	if _, restricted, _ := grant.Capability(protocol.MethodRunReview, true); !restricted {
		t.Errorf("%s is not restricted in internal/grant", protocol.MethodRunReview)
	}
	if slices.Contains(grant.RuleMethods, protocol.MethodRunReview) {
		t.Errorf("%s is in grant.RuleMethods", protocol.MethodRunReview)
	}
	if !slices.Contains(coordtransport.ConfirmedMethods, protocol.MethodRunReview) {
		t.Errorf("%s is not in coordtransport.ConfirmedMethods", protocol.MethodRunReview)
	}
	if o := assistantOp(t, "aether_mark_reviewed"); o.Tier != ops.TierConfirmed || !o.Access || o.Scope != ops.ScopeWrite {
		t.Errorf("aether_mark_reviewed tier %v, access %v, scope %q; want confirmed, behind assistant-access, connector scope write unchanged", o.Tier, o.Access, o.Scope)
	}

	caller := &fakeCaller{}
	var cards int
	s := &Server{Caller: caller, Member: "m1", Access: true, RefuseAccess: allowReads, Confirm: func(context.Context, protocol.AssistantConfirmation) error {
		cards++
		return errors.New("denied")
	}}
	review := protocol.Request{Method: protocol.MethodRunReview, Params: json.RawMessage(`{"run_id":"run-1","action":"complete"}`)}
	if _, perr := s.dispatch(t.Context(), review); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("denied card = %v, want denied", perr)
	}
	if cards != 1 || slices.Contains(caller.called(), protocol.MethodRunReview) {
		t.Fatalf("cards %d, calls %v; want one card and no %s", cards, caller.called(), protocol.MethodRunReview)
	}
}

// TestMarkReviewedCardNamesTheOwner: the card names the session and what
// the review does, and whose the session is when it is not the member's.
func TestMarkReviewedCardNamesTheOwner(t *testing.T) {
	var got protocol.AssistantConfirmation
	confirm := func(_ context.Context, c protocol.AssistantConfirmation) error {
		got = c
		return nil
	}
	for _, tc := range []struct {
		member, action, want string
	}{
		{"m1", protocol.RunReviewComplete, `Mark session run-1 ("Fix login"), owned by Grace, reviewed: complete, which closes it`},
		{"m2", protocol.RunReviewComplete, `Mark session run-1 ("Fix login") reviewed: complete, which closes it`},
		{"m2", protocol.RunReviewLater, `Mark session run-1 ("Fix login") reviewed: later, which puts its review off`},
		{"m2", protocol.RunReviewNotYet, `Mark session run-1 ("Fix login") reviewed: not yet, which says its work is not finished`},
	} {
		s := &Server{Caller: &fakeCaller{}, Member: tc.member, Access: true, RefuseAccess: allowReads, Confirm: confirm}
		got = protocol.AssistantConfirmation{}
		params, _ := json.Marshal(protocol.RunReviewParams{RunID: "run-1", Action: tc.action})
		if _, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodRunReview, Params: params}); perr != nil {
			t.Fatalf("%s as %s: %v", tc.action, tc.member, perr)
		}
		if got.Summary != tc.want || got.OtherMember != (tc.member != "m2") {
			t.Errorf("%s as %s: summary %q (other member %v), want %q", tc.action, tc.member, got.Summary, got.OtherMember, tc.want)
		}
	}
	s := &Server{Caller: &fakeCaller{}, Member: "m2", Access: true, RefuseAccess: allowReads, Confirm: confirm}
	if _, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodRunReview, Params: json.RawMessage(`{"run_id":"run-1","action":"close"}`)}); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("unknown action = %v, want invalid params before a card", perr)
	}
}

// TestReadRequestIsARead: aether_read_request is a read behind
// assistant-access whose methods are all reads, and keeps its connector
// scope.
func TestReadRequestIsARead(t *testing.T) {
	o := assistantOp(t, "aether_read_request")
	if o.Tier != ops.TierRead || !o.Access || o.Scope != ops.ScopeRead {
		t.Fatalf("aether_read_request tier %v, access %v, scope %q; want read, behind assistant-access, connector scope read unchanged", o.Tier, o.Access, o.Scope)
	}
	for _, m := range o.Methods {
		if tier, ok := (&Server{}).tier(m); !ok || tier != tierRead {
			t.Errorf("aether_read_request calls %s (tier %q, served with access off %v), want a read served whatever the option", m, tier, ok)
		}
	}
}
