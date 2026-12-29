package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestServerUpdateStartsEmpty(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	got, err := db.GetServerUpdate(t.Context())
	if err != nil {
		t.Fatalf("GetServerUpdate: %v", err)
	}
	if got.Pending != nil || got.Last != nil {
		t.Fatalf("fresh database reports %+v, want an empty state", got)
	}
}

func TestPendingServerUpdateReplacesAndClears(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := t.Context()
	at := time.Now().UTC().Truncate(time.Millisecond)

	first := &PendingServerUpdate{Version: "v0.1.0", RequestedBy: "mem_1", RequestedAt: at}
	if err := db.SetPendingServerUpdate(ctx, first); err != nil {
		t.Fatalf("SetPendingServerUpdate: %v", err)
	}
	// A second request replaces the first: one pending update at a time.
	second := &PendingServerUpdate{Version: "v0.2.0", RequestedBy: "mem_2", RequestedAt: at.Add(time.Minute)}
	if err := db.SetPendingServerUpdate(ctx, second); err != nil {
		t.Fatalf("SetPendingServerUpdate replace: %v", err)
	}
	got, err := db.GetServerUpdate(ctx)
	if err != nil {
		t.Fatalf("GetServerUpdate: %v", err)
	}
	if got.Pending == nil || got.Pending.Version != "v0.2.0" || got.Pending.RequestedBy != "mem_2" {
		t.Fatalf("pending = %+v, want v0.2.0 by mem_2", got.Pending)
	}
	if !got.Pending.RequestedAt.Equal(second.RequestedAt) {
		t.Fatalf("requested at = %v, want %v", got.Pending.RequestedAt, second.RequestedAt)
	}

	if cerr := db.SetPendingServerUpdate(ctx, nil); cerr != nil {
		t.Fatalf("clear pending: %v", cerr)
	}
	if got, err = db.GetServerUpdate(ctx); err != nil {
		t.Fatalf("GetServerUpdate after clear: %v", err)
	}
	if got.Pending != nil {
		t.Fatalf("pending = %+v after a cancel, want none", got.Pending)
	}
}

func TestSetLastServerUpdateClearsPending(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := t.Context()
	at := time.Now().UTC().Truncate(time.Millisecond)
	if err := db.SetPendingServerUpdate(ctx, &PendingServerUpdate{
		Version: "v0.2.0", RequestedBy: "mem_1", RequestedAt: at,
	}); err != nil {
		t.Fatalf("SetPendingServerUpdate: %v", err)
	}
	// Recording an outcome retires the pending row in the same write, so
	// the next idle tick cannot retry an attempt that already finished.
	if err := db.SetLastServerUpdate(ctx, ServerUpdateAttempt{
		Version: "v0.2.0", Outcome: ServerUpdateFailed, Detail: "checksum mismatch", At: at,
	}); err != nil {
		t.Fatalf("SetLastServerUpdate: %v", err)
	}
	got, err := db.GetServerUpdate(ctx)
	if err != nil {
		t.Fatalf("GetServerUpdate: %v", err)
	}
	if got.Pending != nil {
		t.Fatalf("pending = %+v, want none after an attempt", got.Pending)
	}
	if got.Last == nil || got.Last.Outcome != ServerUpdateFailed || got.Last.Detail != "checksum mismatch" {
		t.Fatalf("last = %+v, want the failed attempt", got.Last)
	}
	if !got.Last.At.Equal(at) {
		t.Fatalf("last at = %v, want %v", got.Last.At, at)
	}
}

func TestSetPendingServerUpdateRejectsEmptyVersion(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	if err := db.SetPendingServerUpdate(t.Context(), &PendingServerUpdate{RequestedBy: "mem_1"}); err == nil {
		t.Fatal("expected an error for a pending update with no version")
	}
}

