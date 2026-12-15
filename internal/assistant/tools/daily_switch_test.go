package tools

import (
	"encoding/json"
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
	if rpcErr := (&Server{Access: true}).Reachable(testDaily, nil); rpcErr == nil || rpcErr.Code != protocol.CodeMethodNotFound {
		t.Fatalf("Reachable(%s) with actions off = %v, want method not found", testDaily, rpcErr)
	}
	if rpcErr := (&Server{Actions: true}).Reachable(testDaily, nil); rpcErr == nil || rpcErr.Code != protocol.CodeMethodNotFound {
		t.Fatalf("Reachable(%s) with access off = %v, want method not found", testDaily, rpcErr)
	}
	if rpcErr := (&Server{Access: true, Actions: true}).Reachable(testDaily, nil); rpcErr != nil {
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

// testAdditionParams is run.kill's params with test_field, an addition
// behind assistant-actions in these tests.
type testAdditionParams struct {
	RunID     string `json:"run_id"`
	TestField string `json:"test_field"`
}

// TestDailyAdditionsToSharedMethodsFollowTheSwitch: a call of a method
// always served that uses an addition behind assistant-actions is refused,
// before any card and on an approved card's run, while the option is off;
// with it on, its params pass the screen of the addition.
func TestDailyAdditionsToSharedMethodsFollowTheSwitch(t *testing.T) {
	t.Cleanup(DailyAdditionForTest(protocol.MethodRunKill, "test_field", secretscreen.Shape{Params: testAdditionParams{}}))
	fc := &fakeCaller{}
	off := serveServer(t, &Server{Caller: fc, Member: "m1", Access: true, AdmitRead: allowReads})
	err := coordtransport.Call(t.Context(), off, protocol.MethodRunKill, testAdditionParams{RunID: "run-1", TestField: "x"}, nil)
	want := "run.kill: test_field needs the server option assistant-actions, which is off"
	if rpcCode(t, err) != protocol.CodeDenied || !strings.Contains(err.Error(), want) {
		t.Fatalf("run.kill with test_field while actions are off = %v, want %q", err, want)
	}
	if got := fc.called(); len(got) != 0 {
		t.Fatalf("caller reached with actions off: %v", got)
	}
	used := json.RawMessage(`{"run_id":"run-1","test_field":"x"}`)
	if rpcErr := (&Server{Access: true}).Reachable(protocol.MethodRunKill, used); rpcErr == nil || rpcErr.Message != want {
		t.Fatalf("Reachable with test_field while actions are off = %v, want %q", rpcErr, want)
	}
	if rpcErr := (&Server{Access: true}).Reachable(protocol.MethodRunKill, json.RawMessage(`{"run_id":"run-1"}`)); rpcErr != nil {
		t.Fatalf("Reachable without test_field = %v", rpcErr)
	}
	if rpcErr := (&Server{Access: true, Actions: true}).Reachable(protocol.MethodRunKill, used); rpcErr != nil {
		t.Fatalf("Reachable with both on = %v", rpcErr)
	}
	on := serveServer(t, &Server{Caller: fc, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads})
	err = coordtransport.Call(t.Context(), on, protocol.MethodRunKill, map[string]string{"run_id": "run-1", "test_field": "x", "other": "y"}, nil)
	if rpcCode(t, err) != protocol.CodeInvalidParams {
		t.Fatalf("run.kill with test_field and a field the addition's screen lacks = %v, want invalid params", err)
	}
}
