package vm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

var (
	_ runtime.CaptureRuntime     = (*Runtime)(nil)
	_ runtime.ColdCaptureRuntime = (*Runtime)(nil)
)

// captureMain is the main process of a VM booted for capture.
var captureMain = []string{"/bin/sh", "-c", "exec sleep infinity"}

// BootForCapture starts the stopped session VM id with captureMain in place
// of its command, which for a Standard session would run the agent with its
// task again, and without its setup script. Its checkouts are set up and
// served as in any boot. A saved VM is restored instead, as its saved memory
// may hold writes its disks do not, with its session frozen, and cold-starts
// only when the restore fails. A VM that runs with its vCPUs stopped, as the disk guard or a
// failed save leaves it, has them started, with its session frozen. Either
// way its session's processes stay frozen if they were.
func (r *Runtime) BootForCapture(ctx context.Context, id runtime.ID) error {
	if v, ok := r.onHost(id); ok {
		return r.remote.capture(ctx, v)
	}
	key, ok := vmKey(id)
	if !ok {
		return fmt.Errorf("vm runtime: only a session VM boots for capture, not %s", id)
	}
	rec, err := r.vms.load(key)
	if err != nil {
		return err
	}
	if !rec.session() {
		return fmt.Errorf("vm runtime: only a session VM boots for capture, not %s", key)
	}
	r.vms.setFlag(r.vms.captured, key, true)
	r.vms.setFlag(r.vms.capture, key, true)
	defer r.vms.setFlag(r.vms.capture, key, false)
	if rec.Saved {
		err = r.vms.restore(ctx, key)
		// A sleep saves a session running; it must not work on past its end.
		if err == nil && !rec.Frozen && len(rec.CheckoutDisks) > 0 {
			err = r.vms.pause(ctx, key)
		}
		if err == nil {
			return nil
		}
		// A restore can fail after its guest resumed with its own command.
		if stopErr := r.vms.stop(ctx, key, 0); stopErr != nil {
			return errors.Join(err, stopErr)
		}
		slog.Warn("vm runtime: restore a saved VM for capture; starting it from its disks", "vm", key, "error", err)
	}
	unlock, err := r.vms.lockCtx(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	if r.vms.halted(ctx, key) {
		if err = r.vms.resumeGuest(ctx, rec); err != nil {
			return fmt.Errorf("vm runtime: start the vCPUs of VM %s for capture: %w", key, err)
		}
		if rec, err = r.vms.load(key); err == nil && !rec.Frozen && len(rec.CheckoutDisks) > 0 {
			err = r.vms.freezeSession(ctx, rec)
		}
		if err != nil {
			return fmt.Errorf("vm runtime: freeze the session of VM %s for capture: %w", key, err)
		}
		return nil
	}
	return r.vms.startLocked(ctx, key)
}

// capture is BootForCapture of a VM on another machine. A session that
// sleeps there has its processes frozen and its guest up, whose git service
// answers, and so does that of one whose Main has exited while its VM is
// up: each stays as it is. A VM that is off is not booted there yet.
func (m *remote) capture(ctx context.Context, v *remoteVM) error {
	st, err := m.up(ctx, v, "capture")
	switch {
	case errors.Is(err, guest.ErrVMNotRunning):
		return fmt.Errorf("its VM on machine %s is switched off, and the main machine cannot start one there only to commit: %w", v.host, err)
	case err != nil:
		return err
	case st.GetFrozen() || len(st.GetHolds()) > 0:
		return fmt.Errorf("vm runtime: capture VM %s on machine %s: the machine holds it", v.run, v.host)
	}
	return nil
}

// CaptureCold reports whether id runs captureMain, as its record says.
func (r *Runtime) CaptureCold(id runtime.ID) bool {
	key, ok := vmKey(id)
	if !ok {
		return false
	}
	if _, remote := r.onHost(id); remote {
		return false
	}
	rec, err := r.vms.load(key)
	return err == nil && rec.CaptureMain && !rec.Exited
}

// StopCold stops id, which runs captureMain, and powers it off rather than
// let it linger: its checkout was the capture's to finish, and is.
func (r *Runtime) StopCold(ctx context.Context, id runtime.ID, grace time.Duration) error {
	if v, ok := r.onHost(id); ok {
		return v.notHere("stop")
	}
	key, ok := vmKey(id)
	if !ok {
		return fmt.Errorf("vm runtime: only a session VM boots for capture, not %s", id)
	}
	if err := r.vms.stop(ctx, key, grace); err != nil {
		return err
	}
	return r.vms.powerOffExited(ctx, key)
}

// EndCapture lets id's VM serve git to every caller again, and be frozen.
func (r *Runtime) EndCapture(id runtime.ID) {
	if key, ok := vmKey(id); ok {
		r.vms.setFlag(r.vms.captured, key, false)
	}
}
