package server

import (
	"context"
	"errors"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

// WorkerPublication resolves the authorized owner, launch and expected raw
// image for a session. Stage must recheck launch authority and stage the
// program disk on the selected worker, idempotently for the exact pin.
type WorkerPublication struct {
	afterPin    func()
	Publisher   draftterminal.Publisher
	Launch      draftterminal.Launch
	ImageDigest string
	Stage       func(context.Context, draft.Result, vmimage.Disk) error
}

type WorkerPublicationError struct {
	Result draft.Result
}

func (e *WorkerPublicationError) Error() string { return "environment publication unavailable" }

// PublishOnLaunch opts a controller into automatic publication. Resolve
// must bind the requested image to the session's own grant, including on
// retries. The existing Environment resolver independently checks the
// worker's staged image. A local program pin alone cannot authorize a boot.
func (w *WorkerSessions) PublishOnLaunch(resolve func(context.Context, string, string) (WorkerPublication, error)) error {
	if w.Team == "" || w.Environment == nil || resolve == nil {
		return errors.New("missing worker publication resources")
	}
	environment, team := w.Environment, w.Team
	w.Environment = func(ctx context.Context, run, image string) (string, error) {
		p, err := resolve(ctx, run, image)
		if err != nil {
			return "", err
		}
		if run == "" || image == "" || p.Stage == nil || p.Launch.Pin.Session != run || p.Launch.Pin.Team != team {
			return "", errors.New("worker publication mismatch")
		}
		out, disk, err := p.Publisher.Pin(ctx, p.Launch, p.ImageDigest)
		if err != nil {
			return "", err
		}
		if p.afterPin != nil && (out.Status == "pinned" || out.Status == "failed") {
			p.afterPin()
		}
		if out.Status != "pinned" || disk.Path == "" {
			return "", &WorkerPublicationError{Result: out}
		}
		digest, err := environment(ctx, run, image)
		if err != nil {
			return "", err
		}
		if digest != out.Digest || p.Launch.Pin.Expires <= time.Now().Unix() {
			return "", errors.New("worker publication mismatch")
		}
		if err := p.Stage(ctx, out, disk); err != nil {
			return "", err
		}
		if p.Launch.Pin.Expires <= time.Now().Unix() {
			return "", errors.New("draft request expired")
		}
		return digest, nil
	}
	return nil
}
