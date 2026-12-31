//go:build linux

package connection

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var stdioID = "sha256:" + strings.Repeat("1", 64)

type stdioFake struct {
	starter   func(net.Conn)
	starts    atomic.Int32
	startErr  error
	cleanup   error
	closeWait <-chan struct{}
}

func (*stdioFake) CheckConnectionImage(_ context.Context, id string) error {
	if id != stdioID {
		return errors.New("local image required")
	}
	return nil
}

type fakeStream struct {
	net.Conn
	cleanup   error
	closeWait <-chan struct{}
}

func (f fakeStream) Close() error {
	if f.closeWait != nil {
		<-f.closeWait
	}
	return errors.Join(f.Conn.Close(), f.cleanup)
}

func (f *stdioFake) StartConnection(_ context.Context, owner, id string) (io.ReadWriteCloser, error, error) {
	if owner == "" || id != stdioID {
		return nil, errors.New("identity"), nil
	}
	f.starts.Add(1)
	if f.startErr != nil {
		return nil, f.startErr, nil
	}
	a, b := net.Pipe()
	go func() {
		defer func() { _ = b.Close() }()
		f.starter(b)
	}()
	return fakeStream{a, f.cleanup, f.closeWait}, nil, nil
}

func stdioFixture(t *testing.T, f *stdioFake) (*Stdio, string) {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "connection-images")
	if err := os.WriteFile(file, []byte(stdioID+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s := NewStdio(nil, dir)
	s.docker = f
	return s, file
}

func stdioAllowed(context.Context) error { return nil }

func wantStdioError(t *testing.T, err error, code string) StdioError {
	t.Helper()
	var e *StdioError
	if !errors.As(err, &e) || e.Code != code || e.Action == "" || e.Error() == "" {
		t.Fatalf("want %s action, got %v", code, err)
	}
	return *e
}

func TestConnectionSignInReportsImageApproval(t *testing.T) {
	f := &stdioFake{startErr: errors.New("unexpected start")}
	images, file := stdioFixture(t, f)
	db := fakeStore("none")
	c := db.configs["one"]
	c.Transport, c.Endpoint, c.RunnerRef = "stdio", "", stdioID
	db.configs[c.ID] = c
	s, err := OpenSignIns(t.Context(), t.TempDir(), db, func(ctx context.Context, member domain.MemberID, c domain.Connection, check func(context.Context) error, _ mcp.Transport) ([]Tool, error) {
		op, cleanup := images.Run(ctx, member, c.RunnerRef, check, func(context.Context, mcp.Transport) error { return nil })
		return nil, errors.Join(op, cleanup)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err = os.Remove(file); err != nil {
		t.Fatal(err)
	}
	_, err = s.Handle(t.Context(), Person{Member: "member", Device: "laptop"}, protocol.MethodConnectionSignInStart, protocol.ConnectionSignInParams{ConnectionID: c.ID, Generation: c.Generation}, stdioAllowed)
	report := wantStdioError(t, err, "stdio_approval")
	if report.Error() != "The server operator must approve this image." || f.starts.Load() != 0 {
		t.Fatal(report.Error(), f.starts.Load())
	}
}

func TestConnectionImageRequiresOperatorAndSuperAdmin(t *testing.T) {
	f := &stdioFake{starter: func(c net.Conn) { _, _ = io.Copy(io.Discard, c) }}
	s, file := stdioFixture(t, f)
	ctx := t.Context()
	for _, actor := range []*domain.Member{nil, {ID: "a", Role: domain.RoleAdmin}, {ID: "a", Role: domain.RoleSuperAdmin, Pending: true}} {
		if ids, err := s.Images(ctx, actor); err == nil || len(ids) != 0 {
			t.Fatal("picker requires super admin")
		}
		if err := s.CheckImage(ctx, actor, stdioID); err == nil {
			t.Fatal("selection requires super admin")
		}
	}
	admin := &domain.Member{ID: "a", Role: domain.RoleSuperAdmin}
	if ids, err := s.Images(ctx, admin); err != nil || !slices.Equal(ids, []string{stdioID}) {
		t.Fatalf("picker %v: %v", ids, err)
	}
	if err := s.CheckImage(ctx, admin, stdioID); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"", "mcp:latest", stdioID[:20], stdioID + " extra", "sha256:" + strings.Repeat("F", 64), "sha256:" + strings.Repeat("2", 64)} {
		if err := os.WriteFile(file, []byte(value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := s.CheckImage(ctx, admin, value); err == nil {
			t.Errorf("admitted %q", value)
		}
	}
	if err := os.WriteFile(file, []byte(stdioID), 0600); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		if err := os.Chown(file, 65534, 65534); err != nil {
			t.Fatal(err)
		}
		wantStdioError(t, s.CheckImage(ctx, admin, stdioID), "stdio_approval")
		if err := os.Chown(file, 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	wantStdioError(t, s.CheckImage(ctx, admin, stdioID), "stdio_approval")
	if err := os.Chmod(file, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(file, file+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file+".real", file); err != nil {
		t.Fatal(err)
	}
	wantStdioError(t, s.CheckImage(ctx, admin, stdioID), "stdio_approval")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	admissionErr, _ := s.Run(ctx, "member", stdioID, stdioAllowed, nil)
	wantStdioError(t, admissionErr, "stdio_approval")
	if f.starts.Load() != 0 {
		t.Fatal("started after revocation")
	}
	if err := syscall.Mkfifo(file, 0600); err != nil {
		t.Fatal(err)
	}
	wantStdioError(t, s.CheckImage(ctx, admin, stdioID), "stdio_approval")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(file+".real", file); err != nil {
		t.Fatal(err)
	}
	dispatchErr, _ := s.Run(ctx, "member", stdioID, stdioAllowed, func(ctx context.Context, tr mcp.Transport) error {
		conn, err := tr.Connect(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = conn.Close() }()
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		return conn.Write(ctx, &jsonrpc.Request{Method: "tools/call"})
	})
	if wantStdioError(t, dispatchErr, "stdio_approval").Dispatched {
		t.Fatal("dispatched after revocation")
	}
}

func TestConnectionStdioFrames(t *testing.T) {
	if _, err := io.ReadAll(newStdioReader(strings.NewReader("[\n1]\n"))); err == nil {
		t.Fatal("each frame must contain a complete message")
	}
	frame := strings.Repeat(" ", (1<<20)-3) + "{}\n"
	for _, tc := range []struct {
		input   string
		n       int
		limited bool
	}{
		{strings.Repeat(frame, 8), 8 << 20, false},
		{strings.Repeat(frame, 8) + "x\n", 8 << 20, true},
		{strings.Repeat(" ", (1<<20)-2) + "{}\n", (1 << 20) + 1, false},
		{strings.Repeat("a", (1<<20)+1), 0, true},
		{"{} \n" + strings.Repeat("b", (1<<20)+1) + "\n", 4, true},
	} {
		got, err := io.ReadAll(newStdioReader(strings.NewReader(tc.input)))
		if tc.limited {
			wantStdioError(t, err, "stdio_limit")
		} else if err != nil {
			t.Fatal(err)
		}
		if len(got) != tc.n || !bytes.Equal(got, []byte(tc.input[:tc.n])) {
			t.Fatalf("read %d, want %d", len(got), tc.n)
		}
	}
}

func TestConnectionStdioCapacityAndShutdown(t *testing.T) {
	s, _ := stdioFixture(t, &stdioFake{starter: func(c net.Conn) { _, _ = io.Copy(io.Discard, c) }})
	ready := make(chan struct{})
	done := make(chan error, 4)
	for _, id := range []domain.MemberID{"one", "two", "three", "four"} {
		go func() {
			err, cleanup := s.Run(t.Context(), id, stdioID, stdioAllowed, func(ctx context.Context, tr mcp.Transport) error {
				ready <- struct{}{}
				<-ctx.Done()
				return ctx.Err()
			})
			done <- errors.Join(err, cleanup)
		}()
		select {
		case <-ready:
		case err := <-done:
			t.Fatal(err)
		case <-time.After(time.Second):
			t.Fatal("admission")
		}
		if id == "one" {
			err, _ := s.Run(t.Context(), id, stdioID, stdioAllowed, nil)
			wantStdioError(t, err, "stdio_capacity")
		}
	}
	capacityErr, _ := s.Run(t.Context(), "five", stdioID, stdioAllowed, nil)
	wantStdioError(t, capacityErr, "stdio_capacity")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("shutdown: %v", err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	closedErr, _ := s.Run(t.Context(), "one", stdioID, stdioAllowed, nil)
	wantStdioError(t, closedErr, "stdio_access")
}

func TestConnectionStdioActionErrors(t *testing.T) {
	err, _ := NewStdio(nil, t.TempDir()).Run(t.Context(), "a", stdioID, stdioAllowed, nil)
	wantStdioError(t, err, "stdio_docker")
	for _, tc := range []struct {
		code  string
		serve func(net.Conn)
	}{
		{"stdio_exit", func(net.Conn) {}},
		{"stdio_timeout", func(c net.Conn) { _, _ = io.Copy(io.Discard, c) }},
		{"stdio_limit", func(c net.Conn) {
			_, _ = io.WriteString(c, strings.Repeat("x", 1<<20+1))
			_, _ = io.Copy(io.Discard, c)
		}},
	} {
		t.Run(tc.code, func(t *testing.T) {
			s, _ := stdioFixture(t, &stdioFake{starter: tc.serve})
			limit := 2 * time.Second
			if tc.code == "stdio_timeout" {
				limit = 100 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			err, cleanup := s.Run(ctx, "a", stdioID, stdioAllowed, func(ctx context.Context, tr mcp.Transport) error {
				c, err := tr.Connect(ctx)
				if err != nil {
					return err
				}
				defer func() { _ = c.Close() }()
				_, err = c.Read(ctx)
				return err
			})
			wantStdioError(t, err, tc.code)
			if cleanup != nil {
				t.Fatal(cleanup)
			}
		})
	}
}

func TestConnectionStdioLostWrite(t *testing.T) {
	var calls atomic.Int32
	cleanupErr := errors.New("cleanup")
	f := &stdioFake{cleanup: cleanupErr, starter: func(c net.Conn) {
		line, _ := bufio.NewReader(c).ReadString('\n')
		if strings.Contains(line, "tools/call") {
			calls.Add(1)
		}
	}}
	s, _ := stdioFixture(t, f)
	s.sweep = func(context.Context, string) error { return nil }
	for _, revoke := range []bool{true, false} {
		current := true
		check := func(context.Context) error {
			if !current {
				return fmt.Errorf("generation changed")
			}
			return nil
		}
		err, cleanup := s.Run(t.Context(), "one", stdioID, check, func(ctx context.Context, tr mcp.Transport) error {
			c, err := tr.Connect(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = c.Close() }()
			current = !revoke
			if err = c.Write(ctx, &jsonrpc.Request{Method: "tools/call"}); err != nil {
				return err
			}
			_, err = c.Read(ctx)
			return err
		})
		if !errors.Is(cleanup, cleanupErr) {
			t.Fatalf("cleanup: %v", cleanup)
		}
		if sweepErr := s.Sweep(t.Context()); sweepErr != nil {
			t.Fatal(sweepErr)
		}
		if revoke {
			if wantStdioError(t, err, "stdio_access").Dispatched {
				t.Fatal("sent after generation changed")
			}
		} else if !wantStdioError(t, err, "stdio_exit").Dispatched || calls.Load() != 1 {
			t.Fatalf("calls %d", calls.Load())
		}
	}
	err, cleanup := s.Run(t.Context(), "one", stdioID, stdioAllowed, func(context.Context, mcp.Transport) error { return nil })
	if err != nil || !errors.Is(cleanup, cleanupErr) {
		t.Fatalf("recorded write %v cleanup %v", err, cleanup)
	}
}

func TestConnectionStdioFailedRemovalRetainsCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		removeErr := errors.New("removal pending")
		f := &stdioFake{starter: func(net.Conn) {}, cleanup: removeErr}
		s, _ := stdioFixture(t, f)
		live := map[domain.MemberID]bool{}
		sweeps := 0
		s.sweep = func(ctx context.Context, owner string) error {
			sweeps++
			if sweeps == 1 {
				return removeErr
			}
			clear(live)
			return nil
		}
		run := func(id domain.MemberID) (error, error) {
			return s.Run(t.Context(), id, stdioID, stdioAllowed, func(context.Context, mcp.Transport) error {
				live[id] = true
				return nil
			})
		}
		for _, id := range []domain.MemberID{"a", "b", "c", "d"} {
			if err, cleanup := run(id); err != nil || !errors.Is(cleanup, removeErr) {
				t.Fatalf("operation %v, cleanup %v", err, cleanup)
			}
			if id == "a" {
				err, _ := run(id)
				wantStdioError(t, err, "stdio_capacity")
				synctest.Wait()
			}
		}
		if len(live) != 4 || f.starts.Load() != 4 {
			t.Fatal("expected four reserved slots")
		}
		err, _ := run("e")
		wantStdioError(t, err, "stdio_capacity")
		synctest.Wait()
		if len(live) != 0 || sweeps != 2 || f.starts.Load() != 4 {
			t.Fatal("expected verified removal before admission")
		}
		f.cleanup = nil
		if err, cleanup := run("a"); err != nil || cleanup != nil {
			t.Fatalf("after removal: %v, %v", err, cleanup)
		}
	})
}

func TestConnectionStdioSweepExcludesOperations(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &stdioFake{starter: func(net.Conn) {}}
		s, _ := stdioFixture(t, f)
		release := make(chan struct{})
		sweeps := 0
		s.sweep = func(ctx context.Context, owner string) error {
			sweeps++
			if sweeps == 1 {
				return errors.New("engine unavailable")
			}
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if s.Sweep(t.Context()) == nil {
			t.Fatal("expected startup cleanup error")
		}
		use := func(context.Context, mcp.Transport) error { return nil }
		before := time.Now()
		for _, id := range []domain.MemberID{"a", "b"} {
			err, _ := s.Run(t.Context(), id, stdioID, stdioAllowed, use)
			wantStdioError(t, err, "stdio_capacity")
		}
		synctest.Wait()
		if sweeps != 2 || f.starts.Load() != 0 || time.Since(before) != 0 {
			t.Fatal("expected immediate refusal during one idle sweep")
		}
		close(release)
		synctest.Wait()
		err, cleanup := s.Run(t.Context(), "a", stdioID, stdioAllowed, func(ctx context.Context, tr mcp.Transport) error {
			wantStdioError(t, s.Sweep(ctx), "stdio_capacity")
			return nil
		})
		if err != nil || cleanup != nil || f.starts.Load() != 1 || sweeps != 2 {
			t.Fatalf("admission %v cleanup %v sweeps %d", err, cleanup, sweeps)
		}
	})
}

func TestConnectionStdioUsesEmbeddedDocker(t *testing.T) {
	rt := &vm.Runtime{Docker: new(runtime.Docker)}
	s := NewStdio(rt, t.TempDir())
	if s.docker != rt || s.sweep == nil {
		t.Fatal("embedded Docker must support operations and cleanup")
	}
}

func TestConnectionStdioWithVMRuntime(t *testing.T) {
	_, file := stdioFixture(t, nil)
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(t.TempDir(), "engine.sock"))
	t.Setenv("DOCKER_CERT_PATH", "")
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_API_VERSION", "1.52")
	d, err := runtime.NewDocker()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	admin := &domain.Member{ID: "admin", Role: domain.RoleSuperAdmin}
	for _, rt := range []runtime.Runtime{d, &vm.Runtime{Docker: d}} {
		s := NewStdio(rt, filepath.Dir(file))
		_, list := s.Images(t.Context(), admin)
		check := s.CheckImage(t.Context(), admin, stdioID)
		call, _ := s.Run(t.Context(), admin.ID, stdioID, stdioAllowed, nil)
		for _, err := range []error{list, check, call} {
			if !errors.Is(err, runtime.ErrConnectionDocker) {
				t.Fatalf("%T: expected local engine check, got %v", rt, err)
			}
		}
	}
}

func TestConnectionStdioExpiredAdmissionWithContextAwareCheck(t *testing.T) {
	f := new(stdioFake)
	s, _ := stdioFixture(t, f)
	check := func(ctx context.Context) error { return ctx.Err() }
	expired, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	err, _ := s.Run(expired, "a", stdioID, check, nil)
	e := wantStdioError(t, err, "stdio_timeout")
	if e.Dispatched || e.Action != "Review call" || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("expected timeout before dispatch")
	}
	reason := errors.New("revoked")
	ctx, revoke := context.WithCancelCause(t.Context())
	defer revoke(nil)
	err, _ = s.Run(ctx, "a", stdioID, func(ctx context.Context) error {
		revoke(reason)
		return ctx.Err()
	}, nil)
	if wantStdioError(t, err, "stdio_access").Dispatched || !errors.Is(err, reason) || f.starts.Load() != 0 {
		t.Fatal("expected cancellation cause before startup")
	}
}

func TestConnectionStdioSlowCleanupPreservesLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		removeErr := errors.New("cleanup")
		s, _ := stdioFixture(t, &stdioFake{cleanup: removeErr, closeWait: ctx.Done(), starter: func(c net.Conn) {
			_, _ = bufio.NewReader(c).ReadBytes('\n')
			_, _ = io.WriteString(c, strings.Repeat("x", stdioFrame+1))
		}})
		err, cleanup := s.Run(ctx, "a", stdioID, stdioAllowed, func(ctx context.Context, tr mcp.Transport) error {
			c, err := tr.Connect(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = c.Close() }()
			if err = c.Write(ctx, &jsonrpc.Request{Method: "tools/call"}); err != nil {
				return err
			}
			_, err = c.Read(ctx)
			return err
		})
		if !wantStdioError(t, err, "stdio_limit").Dispatched || !errors.Is(cleanup, removeErr) || ctx.Err() == nil {
			t.Fatalf("operation %v cleanup %v", err, cleanup)
		}
	})
}

func TestConnectionStdioWriteDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		release := make(chan struct{})
		defer close(release)
		s, _ := stdioFixture(t, &stdioFake{starter: func(net.Conn) { <-release }})
		err, cleanup := s.Run(ctx, "a", stdioID, stdioAllowed, func(ctx context.Context, tr mcp.Transport) error {
			c, err := tr.Connect(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = c.Close() }()
			return c.Write(ctx, &jsonrpc.Request{Method: "tools/call"})
		})
		if wantStdioError(t, err, "stdio_timeout").Dispatched || cleanup != nil {
			t.Fatalf("write %v cleanup %v", err, cleanup)
		}
	})
}

func TestConnectionStdioEachOperationIsolated(t *testing.T) {
	f := &stdioFake{starter: func(c net.Conn) {
		line, err := bufio.NewReader(c).ReadBytes('\n')
		if err == nil {
			_, _ = c.Write(line)
		}
		_, _ = io.Copy(io.Discard, c)
	}}
	s, _ := stdioFixture(t, f)
	for _, op := range []struct {
		member     domain.MemberID
		connection string
		generation int
	}{{"a", "first", 1}, {"b", "first", 1}, {"a", "second", 1}, {"a", "first", 2}} {
		method := fmt.Sprintf("%s/%s/%d", op.member, op.connection, op.generation)
		checks := 0
		err, cleanup := s.Run(t.Context(), op.member, stdioID, func(ctx context.Context) error {
			checks++
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 30*time.Second {
				t.Fatal("operation deadline")
			}
			return nil
		}, func(ctx context.Context, tr mcp.Transport) error {
			c, err := tr.Connect(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = c.Close() }()
			if err = c.Write(ctx, &jsonrpc.Request{Method: method}); err != nil {
				return err
			}
			msg, err := c.Read(ctx)
			if err != nil {
				return err
			}
			if msg.(*jsonrpc.Request).Method != method {
				t.Fatalf("reply for %s: %v", method, msg)
			}
			return nil
		})
		if err != nil || cleanup != nil || checks != 2 {
			t.Fatalf("operation %s, checks %d: %v, cleanup %v", method, checks, err, cleanup)
		}
	}
	if f.starts.Load() != 4 {
		t.Fatalf("starts %d", f.starts.Load())
	}
}

