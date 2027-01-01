//go:build kvm

package home

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
)

// A signal to a thread blocked in a call the service already ran, such as
// the Go runtime's preemption signal, must not fail that call: mount(2) does
// not repeat on EINTR, and a repeated rename finds its source gone. It needs
// no VM, only root for the FUSE mount, so it runs in make test-kvm.
func TestKVMSignalDuringACallDoesNotFailIt(t *testing.T) {
	dir := t.TempDir()
	share, mnt := filepath.Join(dir, "home"), filepath.Join(dir, "mnt")
	for _, d := range []string{share, mnt} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"login.json", "state.json.tmp"} {
		if err := os.WriteFile(filepath.Join(share, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	slow, ran := make(chan string, 1), make(chan struct{}, 1)
	late := func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		reply, err := handler(ctx, req)
		select {
		case call := <-slow:
			if p, ok := req.(interface{ GetPath() string }); ok && filepath.Base(info.FullMethod)+" "+p.GetPath() == call {
				ran <- struct{}{}
				time.Sleep(300 * time.Millisecond)
			} else {
				slow <- call
			}
		default:
		}
		return reply, err
	}
	socket := filepath.Join(dir, "home.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	k := newKept()
	s := newServer(Config{Shares: []Share{{Source: share}}}, Reserve{MinFree: -1})
	t.Cleanup(s.close)
	g := newGRPC(s, k, k.intercept, late)
	go func() { _ = g.Serve(l) }()
	t.Cleanup(g.Stop)
	if err = Mount(mnt, func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}, nil, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Unmount(mnt, unix.MNT_DETACH) })
	if _, err = os.Stat(filepath.Join(mnt, "0")); err != nil {
		t.Fatal(err)
	}

	// interrupted runs f on a thread of its own, holds the service's answer
	// to call ("<method> <path>"), and signals the thread once the service
	// ran it.
	interrupted := func(call string, f func() error) error {
		slow <- call
		tid, done := make(chan int), make(chan error, 1)
		go func() {
			runtime.LockOSThread()
			tid <- unix.Gettid()
			done <- f()
		}()
		thread := <-tid
		select {
		case <-ran:
		case e := <-done:
			t.Fatalf("%s ended before the service ran it: %v", call, e)
		}
		if e := unix.Tgkill(os.Getpid(), thread, unix.SIGURG); e != nil {
			t.Fatal(e)
		}
		return <-done
	}

	target := filepath.Join(dir, "target")
	if err = os.WriteFile(target, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = interrupted("Lookup 0/login.json", func() error {
		return unix.Mount(filepath.Join(mnt, "0", "login.json"), target, "", unix.MS_BIND, "")
	}); err != nil {
		t.Errorf("mount home file at target: %v", err)
	} else {
		_ = unix.Unmount(target, unix.MNT_DETACH)
	}

	if err = interrupted("Rename 0/state.json.tmp", func() error {
		return os.Rename(filepath.Join(mnt, "0", "state.json.tmp"), filepath.Join(mnt, "0", "state.json"))
	}); err != nil {
		t.Errorf("replace the file: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(share, "state.json")); err != nil || string(got) != "state.json.tmp" {
		t.Errorf("state.json = %q, %v; want the renamed file", got, err)
	}
}
