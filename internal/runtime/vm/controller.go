package vm

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// ControllerConfig is what the runtime of a controller-only server needs.
// Images holds the configurations of the images its workers boot, never a
// disk (vmimage.OpenConfigs).
type ControllerConfig struct {
	DataDir string
	Images  Images
	Hosts   Hosts
}

// NewController returns a Runtime whose sessions all run on Hosts. It has
// no Docker daemon, starts no VM here and sets up no network, so it needs
// neither KVM nor a guest kernel, and refuses what would run on this
// machine with runtime.ErrControllerOnly. A data directory that holds VMs
// of this server is refused: nothing here could reach or end them.
func NewController(ctx context.Context, cfg ControllerConfig) (*Runtime, error) {
	if cfg.DataDir == "" || cfg.Images == nil || cfg.Hosts == nil {
		return nil, errors.New("vm runtime: a controller needs its data directory, the image configurations and the machines its sessions run on")
	}
	docker, err := runtime.NoDocker()
	if err != nil {
		return nil, err
	}
	rt := &Runtime{Docker: docker}
	rt.vms = newEngine(Config{
		Docker: docker, DataDir: cfg.DataDir, Images: cfg.Images, controller: true,
		HostCheck: func() error { return runtime.ErrControllerOnly },
	}, SystemdUnits{}, dialHelper)
	keys, err := rt.vms.keys()
	if err != nil {
		return nil, err
	}
	if len(keys) > 0 {
		return nil, fmt.Errorf("vm runtime: %s holds %d VMs of this server, such as %s, which a controller-only server cannot run: %w",
			rt.vms.root, len(keys), keys[0], runtime.ErrControllerOnly)
	}
	if rt.remote, err = newRemote(ctx, cfg.Hosts); err != nil {
		return nil, err
	}
	rt.vms.remoteGuest = rt.remote.guest
	return rt, nil
}

// CheckSubpathAPI passes on a controller, whose sessions get their files
// from the file service and never from Docker.
func (r *Runtime) CheckSubpathAPI(ctx context.Context) error {
	if r.vms.cfg.controller {
		return nil
	}
	return r.Docker.CheckSubpathAPI(ctx)
}
