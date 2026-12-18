package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

type AwakeChange struct {
	Run    domain.RunID    `json:"session"`
	Member domain.MemberID `json:"member"`
	From   string          `json:"from"`
	To     string          `json:"to"`
	Cause  string          `json:"cause"`
	At     time.Time       `json:"at"`
}

type UsageDisk struct {
	At         time.Time `json:"at"`
	Controller uint64    `json:"controller_bytes"`
	Sessions   uint64    `json:"session_bytes"`
	Partial    bool      `json:"partial,omitempty"`
}

type usageRecord struct {
	Version int          `json:"version"`
	Awake   *AwakeChange `json:"awake,omitempty"`
	Disk    *UsageDisk   `json:"disk,omitempty"`
}

const usageDay = 24 * time.Hour

// Count each approved member once, even with access to several workspaces.
const usageBuilders = `SELECT count(*) FROM members m
	WHERE m.pending = 0 AND m.merged_into = '' AND (
		(m.role = 'super_admin' AND EXISTS (SELECT 1 FROM workspaces)) OR
		(m.role = 'admin' AND EXISTS (SELECT 1 FROM workspaces WHERE owner_member_id = m.id)) OR
		(m.role IN ('admin','collaborator') AND EXISTS (SELECT 1 FROM workspace_grants WHERE member_id = m.id)))`

func (d *DB) RecordAwake(ctx context.Context, c AwakeChange) error {
	if c.Run == "" || c.Cause == "" || c.At.IsZero() || (c.From == "awake") == (c.To == "awake") {
		return errors.New("store: invalid awake transition")
	}
	c.At = c.At.UTC()
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		// The scheduler may know the mounted home or the member who resumed
		// a session. Prefer its owner once the launch has a row.
		var err error
		delta := 1
		if c.To == "awake" {
			err = tx.QueryRowContext(ctx, `INSERT INTO usage_awake(run,member)
				VALUES (?1,coalesce((SELECT member_id FROM visible_runs WHERE id=?1),?2))
				ON CONFLICT DO NOTHING RETURNING member`, c.Run, c.Member).Scan(&c.Member)
		} else {
			delta = -1
			err = tx.QueryRowContext(ctx, `DELETE FROM usage_awake WHERE run=? RETURNING member`, c.Run).Scan(&c.Member)
		}
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if c.Member == "" {
			return errors.New("missing member for awake transition")
		}
		// Recovery can prove that a sandbox survived, but cannot tell
		// when a missing one stopped. Close it at the last observation
		// without applying today's builder count to that earlier day.
		if delta < 0 && (c.Cause == "recovery" || c.Cause == "recording disabled") {
			var through int64
			if err = tx.QueryRowContext(ctx, `UPDATE usage_daily SET awake=awake-1
				WHERE day=(SELECT max(day) FROM usage_daily) RETURNING through`).Scan(&through); err != nil {
				return err
			}
			c.At = time.Unix(0, through).UTC()
		} else if err = advanceUsage(ctx, tx, c.At, delta); err != nil {
			return err
		}
		return appendUsage(ctx, tx, usageRecord{Version: 1, Awake: &c})
	})
	if err != nil {
		return fmt.Errorf("store: record awake transition: %w", err)
	}
	return nil
}

func (d *DB) UsageAwake(ctx context.Context) (map[domain.RunID]domain.MemberID, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT run, member FROM usage_awake`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	open := make(map[domain.RunID]domain.MemberID)
	for rows.Next() {
		var id domain.RunID
		var member domain.MemberID
		if err = rows.Scan(&id, &member); err != nil {
			return nil, err
		}
		open[id] = member
	}
	return open, rows.Err()
}

func (d *DB) UsageDiskDue(ctx context.Context, at time.Time) (bool, error) {
	var due bool
	err := d.db.QueryRowContext(ctx, `SELECT NOT EXISTS (SELECT 1 FROM usage_daily WHERE day = ? AND controller_bytes IS NOT NULL)`, at.UTC().Truncate(usageDay).UnixNano()).Scan(&due)
	return due, err
}

func (d *DB) RecordUsageDisk(ctx context.Context, disk UsageDisk) error {
	disk.At = disk.At.UTC()
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		day := disk.At.Truncate(usageDay).UnixNano()
		var read bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM usage_daily WHERE day = ? AND controller_bytes IS NOT NULL)`, day).Scan(&read); err != nil || read {
			return err
		}
		if err := advanceUsage(ctx, tx, disk.At, 0); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE usage_daily SET controller_bytes=?,session_bytes=?,disk_partial=? WHERE day=?`, disk.Controller, disk.Sessions, disk.Partial, day); err != nil {
			return err
		}
		return appendUsage(ctx, tx, usageRecord{Version: 1, Disk: &disk})
	})
	if err != nil {
		return fmt.Errorf("store: record daily disk usage: %w", err)
	}
	return nil
}

// The digest covers the previous 32 bytes (empty for the first record)
// followed by the exact JSON bytes. Commit the record and its projections together.
func appendUsage(ctx context.Context, tx *sql.Tx, r usageRecord) error {
	var previous []byte
	if err := tx.QueryRowContext(ctx, `SELECT digest FROM usage_v1 ORDER BY id DESC LIMIT 1`).Scan(&previous); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	body, err := json.Marshal(r)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(append(previous, body...))
	_, err = tx.ExecContext(ctx, `INSERT INTO usage_v1 (record,digest) VALUES (?,?)`, body, digest[:])
	return err
}

// CheckpointUsage advances open intervals without inventing a transition.
func (d *DB) CheckpointUsage(ctx context.Context, at time.Time) error {
	return d.inTx(ctx, func(tx *sql.Tx) error {
		var open bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM usage_awake)`).Scan(&open); err != nil || !open {
			return err
		}
		return advanceUsage(ctx, tx, at.UTC(), 0)
	})
}

