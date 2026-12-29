package server

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const (
	knowledgeCiteBatch     = 100
	knowledgeCiteMaxErrors = 10
)

// resolveKnowledgeCites looks up, for every knowledge version not looked up
// yet, the blob each cited file has at the version's commit, and records
// it: "" where the commit or the file is missing. A version git cannot
// answer for stays pending for the next start and the scan goes on past
// it; the error names the first knowledgeCiteMaxErrors and counts the
// rest. A version deleted meanwhile is skipped.
func resolveKnowledgeCites(ctx context.Context, db *store.DB,
	blobs func(ctx context.Context, ws domain.WorkspaceID, commit string, paths []string) ([]string, error)) (int, error) {
	var (
		after    int64
		recorded int
		failed   int
		faults   []error
	)
	result := func(err error) (int, error) {
		if failed > len(faults) {
			faults = append(faults, fmt.Errorf("%d more versions could not be looked up", failed-len(faults)))
		}
		return recorded, errors.Join(append(faults, err)...)
	}
	for {
		checks, err := db.PendingKnowledgeCites(ctx, after, knowledgeCiteBatch)
		if err != nil || len(checks) == 0 {
			return result(err)
		}
		for _, c := range checks {
			after = c.Seq
			found, err := blobs(ctx, c.WorkspaceID, c.Commit, c.Files)
			if err == nil {
				err = db.RecordKnowledgeCites(ctx, c.ItemID, c.Version, found)
				if errors.Is(err, store.ErrNotFound) {
					continue
				}
				if err != nil {
					return result(err)
				}
				recorded++
				continue
			}
			if ctx.Err() != nil {
				return result(ctx.Err())
			}
			if failed++; len(faults) < knowledgeCiteMaxErrors {
				faults = append(faults, fmt.Errorf("look up the files knowledge item %s v%d cites: %w", c.ItemID, c.Version, err))
			}
		}
	}
}
