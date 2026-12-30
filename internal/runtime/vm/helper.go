package vm

import (
	"context"
	"syscall"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

type helper interface {
	Ping(context.Context) (guest.Info, error)
	Redial()
	Boot(context.Context, guest.BootSpec) ([]guest.Step, error)
	Spawn(context.Context, guest.ProcessSpec) (process, error)
	Process(id string) process
	// Connect connects the helper to a Unix socket in the VM and returns
	// the connection as a process; errors.ErrUnsupported reports a helper
	// from before the call.
	Connect(ctx context.Context, id, path string) (process, error)
	// ConnectHelper is Connect to a socket as the session helper ref
	// names sees it; errors.ErrUnsupported reports a guest that reaches no
	// socket of one.
	ConnectHelper(ctx context.Context, ref guest.HelperRef, id, path string) (process, error)
	// StopHelperProcess ends every process of a helper's process spawned
	// with OwnGroup; errors.ErrUnsupported reports a guest from before the
	// call.
	StopHelperProcess(ctx context.Context, ref guest.HelperRef, id string) error
	Stats(context.Context) (guest.Stats, error)
	SessionMemory(ctx context.Context, from, target uint64) (guest.SessionMemory, error)
	SyncClock(context.Context, time.Time) error
	PowerOff(context.Context) error
	PowerOffWithState(context.Context) error
	Freeze(ctx context.Context, id string, timeout time.Duration) error
	Thaw(ctx context.Context, id string) (bool, error)
	FreezeSession(ctx context.Context, frozen bool) error
	Sync(ctx context.Context, frameBytes int) (guest.FreeFrames, error)
	Flush(context.Context) error
	CacheUse(context.Context) (guest.CacheUse, error)
	TrimCache(ctx context.Context, keepBytes uint64) error
	// DiskBudget fails with errors.ErrUnsupported from a helper from
	// before the call.
	DiskBudget(ctx context.Context, limit, used int64) error
	StartBrowser(context.Context, guest.BrowserSpec) error
	PauseBrowser(ctx context.Context, paused bool) error
	StopBrowser(context.Context) error
	Close() error
}

type process interface {
	Attach(fromStart bool) runtime.Attachment
	CloseStdin(context.Context) error
	Resize(context.Context, guest.Size) error
	Signal(context.Context, syscall.Signal) error
	Status(context.Context) (guest.State, error)
	Wait(context.Context) (int, error)
}

func dialHelper(vsockPath string) (helper, error) {
	c, err := guest.Dial(vsockPath)
	if err != nil {
		return nil, err
	}
	return guestClient{c}, nil
}

type guestClient struct{ *guest.Client }

func (c guestClient) Spawn(ctx context.Context, spec guest.ProcessSpec) (process, error) {
	p, err := c.Client.Spawn(ctx, spec)
	if err != nil {
		return nil, err
	}
	return guestProcess{p}, nil
}

func (c guestClient) Connect(ctx context.Context, id, path string) (process, error) {
	p, err := c.Client.Connect(ctx, id, path)
	if err != nil {
		return nil, err
	}
	return guestProcess{p}, nil
}

func (c guestClient) ConnectHelper(ctx context.Context, ref guest.HelperRef, id, path string) (process, error) {
	p, err := c.Client.ConnectHelper(ctx, ref, id, path)
	if err != nil {
		return nil, err
	}
	return guestProcess{p}, nil
}

func (c guestClient) Process(id string) process { return guestProcess{c.Client.Process(id)} }

type guestProcess struct{ *guest.Process }

func (p guestProcess) Attach(fromStart bool) runtime.Attachment { return p.Process.Attach(fromStart) }
