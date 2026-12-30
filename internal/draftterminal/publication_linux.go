package draftterminal

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

// Publications supplies the current launch and completion grants and the
// worker's independently validated evidence. Open must authorize the exact
// completion and open the immutable private root of the given capture. Seal
// rechecks that binding in tx, including the mount and raw environment image
// digest. The collector supplies Files. Program has draft.ProgramSource's
// contract. For a new publication it must retain the supplied measurement
// in tx. A nil measurement asks for an existing publication, including a
// historical pin. In either case it must resolve the validated program disk.
type Publications interface {
	Authorize(context.Context, *sql.Tx, draft.Request) error
	AuthorizePrevious(context.Context, *sql.Tx, draft.Request) error
	Open(context.Context, Transfer, draft.Request) (*os.File, error)
	Seal(context.Context, *sql.Tx, Transfer, draft.Request) (draft.Seal, error)
	Program(context.Context, *sql.Tx, draft.Request, draft.Result, *draft.Snapshot) (draft.Publication, string, error)
}

type Publisher struct {
	Journal *SQLiteJournal
	Source  Publications
	// Complete must apply the supplied finish to store and record its
	// approval outcome in tx. It never starts a new edit.
	Complete func(context.Context, *sql.Tx, *draft.Store, draft.Request) (draft.Result, error)
}

type Launch struct {
	Edit        Edit
	Finish, Pin draft.Request
	Dir         string
}

// Pin publishes an outstanding edit only on first use. The image digest
// comes from the trusted resolver for the session's requested image.
// The caller still needs independent authority to launch the session.
func (p Publisher) Pin(ctx context.Context, l Launch, image string) (draft.Result, vmimage.Disk, error) {
	return p.pin(ctx, l, image, draft.CollectInventory)
}

func (p Publisher) pin(ctx context.Context, l Launch, image string, collect func(*os.File) (draft.Inventory, error)) (draft.Result, vmimage.Disk, error) {
	if p.Journal == nil || p.Source == nil || l.Pin.Owner != p.Journal.owner || !vmimage.ValidDigest(image) {
		return draft.Result{}, vmimage.Disk{}, errMismatch
	}
	source := &publication{Publications: p.Source, image: image, journal: p.Journal, finish: l.Finish}
	store, err := draft.New(ctx, p.Journal.db, source)
	if err != nil {
		return draft.Result{}, vmimage.Disk{}, err
	}
	out, disk, err := store.PinProgram(ctx, l.Pin, l.Dir)
	if err != nil || out.Status != "pending" || l.Pin.PreviousGeneration != 0 {
		return out, disk, err
	}
	r := l.Finish
	if p.Complete == nil || r.Owner != l.Pin.Owner || r.Draft != l.Pin.Draft || r.Expected != l.Pin.Expected ||
		r.Action != "finish" || r.Scope != "edit" || r.Version != 1 || r.Operation == "" || r.Operation == l.Pin.Operation ||
		!vmimage.ValidDigest(r.ArgumentDigest) || r.Expires <= time.Now().Unix() ||
		l.Edit.Owner != r.Owner || l.Edit.Draft != r.Draft || l.Edit.Generation != r.Expected {
		return draft.Result{}, vmimage.Disk{}, errMismatch
	}
	point, err := p.Journal.Publishable(ctx, l.Edit, source.check)
	if errors.Is(err, sql.ErrNoRows) {
		// Another launch may have committed while we read the capture.
		if out, disk, retryErr := store.PinProgram(ctx, l.Pin, l.Dir); retryErr != nil || out.Status != "pending" {
			return out, disk, retryErr
		}
	}
	if err != nil {
		return draft.Result{}, vmimage.Disk{}, err
	}
	root, err := p.Source.Open(ctx, point, r)
	if err != nil {
		return draft.Result{}, vmimage.Disk{}, err
	}
	if root == nil {
		return draft.Result{}, vmimage.Disk{}, errMismatch
	}
	defer func() { _ = root.Close() }()
	// Walk without holding a SQLite writer. Completion rechecks the exact
	// capture and its writer fence before using the measurement.
	source.point = point
	source.inventory, source.err = collect(root)
	return store.PinOnLaunch(ctx, l.Pin, l.Dir, func(ctx context.Context, tx *sql.Tx, store *draft.Store) (draft.Result, error) {
		result, err := p.Complete(ctx, tx, store, r)
		if err != nil {
			return draft.Result{}, err
		}
		if result.Operation != r.Operation || r.Expires <= time.Now().Unix() {
			return draft.Result{}, errMismatch
		}
		return result, nil
	})
}

type publication struct {
	Publications
	image     string
	journal   *SQLiteJournal
	point     Transfer
	finish    draft.Request
	inventory draft.Inventory
	measured  *draft.Snapshot
	err       error
}

func (s *publication) check(ctx context.Context, tx *sql.Tx, edit draft.Request) error {
	r := s.finish
	if r.Operation == edit.Operation || r.Expires <= time.Now().Unix() {
		return errMismatch
	}
	edit.Expected++
	edit.Operation, edit.Action, edit.ArgumentDigest, edit.Expires = r.Operation, "finish", r.ArgumentDigest, r.Expires
	if r != edit {
		return errMismatch
	}
	return s.Authorize(ctx, tx, r)
}

func (s *publication) Enqueue(context.Context, *sql.Tx, draft.Request, int64) error {
	return errMismatch
}

func (s *publication) Snapshot(ctx context.Context, tx *sql.Tx, r draft.Request) (draft.Snapshot, error) {
	if r != s.finish {
		return draft.Snapshot{}, errMismatch
	}
	if err := s.journal.recordTx(ctx, tx, s.point, readLatest, s.check); err != nil {
		return draft.Snapshot{}, err
	}
	seal, err := s.Seal(ctx, tx, s.point, r)
	if err != nil {
		return draft.Snapshot{}, err
	}
	if seal.Owner != r.Owner || seal.Draft != r.Draft || seal.Generation != r.Expected || seal.Digest != s.image {
		return draft.Snapshot{}, errMismatch
	}
	snapshot, err := seal.Collected(s.inventory, s.err)
	if err == nil {
		s.measured = &snapshot
	}
	return snapshot, err
}

func (s *publication) Program(ctx context.Context, tx *sql.Tx, r draft.Request, out draft.Result) (draft.Publication, string, error) {
	if out.Digest != s.image {
		return draft.Publication{}, "", errMismatch
	}
	pub, path, err := s.Publications.Program(ctx, tx, r, out, s.measured)
	if err == nil && s.measured != nil && s.finish.Expires <= time.Now().Unix() {
		return draft.Publication{}, "", errMismatch
	}
	return pub, path, err
}
