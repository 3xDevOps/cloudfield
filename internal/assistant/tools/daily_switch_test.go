package tools

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/ops"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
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
		if o.Daily && slices.ContainsFunc(o.Methods, func(m string) bool { return !dailyMethods[m] && !dailyReads[m] }) {
			t.Errorf("%s is Daily but calls a method outside dailyMethods and dailyReads: %v", o.Name, o.Methods)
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

// TestDailyAdditionsToSharedMethodsFollowTheSwitch: a call of a method
// always served that uses an addition behind assistant-actions is refused,
// before any card and on an approved card's run, while the option is off;
// with it on, its params pass the screen of the addition.
func TestDailyAdditionsToSharedMethodsFollowTheSwitch(t *testing.T) {
	for field, used := range map[string]json.RawMessage{
		"branch":             json.RawMessage(`{"workspace_id":"ws-1","harness":"claude","branch":"fix/login-flake"}`),
		"permission_prompts": json.RawMessage(`{"workspace_id":"ws-1","harness":"claude","permission_prompts":"ask"}`),
	} {
		fc := &fakeCaller{}
		off := serveServer(t, &Server{Caller: fc, Member: "m1", Access: true, AdmitRead: allowReads})
		err := coordtransport.Call(t.Context(), off, protocol.MethodRunLaunch, used, nil)
		want := "run.launch: " + field + " needs the server option assistant-actions, which is off"
		if rpcCode(t, err) != protocol.CodeDenied || !strings.Contains(err.Error(), want) {
			t.Fatalf("run.launch with %s while actions are off = %v, want %q", field, err, want)
		}
		if got := fc.called(); len(got) != 0 {
			t.Fatalf("caller reached with actions off: %v", got)
		}
		if rpcErr := (&Server{Access: true}).Reachable(protocol.MethodRunLaunch, used); rpcErr == nil || rpcErr.Message != want {
			t.Fatalf("Reachable with %s while actions are off = %v, want %q", field, rpcErr, want)
		}
		if rpcErr := (&Server{Access: true, Actions: true}).Reachable(protocol.MethodRunLaunch, used); rpcErr != nil {
			t.Fatalf("Reachable with %s and both on = %v", field, rpcErr)
		}
	}
	if rpcErr := (&Server{Access: true}).Reachable(protocol.MethodRunLaunch, json.RawMessage(`{"workspace_id":"ws-1","harness":"claude"}`)); rpcErr != nil {
		t.Fatalf("Reachable without an addition = %v", rpcErr)
	}
	on := serveServer(t, &Server{Caller: &agentsCaller{}, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads})
	err := coordtransport.Call(t.Context(), on, protocol.MethodRunLaunch, map[string]string{"workspace_id": "ws-1", "harness": "claude", "branch": "b", "other": "y"}, nil)
	if rpcCode(t, err) != protocol.CodeInvalidParams {
		t.Fatalf("run.launch with branch and a field the addition's screen lacks = %v, want invalid params", err)
	}
}
