package workerpoint

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/workercapture"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

// Worker is one worker as the controller reaches it on its own
// authenticated link (fleetsession.Exports on the worker).
type Worker interface {
	Export(ctx context.Context, req fleetsession.ExportRequest, take func(fleetsession.Export) error) error
}

// Recovery is the part of *workerrecovery.Controller a point is stored
// through.
type Recovery interface {
	SaveState(ctx context.Context, src workerrecovery.Session, state workerrecovery.State) (artifact.Point, error)
	CheckState(ctx context.Context, point artifact.Point) error
	Known(ctx context.Context, point artifact.Point) (blocks []artifact.Digest, read func(artifact.Digest) ([]byte, error), err error)
}

var _ Recovery = (*workerrecovery.Controller)(nil)

// Records is the part of *store.DB that lists a session's kept points,
// newest first.
type Records interface {
	StatePoints(ctx context.Context, run domain.RunID) ([]artifact.Point, error)
}

// Mapping is the one directory a worker session's state disk holds, as
// the controller's own configuration gave it to the session's create. It
// is never read from a worker or made from a path.
type Mapping struct {
	// Dir is the directory's logical name, a relative path.
	Dir string
	// Target is where the worker mounts it in the sandbox.
	Target string
}

// Session is one session's sandbox on a worker, from the controller's own
// records.
type Session struct {
	workerrecovery.Session
	// CreateID is the ID of the create statement the generation was
	// first admitted with.
	CreateID string
	// Epoch is the controller epoch of the link to the worker.
	Epoch int64
}

// Points takes recovery points. Every field but KeepLive is set.
type Points struct {
	Recovery Recovery
	Records  Records
	// Reach is worker on the link the caller authenticated for the
	// session's team and controller.
	Reach func(ctx context.Context, worker string) (Worker, error)
	// Hold excludes every start, move, release and other capture of the
	// session until what it returns is called.
	Hold func(ctx context.Context, run domain.RunID) (release func(), err error)
	// State is the state disk's directory for every session given.
	State Mapping
	Now   func() time.Time
	// KeepLive has Live return the newest point where the running
	// sandbox's disk is still the one it holds, and store nothing.
	KeepLive bool
}

// Live stores a point from a clone of the state disk of s's running
// sandbox. It is an optional point: workerrecovery.ErrTooSoon says one was
// kept less than two minutes before, and nothing was stored. With KeepLive a
// disk that has not changed since the newest point is not sent: the worker's
// header names its digest, and the kept point is returned at its own time.
func (p Points) Live(ctx context.Context, s Session) (artifact.Point, error) {
	return p.take(ctx, s, fleetsession.ExportLive, 0)
}

// Paused stores the point a pause of s's session is owed: a clone taken
// with the session's processes frozen, after the sandbox wrote out its
// data. It is never held back for a point kept shortly before, and is not
// clean: the sandbox did not shut down.
func (p Points) Paused(ctx context.Context, s Session) (artifact.Point, error) {
	return p.take(ctx, s, fleetsession.ExportFrozen, 0)
}

// Stopped stores the state disk of s's stopped sandbox as a point, and
// nothing of its checkout. A sandbox that exited and that its worker
// still keeps up, for the work on its checkout, is not read: only Release
// has the worker power it off. A sandbox that is stored whole, checkout too,
// goes through workercapture.Capture with what Parked gives, not through
// here as well.
func (p Points) Stopped(ctx context.Context, s Session) (artifact.Point, error) {
	return p.take(ctx, s, fleetsession.ExportStopped, 0)
}

// Finished is Stopped for a sandbox whose main process exited at wake, with
// nothing more to do on its checkout: a unit that still stays up for that
// is powered off first. A sandbox at another wake is not touched.
func (p Points) Finished(ctx context.Context, s Session, wake uint64) (artifact.Point, error) {
	if wake == 0 {
		return artifact.Point{}, errors.New("workerpoint: a finished sandbox has a wake")
	}
	return p.take(ctx, s, fleetsession.ExportStopped, wake)
}

