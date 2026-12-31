package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"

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
	member                domain.MemberID
	targetCount           int64
	targetBytes           int64
	revisions             map[domain.RunID]cleanupRevision
	prefixBytes           []int64
}

// OldestForBytes selects a prefix of this snapshot. The caller must still
// review the exact rows against the current references and permissions.
func (p CleanupPreview) OldestForBytes(target int64) []domain.RunID {
	for i, total := range p.prefixBytes {
		if total >= target {
			return p.Runs[:i+1]
		}
	}
	return p.Runs
}

type cleanupRevision struct {
	used, generation, statusChangedSeq int64
	status                             domain.RunStatus
	manifests                          []artifact.Digest
}

// cleanupEligible selects from visible_runs r the finished sessions that
// nothing protects, holds or still needs.
const cleanupEligible = `status IN (` + terminalStatuses + `)
 AND protected=0 AND held_for_owner_at IS NULL AND adoption_needed=0
 AND NOT EXISTS (SELECT 1 FROM run_children rc LEFT JOIN visible_runs child ON child.id=rc.run_id
     WHERE rc.parent_run_id=r.id AND rc.detached=0 AND (rc.state IN ('queued','launching')
       OR (rc.state='started' AND child.status NOT IN (` + terminalStatuses + `))))
 AND NOT EXISTS (SELECT 1 FROM run_holds WHERE run_id=r.id)
 AND NOT EXISTS (SELECT 1 FROM run_publish_refusals WHERE run_id=r.id)
 AND NOT EXISTS (SELECT 1 FROM state_points WHERE run_id=r.id AND kept=1)
 AND NOT EXISTS (SELECT 1 FROM parked_checkouts WHERE run_id=r.id)`

var ErrCleanupUnavailable = errors.New("store: cleanup preview unavailable")

// PreviewCleanup lists the oldest eligible sessions for this member. It never
// authorizes deletion. Set exactly one of count or targetBytes and recheck
// the selected set at execution.
func (d *DB) PreviewCleanup(ctx context.Context, member domain.MemberID, count, targetBytes int64,
	check func(domain.RunID) CleanupEvidence, objects *artifact.Folder) (CleanupPreview, error) {
	if objects == nil {
		return d.previewCleanup(ctx, member, count, targetBytes, check, nil)
	}
	defer objects.Hold()()
	return d.previewCleanup(ctx, member, count, targetBytes, check, objects.RecoverySizes)
}

// ReviewCleanup recalculates the estimate for exactly the checked rows of
// a server-held preview. A changed or ineligible session needs a new preview.
// TargetMet compares the selection with the original count or byte goal.
// Review is read-only. It does not reserve a session or authorize removal.
func (d *DB) ReviewCleanup(ctx context.Context, member domain.MemberID, previous CleanupPreview, selected []domain.RunID,
	check func(domain.RunID) CleanupEvidence, objects *artifact.Folder) (CleanupPreview, error) {
	if check == nil || objects == nil || member != previous.member || previous.EstimatedBytesAfterGC == nil ||
		len(selected) == 0 || len(selected) > len(previous.revisions) {
		return CleanupPreview{}, ErrCleanupUnavailable
	}
	include := make(map[domain.RunID]CleanupEvidence, len(selected))
	for _, id := range selected {
		_, duplicate := include[id]
		if _, found := previous.revisions[id]; !found || duplicate {
			return CleanupPreview{}, ErrCleanupUnavailable
		}
		include[id] = CleanupEvidence{}
	}
	// Read holds and storage references after the caller's checks, which
	// can take long enough for either to change.
	for _, id := range selected {
		if err := ctx.Err(); err != nil {
			return CleanupPreview{}, err
		}
		include[id] = check(id)
	}
	current, err := d.PreviewCleanup(ctx, member, int64(len(include)), 0, func(id domain.RunID) CleanupEvidence {
		return include[id]
	}, objects)
	if err != nil {
		return CleanupPreview{}, err
	}
	if len(current.Runs) != len(include) || current.EstimatedBytesAfterGC == nil {
		return CleanupPreview{}, ErrCleanupUnavailable
	}
	for id, rev := range current.revisions {
		old := previous.revisions[id]
		if old.used != rev.used || old.generation != rev.generation || old.status != rev.status ||
			old.statusChangedSeq != rev.statusChangedSeq || !slices.Equal(old.manifests, rev.manifests) {
			return CleanupPreview{}, ErrCleanupUnavailable
		}
	}
	if len(include) == len(previous.revisions) && *previous.EstimatedBytesAfterGC != *current.EstimatedBytesAfterGC {
		return CleanupPreview{}, ErrCleanupUnavailable
	}
	current.targetCount, current.targetBytes = previous.targetCount, previous.targetBytes
	if current.targetCount > 0 {
		current.TargetMet = int64(len(current.Runs)) >= current.targetCount
	} else {
		current.TargetMet = *current.EstimatedBytesAfterGC >= current.targetBytes
	}
	return current, nil
}

