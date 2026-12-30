package server

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/draftinstall"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

var _ EditorWorkers = (*Server)(nil)

func (s *Server) editorWorkers() (*workerSessions, error) {
	w, _ := s.workers.(*workerSessions)
	if wrapped, ok := s.workers.(signInWorkers); ok {
		w = wrapped.workerSessions
	}
	if w == nil || w.workers == nil || w.placer == nil || w.joined || w.sandboxImage == "" || s.installs == nil || s.installs.db == nil || s.installs.team != w.placing.Team {
		return nil, errInstallScope
	}
	return w, nil
}

func (s *workerSessions) editorSpec(job assistant.InstallJob) (*hostpb.HostSpec, error) {
	kind, _ := vmkind.WorkerSandbox(job.Edit.Session)
	if kind != vmkind.Terminal || job.Edit.Team != s.placing.Team || job.Edit.Member == "" || job.Edit.Operation == "" || s.sandboxImage == "" {
		return nil, errInstallScope
	}
	command, err := draftinstall.Command(job.Package, job.Version, job.Digest)
	if err != nil {
		return nil, err
	}
	return &hostpb.HostSpec{Image: s.sandboxImage, User: draftinstall.User, WorkingDir: "/draft", StateDisk: true, Command: command,
		CpuLimit: 1, MemoryLimitBytes: 1 << 30, PidsLimit: 512}, nil
}

func (s *workerSessions) editorReservation(job assistant.InstallJob, generation int64) (workerplacement.Reservation, error) {
	spec, err := s.editorSpec(job)
	if err != nil {
		return workerplacement.Reservation{}, err
	}
	sum, err := workerplacement.SpecSum(spec)
	if err != nil {
		return workerplacement.Reservation{}, err
	}
	r, ok, err := s.placer.Reservation(job.Edit.Session, generation)
	if err != nil {
		return workerplacement.Reservation{}, err
	}
	if !ok || r.Request.Kind != string(vmkind.Terminal) || !r.Held || !vmimage.ValidDigest(r.HoldID) || r.Worker == "" || r.Seq <= 0 ||
		!vmimage.ValidDigest(r.OrderRef) || r.Request.CreateID == "" || r.Spec != sum || r.ImageDigest != "" {
		return workerplacement.Reservation{}, errInstallScope
	}
	return r, nil
}

func editorWant(session, class string, generation int64, end time.Time) workerplacement.Want {
	return workerplacement.Want{Session: session, Generation: generation, Kind: vmkind.Terminal, Class: class, EndBy: end}
}

// Select obtains only a hold. Creating a VM requires the committed job.
func (s *Server) holdEditor(ctx context.Context, job assistant.InstallJob, generation int64) (workerplacement.Reservation, error) {
	w, err := s.editorWorkers()
	if err != nil {
		return workerplacement.Reservation{}, err
	}
	spec, err := w.editorSpec(job)
	if err != nil {
		return workerplacement.Reservation{}, err
	}
	if job.Edit.Cluster != s.installs.cluster || generation < 1 {
		return workerplacement.Reservation{}, errInstallScope
	}
	now := time.Now()
	end := now.Add(w.lifetime)
	old, ok, err := w.placer.Reservation(job.Edit.Session, generation)
	if err != nil {
		return workerplacement.Reservation{}, err
	}
	if ok {
		end = old.Request.EndBy.Time
	}
	if !end.After(now) || generation == 1 && job.Edit.Expires <= now.Unix() {
		return workerplacement.Reservation{}, errInstallScope
	}
	r, err := w.placer.Select(ctx, editorWant(job.Edit.Session, w.class, generation, end), spec)
	if err != nil {
		return workerplacement.Reservation{}, err
	}
	if !r.Held || r.HoldID == "" || r.Closed || r.Create.State != "" {
		return workerplacement.Reservation{}, errInstallScope
	}
	if err = w.eligible(ctx, r.Worker); err != nil {
		return workerplacement.Reservation{}, err
	}
	return r, nil
}

func (s *Server) ReserveEditor(ctx context.Context, job assistant.InstallJob) (EditorRoute, error) {
	r, err := s.holdEditor(ctx, job, 1)
	if err != nil {
		return EditorRoute{}, err
	}
	return EditorRoute{WorkerCreate: createOf(r), Wake: 1}, nil
}

func editorReservationSource(r workerplacement.Reservation) workerrecovery.Session {
	return workerrecovery.Session{Team: r.Request.Team, Worker: r.Worker, Run: domain.RunID(r.Request.Session), Generation: r.Request.Generation}
}

