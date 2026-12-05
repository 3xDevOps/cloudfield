//go:build integration

package gitengine

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// A member's push runs under the workspace's bound: 2 GiB unless the
// workspace repository's receive.maxInputSize sets one. Over it, the pusher
// reads git's refusal and then the bound and the command that raises it.
func TestPushOverTheWorkspaceBoundNamesTheBoundAndTheCommand(t *testing.T) {
	dir := t.TempDir()
	argv := filepath.Join(dir, "argv")
	wrapper := filepath.Join(dir, "git")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + argv + "'\nexec git \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e, err := New(Config{ReposDir: filepath.Join(dir, "repos"), CheckoutsDir: filepath.Join(dir, "checkouts"), GitPath: wrapper})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	stderr := &lockedBuffer{}
	url := serveTransportTo(t, e, stderr)
	seedWorkspace(t, e, url, "ws1")
	receives := func() []string {
		t.Helper()
		data, readErr := os.ReadFile(argv)
		if readErr != nil {
			t.Fatal(readErr)
		}
		var lines []string
		for line := range strings.SplitSeq(string(data), "\n") {
			if strings.HasSuffix(line, "receive-pack "+filepath.Join(dir, "repos", "ws1.git")) {
				lines = append(lines, line)
			}
		}
		return lines
	}
	if got := receives(); len(got) != 1 || !strings.Contains(got[0], "-c receive.maxInputSize=2147483648 ") {
		t.Fatalf("the seed push ran %q, want receive.maxInputSize=2147483648", got)
	}

	repo := filepath.Join(dir, "repos", "ws1.git")
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	clone := filepath.Join(t.TempDir(), "clone")
	gitc(t, filepath.Dir(clone), "clone", url("ws1"), clone)
	before := gitc(t, clone, "rev-parse", "HEAD")
	head := commitRandom(t, clone, "big.bin", 100_000)

	push := exec.Command("git", "-c", "protocol.ext.allow=always", "push", url("ws1"), "HEAD:main")
	push.Dir = clone
	push.Env = append(os.Environ(), bridgeEnv+"=1", "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := push.CombinedOutput()
	t.Logf("the pusher's git printed:\n%s\nand the server's stderr carried:\n%s", out, stderr.String())
	if err == nil {
		t.Fatal("a push over the bound succeeded")
	}
	if !strings.Contains(string(out), "pack exceeds maximum allowed size") {
		t.Fatalf("git's refusal is missing from:\n%s", out)
	}
	size := packBytes(t, clone, head+"\n^"+before+"\n", "--thin", "--delta-base-offset")
	want := fmt.Sprintf("cloudfield: this push's pack is %d bytes, over 20000 bytes, the bound on what one push sends to this workspace. To raise it, an operator runs on the server:\n", size) +
		"  sudo git -C " + repo + " config receive.maxInputSize <bytes>\n"
	if got := stderr.String(); got != want {
		t.Fatalf("the pusher read\n%q\nwant\n%q", got, want)
	}
	if got := bareRevParse(t, e, "ws1", "refs/heads/main"); got != before {
		t.Fatalf("refused push moved main to %s", got)
	}
	if got := receives(); !strings.Contains(got[len(got)-1], "-c receive.maxInputSize=20000 ") {
		t.Fatalf("the refused push ran %q, want the repository's receive.maxInputSize=20000", got[len(got)-1])
	}

	runCheckoutGit(t, repo, "config", boundKey, "10m")
	gitc(t, clone, "push", url("ws1"), "HEAD:main")
	if got := bareRevParse(t, e, "ws1", "refs/heads/main"); got != head {
		t.Fatalf("main = %s after raising the bound, want %s", got, head)
	}
}

// packBytes is the size of the pack git pack-objects writes in dir for revs,
// one per line.
func packBytes(t *testing.T, dir, revs string, args ...string) int {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "pack-objects", "--revs", "--stdout", "-q"}, args...)...)
	cmd.Stdin = strings.NewReader(revs)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git pack-objects: %v", err)
	}
	return len(out)
}
