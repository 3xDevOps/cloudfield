//go:build linux

package server

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
	"github.com/cloudfield-ai/cloudfield/internal/workerreplace"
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
// worker under this controller's own statement, dst is the open or made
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
	case (!selected && !held) || dst.Seq < 1 || (dst.Closed && dst.Create.State != hostcall.StatusDone) || q.CreateID == "" || !sent && dst.Create.State != "":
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

func (s *workerSessions) replaceSession(ctx context.Context, version int, src workerrecovery.Session) (artifact.Point, error) {
	if version != 1 || s.replace == nil || s.replace.Loss == nil || s.replace.Prepared == nil || s.replace.Confirm == nil {
		return artifact.Point{}, errNoReplacement
	}
	return s.lifecycle.ReplaceExact(ctx, src)
}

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
	if errors.Is(err, workerplacement.ErrSuperseded) {
		// The same key may identify the lost sandbox for confirmation.
		// No call is sent under this earlier reservation.
		r, ok, err = s.placer.Superseded(string(src.Run), src.Generation)
	}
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
	run := string(src.Run)
	generation, err := s.destination(ctx, src)
	if err != nil {
		return none, nothing, err
	}
	prepared, layout, err := s.replace.Prepared(ctx, run, src.Generation, generation)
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
	order, err := s.assignedOrder(dst)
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
		// A create that is stored as made is answered from that record:
		// it is not sent again, and no create leaves once its time to
		// start has passed.
		SendCreate: func(ctx context.Context) (*hostpb.CallReply, error) {
			now, _, readErr := s.placer.Reservation(run, generation)
			switch {
			case readErr != nil:
				return nil, readErr
			case now.Create.State == hostcall.StatusDone:
				return &hostpb.CallReply{OpId: now.Create.ID, Status: hostcall.StatusDone}, nil
			}
			return s.placer.Create(ctx, want, prepared.Spec)
		},
		// A sandbox that is made again boots with its home: it is held
		// just before its first boot.
		SendFirstBoot: func(ctx context.Context) (*hostpb.CallReply, error) {
			if holdErr := hold(ctx); holdErr != nil {
				return nil, holdErr
			}
			return s.placer.FirstBoot(ctx, run, generation)
		},
		Checkout: checkout, Dirs: []string{s.state.Dir}, Pack: pack,
		Check: confirm,
	}.Worker()
	if err != nil {
		return none, nothing, err
	}
	return target, workerreplace.Replacement{
		Recovery: s.recovery, Engine: engine, Records: s.db, Now: time.Now,
		Worker: heldReplacement{
			Worker: worker, hold: hold, unhold: func(ctx context.Context) error { return s.streams.Unhold(ctx, src.Run, generation) },
			run: run, attempts: s.replacements(),
			attempt: replacementAttempt{
				FromWorker: src.Worker, FromGeneration: src.Generation, ToWorker: dst.Worker, ToGeneration: generation,
				CreateID: dst.Request.CreateID, Spec: dst.Spec,
			},
			create: func() (string, error) {
				now, _, readErr := s.placer.Reservation(run, generation)
				return now.Create.State, readErr
			},
		},
		Reserved: func(ctx context.Context, to workerrecovery.Target) error {
			if to != target {
				return fmt.Errorf("server: the replacement of session %s is on %s at generation %d, not what is asked", run, target.Worker, target.Generation)
			}
			return confirm(ctx)
		},
	}, nil
}

// replacementAttempt is what this controller keeps of a replacement it
// began: the create it is of, and what the destination's worker confirmed
// of it so far. A later attempt on the same destination sends nothing the
// worker already took, and the worker refuses a second stage for a create
// it has made. Nothing in it comes from a worker but that it answered.
type replacementAttempt struct {
	FromWorker     string `json:"from_worker"`
	FromGeneration int64  `json:"from_generation"`
	ToWorker       string `json:"to_worker"`
	ToGeneration   int64  `json:"to_generation"`
	CreateID       string `json:"create_id"`
	Spec           string `json:"spec"`
	// Staged is set once the worker kept the disks below for the create.
	Staged    bool     `json:"staged,omitempty"`
	Dirs      []string `json:"dirs,omitempty"`
	StateSize int64    `json:"state_size,omitempty"`
	StateDisk string   `json:"state_disk,omitempty"`
	ParkSize  int64    `json:"park_size,omitempty"`
	ParkDisk  string   `json:"park_disk,omitempty"`
}

