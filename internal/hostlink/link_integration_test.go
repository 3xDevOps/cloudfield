//go:build integration

package hostlink_test

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/hostlink"
	"github.com/3xDevOps/cloudfield/internal/hostlink/linktest"
	"github.com/3xDevOps/cloudfield/internal/hostproto"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// serverBinary is cmd/aether-server, built once for every test here.
var serverBinary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "hostlink-it-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	serverBinary = filepath.Join(dir, "aether-server")
	build := exec.Command("go", "build", "-o", serverBinary, "../../cmd/aether-server")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build aether-server: %v\n%s", err, out)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// logBuffer collects a process's output for the test to wait on.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type proc struct {
	cmd *exec.Cmd
	out *logBuffer
}

func start(t *testing.T, args ...string) *proc {
	t.Helper()
	p := &proc{cmd: exec.Command(serverBinary, args...), out: &logBuffer{}}
	p.cmd.Stdout, p.cmd.Stderr = p.out, p.out
	if err := p.cmd.Start(); err != nil {
		t.Fatalf("start %v: %v", args, err)
	}
	t.Cleanup(func() {
		p.stop(syscall.SIGKILL)
		if t.Failed() {
			t.Logf("%v printed:\n%s", args, p.out.String())
		}
	})
	return p
}

func (p *proc) stop(sig syscall.Signal) {
	if p.cmd.ProcessState != nil {
		return
	}
	_ = p.cmd.Process.Signal(sig)
	_ = p.cmd.Wait()
}

