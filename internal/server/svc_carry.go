package server

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/sshd"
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
