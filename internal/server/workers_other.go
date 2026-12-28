//go:build !linux

package server

import (
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func startWorkerSessions(WorkerSessions, string, *operator.Policy, *store.DB, *artifact.Folder, func() *gitengine.Engine, sessionHomes) (workerLinks, error) {
	return nil, errors.New("sessions on workers need a Linux server")
}
