package hostbare

import (
	"context"
	"errors"
	"syscall"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/wire/strict"
	workerv1 "github.com/cloudfield-ai/cloudfield/wire/worker/v1"
)

// processPrefix keeps a caller's process ids apart from the helper's own.
const processPrefix = "bare-"

// minWait is how long a read or a status that asked for no wait still
// gives the helper to answer.
const minWait = 100 * time.Millisecond

var errNoVM = status.Error(codes.NotFound, "no such VM")

// guest returns the helper of the caller's VM. It answers alike, and so
// tells a caller nothing, for a VM that does not exist, has ended, is of
// another generation or is another controller's.
func (s *Service) guest(ctx context.Context, req proto.Message, id string, generation int64) (Guest, error) {
	if err := strict.Check(req); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if err := workerv1.CheckID(id); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if _, err := s.link(ctx); err != nil {
		return nil, err
	}
	key := s.key(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.journal.VMs[id]
	if e == nil || e.State != stateCreated || e.Generation != generation || e.Controller != s.cfg.Pin.Controller || !s.cfg.Now().Before(e.EndsAt) {
		return nil, errNoVM
	}
	if g := s.guests[key]; g != nil {
		return g, nil
	}
	g, err := s.cfg.Dial(key)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "reach VM %s: %v", id, err)
	}
	s.guests[key] = g
	return g, nil
}

func (s *Service) process(ctx context.Context, req proto.Message, vmID, processID string, generation int64) (Process, error) {
	g, err := s.guest(ctx, req, vmID, generation)
	if err != nil {
		return nil, err
	}
	if err = workerv1.CheckID(processID); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	return g.Process(processPrefix + processID), nil
}

// callError is the answer for a helper's error.
func callError(what string, err error) error {
	switch {
	case errors.Is(err, guest.ErrNotFound):
		return status.Error(codes.NotFound, "no such process")
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return status.FromContextError(err).Err()
	}
	switch code := status.Code(err); code {
	case codes.DeadlineExceeded, codes.Canceled, codes.OutOfRange, codes.FailedPrecondition, codes.InvalidArgument, codes.ResourceExhausted:
		return status.Error(code, what+": "+err.Error())
	}
	return status.Errorf(codes.Unavailable, "%s: %v", what, err)
}

// waited reports whether err is the end of wait and not of the caller's
// own context.
func waited(ctx context.Context, err error) bool {
	return ctx.Err() == nil && (errors.Is(err, context.DeadlineExceeded) || status.Code(err) == codes.DeadlineExceeded)
}

func wait(ctx context.Context, millis uint32) (context.Context, context.CancelFunc) {
	d := time.Duration(min(millis, workerv1.MaxWaitMillis)) * time.Millisecond
	return context.WithTimeout(ctx, max(d, minWait))
}

func (s *Service) Start(ctx context.Context, req *workerv1.StartRequest) (*workerv1.StartReply, error) {
	g, err := s.guest(ctx, req, req.GetVmId(), req.GetGeneration())
	if err != nil {
		return nil, err
	}
	if err = workerv1.CheckID(req.GetProcessId()); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if err = workerv1.CheckStart(req); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	err = g.Spawn(ctx, guest.ProcessSpec{
		ID: processPrefix + req.GetProcessId(), Argv: req.GetArgv(), Env: req.GetEnv(), User: req.GetUser(), Dir: req.GetDir(),
		Lossless: true, NoNewPrivileges: true,
	})
	var failed *guest.StartError
	switch {
	case err == nil:
		return &workerv1.StartReply{}, nil
	case errors.Is(err, ErrProcessExists):
		return &workerv1.StartReply{Repeat: true}, nil
	case errors.As(err, &failed):
		return &workerv1.StartReply{StartExitCode: int32(failed.Code), StartError: failed.Err.Error()}, nil
	}
	return nil, callError("start", err)
}

