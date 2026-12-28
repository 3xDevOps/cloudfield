package main

import (
	"context"
	"path/filepath"
	"time"

	"google.golang.org/grpc"

	"github.com/cloudfield-ai/cloudfield/internal/hostbare"
	"github.com/cloudfield-ai/cloudfield/internal/hostfreeze"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	workerv1 "github.com/cloudfield-ai/cloudfield/wire/worker/v1"
)

// bareSweep is how often a host looks for bare VMs past their end, and
// bareCreateBound how long the making and the boot of one may take: a
// freeze of the machine's VMs waits that long for it at most.
const (
	bareSweep       = 10 * time.Second
	bareCreateBound = 30 * time.Minute
)

// hostBare starts what ends this host's bare VMs at their ends, which
// runs whether or not the host still serves them: a machine whose join
// turned them off, or pinned no placement key, makes no new one and still
// removes the ones it has. services is nil on such a machine, and
// otherwise registers the calls the primary makes for them. A bare VM is
// made as a session's is: in the room the sessions' admission has, and
// only once the primary has thawed the machine's VMs on the link.
func hostBare(ctx context.Context, dir string, engine *vm.Host, freezer *hostfreeze.Freezer, room func(memoryBytes int64) (func(), error)) (services func(grpc.ServiceRegistrar), err error) {
	link, err := hostlink.ReadLink(dir)
	if err != nil {
		return nil, err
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
		Room:  room,
		Guard: func(ctx context.Context) (context.Context, func(), error) {
			return freezer.OperationOn(ctx, hostlink.CallLink(ctx), "create", bareCreateBound)
		},
		Journal: filepath.Join(dir, "host", "bare.json"), Now: time.Now,
	})
	if err != nil {
		return nil, err
	}
	go svc.Run(ctx, bareSweep)
	if !link.BareVMs || !link.Pinned() || link.HostID == "" {
		return nil, nil
	}
	return func(g grpc.ServiceRegistrar) {
		workerv1.RegisterVMsServer(g, svc)
		workerv1.RegisterProcessesServer(g, svc)
	}, nil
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
