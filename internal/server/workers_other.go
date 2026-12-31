//go:build !linux

package server

import (
	"context"
	"errors"
	"os"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func nativeSessions(Config, *artifact.Folder) (string, func(context.Context, store.WorkerCaptureIntent, artifact.Point, func(*os.Root) error) error) {
	return "", nil
}

func startWorkerSessions(WorkerSessions, string, *operator.Policy, *store.DB, *artifact.Folder, func() *gitengine.Engine, sessionHomes) (workerLinks, error) {
	return nil, errors.New("sessions on workers need a Linux server")
}
