//go:build !linux

package main

import (
	"context"
	"errors"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
)

type workerParts struct{}

func hostWorkerServe(context.Context, string, fleetlink.Options, workerParts) error {
	return errors.New("making session VMs for a fleet requires Linux")
}
