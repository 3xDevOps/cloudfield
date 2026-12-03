//go:build kvm

package home

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// restarting serves share on socket and starts a new service, with no kept
// results, each time one stops. Its fault stops the service after the next
// call cut matches has run, before the answer leaves, as a crash of the
// file service or of the unit serving a home from another machine does.
type restarting struct {
	t              *testing.T
	share, socket  string
	mu             sync.Mutex
	cut            func(method string, req any) bool
	restarts       int
	current        *grpc.Server
	stopped, ended chan struct{}
}

func (r *restarting) fault(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	r.mu.Lock()
	cut, g := r.cut, r.current
	if cut != nil && cut(filepath.Base(info.FullMethod), req) {
		r.cut = nil
	} else {
		cut = nil
	}
	r.mu.Unlock()
	reply, err := handler(ctx, req)
	if cut == nil {
		return reply, err
	}
	go g.Stop()
	<-ctx.Done()
	return nil, ctx.Err()
}

func (r *restarting) serve() {
	defer close(r.ended)
	for {
		if err := os.Remove(r.socket); err != nil && !errors.Is(err, os.ErrNotExist) {
			r.t.Error(err)
			return
		}
		l, err := net.Listen("unix", r.socket)
		if err != nil {
			r.t.Error(err)
			return
		}
		s := newServer(Config{Shares: []Share{{Source: r.share}}}, Reserve{MinFree: -1})
		g := newGRPC(s, newKept().intercept, r.fault)
		r.mu.Lock()
		r.current = g
		r.mu.Unlock()
		_ = g.Serve(l)
		s.close()
		select {
		case <-r.stopped:
			return
		default:
		}
		r.mu.Lock()
		r.restarts++
		r.mu.Unlock()
	}
}

// The spike's three replay cases (B6 replay gate) through a real mount,
// across a restart of the file service: each operation runs, the service
// stops before its answer leaves, and the guest's repeat reaches a new
// service that holds no result for it. Each fails with EIO and none runs
// twice. It needs no VM, only root for the FUSE mount, so it runs in make
// test-kvm.
func TestKVMRepeatAcrossARestartOfTheFileServiceRunsNothingTwice(t *testing.T) {
	dir := t.TempDir()
	share, mnt := filepath.Join(dir, "home"), filepath.Join(dir, "mnt")
	for _, d := range []string{share, mnt} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range map[string]string{"app": "first\n", "ra": "a\n"} {
		if err := os.WriteFile(filepath.Join(share, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := &restarting{t: t, share: share, socket: filepath.Join(dir, "home.sock"), stopped: make(chan struct{}), ended: make(chan struct{})}
	go r.serve()
	t.Cleanup(func() {
		close(r.stopped)
		r.mu.Lock()
		g := r.current
		r.mu.Unlock()
		g.Stop()
		<-r.ended
	})
	err := Mount(mnt, func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", r.socket)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Unmount(mnt, unix.MNT_DETACH) })

	for i, c := range []struct {
		name, script, saw string
		cut               func(method string, req any) bool
		files             map[string]string
	}{
		{
			"exclusive create", "set -C; echo one > excl", "cannot create excl: Input/output error",
			func(method string, req any) bool {
				o, ok := req.(*guestpb.HomeOpenRequest)
				return ok && o.GetPath() == "0/excl"
			},
			map[string]string{"excl": ""},
		},
		{
			"append", "echo second >> app", "echo: I/O error",
			func(method string, req any) bool {
				w, ok := req.(*guestpb.HomeWriteRequest)
				return ok && w.GetPath() == "0/app"
			},
			map[string]string{"app": "first\nsecond\n"},
		},
		{
			"rename", "mv ra rb", "mv: cannot move 'ra' to 'rb': Input/output error",
			func(method string, req any) bool { return method == "Rename" },
			map[string]string{"rb": "a\n"},
		},
	} {
		r.mu.Lock()
		r.cut = c.cut
		r.mu.Unlock()
		cmd := exec.Command("sh", "-c", c.script)
		cmd.Dir = filepath.Join(mnt, "0")
		out, err := cmd.CombinedOutput()
		t.Logf("%s across a restart: %v: %s", c.name, err, out)
		r.mu.Lock()
		restarts := r.restarts
		r.mu.Unlock()
		if restarts != i+1 {
			t.Fatalf("%s: %d restarts of the service, want %d", c.name, restarts, i+1)
		}
		if err == nil || !strings.Contains(string(out), c.saw) {
			t.Errorf("%s: the guest saw %v: %s; want %q", c.name, err, out, c.saw)
		}
		for name, want := range c.files {
			if got, readErr := os.ReadFile(filepath.Join(share, name)); readErr != nil || string(got) != want {
				t.Errorf("%s: %s = %q, %v; want %q, run once", c.name, name, got, readErr, want)
			}
		}
	}
	if _, err = os.Stat(filepath.Join(share, "ra")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("rename: ra is still there: %v", err)
	}
}