// A server that existed before release channels follows beta; a new one
// has not chosen, so it chooses from the pointers at its first check, and
// a choice never replaces a channel already set. The host reads and writes
// the same setting without migrating the database, and reads a database
// from before channels as beta.
func TestReleaseChannelMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	fresh := filepath.Join(t.TempDir(), "cloudfield.db")
	var got string
	db, err := Open(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if got, err = db.ReleaseChannel(ctx); err != nil || got != "" {
		t.Fatalf("new database channel = %q, %v; want none chosen", got, err)
	}
	if got, err = db.ChooseReleaseChannel(ctx, "stable"); err != nil || got != "stable" {
		t.Fatalf("choose on a new database = %q, %v; want stable", got, err)
	}
	if got, err = db.ChooseReleaseChannel(ctx, "beta"); err != nil || got != "stable" {
		t.Fatalf("second choice = %q, %v; want stable kept", got, err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	f, err := OpenChannelFile(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.SetReleaseChannel(ctx, "nightly"); err != nil {
		t.Fatal(err)
	}
	if got, err = f.ReleaseChannel(ctx); err != nil || got != "nightly" {
		t.Fatalf("host channel = %q, %v; want nightly", got, err)
	}
	_ = f.Close()

	for _, schema := range []int{14, releaseChannelSchema - 1} {
		existing := filepath.Join(t.TempDir(), "cloudfield.db")
		raw := openLegacy(t, existing, schema)
		_ = raw.Close()
		f, err = OpenChannelFile(existing)
		if err != nil {
			t.Fatal(err)
		}
		if got, err = f.ReleaseChannel(ctx); err != nil || got != "beta" {
			t.Fatalf("host channel of a v%d database = %q, %v; want beta", schema, got, err)
		}
		if err = f.SetReleaseChannel(ctx, "stable"); err == nil {
			t.Fatalf("host changed the channel of a v%d database without migrating it", schema)
		}
		_ = f.Close()
		db, err = Open(existing)
		if err != nil {
			t.Fatal(err)
		}
		if got, err = db.ReleaseChannel(ctx); err != nil || got != "beta" {
			t.Fatalf("v%d database after migration: channel %q, %v; want beta", schema, got, err)
		}
		if got, err = db.ChooseReleaseChannel(ctx, "stable"); err != nil || got != "beta" {
			t.Fatalf("choice on a migrated v%d database = %q, %v; want beta kept", schema, got, err)
		}
		_ = db.Close()
	}
}

// A retire clears only the pending update it names; one scheduled in
// between stays. The declined build survives in the store and only rises.
func TestRetireClearsOnlyThePendingItNames(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := t.Context()
	at := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	first := PendingServerUpdate{Version: "v0.9.0-nightly.13", RequestedBy: "server", RequestedAt: at}
	second := PendingServerUpdate{Version: "v0.9.0-nightly.14", RequestedBy: "mem_a", RequestedAt: at.Add(time.Minute)}
	if err := db.SetPendingServerUpdate(ctx, &second); err != nil {
		t.Fatal(err)
	}
	retired, err := db.RetirePendingServerUpdate(ctx, first, ServerUpdateAttempt{Version: first.Version, Outcome: ServerUpdateFailed, Detail: "x", At: at})
	if err != nil || retired {
		t.Fatalf("retire of a replaced pending = %v, %v; want nothing retired", retired, err)
	}
	for _, d := range []DeclinedServerUpdate{{Version: "v0.9.0-nightly.13", Build: 413}, {Version: "v0.9.0-nightly.12", Build: 412}} {
		if err = db.RaiseDeclinedServerUpdate(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.RaiseDeclinedServerUpdate(ctx, DeclinedServerUpdate{Version: "v0.9.0-nightly.14"}); err == nil {
		t.Fatal("a declined mark without a build was stored")
	}
	got, err := db.GetServerUpdate(ctx)
	if err != nil || got.Pending == nil || got.Pending.Version != second.Version || got.Last != nil || got.Declined == nil || got.Declined.Build != 413 {
		t.Fatalf("state = %+v, %v", got, err)
	}
	if retired, err = db.RetirePendingServerUpdate(ctx, second, ServerUpdateAttempt{Version: second.Version, Outcome: ServerUpdateFailed, Detail: "y", At: at}); err != nil || !retired {
		t.Fatalf("retire = %v, %v; want it retired", retired, err)
	}
}

// A new database stays unchosen however its first migration run went: one
// interrupted early and reopened is still new, so it is not pinned to
// beta, while a database that existed before channels, including one at
// the version just before them, is. Opening again changes nothing.
func TestReleaseChannelOfADatabaseWhoseFirstRunWasInterrupted(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	interrupted := func(t *testing.T, through int) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "cloudfield.db")
		raw, err := openRaw(path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = raw.Close() }()
		if _, err = raw.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
			t.Fatal(err)
		}
		for v := 1; v <= through; v++ {
			if _, err = applyMigration(raw, v, false); err != nil {
				t.Fatal(err)
			}
		}
		return path
	}
	for name, tc := range map[string]struct {
		path func(*testing.T) string
		want string
	}{
		"new database interrupted early":                {func(t *testing.T) string { return interrupted(t, 40) }, ""},
		"new database interrupted just before channels": {func(t *testing.T) string { return interrupted(t, releaseChannelSchema-1) }, ""},
		"new database, one run":                         {func(t *testing.T) string { return filepath.Join(t.TempDir(), "cloudfield.db") }, ""},
		"server from before channels": {func(t *testing.T) string {
			path := filepath.Join(t.TempDir(), "cloudfield.db")
			_ = openLegacy(t, path, releaseChannelSchema-1).Close()
			return path
		}, "beta"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := tc.path(t)
			for range 2 {
				db, err := Open(path)
				if err != nil {
					t.Fatal(err)
				}
				got, err := db.ReleaseChannel(ctx)
				_ = db.Close()
				if err != nil || got != tc.want {
					t.Fatalf("channel = %q, %v; want %q", got, err, tc.want)
				}
			}
		})
	}
}

// A server from before automatic updates were a choice updated itself when
// idle. The upgrade turns that off, keeps a note for its admins until one
// chooses, and drops the update the server had scheduled itself, never a
// member's. That holds whether or not the database carries the marker of
// one this migrator created. A database with no member yet is a new server
// and gets no note.
func TestAutoUpdateMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	fresh := openTestDB(t)
	got, err := fresh.GetServerUpdate(ctx)
	if err != nil || got.AutoUpdate != AutoUpdateOff || got.AutoUpdateNote != 0 {
		t.Fatalf("new database = %+v, %v; want automatic updates off and no note", got, err)
	}

	type server struct {
		pendingBy string
		marked    bool
		member    bool
		note      int
	}
	for _, sv := range []server{
		{pendingBy: "server", marked: true, member: true, note: AutoUpdateNoteDropped},
		{pendingBy: "server", member: true, note: AutoUpdateNoteDropped},
		{pendingBy: "mem_a", marked: true, member: true, note: AutoUpdateNoteOff},
		{marked: true, member: true, note: AutoUpdateNoteOff},
		{member: true, note: AutoUpdateNoteOff},
		{marked: true},
	} {
		path := filepath.Join(t.TempDir(), "cloudfield.db")
		raw := openLegacy(t, path, 123)
		if sv.marked {
			if _, err = raw.ExecContext(ctx, newDatabaseMarker); err != nil {
				t.Fatal(err)
			}
		}
		if sv.member {
			if _, err = raw.ExecContext(ctx, `INSERT INTO members (id, display_name, color, role, created_at) VALUES ('mem_a', 'A', '#e6194b', 'super_admin', 1)`); err != nil {
				t.Fatal(err)
			}
		}
		if sv.pendingBy != "" {
			if _, err = raw.ExecContext(ctx, `INSERT INTO server_update_state (id, pending_version, pending_requested_by, pending_requested_at)
				VALUES (1, 'v0.9.0-nightly.13', ?, 1) ON CONFLICT (id) DO UPDATE SET
				pending_version = excluded.pending_version, pending_requested_by = excluded.pending_requested_by,
				pending_requested_at = excluded.pending_requested_at`, sv.pendingBy); err != nil {
				t.Fatal(err)
			}
		}
		_ = raw.Close()
		db, oerr := Open(path)
		if oerr != nil {
			t.Fatal(oerr)
		}
		got, err = db.GetServerUpdate(ctx)
		if err != nil || got.AutoUpdate != AutoUpdateOff || got.AutoUpdateNote != sv.note {
			t.Fatalf("%+v = %+v, %v; want off with note %d", sv, got, err, sv.note)
		}
		if kept := got.Pending != nil; kept != (sv.pendingBy == "mem_a") {
			t.Fatalf("%+v: pending = %+v", sv, got.Pending)
		}
		if err = db.SetAutoUpdate(ctx, "nightly"); err == nil {
			t.Fatal("an unknown automatic-updates value was stored")
		}
		if err = db.SetAutoUpdate(ctx, AutoUpdateAvailable); err != nil {
			t.Fatal(err)
		}
		if err = db.SetPromptedServerUpdate(ctx, "v0.9.0-nightly.14"); err != nil {
			t.Fatal(err)
		}
		if err = db.SetLastServerUpdate(ctx, ServerUpdateAttempt{Version: "v0.9.0-nightly.13", Outcome: ServerUpdateApplied, Rule: AutoUpdateAvailable, At: time.Unix(5, 0)}); err != nil {
			t.Fatal(err)
		}
		got, err = db.GetServerUpdate(ctx)
		if err != nil || got.AutoUpdate != AutoUpdateAvailable || got.AutoUpdateNote != 0 || got.PromptedVersion != "v0.9.0-nightly.14" || got.Last == nil || got.Last.Rule != AutoUpdateAvailable {
			t.Fatalf("after choosing = %+v, %v; want available, no note, the prompted release and the last rule", got, err)
		}
		_ = db.Close()
	}
}

