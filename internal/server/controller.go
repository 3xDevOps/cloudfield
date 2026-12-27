package server

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/vmimage"
)

// checkController is nil only for a Config a controller-only server may
// start with. The operator's settings are checked apart from it, once the
// store can audit a newer file: operator.Policy.RestoreForWorkers.
func checkController(cfg Config) error {
	var missing []string
	for _, need := range []struct {
		what string
		met  bool
	}{
		{"workers", cfg.Workers != nil},
		{"session-runtime vm", cfg.SessionRuntime == SessionRuntimeVM},
		{"durable-commits", cfg.DurableCommits},
		{"carry-git-work", cfg.CarryGitWork},
		{"scoped-sessions", cfg.ScopedSessions},
		{"vm-sleep-after above 0", cfg.VMSleepAfter > 0},
		{"vm-unload-after, or the operator's vm_unload_seconds, above 0", cfg.VMUnloadAfter > 0 || cfg.Operator != nil},
		{"shared-helpers off", !cfg.SharedHelpers},
	} {
		if !need.met {
			missing = append(missing, need.what)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("server: a controller-only server needs %s", strings.Join(missing, ", "))
	}
	if cfg.Runtime != nil {
		return errors.New("server: a controller-only server makes its own runtime, and Config.Runtime is set")
	}
	return nil
}

// newControllerRuntime is newVMRuntime for a server that runs no VM: it
// checks nothing of this machine and needs no Docker, KVM or guest kernel.
func newControllerRuntime(ctx context.Context, dataDir string, ledger *disk.Ledger, aliases []runtime.ImageAlias, hosts vm.Hosts) (*vm.Runtime, *vmimage.Store, error) {
	images, err := vmimage.OpenConfigs(filepath.Join(dataDir, "workers", "images"), ledger)
	if err != nil {
		return nil, nil, fmt.Errorf("server: open the store of image configurations: %w", err)
	}
	images.Aliases = aliases
	rt, err := vm.NewController(ctx, vm.ControllerConfig{DataDir: dataDir, Images: images, Hosts: hosts})
	if err != nil {
		return nil, nil, err
	}
	return rt, images, nil
}
