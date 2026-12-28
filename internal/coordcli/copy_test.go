package coordcli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// copy takes its name before its flags, sends each subcommand's method and
// params, refuses what it cannot send, and its help covers every
// subcommand.
func TestCLICopySendsItsSubcommands(t *testing.T) {
	var got []string
	s := newCLISocket(t, func(req protocol.Request) protocol.Response {
		got = append(got, req.Method+" "+string(req.Params))
		return protocol.Response{Result: json.RawMessage(`{}`)}
	})
	for _, args := range [][]string{{"copy", "add", "review", "--branch", "fix-review"}, {"copy", "list"}, {"copy", "remove", "review", "--discard"}} {
		if code, raw := runCLI(t, s.path, args, ""); code != ExitOK {
			t.Fatalf("%v exit = %d: %s", args, code, raw)
		}
	}
	want := []string{
		`run.copy.add {"name":"review","branch":"fix-review"}`,
		`run.copy.list `,
		`run.copy.remove {"name":"review","discard":true}`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("sent\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, args := range [][]string{{"copy"}, {"copy", "add"}, {"copy", "list", "x"}, {"copy", "remove", "--discard"}, {"copy", "move", "x"}} {
		if code, raw := runCLI(t, s.path, args, ""); code != ExitUsage {
			t.Errorf("%v exit = %d: %s", args, code, raw)
		}
	}
	for _, args := range [][]string{{"copy", "--help"}, {"copy", "add", "--help"}} {
		if code, help := runCLI(t, s.path, args, ""); code != ExitOK || !strings.HasPrefix(help, "usage: cloudfield-internal copy add") {
			t.Errorf("%v = %d: %s", args, code, help)
		}
	}
}
