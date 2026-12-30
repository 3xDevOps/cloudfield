package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/sshd/workerlink"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerdisks"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

// EditorStop ties worker removal to the disk retained by the edit journal.
type EditorStop struct {
	Reservation workerplacement.Reservation
	Wake        uint64
	Edit        draft.Request
	Point       artifact.Point
	Sequence    int64
	RemovalID   string
}

type editorCapture struct {
	EditorStop
	Admission workercheck.Admission
	Stopped   bool
}

func (e editorCapture) destroy() (*hostpb.CallRequest, error) {
	r := e.Reservation
	return fleetsession.TerminalDestroy(r.Worker, r.Request.Team, r.Request.Controller, r.Request.Session, r.Request.Generation, e.Admission, e.Wake, e.Point.Disk, e.Sequence+1)
}

func readEditorCapture(ctx context.Context, tx *sql.Tx, edit draft.Request) (editorCapture, bool, error) {
	var raw []byte
	var removed bool
	var zero editorCapture
	if tx == nil || edit.Operation == "" {
		return zero, false, errInstallScope
	}
	if err := tx.QueryRowContext(ctx, "SELECT evidence,removed FROM editor_captures WHERE operation=?", edit.Operation).Scan(&raw, &removed); err != nil {
		return zero, false, err
	}
	var e editorCapture
	if json.Unmarshal(raw, &e) != nil {
		return zero, false, errInstallScope
	}
	r, a, p := e.Reservation, e.Admission, e.Point
	q := r.Request
	kind, _ := vmkind.WorkerSandbox(q.Session)
	if e.Edit != edit || q.Team != edit.Team || q.Session != edit.Session || q.Generation != 1 || kind != vmkind.Terminal || q.Kind != string(kind) ||
		!r.Held || r.HoldID == "" || r.Worker == "" || r.Create.State != hostcall.StatusDone || r.Boot.State != hostcall.StatusDone ||
		r.Boot.Seq < 3 || e.Sequence < r.Boot.Seq || a.Under != workercheck.UnderOrder || a.CreateID != q.CreateID || a.Epoch != q.Epoch || a.GrantID != r.OrderRef || a.Seq != r.Seq || a.CreatedAt.IsZero() ||
		p.Manifest != (artifact.Digest{}) || p.At.IsZero() || p.Live || p.Size != vm.DraftDiskBytes || p.Disk == (artifact.Digest{}) || e.Wake == 0 || p.Wake != e.Wake ||
		string(p.Run) != q.Session || p.Generation != q.Generation || !e.Stopped && (e.RemovalID != "" || p.Clean || removed) {
		return zero, false, errInstallScope
	}
	if e.Stopped {
		req, err := e.destroy()
		if err != nil || req.GetOpId() != e.RemovalID {
			return zero, false, errInstallScope
		}
	}
	return e, removed, nil
}

func retainedCapture(ctx context.Context, tx *sql.Tx, original draft.Request) (editorCapture, bool, error) {
	e, removed, err := readEditorCapture(ctx, tx, original)
	if err != nil {
		return editorCapture{}, false, err
	}
	route, err := RetainedEditor(ctx, tx, original)
	if err != nil {
		return editorCapture{}, false, err
	}
	e.Point.Manifest = route.Point.Manifest
	if route.WorkerCreate != createOf(e.Reservation) || route.Wake != e.Wake || route.Point != e.Point || route.Sequence != e.Sequence {
		return editorCapture{}, false, errInstallScope
	}
	return e, removed, nil
}

func InspectEditorStop(ctx context.Context, tx *sql.Tx, original draft.Request) (EditorStop, error) {
	e, removed, err := retainedCapture(ctx, tx, original)
	if err != nil {
		return EditorStop{}, err
	}
	if !e.Stopped || !removed {
		return EditorStop{}, errInstallScope
	}
	return e.EditorStop, nil
}

