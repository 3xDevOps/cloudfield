package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/rootfs"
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

// ReconcileRestore runs on an unpublished copy. A failure discards the
// whole copy, including any committed changes to individual sessions.
func (d *DB) ReconcileRestore(ctx context.Context) error {
	var result string
	if err := d.db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
		return fmt.Errorf("check restored database: %w", err)
	}
	if result != "ok" {
		return fmt.Errorf("restored database integrity_check: %s", result)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := checkForeignKeys(tx); err != nil {
		return err
	}
	// A missing worker report is not evidence that a VM is gone.
	var pending bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM hosts WHERE removed_at IS NULL AND lost_at IS NULL)
		OR EXISTS(SELECT 1 FROM runs WHERE machine != '')`).Scan(&pending); err != nil {
		return fmt.Errorf("check restored placements: %w", err)
	}
	if pending {
		return errors.New("restore requires worker reconciliation: an enrolled host or a remote session is in this backup")
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM host_join_codes"); err != nil {
		return fmt.Errorf("expire host join code: %w", err)
	}
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx, `UPDATE host_ops SET state = ?, answered_at = ?, error = 'server restored'
		WHERE state IN (?, ?)`, HostOpInterrupted, now.UnixNano(), HostOpSent, HostOpUnknown); err != nil {
		return fmt.Errorf("interrupt pending host calls: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE runs SET sandbox_released_at = ? WHERE sandbox_released_at IS NULL`, now.UnixNano()); err != nil {
		return fmt.Errorf("release restored sessions: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	runs, err := d.ListActiveRuns(ctx)
	if err != nil {
		return err
	}
	for _, run := range runs {
		if run.Status == domain.RunNeedsAttention {
			continue
		}
		if _, err := d.UpdateRunStatus(ctx, run.ID, domain.RunNeedsAttention,
			"server restored from backup; check recent work before resuming", domain.ActivityNeedsYou, run.StartedAt, nil); err != nil {
			return fmt.Errorf("restore session %s: %w", run.ID, err)
		}
	}
	return nil
}
