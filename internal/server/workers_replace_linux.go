//go:build linux

package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest/home"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/sshd"
	"github.com/3xDevOps/cloudfield/internal/workerplacement"
	"github.com/3xDevOps/cloudfield/internal/workerrecovery"
	"github.com/3xDevOps/cloudfield/internal/workerreplace"
)

// replacedSandbox is what this controller holds of the sandbox a session
// leaves: the reservation of its generation, the layout of the spec its
// create sent, and the home and sockets its streams were served.
type replacedSandbox struct {
	Worker      string
	Generation  int64
	Reservation workerplacement.Reservation
	// Stored reports whether Reservation was read from this controller's
	// own store for exactly Generation.
	Stored bool
	Layout string
	Files  *home.Config
	Ports  map[uint32]string
}

// checkReplacement is nil only where prepared, what a create of run at
// the generation of dst would send and serve, may take the place of src
// on the worker dst selected: src's create is stored as made on its
// worker under this controller's own statement, dst is the open
// reservation of a later generation on another worker for exactly
// prepared's spec, and prepared has src's layout, home and sockets. A
// create of dst that already left is taken only with sent, which is the
// check made again once the replacement began. It reads nothing and sends
// nothing: every input is the caller's own record, and none comes from a
// worker.
func checkReplacement(scope workerplacement.Scope, run domain.RunID, src replacedSandbox, dst workerplacement.Reservation, prepared vm.Prepared, sent bool) error {
	if _, err := madeCreate(src.Reservation, src.Stored, scope, run, src.Generation, src.Worker); err != nil {
		return fmt.Errorf("server: the sandbox to replace: %w", err)
	}
	q := dst.Request
	_, selected := dst.Statement()
	held := dst.Held && dst.HoldID != "" && dst.Worker != "" && q.IssuedAt.IsZero() && q.CreateBy.IsZero() && dst.Create.State == ""
	switch {
	case (!selected && !held) || dst.Closed || q.CreateID == "" || !sent && dst.Create.State != "":
		return fmt.Errorf("server: no open create that may still be sent is reserved to replace generation %d of session %s", src.Generation, run)
	case dst.Operator != scope.Operator || q.Cell != scope.Cell || q.Team != scope.Team || q.Controller != scope.Controller:
		return fmt.Errorf("server: the create reserved to replace generation %d of session %s is not this controller's", src.Generation, run)
	case q.Session != string(run) || q.Generation <= src.Generation || dst.Worker == src.Worker:
		return fmt.Errorf("server: the create reserved for session %s is no later generation on another worker than %s", run, src.Worker)
	case q.CreateID == src.Reservation.Request.CreateID:
		return fmt.Errorf("server: the create reserved to replace generation %d of session %s is that generation's own", src.Generation, run)
	}
	if prepared.Spec == nil {
		return errors.New("server: nothing was prepared for the replacement's create")
	}
	sum, err := workerplacement.SpecSum(prepared.Spec)
	if err != nil {
		return err
	}
	layout, err := vm.Layout(prepared.Spec)
	switch {
	case err != nil:
		return err
	case sum != dst.Spec:
		return fmt.Errorf("server: the replacement of session %s is not prepared with the spec its create is reserved for", run)
	case src.Layout == "" || layout != src.Layout || prepared.Layout != layout:
		return fmt.Errorf("server: the replacement of session %s would not be laid out as generation %d was", run, src.Generation)
	case !sameHome(prepared.Files, src.Files):
		return fmt.Errorf("server: the replacement of session %s would not be served the home generation %d was", run, src.Generation)
	case !maps.Equal(prepared.Ports, src.Ports):
		return fmt.Errorf("server: the replacement of session %s would not be served the sockets generation %d was", run, src.Generation)
	}
	return nil
}

var errNoReplacement = errors.New("server: this controller holds no proof that a worker is lost, so it replaces no session")

func createOf(r workerplacement.Reservation) WorkerCreate {
	return WorkerCreate{Worker: r.Worker, OrderRef: r.OrderRef, Session: r.Request.Session, Generation: r.Request.Generation, CreateID: r.Request.CreateID}
}