// Remember the authenticated export before Retain can refer to it. An
// uncertain reply may be reconciled only against the identical export.
func (i *installations) rememberCapture(ctx context.Context, job assistant.InstallJob, route EditorRoute, e editorCapture) (artifact.Point, error) {
	var zero artifact.Point
	tx, err := i.db.BeginTx(ctx, nil)
	if err != nil {
		return zero, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, "UPDATE editor_captures SET removed=removed WHERE 0"); err != nil {
		return zero, err
	}
	if err = i.checkEditorRoute(ctx, tx, job, route); err != nil {
		return zero, err
	}
	previous, removed, err := readEditorCapture(ctx, tx, job.Edit)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return zero, err
	case removed:
		return zero, errInstallScope
	case previous.Sequence == e.Sequence:
		e.Point.At = previous.Point.At
		if previous != e {
			return zero, errInstallScope
		}
		return previous.Point, nil
	case previous.Stopped || previous.Sequence > e.Sequence || previous.Admission != e.Admission || previous.Reservation != e.Reservation:
		return zero, errInstallScope
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return zero, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO editor_captures(operation,evidence) VALUES(?,?) ON CONFLICT(operation) DO UPDATE SET evidence=excluded.evidence", job.Edit.Operation, raw); err != nil {
		return zero, err
	}
	if _, _, err = readEditorCapture(ctx, tx, job.Edit); err != nil {
		return zero, err
	}
	if err = tx.Commit(); err != nil {
		return zero, err
	}
	return e.Point, nil
}

// RemoveEditor uses the same operation on a retry, including when the
// worker has already retired the admission and only its removal mark remains.
func (s *Server) RemoveEditor(ctx context.Context, job assistant.InstallJob, route EditorRoute) error {
	w, workerErr := s.editorWorkers()
	if workerErr != nil {
		return workerErr
	}
	i := s.installs
	current := func(tx *sql.Tx) (editorCapture, bool, error) {
		base := EditorRoute{WorkerCreate: route.WorkerCreate, Wake: route.Wake}
		if err := i.checkEditorRoute(ctx, tx, job, base); err != nil {
			return editorCapture{}, false, err
		}
		e, removed, err := retainedCapture(ctx, tx, job.Edit)
		if err != nil {
			return editorCapture{}, false, err
		}
		r, err := w.editorReservation(job, base.Generation)
		if err != nil {
			return editorCapture{}, false, err
		}
		if !e.Stopped || e.Point != route.Point || e.Sequence != route.Sequence || e.Reservation != r || createOf(r) != base.WorkerCreate || e.Wake != route.Wake {
			return editorCapture{}, false, errInstallScope
		}
		return e, removed, nil
	}
	defer i.objects.Hold()()
	if err := i.objects.CheckState(ctx, route.Point); err != nil {
		return err
	}
	tx, err := i.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	e, removed, err := current(tx)
	_ = tx.Rollback()
	if err != nil || removed {
		return err
	}
	req, err := e.destroy()
	if err != nil {
		return err
	}
	reply, callErr := editorResident(w, e.Reservation).Call(ctx, req)
	if err = editorReply(reply, e.RemovalID, callErr); err != nil {
		return err
	}
	tx, err = i.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	again, _, err := current(tx)
	if err != nil {
		return err
	}
	if again != e {
		return errInstallScope
	}
	if _, err = tx.ExecContext(ctx, "UPDATE editor_captures SET removed=1 WHERE operation=?", job.Edit.Operation); err != nil {
		return err
	}
	return tx.Commit()
}

func editorResident(w *workerSessions, r workerplacement.Reservation) workerlink.Resident {
	return workerlink.Resident{Links: w.control.Links, Scope: w.scope, Worker: r.Worker, Budgets: workerExport}
}

func editorState(ctx context.Context, x workerlink.Resident, route EditorRoute) (*hostpb.VMState, error) {
	list, err := x.List(ctx)
	if err != nil {
		return nil, err
	}
	if list.GetGroupFrozen() || list.GetFenced() {
		return nil, errInstallScope
	}
	var found *hostpb.VMState
	for _, v := range list.GetVms() {
		if v.GetRunId() != route.Session {
			continue
		}
		if found != nil || v.GetGeneration() != route.Generation || !v.GetBooted() || v.GetPartial() || v.GetWake() == 0 || v.GetSeq() < 3 {
			return nil, errInstallScope
		}
		found = v
	}
	if found == nil {
		return nil, errInstallScope
	}
	return found, nil
}

