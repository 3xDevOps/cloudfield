//go:build integration

package server

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A process the kernel kills at a session's memory limit is announced by
// the Claude Code and Codex hook commands, as they run at a tool call, within
// 35 seconds and with no status call, at the server's default 30-second
// check. The inbox then holds the one notice and size the one episode.
func TestIntegrationAMemoryKillIsAnnouncedAtTheNextToolCall(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	requireBinary(t, "docker")
	if !dockerReachable(t) {
		t.Skip("the limit notice scenario needs a reachable Docker daemon")
	}
	image, _ := buildCoordAgentImage(t)
	docker, _, ok := dockerRuntime(t)
	if !ok {
		t.Fatal("the Docker daemon went away after the image was built")
	}
	const limit = 512 << 20
	e := &coordEnv{
		rt: docker, image: image, serverBinary: buildServerBinary(t),
		dataDir: filepath.Join(shortTempDir(t), "data"),
		tune: func(cfg *Config) {
			cfg.LimitNotices = true
			cfg.RunMemoryBytes = limit
		},
	}
	srv := e.seed(ctx, t, false)
	ctrl, _ := srv.control(t, e.ada.key)
	run := e.launch(t, ctrl, "limit notice", "pi")
	live, err := srv.srv.sched.ResolveLiveRun(ctx, domain.RunID(run.ID), false)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(command string) (int, string) {
		t.Helper()
		code, stdout, stderr, execErr := docker.Exec(ctx, live.ContainerID, []string{"sh", "-c", command}, live.Workdir)
		if execErr != nil {
			t.Fatalf("%s: %v (stderr %s)", command, execErr, stderr)
		}
		return code, stdout
	}
	hook := func(harness, event string) string {
		t.Helper()
		code, stdout := exec("echo '{}' | " + coordtransport.CloudfieldCLIPath + " hook " + harness + " " + event)
		if code != 0 {
			t.Fatalf("hook %s %s: exit %d: %s", harness, event, code, stdout)
		}
		return stdout
	}
	for _, h := range [][2]string{{"claude", "PostToolBatch"}, {"codex", "PostToolUse"}} {
		if out := hook(h[0], h[1]); out != "" {
			t.Fatalf("the %s hook announced %q before any kill", h[0], out)
		}
	}
	// The server's first reading of a sandbox's kill counter is its
	// baseline: one check has to pass before a kill is told.
	time.Sleep(35 * time.Second)

	killed := time.Now()
	if code, out := exec("tail /dev/zero"); code == 0 {
		t.Fatalf("a command that fills memory ended with exit 0: %s", out)
	}
	announced := map[string]time.Duration{}
	waitFor(t, 45*time.Second, "the Claude Code and Codex hooks to announce the notice", func() bool {
		for _, h := range [][2]string{{"claude", "PostToolBatch"}, {"codex", "PostToolUse"}} {
			if _, done := announced[h[0]]; done {
				continue
			}
			if out := hook(h[0], h[1]); strings.Contains(out, "inbox") {
				announced[h[0]] = time.Since(killed)
			}
		}
		return len(announced) == 2
	})
	for harness, took := range announced {
		t.Logf("the %s hook announced the notice %s after the kill", harness, took.Round(time.Millisecond))
		if took > 35*time.Second {
			t.Errorf("the %s hook announced the notice %s after the kill; want within 35s", harness, took)
		}
	}

	var inbox struct {
		Result protocol.CoordInboxResult `json:"result"`
	}
	_, out := exec(coordtransport.CloudfieldCLIPath + " inbox")
	if err = json.Unmarshal([]byte(out), &inbox); err != nil || len(inbox.Result.Messages) != 1 ||
		!strings.HasPrefix(inbox.Result.Messages[0].Body, "Out of memory: the kernel killed a process in this session at its 0.5 GiB memory limit.") ||
		!strings.HasSuffix(inbox.Result.Messages[0].Body, "\nNext: cloudfield-internal size") {
		t.Fatalf("the inbox = %s (%v), want the one limit notice", out, err)
	}
	var size struct {
		Result protocol.RunSizeResult `json:"result"`
	}
	_, out = exec(coordtransport.CloudfieldCLIPath + " size")
	if err = json.Unmarshal([]byte(out), &size); err != nil || size.Result.Size != "base" || len(size.Result.Episodes) != 1 ||
		size.Result.Episodes[0].Kind != "memory" || size.Result.Episodes[0].Limit != limit || size.Result.Episodes[0].Count < 1 || !size.Result.Episodes[0].Told {
		t.Fatalf("size = %s (%v), want one memory episode at the limit, told", out, err)
	}
	t.Logf("cloudfield-internal size: %s", strings.TrimSpace(out))

	if code, _ := exec("tail /dev/zero"); code == 0 {
		t.Fatal("the second command that fills memory ended with exit 0")
	}
	time.Sleep(35 * time.Second)
	_, out = exec(coordtransport.CloudfieldCLIPath + " inbox")
	inbox.Result = protocol.CoordInboxResult{}
	if err = json.Unmarshal([]byte(out), &inbox); err != nil || len(inbox.Result.Messages) != 0 {
		t.Fatalf("the inbox after a second kill at the same limit = %s (%v), want no second notice", out, err)
	}
}
