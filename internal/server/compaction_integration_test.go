//go:build integration

package server

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A server packs the loose objects of its workspace repositories before
// it serves SSH or recovers sessions, so nothing it serves can write into
// a repository while git deletes the loose copies.
func TestServerCompactsWorkspaceRepositoriesBeforeItServes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(ctx, Config{DataDir: filepath.Join(t.TempDir(), "data"), Addr: "127.0.0.1:0", Runtime: newE2ERuntime()})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ws := &domain.Workspace{Name: "compact", BaseBranch: domain.DefaultBaseBranch}
	if err = srv.Store().CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	repo, err := srv.git.InitWorkspaceRepo(ctx, ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	gitc := func(dir string, stdin []byte, args ...string) string {
		t.Helper()
		cmd := exec.Command(realGit, append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		cmd.Stdin = bytes.NewReader(stdin)
		out, runErr := cmd.CombinedOutput()
		if runErr != nil {
			t.Fatalf("git %v: %v\n%s", args, runErr, out)
		}
		return strings.TrimSpace(string(out))
	}
	// 7,000 loose objects, past the 6,700 that make a repository worth
	// compacting.
	var stream bytes.Buffer
	stream.WriteString("commit refs/heads/main\ncommitter Compact Test <compact@example.test> 0 +0000\ndata 6\nloose\n")
	for i := range 7000 {
		data := fmt.Sprintf("blob %d\n", i)
		fmt.Fprintf(&stream, "M 100644 inline f%05d\ndata %d\n%s\n", i, len(data), data)
	}
	scratch := t.TempDir()
	gitc(scratch, nil, "init", "-q", "--bare")
	gitc(scratch, stream.Bytes(), "fast-import", "--quiet")
	packs, err := filepath.Glob(filepath.Join(scratch, "objects", "pack", "*.pack"))
	if err != nil || len(packs) != 1 {
		t.Fatalf("fast-import packs = %v, %v", packs, err)
	}
	pack, err := os.ReadFile(packs[0])
	if err != nil {
		t.Fatal(err)
	}
	gitc(repo, pack, "unpack-objects", "-q")
	gitc(repo, nil, "update-ref", "refs/heads/main", gitc(scratch, nil, "rev-parse", "refs/heads/main"))
	loose := func() string { return strings.SplitN(gitc(repo, nil, "count-objects", "-v"), "\n", 2)[0] }
	if got := loose(); got == "count: 0" {
		t.Fatal("no loose objects to compact")
	}

	// The server's pack-objects waits for release.
	bin := t.TempDir()
	started, release := filepath.Join(bin, "started"), filepath.Join(bin, "release")
	wrapper := "#!/bin/sh\nfor arg in \"$@\"; do\n\tif [ \"$arg\" = pack-objects ]; then\n" +
		"\t\t: > '" + started + "'\n" +
		"\t\twhile [ ! -e '" + release + "' ]; do sleep 0.05; done\n" +
		"\tfi\ndone\nexec '" + realGit + "' \"$@\"\n"
	if err = os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	defer func() { _ = os.WriteFile(release, nil, 0o600) }()

	runDone := make(chan error, 1)
	runCtx, stop := context.WithCancel(ctx)
	go func() { runDone <- srv.Run(runCtx) }()
	defer func() {
		stop()
		if runErr := <-runDone; runErr != nil {
			t.Errorf("server.Run: %v", runErr)
		}
	}()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
		if _, statErr := os.Stat(started); statErr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the server never started compacting the workspace repository")
		}
	}
	time.Sleep(300 * time.Millisecond)
	if addr := srv.SSHAddr(); addr != nil {
		t.Fatalf("SSH listens on %s while the server compacts a workspace repository", addr)
	}
	select {
	case <-srv.Recovered():
		t.Fatal("the scheduler recovered sessions while the server compacts a workspace repository")
	default:
	}
	if err = os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitSSHAddr(t, srv)
	select {
	case <-srv.Recovered():
	case <-ctx.Done():
		t.Fatal("the server never finished starting")
	}
	if got := loose(); got != "count: 0" {
		t.Fatalf("after the start: %s, want every loose object packed", got)
	}
}
