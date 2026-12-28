package scheduler

import (
	"context"
	"fmt"
	"io"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// The runtime calls that are no stop and no removal and that diskVMs does not
// already record as a change to the host: the reclaim ladder makes none.

func (r *diskVMs) Exec(ctx context.Context, id runtime.ID, argv []string, workDir string) (int, string, string, error) {
	r.byReclaimLadder(&r.ran, fmt.Sprintf("exec of %q in %s", argv, id))
	return r.checkoutVMs.Exec(ctx, id, argv, workDir)
}

func (r *diskVMs) ExportImage(ctx context.Context, ref string) (io.ReadCloser, error) {
	r.byReclaimLadder(&r.ran, "export of image "+ref)
	return r.checkoutVMs.ExportImage(ctx, ref)
}

func (r *diskVMs) TagImage(ctx context.Context, source, target string) error {
	r.byReclaimLadder(&r.ran, "tag of image "+source+" as "+target)
	return r.checkoutVMs.TagImage(ctx, source, target)
}

func (r *diskVMs) Pause(ctx context.Context, id runtime.ID) error {
	r.byReclaimLadder(&r.ran, fmt.Sprintf("pause of %s", id))
	return r.checkoutVMs.Pause(ctx, id)
}

func (r *diskVMs) Resume(ctx context.Context, id runtime.ID) error {
	r.byReclaimLadder(&r.ran, fmt.Sprintf("resume of %s", id))
	return r.checkoutVMs.Resume(ctx, id)
}

func (r *diskVMs) Attach(ctx context.Context, id runtime.ID) (runtime.Attachment, error) {
	r.byReclaimLadder(&r.ran, fmt.Sprintf("attach to %s", id))
	return r.checkoutVMs.Attach(ctx, id)
}

func (r *diskVMs) ExecTTY(ctx context.Context, id runtime.ID, argv []string, workDir string, cols, rows uint) (runtime.Attachment, error) {
	r.byReclaimLadder(&r.ran, fmt.Sprintf("terminal exec of %q in %s", argv, id))
	return r.checkoutVMs.ExecTTY(ctx, id, argv, workDir, cols, rows)
}

func (r *diskVMs) StartExecTTY(ctx context.Context, id runtime.ID, spec runtime.ExecSpec) (runtime.ManagedExec, error) {
	r.byReclaimLadder(&r.ran, fmt.Sprintf("managed terminal exec of %q in %s", spec.Argv, id))
	return r.checkoutVMs.StartExecTTY(ctx, id, spec)
}

func (r *diskVMs) StartExecPipe(ctx context.Context, id runtime.ID, spec runtime.ExecSpec) (runtime.ManagedExec, error) {
	r.byReclaimLadder(&r.ran, fmt.Sprintf("managed exec of %q in %s", spec.Argv, id))
	return r.checkoutVMs.StartExecPipe(ctx, id, spec)
}

func (r *diskVMs) SetCommand(ctx context.Context, id runtime.ID, command []string) error {
	r.byReclaimLadder(&r.ran, fmt.Sprintf("change of the command of %s to %q", id, command))
	return r.checkoutVMs.SetCommand(ctx, id, command)
}
