//go:build !linux

package scheduler

import (
	"context"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func (*Scheduler) recoverWorkerEnd(context.Context, domain.RunID) error { return nil }

func (*Scheduler) adoptWorkerEndLocked(context.Context, *domain.Run, sidecar) error {
	return errors.New("a recorded worker end requires a Linux server")
}

func (*Scheduler) timedTarget() workerTarget {
	return nil
}

func (*Scheduler) timedCaptureTarget() workerTarget { return nil }

func (*Scheduler) markWorkerGitLocked(*supervised, *endIntent) {}

func (s *Scheduler) holdWorkerGit(_ context.Context, e *supervised, end *endIntent) (bool, bool) {
	if end.WorkerGit == nil {
		return false, false
	}
	s.retryEnd(e, errors.New("a recorded worker capture requires a Linux server"))
	return true, false
}

func (s *Scheduler) runTimedWorker(_ context.Context, e *supervised, _ *endIntent, _ releaseResult) (bool, bool) {
	s.retryEnd(e, errors.New("a recorded worker release requires a Linux server"))
	return false, false
}