// Turning automatic updates off clears the server's own pending update in
// the same write, and never a member's.
func TestAutoUpdateOffClearsTheServersPendingUpdate(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openTestDB(t)
	at := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	for _, pending := range []PendingServerUpdate{
		{Version: "v0.9.0-nightly.13", RequestedBy: "server", RequestedAt: at},
		{Version: "v0.9.0-nightly.13", RequestedBy: "mem_a", RequestedAt: at},
	} {
		by, kept := pending.RequestedBy, pending.RequestedBy == "mem_a"
		if err := db.SetPendingServerUpdate(ctx, &pending); err != nil {
			t.Fatal(err)
		}
		if err := db.SetAutoUpdate(ctx, AutoUpdateIdle); err != nil {
			t.Fatal(err)
		}
		if got, err := db.GetServerUpdate(ctx); err != nil || got.Pending == nil {
			t.Fatalf("after idle: %+v, %v; want the pending update by %s kept", got, err, by)
		}
		if err := db.SetAutoUpdate(ctx, AutoUpdateOff); err != nil {
			t.Fatal(err)
		}
		got, err := db.GetServerUpdate(ctx)
		if err != nil || (got.Pending != nil) != kept {
			t.Fatalf("after off: pending by %s = %+v, %v; want kept=%v", by, got.Pending, err, kept)
		}
	}
}

