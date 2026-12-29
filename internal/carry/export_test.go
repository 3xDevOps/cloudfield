package carry

import (
	"context"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func (s *Service) ModeOf(ctx context.Context, run domain.RunID, carried bool) (Mode, reason.Reason, bool, bool, error) {
	return s.modeOf(ctx, run, carried)
}

func (s *Service) SetNow(now func() time.Time) { s.now = now }

var Within = within

func (in *Inference) SetNow(now func() time.Time) { in.now = now }
