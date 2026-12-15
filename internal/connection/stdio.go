//go:build linux

package connection

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// StdioError separates member-facing actions from operator diagnostics.
// Dispatched means the tools/call request may have reached the process.
type StdioError struct {
	Code       string
	Action     string
	Dispatched bool
	message    string
	cause      error
}

func (e *StdioError) Error() string { return e.message }
func (e *StdioError) Unwrap() error { return e.cause }

func stdioError(code string, cause error) *StdioError {
	e := &StdioError{Code: code, Action: "View details", cause: cause}
	switch code {
	case "stdio_docker":
		e.message = "This server needs Docker for offline MCP servers."
	case "stdio_approval":
		e.message = "The server operator must approve this image."
	case "stdio_image":
		e.message = "Select an approved local image with a fixed start command."
	case "stdio_access":
		e.message = "Check your access to this connection."
	case "stdio_capacity":
		e.message = "All available containers are in use."
		e.Action = "Review call"
	case "stdio_start":
		e.message = "Check that Docker can start this offline MCP server."
	case "stdio_timeout":
		e.message = "The offline MCP server reached the operation time limit."
		e.Action = "Review call"
	case "stdio_limit":
		e.message = "An offline server can return up to 1 MiB per message and 8 MiB per operation."
	case "stdio_exit":
		e.message = "The offline MCP server stopped before the reply arrived."
		e.Action = "Review call"
	}
	return e
}

func stdioCanceled(ctx context.Context) *StdioError {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return stdioError("stdio_timeout", ctx.Err())
	}
	return stdioError("stdio_access", errors.Join(ctx.Err(), context.Cause(ctx)))
}

type stdioDocker interface {
	CheckConnectionImage(context.Context, string) error
	StartConnection(context.Context, string, string) (io.ReadWriteCloser, error, error)
}

type Stdio struct {
	docker      stdioDocker
	sweep       func(context.Context, string) error
	owner, file string

	mu             sync.Mutex
	active         map[domain.MemberID]context.CancelFunc
	retained       map[domain.MemberID]bool
	sweeping       context.CancelFunc
	startupPending bool
	closed         bool
	wg             sync.WaitGroup
	shutdownErr    error
}

func NewStdio(rt runtime.Runtime, dataDir string) *Stdio {
	if abs, err := filepath.Abs(dataDir); err == nil {
		dataDir = abs
	}
	if resolved, err := filepath.EvalSymlinks(dataDir); err == nil {
		dataDir = resolved
	}
	s := &Stdio{
		file:     filepath.Join(dataDir, "connection-images"),
		owner:    fmt.Sprintf("%x", sha256.Sum256([]byte(filepath.Clean(dataDir)))),
		active:   make(map[domain.MemberID]context.CancelFunc),
		retained: make(map[domain.MemberID]bool),
	}
	s.docker, _ = rt.(stdioDocker)
	// A server can switch session runtimes between starts.
	if cleaner, ok := rt.(interface {
		SweepConnections(context.Context, string) error
	}); ok {
		s.sweep = cleaner.SweepConnections
	}
	return s
}

// Sweep runs at server startup, before admitting operations, even when
// connections are disabled.
func (s *Stdio) Sweep(ctx context.Context) error {
	if s.sweep == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed || s.sweeping != nil || len(s.active) != 0 {
		s.mu.Unlock()
		return stdioError("stdio_capacity", nil)
	}
	s.startupPending = true
	run := s.reserveSweepLocked(ctx, false)
	s.mu.Unlock()
	return run()
}

// A sweep covers the entire owner. Reserve the idle engine before
// releasing the admission lock, including for background retries.
func (s *Stdio) reserveSweepLocked(ctx context.Context, background bool) func() error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	s.sweeping = cancel
	s.wg.Add(1)
	return func() error {
		defer s.wg.Done()
		defer cancel()
		err := s.sweep(ctx, s.owner)
		s.mu.Lock()
		s.sweeping = nil
		if s.closed {
			s.shutdownErr = errors.Join(s.shutdownErr, err)
		}
		if err == nil {
			clear(s.retained)
			s.startupPending = false
		}
		s.mu.Unlock()
		if background && err != nil {
			slog.Error("connections: sweep local containers", "error", err)
		}
		return err
	}
}

