//go:build isolatedworker

package main

import (
	"context"
	"errors"
	"net/netip"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/server"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// The isolated launcher supplies the verified team scope, independent pins,
// live build and layout evidence and the deployment's durability mark.
// Construct the server without starting its listener.
func startIsolatedController(ctx context.Context, cfg server.Config, fleet fleetlink.Endpoint, sessions server.WorkerSessions) (*server.Server, error) {
	if !workerSessions() {
		return nil, errors.New("controller: worker sessions are disabled")
	}
	addr, err := netip.ParseAddrPort(cfg.Addr)
	if err != nil || !addr.Addr().Is4() || !addr.Addr().IsPrivate() || addr.Port() == 0 {
		return nil, errors.New("controller: set a private IPv4 listen address and port")
	}
	if cfg.Workers != nil || cfg.Runtime != nil || cfg.SessionRuntime != server.SessionRuntimeVM || !cfg.CarryGitWork || !cfg.DurableCommits {
		return nil, errors.New("controller: require the VM runtime without overrides, carry-git-work and durable-commits")
	}
	if cfg.Operator == nil {
		return nil, errors.New("controller: missing signed limits")
	}
	if !currentTeamLimits(cfg.Operator.Status(), sessions.Team) {
		return nil, errors.New("controller: need current signed limits for the assigned team")
	}
	if err := cfg.Operator.CheckStart(); err != nil {
		return nil, err
	}
	if err := checkControllerWorkers(ctx, fleet, sessions); err != nil {
		return nil, err
	}
	cfg.Workers = &sessions
	return server.New(ctx, cfg)
}

func checkControllerWorkers(ctx context.Context, fleet fleetlink.Endpoint, s server.WorkerSessions) error {
	if s.Source != nil || s.Replace != nil || s.Mark == nil || s.HoldPath == "" || s.FinalizePath == "" {
		return errors.New("controller: require the pinned reader, staged placement and a durability mark with replacement disabled")
	}
	f, err := workerServiceAddress(fleet)
	if err != nil {
		return err
	}
	p, err := workerServiceAddress(s.Service)
	if err != nil {
		return err
	}
	r, err := workerServiceAddress(s.Reader)
	if err != nil {
		return err
	}
	if p.Addr() != f.Addr() || p == f || r == f || r == p || fleet.Pin == s.Service.Pin || s.Reader.Pin == fleet.Pin || s.Reader.Pin == s.Service.Pin {
		return errors.New("controller: placement needs a separate fleet port and all three services need independent endpoints and pins")
	}
	if !workerStatePaths(s.StateDir, s.StateTarget) {
		return errors.New("controller: invalid session state directory")
	}
	return s.CheckIsolatedBuild(ctx)
}

func currentTeamLimits(st operator.Status, team string) bool {
	k := teamkey.Key(team)
	return st.SignedSeq != 0 && !st.Stale && !st.Unsupported && st.Compute != "paused" &&
		st.TeamID == team && k.Valid() && k != teamkey.Local
}
