package server

import (
	"context"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/store"
)

const knowledgeExpiryInterval = time.Minute

// expireKnowledge marks directives past their expiry as expired, at start
// and then every minute, until ctx ends. Readers treat an item past its
// expiry as expired already, so a late sweep delivers nothing stale.
func expireKnowledge(ctx context.Context, db *store.DB) {
	ticker := time.NewTicker(knowledgeExpiryInterval)
	defer ticker.Stop()
	for {
		if _, err := db.ExpireKnowledge(ctx, time.Now().UTC()); err != nil && ctx.Err() == nil {
			slog.Warn("server: mark expired knowledge; the next sweep retries", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
