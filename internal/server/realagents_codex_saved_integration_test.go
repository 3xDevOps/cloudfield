//go:build integration

package server

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
)

// TestIntegrationRealCodexStartsBesideSavedConversations starts the real
// Codex as a new session VM does, with an empty database directory and a
// home that holds saved conversations: it must read none of them before it
// answers, and still resume one.
func TestIntegrationRealCodexStartsBesideSavedConversations(t *testing.T) {
	image := os.Getenv("CLOUDFIELD_AGENTS_IMAGE")
	if image == "" {
		t.Skip("CLOUDFIELD_AGENTS_IMAGE unset; build the image with make agents-image, then run make test-agents (docs/testing.md)")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	home := t.TempDir()
	sqlite := filepath.Join(home, ".codex", "vm-sqlite")
	saved := filepath.Join(home, ".codex", "sessions", "2026", "01", "02")
	for _, d := range []string{sqlite, saved} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	thread := func(i int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", i) }
	for i := range 20 {
		at := fmt.Sprintf("2026-01-02T03:04:%02d.000Z", i)
		lines := fmt.Sprintf(`{"timestamp":%q,"type":"session_meta","payload":{"id":%q,"timestamp":%q,"cwd":"/tmp","originator":"test","cli_version":"0.173.0","source":"vscode","model_provider":"openai"}}
{"timestamp":%q,"type":"event_msg","payload":{"type":"user_message","message":"saved task %d","images":[]}}
`, at, thread(i), at, at, i)
		if err := os.WriteFile(filepath.Join(saved, fmt.Sprintf("rollout-2026-01-02T03-04-%02d-%s.jsonl", i, thread(i))), []byte(lines), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	server := coordtransport.CloudfieldBinaryPath
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "-i", "--network", "none",
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
		"-v", home+":/home/member", "-v", buildServerBinary(t)+":"+server+":ro",
		"-e", "HOME=/home/member", "-e", "CODEX_SQLITE_HOME=/home/member/.codex/vm-sqlite",
		"--entrypoint", "/bin/sh", image, "-c", server+" codex-prepare && exec codex app-server")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(stdin, `{"id":1,"method":"initialize","params":{"clientInfo":{"name":"test","version":"1"}}}
{"method":"initialized"}
{"id":2,"method":"thread/resume","params":{"threadId":"`+thread(3)+`"}}
`); err != nil {
		t.Fatal(err)
	}
	var resumed struct {
		ID     int `json:"id"`
		Result struct {
			Thread struct {
				ID string `json:"id"`
			} `json:"thread"`
		} `json:"result"`
	}
	lines := bufio.NewScanner(stdout)
	lines.Buffer(nil, 10<<20)
	for resumed.ID != 2 && lines.Scan() {
		if err = json.Unmarshal(lines.Bytes(), &resumed); err != nil {
			t.Fatalf("app-server line %.200q: %v", lines.Text(), err)
		}
	}
	if resumed.Result.Thread.ID != thread(3) {
		t.Fatalf("resume a saved conversation: %.500s (%v)\n%s", lines.Text(), lines.Err(), &stderr)
	}
	_ = stdin.Close()
	_, _ = io.Copy(io.Discard, stdout)
	if err = cmd.Wait(); err != nil {
		t.Fatalf("app-server: %v\n%s", err, &stderr)
	}

	states, err := filepath.Glob(filepath.Join(sqlite, "state_*.sqlite"))
	if err != nil || len(states) != 1 {
		t.Fatalf("state databases %q (%v), want one", states, err)
	}
	db, err := sql.Open("sqlite", states[0])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var status string
	var last sql.NullString
	if err = db.QueryRowContext(ctx, "SELECT status, last_watermark FROM backfill_state").Scan(&status, &last); err != nil {
		t.Fatal(err)
	}
	if status != "complete" || last.Valid {
		t.Fatalf("Codex's read of saved conversations: status %q, last read %q; want complete with none read", status, last.String)
	}
}
