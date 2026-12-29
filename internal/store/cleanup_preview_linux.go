package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

type CleanupEvidence struct {
	Authorized, HoldsClear, Unpinned, RecoverableElsewhere, Published bool
}

type CleanupPreview struct {
	Runs                  []domain.RunID
	EstimatedBytesAfterGC *int64
	TargetMet             bool
}

var ErrCleanupUnavailable = errors.New("store: cleanup preview unavailable")

// CleanupObjects resolves a manifest to unique objects and estimated physical
// bytes after grace GC. Return zero for objects retained outside recovery,
// and an error if references or physical estimates are unavailable.
type CleanupObjects func(artifact.Digest) (map[artifact.Digest]int64, error)

func (d *DB) PreviewCleanup(ctx context.Context, member domain.MemberID, count, gb int64,
	check func(domain.RunID) CleanupEvidence, estimate CleanupObjects) (CleanupPreview, error) {
	const unit = 1_000_000_000
	if member == "" || check == nil || count < 0 || gb < 0 || (count == 0) == (gb == 0) || gb > (1<<63-1)/unit || gb > 0 && estimate == nil {
		return CleanupPreview{}, ErrCleanupUnavailable
	}
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return CleanupPreview{}, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id FROM visible_runs r
 WHERE member_id=? AND status IN (`+terminalStatuses+`)
 AND protected=0 AND held_for_owner_at IS NULL AND adoption_needed=0
 AND NOT EXISTS (SELECT 1 FROM run_holds WHERE run_id=r.id)
 AND NOT EXISTS (SELECT 1 FROM state_points WHERE run_id=r.id AND kept=1)
 AND NOT EXISTS (SELECT 1 FROM parked_checkouts WHERE run_id=r.id)
 ORDER BY COALESCE(last_used_at,created_at),id`, member)
	if err != nil {
		return CleanupPreview{}, fmt.Errorf("store: read cleanup candidates: %w", err)
	}
	defer rows.Close()
	var candidates []domain.RunID
	for rows.Next() {
		var id domain.RunID
		if err := rows.Scan(&id); err != nil {
			return CleanupPreview{}, err
		}
		candidates = append(candidates, id)
	}
	if err := rows.Err(); err != nil {
		return CleanupPreview{}, err
	}
	type root struct {
		id       domain.RunID
		manifest artifact.Digest
	}
	var roots []root
	if gb > 0 {
		refs, err := tx.QueryContext(ctx, `SELECT run_id,manifest FROM state_points UNION ALL SELECT run_id,manifest FROM parked_checkouts`)
		if err != nil {
			return CleanupPreview{}, fmt.Errorf("store: read cleanup references: %w", err)
		}
		defer refs.Close()
		for refs.Next() {
			var id domain.RunID
			var raw []byte
			if err := refs.Scan(&id, &raw); err != nil {
				return CleanupPreview{}, err
			}
			if len(raw) != len(artifact.Digest{}) {
				return CleanupPreview{}, ErrCleanupUnavailable
			}
			roots = append(roots, root{id, artifact.Digest(raw)})
		}
		if err := refs.Err(); err != nil {
			return CleanupPreview{}, err
		}
	}
	if err := tx.Rollback(); err != nil {
		return CleanupPreview{}, err
	}
	var p CleanupPreview
	for _, id := range candidates {
		if err := ctx.Err(); err != nil {
			return CleanupPreview{}, err
		}
		e := check(id)
		if !e.Authorized || !e.HoldsClear || !e.Unpinned || !e.RecoverableElsewhere || !e.Published {
			continue
		}
		p.Runs = append(p.Runs, id)
		if count > 0 && int64(len(p.Runs)) == count {
			p.TargetMet = true
			return p, nil
		}
	}
	if gb == 0 || len(p.Runs) == 0 {
		return p, nil
	}
	// Each object contributes once, at the last session referencing it.
	rank := make(map[domain.RunID]int)
	for i, id := range p.Runs {
		rank[id] = i + 1
	}
	last := make(map[artifact.Digest]int)
	for _, ref := range roots {
		at := rank[ref.id]
		if at == 0 {
			at = len(rank) + 1
		}
		last[ref.manifest] = max(last[ref.manifest], at)
	}
	type contribution struct {
		at   int
		size int64
	}
	objects := make(map[artifact.Digest]contribution)
	for manifest, at := range last {
		blocks, err := estimate(manifest)
		if err != nil {
			return CleanupPreview{}, fmt.Errorf("store: estimate cleanup: %w", err)
		}
		if blocks == nil {
			return CleanupPreview{}, ErrCleanupUnavailable
		}
		for digest, n := range blocks {
			prev, seen := objects[digest]
			if n < 0 || seen && prev.size != n {
				return CleanupPreview{}, ErrCleanupUnavailable
			}
			objects[digest] = contribution{max(at, prev.at), n}
		}
	}
	gains := make([]int64, len(rank)+1)
	var sum int64
	for _, obj := range objects {
		if obj.at > len(rank) {
			continue
		}
		if obj.size > math.MaxInt64-sum {
			return CleanupPreview{}, ErrCleanupUnavailable
		}
		sum += obj.size
		gains[obj.at] += obj.size
	}
	var total int64
	for i := range p.Runs {
		total += gains[i+1]
		if total >= gb*unit {
			p.TargetMet = true
			p.Runs = p.Runs[:i+1]
			break
		}
	}
	p.EstimatedBytesAfterGC = &total
	return p, nil
}
