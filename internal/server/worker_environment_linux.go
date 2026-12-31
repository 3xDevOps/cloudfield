package server

import (
	"context"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
)

var errWorkerEnvironment = errors.New("worker environment selection unavailable")

type sandboxCheckKey struct{}

func withSandboxCheck(ctx context.Context, check func(context.Context, workerplacement.Reservation) error) context.Context {
	return context.WithValue(ctx, sandboxCheckKey{}, check)
}

// First boot has no spec. A restart with publication disabled must still
// honor the requirement recorded when the create was reserved.
func (cfg WorkerSessions) environmentDispatch() func(context.Context, workerplacement.Reservation) error {
	if cfg.Joined {
		return nil
	}
	check := cfg.CheckEnvironment
	return func(ctx context.Context, r workerplacement.Reservation) error {
		if kind, ok := vmkind.WorkerSandbox(r.Request.Session); ok || r.Request.Kind == string(vmkind.Assistant) || r.Request.Kind == string(vmkind.Terminal) {
			live, _ := ctx.Value(sandboxCheckKey{}).(func(context.Context, workerplacement.Reservation) error)
			if !ok || cfg.SandboxImage == "" || live == nil || r.Request.Kind != string(kind) || !r.Held || r.HoldID == "" || r.ImageDigest != "" {
				return errWorkerEnvironment
			}
			return live(ctx, r)
		}
		if r.Request.Kind == string(vmkind.SignIn) || (check == nil && r.ImageDigest == "") {
			return nil
		}
		if check == nil || !vmimage.ValidDigest(r.ImageDigest) || !r.Held || r.HoldID == "" {
			return errWorkerEnvironment
		}
		return check(ctx, r)
	}
}

func (s *workerSessions) stageEnvironment(ctx context.Context, r workerplacement.Reservation, spec *hostpb.HostSpec, confirm func(context.Context) error) error {
	digest := spec.GetImageDigest()
	if s.joined || (s.launchEnvironment == nil && digest == "" && r.ImageDigest == "") {
		return nil
	}
	if s.launchEnvironment == nil || !r.Held || r.HoldID == "" || r.Create.State != "" || r.Request.Kind != string(vmkind.Session) ||
		!vmimage.ValidDigest(digest) || digest != r.ImageDigest || spec.GetImage() == "" || len(spec.GetCheckouts()) != 1 {
		return errWorkerEnvironment
	}
	sum, err := workerplacement.SpecSum(spec)
	if err != nil || sum != r.Spec {
		return workerplacement.ErrReserved
	}
	run := domain.RunID(r.Request.Session)
	order, reserved, err := s.staging(run, r)
	if err != nil {
		return err
	}
	current := func(ctx context.Context) error {
		if reserveErr := reserved(ctx); reserveErr != nil {
			return reserveErr
		}
		if confirm != nil {
			return confirm(ctx)
		}
		return s.eligible(ctx, r.Worker)
	}
	if err = current(ctx); err != nil {
		return err
	}
	disks, err := s.launchEnvironment(ctx, r, spec.GetImage(), digest)
	if disks.Image != nil {
		defer func() { _ = disks.Image.Close() }()
	}
	if disks.Program != nil {
		defer func() { _ = disks.Program.Close() }()
	}
	if err != nil {
		return err
	}
	if disks.Member == "" || disks.Generation == 0 || disks.ImageDigest != digest || !vmimage.ValidDigest(disks.ProgramDigest) ||
		disks.Check == nil || disks.Image == nil || disks.Program == nil {
		return errWorkerEnvironment
	}
	f := sshd.FirstCheckout{
		Links: s.control.Links, Scope: s.scope, Order: order, Run: run, Generation: r.Request.Generation,
		Create: r.Request.CreateID, Checkout: spec.GetCheckouts()[0],
		Check: func(ctx context.Context) error {
			if err := current(ctx); err != nil {
				return err
			}
			row, err := s.db.GetRun(ctx, run)
			if err != nil {
				return err
			}
			if string(row.MemberID) != disks.Member {
				return errWorkerEnvironment
			}
			return disks.Check(ctx)
		},
	}
	return f.SendEnvironment(ctx, disks.Member, disks.Generation,
		&linkwire.Image{Size: disks.ImageSize, Digest: digest}, &linkwire.Image{Size: disks.ProgramSize, Digest: disks.ProgramDigest},
		disks.Image, disks.Program)
}
