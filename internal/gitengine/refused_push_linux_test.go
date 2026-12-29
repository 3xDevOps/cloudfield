package gitengine_test

import (
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/push"
)

func init() { gitengine.RefusedBody, gitengine.RefusedReason = push.RefusedBody, push.RefusedReason }
