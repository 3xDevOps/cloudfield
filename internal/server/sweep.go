package server

import (
	"context"
	"log/slog"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const sweepInterval = time.Minute

// sweep marks directives past their expiry as expired and removes the
// Assistant's one-off logs past their keep, at start and then at each
// tick, until ctx ends. Readers treat an item past its expiry as expired
// already, so a late sweep delivers nothing stale.
func sweep(ctx context.Context, db *store.DB, a *assistant.Service, tick <-chan time.Time, now func() time.Time) {
	for {
		at := now().UTC()
		if _, err := db.ExpireKnowledge(ctx, at); err != nil && ctx.Err() == nil {
			slog.Warn("server: mark expired knowledge; the next sweep retries", "error", err)
		}
		if err := a.PruneOneOffLogs(at); err != nil {
			slog.Warn("server: remove the one-off logs past their keep; the next sweep retries", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick:
		}
	}
}