// source is the reservation this controller stored for the sandbox src,
// while it is a create of its own that was made on src's worker.
func (s *workerSessions) source(src workerrecovery.Session) (workerplacement.Reservation, error) {
	if src.Team != s.placing.Team {
		return workerplacement.Reservation{}, fmt.Errorf("server: session %s is of another team than this controller's", src.Run)
	}
	r, ok, err := s.placer.Reservation(string(src.Run), src.Generation)
	if err != nil {
		return workerplacement.Reservation{}, err
	}
	if _, err = madeCreate(r, ok, s.placing, src.Run, src.Generation, src.Worker); err != nil {
		return workerplacement.Reservation{}, fmt.Errorf("server: the sandbox to replace: %w", err)
	}
	return r, nil
}

// lost is workerlifecycle.Config.Lost: the loss is asked of the exact
// create this controller stored for src, and of nothing a worker said.
func (s *workerSessions) lost(ctx context.Context, src workerrecovery.Session) (time.Time, error) {
	if s.replace == nil {
		return time.Time{}, errNoReplacement
	}
	made, err := s.source(src)
	if err != nil {
		return time.Time{}, err
	}
	return s.replace.Loss(ctx, createOf(made))
}

// served is the home and the sockets the streams of generation of run on
// worker are served, as the streams' own record keeps them.
func (s *workerSessions) served(run string, generation int64, worker string) (*home.Config, map[uint32]string, error) {
	if s.routes == nil {
		return nil, nil, errors.New("server: no streams are served here")
	}
	s.routes.mu.Lock()
	defer s.routes.mu.Unlock()
	r, ok := s.routes.routes[run]
	if !ok || r.Generation != generation || r.Worker != worker {
		return nil, nil, fmt.Errorf("server: nothing is kept of what generation %d of session %s was served on %s", generation, run, worker)
	}
	return r.Files, maps.Clone(r.Sockets), nil
}

