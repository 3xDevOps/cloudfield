package main

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"google.golang.org/grpc"

	"github.com/3xDevOps/cloudfield/internal/hostbare"
	"github.com/3xDevOps/cloudfield/internal/hostlink"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/vmkind"
	workerv1 "github.com/3xDevOps/cloudfield/wire/worker/v1"
)

// bareSweep is how often a host looks for bare VMs past their end.
const bareSweep = 10 * time.Second

// hostBare starts what ends this host's bare VMs at their ends, which
// runs whether or not the host still serves them: a machine whose join
// turned them off, or pinned no placement key, makes no new one and still
// removes the ones it has. services and epoch are nil on such a machine;
// otherwise services registers the calls the primary makes for them, and
// epoch takes the epoch each link's Hello showed.
func hostBare(ctx context.Context, dir string, engine *vm.Host, measure func() scheduler.MachineStatus) (services func(grpc.ServiceRegistrar), epoch func(int64) error, err error) {
	link, err := hostlink.ReadLink(dir)
	if err != nil {
		return nil, nil, err
	}
	svc, err := hostbare.New(ctx, hostbare.Config{
		Engine: engine,
		Dial: func(key string) (hostbare.Guest, error) {
			path, pathErr := engine.VsockPath(key)
			if pathErr != nil {
				return nil, pathErr
			}
			return hostbare.DialHelper(path)
		},
		Pin:   hostbare.Pin{Worker: link.HostID, Controller: link.ServerID, Team: link.Team, PlacementKey: link.PlacementKey},
		Epoch: hostlink.CallEpoch,
		Room: func(memoryBytes int64) error {
			m := measure()
			if m.MemoryError != "" {
				return fmt.Errorf("this machine's memory cannot be read: %s", m.MemoryError)
			}
			if m.MemoryAvailableBytes < m.MemoryFloorBytes+uint64(memoryBytes) {
				return fmt.Errorf("this machine has no room for a VM of %d MiB", memoryBytes>>20)
			}
			return nil
		},
		Journal: filepath.Join(dir, "host", "bare.json"), Now: time.Now,
	})
	if err != nil {
		return nil, nil, err
	}
	go svc.Run(ctx, bareSweep)
	if !link.BareVMs || !link.Pinned() || link.HostID == "" {
		return nil, nil, nil
	}
	return func(g grpc.ServiceRegistrar) {
		workerv1.RegisterVMsServer(g, svc)
		workerv1.RegisterProcessesServer(g, svc)
	}, svc.Linked, nil
}

// sessionVMs is the engine as the service for session VMs sees it: the
// primary's list of this host's sessions holds no bare VM.
type sessionVMs struct{ *vm.Host }

func (s sessionVMs) List(ctx context.Context) ([]vm.VM, error) {
	all, err := s.Host.List(ctx)
	if err != nil {
		return nil, err
	}
	vms := all[:0]
	for _, v := range all {
		if v.Kind != vmkind.Bare {
			vms = append(vms, v)
		}
	}
	return vms, nil
}