func (s *Server) CheckEditor(ctx context.Context, tx *sql.Tx, job assistant.InstallJob, route EditorRoute, t draftterminal.Transfer) (int64, error) {
	w, err := s.editorWorkers()
	if err != nil {
		return 0, err
	}
	if tx == nil || job.Edit.Cluster != s.installs.cluster || route.Generation != 1 || route.Wake == 0 {
		return 0, errInstallScope
	}
	r, err := w.editorReservation(job, route.Generation)
	if err != nil {
		return 0, err
	}
	if createOf(r) != route.WorkerCreate {
		return 0, errInstallScope
	}
	if t == (draftterminal.Transfer{}) {
		if route.Sequence != 0 || route.Point != (artifact.Point{}) || route.Wake != 1 && r.Boot.State != hostcall.StatusDone ||
			r.Closed && r.Create.State != workerplacement.Sent && r.Create.State != hostcall.StatusDone || !r.Request.EndBy.After(time.Now()) {
			return 0, errInstallScope
		}
		if _, err = w.assignedOrder(r); err != nil {
			return 0, err
		}
		return 0, w.eligible(ctx, r.Worker)
	}
	e, removed, err := readEditorCapture(ctx, tx, job.Edit)
	if err != nil {
		return 0, err
	}
	p := t.Point
	p.Manifest = artifact.Digest{}
	if t.Version != 1 || t.Edit != editorEdit(job.Edit) || t.Target.Source != editorReservationSource(r) || p != e.Point ||
		e.Reservation != r || e.Wake != route.Wake || route.Sequence != 0 && (route.Sequence != e.Sequence || route.Point != t.Point) {
		return 0, errInstallScope
	}
	if t.Target.Worker != "" || t.Target.Generation != 0 {
		dest, destErr := w.editorReservation(job, t.Target.Generation)
		if destErr != nil {
			return 0, destErr
		}
		if !removed || dest.Worker != t.Target.Worker || dest.Worker == r.Worker || t.Target.Generation != route.Generation+1 ||
			dest.Closed || dest.Create.State != "" || !dest.Request.EndBy.After(time.Now()) {
			return 0, errInstallScope
		}
		if _, err = w.assignedOrder(dest); err != nil {
			return 0, err
		}
		if err = w.eligible(ctx, dest.Worker); err != nil {
			return 0, err
		}
	}
	return e.Sequence, nil
}

func (i *installations) liveEditor(ctx context.Context, job assistant.InstallJob, route EditorRoute) error {
	tx, err := i.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = i.checkEditorRoute(ctx, tx, job, route); err != nil {
		return err
	}
	if _, err = i.server.CheckEditor(ctx, tx, job, route, draftterminal.Transfer{}); err != nil {
		return err
	}
	return tx.Commit()
}

func editorReply(reply *hostpb.CallReply, id string, err error) error {
	if err != nil {
		return err
	}
	if id == "" || reply.GetOpId() != id || reply.GetStatus() != hostcall.StatusDone {
		return errors.New("worker editor call was not confirmed")
	}
	return nil
}

func (s *Server) RunEditor(ctx context.Context, job assistant.InstallJob, route EditorRoute) (artifact.Point, io.ReadCloser, error) {
	var none artifact.Point
	w, err := s.editorWorkers()
	if err != nil {
		return none, nil, err
	}
	r, err := w.editorReservation(job, route.Generation)
	if err != nil {
		return none, nil, err
	}
	check := func(ctx context.Context, current workerplacement.Reservation) error {
		if installDestination(current) != installDestination(r) || createOf(current) != route.WorkerCreate {
			return errInstallScope
		}
		return s.installs.liveEditor(ctx, job, route)
	}
	if err = check(ctx, r); err != nil {
		return none, nil, err
	}
	ctx = withSandboxCheck(ctx, check)
	if r.Create.State == "" {
		src := editorReservationSource(r)
		order, still, stageErr := w.staging(src.Run, r)
		if stageErr != nil {
			return none, nil, stageErr
		}
		dst := workerrecovery.Target{Source: src, Worker: r.Worker, Generation: route.Generation}
		stage := sshd.Replacement{Links: w.control.Links, Scope: w.scope, Order: order, Dst: dst, Create: route.CreateID,
			Check: func(ctx context.Context) error {
				if stillErr := still(ctx); stillErr != nil {
					return stillErr
				}
				return check(ctx, r)
			}}
		if err = stage.StageDraft(ctx, nil); err != nil {
			return none, nil, err
		}
	}
	// An expired create cannot leave again. A lost answer can still
	// be settled by the selected worker's VM and exact create record.
	if r.Create.State == workerplacement.Sent && r.Expired(time.Now()) {
		if err = w.madeWhole(ctx, r); err != nil {
			return none, nil, err
		}
		if r, err = w.placer.Settle(route.Session, route.Generation); err != nil {
			return none, nil, err
		}
	}
	if r.Create.State != hostcall.StatusDone {
		spec, specErr := w.editorSpec(job)
		if specErr != nil {
			return none, nil, specErr
		}
		reply, callErr := w.placer.Create(ctx, editorWant(route.Session, w.class, route.Generation, r.Request.EndBy.Time), spec)
		if err = editorReply(reply, r.Create.ID, callErr); err != nil {
			return none, nil, err
		}
	}
	if r.Boot.State != hostcall.StatusDone {
		reply, callErr := w.placer.FirstBoot(ctx, route.Session, route.Generation)
		if callErr != nil {
			return none, nil, callErr
		}
		r, err = w.made(route.Session, route.Generation)
		if err != nil {
			return none, nil, err
		}
		if err = editorReply(reply, r.Boot.ID, nil); err != nil {
			return none, nil, err
		}
	}
	if r.Boot.State != hostcall.StatusDone || createOf(r) != route.WorkerCreate {
		return none, nil, errInstallScope
	}
	return s.installs.captureEditor(ctx, w, job, route, r)
}
