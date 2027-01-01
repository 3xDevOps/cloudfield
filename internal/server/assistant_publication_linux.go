package server

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type installations struct {
	InstallController
	server   *Server
	db       *sql.DB
	objects  *artifact.Folder
	installs *assistant.EnvironmentInstalls
	editors  installWorkers
	scratch  string
	dispatch sync.Mutex
}

var errInstallScope = errors.New("Environment publication unavailable")

func (c InstallController) prepare(ctx context.Context, s *Server, cfg *Config, objects *artifact.Folder) (*installations, error) {
	if !cfg.AssistantSandbox || !cfg.DurableCommits || objects == nil || cfg.Workers == nil || cfg.Workers.Joined ||
		cfg.Workers.LaunchEnvironment != nil || cfg.Workers.CheckEnvironment != nil ||
		c.team == "" || cfg.Workers.Team != c.team {
		return nil, errInstallScope
	}
	workers := *cfg.Workers
	i := &installations{InstallController: c, server: s, objects: objects}
	if c.workerEditors {
		editors, ok := any(s).(installWorkers)
		if !ok || !cfg.ControllerOnly || cfg.DataDir == "" {
			return nil, errInstallScope
		}
		i.bindEditors(editors, cfg.DataDir)
	}
	workers.LaunchEnvironment = i.launchEnvironment
	workers.CheckEnvironment = i.checkEnvironment
	if err := workers.PublishOnLaunch(i.resolve); err != nil {
		return nil, err
	}
	if _, _, err := s.db.MembershipHistory(ctx, nil); err != nil {
		return nil, err
	}
	err := s.db.AttachDraftJournal(ctx, func(db *sql.DB) error {
		if _, err := db.ExecContext(ctx, installTables); err != nil {
			return err
		}
		i.db = db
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

func (i *installations) resolve(ctx context.Context, run, image string) (WorkerPublication, error) {
	if i.grants.RequestLaunch != nil {
		if err := i.requestLaunch(ctx, run, image); err != nil {
			return WorkerPublication{}, err
		}
	}
	tx, err := i.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return WorkerPublication{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var g InstallLaunchGrant
	if err = i.readGrant(ctx, tx, "launch", run, &g); err != nil {
		return WorkerPublication{}, err
	}
	l := g.Launch
	if l.Pin.Session != run || g.Image != image {
		return WorkerPublication{}, errInstallScope
	}
	if err = i.checkLaunch(ctx, tx, g); err != nil {
		return WorkerPublication{}, err
	}
	if err = tx.Commit(); err != nil {
		return WorkerPublication{}, err
	}
	publisher, err := i.publisher(ctx, l.Edit, g)
	if err != nil {
		return WorkerPublication{}, err
	}
	return WorkerPublication{Publisher: publisher, Launch: l, ImageDigest: g.ImageDigest,
		Check: func(ctx context.Context, out draft.Result) error {
			return i.checkStage(ctx, g, out)
		},
		afterPin: func() {
			if i.server.assistant != nil {
				i.server.assistant.InstallChanged(domain.MemberID(l.Edit.Member))
			}
		},
	}, nil
}

func (i *installations) publisher(ctx context.Context, edit draftterminal.Edit, g InstallLaunchGrant) (draftterminal.Publisher, error) {
	if edit.Team != i.team || edit.Cluster != i.cluster || edit.Member == "" {
		return draftterminal.Publisher{}, errInstallScope
	}
	return i.installs.Publisher(ctx, edit, i.objects, i.current, installPublications{i.grants.Images, i, g})
}

type installPublications struct {
	InstallImages
	installs *installations
	grant    InstallLaunchGrant
}

func (p installPublications) Authorize(ctx context.Context, tx *sql.Tx, r draft.Request) error {
	l := p.grant.Launch
	finish := r == l.Finish && r.Action == "finish" && !p.grant.AllowPrevious
	if (r != l.Pin && !finish) || r.Expires <= time.Now().Unix() {
		return errInstallScope
	}
	var live InstallLaunchGrant
	if err := p.installs.readGrant(ctx, tx, "launch", l.Pin.Session, &live); err != nil {
		return err
	}
	if finish && p.installs.editors != nil {
		_, c, err := p.installs.approvedFinish(ctx, tx, l.Edit)
		if err != nil {
			return err
		}
		if c.Request != r {
			return errInstallScope
		}
	}
	if live != p.grant {
		return errInstallScope
	}
	return p.installs.checkLaunch(ctx, tx, live)
}

func (p installPublications) AuthorizePrevious(ctx context.Context, tx *sql.Tx, r draft.Request) error {
	if !p.grant.AllowPrevious || r != p.grant.Launch.Pin {
		return errInstallScope
	}
	return p.Authorize(ctx, tx, r)
}

func (p installPublications) checkPin(ctx context.Context, tx *sql.Tx, r draft.Request, out draft.Result) error {
	l := p.grant.Launch
	if r != l.Pin || out.Operation != r.Operation || out.Digest != p.grant.ImageDigest {
		return errInstallScope
	}
	if err := p.Authorize(ctx, tx, r); err != nil {
		return err
	}
	return p.installs.installs.CheckPublication(ctx, tx, l.Edit, out)
}

func (p installPublications) Program(ctx context.Context, tx *sql.Tx, r draft.Request, out draft.Result, snapshot *draft.Snapshot) (draft.Publication, string, error) {
	if err := p.checkPin(ctx, tx, r, out); err != nil {
		return draft.Publication{}, "", err
	}
	pub, path, err := p.InstallImages.Program(ctx, tx, r, out, snapshot)
	if err == nil {
		err = p.checkPin(ctx, tx, r, out)
	}
	return pub, path, err
}

func (i *installations) checkStage(ctx context.Context, g InstallLaunchGrant, out draft.Result) error {
	tx, err := i.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	source := installPublications{i.grants.Images, i, g}
	if err = source.checkPin(ctx, tx, g.Launch.Pin, out); err != nil {
		return err
	}
	return tx.Commit()
}

func (i *installations) interrupt(ctx context.Context, tx *sql.Tx, original, stop draft.Request) (assistant.InterruptGrant, error) {
	if i.editors != nil {
		if _, err := ReadInstallInterrupt(ctx, tx, original, stop); err != nil {
			return assistant.InterruptGrant{}, err
		}
	}
	if _, err := i.checkIdentity(ctx, tx, interruptAuthority(stop)); err != nil {
		return assistant.InterruptGrant{}, err
	}
	return i.grants.Released(ctx, tx, original, stop)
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
	i.dispatch.Lock()
	defer i.dispatch.Unlock()
	return i.reserveInstall(ctx, edit)
}

func (i *installations) reserveInstall(ctx context.Context, edit draftterminal.Edit) (assistant.InstallJob, draftterminal.Journal, error) {
	p, err := i.publisher(ctx, edit, InstallLaunchGrant{})
	if err != nil {
		return assistant.InstallJob{}, nil, err
	}
	reserve := i.reserve
	if i.editors != nil {
		reserve, err = i.holdEditor(ctx, edit)
		if err != nil {
			return assistant.InstallJob{}, nil, err
		}
	}
	job, err := i.installs.Reserve(ctx, edit, reserve)
	if err != nil {
		return assistant.InstallJob{}, nil, err
	}
	return job, p.Journal, nil
}

// InterruptInstall retires a failed edit only after the controller fences
// the former editor. This path never supplies a publication.
func (s *Server) InterruptInstall(ctx context.Context, edit draftterminal.Edit, stop draft.Request) (draft.Result, error) {
	i := s.installs
	if i == nil || edit.Cluster != i.cluster || edit.Team != i.team || stop.Owner != edit.Owner {
		return draft.Result{}, errInstallScope
	}
	result, err := i.installs.Interrupt(ctx, edit, stop, i.interrupt)
	if err == nil && !result.Replayed {
		s.assistant.InstallChanged(domain.MemberID(edit.Member))
	}
	return result, err
}
