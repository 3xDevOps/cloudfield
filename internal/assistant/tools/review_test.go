package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/ops"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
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
	if o := assistantOp(t, "cloudfield_mark_reviewed"); o.Tier != ops.TierConfirmed || !o.Access || o.Scope != ops.ScopeWrite {
		t.Errorf("cloudfield_mark_reviewed tier %v, access %v, scope %q; want confirmed, behind assistant-access, connector scope write unchanged", o.Tier, o.Access, o.Scope)
	}

	caller := &fakeCaller{}
	var cards int
	s := &Server{Caller: caller, Member: "m1", Access: true, AdmitRead: allowReads, Confirm: func(context.Context, protocol.AssistantConfirmation) error {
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
		{"m1", protocol.RunReviewComplete, `Mark session run-1 ("Fix login"), owned by Grace, complete, which closes it`},
		{"m2", protocol.RunReviewComplete, `Mark session run-1 ("Fix login") complete, which closes it`},
		{"m2", protocol.RunReviewLater, `Put off the review of session run-1 ("Fix login")`},
		{"m2", protocol.RunReviewNotYet, `Mark session run-1 ("Fix login") not finished`},
		{"m1", protocol.RunReviewLater, `Put off the review of session run-1 ("Fix login"), owned by Grace`},
		{"m1", protocol.RunReviewNotYet, `Mark session run-1 ("Fix login"), owned by Grace, not finished`},
	} {
		s := &Server{Caller: &fakeCaller{}, Member: tc.member, Access: true, AdmitRead: allowReads, Confirm: confirm}
		got = protocol.AssistantConfirmation{}
		params, _ := json.Marshal(protocol.RunReviewParams{RunID: "run-1", Action: tc.action})
		if _, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodRunReview, Params: params}); perr != nil {
			t.Fatalf("%s as %s: %v", tc.action, tc.member, perr)
		}
		if got.Summary != tc.want || got.OtherMember != (tc.member != "m2") {
			t.Errorf("%s as %s: summary %q (other member %v), want %q", tc.action, tc.member, got.Summary, got.OtherMember, tc.want)
		}
	}
	s := &Server{Caller: &fakeCaller{}, Member: "m2", Access: true, AdmitRead: allowReads, Confirm: confirm}
	if _, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodRunReview, Params: json.RawMessage(`{"run_id":"run-1","action":"close"}`)}); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("unknown action = %v, want invalid params before a card", perr)
	}
}

type reviewTextCaller struct {
	fakeCaller
	title, owner string
}

func (c *reviewTextCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	switch method {
	case protocol.MethodRunGet:
		raw, _ := json.Marshal(protocol.RunResult{Run: protocol.Run{ID: "run-1", Task: c.title, MemberID: "m2"}})
		return raw, nil
	case protocol.MethodMemberList:
		raw, _ := json.Marshal(protocol.MemberListResult{Members: []protocol.Member{{ID: "m2", DisplayName: c.owner}}})
		return raw, nil
	}
	return c.fakeCaller.Call(ctx, method, params)
}

// TestMarkReviewedCardScreensItsText: the card quotes the session's task
// and its owner's name through the text rule, the task cut to its first
// line and maxSummaryText runes.
func TestMarkReviewedCardScreensItsText(t *testing.T) {
	token := "ghp_" + strings.Repeat("a1B2", 9)
	caller := &reviewTextCaller{title: "deploy with " + token + " " + strings.Repeat("x", 200) + "\nsecond line", owner: "Grace " + token}
	var got protocol.AssistantConfirmation
	s := &Server{Caller: caller, Member: "m1", Access: true, AdmitRead: allowReads, Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
		got = c
		return nil
	}}
	params, _ := json.Marshal(protocol.RunReviewParams{RunID: "run-1", Action: protocol.RunReviewComplete})
	if _, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodRunReview, Params: params}); perr != nil {
		t.Fatal(perr)
	}
	if strings.Contains(got.Summary, token) || strings.Contains(got.OtherOwner, token) || strings.Contains(got.Summary, "second line") {
		t.Fatalf("card summary %q, owner %q; want the token screened and the task cut", got.Summary, got.OtherOwner)
	}
	label := firstLine(secretscreen.Text(caller.title))
	want := fmt.Sprintf("Mark session run-1 (%q), owned by %s, complete, which closes it", label, secretscreen.Text(caller.owner))
	if got.Summary != want {
		t.Fatalf("card summary %q, want %q", got.Summary, want)
	}
}

// TestReadRequestIsARead: cloudfield_read_request is a read behind
// assistant-access that keeps its connector scope; the assistant reads a
// request with attention.request, a read of accessTiers, and a connector
// with attention.list.
func TestReadRequestIsARead(t *testing.T) {
	o := assistantOp(t, "cloudfield_read_request")
	if o.Tier != ops.TierRead || !o.Access || o.Scope != ops.ScopeRead {
		t.Fatalf("cloudfield_read_request tier %v, access %v, scope %q; want read, behind assistant-access, connector scope read unchanged", o.Tier, o.Access, o.Scope)
	}
	if !slices.Equal(o.Methods, []string{protocol.MethodAttentionList, protocol.MethodAttentionRequest}) {
		t.Fatalf("cloudfield_read_request calls %v", o.Methods)
	}
	if tier := accessTiers[protocol.MethodAttentionRequest]; tier != tierRead {
		t.Fatalf("accessTiers[%s] = %q, want %q", protocol.MethodAttentionRequest, tier, tierRead)
	}
	s := &Server{Caller: &cannedCaller{}, Member: "m1", Access: true, AdmitRead: func(_ context.Context, method string) (func(), *protocol.Error) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + " is not available to connector turns"}
	}}
	params := json.RawMessage(`{"run_id":"run-1","answer_id":"req-1"}`)
	if _, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodAttentionRequest, Params: params}); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("attention.request in a connector turn = %v, want denied", perr)
	}
}
