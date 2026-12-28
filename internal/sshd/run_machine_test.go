package sshd

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type oneHost struct{ store.Store }

func (oneHost) GetHost(context.Context, domain.HostID) (*domain.Host, error) {
	return &domain.Host{ID: "host-a", Name: "big-1"}, nil
}

// A machine that is online while the link its sessions are served on is
// down is out of reach for them, and not gone.
func TestASessionsMachineIsReachedOnTheLinkItsSessionsUse(t *testing.T) {
	served := true
	hosts, now := newHostRegistry(), time.Now()
	hosts.hosts["host-a"] = &hostLink{control: &hostConn{}, claimed: now, up: now, heard: now}
	s := &Server{hosts: hosts, cfg: Config{Store: oneHost{}, MachineReached: func(context.Context, domain.HostID) bool { return served }}}
	for _, want := range []string{protocol.RunMachineConnected, protocol.RunMachineUnreachable} {
		if got := s.runMachine(t.Context(), &domain.Run{ChosenMachine: "host-a"}); got.State != want || got.Name != "big-1" {
			t.Errorf("with its sessions' link open %v it reads as %+v; want %s", served, got, want)
		}
		served = false
	}
}
