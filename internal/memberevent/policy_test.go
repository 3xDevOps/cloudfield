package memberevent

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestDecideRoutesByTypedFields(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		f    Facts
		want string
	}{
		{"own question inside a grant needs judgement", Facts{Kind: KindQuestion, Own: true, Inside: true,
			Payload: store.MemberEventPayload{Urgency: protocol.QuestionUrgencyBlocking}}, store.MemberEventOpen},
		{"in person, even inside a grant", Facts{Kind: KindQuestion, Own: true, Inside: true,
			Payload: store.MemberEventPayload{InPerson: true}}, store.MemberEventInbox},
		{"outside any grant", Facts{Kind: KindInput, Own: true, Payload: store.MemberEventPayload{InputKind: "permission"}}, store.MemberEventInbox},
		{"finished", Facts{Kind: KindReport, Own: true, Inside: true, Payload: store.MemberEventPayload{Finished: true}}, store.MemberEventDigest},
		{"fyi question", Facts{Kind: KindQuestion, Own: true, Inside: true, Payload: store.MemberEventPayload{Urgency: protocol.QuestionUrgencyFYI}}, store.MemberEventDigest},
		{"failed card", Facts{Kind: KindCard, Own: true}, store.MemberEventDigest},
		{"not own, or received and not adopted", Facts{Kind: KindQuestion, Inside: true}, store.MemberEventDropped},
		{"deadline default", Facts{Kind: KindQuestion, Own: true, Inside: true,
			Payload: store.MemberEventPayload{Settled: protocol.QuestionDefaulted}}, store.MemberEventHandled},
		{"answered before it was routed", Facts{Kind: KindQuestion, Payload: store.MemberEventPayload{Settled: protocol.QuestionAnswered}}, store.MemberEventHandled},
	} {
		if got := Decide(c.f); got.State != c.want || got.Reason == "" {
			t.Errorf("%s: Decide = %+v; want state %s with a reason", c.name, got, c.want)
		}
	}
}

func TestCapabilityLeavesAUsageLimitToAPerson(t *testing.T) {
	t.Parallel()
	report := Facts{Kind: KindReport, Payload: store.MemberEventPayload{ReasonPrefix: ReasonPrefix(domain.BlockedReasonPrefix + "the tests need a database")}}
	if c, ok := Capability(report); !ok || c != store.CapActMessage {
		t.Errorf("a blocked session takes %q, %v; want act.message", c, ok)
	}
	report.Payload.ReasonPrefix = ReasonPrefix(agentstatus.ReasonReporterPrefix + domain.UsageLimitReasonPrefix + "claude")
	if c, ok := Capability(report); !ok || c != store.CapActMessage {
		t.Errorf("an agent's text that reads like a usage limit takes %q, %v; want act.message", c, ok)
	}
	report.Payload.ReasonPrefix = ReasonPrefix(domain.UsageLimitReasonPrefix + "claude's account; fallback is off for this session")
	if c, ok := Capability(report); ok {
		t.Errorf("a session stopped on a usage limit before its value was recorded takes %q; want no capability", c)
	}
	if got := ReasonPrefix(domain.ProviderRefusedReasonPrefix + "3 turns in a row"); got != domain.ProviderRefusedReasonPrefix {
		t.Errorf("a refused session's reason has the prefix %q", got)
	}
	report.Payload.ReasonPrefix = ""
	report.UsageLimit = true
	if c, ok := Capability(report); ok {
		t.Errorf("a recorded usage limit takes %q; want no capability", c)
	}
}
