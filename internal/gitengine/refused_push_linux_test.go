package gitengine_test

import (
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/push"
)

func init() { gitengine.RefusedBody, gitengine.RefusedReason = push.RefusedBody, push.RefusedReason }