// of reports whether a is an attempt of exactly the replacement b is of.
func (a replacementAttempt) of(b replacementAttempt) bool {
	return a.FromWorker == b.FromWorker && a.FromGeneration == b.FromGeneration && a.ToWorker == b.ToWorker &&
		a.ToGeneration == b.ToGeneration && a.CreateID == b.CreateID && a.Spec == b.Spec
}

// staged is a with the disks of a restore as its worker kept them.
func (a replacementAttempt) staged(disks workerrecovery.Restore) replacementAttempt {
	a.Staged, a.Dirs = true, disks.Dirs
	a.StateSize, a.StateDisk = disks.Point.Size, hex.EncodeToString(disks.Point.Disk[:])
	a.ParkSize, a.ParkDisk = 0, ""
	if disks.Park != nil {
		a.ParkSize, a.ParkDisk = disks.Park.Size, hex.EncodeToString(disks.Park.Disk[:])
	}
	return a
}

// replacementAttempts keeps one attempt a session, in a file of its own
// under dir. An attempt of a replacement that was handed over stays until
// the session's next one takes its place: it is read only for exactly the
// replacement it is of.
type replacementAttempts struct{ dir string }

// replacements is where this controller keeps its replacement attempts,
// beside the packs of its creates.
func (s *workerSessions) replacements() replacementAttempts {
	return replacementAttempts{dir: filepath.Join(filepath.Dir(s.packs.dir), "replacements")}
}

func (r replacementAttempts) path(run string) (string, error) {
	if run == "" || run != filepath.Base(run) || strings.HasPrefix(run, ".") {
		return "", fmt.Errorf("server: %q is not a session id", run)
	}
	return filepath.Join(r.dir, run+".json"), nil
}

func (r replacementAttempts) load(run string) (replacementAttempt, bool, error) {
	path, err := r.path(run)
	if err != nil {
		return replacementAttempt{}, false, err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return replacementAttempt{}, false, nil
	}
	var a replacementAttempt
	if err == nil {
		err = json.Unmarshal(raw, &a)
	}
	if err != nil {
		return replacementAttempt{}, false, fmt.Errorf("server: read what was kept of the replacement of session %s: %w", run, err)
	}
	return a, true, nil
}

func (r replacementAttempts) store(run string, a replacementAttempt) error {
	path, err := r.path(run)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(a)
	if err == nil {
		err = os.MkdirAll(r.dir, 0o700)
	}
	if err == nil {
		err = selfupdate.WriteFileAtomic(path, raw)
	}
	if err != nil {
		return fmt.Errorf("server: keep the replacement of session %s: %w", run, err)
	}
	return nil
}

// passed is the generations of run that a replacement passed over, each
// with the ID of the create that was given up at it.
func (r replacementAttempts) passed(run string) (map[int64]string, error) {
	path, err := r.path(run)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path + ".passed")
	if errors.Is(err, fs.ErrNotExist) {
		return map[int64]string{}, nil
	}
	passed := map[int64]string{}
	if err == nil {
		err = json.Unmarshal(raw, &passed)
	}
	if err != nil {
		return nil, fmt.Errorf("server: read the generations session %s's replacement passed over: %w", run, err)
	}
	return passed, nil
}

// pass keeps that the create of generation of run was given up for good.
func (r replacementAttempts) pass(run string, generation int64, create string) error {
	passed, err := r.passed(run)
	if err != nil {
		return err
	}
	passed[generation] = create
	path, err := r.path(run)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(passed)
	if err == nil {
		err = os.MkdirAll(r.dir, 0o700)
	}
	if err == nil {
		err = selfupdate.WriteFileAtomic(path+".passed", raw)
	}
	if err != nil {
		return fmt.Errorf("server: keep that session %s's replacement passed generation %d over: %w", run, generation, err)
	}
	return nil
}

func (r replacementAttempts) forget(run string) error {
	path, err := r.path(run)
	if err != nil {
		return err
	}
	if err = os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("server: forget the replacement of session %s: %w", run, err)
	}
	return nil
}

