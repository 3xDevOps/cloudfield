package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/workercapture"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	releasev1 "github.com/cloudfield-ai/cloudfield/wire/release/v1"
)

// InspectRelease reconstructs a pending release from an immutable controller
// snapshot. The Git archive needs separate verification against the returned
// receipts. Only the live request supplies the challenge.
func InspectRelease(ctx context.Context, dataDir, operationID string) (releasev1.Capture, error) {
	return inspectRelease(ctx, dataDir, operationID, "")
}

func inspectRelease(ctx context.Context, dataDir, operationID, imageDigest string) (releasev1.Capture, error) {
	var none releasev1.Capture
	root, rootErr := OpenCutRoot(dataDir)
	if rootErr != nil {
		return none, rootErr
	}
	defer func() { _ = root.Close() }()
	open := func(rel string) (*os.File, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return OpenCutFile(root, rel)
	}
	read := cutReader(open)
	op, err := workerrelease.Pending(operationID, func(name string) ([]byte, error) {
		return read("workers/releases/" + name)
	})
	if err != nil {
		return none, fmt.Errorf("server: inspect pending operation: %w", err)
	}
	q := op.Request
	run := string(q.Run)
	wantID := fmt.Sprintf("end-%s-%d-%d", run, q.Generation, op.Wake)
	if op.Frozen != nil {
		wantID = timedReleaseID(q.Run, q.Generation, op.Wake)
	}
	if op.ID != wantID || !filepath.IsLocal(run) || filepath.Base(run) != run || run == "." {
		return none, store.ErrConflict
	}
	scope, err := releaseScope(ctx, root, op, read, imageDigest)
	if err != nil {
		return none, fmt.Errorf("server: inspect release reservation: %w", err)
	}
	db, closeDB, err := OpenCutDB(ctx, root)
	if err != nil {
		return none, err
	}
	defer closeDB()
	row, err := db.GetRun(ctx, q.Run)
	if err != nil {
		return none, err
	}
	if row.Machine != q.Worker || row.VMGeneration != q.Generation || len(row.Extras) != 0 {
		return none, store.ErrConflict
	}
	point, park, err := workercapture.Stored(ctx, db, op)
	if err != nil {
		return none, err
	}
	inv := workerrelease.Inventory{Worker: q.Worker, Booted: true, Stopped: true, Wake: point.Wake, Disk: point.Disk, Checkouts: []domain.RunID{q.Run}}
	if err = workerrelease.VerifyInventory(op, inv); err != nil {
		return none, err
	}
	if op.Frozen != nil {
		raw, readErr := read("scheduler/" + run + ".json")
		if readErr != nil {
			return none, readErr
		}
		if err = scheduler.InspectTimedWorker(raw, row.WorkspaceID, releaseIntent(op), point.At); err != nil {
			return none, err
		}
	}
	c, err := captureOfRelease(ctx, db, scope, op, op.Frozen != nil)
	if err != nil {
		return none, err
	}
	if err := artifact.InspectLocal(ctx, open, point, park); err != nil {
		return none, err
	}
	if err := ctx.Err(); err != nil {
		return none, err
	}
	return c, nil
}

// The operation names neither the operator nor the cell. Require exactly
// one matching reservation and check it against the original admission.
func releaseScope(ctx context.Context, root *os.File, op workerrelease.Operation, read func(string) ([]byte, error), imageDigest string) (workerplacement.Scope, error) {
	var scope workerplacement.Scope
	const dir = "workers/reservations"
	d, err := OpenCutFile(root, dir)
	if err != nil {
		return scope, err
	}
	defer func() { _ = d.Close() }()
	q := op.Request
	a := q.Admission
	for {
		if err := ctx.Err(); err != nil {
			return scope, err
		}
		names, err := d.Readdirnames(128)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return scope, err
		}
		for _, name := range names {
			if !strings.HasSuffix(name, ".json") {
				continue
			}
			b, err := read(dir + "/" + name)
			if err != nil {
				return scope, err
			}
			r, err := workerplacement.InspectReservation(name, b)
			if err != nil {
				return scope, err
			}
			if r.Request.Team != q.Team || r.Request.Session != string(q.Run) || r.Request.Generation != q.Generation {
				continue
			}
			st, selected := r.Statement()
			if scope.Operator != "" || !selected || r.Operator == "" || st.Cell == "" || r.Request.Kind != string(vmkind.Session) ||
				st.Worker != q.Worker || st.Controller != q.Controller || st.CreateID != q.CreateID ||
				st.Epoch != a.Epoch || st.Seq != a.Seq || r.OrderRef != a.GrantID ||
				r.Create.State != hostcall.StatusDone || r.Boot.State != hostcall.StatusDone ||
				imageDigest != "" && r.ImageDigest != imageDigest {
				return scope, store.ErrConflict
			}
			scope = workerplacement.Scope{Operator: r.Operator, Cell: st.Cell, Team: st.Team, Controller: st.Controller, Epoch: op.Epoch}
		}
	}
	if scope.Operator == "" {
		return scope, workerplacement.ErrNoSelection
	}
	return scope, nil
}

func cutReader(open func(string) (*os.File, error)) func(string) ([]byte, error) {
	return func(rel string) ([]byte, error) {
		f, err := open(rel)
		if err != nil {
			return nil, err
		}
		const limit = 16 << 20
		b, err := io.ReadAll(io.LimitReader(f, limit+1))
		if err = errors.Join(err, f.Close()); err != nil {
			return nil, err
		}
		if len(b) > limit {
			return nil, errors.New("server: oversized release record")
		}
		return b, nil
	}
}