func TestRecordServerUpdateOutcomeClearsOnlyARequestNoLaterThanTheSwap(t *testing.T) {
	t.Parallel()
	swapped := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name      string
		version   string
		requested time.Time
		swapped   time.Time
		outcome   string
		by        domain.MemberID
		cleared   bool
	}{
		{"requested before the swap", "v0.2.0", swapped.Add(-time.Minute), swapped, ServerUpdateRolledBack, "mem_1", true},
		{"requested at the swap", "v0.2.0", swapped, swapped, ServerUpdateRolledBack, "mem_1", true},
		{"requested after the swap", "v0.2.0", swapped.Add(time.Minute), swapped, ServerUpdateRolledBack, "mem_1", false},
		{"another version", "v0.3.0", swapped.Add(-time.Minute), swapped, ServerUpdateRolledBack, "mem_1", false},
		{"no swap time", "v0.2.0", swapped, time.Time{}, ServerUpdateRolledBack, "mem_1", true},
		{"another member's request, rolled back", "v0.2.0", swapped.Add(-time.Minute), swapped, ServerUpdateRolledBack, "server", false},
		{"another member's request, applied", "v0.2.0", swapped.Add(-time.Minute), swapped, ServerUpdateApplied, "server", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := openTestDB(t)
			ctx := t.Context()
			pending := PendingServerUpdate{Version: tc.version, RequestedBy: "mem_1", RequestedAt: tc.requested}
			if err := db.SetPendingServerUpdate(ctx, &pending); err != nil {
				t.Fatal(err)
			}
			last := ServerUpdateAttempt{Version: "v0.2.0", Outcome: tc.outcome, Detail: "x", At: swapped.Add(time.Second)}
			if err := db.RecordServerUpdateOutcome(ctx, last, tc.swapped, tc.by); err != nil {
				t.Fatal(err)
			}
			got, err := db.GetServerUpdate(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if got.Last == nil || got.Last.Outcome != tc.outcome {
				t.Fatalf("last = %+v, want the %s outcome", got.Last, tc.outcome)
			}
			if tc.cleared {
				if got.Pending != nil {
					t.Fatalf("pending = %+v, want it cleared", got.Pending)
				}
				return
			}
			if got.Pending == nil || got.Pending.Version != pending.Version || got.Pending.RequestedBy != "mem_1" || !got.Pending.RequestedAt.Equal(tc.requested) {
				t.Fatalf("pending = %+v, want %+v kept", got.Pending, pending)
			}
		})
	}
}
