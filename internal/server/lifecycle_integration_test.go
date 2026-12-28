//go:build integration

package server

import (
	"context"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// lifecycleChild is the installed server binary serving one data directory
// with a lifecycle socket.
type lifecycleChild struct {
	*lifecycleServer
	cmd    *exec.Cmd
	exited chan error
}

// startLifecycleChild serves dataDir on addr and waits for the socket to
// report the server ready.
func startLifecycleChild(t *testing.T, bin, dataDir, addr string, sleepAfter time.Duration) *lifecycleChild {
	t.Helper()
	sock := filepath.Join(filepath.Dir(dataDir), "lifecycle.sock")
	// An empty options file keeps a host's own options out.
	conf := filepath.Join(filepath.Dir(dataDir), "server.conf")
	if err := os.WriteFile(conf, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "serve", "--config", conf, "--data-dir", dataDir, "--addr", addr,
		"--tailnet-sign-in=false", "--lifecycle-socket", sock, "--controller-sleep-after", sleepAfter.String())
	cmd.Env = append(os.Environ(), selfupdate.OptOutEnv+"=1")
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the server: %v", err)
	}
	c := &lifecycleChild{cmd: cmd, exited: make(chan error, 1), lifecycleServer: &lifecycleServer{
		client: &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		}}},
	}}
	go func() { c.exited <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		select {
		case <-c.exited:
		case <-time.After(30 * time.Second):
			t.Error("the server process did not end")
		}
	})
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(100 * time.Millisecond) {
		resp, err := c.client.Get("http://lifecycle/v1/ready")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return c
			}
		}
		select {
		case werr := <-c.exited:
			c.exited <- werr
			t.Fatalf("the server ended before it was ready: %v", werr)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server was not ready within 2m: %v", err)
		}
	}
}

// The installed server, asked through its lifecycle socket, refuses to
// stop while a member's SSH connection is open, stops by itself with exit
// status 0 once it has been quiet, and starts again as the same server
// with the quiet clock of that sleep.
func TestLifecycleSocketStopsAndResumesTheServerBinary(t *testing.T) {
	requireDockerDaemon(t)
	bin := buildServerBinary(t)
	dataDir := filepath.Join(shortTempDir(t), "data")
	addr := reserveAddr(t)
	_, signer := writeClientKey(t)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := storetest.Open(StorePath(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	member := &domain.Member{DisplayName: "Ada", Color: "#e6194b", Role: domain.RoleSuperAdmin}
	if err = storetest.GitHubMember(t.Context(), db, member, signer.PublicKey()); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	const sleepAfter = 2 * time.Second
	c := startLifecycleChild(t, bin, dataDir, addr, sleepAfter)
	first := c.idle(t)
	if !first.Ready || first.ServerID == "" || first.SleepAfterSeconds != 2 || first.DurableMark == "" {
		t.Fatalf("the first status: %+v", first)
	}

	client, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            "cloudfield",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         10 * time.Second,
	})
	if err != nil {
		t.Fatalf("a member's SSH connection: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	time.Sleep(sleepAfter + time.Second)
	held := c.idle(t)
	if held.Idle || held.Sleepable || !held.ActiveSinceStart || !strings.Contains(strings.Join(held.Busy, "; "), "client connection") {
		t.Fatalf("with an SSH connection open: %+v", held)
	}
	if status, out := c.sleep(t); status != http.StatusConflict || out.Sleeping || !strings.Contains(strings.Join(out.Busy, "; "), "client connection") {
		t.Fatalf("a sleep with an SSH connection open: %d %+v", status, out)
	}
	if err = client.Close(); err != nil {
		t.Fatal(err)
	}

	if got := c.quiet(t); got.ServerID != first.ServerID || got.QuietSeconds < 2 {
		t.Fatalf("after the quiet period: %+v", got)
	}
	status, out := c.sleep(t)
	if status != http.StatusOK || !out.Sleeping || out.DurableMark == "" {
		t.Fatalf("a sleep of a quiet server: %d %+v", status, out)
	}
	select {
	case werr := <-c.exited:
		c.exited <- werr
		if werr != nil {
			t.Fatalf("the server ended with %v, want exit status 0", werr)
		}
	case <-time.After(time.Minute):
		t.Fatal("the server did not exit after it agreed to sleep")
	}
	if st, serr := os.Stat(StorePath(dataDir) + "-wal"); serr == nil && st.Size() != 0 {
		t.Fatalf("the write-ahead log holds %d bytes after the stop", st.Size())
	}
	if _, serr := os.Stat(filepath.Join(dataDir, sleepClockFile)); serr != nil {
		t.Fatalf("the stored quiet clock after the sleep: %v", serr)
	}

	c = startLifecycleChild(t, bin, dataDir, addr, time.Hour)
	again := c.idle(t)
	if again.ServerID != first.ServerID || again.ActiveSinceStart || again.QuietSeconds < 2 || again.Sleepable {
		t.Fatalf("the start after the sleep, an hour's quiet asked: %+v, want server %s", again, first.ServerID)
	}
	if status, out = c.sleep(t); status != http.StatusConflict || len(out.Busy) != 1 || !strings.HasPrefix(out.Busy[0], "quiet for ") {
		t.Fatalf("a sleep before the quiet period is over: %d %+v", status, out)
	}
}
