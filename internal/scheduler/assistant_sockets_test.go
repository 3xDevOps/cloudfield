package scheduler

import (
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/egress"
)

func TestAssistantContainerFindsEverySocket(t *testing.T) {
	t.Parallel()
	assistantDir := assistantTempDir(t)
	e := newTestEnv(t, func(c *Config) {
		c.ServerBinary = fakeServerBinary(t, "current build")
		c.AssistantDir = assistantDir
	})
	withCoordination(t, e)
	dir := AssistantSocketDir(assistantDir, e.member.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// A listener bound before the container keeps its socket.
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, AssistantToolSocket), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	if _, err = e.sched.StartAssistantLogin(t.Context(), e.member.ID, "codex", 100, 30); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{AssistantToolSocket, AssistantOneOffSocket, egress.AssistantSocket} {
		info, statErr := os.Lstat(filepath.Join(dir, name))
		if statErr != nil || info.Mode().Type() != fs.ModeSocket {
			t.Errorf("%s before the container started: %v, %v; want a socket", name, info, statErr)
		}
	}
	conn, err := net.Dial("unix", filepath.Join(dir, AssistantToolSocket))
	if err != nil {
		t.Fatalf("the listener bound before the container no longer answers: %v", err)
	}
	_ = conn.Close()
}

// assistantTempDir is a temporary Assistant directory short enough for the
// socket paths under it to fit in a sockaddr_un.
func assistantTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "asst-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}
