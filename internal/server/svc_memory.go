package server

import (
	"context"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memory"
)

// newMemory builds team memory before any service builder runs, so every
// builder that serves it shares one: coord on run sockets, sshd to members.
// removed clears the context packs a note's removal purged from live
// sessions' files.
func newMemory(d Deps, removed func(context.Context, domain.WorkspaceID)) (*memory.Service, error) {
	notes, ok := d.Store.(memory.Store)
	if !ok {
		return nil, errors.New("team memory needs a store with the memory table")
	}
	return memory.New(memory.Config{Store: notes, Self: d.Spares.GetRun, Bus: d.Bus, Log: d.Events, Removed: removed})
}

func init() {
	registerService("memory", func(d Deps) (Service, error) {
		d.SSH.Services.Memory = d.Memory
		return nil, nil
	})
}
