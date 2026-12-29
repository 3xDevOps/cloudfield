//go:build !linux

package main

import (
	"context"
	"errors"
	"io"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostfreeze"
)

type workerParts struct{}

func hostWorkerServe(context.Context, string, fleetlink.Options, *hostfreeze.Freezer, workerParts) error {
	return errors.New("making session VMs for a fleet requires Linux")
}

var errHostLinux = errors.New("a joined machine runs sessions on Linux only")

func hostOwnServe(context.Context, string, *hostfreeze.Freezer) error { return errHostLinux }

func heldSessions(string) ([]string, error) { return nil, errHostLinux }

const sessionCgroup = ""

func stoppedVMs(string) (int, error) { return 0, errHostLinux }

func discardSessions(context.Context, io.Writer, string, func(string) (bool, error)) error {
	return errHostLinux
}
