package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
)

// ControllerEpoch is zero on a server that has never been restored.
func ControllerEpoch(dataDir string) (uint64, error) {
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return 0, err
	}
	defer func() { _ = root.Close() }()
	f, err := rootfs.Open(root, "controller-epoch")
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	buf, err := io.ReadAll(io.LimitReader(f, 22))
	if err != nil {
		return 0, fmt.Errorf("read controller epoch: %w", err)
	}
	epoch, err := strconv.ParseUint(strings.TrimSuffix(string(buf), "\n"), 10, 64)
	if err != nil || epoch == 0 || string(buf) != fmt.Sprintf("%d\n", epoch) {
		return 0, errors.New("invalid controller-epoch")
	}
	return epoch, nil
}

// RestoreBeforeCheckout marks a launch with no branch to reopen.
const RestoreBeforeCheckout = "the backup was taken before checkout finished. Start a new session."

// CheckIntegrity verifies a restored database without changing it.
func (d *DB) CheckIntegrity(ctx context.Context) error {
	var result string
	if err := d.db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
		return fmt.Errorf("check restored database: %w", err)
	}
	if result != "ok" {
		return fmt.Errorf("restored database integrity_check: %s", result)
	}
	return nil
}

// ReconcileRestore runs on an unpublished copy. A failure discards the
// whole copy, including any committed changes to individual sessions.
func (d *DB) ReconcileRestore(ctx context.Context, target string) error {
	if err := d.CheckIntegrity(ctx); err != nil {
		return err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = checkForeignKeys(tx); err != nil {
		return err
	}
	// A missing worker report is not evidence that a VM is gone.
	var pending bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM hosts WHERE removed_at IS NULL AND lost_at IS NULL)
		OR EXISTS(SELECT 1 FROM runs WHERE machine != '')`).Scan(&pending); err != nil {
		return fmt.Errorf("check restored placements: %w", err)
	}
	if pending {
		return errors.New("restore requires worker reconciliation: an enrolled host or a remote session is in this backup")
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM host_join_codes"); err != nil {
		return fmt.Errorf("expire host join code: %w", err)
	}
	now := time.Now().UTC()
	if _, err = tx.ExecContext(ctx, `UPDATE host_ops SET state = ?, answered_at = ?, error = 'server restored'
		WHERE state IN (?, ?)`, HostOpInterrupted, now.UnixNano(), HostOpSent, HostOpUnknown); err != nil {
		return fmt.Errorf("interrupt pending host calls: %w", err)
	}
	// No checkout is copied. The scheduler recreates the primary path on
	// resume, but extra mounts take their paths directly from run_repos.
	if _, err = tx.ExecContext(ctx, `UPDATE runs SET worktree = '', sandbox_released_at = coalesce(sandbox_released_at, ?)`, now.UnixNano()); err != nil {
		return fmt.Errorf("release restored sessions: %w", err)
	}
	root, err := filepath.Abs(filepath.Join(target, "checkouts"))
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE run_repos SET worktree = ? || run_id || '-r' || position`, root+string(filepath.Separator)); err != nil {
		return fmt.Errorf("release restored sessions: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	runs, err := d.ListActiveRuns(ctx)
	if err != nil {
		return err
	}
	for _, run := range runs {
		status, activity := domain.RunNeedsAttention, domain.ActivityNeedsYou
		var finished *time.Time
		// A launch without a checkout cannot resume. Background sessions
		// without ACP need the mode conversion performed on reopening.
		reason := "server restored from backup; check recent work before resuming"
		incomplete := run.Branch == "" || slices.ContainsFunc(run.Extras, func(repo domain.RunRepo) bool { return repo.Branch == "" })
		if incomplete {
			reason = RestoreBeforeCheckout
		}
		if incomplete || run.Mode == domain.LaunchHeadless && !run.ACP {
			status, activity, finished = domain.RunInterrupted, "", &now
		} else if run.Status == status {
			continue
		}
		if _, err := d.UpdateRunStatus(ctx, run.ID, status, reason, activity, run.StartedAt, finished); err != nil {
			return fmt.Errorf("restore session %s: %w", run.ID, err)
		}
	}
	return nil
}