// heldReplacement is a replacement's worker as one attempt of it reaches
// the destination, with the streams of the sandbox it makes and what
// earlier attempts on the same destination already did there.
//
// A sandbox that is made and not started is held at once, so the handover
// finds it held as one that was started is. What the worker kept or made
// before is not sent again: its disks are staged once, and a create this
// controller stored as made is not sent a second time. Giving up gives up
// what was held, and discards only what no create was sent for: a sandbox
// that was or may have been made stays for the next attempt, since its
// worker refuses to discard it and nothing else says it is gone.
type heldReplacement struct {
	workerreplace.Worker
	hold, unhold func(ctx context.Context) error
	run          string
	attempt      replacementAttempt
	attempts     replacementAttempts
	// create is what this controller stored of the destination's create:
	// "" before it first left, workerplacement.Sent while its answer is
	// not known, then the worker's answer.
	create func() (state string, err error)
}

// kept is what was kept of this very replacement, and false where nothing
// was or what was kept is of another one.
func (h heldReplacement) kept() (replacementAttempt, bool, error) {
	a, ok, err := h.attempts.load(h.run)
	if err != nil || !ok || !a.of(h.attempt) {
		return replacementAttempt{}, false, err
	}
	return a, true, nil
}

func (h heldReplacement) Stage(ctx context.Context, dst workerrecovery.Target, disks workerrecovery.Restore) error {
	now := h.attempt.staged(disks)
	a, ok, err := h.kept()
	if err != nil {
		return err
	}
	if ok && a.Staged {
		if !reflect.DeepEqual(a, now) {
			return fmt.Errorf("server: other disks were staged for the replacement of session %s on %s than the ones to restore now", h.run, h.attempt.ToWorker)
		}
		// The restore has both streams read to their end.
		for _, r := range []io.Reader{disks.State, disks.Checkout} {
			if r == nil {
				continue
			}
			if _, err = io.Copy(io.Discard, r); err != nil {
				return err
			}
		}
		return nil
	}
	state, err := h.create()
	if err != nil {
		return err
	}
	if state != "" {
		return fmt.Errorf("server: missing staged disks for a replacement already sent for session %s", h.run)
	}
	if err = h.Worker.Stage(ctx, dst, disks); err != nil {
		return err
	}
	return h.attempts.store(h.run, now)
}

// Fresh makes the destination's checkout anew, unless its sandbox is
// stored as made: that one was made with it.
func (h heldReplacement) Fresh(ctx context.Context, dst workerrecovery.Target) error {
	state, err := h.create()
	if err != nil || state == hostcall.StatusDone {
		return err
	}
	return h.Worker.Fresh(ctx, dst)
}

func (h heldReplacement) Make(ctx context.Context, dst workerrecovery.Target) error {
	state, err := h.create()
	if err != nil {
		return err
	}
	if state != hostcall.StatusDone {
		if err = h.Worker.Make(ctx, dst); err != nil {
			return err
		}
	}
	return h.hold(ctx)
}

func (h heldReplacement) Discard(ctx context.Context, dst workerrecovery.Target) error {
	held := h.unhold(ctx)
	state, err := h.create()
	if err != nil || state != "" {
		return errors.Join(held, err)
	}
	if err = h.Worker.Discard(ctx, dst); err != nil {
		return errors.Join(held, err)
	}
	return errors.Join(held, h.attempts.forget(h.run))
}

// replacementWalk is how many generations after its source one
// replacement looks at for its destination.
const replacementWalk = 4