func (s *Stdio) Close() error {
	s.mu.Lock()
	s.closed = true
	if s.sweeping != nil {
		s.sweeping()
	}
	for _, cancel := range s.active {
		cancel()
	}
	s.mu.Unlock()
	s.wg.Wait()
	return s.shutdownErr
}

func (s *Stdio) approved() ([]string, error) {
	f, err := os.OpenFile(s.file, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, stdioError("stdio_approval", err)
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, stdioError("stdio_approval", err)
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || int(st.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return nil, stdioError("stdio_approval", errors.New("connection-images must be a private regular file owned by the server account"))
	}
	var ids []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		id := sc.Text()
		if !runtime.ValidConnectionImageID(id) {
			return nil, stdioError("stdio_approval", errors.New("connection-images requires one sha256 image ID per line"))
		}
		ids = append(ids, id)
	}
	if err := sc.Err(); err != nil {
		return nil, stdioError("stdio_approval", err)
	}
	return ids, nil
}

func (s *Stdio) selections(actor *domain.Member, picker bool) ([]string, error) {
	if actor == nil || actor.ID == "" || actor.Pending || actor.Role != domain.RoleSuperAdmin {
		return nil, stdioError("stdio_access", nil)
	}
	if s.docker == nil {
		if picker {
			return nil, nil
		}
		return nil, stdioError("stdio_docker", nil)
	}
	return s.approved()
}

func (s *Stdio) Images(ctx context.Context, actor *domain.Member) ([]string, error) {
	ids, err := s.selections(actor, true)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var available []string
	for _, id := range ids {
		if err := s.docker.CheckConnectionImage(ctx, id); err == nil {
			available = append(available, id)
		} else if ctx.Err() != nil || errors.Is(err, runtime.ErrConnectionDocker) {
			return nil, stdioError("stdio_docker", err)
		}
	}
	return available, nil
}

func (s *Stdio) CheckImage(ctx context.Context, actor *domain.Member, imageID string) error {
	ids, err := s.selections(actor, false)
	if err != nil {
		return err
	}
	if !slices.Contains(ids, imageID) {
		return stdioError("stdio_approval", nil)
	}
	if err := s.docker.CheckConnectionImage(ctx, imageID); err != nil {
		if errors.Is(err, runtime.ErrConnectionDocker) {
			return stdioError("stdio_docker", err)
		}
		return stdioError("stdio_image", err)
	}
	return nil
}

