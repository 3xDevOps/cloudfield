package grant

import (
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestDailySessionMethodsRestricted: no grant, rule or auto-approval passes
// a session action of the Assistant's session control; each raises a card.
func TestDailySessionMethodsRestricted(t *testing.T) {
	t.Parallel()
	person := Origin{Name: "phone", Running: true}
	for _, method := range []string{
		protocol.MethodRunInterrupt, protocol.MethodRunOptionSet, protocol.MethodRunWake, protocol.MethodRunRelease,
		protocol.MethodRunWaitCancel, protocol.MethodLaunchWaitingCancel, protocol.MethodRunConversation, protocol.MethodRunChildrenAllow,
	} {
		if _, isRestricted, named := Capability(method, true); !isRestricted || named || !Acts(method) || slices.Contains(RuleMethods, method) {
			t.Errorf("%s: restricted %v, capability %v, acts %v; want restricted, no capability, acting, no rule", method, isRestricted, named, Acts(method))
		}
		d, err := decider(covered()).Decide(t.Context(), Call{Origin: person, Member: "m1", Method: method, Params: []byte(`{"run_id":"run-1"}`), Confirmed: true})
		if err != nil || d.Kind != Rules || d.Reason != method+" is never granted" {
			t.Errorf("%s = %+v, %v; want a card: never granted", method, d, err)
		}
	}
}

// TestDailyAccountMethodsRestricted: no grant, rule or auto-approval passes
// the Assistant's run.republish; it raises a card.
func TestDailyAccountMethodsRestricted(t *testing.T) {
	t.Parallel()
	const method = protocol.MethodRunRepublish
	if _, isRestricted, named := Capability(method, true); !isRestricted || named || !Acts(method) || slices.Contains(RuleMethods, method) {
		t.Fatalf("%s: restricted %v, capability %v, acts %v; want restricted, no capability, acting, no rule", method, isRestricted, named, Acts(method))
	}
	d, err := decider(covered()).Decide(t.Context(), Call{Origin: Origin{Name: "phone", Running: true}, Member: "m1", Method: method, Params: []byte(`{"run_id":"run-1"}`), Confirmed: true})
	if err != nil || d.Kind != Rules || d.Reason != method+" is never granted" {
		t.Fatalf("%s = %+v, %v; want a card: never granted", method, d, err)
	}
}
