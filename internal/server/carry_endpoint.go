package server

import (
	"context"
	"fmt"
	"os"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/endpoint"
	"github.com/cloudfield-ai/cloudfield/internal/github"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
)

// carryParts is the carry service with the confinement decision over it;
// the git endpoint asks both.
type carryParts struct {
	*carry.Service
	*carry.Confiner
}

// wireCarryEndpoint builds the git endpoint a confined sandbox fetches and pushes
// through, gives it to the egress proxies, and gives the confinement
// decision to the scheduler.
// It runs after wireCarry, which sets the CI check.
func (s *Server) wireCarryEndpoint(cfg Config, services *sshd.Services) error {
	gh, ok := services.GitHub.(*github.Service)
	if !ok {
		return fmt.Errorf("server: the carry endpoint needs the GitHub service, not %T", services.GitHub)
	}
	ci, ok := services.CarryCI.(carry.CIChecker)
	if !ok {
		return fmt.Errorf("server: the confinement decision needs the CI check, not %T", services.CarryCI)
	}
	hook, err := os.Executable()
	if err != nil {
		return fmt.Errorf("server: find the server binary the carry hook runs: %w", err)
	}
	parts := &carryParts{Service: s.carry}
	if s.carryGit, err = endpoint.New(endpoint.Config{
		Carry: parts, Store: s.db, Repos: s.git, Credentials: gh, Bus: s.bus,
		StateDir: cfg.DataDir, HookCommand: hook,
	}); err != nil {
		return err
	}
	parts.Confiner = carry.NewConfiner(s.carry, s.db, s.git, s.carryGit, ci)
	if err = parts.Load(context.Background()); err != nil {
		return fmt.Errorf("server: %w", err)
	}
	for _, proxy := range s.egress {
		proxy.SetCarry(s.carryGit)
	}
	s.sched.SetConfiner(parts.Confiner)
	return nil
}
