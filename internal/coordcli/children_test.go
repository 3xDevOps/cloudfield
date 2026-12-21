package coordcli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A parent settles a kept checkout by the subsession's id, which it must
// give, and reads the server's answer as sent.
func TestSubsessionSettlesAKeptCheckout(t *testing.T) {
	for command, result := range map[string]string{
		"discard": `{"run_id":"run-b","discarded":[{"branch":"cloudfield/b","reason":"a stash"}]}`,
		"keep":    `{"run_id":"run-b","branches":[{"branch":"cloudfield/kept/run-b/stash/0","commit":"c","holds":"stash@{0}"}],"not_kept":"files git ignores"}`,
	} {
		socket := newCLISocket(t, func(protocol.Request) protocol.Response {
			return protocol.Response{Result: json.RawMessage(result)}
		})
		if code, out := runCLI(t, socket.path, []string{"subsession", command, "--run-id", "run-b"}, ""); code != ExitOK || !strings.Contains(out, result) {
			t.Errorf("subsession %s = %d, %s; want %s", command, code, out, result)
		}
		if reqs := socket.requests(); len(reqs) != 1 || reqs[0].Method != "child."+command || string(reqs[0].Params) != `{"run_id":"run-b"}` {
			t.Errorf("subsession %s sent %+v", command, reqs)
		}
		if code, out := runCLI(t, socket.path, []string{"subsession", command}, ""); code != ExitUsage || !strings.Contains(out, "requires --run-id") {
			t.Errorf("subsession %s with no id = %d, %s; want a usage error", command, code, out)
		}
	}
}
