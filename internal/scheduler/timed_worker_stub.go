//go:build !linux

package scheduler

import (
	"context"
	"errors"
)

func (*Scheduler) timedTarget() workerTarget {
	return nil
}

func (s *Scheduler) runTimedWorker(_ context.Context, e *supervised, _ *timedIntent, _ releaseResult) (bool, bool) {
	s.retryEnd(e, errors.New("a recorded worker release requires a Linux server"))
	return false, false
}
