package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/draft"
	"github.com/cloudfield-ai/cloudfield/internal/draftterminal"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

// EditorRoute identifies the held editor. Point and its capture sequence
// are filled from the journal when checking a stopped editor.
type EditorRoute struct {
	WorkerCreate
	Wake     uint64
	Sequence int64
	Point    artifact.Point
}

// ReserveEditor selects a held worker without issuing work. CheckEditor
// checks the reservation for an empty transfer, otherwise the authenticated
// capture and any destination. RunEditor reconciles by operation on retry.
type EditorWorkers interface {
	ReserveEditor(context.Context, assistant.InstallJob) (EditorRoute, error)
	CheckEditor(context.Context, assistant.InstallJob, EditorRoute, draftterminal.Transfer) (int64, error)
	RunEditor(context.Context, assistant.InstallJob, EditorRoute) (artifact.Point, io.ReadCloser, error)
	StageEditor(context.Context, workerrecovery.Target, workerrecovery.Restore) error
}

func editorEdit(r draft.Request) draftterminal.Edit {
	return draftterminal.Edit{Owner: r.Owner, Draft: r.Draft, Operation: r.Operation, Generation: r.Expected + 1}
}

func reservedEditor(ctx context.Context, tx *sql.Tx, r draft.Request) (EditorRoute, error) {
	var raw []byte
	request, err := json.Marshal(r)
	if err != nil {
		return EditorRoute{}, err
	}
	err = tx.QueryRowContext(ctx, `SELECT e.route FROM install_editors e JOIN install_reservations r USING(operation)
 WHERE r.operation=? AND r.request=?`, r.Operation, request).Scan(&raw)
	if err != nil {
		return EditorRoute{}, err
	}
	var route EditorRoute
	if json.Unmarshal(raw, &route) != nil || route.Worker == "" || route.OrderRef == "" || route.Session == "" || route.Session != r.Session ||
		route.CreateID == "" || route.Generation <= 0 || route.Wake == 0 || route.Sequence != 0 || route.Point != (artifact.Point{}) {
		return EditorRoute{}, errInstallScope
	}
	return route, nil
}

func (i *installations) checkEditorRoute(ctx context.Context, tx *sql.Tx, job assistant.InstallJob, route EditorRoute) error {
	current, err := i.installs.Pickup(ctx, tx, editorEdit(job.Edit))
	if err != nil {
		return err
	}
	stored, err := reservedEditor(ctx, tx, job.Edit)
	if err != nil {
		return err
	}
	if current != job || route != stored {
		return errInstallScope
	}
	return nil
}
