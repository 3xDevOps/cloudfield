package server

import (
	"context"
	"database/sql"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

// InstallWitness comes from the controller's current independent read of
// membership, its writer and the grant for this session. The local journal
// supplies the membership sequence after checking the binding in tx.
type InstallWitness struct {
	Access           assistant.InstallAccess
	Subject          string
	Binding          store.Membership
	WriterGeneration int64
}

type InstallLaunch struct {
	Launch      draftterminal.Launch
	ImageDigest string
	Stage       func(context.Context, draft.Result, vmimage.Disk) error
}

// InstallController is supplied by the trusted controller. Observe must
// reject a stale observation or an inactive writer. Reserve must fence the
// editor in tx and deduplicate the operation before any work is issued.
// Current and Source independently authorize the capture and each launch.
type InstallController struct {
	Cluster            string
	Observe            func(context.Context, *sql.Tx, domain.MemberID) (InstallWitness, error)
	Reserve            func(context.Context, *sql.Tx, assistant.InstallJob) error
	AuthorizeInterrupt assistant.AuthorizeInterrupt
	Current            draftterminal.Current
	Source             draftterminal.Publications
	Resolve            func(context.Context, string, string) (InstallLaunch, error)
}

type installations struct {
	controller InstallController
	team       string
	objects    *artifact.Folder
	installs   *assistant.EnvironmentInstalls
}

var errInstallScope = errors.New("Environment publication unavailable")

func (i *installations) access(ctx context.Context, tx *sql.Tx, member domain.MemberID) (assistant.InstallAccess, error) {
	w, err := i.controller.Observe(ctx, tx, member)
	if err != nil {
		return assistant.InstallAccess{}, err
	}
	a := w.Access
	if a.Cluster != i.controller.Cluster || a.Team != i.team || a.Member != member || a.Session == "" || !a.Granted ||
		a.OutsideRead || a.ControllerRevision <= 0 || a.ControllerRevision != w.WriterGeneration || a.PermissionRevision <= 0 {
		return assistant.InstallAccess{}, assistant.ErrInstallDenied
	}
	seq, err := store.MembershipRevisionTx(ctx, tx, member, "github", w.Subject, w.Binding)
	if errors.Is(err, store.ErrMembershipUncertain) {
		return assistant.InstallAccess{}, assistant.ErrInstallDenied
	}
	if err != nil {
		return assistant.InstallAccess{}, err
	}
	if a.MembershipRevision != 0 && a.MembershipRevision != seq {
		return assistant.InstallAccess{}, assistant.ErrInstallDenied
	}
	a.MembershipRevision = seq
	return a, nil
}

func (c InstallController) prepare(ctx context.Context, s *Server, cfg *Config, objects *artifact.Folder) (*installations, error) {
	if !cfg.AssistantSandbox || !cfg.DurableCommits || objects == nil || cfg.Workers == nil || cfg.Workers.Joined ||
		c.Cluster == "" || c.Observe == nil || c.Reserve == nil || c.AuthorizeInterrupt == nil || c.Current == nil || c.Source == nil || c.Resolve == nil {
		return nil, errInstallScope
	}
	workers := *cfg.Workers
	i := &installations{controller: c, team: workers.Team, objects: objects}
	err := workers.PublishOnLaunch(func(ctx context.Context, run, image string) (WorkerPublication, error) {
		p, err := c.Resolve(ctx, run, image)
		if err != nil {
			return WorkerPublication{}, err
		}
		edit := p.Launch.Edit
		if edit.Owner != p.Launch.Pin.Owner || edit.Draft != p.Launch.Pin.Draft || p.Launch.Pin.Session != run || p.Stage == nil {
			return WorkerPublication{}, errInstallScope
		}
		publisher, err := i.publisher(ctx, edit)
		if err != nil {
			return WorkerPublication{}, err
		}
		return WorkerPublication{Publisher: publisher, Launch: p.Launch, ImageDigest: p.ImageDigest, Stage: p.Stage,
			afterPin: func() {
				if s.assistant != nil {
					s.assistant.InstallChanged(domain.MemberID(edit.Member))
				}
			}}, nil
	})
	if err != nil {
		return nil, err
	}
	if _, _, err = s.db.MembershipHistory(ctx, nil); err != nil {
		return nil, err
	}
	err = s.db.AttachDraftJournal(ctx, func(db *sql.DB) error {
		var openErr error
		i.installs, openErr = assistant.NewEnvironmentInstalls(ctx, db, i.access)
		return openErr
	})
	if err != nil {
		return nil, err
	}
	cfg.Workers = &workers
	return i, nil
}

func (i *installations) publisher(ctx context.Context, edit draftterminal.Edit) (draftterminal.Publisher, error) {
	c := i.controller
	if edit.Team != i.team || edit.Cluster != c.Cluster || edit.Member == "" {
		return draftterminal.Publisher{}, errInstallScope
	}
	return i.installs.Publisher(ctx, edit, i.objects, c.Current, installPublications{c.Source, i, edit.Owner})
}

// A pinned launch can skip completion. It still needs a current member
// and writer in addition to the launch authorization from Publications.
type installPublications struct {
	draftterminal.Publications
	installs *installations
	owner    draft.Owner
}

func (p installPublications) Authorize(ctx context.Context, tx *sql.Tx, r draft.Request) error {
	if r.Owner != p.owner {
		return errInstallScope
	}
	access, err := p.installs.access(ctx, tx, domain.MemberID(r.Member))
	if err != nil {
		return err
	}
	if r.MembershipRevision != access.MembershipRevision || r.ControllerRevision != access.ControllerRevision {
		return errInstallScope
	}
	return p.Publications.Authorize(ctx, tx, r)
}

// RequestInstall proposes an installation from the authenticated Assistant
// turn. Only a separate decision from the member can create a job.
func (s *Server) RequestInstall(ctx context.Context, actor domain.MemberID, r assistant.InstallRequest) (*protocol.AssistantConfirmation, error) {
	if !r.Persistent {
		return nil, nil
	}
	if s.installs == nil {
		return nil, errInstallScope
	}
	return s.assistant.RequestInstall(ctx, actor, r)
}

// ReserveInstall gives the editor its approved work and capture journal.
// Every journal operation rechecks the writer and the exact edit.
func (s *Server) ReserveInstall(ctx context.Context, edit draftterminal.Edit) (assistant.InstallJob, draftterminal.Journal, error) {
	i := s.installs
	if i == nil {
		return assistant.InstallJob{}, nil, errInstallScope
	}
	p, err := i.publisher(ctx, edit)
	if err != nil {
		return assistant.InstallJob{}, nil, err
	}
	job, err := i.installs.Reserve(ctx, edit, i.controller.Reserve)
	if err != nil {
		return assistant.InstallJob{}, nil, err
	}
	return job, p.Journal, nil
}

// InterruptInstall retires a failed edit only after the controller fences
// the former editor. This path never supplies a publication.
func (s *Server) InterruptInstall(ctx context.Context, edit draftterminal.Edit, stop draft.Request) (draft.Result, error) {
	i := s.installs
	if i == nil || edit.Cluster != i.controller.Cluster || edit.Team != i.team || stop.Owner != edit.Owner {
		return draft.Result{}, errInstallScope
	}
	result, err := i.installs.Interrupt(ctx, edit, stop, i.controller.AuthorizeInterrupt)
	if err == nil && !result.Replayed {
		s.assistant.InstallChanged(domain.MemberID(edit.Member))
	}
	return result, err
}
