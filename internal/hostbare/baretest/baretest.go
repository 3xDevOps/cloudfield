// Package baretest stands in for the VM engine and the VMs' helpers in
// tests of hostbare: a VM is an entry in a map and its processes run on
// the test's own machine.
package baretest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/hostbare"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// Engine is a VM engine that boots nothing.
type Engine struct {
	mu  sync.Mutex
	vms map[string]*machine
	// Creates and Starts count the calls, by key.
	Creates, Starts map[string]int
	// FailStart, when set, is the error of every Start.
	FailStart error
	// Now, when set, is the engine's clock.
	Now func() time.Time
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

type machine struct {
	vm vm.VM
	// lifetime is what the VM runs from its first start.
	lifetime time.Duration
	guest    *Guest
}

func NewEngine() *Engine {
	return &Engine{vms: map[string]*machine{}, Creates: map[string]int{}, Starts: map[string]int{}}
}

func (e *Engine) CreateBare(_ context.Context, key string, s vm.BareSpec) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.Creates[key]++
	if e.vms[key] != nil {
		return fmt.Errorf("a VM named %s already exists", key)
	}
	if !s.EndsAt.After(e.now()) {
		return errors.New("a bare VM has an end, after now")
	}
	e.vms[key] = &machine{vm: vm.VM{Key: key, Kind: vmkind.Bare, Image: s.Image, EndsAt: s.EndsAt}, lifetime: s.Lifetime, guest: &Guest{procs: map[string]*process{}}}
	return nil
}

func (e *Engine) Start(_ context.Context, key string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.Starts[key]++
	m := e.vms[key]
	if m == nil {
		return runtime.ErrNotFound
	}
	if e.FailStart != nil {
		return e.FailStart
	}
	now := e.now()
	if end := now.Add(m.lifetime); m.lifetime > 0 && end.Before(m.vm.EndsAt) {
		m.vm.EndsAt = end
	}
	m.lifetime = 0
	if !m.vm.EndsAt.After(now) {
		return fmt.Errorf("VM %s ended at %s", key, m.vm.EndsAt.UTC().Format(time.RFC3339))
	}
	m.vm.Booted, m.vm.UnitActive = true, true
	return nil
}

func (e *Engine) Destroy(_ context.Context, key string) error {
	e.mu.Lock()
	m := e.vms[key]
	delete(e.vms, key)
	e.mu.Unlock()
	if m != nil {
		m.guest.kill()
	}
	return nil
}

func (e *Engine) State(_ context.Context, key string) (vm.VM, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if m := e.vms[key]; m != nil {
		return m.vm, nil
	}
	return vm.VM{}, runtime.ErrNotFound
}

func (e *Engine) List(context.Context) ([]vm.VM, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var vms []vm.VM
	for _, m := range e.vms {
		vms = append(vms, m.vm)
	}
	return vms, nil
}

// Add puts a VM in the engine that no create made.
func (e *Engine) Add(v vm.VM) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.vms[v.Key] = &machine{vm: v, guest: &Guest{procs: map[string]*process{}}}
}

// Dial is hostbare's Config.Dial: the helper of a VM that was started.
func (e *Engine) Dial(key string) (hostbare.Guest, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	m := e.vms[key]
	if m == nil || !m.vm.Booted {
		return nil, fmt.Errorf("VM %s is not running", key)
	}
	return m.guest, nil
}

// Guest runs a VM's processes on this machine.
type Guest struct {
	mu    sync.Mutex
	procs map[string]*process
}

func (g *Guest) Close() error { return nil }

func (g *Guest) kill() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, p := range g.procs {
		_ = p.cmd.Process.Kill()
	}
}

