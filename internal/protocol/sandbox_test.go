package protocol

import (
	"encoding/json"
	"testing"
)

// An end reads ending with its step, a release releasing, and a branch
// whose checkout the server keeps says so; one it does not keep leaves kept
// out, as an older server does.
func TestTheWireNamesAnEndAndAKeptCheckout(t *testing.T) {
	const refusal = `"branch":"b","outcome":"commit-failed","head":"","size":0,"whole":false,"bound":0,"note":"","retry":false`
	for _, c := range []struct {
		value any
		want  string
	}{
		{RunSandbox{State: SandboxEnding, Step: SandboxStepSave}, `{"state":"ending","step":"Saving work"}`},
		{RunSandbox{State: SandboxReleasing, Step: SandboxStepRemove}, `{"state":"releasing","step":"Removing the sandbox"}`},
		{RunSandbox{State: SandboxEnding, Step: SandboxStepWaitForMemory, Error: "short", RetryAt: "2026-12-12T10:00:00Z"},
			`{"state":"ending","step":"Waiting for memory to save work","error":"short","retry_at":"2026-12-12T10:00:00Z"}`},
		{PublishRefusal{Branch: "b", Outcome: "commit-failed", Kept: true}, `{` + refusal + `,"kept":true}`},
		{PublishRefusal{Branch: "b", Outcome: "commit-failed"}, `{` + refusal + `}`},
	} {
		raw, err := json.Marshal(c.value)
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != c.want {
			t.Errorf("%#v on the wire = %s, want %s", c.value, raw, c.want)
		}
	}
}