// destination is the generation src's replacement goes on: the first one
// after src's that is not given up. What is stored of each decides, and
// nothing else:
//
//   - nothing reserved, or a create that never left and may still start:
//     that generation;
//   - a create stored as made: that generation, which the replacement is
//     finished on, unless its worker is confirmed lost;
//   - a create that never left and can no longer start: what was staged
//     for it is discarded on its worker, and only that worker's answer, or
//     its confirmed loss, passes it over;
//   - a create its worker refused or answered as failed: as one that can
//     no longer start, and never taken as made;
//   - a create that left and whose answer is not stored: its worker's
//     list of the sandbox, whole at that generation, with its own record
//     of exactly that create settles it as made, its worker's confirmed
//     loss passes it over, and with neither the replacement is held on
//     it;
//   - a create this team's controller stored at an earlier epoch: never
//     that generation, and passed over only as leftNothing allows.
//
// What passed a generation over is kept, so a later attempt does not ask a
// worker that has since gone again.
func (s *workerSessions) destination(ctx context.Context, src workerrecovery.Session) (int64, error) {
	run := string(src.Run)
	passed, err := s.replacements().passed(run)
	if err != nil {
		return 0, err
	}
	for generation := src.Generation + 1; generation <= src.Generation+replacementWalk; generation++ {
		var (
			r  workerplacement.Reservation
			ok bool
		)
		r, ok, err = s.placer.Reservation(run, generation)
		earlier := errors.Is(err, workerplacement.ErrSuperseded)
		if earlier {
			if r, ok, err = s.placer.Superseded(run, generation); err == nil && !ok {
				err = fmt.Errorf("server: what is reserved for generation %d of session %s changed while it was read", generation, run)
			}
		}
		switch {
		case err != nil:
			return 0, err
		case !ok:
			return generation, nil
		case passed[generation] == r.Request.CreateID && r.Request.CreateID != "":
			// What was held for it may have outlived the record that it
			// was passed over, as across a stop of this controller.
			if err = s.unheld(ctx, src.Run, generation); err != nil {
				return 0, err
			}
			continue
		}
		switch state := r.Create.State; {
		case earlier:
			if err = s.leftNothing(ctx, r); err != nil {
				return 0, err
			}
		case state == "" && !r.Expired(time.Now()):
			return generation, nil
		case state == "":
			if r, err = s.placer.Close(run, generation); err != nil {
				return 0, err
			}
			if err = s.retire(ctx, src, r); err != nil {
				return 0, err
			}
		case state == hostcall.StatusDone:
			if s.lostNow(ctx, r) != nil {
				return generation, nil
			}
		case state == hostcall.StatusRefused || state == hostcall.StatusFailed:
			// Its worker answered that it made nothing: that is never
			// stored as made, whatever the worker lists or records.
			if err = s.retire(ctx, src, r); err != nil {
				return 0, err
			}
		default:
			unshown := s.madeWhole(ctx, r)
			if unshown == nil {
				_, err = s.placer.Settle(run, generation)
				return generation, err
			}
			if lost := s.lostNow(ctx, r); lost != nil {
				return 0, fmt.Errorf("server: the create of generation %d of session %s left for %s and nothing says what became of it: %w", generation, run, r.Worker, errors.Join(unshown, lost))
			}
		}
		if err = s.unheld(ctx, src.Run, generation); err != nil {
			return 0, err
		}
		if err = s.replacements().pass(run, generation, r.Request.CreateID); err != nil {
			return 0, err
		}
	}
	return 0, fmt.Errorf("server: %d generations of session %s after %d were given up, and no more are tried in one replacement", replacementWalk, run, src.Generation)
}

// leftNothing is nil once r, a create this team's controller stored at an
// earlier epoch, is shown to have left nothing on a worker: it never left,
// its time to start has passed and no worker was selected or its checkout
// was answered and never named, or the authority of losses confirms its
// worker lost. No worker is asked or
// sent anything for it: this controller never takes r up, closes it,
// settles it or discards under the order it was selected with. That the
// epoch rose shows none of this. A create that may still start, one that
// was staged for and one that left hold the replacement until that
// worker's loss is confirmed.
func (s *workerSessions) leftNothing(ctx context.Context, r workerplacement.Reservation) error {
	run, generation := r.Request.Session, r.Request.Generation
	if r.Create.State == "" {
		if !r.Expired(time.Now()) {
			return fmt.Errorf("server: the create of generation %d of session %s may still start: %w", generation, run, workerplacement.ErrSuperseded)
		}
		if r.Worker == "" {
			return nil
		}
		// Nothing is staged before the create's checkout is named. No
		// record of a checkout shows nothing, and is held as a named one.
		if unnamed, err := s.unnamedCheckout(run, generation); err != nil || unnamed {
			return err
		}
	}
	if s.replace == nil {
		return errNoReplacement
	}
	if err := s.lostNow(ctx, r); err != nil {
		return fmt.Errorf("server: the create of generation %d of session %s was reserved on %s at epoch %d, and that worker is not confirmed lost: %w", generation, run, r.Worker, r.Request.Epoch, err)
	}
	return nil
}

// unheld gives up what the streams hold for generation of run in place
// of its sandbox, where they hold exactly that generation: a destination
// that is passed over takes no route with it, and leaves none in the way
// of the next. What is kept of the sandbox it would have replaced stays.
func (s *workerSessions) unheld(ctx context.Context, run domain.RunID, generation int64) error {
	s.routes.mu.Lock()
	held := s.routes.routes[string(run)].Held
	s.routes.mu.Unlock()
	if held == nil || held.Generation != generation {
		return nil
	}
	return s.streams.Unhold(ctx, run, generation)
}