func (g *Guest) Spawn(_ context.Context, spec guest.ProcessSpec) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.procs[spec.ID] != nil {
		return hostbare.ErrProcessExists
	}
	cmd := exec.Command(spec.Argv[0], spec.Argv[1:]...)
	cmd.Env = append([]string{}, spec.Env...)
	cmd.Dir = spec.Dir
	if cmd.Dir == "" {
		cmd.Dir = "/"
	}
	p := &process{cmd: cmd, out: newStream(), err: newStream(), done: make(chan struct{})}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		code := 126
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, syscall.ENOENT) {
			code = 127
		}
		return &guest.StartError{Code: code, Err: err}
	}
	p.stdin = stdin
	var copied sync.WaitGroup
	copied.Add(2)
	go p.out.fill(stdout, &copied)
	go p.err.fill(stderr, &copied)
	go func() {
		copied.Wait()
		err := cmd.Wait()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			p.code = exit.ExitCode()
			if ws, ok := exit.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
				p.code = 128 + int(ws.Signal())
			}
		}
		close(p.done)
	}()
	g.procs[spec.ID] = p
	return nil
}

func (g *Guest) Process(id string) hostbare.Process {
	g.mu.Lock()
	defer g.mu.Unlock()
	if p := g.procs[id]; p != nil {
		return p
	}
	return missing{}
}

type stream struct {
	mu      sync.Mutex
	data    []byte
	eof     bool
	changed chan struct{}
}

func newStream() *stream { return &stream{changed: make(chan struct{})} }

func (s *stream) fill(r io.Reader, done *sync.WaitGroup) {
	defer done.Done()
	buf := make([]byte, 32<<10)
	for {
		n, err := r.Read(buf)
		s.mu.Lock()
		s.data = append(s.data, buf[:n]...)
		s.eof = err != nil
		close(s.changed)
		s.changed = make(chan struct{})
		s.mu.Unlock()
		if err != nil {
			return
		}
	}
}

func (s *stream) readAt(ctx context.Context, offset int64, max int) (int64, []byte, bool, error) {
	for {
		s.mu.Lock()
		if int64(len(s.data)) > offset {
			data := s.data[offset:min(int64(len(s.data)), offset+int64(max))]
			eof := s.eof && offset+int64(len(data)) == int64(len(s.data))
			s.mu.Unlock()
			return offset, append([]byte(nil), data...), eof, nil
		}
		if s.eof {
			s.mu.Unlock()
			return offset, nil, true, nil
		}
		changed := s.changed
		s.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return 0, nil, false, ctx.Err()
		}
	}
}

type process struct {
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	out, err *stream
	done     chan struct{}
	code     int
}

func (p *process) ReadAt(ctx context.Context, stderr bool, offset int64, max int) (int64, []byte, bool, error) {
	if stderr {
		return p.err.readAt(ctx, offset, max)
	}
	return p.out.readAt(ctx, offset, max)
}

func (p *process) Write(_ context.Context, b []byte) (int, error) { return p.stdin.Write(b) }

// CloseStdin closes the process's input. Input that is closed already, as
// the wait for a process that exited closes it, is closed: the helper says
// the same of a second close.
func (p *process) CloseStdin(context.Context) error {
	if err := p.stdin.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
		return err
	}
	return nil
}

func (p *process) Signal(_ context.Context, sig syscall.Signal) error {
	return p.cmd.Process.Signal(sig)
}

func (p *process) Status(context.Context) (guest.State, error) {
	select {
	case <-p.done:
		return guest.State{Exited: true, ExitCode: p.code}, nil
	default:
		return guest.State{}, nil
	}
}

func (p *process) Wait(ctx context.Context) (int, error) {
	select {
	case <-p.done:
		return p.code, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// missing is a process id the VM does not know.
type missing struct{}

func (missing) ReadAt(context.Context, bool, int64, int) (int64, []byte, bool, error) {
	return 0, nil, false, guest.ErrNotFound
}
func (missing) Write(context.Context, []byte) (int, error)   { return 0, guest.ErrNotFound }
func (missing) CloseStdin(context.Context) error             { return guest.ErrNotFound }
func (missing) Signal(context.Context, syscall.Signal) error { return guest.ErrNotFound }
func (missing) Status(context.Context) (guest.State, error)  { return guest.State{}, guest.ErrNotFound }
func (missing) Wait(context.Context) (int, error)            { return 0, guest.ErrNotFound }