// run runs the binary to its end with stdin and returns what it printed.
func run(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(serverBinary, args...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func eventually(t *testing.T, what string, within time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("after %s: %s", within, what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close() //nolint:errcheck // the port is handed on
	return ln.Addr().String()
}

type primary struct {
	t       *testing.T
	dataDir string
	config  string
	addr    string
	proc    *proc
}

func (p *primary) start() {
	p.t.Helper()
	p.proc = start(p.t, "serve", "--data-dir", p.dataDir, "--addr", p.addr, "--web-port", "0", "--config", p.config)
	eventually(p.t, "the primary listens on "+p.addr, 60*time.Second, func() bool {
		c, err := net.DialTimeout("tcp", p.addr, time.Second)
		if err == nil {
			_ = c.Close()
		}
		return err == nil
	})
}

func (p *primary) joinCode(address string) string {
	p.t.Helper()
	out, err := run(p.t, "", "host", "join-code", "--data-dir", p.dataDir, "--config", p.config, "--address", address)
	m := regexp.MustCompile(`join code: (\S+)`).FindStringSubmatch(out)
	if err != nil || m == nil {
		p.t.Fatalf("host join-code: %v\n%s", err, out)
	}
	return m[1]
}

// hostStatus runs `host status` and returns what it printed.
func hostStatus(t *testing.T, dataDir string) string {
	t.Helper()
	out, _ := run(t, "", "host", "status", "--data-dir", dataDir)
	return out
}

// A host joins a primary with a code, keeps its link through a cut, a
// slow network, its own restart and the primary's, and is refused once
// removed. Primary and host are two processes with two data directories;
// the link goes through a proxy. No Docker: the primary serves without it.
func TestHostJoinsAndKeepsItsLink(t *testing.T) {
	base := t.TempDir()
	config := filepath.Join(base, "server.conf")
	if err := os.WriteFile(config, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p := &primary{t: t, dataDir: filepath.Join(base, "primary"), config: config, addr: freePort(t)}
	p.start()
	proxy := linktest.New(t, p.addr)
	hostDir := filepath.Join(base, "host")
	join := func(code string) (string, error) {
		return run(t, code+"\n", "host", "join", proxy.Addr(), "--data-dir", hostDir, "--yes", "--no-service")
	}

	// Five wrong tries use the code up; the fifth says so.
	code := p.joinCode(proxy.Addr())
	serverID, _, _ := strings.Cut(code, "-")
	for i := range 4 {
		out, err := join(serverID + "-aaaaaaaaaaaaaaaa")
		if err == nil || !strings.Contains(out, "wrong join code") {
			t.Fatalf("wrong try %d: %v\n%s", i+1, err, out)
		}
	}
	for _, try := range []string{serverID + "-aaaaaaaaaaaaaaaa", code} {
		if out, err := join(try); err == nil || !strings.Contains(out, "this join code has no attempts left") {
			t.Fatalf("%s after four wrong tries: %v\n%s", try, err, out)
		}
	}

	// The fingerprint the host prints is the key the primary stored.
	out, err := join(p.joinCode(proxy.Addr()))
	if err != nil {
		t.Fatalf("join: %v\n%s", err, out)
	}
	printed := regexp.MustCompile(`this machine's key: (SHA256:\S+)`).FindStringSubmatch(out)
	db, err := store.OpenReadOnly(filepath.Join(p.dataDir, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	hosts, err := db.ListHosts(context.Background())
	_ = db.Close()
	if err != nil || len(hosts) != 1 {
		t.Fatalf("hosts on the primary = %v, %v", hosts, err)
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(hosts[0].PublicKey))
	if err != nil || printed == nil || printed[1] != ssh.FingerprintSHA256(key) {
		t.Fatalf("printed %v, the primary stored %s (%v)\n%s", printed, hosts[0].PublicKey, err, out)
	}
	link, err := hostlink.ReadLink(hostDir)
	if err != nil || link.HostID != string(hosts[0].ID) || link.ServerID != serverID {
		t.Fatalf("link.json = %+v, %v; want host %s of server %s", link, err, hosts[0].ID, serverID)
	}

	// Heartbeats and a report reach the primary.
	serve := func() *proc { return start(t, "host", "serve", "--data-dir", hostDir) }
	// connectedSince is true once host serve wrote a link that came up
	// after t0, so a status file an earlier link left does not count.
	connectedSince := func(t0 time.Time) func() bool {
		return func() bool {
			st, serr := hostlink.ReadStatus(hostDir)
			return serr == nil && st.State == hostlink.StateConnected && st.Since.After(t0)
		}
	}
	t0 := time.Now()
	host := serve()
	eventually(t, "the host links up", 30*time.Second, connectedSince(t0))
	if out := hostStatus(t, hostDir); !strings.HasPrefix(out, "link: connected") || !strings.Contains(out, "this machine: host "+string(hosts[0].ID)) {
		t.Fatalf("host status:\n%s", out)
	}
	eventually(t, "the primary logs the host's report", 30*time.Second, func() bool {
		return strings.Contains(p.proc.out.String(), "sshd: host reported")
	})
	// The join's own connection closed, and is not a lost link.
	if strings.Contains(p.proc.out.String(), "its link is unreachable") {
		t.Fatalf("the primary called the host unreachable when its join connection closed:\n%s", p.proc.out.String())
	}

	// A cut link comes back by itself; a slow one stays up.
	t0 = time.Now()
	proxy.Cut()
	eventually(t, "the host links up again after a cut", 30*time.Second, connectedSince(t0))
	proxy.SetDelay(100 * time.Millisecond)
	eventually(t, "the round trip shows the delay", 30*time.Second, func() bool {
		m := regexp.MustCompile(`round trip ([0-9.]+) ms`).FindStringSubmatch(hostStatus(t, hostDir))
		var ms float64
		if m != nil {
			_, _ = fmt.Sscan(m[1], &ms)
		}
		return ms >= 200
	})
	proxy.SetDelay(0)

	// A cut with no reset: the host calls the link unreachable 30 s after
	// the last answered heartbeat, give or take one heartbeat, and the
	// primary closes the silent control connection without waiting for TCP.
	cut := time.Now()
	proxy.SetDrop(true)
	var st hostlink.Status
	eventually(t, "the host calls a silent link unreachable", 45*time.Second, func() bool {
		var serr error
		st, serr = hostlink.ReadStatus(hostDir)
		return serr == nil && st.State == hostlink.StateUnreachable && st.Since.After(cut)
	})
	if after := st.Since.Sub(cut); after < hostproto.Grace-2*hostproto.HeartbeatInterval || after > hostproto.Grace+hostproto.HeartbeatInterval {
		t.Fatalf("unreachable %s after a silent cut (%q); want %s, give or take a heartbeat", after, st.Error, hostproto.Grace)
	}
	eventually(t, "the primary closes the silent control connection", 15*time.Second, func() bool {
		return strings.Contains(p.proc.out.String(), "closing a host's control connection that answered no heartbeat")
	})
	t0 = time.Now()
	proxy.SetDrop(false)
	eventually(t, "the host links up again after a silent cut", 45*time.Second, connectedSince(t0))

	// A killed host is unreachable on the primary.
	gone := strings.Count(p.proc.out.String(), "its link is unreachable")
	host.stop(syscall.SIGKILL)
	eventually(t, "the primary sees the host gone", 30*time.Second, func() bool {
		return strings.Count(p.proc.out.String(), "its link is unreachable") > gone
	})

	// The host reconnects by itself after the primary restarts.
	t0 = time.Now()
	serve()
	eventually(t, "the host links up after its restart", 30*time.Second, connectedSince(t0))
	p.proc.stop(syscall.SIGTERM)
	t0 = time.Now()
	p.start()
	eventually(t, "the host links up to the restarted primary", 60*time.Second, func() bool {
		return strings.Contains(p.proc.out.String(), "sshd: host connected") && connectedSince(t0)()
	})

	// A removed host is refused with the primary's words.
	rw, err := store.Open(filepath.Join(p.dataDir, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	err = rw.RemoveHost(context.Background(), hosts[0].ID, "", time.Now())
	_ = rw.Close()
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the host is told it was removed:\n"+hostStatus(t, hostDir), 30*time.Second, func() bool {
		return strings.Contains(hostStatus(t, hostDir), "link: refused since") &&
			strings.Contains(hostStatus(t, hostDir), "this machine is not a host of this server")
	})
}
