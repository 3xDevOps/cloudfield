package server

import (
	"context"
	"net/netip"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

// sharedHelpers is how the scheduler reaches session VMs for the helpers
// beside their sessions, or nil when sessions do not run in VMs. It does
// not depend on shared-helpers, which only lets new helpers be placed: a
// helper placed while it was on is still ended once it is off.
func sharedHelpers(rt runtime.Runtime) scheduler.HelperRuntime {
	vms, ok := rt.(*vm.Runtime)
	if !ok {
		return nil
	}
	return helperVMs{vms}
}

type helperVMs struct{ vms *vm.Runtime }

func (h helperVMs) HelperGuest(ctx context.Context, host domain.RunID) (scheduler.HelperGuest, error) {
	client, err := h.vms.HelperClient(ctx, host)
	if err != nil {
		return nil, err
	}
	return client, nil
}

func (h helperVMs) HelperGit(ctx context.Context, host domain.RunID) (scheduler.HelperGit, error) {
	git, err := h.vms.Git(ctx, host)
	if err != nil {
		return nil, err
	}
	return git, nil
}

func (h helperVMs) LinkHelperSockets(host domain.RunID, links map[uint32]string) error {
	return h.vms.LinkHelperSockets(host, links)
}

func (h helperVMs) UnlinkHelperSockets(host domain.RunID, ports []uint32) {
	h.vms.UnlinkHelperSockets(host, ports)
}

func (h helperVMs) HelperAddress(ctx context.Context, host, run domain.RunID) (netip.Addr, error) {
	return h.vms.HelperAddress(ctx, host, run)
}

func (h helperVMs) HelperID(host domain.RunID, ref guest.HelperRef) runtime.ID {
	return vm.HelperID(host, ref)
}

func (h helperVMs) HelperEnvKept(id runtime.ID) (bool, error) { return h.vms.HelperEnvKept(id) }

func (h helperVMs) ForgetHelper(id runtime.ID) error { return h.vms.ForgetHelper(id) }

func (h helperVMs) HelperValues(host domain.RunID, env, secret []string) error {
	return h.vms.HelperValues(host, env, secret)
}

func (h helperVMs) HostFrozen(host domain.RunID) (bool, error) { return h.vms.HostFrozen(host) }

func (h helperVMs) HelperUser(ctx context.Context, host domain.RunID) (int, int, error) {
	return h.vms.HelperUser(ctx, host)
}

func (h helperVMs) HelperSockets(mounts []runtime.Mount, ports []uint32) ([]guest.Socket, map[uint32]string, error) {
	return h.vms.HelperSockets(mounts, ports)
}

func (h helperVMs) StartHelperMain(ctx context.Context, id runtime.ID, spec runtime.ExecSpec, secret []string) error {
	return h.vms.StartHelperMain(ctx, id, spec, secret)
}
