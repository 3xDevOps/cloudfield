package tools

import (
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/ops"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

// testDaily is a method only dailyMethods lists, for the tests.
const testDaily = "test.daily"

// TestDailyMethodsAreNotFoundWhileActionsAreOff: with assistant-access on
// and assistant-actions off, a method behind assistant-actions answers as
// one the socket does not serve, is not among the allowed methods, and
// never reaches the caller.
func TestDailyMethodsAreNotFoundWhileActionsAreOff(t *testing.T) {
	t.Cleanup(DailyMethodForTest(testDaily, secretscreen.Shape{}, nil))
	fc := &fakeCaller{}
	sock := serveServer(t, &Server{Caller: fc, Member: "m1", Access: true, AdmitRead: allowReads})
	err := coordtransport.Call(t.Context(), sock, testDaily, struct{}{}, nil)
	if rpcCode(t, err) != protocol.CodeMethodNotFound || strings.Contains(err.Error(), testDaily+",") || strings.HasSuffix(err.Error(), testDaily) {
		t.Fatalf("%s with actions off = %v, want method not found, not listed", testDaily, err)
	}
	if got := fc.called(); len(got) != 0 {
		t.Fatalf("caller reached with actions off: %v", got)
	}
	if rpcErr := (&Server{Access: true}).Reachable(testDaily); rpcErr == nil || rpcErr.Code != protocol.CodeMethodNotFound {
		t.Fatalf("Reachable(%s) with actions off = %v, want method not found", testDaily, rpcErr)
	}
	if rpcErr := (&Server{Actions: true}).Reachable(testDaily); rpcErr == nil || rpcErr.Code != protocol.CodeMethodNotFound {
		t.Fatalf("Reachable(%s) with access off = %v, want method not found", testDaily, rpcErr)
	}
	if rpcErr := (&Server{Access: true, Actions: true}).Reachable(testDaily); rpcErr != nil {
		t.Fatalf("Reachable(%s) with both on = %v", testDaily, rpcErr)
	}
}

// TestDailyMethodsAreConfirmed: with both options on, every method behind
// assistant-actions is confirmed; an op the assistant offers that calls one
// is marked Daily and
// Access, and a Daily op calls only those.
func TestDailyMethodsAreConfirmed(t *testing.T) {
	on := &Server{Access: true, Actions: true}
	for method := range dailyMethods {
		if tier, ok := on.tier(method); !ok || tier != tierConfirmed {
			t.Errorf("%s resolves to %q, %v; want confirmed", method, tier, ok)
		}
	}
	for _, o := range ops.Ops {
		daily := slices.ContainsFunc(o.Methods, func(m string) bool { return dailyMethods[m] })
		if daily && o.Tier != ops.TierNone && (!o.Daily || !o.Access) {
			t.Errorf("%s calls a method behind assistant-actions but is listed while it is off", o.Name)
		}
		if o.Daily && slices.ContainsFunc(o.Methods, func(m string) bool { return !dailyMethods[m] }) {
			t.Errorf("%s is Daily but calls a method outside dailyMethods: %v", o.Name, o.Methods)
		}
	}
}

// TestDailyMethodsAreRestricted: no rule, grant or auto-approval passes a
// method behind assistant-actions, and its call waits for its card.
func TestDailyMethodsAreRestricted(t *testing.T) {
	for method := range dailyMethods {
		if _, ok := tiers[method]; ok {
			t.Errorf("%s is in tiers, which is served with assistant-actions off", method)
		}
		if _, ok := accessTiers[method]; !ok {
			t.Errorf("%s is not in accessTiers", method)
		}
		if _, isRestricted, named := grant.Capability(method, true); !isRestricted || named {
			t.Errorf("%s: restricted %v, capability named %v; want restricted and no capability", method, isRestricted, named)
		}
		if slices.Contains(grant.RuleMethods, method) {
			t.Errorf("%s is in grant.RuleMethods", method)
		}
		if !slices.Contains(coordtransport.ConfirmedMethods, method) {
			t.Errorf("%s is not in coordtransport.ConfirmedMethods", method)
		}
	}
}
