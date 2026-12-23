//go:build !linux

package main

import (
	"context"
	"errors"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/hostfreeze"
)

type workerParts struct{}

func hostWorkerServe(context.Context, string, fleetlink.Options, *hostfreeze.Freezer, workerParts) error {
	return errors.New("making session VMs for a fleet requires Linux")
}
