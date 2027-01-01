//go:build kvm

package helper

import (
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
)

// slowConn hands over every byte it receives 100 ms after it came, as a home
// served from another machine does.
type slowConn struct {
	net.Conn
	chunks <-chan chunk
	rest   []byte
}

type chunk struct {
	data []byte
	at   time.Time
	err  error
}

func newSlowConn(c net.Conn) *slowConn {
	chunks := make(chan chunk, 1024)
	go func() {
		defer close(chunks)
		for {
			b := make([]byte, 64<<10)
			n, err := c.Read(b)
			chunks <- chunk{data: b[:n], at: time.Now(), err: err}
			if err != nil {
				return
			}
		}
	}()
	return &slowConn{Conn: c, chunks: chunks}
}

func (c *slowConn) Read(b []byte) (int, error) {
	if len(c.rest) == 0 {
		next, ok := <-c.chunks
		if !ok {
			return 0, io.EOF
		}
		time.Sleep(time.Until(next.at.Add(100 * time.Millisecond)))
		if len(next.data) == 0 {
			return 0, next.err
		}
		c.rest = next.data
	}
	n := copy(b, c.rest)
	c.rest = c.rest[n:]
	return n, nil
}

// A program installed in the home starts though each of its file service
// calls takes 100 ms: the Go runtime's preemption signal must not interrupt
// every try of the start trampoline's execve. It needs no VM, only root for
// the FUSE mount, so it runs in make test-kvm, after TestKVMHelper: the
// reaper startHelper starts would take that test's waits.
func TestKVMStartExecsAProgramFromASlowHome(t *testing.T) {
	// Both the home and helper socket paths must fit in a Unix address.
	t.Setenv("TMPDIR", "/tmp")
	t.Setenv("GOTMPDIR", "/tmp")
	dir := t.TempDir()
	share, mnt, socket := filepath.Join(dir, "home"), filepath.Join(dir, "mnt"), filepath.Join(dir, "home.sock")
	for _, d := range []string{share, mnt} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	program, err := exec.LookPath("true")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(share, "true"), data, 0o755); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		_ = home.Serve(l, home.Config{Shares: []home.Share{{Source: share}}}, home.Reserve{MinFree: -1}, "")
	}()
	err = home.Mount(mnt, func(ctx context.Context) (net.Conn, error) {
		c, dialErr := (&net.Dialer{}).DialContext(ctx, "unix", socket)
		if dialErr != nil {
			return nil, dialErr
		}
		return newSlowConn(c), nil
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Unmount(mnt, unix.MNT_DETACH) })

	_, client := startHelper(t)
	ctx := testContext(t)
	start := time.Now()
	p, err := client.Spawn(ctx, guest.ProcessSpec{
		ID: commandID(t, "home"), User: "0:0", Argv: []string{filepath.Join(mnt, "0", "true")}, Dir: filepath.Join(mnt, "0"),
	})
	if err != nil {
		t.Fatalf("start a program in the home: %v", err)
	}
	a := p.Attach(true)
	_, _ = io.Copy(io.Discard, a.Stdout())
	_ = a.Close()
	if code, err := p.Wait(ctx); err != nil || code != 0 {
		t.Fatalf("the program ended %d, %v", code, err)
	}
	t.Logf("started and ended in %s", time.Since(start))
}