func (d *DB) previewCleanup(ctx context.Context, member domain.MemberID, count, targetBytes int64,
	check func(domain.RunID) CleanupEvidence, estimate func(context.Context, artifact.Digest) (map[artifact.Digest]int64, error)) (CleanupPreview, error) {
	if member == "" || check == nil || count < 0 || targetBytes < 0 || (count == 0) == (targetBytes == 0) || targetBytes > 0 && estimate == nil {
		return CleanupPreview{}, ErrCleanupUnavailable
	}
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return CleanupPreview{}, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `SELECT id, COALESCE(last_used_at, created_at), vm_generation, status, status_changed_seq FROM visible_runs r
 WHERE member_id=? AND `+cleanupEligible+`
 ORDER BY COALESCE(last_used_at,created_at),id`, member)
	if err != nil {
		return CleanupPreview{}, fmt.Errorf("store: read cleanup candidates: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var candidates []domain.RunID
	revisions := make(map[domain.RunID]cleanupRevision)
	for rows.Next() {
		var id domain.RunID
		var rev cleanupRevision
		if err = rows.Scan(&id, &rev.used, &rev.generation, &rev.status, &rev.statusChangedSeq); err != nil {
			return CleanupPreview{}, err
		}
		candidates = append(candidates, id)
		revisions[id] = rev
	}
	if err = rows.Err(); err != nil {
		return CleanupPreview{}, err
	}
	type root struct {
		id       domain.RunID
		manifest artifact.Digest
	}
	var roots []root
	if estimate != nil {
		refs, refErr := recoveryReferences(ctx, tx)
		if refErr != nil {
			return CleanupPreview{}, fmt.Errorf("store: read cleanup references: %w", refErr)
		}
		defer func() { _ = refs.Close() }()
		for refs.Next() {
			var id domain.RunID
			var raw []byte
			if refErr = refs.Scan(&id, &raw); refErr != nil {
				return CleanupPreview{}, refErr
			}
			if len(raw) != len(artifact.Digest{}) {
				return CleanupPreview{}, ErrCleanupUnavailable
			}
			roots = append(roots, root{id, artifact.Digest(raw)})
			if rev, found := revisions[id]; found {
				rev.manifests = append(rev.manifests, artifact.Digest(raw))
				revisions[id] = rev
			}
		}
		if refErr = refs.Err(); refErr != nil {
			return CleanupPreview{}, refErr
		}
	}
	if err = tx.Rollback(); err != nil {
		return CleanupPreview{}, err
	}
	p := CleanupPreview{targetCount: count, targetBytes: targetBytes}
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
			break
		}
	}
	if estimate == nil || len(p.Runs) == 0 {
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
		blocks, err := estimate(ctx, manifest)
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
		p.prefixBytes = append(p.prefixBytes, total)
		if targetBytes > 0 && total >= targetBytes {
			p.TargetMet = true
			p.Runs = p.Runs[:i+1]
			break
		}
	}
	p.EstimatedBytesAfterGC = &total
	p.member = member
	p.revisions = make(map[domain.RunID]cleanupRevision, len(p.Runs))
	for _, id := range p.Runs {
		p.revisions[id] = revisions[id]
	}
	return p, nil
}