// madeWhole is nil only where the worker of r, a create that left, lists
// the session's sandbox whole at exactly r's generation and its own
// journal confirms that the exact create finished.
func (s *workerSessions) madeWhole(ctx context.Context, r workerplacement.Reservation) error {
	link, _, err := s.control.ForResident(s.scope, r.Worker)
	if err != nil {
		return err
	}
	listed, err := link.Conn.List(ctx)
	if err != nil {
		return fmt.Errorf("server: worker %s did not list its sandboxes: %w", r.Worker, err)
	}
	whole := false
	for _, vm := range listed.GetVms() {
		if vm.GetRunId() != r.Request.Session {
			continue
		}
		if vm.GetGeneration() != r.Request.Generation || vm.GetPartial() {
			return fmt.Errorf("server: worker %s lists a sandbox of session %s that is not generation %d made whole", r.Worker, r.Request.Session, r.Request.Generation)
		}
		whole = true
	}
	if !whole {
		return fmt.Errorf("server: worker %s lists no sandbox of session %s", r.Worker, r.Request.Session)
	}
	_, err = s.madeOf(ctx, r)
	return err
}

// lostNow is nil only while the worker of r, a create this controller
// stored, is confirmed lost by the authority of losses.
func (s *workerSessions) lostNow(ctx context.Context, r workerplacement.Reservation) error {
	if r.Worker == "" {
		return errors.New("server: no worker was selected")
	}
	at, err := s.replace.Loss(ctx, createOf(r))
	if err == nil && at.IsZero() {
		err = errors.New("server: the loss has no time")
	}
	return err
}

// retire is nil once nothing of r, a create that made no sandbox and
// never will, is left on its worker: no worker was selected for it, it
// never left and this controller named no checkout for it and so staged
// nothing, its worker answered that it discarded what was staged for
// exactly that create, or that worker is confirmed lost.
func (s *workerSessions) retire(ctx context.Context, src workerrecovery.Session, r workerplacement.Reservation) error {
	run, generation := string(src.Run), r.Request.Generation
	if r.Worker == "" {
		return nil
	}
	// Nothing is staged before the create's checkout is named, and no
	// create leaves before it is.
	checkout, named, err := s.namedCheckout(run, generation)
	switch {
	case err != nil:
		return err
	case !named && r.Create.State != "":
		return fmt.Errorf("server: nothing is kept of the checkout the create of generation %d of session %s left with", generation, run)
	case !named:
		return nil
	}
	order, check, err := s.stageBinding(src.Run, r, true)
	if err == nil {
		var worker workerreplace.Worker
		unsent := func(context.Context) (*hostpb.CallReply, error) {
			return nil, errors.New("server: no create leaves for a destination that was given up")
		}
		target := workerrecovery.Target{Source: src, Worker: r.Worker, Generation: generation}
		worker, err = sshd.Replacement{
			Links: s.control.Links, Scope: s.scope, Order: order, Dst: target, Create: r.Request.CreateID,
			SendCreate: unsent, SendFirstBoot: unsent, Checkout: checkout, Dirs: []string{s.state.Dir}, Check: check,
		}.Worker()
		if err == nil {
			err = worker.Discard(ctx, target)
		}
	}
	if err != nil {
		if lost := s.lostNow(ctx, r); lost != nil {
			return fmt.Errorf("server: what was staged for generation %d of session %s on %s is not known to be discarded: %w", generation, run, r.Worker, errors.Join(err, lost))
		}
	}
	return s.replacements().forget(run)
}

// namedCheckout is the checkout a create of generation of run named, and
// false where this controller kept none: no create of it was asked for.
func (s *workerSessions) namedCheckout(run string, generation int64) (*hostpb.CheckoutStage, bool, error) {
	d, err := s.packs.at(run, generation)
	if err != nil {
		return nil, false, err
	}
	s.packs.mu.Lock()
	defer s.packs.mu.Unlock()
	r, ok, err := s.packs.read(d)
	if err != nil || !ok || r.Target == "" {
		return nil, false, err
	}
	return r.named(), true, nil
}

// unnamedCheckout reports whether this controller answered the checkout
// of generation of run and no create named it: its record is kept and
// holds no target. A record goes when a later generation's checkout is
// answered and when a release is confirmed, so none is not this.
func (s *workerSessions) unnamedCheckout(run string, generation int64) (bool, error) {
	d, err := s.packs.at(run, generation)
	if err != nil {
		return false, err
	}
	s.packs.mu.Lock()
	defer s.packs.mu.Unlock()
	r, ok, err := s.packs.read(d)
	return ok && r.Target == "", err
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
