package grant

import (
	"encoding/json"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// TestCardOnlyLaunchIsNeverGranted: a run.launch naming permission_prompts
// or branch gets CardOnly from every running turn, even when the grant
// holds act.launch, so neither a grant, an approval rule nor auto-approval
// passes it; with no running turn it waits on a card or is refused.
func TestCardOnlyLaunchIsNeverGranted(t *testing.T) {
	t.Parallel()
	person := Origin{Name: "phone", Running: true}
	connector := Origin{Name: "connector:ChatGPT con-1", Connector: true, Scopes: []string{"read", "write", "control"}, Running: true}
	cardOnly := []string{
		`{"workspace_id":"ws-1","harness":"claude","permission_prompts":"allow"}`,
		`{"workspace_id":"ws-1","harness":"claude","permission_prompts":"ask"}`,
		`{"workspace_id":"ws-1","harness":"claude","branch":"fix/login-flake"}`,
		`{"workspace_id":"ws-1","harness":"claude","branch":"   "}`,
		`{"workspace_id":"ws-1","harness":"claude","effort":"high","branch":"b","permission_prompts":"allow"}`,
	}
	for _, params := range cardOnly {
		if !LaunchNeedsCard(protocol.MethodRunLaunch, json.RawMessage(params)) {
			t.Fatalf("LaunchNeedsCard(%s) = false", params)
		}
		for _, origin := range []Origin{person, connector} {
			for _, engaged := range []bool{false, true} {
				f := covered()
				f.engaged = engaged
				f.authority.Grant.Capabilities = append(f.authority.Grant.Capabilities, store.CapActLaunch)
				got, err := decider(f).Decide(t.Context(), Call{Origin: origin, Member: "m1", Method: protocol.MethodRunLaunch, Params: json.RawMessage(params), Confirmed: true})
				if err != nil || got.Kind != CardOnly {
					t.Fatalf("Decide(%s) from %+v, engaged %v = %+v, %v; want CardOnly", params, origin, engaged, got, err)
				}
			}
		}
		f := covered()
		f.engaged = true
		got, err := decider(f).Decide(t.Context(), Call{Origin: Origin{Name: "dashboard"}, Member: "m1", Method: protocol.MethodRunLaunch, Params: json.RawMessage(params), Confirmed: true})
		if err != nil || got.Kind == Pass || got.Kind == Rules {
			t.Fatalf("Decide(%s) with no turn = %+v, %v; want a card or a refusal", params, got, err)
		}
	}
	for _, tc := range []struct {
		method, params string
	}{
		{protocol.MethodRunLaunch, `{"workspace_id":"ws-1","harness":"claude"}`},
		{protocol.MethodRunLaunch, `{"workspace_id":"ws-1","harness":"claude","effort":"high"}`},
		{protocol.MethodRunLaunch, `{"workspace_id":"ws-1","harness":"claude","branch":"","permission_prompts":""}`},
		{protocol.MethodRunRelaunch, `{"run_id":"run-1","branch":"b"}`},
	} {
		if LaunchNeedsCard(tc.method, json.RawMessage(tc.params)) {
			t.Fatalf("LaunchNeedsCard(%s %s) = true", tc.method, tc.params)
		}
	}
	got, err := decider(covered()).Decide(t.Context(), Call{Origin: person, Member: "m1", Method: protocol.MethodRunLaunch,
		Params: json.RawMessage(`{"workspace_id":"ws-1","harness":"claude","effort":"high"}`), Confirmed: true})
	if err != nil || got.Kind != Rules {
		t.Fatalf("Decide of a launch naming effort alone = %+v, %v; want Rules", got, err)
	}
}