func (s *Service) Read(ctx context.Context, req *workerv1.ReadRequest) (*workerv1.ReadReply, error) {
	p, err := s.process(ctx, req, req.GetVmId(), req.GetProcessId(), req.GetGeneration())
	if err != nil {
		return nil, err
	}
	var stderr bool
	switch req.GetStream() {
	case workerv1.Stream_STREAM_STDOUT:
	case workerv1.Stream_STREAM_STDERR:
		stderr = true
	default:
		return nil, status.Error(codes.InvalidArgument, "the read names no stream")
	}
	limit := int(req.GetMaxBytes())
	if limit == 0 {
		limit = workerv1.MaxChunkBytes
	}
	if req.GetOffset() < 0 || limit > workerv1.MaxChunkBytes {
		return nil, status.Errorf(codes.InvalidArgument, "offset %d and max_bytes %d: an offset from 0 and at most %d bytes", req.GetOffset(), req.GetMaxBytes(), workerv1.MaxChunkBytes)
	}
	waitCtx, cancel := wait(ctx, req.GetWaitMillis())
	defer cancel()
	start, data, eof, err := p.ReadAt(waitCtx, stderr, req.GetOffset(), limit)
	switch {
	case err != nil && waited(ctx, err):
		return &workerv1.ReadReply{Offset: req.GetOffset()}, nil
	case err != nil:
		return nil, callError("read", err)
	case start != req.GetOffset():
		return nil, status.Errorf(codes.OutOfRange, "the stream is held from offset %d, not from %d", start, req.GetOffset())
	}
	return &workerv1.ReadReply{Offset: start, Data: data, Eof: eof}, nil
}

func (s *Service) Write(ctx context.Context, req *workerv1.WriteRequest) (*workerv1.WriteReply, error) {
	p, err := s.process(ctx, req, req.GetVmId(), req.GetProcessId(), req.GetGeneration())
	if err != nil {
		return nil, err
	}
	if len(req.GetData()) > workerv1.MaxChunkBytes {
		return nil, status.Errorf(codes.InvalidArgument, "data is %d bytes: at most %d", len(req.GetData()), workerv1.MaxChunkBytes)
	}
	written := 0
	if len(req.GetData()) > 0 {
		if written, err = p.Write(ctx, req.GetData()); err != nil {
			return nil, callError("write", err)
		}
	}
	// Input that took part of data is not closed before the rest.
	if req.GetClose() && written == len(req.GetData()) {
		if err = p.CloseStdin(ctx); err != nil {
			return nil, callError("close input", err)
		}
	}
	return &workerv1.WriteReply{Written: uint32(written)}, nil
}

func (s *Service) Signal(ctx context.Context, req *workerv1.SignalRequest) (*workerv1.SignalReply, error) {
	p, err := s.process(ctx, req, req.GetVmId(), req.GetProcessId(), req.GetGeneration())
	if err != nil {
		return nil, err
	}
	if req.GetSignal() < 1 || req.GetSignal() > 64 {
		return nil, status.Errorf(codes.InvalidArgument, "signal %d: 1 to 64", req.GetSignal())
	}
	if err = p.Signal(ctx, syscall.Signal(req.GetSignal())); err != nil {
		return nil, callError("signal", err)
	}
	return &workerv1.SignalReply{}, nil
}

func (s *Service) Status(ctx context.Context, req *workerv1.StatusRequest) (*workerv1.StatusReply, error) {
	p, err := s.process(ctx, req, req.GetVmId(), req.GetProcessId(), req.GetGeneration())
	if err != nil {
		return nil, err
	}
	state, err := p.Status(ctx)
	if err != nil {
		return nil, callError("status", err)
	}
	if !state.Exited && req.GetWaitMillis() > 0 {
		waitCtx, cancel := wait(ctx, req.GetWaitMillis())
		defer cancel()
		code, err := p.Wait(waitCtx)
		switch {
		case err != nil && waited(ctx, err):
			return &workerv1.StatusReply{}, nil
		case err != nil:
			return nil, callError("status", err)
		}
		state = guest.State{Exited: true, ExitCode: code}
	}
	return &workerv1.StatusReply{Exited: state.Exited, ExitCode: int32(state.ExitCode)}, nil
}
