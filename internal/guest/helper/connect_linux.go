package helper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *service) Connect(_ context.Context, req *guestpb.ConnectRequest) (*guestpb.ConnectReply, error) {
	if req.GetHelper() != nil {
		return nil, status.Error(codes.InvalidArgument, "a connection in a helper is ConnectHelper's")
	}
	return connectReply(req, func() error {
		_, err := s.procs.connect(context.Background(), req.GetId(), req.GetPath(), req.GetPath())
		return err
	})
}

func (s *service) ConnectHelper(ctx context.Context, req *guestpb.ConnectRequest) (*guestpb.ConnectReply, error) {
	if strings.HasPrefix(req.GetId(), holderID("")) {
		return nil, status.Errorf(codes.InvalidArgument, "process ID %q is reserved", req.GetId())
	}
	return connectReply(req, func() error {
		t, err := s.helperCall()
		if err == nil {
			err = t.connectHelper(ctx, req.GetHelper(), req.GetId(), req.GetPath())
		}
		return err
	})
}

// connectReply refuses a reserved process ID, then dials, and answers a
// socket nobody listens on as NOT_FOUND.
func connectReply(req *guestpb.ConnectRequest, dial func() error) (*guestpb.ConnectReply, error) {
	switch req.GetId() {
	case guest.MainID, guest.SetupID, dockerdID:
		return nil, status.Errorf(codes.InvalidArgument, "process ID %q is reserved", req.GetId())
	}
	if err := dial(); err != nil {
		if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ECONNREFUSED) {
			return nil, status.Error(codes.NotFound, err.Error())
		}
		return nil, rpcError(err)
	}
	return &guestpb.ConnectReply{}, nil
}

// connect dials the Unix socket at address in the helper itself and records
// the connection under id as a process without a PID, named by path, so the host reads, writes
// and outlives its own restart as with a process that relays the socket,
// and none is started. Its output is lossless; it exits with 0 once the
// socket's peer closed the connection. A call whose ctx ended while it
// waited for the table dials nothing.
func (t *processes) connect(ctx context.Context, id, path, address string) (*process, error) {
	if id == "" || len(id) > 1024 || strings.ContainsRune(id, 0) {
		return nil, fmt.Errorf("%w: process ID must be 1 to 1024 bytes without NUL", errInvalid)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, ok := t.byID[id]; ok {
		return nil, errExists
	}
	// A socket that does not block connects at once or not at all, and
	// its file takes deadlines.
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if err = unix.Connect(fd, &unix.SockaddrUnix{Name: address}); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("connect to %s: %w", path, err)
	}
	socket := os.NewFile(uintptr(fd), path)
	p := &process{id: id, conn: socket, stdin: socket, done: make(chan struct{}), stdout: newOutput(true), stderr: newOutput(true)}
	p.stderr.close()
	t.byID[id] = p
	go func() {
		p.stdout.pump(socket, p.done)
		t.mu.Lock()
		close(p.done)
		t.retire(p)
		t.mu.Unlock()
		_ = p.closeInput()
	}()
	return p, nil
}

// hangUp ends a connection from this side: its stream takes no more bytes,
// which wakes a pump that waits for a reader, and its read ends at once.
// The pump then closes the socket and the stream, after the last bytes it
// read, which stay readable.
func (p *process) hangUp() {
	p.stdout.stop()
	_ = p.conn.SetReadDeadline(time.Now())
}

// shutdownWrite closes the write side of a connection whose read side stays
// open. Control fails only on a socket the pump already closed, once the
// connection's read ended: no write side is left to close.
func shutdownWrite(socket *os.File) error {
	raw, err := socket.SyscallConn()
	if err != nil {
		return err
	}
	var shutErr error
	if raw.Control(func(fd uintptr) { shutErr = unix.Shutdown(int(fd), unix.SHUT_WR) }) != nil {
		return nil
	}
	return shutErr
}
