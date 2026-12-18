package vm

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// helperIDPrefix starts the runtime ID of a helper beside a VM's session.
// It is no VM's ID: a call that does not route it below goes to Docker,
// which holds no such container, so nothing meant for a helper ever acts on
// the VM it runs in.
const helperIDPrefix = "vmhelper-"

// execPlace is where a managed command runs: in key's VM, and in the
// helper of that VM's session when helper names one. id is the runtime ID
// its identity carries.
type execPlace struct {
	key    string
	id     runtime.ID
	helper guest.HelperRef
}

// HelperID is the runtime ID of the helper ref beside host's session. Of
// the calls that take a runtime ID, a helper answers StartExecPipe,
// RecoverExec, Attach, Wait and Inspect; DialSocket answers
// errors.ErrUnsupported, since the guest connects to a socket in the VM's
// own view and not in a helper's, so the caller runs a process that dials
// it.
func HelperID(host domain.RunID, ref guest.HelperRef) runtime.ID {
	return runtime.ID(helperIDPrefix + strings.Join([]string{string(host), ref.Run, strconv.FormatUint(ref.Generation, 10), ref.Incarnation}, "/"))
}

func helperPlace(id runtime.ID) (execPlace, bool) {
	rest, ok := strings.CutPrefix(string(id), helperIDPrefix)
	if !ok {
		return execPlace{}, false
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 4 || slices.Contains(parts, "") {
		return execPlace{}, false
	}
	generation, err := strconv.ParseUint(parts[2], 10, 64)
	if err != nil {
		return execPlace{}, false
	}
	return execPlace{key: parts[0], id: id, helper: guest.HelperRef{Run: parts[1], Generation: generation, Incarnation: parts[3]}}, true
}

// helperMainID is the guest's ID of a helper's main process, one per life
// of the helper.
func helperMainID(ref guest.HelperRef) string {
	return "helper-main-" + ref.Run + "-" + ref.Incarnation
}

// StartHelperMain starts the main process of the helper id names, on a
// terminal, as a session VM's Start starts its session's: Attach reaches
// its terminal and Wait ends when it does, which is when the helper is
// removed or its VM stops. A repeat for a process that runs changes
// nothing.
func (r *Runtime) StartHelperMain(ctx context.Context, id runtime.ID, spec runtime.ExecSpec) error {
	place, ok := helperPlace(id)
	if !ok {
		return fmt.Errorf("vm runtime: %s is not a helper", id)
	}
	_, _, err := r.vms.spawn(ctx, place.key, guest.ProcessSpec{
		ID: helperMainID(place.helper), Argv: spec.Argv, Env: spec.Env, User: spec.User, Dir: spec.WorkingDir,
		TTY: &guest.Size{Cols: uint16(spec.Cols), Rows: uint16(spec.Rows)}, Helper: place.helper,
	})
	if err != nil {
		return fmt.Errorf("vm runtime: start helper %s in VM %s: %w", place.helper.Run, place.key, err)
	}
	return nil
}

func (e *engine) attachSessionHelper(ctx context.Context, place execPlace) (runtime.Attachment, error) {
	if _, err := e.requireRunning(ctx, place.key, "attach to a helper in"); err != nil {
		return nil, err
	}
	h, err := e.helper(place.key)
	if err != nil {
		return nil, err
	}
	return h.Process(helperMainID(place.helper)).Attach(true), nil
}

// waitSessionHelper waits for the helper's main process. A helper whose VM no
// longer runs is gone with it.
func (e *engine) waitSessionHelper(ctx context.Context, place execPlace) (runtime.ExitStatus, error) {
	h, err := e.helper(place.key)
	if err == nil {
		var code int
		if code, err = h.Process(helperMainID(place.helper)).Wait(ctx); err == nil {
			return runtime.ExitStatus{Code: code}, nil
		}
	}
	if ctx.Err() != nil {
		return runtime.ExitStatus{}, err
	}
	if up, upErr := e.running(ctx, place.key); errors.Is(err, guest.ErrNotFound) || upErr == nil && !up {
		return runtime.ExitStatus{}, fmt.Errorf("%w: helper %s of VM %s: %w", runtime.ErrNotFound, place.helper.Run, place.key, err)
	}
	return runtime.ExitStatus{}, err
}
