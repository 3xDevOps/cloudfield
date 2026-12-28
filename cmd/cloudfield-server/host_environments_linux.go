package main

import (
	"context"
	"log/slog"
	"path/filepath"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/envcopy"
	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/server"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

// copyEnvironments keeps images holding the saved environments the main
// server lists for this machine until ctx ends, and none once that server
// removed it.
func copyEnvironments(ctx context.Context, dir string, joined *fleetlink.Joined, images *vmimage.Store) {
	copies := &hostlink.Copies{DataDir: dir}
	defer func() { _ = copies.Close() }()
	endpoint := joined.Endpoint
	endpoint.Dialer = copies
	client, err := endpoint.Client()
	if err != nil {
		slog.Warn("host serve: no saved environment is copied here", "error", err)
		return
	}
	// A download takes minutes; the puller bounds each call itself.
	client.Timeout = 0
	p := envcopy.NewPuller(client, endpoint.URL, images)
	p.Removed = hostlink.IsRemoved
	p.Run(ctx)
}

func imagesDir(dir string) string { return filepath.Join(dir, "vm", "images") }

// discardEnvironments deletes the copies of saved environments left on a
// machine whose sessions are gone and whose host serve is stopped.
func discardEnvironments(dir string) error {
	images, err := vmimage.Open(imagesDir(dir), server.DefaultVMKernel, nil, disk.NewLedger(nil, -1, 0))
	if err != nil {
		return err
	}
	return envcopy.Discard(images)
}
