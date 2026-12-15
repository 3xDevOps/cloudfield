package server

import (
	"context"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/preference"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const memoryPruneInterval = 24 * time.Hour

// expireMemory retires Assistant memory entries past their until, at start
// and then every minute, and once a day prunes versions past retention
// and scrubs the log, until ctx ends. Readers treat an entry past its date
// as retired already.
func expireMemory(ctx context.Context, db *store.DB, prefs *preference.Service) {
	ticker := time.NewTicker(knowledgeExpiryInterval)
	defer ticker.Stop()
	var pruned time.Time
	for {
		now := time.Now().UTC()
		if _, err := db.ExpireMemory(ctx, now); err != nil && ctx.Err() == nil {
			slog.Warn("server: retire expired memory entries; the next sweep retries", "error", err)
		}
		if now.Sub(pruned) >= memoryPruneInterval {
			if n, err := db.PruneMemoryVersions(ctx, now); err != nil && ctx.Err() == nil {
				slog.Warn("server: prune memory versions; the next sweep retries", "error", err)
			} else if err == nil {
				pruned = now
				if n > 0 {
					prefs.Scrub()
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
