//go:build linux

package connection

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var stdioID = "sha256:" + strings.Repeat("1", 64)

type stdioFake struct {
	starter func(net.Conn)
	starts  atomic.Int32
	cleanup error
}

func (*stdioFake) CheckConnectionImage(_ context.Context, id string) error {
	if id != stdioID {
		return errors.New("local image required")
	}
	return nil
}

type fakeStream struct {
	net.Conn
	cleanup error
}

func (f fakeStream) Close() error { return errors.Join(f.Conn.Close(), f.cleanup) }

func (f *stdioFake) StartConnection(_ context.Context, owner, id string) (io.ReadWriteCloser, error, error) {
	if owner == "" || id != stdioID {
		return nil, errors.New("identity"), nil
	}
	f.starts.Add(1)
	a, b := net.Pipe()
	go func() {
		defer func() { _ = b.Close() }()
		f.starter(b)
	}()
	return fakeStream{a, f.cleanup}, nil, nil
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

func wantStdioError(t *testing.T, err error, code string) *StdioError {
	t.Helper()
	var e *StdioError
	if !errors.As(err, &e) || e.Code != code || e.Action == "" || e.Error() == "" {
		t.Fatalf("want %s action, got %v", code, err)
	}
	return e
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
