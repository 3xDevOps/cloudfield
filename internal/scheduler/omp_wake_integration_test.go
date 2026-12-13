//go:build integration

package scheduler

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// The VM keeps omp running. The provider silently drops the connection
// between turns: a write still succeeds, but no answer comes back on it.
func TestOMPFirstPromptAfterSleep(t *testing.T) {
	if _, err := exec.LookPath("omp"); err != nil {
		t.Skip("needs omp on PATH")
	}
	var requests atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/codex/responses" {
			http.NotFound(w, r)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		conn.SetReadLimit(4 << 20)
		for used := false; ; used = true {
			_, msg, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			n := requests.Add(1)
			if used {
				t.Error("omp sent a prompt on the stale connection")
				continue
			}
			if n == 2 && (!bytes.Contains(msg, []byte("before-sleep")) || !bytes.Contains(msg, []byte("reply-1")) || !bytes.Contains(msg, []byte("after-sleep"))) {
				t.Error("the wake request lost the previous turn or the new prompt")
			}
			item := fmt.Sprintf(`{"id":"msg_%d","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"reply-%d","annotations":[]}]}`, n, n)
			for _, event := range []string{
				fmt.Sprintf(`{"type":"response.created","response":{"id":"resp_%d","object":"response","status":"in_progress","output":[]}}`, n),
				fmt.Sprintf(`{"type":"response.output_item.added","output_index":0,"item":{"id":"msg_%d","type":"message","role":"assistant","status":"in_progress","content":[]}}`, n),
				fmt.Sprintf(`{"type":"response.output_text.delta","output_index":0,"item_id":"msg_%d","content_index":0,"delta":"reply-%d"}`, n, n),
				fmt.Sprintf(`{"type":"response.output_item.done","output_index":0,"item":%s}`, item),
				fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_%d","object":"response","status":"completed","output":[%s],"usage":{"input_tokens":100,"output_tokens":5,"total_tokens":105}}}`, n, item),
			} {
				if err := conn.Write(r.Context(), websocket.MessageText, []byte(event)); err != nil {
					t.Error(err)
					return
				}
			}
		}
	}))
	t.Cleanup(model.Close)
	// The worktree the real adapter opens must be outside the VM's /tmp mount.
	t.Setenv("TMPDIR", "/var/tmp")
	home := t.TempDir()
	config := filepath.Join(home, ".omp", "agent")
	if err := os.MkdirAll(config, 0o700); err != nil {
		t.Fatal(err)
	}
	providers := `providers:
  openai-codex:
    api: openai-codex-responses
    baseUrl: ` + model.URL + `
    apiKey: test-only
    models:
      - id: mock-model
        preferWebsockets: true
        contextWindow: 128000
        maxTokens: 4096
`
	if err := os.WriteFile(filepath.Join(config, "models.yml"), []byte(providers), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "config.yml"), []byte("modelRoles:\n  default: openai-codex/mock-model\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e, rt, sr := newSaveEnv(t, false, func(cfg *Config) {
		cfg.WorktreeMount = home
		cfg.VMSleepAfter = time.Second
	})
	rt.serve = func(argv []string, in io.Reader, out io.Writer) {
		cmd := exec.CommandContext(t.Context(), argv[0], argv[1:]...)
		cmd.Args = append(cmd.Args, "--no-title", "--no-extensions", "--no-tools")
		cmd.Dir = home
		cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "PI_CODEX_WEBSOCKET=1", "PI_CODEX_WEBSOCKET_MAX_IDLE_REUSE_MS=0"}
		cmd.Stdout, cmd.Stderr = out, os.Stderr
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Error(err)
			return
		}
		go func() {
			_, _ = io.Copy(stdin, in)
			_ = stdin.Close()
		}()
		if err := cmd.Run(); err != nil && t.Context().Err() == nil {
			t.Errorf("omp acp: %v", err)
		}
	}
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "before-sleep", "omp", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, run.ID)
	waitItems(t, e.sched, run.ID, "first reply", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	e.prompt(t, e.sched, run.ID, "after-sleep")
	items := waitItems(t, e.sched, run.ID, "reply after sleep", turnEnded("end_turn", 2))
	if assistantSaid("Fresh provider session")(items) || len(rt.all()[0].wire.setOption(t, "model")) != 0 || e.sched.acp.session(run.ID).Turn() != 2 {
		t.Fatal("refresh appeared in chat, changed the model or started a third turn")
	}
	if !assistantSaid("reply-2")(items) || requests.Load() != 2 || len(rt.all()) != 1 || sr.restores != 1 {
		t.Fatalf("want one reply per prompt from the same agent across sleep; got %d requests, %d agents, %d restores", requests.Load(), len(rt.all()), sr.restores)
	}
}