// Run gives use one process for a fresh list and call. The caller binds ctx
// to revocation and check to the release, actor, connection, epoch and
// generation. Removal errors are independent of the recorded call outcome.
func (s *Stdio) Run(ctx context.Context, member domain.MemberID, imageID string, check func(context.Context) error, use func(context.Context, mcp.Transport) error) (operationErr, cleanupErr error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if member == "" || check == nil {
		return stdioError("stdio_access", nil), nil
	}
	if s.docker == nil {
		return stdioError("stdio_docker", nil), nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return stdioError("stdio_access", context.Canceled), nil
	}
	if s.sweeping != nil || s.startupPending || s.active[member] != nil || s.retained[member] || len(s.active)+len(s.retained) >= 4 {
		if s.sweeping == nil && len(s.active) == 0 && s.sweep != nil {
			retry := s.reserveSweepLocked(context.WithoutCancel(ctx), true)
			go func() { _ = retry() }()
		}
		s.mu.Unlock()
		return stdioError("stdio_capacity", nil), nil
	}
	s.active[member] = cancel
	s.wg.Add(1)
	s.mu.Unlock()
	finish := func(cleanupErr error) {
		s.mu.Lock()
		delete(s.active, member)
		if cleanupErr != nil {
			s.retained[member] = true
		}
		if s.closed {
			s.shutdownErr = errors.Join(s.shutdownErr, cleanupErr)
		}
		s.mu.Unlock()
		s.wg.Done()
	}
	var pending *runtime.ConnectionCreateError
	defer func() {
		if pending == nil {
			finish(cleanupErr)
			return
		}
		// Transfer this operation's slot and wait-group entry to the lookup.
		go func() {
			lookup, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer stop()
			err := pending.Reconcile(lookup)
			if err != nil {
				slog.Error("connections: reconcile local container", "error", err)
			}
			finish(err)
		}()
	}()
	authorize := func() error {
		err := check(ctx)
		if ctx.Err() != nil {
			return stdioCanceled(ctx)
		}
		if err != nil {
			return stdioError("stdio_access", err)
		}
		ids, err := s.approved()
		if err != nil {
			return err
		}
		if !slices.Contains(ids, imageID) {
			return stdioError("stdio_approval", nil)
		}
		if ctx.Err() != nil {
			return stdioCanceled(ctx)
		}
		return nil
	}
	if err := authorize(); err != nil {
		return err, nil
	}
	stream, err, cleanup := s.docker.StartConnection(ctx, s.owner, imageID)
	if err != nil {
		pending, _ = errors.AsType[*runtime.ConnectionCreateError](err)
		switch {
		case ctx.Err() != nil:
			return stdioCanceled(ctx), cleanup
		case errors.Is(err, runtime.ErrConnectionDocker):
			return stdioError("stdio_docker", err), cleanup
		default:
			return stdioError("stdio_start", err), cleanup
		}
	}
	op := &stdioOperation{ctx: ctx, reader: newStdioReader(stream), writer: stream, authorize: authorize, close: sync.OnceValue(stream.Close)}
	stop := context.AfterFunc(ctx, func() { _ = op.Close() })
	defer func() { stop(); cleanupErr = op.close() }()
	err = use(ctx, &mcp.IOTransport{Reader: op, Writer: op})
	if err == nil {
		return nil, nil
	}
	failure := op.failure.Load()
	if failure == nil {
		if ctx.Err() == nil {
			return err, nil
		}
		failure = stdioCanceled(ctx)
	}
	result := *failure
	result.Dispatched = op.dispatched.Load()
	result.cause = errors.Join(result.cause, err)
	return &result, nil
}

type stdioOperation struct {
	ctx        context.Context
	reader     io.Reader
	writer     io.Writer
	authorize  func() error
	close      func() error
	closing    atomic.Bool
	dispatched atomic.Bool
	failure    atomic.Pointer[StdioError]
}

func (o *stdioOperation) Close() error {
	o.closing.Store(true)
	_ = o.close()
	return nil
}

func (o *stdioOperation) Read(p []byte) (int, error) {
	n, err := o.reader.Read(p)
	if err != nil && !o.closing.Load() && o.ctx.Err() == nil {
		var e *StdioError
		if !errors.As(err, &e) {
			e = stdioError("stdio_exit", err)
		}
		o.failure.CompareAndSwap(nil, e)
	}
	return n, err
}

func (o *stdioOperation) Write(p []byte) (int, error) {
	var header struct {
		Method string `json:"method"`
	}
	if err := json.Unmarshal(p, &header); err != nil {
		return 0, err
	}
	if err := o.authorize(); err != nil {
		var e *StdioError
		if errors.As(err, &e) {
			o.failure.CompareAndSwap(nil, e)
		}
		return 0, err
	}
	n, err := o.writer.Write(p)
	if n > 0 && header.Method == "tools/call" {
		o.dispatched.Store(true)
	}
	if err != nil && o.ctx.Err() == nil {
		o.failure.CompareAndSwap(nil, stdioError("stdio_exit", err))
	}
	return n, err
}

const (
	stdioFrame = 1 << 20
	stdioTotal = 8 << 20
)

type stdioReader struct {
	in      *bufio.Reader
	pending []byte
	total   int
}

func newStdioReader(in io.Reader) *stdioReader {
	return &stdioReader{in: bufio.NewReaderSize(io.LimitReader(in, stdioTotal+1), stdioFrame+1)}
}

func (r *stdioReader) Read(p []byte) (int, error) {
	if len(r.pending) == 0 {
		frame, err := r.in.ReadSlice('\n')
		r.total += len(frame)
		if r.total > stdioTotal || errors.Is(err, bufio.ErrBufferFull) {
			return 0, stdioError("stdio_limit", nil)
		}
		if err != nil {
			return 0, err
		}
		if !json.Valid(frame) {
			return 0, stdioError("stdio_exit", errors.New("expected one JSON message per line"))
		}
		r.pending = frame
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}
