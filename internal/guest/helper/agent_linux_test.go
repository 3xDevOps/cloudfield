package helper

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWhatBelongsToTheAgent(t *testing.T) {
	const cli = "/usr/local/bin/cloudfield-internal"
	proc := t.TempDir()
	for _, p := range []struct {
		pid, parent, session int
		exe, cmdline         string
		agents               bool
	}{
		{10, 1, 10, cli, cli + " dev-exec run-pipe key claim " + cli + " acp-keeper serve", true},
		{11, 10, 10, cli, cli + " acp-keeper serve /run/keeper.sock -- adapter", true},
		// Enhanced Claude Code, its shell and what an ended shell left.
		{12, 11, 10, "/usr/bin/node", "node claude-agent-acp", true},
		{13, 12, 10, "/home/claude (deleted)", "claude", true},
		{14, 13, 14, "/usr/bin/bash", "bash -c make", false},
		{15, 14, 14, "/usr/bin/make", "make", false},
		{16, 10, 14, "/usr/bin/node", "node server.js", false},
		{17, 10, 14, cli, "cloudfield-internal inbox --wait", false},
		{18, 13, 10, "/home/claude", "claude", true},
		{19, 13, 19, "/usr/bin/grep", "grep dev-exec notes", false},
		// A launch shell that has not become the agent yet.
		{20, 11, 10, "/usr/bin/dash", "/bin/sh -c exec", true},

		{30, 1, 30, "/usr/bin/dash", "/bin/sh -c script cloudfield-run-supervisor codex", true},
		// Codex: the app-server starts, then its launcher is the terminal.
		{31, 30, 30, "/opt/cloudfield/cloudfield-server", "/opt/cloudfield/cloudfield-server codex-app-server -- codex", true},
		{32, 31, 30, "/usr/bin/node", "node codex app-server", true},
		{33, 32, 30, "/home/codex", "codex app-server", true},
		{34, 33, 34, "/usr/bin/bash", "bash -lc ls", false},
		{37, 33, 30, "/home/codex-code-mode-host", "codex-code-mode-host --listen", true},
		{35, 30, 30, "/usr/bin/node", "node codex", true},
		{36, 35, 30, "/usr/bin/node", "node codex app-server", true},
		// An agent in node: a command leads its own session, also once its
		// shell replaced itself.
		{40, 30, 30, "/usr/bin/node", "node pi", true},
		{41, 40, 41, "/usr/bin/node", "node build.js", false},
		{42, 41, 41, "/usr/bin/node", "node worker.js", false},
		{43, 40, 43, "/usr/bin/go", "go test", false},
		{44, 40, 30, "/usr/bin/dash", "sh -c git status", false},
		{45, 40, 30, "/usr/bin/node", "node mcp-server.js", true},
		// An agent that is one program of its own.
		{50, 30, 30, "/home/omp", "omp", true},
		{51, 50, 30, "/usr/bin/sleep", "sleep 1", false},
		{52, 50, 52, "/home/omp", "omp worker", true},
		// Its daemon, which dev-exec adopts, and an MCP server it runs.
		{53, 10, 53, "/home/omp", "omp __omp_worker_daemon", true},
		{54, 53, 53, "/usr/bin/python3", "python3 mcp.py", false},
	} {
		dir := filepath.Join(proc, fmt.Sprint(p.pid))
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(p.exe, filepath.Join(dir, "exe")); err != nil {
			t.Fatal(err)
		}
		for name, data := range map[string]string{
			"stat":    fmt.Sprintf("%d (a) b) S %d %d %d 0 -1", p.pid, p.parent, p.session, p.session),
			"cmdline": strings.ReplaceAll(p.cmdline, " ", "\x00") + "\x00",
		} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if p.parent == 1 {
			continue
		}
		if got, err := isAgents(proc, fmt.Sprint(p.pid)); err != nil || got != p.agents {
			t.Errorf("%d, %q: the agent's %t, %v; want %t", p.pid, p.cmdline, got, err, p.agents)
		}
	}
}