// replacement is workerlifecycle.Config.Replacement. It selects the
// worker of the next generation for exactly what was prepared for it,
// and returns a replacement only once that worker is shown to run this
// server's build, the prepared create matches the sandbox it replaces
// and the loss's authority confirmed the pair. The same is asked again
// before every step that sends and before the handover, then also for a
// create that already left.
func (s *workerSessions) replacement(ctx context.Context, src workerrecovery.Session, lostAt time.Time) (workerrecovery.Target, workerreplace.Replacement, error) {
	none, nothing := workerrecovery.Target{}, workerreplace.Replacement{}
	if s.replace == nil {
		return none, nothing, errNoReplacement
	}
	made, err := s.source(src)
	if err != nil {
		return none, nothing, err
	}
	engine := s.git()
	if engine == nil {
		return none, nothing, errors.New("server: the git engine is not started")
	}
	run, generation := string(src.Run), src.Generation+1
	prepared, layout, err := s.replace.Prepared(ctx, run, generation)
	if err != nil {
		return none, nothing, fmt.Errorf("server: prepare the replacement of session %s at generation %d: %w", run, generation, err)
	}
	if len(prepared.Spec.GetCheckouts()) != 1 {
		return none, nothing, fmt.Errorf("server: what is prepared to replace session %s at generation %d has not one checkout", run, generation)
	}
	files, ports, err := s.served(run, src.Generation, src.Worker)
	if err != nil {
		return none, nothing, err
	}
	replaced := replacedSandbox{Worker: src.Worker, Generation: src.Generation, Reservation: made, Stored: true, Layout: layout, Files: files, Ports: ports}
	want := workerplacement.Want{Session: run, Generation: generation, Class: s.class, EndBy: time.Now().Add(s.lifetime)}
	kept, reserved, err := s.placer.Reservation(run, generation)
	if err != nil {
		return none, nothing, err
	}
	if reserved {
		want.EndBy = kept.Request.EndBy.Time
	}
	dst, err := s.placer.Select(ctx, want, prepared.Spec)
	if err != nil {
		return none, nothing, err
	}
	// confirm is asked with the destination as it is stored now: only its
	// create may have left since it was selected.
	confirm := func(ctx context.Context) error {
		again, sourceErr := s.source(src)
		if sourceErr != nil {
			return sourceErr
		}
		now, stored, readErr := s.placer.Reservation(run, generation)
		switch {
		case readErr != nil:
			return readErr
		case !stored || createOf(now) != createOf(dst) || now.Seq != dst.Seq || now.Spec != dst.Spec || createOf(again) != createOf(made):
			return fmt.Errorf("server: the replacement of session %s is no longer reserved as it was selected", run)
		}
		if checkErr := checkReplacement(s.placing, src.Run, replaced, now, prepared, true); checkErr != nil {
			return checkErr
		}
		if eligibleErr := s.eligible(ctx, now.Worker); eligibleErr != nil {
			return eligibleErr
		}
		return s.replace.Confirm(ctx, createOf(made), createOf(now), lostAt)
	}
	if err = checkReplacement(s.placing, src.Run, replaced, dst, prepared, dst.Create.State != ""); err != nil {
		return none, nothing, err
	}
	if err = confirm(ctx); err != nil {
		return none, nothing, err
	}
	order, check, err := s.staging(src.Run, dst)
	if err != nil {
		return none, nothing, err
	}
	checkout := prepared.Spec.GetCheckouts()[0]
	if err = s.packs.name(run, generation, checkout); err != nil {
		return none, nothing, err
	}
	pack, err := s.pack(run, generation, checkout)
	if err != nil {
		return none, nothing, err
	}
	target := workerrecovery.Target{Source: src, Worker: dst.Worker, Generation: generation}
	// hold has the streams serve the made destination in place of the
	// lost sandbox, whose record they keep, once the pair is confirmed
	// again.
	hold := func(ctx context.Context) error {
		if confirmErr := confirm(ctx); confirmErr != nil {
			return confirmErr
		}
		return s.streams.Hold(ctx, src.Run, src.Generation, dst.Worker, generation, dst.Spec)
	}
	worker, err := sshd.Replacement{
		Links: s.control.Links, Scope: s.scope, Order: order, Dst: target, Create: dst.Request.CreateID,
		SendCreate: func(ctx context.Context) (*hostpb.CallReply, error) { return s.placer.Create(ctx, want, prepared.Spec) },
		// A sandbox that is made again boots with its home: it is held
		// just before its first boot.
		SendFirstBoot: func(ctx context.Context) (*hostpb.CallReply, error) {
			if holdErr := hold(ctx); holdErr != nil {
				return nil, holdErr
			}
			return s.placer.FirstBoot(ctx, run, generation)
		},
		Checkout: checkout, Dirs: []string{s.state.Dir}, Pack: pack,
		Check: func(ctx context.Context) error {
			if checkErr := check(ctx); checkErr != nil {
				return checkErr
			}
			return confirm(ctx)
		},
	}.Worker()
	if err != nil {
		return none, nothing, err
	}
	return target, workerreplace.Replacement{
		Recovery: s.recovery, Engine: engine, Records: s.db, Now: time.Now,
		Worker: heldReplacement{Worker: worker, hold: hold, unhold: func(ctx context.Context) error { return s.streams.Unhold(ctx, src.Run, generation) }},
		Reserved: func(ctx context.Context, to workerrecovery.Target) error {
			if to != target {
				return fmt.Errorf("server: the replacement of session %s is on %s at generation %d, not what is asked", run, target.Worker, target.Generation)
			}
			return confirm(ctx)
		},
	}, nil
}

// heldReplacement is a replacement's worker with the streams of the
// sandbox it makes. A sandbox that is made and not started is held at
// once, so the handover finds it held as one that was started is. Its
// discard also gives up what was held: what is stored of the sandbox it
// would have replaced stays for the next attempt.
type heldReplacement struct {
	workerreplace.Worker
	hold, unhold func(ctx context.Context) error
}

func (h heldReplacement) Make(ctx context.Context, dst workerrecovery.Target) error {
	if err := h.Worker.Make(ctx, dst); err != nil {
		return err
	}
	return h.hold(ctx)
}

func (h heldReplacement) Discard(ctx context.Context, dst workerrecovery.Target) error {
	return errors.Join(h.unhold(ctx), h.Worker.Discard(ctx, dst))
}

// pack is the bytes of the pack kept for the checkout of generation of
// run.
func (s *workerSessions) pack(run string, generation int64, checkout *hostpb.CheckoutStage) ([]byte, error) {
	open, _, err := s.packs.open(run, generation, checkout.GetPackDigest())
	if err != nil {
		return nil, err
	}
	f, err := open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(f)
}
