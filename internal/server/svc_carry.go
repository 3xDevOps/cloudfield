package server

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
)

// lazyCarryPR answers coord's carry.pr methods with the sshd server, which
// starts after coordination.
type lazyCarryPR struct{ server func() *sshd.Server }

func (l lazyCarryPR) SessionPR(ctx context.Context, run domain.Run, method string, params json.RawMessage) (any, error) {
	if l.server == nil || l.server() == nil {
		return nil, errors.New("the session server is not running")
	}
	return l.server().SessionPR(ctx, run, method, params)
}

// carryMerger merges an allowed merge request through the sshd server.
type carryMerger struct{ server func() *sshd.Server }

func (m carryMerger) MergePR(ctx context.Context, r carry.Request) (string, error) {
	if m.server() == nil {
		return "", errors.New("the session server is not running")
	}
	return m.server().MergeCarriedPR(ctx, r)
}

// wireCarry gives the SSH server the carry service and the repositories'
// workflow check, and gives the carry service its merger and that check.
// It runs after the services are built, which set cfg.Services.GitHub.
func (s *Server) wireCarry(cfg *sshd.Config) error {
	reader, ok := cfg.Services.GitHub.(carry.WorkflowReader)
	if !ok {
		return errors.New("server: the GitHub service cannot read a repository's workflow permission")
	}
	ci := carry.NewCI(s.db, s.git, reader)
	s.carry.SetCI(ci)
	s.carry.SetMerger(carryMerger{server: func() *sshd.Server { return s.ssh }})
	cfg.Services.Carry, cfg.Services.CarryCI = s.carry, ci
	return nil
}
