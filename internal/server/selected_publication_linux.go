package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

type installSelection struct {
	Grant  InstallLaunchGrant
	Result draft.Result
	Disk   vmimage.ProgramVersion
}

// InstallPin supplies the image resolver with the committed publication.
// It never creates a pin or grants access to a worker.
func (s *Server) InstallPin(ctx context.Context, run, image string) (draft.Request, draft.Result, error) {
	if s.installs == nil || image == "" {
		return draft.Request{}, draft.Result{}, errInstallScope
	}
	p, err := s.installs.selection(ctx, run)
	if err != nil {
		return draft.Request{}, draft.Result{}, err
	}
	if p.Grant.Image != image {
		return draft.Request{}, draft.Result{}, errInstallScope
	}
	return p.Grant.Launch.Pin, p.Result, nil
}

func (i *installations) selection(ctx context.Context, run string) (installSelection, error) {
	tx, err := i.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return installSelection{}, err
	}
	defer func() { _ = tx.Rollback() }()
	p, err := i.readSelection(ctx, tx, run)
	if err != nil {
		return installSelection{}, err
	}
	return p, p.commit(tx)
}

func (i *installations) readSelection(ctx context.Context, tx *sql.Tx, run string) (installSelection, error) {
	var p installSelection
	if err := i.readGrant(ctx, tx, "launch", run, &p.Grant); err != nil {
		return installSelection{}, err
	}
	pin := p.Grant.Launch.Pin
	if pin.Session != run {
		return installSelection{}, errInstallScope
	}
	var err error
	p.Result, p.Disk, err = draft.SelectedProgram(ctx, tx, pin)
	if err != nil {
		return installSelection{}, err
	}
	source := installPublications{i.grants.Images, i, p.Grant}
	if err = source.checkPin(ctx, tx, pin, p.Result); err != nil {
		return installSelection{}, err
	}
	return p, nil
}

// The create window opens after staging. The call state and revision
// advance on retries, including first boot of an already created VM.
func installDestination(r workerplacement.Reservation) workerplacement.Reservation {
	r.Request.IssuedAt, r.Request.CreateBy = signed.Time{}, signed.Time{}
	r.Revision, r.Closed, r.Create.State, r.Boot = 0, false, "", workerplacement.Call{}
	return r
}

func (i *installations) currentDestination(r workerplacement.Reservation, stage bool) error {
	q := r.Request
	if q.Kind != string(vmkind.Session) || q.Team != i.team || q.Session == "" || q.Generation <= 0 ||
		q.CreateID == "" || !r.Held || !vmimage.ValidDigest(r.HoldID) || r.Worker == "" || r.Seq <= 0 ||
		!vmimage.ValidDigest(r.OrderRef) || !vmimage.ValidDigest(r.Spec) {
		return errInstallScope
	}
	active, _ := i.server.workers.(*workerSessions)
	if wrapped, ok := i.server.workers.(signInWorkers); ok {
		active = wrapped.workerSessions
	}
	if active == nil || active.workers == nil || active.placer == nil || active.joined {
		return errInstallScope
	}
	live, ok, err := active.placer.Reservation(q.Session, q.Generation)
	if err != nil {
		return err
	}
	now := time.Now()
	if !ok || installDestination(live) != installDestination(r) || !live.Request.EndBy.After(now) ||
		stage && live.Create.State != "" || live.Expired(now) && live.Create.State != hostcall.StatusDone {
		return errInstallScope
	}
	return nil
}

// Bind the grant and both disk versions once per destination, so a retry
// or first boot without the original spec cannot use a different selection.
func (i *installations) destination(ctx context.Context, r workerplacement.Reservation, staging *installSelection, bind bool) error {
	tx, err := i.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: !bind})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	p, err := i.readSelection(ctx, tx, r.Request.Session)
	if err != nil {
		return err
	}
	if staging != nil && *staging != p {
		return errInstallScope
	}
	if err = i.currentDestination(r, staging != nil); err != nil {
		return err
	}
	if err = matchInstallDestination(ctx, tx, r, p, bind); err != nil {
		return err
	}
	return p.commit(tx)
}

func matchInstallDestination(ctx context.Context, tx *sql.Tx, r workerplacement.Reservation, p installSelection, bind bool) error {
	raw, err := json.Marshal(struct {
		Worker    workerplacement.Reservation
		Selection installSelection
	}{installDestination(r), p})
	if err != nil {
		return err
	}
	digest := sha256.Sum256(raw)
	args := []any{r.Request.Session, r.Request.Generation, digest[:]}
	if bind {
		if _, err = tx.ExecContext(ctx, "INSERT INTO install_destinations VALUES(?,?,?) ON CONFLICT DO NOTHING", args...); err != nil {
			return err
		}
	}
	var n int
	return tx.QueryRowContext(ctx, "SELECT 1 FROM install_destinations WHERE session=? AND generation=? AND selection=?", args...).Scan(&n)
}

func (p installSelection) commit(tx *sql.Tx) error {
	if p.Grant.Launch.Pin.Expires <= time.Now().Unix() {
		return errInstallScope
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if p.Grant.Launch.Pin.Expires <= time.Now().Unix() {
		return errInstallScope
	}
	return nil
}

func (i *installations) checkEnvironment(ctx context.Context, r workerplacement.Reservation) error {
	return i.destination(ctx, r, nil, false)
}

func (i *installations) launchEnvironment(ctx context.Context, r workerplacement.Reservation, image, digest string) (WorkerEnvironment, error) {
	if err := i.currentDestination(r, true); err != nil {
		return WorkerEnvironment{}, err
	}
	p, err := i.selection(ctx, r.Request.Session)
	if err != nil {
		return WorkerEnvironment{}, err
	}
	if p.Grant.Image != image || p.Grant.ImageDigest != digest {
		return WorkerEnvironment{}, errInstallScope
	}
	l := p.Grant.Launch
	raw, err := i.grants.Images.OpenImage(ctx, l.Pin, p.Result)
	if err != nil {
		return WorkerEnvironment{}, err
	}
	size, err := vmimage.CheckRawDisk(ctx, raw, digest)
	if err != nil {
		_ = raw.Close()
		return WorkerEnvironment{}, err
	}
	program, err := vmimage.OpenPinnedProgram(ctx, l.Dir, p.Disk)
	if err != nil {
		_ = raw.Close()
		return WorkerEnvironment{}, err
	}
	check := func(ctx context.Context) error {
		return i.destination(ctx, r, &p, false)
	}
	if err = i.destination(ctx, r, &p, true); err != nil {
		_ = raw.Close()
		_ = program.Close()
		return WorkerEnvironment{}, err
	}
	return WorkerEnvironment{
		Member: l.Pin.Member, Generation: p.Disk.Generation,
		ImageDigest: digest, ProgramDigest: p.Disk.Digest,
		Image: raw, Program: program, ImageSize: size, ProgramSize: p.Disk.Size, Check: check,
	}, nil
}
