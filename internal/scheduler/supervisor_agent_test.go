package scheduler

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/shellquote"
)

// Only the agent is started for its cgroup: not the login shell after it, nor
// the step that drains the terminal before that.
func TestSupervisorMarksOnlyItsAgent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	calls, reporter := filepath.Join(dir, "calls"), filepath.Join(dir, "reporter")
	script := "#!/bin/sh\n[ \"$1\" = " + TerminalChildCommand + " ] || exit 0\nshift\necho \"${" + agentChildEnv + "-unset} $1\" >> " + shellquote.QuoteAlways(calls) + "\nexec \"$@\"\n"
	if err := os.WriteFile(reporter, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	p := startTestPTYProcess(t, withoutBash(supervisorCommand(filepath.Join(dir, "next-command"), filepath.Join(dir, "state"), reporter, "", []string{"env", "true"})))
	defer func() {
		_ = p.cmd.Process.Kill()
		_ = p.master.Close()
	}()
	const want = "unset true\n1 env\nunset /bin/sh\nunset /bin/sh\n"
	waitFor(t, "the supervisor to start its login shell", func() bool {
		got, _ := os.ReadFile(calls)
		return string(got) == want
	})
}
