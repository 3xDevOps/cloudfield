package server

import (
	"context"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const (
	knowledgeCiteBatch     = 100
	knowledgeCiteMaxFaults = 10
)

// resolveKnowledgeCites looks up, for every knowledge version not looked up
// yet, the blob each cited file has at the version's commit, and records
// it: "" where the commit or the file is missing. A version git cannot
// answer for stays pending for the next start; after
// knowledgeCiteMaxFaults of them the step stops.
func resolveKnowledgeCites(ctx context.Context, db *store.DB,
	blobs func(ctx context.Context, ws domain.WorkspaceID, commit string, paths []string) ([]string, error)) (int, error) {
	var (
		after    int64
		recorded int
		faults   []error
	)
	for {
		checks, err := db.PendingKnowledgeCites(ctx, after, knowledgeCiteBatch)
		if err != nil {
			return recorded, errors.Join(append(faults, err)...)
		}
		if len(checks) == 0 {
			return recorded, errors.Join(faults...)
		}
		for _, c := range checks {
			after = c.Seq
			found, err := blobs(ctx, c.WorkspaceID, c.Commit, c.Files)
			if err != nil {
				if faults = append(faults, fmt.Errorf("look up the files knowledge item %s v%d cites: %w", c.ItemID, c.Version, err)); len(faults) >= knowledgeCiteMaxFaults {
					return recorded, errors.Join(faults...)
				}
				continue
			}
			if err = db.RecordKnowledgeCites(ctx, c.ItemID, c.Version, found); err != nil {
				return recorded, errors.Join(append(faults, err)...)
			}
			recorded++
		}
	}
}
