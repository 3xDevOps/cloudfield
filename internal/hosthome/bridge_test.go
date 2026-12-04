package hosthome

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/guest/home"
)

// fakeDialer stands in for the tunnel: DialGuest hands the bridge one end
// of a pipe and keeps the other, so a test drives the VM side by hand.
type fakeDialer struct {
	mu   sync.Mutex
	ours map[string]net.Conn
	err  error
}

func (d *fakeDialer) DialGuest(_ context.Context, run string, port uint32) (net.Conn, error) {
	if d.err != nil {
		return nil, d.err
	}
	if port != home.Port {
		return nil, errors.New("hosthome: bridge dialed a port other than the home port")
	}
	ours, theirs := net.Pipe()
	d.mu.Lock()
	if d.ours == nil {
		d.ours = map[string]net.Conn{}
	}
	d.ours[run] = ours
	d.mu.Unlock()
	return theirs, nil
}

func (d *fakeDialer) guest(run string) net.Conn {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.ours[run]
}

// serveSocket pre-creates runID's home socket and accepts every bridge
// dial of it, so a Start opens the bridge against a live listener the way
// the home unit's socket would answer.
func serveSocket(t *testing.T, dataDir, runID string) (<-chan net.Conn, func()) {
	t.Helper()
	if err := os.MkdirAll(dir(dataDir, runID), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", Socket(dataDir, runID))
	if err != nil {
		t.Fatal(err)
	}
	conns := make(chan net.Conn, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			conns <- c
		}
	}()
	return conns, func() { _ = ln.Close() }
}

func startBridged(t *testing.T, dataDir string, d *fakeDialer) *Manager {
	t.Helper()
	m := New(dataDir, "/usr/local/bin/aether-server", &fakeUnits{}, 0, d)
	if err := m.Start(t.Context(), bridgeRun, home.Config{Shares: []home.Share{{Source: "/srv/homes/m1"}}}); err != nil {
		t.Fatal(err)
	}
	return m
}

const bridgeRun = "run-7k2m9q4xbd"

func mustReadFull(t *testing.T, r io.Reader, n int) string {
	t.Helper()
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		t.Fatalf("read: %v", err)
	}
	return string(buf)
}

func TestBridgeSplicesHomeBytesBothWays(t *testing.T) {
	data := t.TempDir()
	conns, stop := serveSocket(t, data, bridgeRun)
	defer stop()
	dialer := &fakeDialer{}
	m := startBridged(t, data, dialer)

	guest := dialer.guest(bridgeRun)
	svc := <-conns

	if _, err := guest.Write([]byte("req")); err != nil {
		t.Fatal(err)
	}
	if got := mustReadFull(t, svc, 3); got != "req" {
		t.Errorf("home service read %q; want the request up the link", got)
	}
	if _, err := svc.Write([]byte("bytes")); err != nil {
		t.Fatal(err)
	}
	if got := mustReadFull(t, guest, 5); got != "bytes" {
		t.Errorf("VM read %q; want the file bytes down the link", got)
	}
	if err := m.Stop(t.Context(), bridgeRun); err != nil {
		t.Fatal(err)
	}
}

// A dropped link (the guest stream closing) half-closes the splice toward
// the home service, and Stop then tears the bridge down without hanging.
func TestBridgeLinkDropClosesCleanly(t *testing.T) {
	data := t.TempDir()
	conns, stop := serveSocket(t, data, bridgeRun)
	defer stop()
	dialer := &fakeDialer{}
	m := startBridged(t, data, dialer)
	svc := <-conns

	_ = dialer.guest(bridgeRun).Close()
	if _, err := io.ReadAll(svc); err != nil {
		t.Fatalf("the home service saw %v, not the clean half-close of a dropped link", err)
	}
	_ = svc.Close()

	done := make(chan error, 1)
	go func() { done <- m.Stop(t.Context(), bridgeRun) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Stop hung on a dropped link")
	}
	m.mu.Lock()
	n := len(m.bridges)
	m.mu.Unlock()
	if n != 0 {
		t.Errorf("%d bridges left after Stop", n)
	}
}

func TestStartStopBridgeIdempotentNoLeak(t *testing.T) {
	data := t.TempDir()
	conns, stop := serveSocket(t, data, bridgeRun)
	defer stop()
	dialer := &fakeDialer{}
	// Count after the socket's accept loop is running, so only the
	// bridge's own goroutines are left to settle after Stop.
	base := runtime.NumGoroutine()
	m := startBridged(t, data, dialer)
	first := dialer.guest(bridgeRun)
	<-conns

	// A second Start replaces the bridge: the first stream is closed and
	// exactly one bridge remains.
	if err := m.Start(t.Context(), bridgeRun, home.Config{Shares: []home.Share{{Source: "/srv/homes/m1"}}}); err != nil {
		t.Fatal(err)
	}
	<-conns
	if _, err := io.ReadAll(first); err != nil {
		t.Errorf("the replaced bridge's stream is still open: %v", err)
	}
	m.mu.Lock()
	n := len(m.bridges)
	m.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d bridges after a second Start; want 1", n)
	}

	if err := m.Stop(t.Context(), bridgeRun); err != nil {
		t.Fatal(err)
	}
	// Stop again is a no-op for the bridge and must not fail.
	if err := m.Stop(t.Context(), bridgeRun); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
	m.mu.Lock()
	n = len(m.bridges)
	m.mu.Unlock()
	if n != 0 {
		t.Errorf("%d bridges after Stop", n)
	}
	for i := 0; i < 100; i++ {
		if runtime.NumGoroutine() <= base {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("goroutines did not settle: %d, started at %d", runtime.NumGoroutine(), base)
}