// take stores the point of one export. The point's time is taken before
// the worker is asked, so the bytes are never older than it says.
//
// A disk that the session's newest point already is, by generation, wake
// and digest, is not stored again while that point's
// objects read back whole: the kept point is returned, so a repeat never
// takes the place of the older good point. A kept point with a lost
// object is put back from the export as it was kept, at its own time: a
// second point of the same disk would make the first read back whole
// again, and the two would take both places. One that cannot be put back
// as it was fails the export, and the kept points stay. A kept point with a
// damaged object never reads back again, so the disk is stored as a new
// point and the damaged one gives up its place. A stopped or paused disk is
// owed a point of its own, so a live point never stands for it.
func (p Points) take(ctx context.Context, s Session, kind fleetsession.ExportKind, finish uint64) (point artifact.Point, err error) {
	if err = p.usable(); err != nil {
		return artifact.Point{}, err
	}
	release, err := p.Hold(ctx, s.Run)
	if err != nil {
		return artifact.Point{}, fmt.Errorf("workerpoint: hold session %s: %w", s.Run, err)
	}
	defer release()
	worker, err := p.Reach(ctx, s.Worker)
	if err != nil {
		return artifact.Point{}, fmt.Errorf("workerpoint: reach worker %s: %w", s.Worker, err)
	}
	at := p.Now().UTC()
	asked := false
	req := fleetsession.ExportRequest{Run: s.Run, Generation: s.Generation, CreateID: s.CreateID, Epoch: s.Epoch, Kind: kind, Finish: finish}
	err = worker.Export(ctx, req, func(e fleetsession.Export) error {
		if asked {
			return errors.New("workerpoint: the worker answered an export twice")
		}
		asked = true
		if refusal := p.answers(s, kind, e); refusal != nil {
			return refusal
		}
		if finish != 0 && e.Inventory.Wake != finish {
			return errors.New("workerpoint: the sandbox is not at the wake it was finished at")
		}
		live := kind == fleetsession.ExportLive
		capture := artifact.Capture{
			Run: s.Run, Generation: s.Generation, Wake: e.Inventory.Wake, At: at, Live: live,
			Clean: kind == fleetsession.ExportStopped && e.Clean,
		}
		lost := false
		var points []artifact.Point
		if !live || p.KeepLive {
			var readErr error
			if points, readErr = p.Records.StatePoints(ctx, s.Run); readErr != nil {
				return readErr
			}
		}
		if len(points) > 0 {
			if last := points[0]; (live || !last.Live) && last.Generation == s.Generation && last.Wake == e.Inventory.Wake &&
				last.Disk == e.Inventory.Disk && last.Size == e.Size {
				check := p.Recovery.CheckState(ctx, last)
				switch {
				case check == nil:
					point = last
					return nil
				case errors.Is(check, fs.ErrNotExist):
					capture, lost = last.Capture, true
				case !errors.Is(check, artifact.ErrCorrupt):
					return fmt.Errorf("workerpoint: check the kept point of session %s: %w", s.Run, check)
				}
			}
		}
		// What is kept of the newest point does not cross the link again. A
		// point whose manifest does not read back only makes the copy whole.
		if e.Known != nil && len(points) > 0 {
			if blocks, read, knownErr := p.Recovery.Known(ctx, points[0]); knownErr == nil {
				e.Known(blocks, read)
			}
		}
		var saveErr error
		point, saveErr = p.Recovery.SaveState(ctx, s.Session, workerrecovery.State{
			Capture: capture, Dirs: []string{p.State.Dir}, Size: e.Size, Disk: e.Inventory.Disk, Data: e.State,
		})
		if saveErr != nil && lost {
			return fmt.Errorf("workerpoint: put back the kept point of session %s: %w", s.Run, saveErr)
		}
		return saveErr
	})
	if err == nil && !asked {
		err = errors.New("workerpoint: the worker answered no export")
	}
	if err != nil {
		return artifact.Point{}, err
	}
	return point, nil
}

// Parked is e, the export of a stopped sandbox with its checkout, as
// workercapture.Capture takes it. Its caller calls Capture, and nothing
// else of the worker, before the worker's export returns: the worker
// keeps the session's turn until then, and a release waits for it. The
// caller chooses at once for the sandbox and gives the same on every
// retry, and says from its own records whether a guest could read the
// checkout.
func (p Points) Parked(s Session, e fleetsession.Export, at time.Time, readable bool) (workercapture.Snapshot, workercapture.Images, error) {
	return p.parked(s, e, at, readable, fleetsession.ExportParked)
}

func (p Points) parked(s Session, e fleetsession.Export, at time.Time, readable bool, kind fleetsession.ExportKind) (workercapture.Snapshot, workercapture.Images, error) {
	err := p.State.valid()
	if err == nil {
		err = p.answers(s, kind, e)
	}
	if err == nil && (e.Checkout == nil || e.CheckoutSize <= 0 || e.CheckoutDigest == (artifact.Digest{})) {
		err = errors.New("workerpoint: the worker sent no checkout")
	}
	if err != nil {
		return workercapture.Snapshot{}, workercapture.Images{}, err
	}
	snapshot := workercapture.Snapshot{
		Inventory: e.Inventory, At: at, Clean: e.Clean, Dirs: []string{p.State.Dir},
		Checkout: e.CheckoutDigest, CheckoutSize: e.CheckoutSize, Readable: readable,
	}
	return snapshot, workercapture.Images{State: e.State, Checkout: e.Checkout}, nil
}

func (p Points) usable() error {
	if p.Recovery == nil || p.Records == nil || p.Reach == nil || p.Hold == nil || p.Now == nil {
		return errors.New("workerpoint: incomplete points")
	}
	return p.State.valid()
}

func (m Mapping) valid() error {
	if !fs.ValidPath(m.Dir) || m.Dir == "." || !path.IsAbs(m.Target) || path.Clean(m.Target) != m.Target || m.Target == "/" {
		return errors.New("workerpoint: the state disk's directory is not configured")
	}
	return nil
}

// answers is nil when e is the worker's answer to an export of kind for
// s: of that worker, of a sandbox in the state the kind is of, and with
// its state disk where the controller's configuration puts it.
func (p Points) answers(s Session, kind fleetsession.ExportKind, e fleetsession.Export) error {
	inv := e.Inventory
	stopped := kind == fleetsession.ExportStopped || kind == fleetsession.ExportParked || kind == fleetsession.ExportQuiesced
	switch {
	case e.Kind != kind:
		return errors.New("workerpoint: the worker answered another kind of export")
	case inv.Worker != s.Worker:
		return errors.New("workerpoint: the answer is another worker's")
	case e.StateName != p.State.Dir || e.StateTarget != p.State.Target:
		return fmt.Errorf("workerpoint: the worker keeps the state disk's directory as %q at %q, and this controller's configuration as %q at %q",
			e.StateName, e.StateTarget, p.State.Dir, p.State.Target)
	case !inv.Booted || inv.Wake == 0 || inv.Stopped != stopped:
		return errors.New("workerpoint: the sandbox is not in the state the export is of")
	case e.Instance == "" || e.State == nil || e.Size <= 0 || inv.Disk == (artifact.Digest{}):
		return errors.New("workerpoint: the worker sent no state disk")
	case e.Clean && !stopped:
		return errors.New("workerpoint: a running sandbox's disk is not clean")
	}
	return nil
}
