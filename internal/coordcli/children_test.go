package coordcli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestSubsessionHelpAndSkillExplainReturn(t *testing.T) {
	socket := newCLISocket(t, func(protocol.Request) protocol.Response {
		return protocol.Response{Result: json.RawMessage(`{"capabilities":["child.start"]}`)}
	})
	for _, args := range [][]string{{"subsession", "--help"}, {"skill", "subsessions"}} {
		code, out := runCLI(t, socket.path, args, "")
		if code != ExitOK || strings.Contains(out, "24 hours") {
			t.Fatalf("%v = %d, %s", args, code, out)
		}
		text := strings.Join(strings.Fields(out), " ")
		for _, want := range []string{"its turn ends", "its branch or yours", "kept_open", "still fetch", "same conversation", "reported success or failure", "without cancelling"} {
			if !strings.Contains(text, want) {
				t.Errorf("%v lacks %q:\n%s", args, want, out)
			}
		}
	}
}

// A parent discards a kept checkout by the subsession's id, which it must
// give, and reads the server's answer as sent. No command keeps one.
func TestSubsessionDiscardsAKeptCheckout(t *testing.T) {
	const result = `{"run_id":"run-b","discarded":[{"branch":"cloudfield/b","reason":"a stash"}]}`
	socket := newCLISocket(t, func(protocol.Request) protocol.Response {
		return protocol.Response{Result: json.RawMessage(result)}
	})
	if code, out := runCLI(t, socket.path, []string{"subsession", "discard", "--run-id", "run-b"}, ""); code != ExitOK || !strings.Contains(out, result) {
		t.Errorf("subsession discard = %d, %s; want %s", code, out, result)
	}
	if code, out := runCLI(t, socket.path, []string{"subsession", "discard"}, ""); code != ExitUsage || !strings.Contains(out, "requires --run-id") {
		t.Errorf("subsession discard with no id = %d, %s; want a usage error", code, out)
	}
	if code, out := runCLI(t, socket.path, []string{"subsession", "keep", "--run-id", "run-b"}, ""); code != ExitUsage || !strings.Contains(out, "unknown subsession command: keep") {
		t.Errorf("subsession keep = %d, %s; want an unknown command", code, out)
	}
	if reqs := socket.requests(); len(reqs) != 1 || reqs[0].Method != "child.discard" || string(reqs[0].Params) != `{"run_id":"run-b"}` {
		t.Errorf("the commands sent %+v, want one discard", reqs)
	}
}
