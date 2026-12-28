package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/browser"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// ErrDesktopPreview refuses a member's Assistant the session's browser while
// the member shares a desktop preview: the Assistant drives only the server
// browser.
var ErrDesktopPreview = errors.New("the session is showing a desktop preview; the Assistant uses only the server browser")

// PreviewCapture reports whether a was taken in a desktop preview, whose
// incarnations browser.Preview names "preview-…".
func PreviewCapture(a protocol.DevArtifact) bool {
	return a.Source == "browser" && strings.HasPrefix(a.Incarnation, "preview-")
}

type browserEndpoint interface {
	Do(context.Context, browser.Request) (browser.Result, error)
	Capture(context.Context, browser.Request) (browser.Capture, error)
	ReleaseInput(context.Context, string) error
	Stream(context.Context, browser.Request, func(browser.Capture) error) error
}

type desktopPreview struct {
	*browser.Preview
	container runtime.ID
	cancel    context.CancelFunc
	opened    bool // protected by the run's browser mutation lock
}

func (d *developmentState) preview(id domain.RunID) *desktopPreview {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.previews[id]
}

// Terminal captures always use the server renderer. Browser callers share
// the elected desktop while it is present, including the agent socket.
func (s *Scheduler) activeBrowser(ctx context.Context, live LiveRun, principal control.Principal, create bool) (browser.Status, browserEndpoint, error) {
	if p := s.developmentState().preview(live.Run.ID); p != nil {
		if principal.Kind == control.PrincipalAssistant {
			return browser.Status{}, nil, ErrDesktopPreview
		}
		if p.container != live.ContainerID {
			return browser.Status{}, nil, control.ErrStale
		}
		return browser.Status{RunID: string(live.Run.ID), RunContainer: live.ContainerID, SessionID: p.Session(), State: "running"}, p.Preview, nil
	}
	return s.browserClient(ctx, live, create)
}

// The lease table keeps generation high-water marks. Do not retain a closed
// SSH connection, authorization closure or its buffers there.
func (d *developmentState) bindPreviewInput(leases *control.Service, id domain.RunID, session string) error {
	return leases.BindSurfaceCleanup(string(id), browserSurface(session), func() error {
		p := d.preview(id)
		if p == nil || p.Session() != session {
			return nil
		}
		// A browser wait already on the wire can occupy the channel for 30s.
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		if err := p.ReleaseInput(ctx, session); err != nil {
			// A release that couldn't be confirmed fences this incarnation.
			p.cancel()
			return fmt.Errorf("release desktop input: %w", err)
		}
		return nil
	})
}

func (s *Scheduler) ServePreview(ctx context.Context, id domain.RunID, principal control.Principal, conn io.ReadWriteCloser, authorize func(context.Context) error) error {
	if s.cfg.Control == nil || principal.Kind != control.PrincipalMember || authorize == nil {
		return control.ErrInvalid
	}
	live, err := s.ResolveLiveRun(ctx, id, false)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	container := live.ContainerID
	check := func(call context.Context) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.developmentAuthorization(call, id, principal, func() error { return authorize(call) }); err != nil {
			return err
		}
		current, err := s.ResolveLiveRun(call, id, false)
		if err != nil {
			return err
		}
		if current.Run.MemberID != principal.MemberID {
			return permissions.ErrDenied
		}
		if current.ContainerID != container {
			return control.ErrStale
		}
		return nil
	}
	p := &desktopPreview{Preview: browser.NewPreview(conn, check), container: container, cancel: cancel}
	d := s.developmentState()
	lock := d.lock(id)
	lock.Lock()
	admitErr := s.cfg.Control.Admit(string(id), func() error {
		if err := check(ctx); err != nil {
			return err
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.previews[id] != nil {
			return fmt.Errorf("%w: another desktop is hosting this session's preview", control.ErrOccupied)
		}
		d.previews[id] = p
		return nil
	})
	lock.Unlock()
	if admitErr != nil {
		return admitErr
	}
	p.Serve(ctx)
	cancel()
	lock.Lock()
	defer lock.Unlock()
	d.mu.Lock()
	if d.previews[id] == p {
		delete(d.previews, id)
	}
	d.mu.Unlock()
	if _, err := s.cfg.Control.RevokeSurface(string(id), browserSurface(p.Session()), func() error { return nil }); err != nil && !errors.Is(err, control.ErrStale) {
		slog.Warn("revoke disconnected desktop preview", "run", id, "error", err)
	}
	return nil
}