// The guest reserves a wake before thawing, including when rolling back
// a failed pause. Only the worker's answer for this wake and sequence
// can distinguish those cases after a lost reply.
func editorWakeCall(ctx context.Context, x workerlink.Resident, route EditorRoute, v *hostpb.VMState) (string, error) {
	for _, op := range []string{"resume", "pause"} {
		id := editorCallID(route, op, v.GetSeq())
		reply, err := x.Call(ctx, &hostpb.CallRequest{OpId: id, RunId: route.Session, Generation: route.Generation})
		if err != nil {
			return "", err
		}
		if reply.GetOpId() != id || !reply.GetRepeat() {
			continue
		}
		switch reply.GetStatus() {
		case hostcall.StatusDone:
			if op != "resume" || v.GetPaused() {
				return "", errInstallScope
			}
		case hostcall.StatusFailed, hostcall.StatusInterrupted:
		default:
			return "", errInstallScope
		}
		return op, nil
	}
	return "", errInstallScope
}

func (i *installations) resumedEditor(ctx context.Context, job assistant.InstallJob, route EditorRoute, r workerplacement.Reservation, v *hostpb.VMState) (EditorRoute, error) {
	if v.GetWake() == 0 || v.GetWake() != route.Wake+1 || v.GetSeq() <= r.Boot.Seq {
		return EditorRoute{}, errInstallScope
	}
	w, err := i.server.editorWorkers()
	if err != nil {
		return EditorRoute{}, err
	}
	if err = i.liveEditor(ctx, job, route); err != nil {
		return EditorRoute{}, err
	}
	op, err := editorWakeCall(ctx, editorResident(w, r), route, v)
	if err != nil {
		return EditorRoute{}, err
	}
	tx, err := i.db.BeginTx(ctx, nil)
	if err != nil {
		return EditorRoute{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err = i.checkEditorRoute(ctx, tx, job, route); err != nil {
		return EditorRoute{}, err
	}
	if op == "resume" {
		e, removed, readErr := retainedCapture(ctx, tx, job.Edit)
		if readErr != nil {
			return EditorRoute{}, readErr
		}
		if removed || e.Stopped || e.Reservation != r || e.Sequence+1 != v.GetSeq() || e.Wake != route.Wake {
			return EditorRoute{}, errInstallScope
		}
	} else {
		e, removed, readErr := readEditorCapture(ctx, tx, job.Edit)
		if readErr != nil && !errors.Is(readErr, sql.ErrNoRows) {
			return EditorRoute{}, readErr
		}
		if readErr == nil && (removed || e.Stopped || e.Reservation != r || e.Sequence >= v.GetSeq() || e.Wake >= route.Wake) {
			return EditorRoute{}, errInstallScope
		}
	}
	route.Wake = v.GetWake()
	raw, err := json.Marshal(route)
	if err != nil {
		return EditorRoute{}, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE install_editors SET route=? WHERE operation=?", raw, job.Edit.Operation); err != nil {
		return EditorRoute{}, err
	}
	return route, tx.Commit()
}

func editorCallID(route EditorRoute, op string, seq int64) string {
	id := sha256.Sum256(fmt.Appendf(nil, "editor %q %q %q %d %d %d", route.CreateID, route.Session, op, route.Generation, route.Wake, seq))
	return hex.EncodeToString(id[:])
}

func (i *installations) editorCall(ctx context.Context, x workerlink.Resident, job assistant.InstallJob, route EditorRoute, v *hostpb.VMState, op string) error {
	if err := i.liveEditor(ctx, job, route); err != nil {
		return err
	}
	seq := v.GetSeq() + 1
	req := &hostpb.CallRequest{OpId: editorCallID(route, op, seq), Op: op, RunId: route.Session, Generation: route.Generation, Seq: seq}
	reply, err := x.Call(ctx, req)
	return editorReply(reply, req.OpId, err)
}

func (i *installations) retainCheckpoint(ctx context.Context, job assistant.InstallJob, r workerplacement.Reservation, p artifact.Point, disk io.Reader) error {
	pub, err := i.publisher(ctx, editorEdit(job.Edit), InstallLaunchGrant{})
	if err != nil {
		return err
	}
	a := draftterminal.Adapter{Owner: job.Edit.Owner, Objects: i.objects, Journal: pub.Journal}
	t := draftterminal.Transfer{Version: 1, Edit: editorEdit(job.Edit), Target: workerrecovery.Target{Source: editorReservationSource(r)}, Point: p}
	_, err = a.Retain(ctx, t, disk)
	return err
}

func (i *installations) captureEditor(ctx context.Context, w *workerSessions, job assistant.InstallJob, route EditorRoute, r workerplacement.Reservation) (artifact.Point, io.ReadCloser, error) {
	var none artifact.Point
	x := editorResident(w, r)
	checkpoint := time.Now().Add(30 * time.Second)
	for {
		v, err := editorState(ctx, x, route)
		if err != nil {
			return none, nil, err
		}
		if v.GetWake() != route.Wake {
			route, err = i.resumedEditor(ctx, job, route, r, v)
			if err != nil {
				return none, nil, err
			}
		}
		if v.GetExited() {
			return i.editorExport(ctx, w, job, route, r, v, true)
		}
		if !v.GetPaused() && time.Now().After(checkpoint) {
			if err = i.editorCall(ctx, x, job, route, v, "pause"); err != nil {
				return none, nil, err
			}
			continue
		}
		if v.GetPaused() {
			p, disk, captureErr := i.editorExport(ctx, w, job, route, r, v, false)
			if captureErr != nil {
				return none, nil, captureErr
			}
			retainErr := i.retainCheckpoint(ctx, job, r, p, disk)
			if err = errors.Join(retainErr, disk.Close()); err != nil {
				return none, nil, err
			}
			if err = i.editorCall(ctx, x, job, route, v, "resume"); err != nil {
				return none, nil, err
			}
			checkpoint = time.Now().Add(30 * time.Second)
		}
		select {
		case <-ctx.Done():
			return none, nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (i *installations) editorExport(ctx context.Context, w *workerSessions, job assistant.InstallJob, route EditorRoute, r workerplacement.Reservation, v *hostpb.VMState, stopped bool) (artifact.Point, io.ReadCloser, error) {
	var none artifact.Point
	if err := i.liveEditor(ctx, job, route); err != nil {
		return none, nil, err
	}
	admitted, err := w.madeOf(ctx, r)
	if err != nil {
		return none, nil, err
	}
	req := fleetsession.ExportRequest{Run: editorReservationSource(r).Run, Generation: route.Generation, CreateID: route.CreateID, Epoch: r.Request.Epoch, Kind: fleetsession.ExportFrozen}
	if stopped {
		req.Kind = fleetsession.ExportStopped
		req.Finish = route.Wake
	}
	file, err := os.CreateTemp("", "worker-draft-*")
	if err != nil {
		return none, nil, err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	defer func() { _ = file.Close() }()
	e := editorCapture{EditorStop: EditorStop{Reservation: r, Wake: route.Wake, Edit: job.Edit, Sequence: v.GetSeq()}, Admission: admitted.Admission, Stopped: stopped}
	err = editorResident(w, r).Export(ctx, req, func(out fleetsession.Export) error {
		inv := out.Inventory
		if out.Kind != req.Kind || out.Instance == "" || inv.Worker != r.Worker || !inv.Booted || inv.Stopped != stopped || inv.Wake != route.Wake ||
			inv.Disk == (artifact.Digest{}) || len(inv.Checkouts) != 0 || out.StateName != "draft" || out.StateTarget != "/draft" || out.Size != vm.DraftDiskBytes || out.State == nil {
			return errInstallScope
		}
		e.Point = artifact.Point{Capture: artifact.Capture{Run: req.Run, Generation: route.Generation, Wake: route.Wake, At: time.Now().UTC(), Clean: stopped && out.Clean && v.GetExitCode() == 0}, Size: out.Size, Disk: inv.Disk}
		return (workerdisks.Image{Data: out.State, Size: out.Size, Digest: inv.Disk}).WriteRaw(file)
	})
	if err != nil {
		return none, nil, err
	}
	if stopped {
		destroy, destroyErr := e.destroy()
		if destroyErr != nil {
			return none, nil, destroyErr
		}
		e.RemovalID = destroy.GetOpId()
	}
	p, err := i.rememberCapture(ctx, job, route, e)
	if err != nil {
		return none, nil, err
	}
	reader, err := os.Open(file.Name())
	if err != nil {
		return none, nil, err
	}
	return p, reader, nil
}
