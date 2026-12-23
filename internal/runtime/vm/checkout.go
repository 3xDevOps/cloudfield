package vm

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/vmimage"
)

// CheckoutDisks is the server's record of the session checkouts that live
// on disks of their VMs.
type CheckoutDisks interface {
	// VMCheckoutDisk gives the disk of the session checkout whose server
	// path a worktree mount names, which the VM mounts at target, its files
	// owned by uid:gid. ok is false for a checkout the VM shares from the
	// server instead.
	VMCheckoutDisk(ctx context.Context, path, target string, uid, gid int) (qcow2 string, checkout guest.Checkout, ok bool, err error)
	// VMCheckout is who the checkout key is now. ok is false for one the
	// server records no longer.
	VMCheckout(key domain.RunID, uid, gid int) (checkout guest.Checkout, ok bool, err error)
	// InstallVMCheckoutHead brings g the objects of the Head the checkout
	// key's first boot puts its branch at, before Setup.
	InstallVMCheckoutHead(ctx context.Context, key domain.RunID, g *guest.Git) error
	// CheckoutReset records that the boot put the checkout key's Settings
	// in place, and what that reset did.
	CheckoutReset(key domain.RunID, reset guest.Reset) error
	// RestoreVMCheckoutCarry gives the checkout key, on a disk a boot has
	// yet to start its session on, the git work its last sandbox left
	// that a commit could not hold, after Setup.
	RestoreVMCheckoutCarry(ctx context.Context, key domain.RunID, g *guest.Git) error
}

// checkoutDisk is a worktree mount whose checkout lives on its own disk.
type checkoutDisk struct {
	Target   string         `json:"target"`
	Disk     vmimage.Disk   `json:"disk"`
	Checkout guest.Checkout `json:"checkout"`
}

// checkoutDisks splits the spec's checkouts into those on disks of their
// own and those the VM shares from the server.
func (e *engine) checkoutDisks(ctx context.Context, spec runtime.Spec) (disks []checkoutDisk, shared []runtime.Mount, err error) {
	all := checkouts(spec)
	if e.cfg.CheckoutDisks == nil {
		return nil, all, nil
	}
	uid, gid, err := numericOwner(spec.User)
	if err != nil {
		return nil, nil, err
	}
	for _, m := range all {
		disk, checkout, ok, err := e.cfg.CheckoutDisks.VMCheckoutDisk(ctx, m.HostPath, m.ContainerPath, uid, gid)
		if err != nil {
			return nil, nil, fmt.Errorf("vm runtime: checkout disk for %s: %w", m.ContainerPath, err)
		}
		if ok {
			disks = append(disks, checkoutDisk{Target: m.ContainerPath, Disk: vmimage.Disk{Path: disk, Format: vmimage.FormatQcow2}, Checkout: checkout})
		} else {
			shared = append(shared, m)
		}
	}
	return disks, shared, nil
}

func numericOwner(user string) (int, int, error) {
	if user == "" {
		return 0, 0, nil
	}
	uidText, gidText, _ := strings.Cut(user, ":")
	uid, err := strconv.Atoi(uidText)
	if err != nil {
		return 0, 0, fmt.Errorf("vm runtime: a session with its checkout on a disk needs a numeric user, not %q", user)
	}
	gid := uid
	if gidText != "" {
		if gid, err = strconv.Atoi(gidText); err != nil {
			return 0, 0, fmt.Errorf("vm runtime: a session with its checkout on a disk needs a numeric group, not %q", user)
		}
	}
	return uid, gid, nil
}

func checkoutSerial(i int) string { return "repo" + strconv.Itoa(i) }

// checkoutIdentities returns who each checkout on a disk of rec's VM is for
// the guest to record, asked of the server again at every boot: a claim
// moves a spare session's checkout to another base and branch after its VM
// was made, and the guest's diffs count from the base its last boot named.
// rec keeps what was answered.
func (e *engine) checkoutIdentities(rec *record) ([]guest.Checkout, error) {
	uid, gid, err := numericOwner(rec.User)
	if err != nil {
		return nil, err
	}
	out, moved := make([]guest.Checkout, len(rec.CheckoutDisks)), false
	for i, c := range rec.CheckoutDisks {
		now, ok, err := e.cfg.CheckoutDisks.VMCheckout(domain.RunID(c.Checkout.Key), uid, gid)
		if err != nil {
			return nil, fmt.Errorf("vm runtime: checkout at %s: %w", c.Target, err)
		}
		settings, exclude, ignored := now.Settings, now.Exclude, now.Ignored
		now.Settings, now.Exclude, now.Ignored = "", "", ""
		if ok && now != c.Checkout {
			rec.CheckoutDisks[i].Checkout, moved = now, true
		}
		out[i] = rec.CheckoutDisks[i].Checkout
		out[i].Settings, out[i].Exclude, out[i].Ignored = settings, exclude, ignored
	}
	if moved {
		return out, e.store(rec)
	}
	return out, nil
}

// Git returns the git service of the session VM of run, which serves while
// the VM runs, also after the session's main process exited. Under the
// context of a rescue of run's checkouts it is the rescue VM's
// (WithCheckoutRescue).
func (r *Runtime) Git(ctx context.Context, run domain.RunID) (*guest.Git, error) {
	key := string(run)
	if g, ok := rescuedGit(ctx, key); ok {
		return g, nil
	}
	if v, ok := r.remote.on(key); ok {
		return r.remote.gitClient(ctx, v)
	}
	if err := checkKey(key); err != nil {
		return nil, err
	}
	rec, err := r.vms.load(key)
	if errors.Is(err, runtime.ErrNotFound) {
		return nil, fmt.Errorf("vm runtime: VM %s: %w: %w", key, guest.ErrVMNotRunning, err)
	}
	if err != nil {
		return nil, err
	}
	up, err := r.vms.running(ctx, key)
	if err != nil {
		return nil, err
	}
	// A halted guest answers nothing until it resumes, and one booting for
	// capture until BootForCapture returns. Until EndCapture, only the
	// capture's own calls reach it: a write after the capture staged the
	// tree would be in no commit.
	captured := r.vms.flag(r.vms.captured, key) && !runtime.IsForCapture(ctx)
	if !up || rec.Saved || r.vms.flag(r.vms.capture, key) || captured || r.vms.halted(ctx, key) {
		return nil, fmt.Errorf("vm runtime: VM %s: %w", key, guest.ErrVMNotRunning)
	}
	return r.vms.gitClient(key)
}
