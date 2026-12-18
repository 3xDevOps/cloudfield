package vm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
)

// ErrNoHelpers is a VM whose guest runs no helpers beside its session: it
// booted while Config.Helpers was off or on an older helper binary, or it
// runs on another machine. Such a session's helper needs a VM of its own.
var ErrNoHelpers = errors.New("vm runtime: the VM runs no helpers beside its session")

// HelperClient returns the guest client of run's VM for the helper calls
// (engineering/vm-guest.md#helpers): StartHelper, FreezeHelper,
// QuiesceHelper, RemoveHelper, HelperStats, and Spawn with
// ProcessSpec.Helper set. Git returns the client for Cut and Park.
func (r *Runtime) HelperClient(ctx context.Context, run domain.RunID) (*guest.Client, error) {
	key := string(run)
	if _, ok := r.remote.on(key); ok {
		return nil, fmt.Errorf("%w: VM %s runs on another machine", ErrNoHelpers, key)
	}
	h, _, err := r.vms.reach(ctx, key)
	if err != nil {
		return nil, err
	}
	client, ok := h.(guestClient)
	if !ok {
		return nil, fmt.Errorf("%w: VM %s", ErrNoHelpers, key)
	}
	info, err := client.Ping(ctx)
	if err != nil {
		return nil, fmt.Errorf("vm runtime: ask VM %s about helpers: %w", key, err)
	}
	if !info.Helpers {
		return nil, fmt.Errorf("%w: VM %s", ErrNoHelpers, key)
	}
	return client.Client, nil
}

// LinkHelperSockets makes each vsock port of run's VM reach the host
// socket links names for it, for the sockets of a helper StartHelper is
// about to get. A boot of the VM drops the links, so the caller links
// again before it repeats StartHelper. A port another socket holds is
// refused.
func (r *Runtime) LinkHelperSockets(run domain.RunID, links map[uint32]string) error {
	for port, target := range links {
		link, err := r.helperLink(run, port)
		if err != nil {
			return err
		}
		current, err := os.Readlink(link)
		switch {
		case err == nil && current == target:
			continue
		case err == nil:
			return fmt.Errorf("vm runtime: port %d of VM %s already reaches another socket", port, run)
		case !errors.Is(err, fs.ErrNotExist):
			return fmt.Errorf("vm runtime: read socket link: %w", err)
		}
		if err = os.Symlink(target, link); err != nil {
			return fmt.Errorf("vm runtime: link socket %s: %w", target, err)
		}
	}
	return nil
}

// UnlinkHelperSockets removes the links LinkHelperSockets made for ports.
func (r *Runtime) UnlinkHelperSockets(run domain.RunID, ports []uint32) error {
	for _, port := range ports {
		link, err := r.helperLink(run, port)
		if err != nil {
			return err
		}
		if err = os.Remove(link); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("vm runtime: remove socket link: %w", err)
		}
	}
	return nil
}

func (r *Runtime) helperLink(run domain.RunID, port uint32) (string, error) {
	key := string(run)
	if err := checkKey(key); err != nil {
		return "", err
	}
	if port < guest.HelperPortBase {
		return "", fmt.Errorf("vm runtime: a helper's socket needs a port from %d up, not %d", guest.HelperPortBase, port)
	}
	return r.vms.path(key, vsockSocket) + "_" + strconv.FormatUint(uint64(port), 10), nil
}
