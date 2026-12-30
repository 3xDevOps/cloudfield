package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

var ErrUsageIncomplete = errors.New("store: incomplete usage coverage")

// UsageObservation must come from an independent observer attesting continuous
// recording and correct initial awake state over [Start, Through). LastID and
// Digest pin the complete journal prefix including all changes in that window.
// A restart can backdate a close to the last checkpoint. The observer must
// exclude gaps even if no recovery event falls inside the requested window.
type UsageObservation struct {
	Start, Through time.Time
	LastID         int64
	Digest         [sha256.Size]byte
}

// ClosedUsage contains team session time and a point sample of server disk
// usage. The sample does not measure retained user data.
type ClosedUsage struct {
	Start, End time.Time
	SessionNS  int64
	Disk       UsageDisk
}

// ReadClosedUsage reads [start,end) within one UTC day. No running estimate
// or partial result is returned when evidence is missing or inconsistent.
func (d *DB) ReadClosedUsage(ctx context.Context, start, end time.Time, obs UsageObservation) (ClosedUsage, error) {
	start, end = start.UTC(), end.UTC()
	day := start.Truncate(usageDay)
	midnight := day.Add(usageDay)
	if !start.Before(end) || end.After(midnight) || obs.Start.IsZero() || obs.Start.After(start) || obs.Through.Before(end) || obs.LastID < 1 ||
		!time.Unix(0, day.UnixNano()).Equal(day) || !time.Unix(0, end.UnixNano()).Equal(end) {
		return ClosedUsage{}, ErrUsageIncomplete
	}
	out := ClosedUsage{Start: start, End: end}
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ClosedUsage{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var through, total int64
	var awake int
	var controller, sessions sql.NullInt64
	var partial bool
	err = tx.QueryRowContext(ctx, `SELECT through,awake,session_ns,controller_bytes,session_bytes,disk_partial FROM usage_daily WHERE day=?`, day.UnixNano()).Scan(&through, &awake, &total, &controller, &sessions, &partial)
	if errors.Is(err, sql.ErrNoRows) {
		return ClosedUsage{}, ErrUsageIncomplete
	}
	if err != nil {
		return ClosedUsage{}, err
	}
	until := time.Unix(0, through).UTC()
	if partial || !controller.Valid || !sessions.Valid || until.After(midnight) {
		return ClosedUsage{}, ErrUsageIncomplete
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,record,digest FROM usage_v1 ORDER BY id`)
	if err != nil {
		return ClosedUsage{}, err
	}
	defer func() { _ = rows.Close() }()
	active := map[domain.RunID]domain.MemberID{}
	var previous []byte
	var digest [sha256.Size]byte
	var last int64
	var cursor time.Time
	var pastDay bool
	// Reconstruct both the stored projection and the requested slice.
	accrue := func(at time.Time) bool {
		lo, hi := max(cursor.UnixNano(), day.UnixNano()), at.UnixNano()
		if hi > lo && len(active) > 0 {
			n := int64(len(active))
			ns := (hi - lo)
			if ns > math.MaxInt64/n || total < ns*n {
				return false
			}
			total -= ns * n
			lo, hi = max(lo, start.UnixNano()), min(hi, end.UnixNano())
			if hi > lo {
				out.SessionNS += (hi - lo) * n
			}
		}
		cursor = at
		return true
	}
	for rows.Next() {
		var id int64
		var body, stored []byte
		if err := rows.Scan(&id, &body, &stored); err != nil {
			return ClosedUsage{}, err
		}
		digest = sha256.Sum256(append(previous, body...))
		if id != last+1 || len(stored) != len(digest) || [32]byte(stored) != digest {
			return ClosedUsage{}, ErrUsageIncomplete
		}
		previous = stored
		last = id
		if id == obs.LastID && digest != obs.Digest {
			return ClosedUsage{}, ErrUsageIncomplete
		}
		var r usageRecord
		if json.Unmarshal(body, &r) != nil || r.Version != 1 ||
			boolToInt(r.Change != nil)+boolToInt(r.Held != nil)+boolToInt(r.Awake != nil)+boolToInt(r.Disk != nil) != 1 {
			return ClosedUsage{}, ErrUsageIncomplete
		}
		// appendUsage stores json.Marshal's exact bytes. Decoding alone
		// would silently accept unknown, repeated or null variants.
		if encoded, e := json.Marshal(r); e != nil || !bytes.Equal(encoded, body) {
			return ClosedUsage{}, ErrUsageIncomplete
		}
		var at time.Time
		switch {
		case r.Change != nil:
			c := r.Change
			if c.Run == "" || c.From == "" || c.To == "" || c.From == c.To {
				return ClosedUsage{}, ErrUsageIncomplete
			}
			at = c.At
		case r.Held != nil:
			p := r.Held
			if _, e := encodeTime(p.Start); e != nil || p.Run == "" || p.Size == "" || !p.Start.Before(p.End) || p.End.Sub(p.Start) > time.Hour {
				return ClosedUsage{}, ErrUsageIncomplete
			}
			at = p.End
		case r.Disk != nil:
			at = r.Disk.At
		default:
			at = r.Awake.At
		}
		if _, e := encodeTime(at); e != nil || (id > obs.LastID && at.Before(end)) {
			return ClosedUsage{}, ErrUsageIncomplete
		}
		// A VM can hold its size while asleep. Size records share the
		// journal and observation pin but never advance the awake clock.
		if r.Held != nil || r.Change != nil {
			continue
		}
		// Later days cannot change this day's closing state. Still check
		// the chain and reject any records that come back into this day.
		if !at.Before(midnight) {
			if !until.Equal(midnight) {
				return ClosedUsage{}, ErrUsageIncomplete
			}
			pastDay = true
			continue
		}
		// Earlier days establish the opening set by transition order.
		// Once this day starts, timestamps must stay in order.
		if !cursor.Before(day) && at.Before(cursor) {
			return ClosedUsage{}, ErrUsageIncomplete
		}
		if pastDay || at.After(until) || !accrue(at) {
			return ClosedUsage{}, ErrUsageIncomplete
		}
		if s := r.Disk; s != nil {
			if !at.Before(day) {
				if !out.Disk.At.IsZero() || s.Partial || s.At.Before(start) || !s.At.Before(end) || s.Controller != uint64(controller.Int64) || s.Sessions != uint64(sessions.Int64) {
					return ClosedUsage{}, ErrUsageIncomplete
				}
				out.Disk = *s
				out.Disk.At = s.At.UTC()
			}
			continue
		}
		c := r.Awake
		entering := c.To == "awake"
		member, open := active[c.Run]
		if c.Run == "" || c.Member == "" || c.Cause == "" || entering == (c.From == "awake") || open == entering {
			return ClosedUsage{}, ErrUsageIncomplete
		}
		if (c.Cause == "recovery" || c.Cause == "recording disabled") && !at.Before(start) && at.Before(end) {
			return ClosedUsage{}, ErrUsageIncomplete
		}
		if entering {
			active[c.Run] = c.Member
		} else {
			if member != c.Member {
				return ClosedUsage{}, ErrUsageIncomplete
			}
			delete(active, c.Run)
		}
	}
	if err := rows.Err(); err != nil {
		return ClosedUsage{}, err
	}
	// CheckpointUsage leaves the daily projection alone when no sessions
	// are awake. An observed idle tail can end after its last event.
	if until.Before(end) && (awake != 0 || !cursor.Equal(until)) {
		return ClosedUsage{}, ErrUsageIncomplete
	}
	if last < obs.LastID || out.Disk.At.IsZero() || len(active) != awake || !accrue(until) || total != 0 {
		return ClosedUsage{}, ErrUsageIncomplete
	}
	return out, nil
}
