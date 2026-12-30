package server

import (
	"context"
	"database/sql"
	"io"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

func (i *installations) retainInstall(ctx context.Context, edit draftterminal.Edit, source workerrecovery.Session, point artifact.Point, disk io.Reader) (draftterminal.Transfer, error) {
	p, err := i.publisher(ctx, edit, InstallLaunchGrant{})
	if err != nil {
		return draftterminal.Transfer{}, err
	}
	a := draftterminal.Adapter{Owner: edit.Owner, Objects: i.objects, Journal: p.Journal}
	t := draftterminal.Transfer{Version: 1, Edit: edit, Target: workerrecovery.Target{Source: source}, Point: point}
	return a.Retain(ctx, t, disk)
}

func (i *installations) stageInstall(ctx context.Context, edit draftterminal.Edit, target workerrecovery.Target, scratch string, install workerrecovery.Install) error {
	p, err := i.publisher(ctx, edit, InstallLaunchGrant{})
	if err != nil {
		return err
	}
	t, err := p.Journal.Latest(ctx, edit)
	if err != nil {
		return err
	}
	if t.Target.Source != target.Source {
		return errInstallScope
	}
	t.Target = target
	a := draftterminal.Adapter{Owner: edit.Owner, Objects: i.objects, Journal: p.Journal, Scratch: scratch}
	return a.Stage(ctx, t, install)
}

// RetainedInstall gives the image collector a clean capture of a pending
// installation. Publication rechecks the point and the completion grant.
func (s *Server) RetainedInstall(ctx context.Context, edit draftterminal.Edit) (draftterminal.Transfer, error) {
	i := s.installs
	if i == nil {
		return draftterminal.Transfer{}, errInstallScope
	}
	p, err := i.publisher(ctx, edit, InstallLaunchGrant{})
	if err != nil {
		return draftterminal.Transfer{}, err
	}
	return p.Journal.Publishable(ctx, edit, func(ctx context.Context, tx *sql.Tx, r draft.Request) error {
		job, err := i.installs.Pickup(ctx, tx, edit)
		if err != nil {
			return err
		}
		if job.Edit != r {
			return errInstallScope
		}
		return nil
	})
}
