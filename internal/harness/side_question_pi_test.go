package harness

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPiSideQuestionRequiresToolFreeRPC(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("agents run in Linux sandboxes")
	}
	bin := t.TempDir()
	stub := `#!/bin/sh
if [ "$1" = --version ]; then
  cat >/dev/null
  printf '%s\n' "$VERSION"
  exit 0
fi
for flag in '--mode rpc' --no-session --no-tools --no-mcp --no-extensions --no-context-files --no-skills --no-prompt-templates --no-themes --no-approve --offline --system-prompt --append-system-prompt; do
  case " $* " in *" $flag "*) ;; *) echo "missing $flag"; exit 1;; esac
done
cat
`
	if err := os.WriteFile(filepath.Join(bin, "pi"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		version string
		allowed bool
	}{
		{"0.87.1", false}, {"1.0.3", false}, {"1.0.99", false}, {"1.1.0-rc.1", false},
		{"unknown", false}, {"1.1", false}, {"1.1.0\n0.9.0", false},
		{"1.1.0", true}, {"1.10.0", true}, {"2.0.0", true},
	} {
		cmd := exec.CommandContext(t.Context(), piSideQuestionArgs[0], piSideQuestionArgs[1:]...)
		cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "VERSION=" + c.version}
		cmd.Stdin = strings.NewReader("prompt\n")
		out, err := cmd.CombinedOutput()
		if c.allowed {
			if err != nil || string(out) != "prompt\n" {
				t.Errorf("pi %q: %s, %v; want tool-free RPC with intact stdin", c.version, out, err)
			}
		} else if err == nil || !strings.Contains(string(out), "pi 1.1.0") {
			t.Errorf("pi %q: %s, %v; want refusal before RPC", c.version, out, err)
		}
	}
}