func TestConnectionStdioRevocation(t *testing.T) {
	for _, event := range []string{"disabled", "signed out"} {
		t.Run(event, func(t *testing.T) {
			closed := make(chan struct{})
			s, _ := stdioFixture(t, &stdioFake{starter: func(c net.Conn) {
				_, _ = io.Copy(io.Discard, c)
				close(closed)
			}})
			reason := errors.New(event)
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			err, cleanup := s.Run(ctx, "a", stdioID, stdioAllowed, func(ctx context.Context, tr mcp.Transport) error {
				c, err := tr.Connect(ctx)
				if err != nil {
					return err
				}
				defer func() { _ = c.Close() }()
				cancel(reason)
				select {
				case <-closed:
				case <-time.After(time.Second):
					t.Fatal("stdio still open")
				}
				return ctx.Err()
			})
			if !errors.Is(err, reason) || !errors.Is(err, context.Canceled) || cleanup != nil {
				t.Fatalf("cancel: %v, cleanup %v", err, cleanup)
			}
		})
	}
}

func TestConnectionStdioServerOwner(t *testing.T) {
	dir := t.TempDir()
	server := NewStdio(nil, dir)
	if err := os.Symlink(dir, filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	if NewStdio(nil, "alias").owner != server.owner || NewStdio(nil, ".").owner != server.owner || NewStdio(nil, t.TempDir()).owner == server.owner {
		t.Fatal("server ownership must follow the data directory")
	}
}

func TestConnectionStdioExpiredAdmission(t *testing.T) {
	f := new(stdioFake)
	s, _ := stdioFixture(t, f)
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	err, _ := s.Run(ctx, "a", stdioID, stdioAllowed, nil)
	if wantStdioError(t, err, "stdio_timeout").Dispatched || !errors.Is(err, context.DeadlineExceeded) || f.starts.Load() != 0 {
		t.Fatal("expired admission")
	}
}

func TestConnectionImagePickerWithoutLocalImages(t *testing.T) {
	s := NewStdio(nil, t.TempDir())
	admin := &domain.Member{ID: "a", Role: domain.RoleSuperAdmin}
	for _, engine := range []stdioDocker{nil, &stdioFake{}} {
		s.docker = engine
		if images, err := s.Images(t.Context(), admin); err != nil || len(images) != 0 {
			t.Fatalf("expected empty picker, got %v, %v", images, err)
		}
		if err := s.CheckImage(t.Context(), admin, stdioID); err == nil {
			t.Fatal("expected explicit image approval")
		}
		_, err := s.Images(t.Context(), &domain.Member{ID: "member", Role: domain.RoleCollaborator})
		wantStdioError(t, err, "stdio_access")
	}
}

func TestConnectionStdioReservesUntilCreateSettles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		release := make(chan struct{})
		f := &stdioFake{starter: func(net.Conn) {}, startErr: &runtime.ConnectionCreateError{
			Cause: context.Canceled,
			Reconcile: func(ctx context.Context) error {
				if deadline, ok := ctx.Deadline(); !ok || deadline.Sub(start) != 30*time.Second {
					t.Errorf("lookup deadline %v", deadline)
				}
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			},
		}}
		s, _ := stdioFixture(t, f)
		s.sweep = func(context.Context, string) error {
			t.Error("sweep requires idle instance lookups")
			return nil
		}
		run := func() (error, error) {
			return s.Run(t.Context(), "a", stdioID, stdioAllowed, func(context.Context, mcp.Transport) error { return nil })
		}
		err, cleanup := run()
		wantStdioError(t, err, "stdio_start")
		if cleanup != nil || !time.Now().Equal(start) {
			t.Fatalf("expected prompt start result, cleanup %v", cleanup)
		}
		synctest.Wait()
		wantStdioError(t, s.Sweep(t.Context()), "stdio_capacity")
		err, _ = run()
		wantStdioError(t, err, "stdio_capacity")
		close(release)
		synctest.Wait()
		f.startErr = nil
		if err, cleanup := run(); err != nil || cleanup != nil || f.starts.Load() != 2 {
			t.Fatalf("admission %v cleanup %v starts %d", err, cleanup, f.starts.Load())
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestConnectionStdioCompletedRetryErrorReachesOperator(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		previous := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		defer slog.SetDefault(previous)
		removeErr := errors.New("remove result")
		retryErr := errors.New("sweep result")
		s, _ := stdioFixture(t, &stdioFake{starter: func(net.Conn) {}, cleanup: removeErr})
		s.sweep = func(context.Context, string) error { return retryErr }
		use := func(context.Context, mcp.Transport) error { return nil }
		if err, cleanup := s.Run(t.Context(), "a", stdioID, stdioAllowed, use); err != nil || !errors.Is(cleanup, removeErr) {
			t.Fatalf("operation %v cleanup %v", err, cleanup)
		}
		err, _ := s.Run(t.Context(), "a", stdioID, stdioAllowed, use)
		wantStdioError(t, err, "stdio_capacity")
		synctest.Wait()
		if err := s.Close(); !errors.Is(err, retryErr) && !strings.Contains(logs.String(), retryErr.Error()) {
			t.Fatalf("close %v, operator log %q", err, logs.String())
		}
	})
}