func advanceUsage(ctx context.Context, tx *sql.Tx, at time.Time, delta int) error {
	var builders int
	if err := tx.QueryRowContext(ctx, usageBuilders).Scan(&builders); err != nil {
		return err
	}
	var day, through, ns int64
	var awake, peak int
	err := tx.QueryRowContext(ctx, `SELECT day,through,awake,peak,session_ns FROM usage_daily ORDER BY day DESC LIMIT 1`).Scan(&day, &through, &awake, &peak, &ns)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		day = at.Truncate(usageDay).UnixNano()
		through = day
	case err != nil:
		return err
	}
	// Charge the old count up to the change, splitting open intervals at UTC midnight.
	end := max(through, at.UnixNano())
	for {
		midnight := day + int64(usageDay)
		until := min(midnight, end)
		ns += (until - through) * int64(awake)
		if until < midnight {
			awake += delta
			peak = max(peak, awake)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO usage_daily(day,through,awake,peak,session_ns,builders)
			VALUES(?,?,?,?,?,?) ON CONFLICT(day) DO UPDATE SET through=excluded.through,
			awake=excluded.awake,peak=excluded.peak,session_ns=excluded.session_ns,
			builders=CASE WHEN day=? THEN min(builders,excluded.builders) ELSE builders END`,
			day, until, awake, peak, ns, builders, at.Truncate(usageDay).UnixNano())
		if err != nil {
			return err
		}
		if until < midnight {
			break
		}
		day, through, peak, ns = midnight, midnight, awake, 0
		if day == end {
			peak = 0
		}
		if awake == 0 {
			day = at.Truncate(usageDay).UnixNano()
			through = day
		}
	}
	return nil
}

type UsageTotal struct {
	Period              string  `json:"period"`
	Start               string  `json:"start"`
	Builders            int     `json:"builders"`
	PeakAwake           int     `json:"peak_awake"`
	AwakeSessionHours   float64 `json:"awake_session_hours"`
	ControllerGBDays    float64 `json:"controller_gb_days"`
	SessionGBDays       float64 `json:"session_gb_days"`
	DiskReadings        int     `json:"disk_readings"`
	PartialDiskReadings int     `json:"partial_disk_readings,omitempty"`
}

// UsageTotals returns aggregates only. Suppress an incomplete small-team week:
// successive reads of a running total would reveal daily usage by subtraction.
func (d *DB) UsageTotals(ctx context.Context, now time.Time) ([]UsageTotal, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT day, through, awake, peak, session_ns, builders,
		coalesce(controller_bytes,0),coalesce(session_bytes,0),controller_bytes IS NOT NULL AND disk_partial=0,disk_partial,
		(`+usageBuilders+`) FROM usage_daily ORDER BY day`)
	if err != nil {
		return nil, fmt.Errorf("store: usage totals: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []UsageTotal{}
	var days []UsageTotal
	var week UsageTotal
	var monday time.Time
	var current int
	flush := func() {
		if len(days) == 0 {
			return
		}
		if min(week.Builders, current) >= 3 {
			out = append(out, days...)
		} else if !now.Before(monday.AddDate(0, 0, 7)) {
			out = append(out, week)
		}
		days = days[:0]
	}
	add := func(date time.Time, day UsageTotal) {
		if len(days) == 0 || !date.Before(monday.AddDate(0, 0, 7)) {
			flush()
			monday = date.AddDate(0, 0, -(int(date.Weekday())+6)%7)
			week = UsageTotal{Period: "week", Start: monday.Format(time.DateOnly), Builders: day.Builders}
		}
		day.Start = date.Format(time.DateOnly)
		days = append(days, day)
		week.Builders = min(week.Builders, day.Builders)
		week.PeakAwake = max(week.PeakAwake, day.PeakAwake)
		week.AwakeSessionHours += day.AwakeSessionHours
		week.ControllerGBDays += day.ControllerGBDays
		week.SessionGBDays += day.SessionGBDays
		week.DiskReadings += day.DiskReadings
		week.PartialDiskReadings += day.PartialDiskReadings
	}
	var start, awake int64
	for rows.Next() {
		var through, ns, controller, sessions int64
		day := UsageTotal{Period: "day"}
		if err = rows.Scan(&start, &through, &awake, &day.PeakAwake, &ns, &day.Builders, &controller, &sessions, &day.DiskReadings, &day.PartialDiskReadings, &current); err != nil {
			return nil, err
		}
		ns += max(0, min(now.UnixNano(), start+int64(usageDay))-through) * awake
		day.AwakeSessionHours = time.Duration(ns).Hours()
		day.ControllerGBDays = float64(controller) / 1e9
		day.SessionGBDays = float64(sessions) / 1e9
		add(time.Unix(0, start).UTC(), day)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	// A slow or failed disk walk must not stop the clock at midnight.
	if awake > 0 {
		for date := time.Unix(0, start).UTC().Add(usageDay); date.Before(now); date = date.Add(usageDay) {
			add(date, UsageTotal{Period: "day", Builders: current, PeakAwake: int(awake),
				AwakeSessionHours: float64(awake) * min(now.Sub(date), usageDay).Hours()})
		}
	}
	flush()
	return out, nil
}

// UsageSessions includes stopped sessions whose disks still exist.
func (d *DB) UsageSessions(ctx context.Context) (map[domain.RunID]bool, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT id FROM visible_runs`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	sessions := make(map[domain.RunID]bool)
	for rows.Next() {
		var id domain.RunID
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		sessions[id] = true
	}
	return sessions, rows.Err()
}
