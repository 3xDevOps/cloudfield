package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// AwakeSettingsStore persists the settings for sessions awake at once.
type AwakeSettingsStore interface {
	// AwakeSettings returns the settings, zero in every field when none
	// are set.
	AwakeSettings(ctx context.Context) (domain.AwakeSettings, error)
	// SetAwakeSettings replaces the settings. by must still be an approved
	// super admin (ErrConflict).
	SetAwakeSettings(ctx context.Context, by domain.MemberID, s domain.AwakeSettings) error
	// SliceWeightBefore is the CPU weight the session slice had before the
	// server first set one, 0 while the server has set none.
	SliceWeightBefore(ctx context.Context) (int, error)
	SetSliceWeightBefore(ctx context.Context, weight int) error
	// CountBuilders counts the approved members who may start a session:
	// a super admin on a server with a workspace, an admin who owns one,
	// and an admin or collaborator with access to one, each once.
	CountBuilders(ctx context.Context) (int, error)
}

const buildersCount = `SELECT count(*) FROM members m
	WHERE m.pending = 0 AND m.merged_into = '' AND (
		(m.role = 'super_admin' AND EXISTS (SELECT 1 FROM workspaces)) OR
		(m.role = 'admin' AND EXISTS (SELECT 1 FROM workspaces WHERE owner_member_id = m.id)) OR
		(m.role IN ('admin','collaborator') AND EXISTS (SELECT 1 FROM workspace_grants WHERE member_id = m.id)))`

func (d *DB) SliceWeightBefore(ctx context.Context) (int, error) {
	var weight int
	err := d.db.QueryRowContext(ctx, `SELECT slice_weight_before FROM awake_settings WHERE id = 1`).Scan(&weight)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("store: the session slice's weight before: %w", err)
	}
	return weight, nil
}

func (d *DB) SetSliceWeightBefore(ctx context.Context, weight int) error {
	if _, err := d.db.ExecContext(ctx, `INSERT INTO awake_settings (id, slice_weight_before) VALUES (1, ?1)
		ON CONFLICT(id) DO UPDATE SET slice_weight_before = ?1`, weight); err != nil {
		return fmt.Errorf("store: set the session slice's weight before: %w", err)
	}
	return nil
}

func (d *DB) CountBuilders(ctx context.Context) (int, error) {
	var n int
	if err := d.db.QueryRowContext(ctx, buildersCount).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count the members who may start a session: %w", err)
	}
	return n, nil
}

func (d *DB) AwakeSettings(ctx context.Context) (domain.AwakeSettings, error) {
	var (
		s                       domain.AwakeSettings
		wait, floor, hostMillis int64
	)
	err := d.db.QueryRowContext(ctx, `SELECT max_awake_sessions, max_waiting_starts, start_wait_seconds, cpu_floor_millis,
		host_reserve_millis, session_slice_weight, max_spares, start_brakes FROM awake_settings WHERE id = 1`).
		Scan(&s.MaxAwakeSessions, &s.MaxWaitingStarts, &wait, &floor, &hostMillis, &s.SessionSliceWeight, &s.MaxSpares, &s.StartBrakes)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return domain.AwakeSettings{}, fmt.Errorf("store: awake settings: %w", err)
	}
	s.StartWait = time.Duration(wait) * time.Second
	s.CPUFloor, s.HostCPUReserve = float64(floor)/1000, float64(hostMillis)/1000
	return s, nil
}

func (d *DB) SetAwakeSettings(ctx context.Context, by domain.MemberID, s domain.AwakeSettings) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin set awake settings: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = requireSuperAdmin(ctx, tx, by); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO awake_settings (id, max_awake_sessions, max_waiting_starts, start_wait_seconds,
			cpu_floor_millis, host_reserve_millis, session_slice_weight, max_spares, start_brakes) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET max_awake_sessions = excluded.max_awake_sessions, max_waiting_starts = excluded.max_waiting_starts,
			start_wait_seconds = excluded.start_wait_seconds, cpu_floor_millis = excluded.cpu_floor_millis,
			host_reserve_millis = excluded.host_reserve_millis, session_slice_weight = excluded.session_slice_weight,
			max_spares = excluded.max_spares, start_brakes = excluded.start_brakes`,
		s.MaxAwakeSessions, s.MaxWaitingStarts, int64(s.StartWait/time.Second), int64(math.Round(s.CPUFloor*1000)),
		int64(math.Round(s.HostCPUReserve*1000)), s.SessionSliceWeight, s.MaxSpares, s.StartBrakes); err != nil {
		return fmt.Errorf("store: set awake settings: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: commit awake settings: %w", err)
	}
	return nil
}
