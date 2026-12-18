package hostbare

import (
	"context"
	"errors"
	"fmt"
	"io"
	"syscall"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/guest"
	helperv1 "github.com/3xDevOps/cloudfield/wire/helper/v1"
)

// DialHelper connects to a VM's helper at the Unix socket of its vsock
// device.
func DialHelper(vsockPath string) (Guest, error) {
	conn, err := guest.DialConn(vsockPath)
	if err != nil {
		return nil, err
	}
	return NewHelper(conn), nil
}

// NewHelper is a VM's helper on conn, which Close closes, called with the
// messages of the wire module.
func NewHelper(conn *grpc.ClientConn) Guest {
	return helper{conn: conn, api: helperv1.NewClient(conn)}
}

type helper struct {
	conn *grpc.ClientConn
	api  helperv1.Client
}

func (h helper) Spawn(ctx context.Context, spec guest.ProcessSpec) error {
	_, err := h.api.Spawn(ctx, &helperv1.SpawnRequest{Process: &helperv1.Process{
		Id: spec.ID, Argv: spec.Argv, Env: spec.Env, User: spec.User, Dir: spec.Dir,
		Lossless: spec.Lossless, NoNewPrivileges: spec.NoNewPrivileges,
	}})
	if status.Code(err) == codes.AlreadyExists {
		return ErrProcessExists
	}
	if failure, ok := helperv1.StartFailure(err); ok && (failure.GetExitCode() == 126 || failure.GetExitCode() == 127) {
		return &guest.StartError{Code: int(failure.GetExitCode()), Err: errors.New(status.Convert(err).Message())}
	}
	return err
}

func (h helper) Process(id string) Process { return helperProcess{api: h.api, id: id} }

func (h helper) Close() error { return h.conn.Close() }

type helperProcess struct {
	api helperv1.Client
	id  string
}

// gone turns the helper's answer for an id it does not know into the
// error the Service looks for.
func gone(err error) error {
	if status.Code(err) == codes.NotFound {
		return guest.ErrNotFound
	}
	return err
}

func (p helperProcess) ReadAt(ctx context.Context, stderr bool, offset int64, max int) (int64, []byte, bool, error) {
	stream := helperv1.Stream_STREAM_STDOUT
	if stderr {
		stream = helperv1.Stream_STREAM_STDERR
	}
	reply, err := p.api.Read(ctx, &helperv1.ReadRequest{Id: p.id, Stream: stream, Offset: offset, MaxBytes: uint32(max)})
	if err != nil {
		return 0, nil, false, gone(err)
	}
	if reply.GetOffset() < offset || len(reply.GetData()) > max {
		return 0, nil, false, fmt.Errorf("the helper returned %d bytes at offset %d for offset %d", len(reply.GetData()), reply.GetOffset(), offset)
	}
	return reply.GetOffset(), reply.GetData(), reply.GetEof(), nil
}

func (p helperProcess) Write(ctx context.Context, b []byte) (int, error) {
	reply, err := p.api.Write(ctx, &helperv1.WriteRequest{Id: p.id, Data: b})
	if err != nil {
		return 0, gone(err)
	}
	n := int(reply.GetWritten())
	switch {
	case n > len(b):
		return 0, fmt.Errorf("the helper reports %d bytes written of %d", n, len(b))
	case n < len(b):
		return n, io.ErrShortWrite
	}
	return n, nil
}

func (p helperProcess) CloseStdin(ctx context.Context) error {
	_, err := p.api.Write(ctx, &helperv1.WriteRequest{Id: p.id, Close: true})
	return gone(err)
}

func (p helperProcess) Signal(ctx context.Context, sig syscall.Signal) error {
	_, err := p.api.Signal(ctx, &helperv1.SignalRequest{Id: p.id, Signal: int32(sig)})
	return gone(err)
}

func (p helperProcess) Status(ctx context.Context) (guest.State, error) {
	return p.status(ctx, false)
}

func (p helperProcess) Wait(ctx context.Context) (int, error) {
	state, err := p.status(ctx, true)
	return state.ExitCode, err
}

func (p helperProcess) status(ctx context.Context, wait bool) (guest.State, error) {
	reply, err := p.api.Status(ctx, &helperv1.StatusRequest{Id: p.id, Wait: wait})
	if err != nil {
		return guest.State{}, gone(err)
	}
	code := reply.GetExitCode()
	if code < 0 || code > 255 {
		return guest.State{}, fmt.Errorf("the helper reports exit code %d", code)
	}
	return guest.State{Exited: reply.GetExited(), ExitCode: int(code)}, nil
}
