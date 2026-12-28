package serverupdate

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
	"github.com/3xDevOps/cloudfield/internal/version"
)

// trialEnv is a swap as an update leaves it: the release's binaries in
// place, the previous ones beside them as .prev, and a swap record.
type trialEnv struct {
	dir, state string
	server     string
	cli        string
	execs      []string
	host       Host
}

func newTrialEnv(t *testing.T) *trialEnv {
	t.Helper()
	e := &trialEnv{dir: t.TempDir()}
	e.state = filepath.Join(e.dir, "server-update")
	e.server = filepath.Join(e.dir, "cloudfield-server")
	e.cli = filepath.Join(e.dir, "cloudfield")
	for path, body := range map[string]string{
		e.server: "new server", prevPath(e.server): "old server",
		e.cli: "new cli", prevPath(e.cli): "old cli",
	} {
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.host = Host{
		Exec: func(path string, _, _ []string) error {
			e.execs = append(e.execs, path)
			return errors.New("the test process is never replaced")
		},
		Restart:      func() error { return errors.New("no systemd in a test") },
		UnderSystemd: func() bool { return false },
	}
	return e
}

func (e *trialEnv) write(t *testing.T, rec swapRecord) {
	t.Helper()
	rec.Binaries = []string{e.server, e.cli}
	if rec.ToVersion == "" {
		rec.ToVersion = version.Version
	}
	if rec.FromVersion == "" {
		rec.FromVersion = "v0.1.0"
	}
	if rec.Phase == "" {
		rec.Phase = recordVerifying
	}
	if err := saveRecord(e.state, &rec); err != nil {
		t.Fatal(err)
	}
}

func (e *trialEnv) record(t *testing.T) *swapRecord {
	t.Helper()
	rec, err := loadRecord(e.state)
	if err != nil || rec == nil {
		t.Fatalf("swap record = %v, %v", rec, err)
	}
	return rec
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestBootWithoutARecordIsNotATrial(t *testing.T) {
	e := newTrialEnv(t)
	trial, err := Boot(e.state, e.host)
	if err != nil {
		t.Fatal(err)
	}
	if deadline, err := trial.Migrated(); err != nil || !deadline.IsZero() {
		t.Fatalf("a start with no swap record has a deadline %v (%v)", deadline, err)
	}
	cause := errors.New("bind: address already in use")
	if err := trial.Fail(cause); err != cause {
		t.Fatalf("Fail = %v, want the cause unchanged", err)
	}
	if len(e.execs) != 0 || readFile(t, e.server) != "new server" {
		t.Fatal("a start that is not a trial rolled something back")
	}
}

// A new binary that keeps exiting before it commits is rolled back on the
// start after maxTrialBoots: the previous binaries come back and run.
func TestBootRollsBackAfterRepeatedUncommittedStarts(t *testing.T) {
	e := newTrialEnv(t)
	e.write(t, swapRecord{Error: "store: apply migration 91: boom"})
	for range maxTrialBoots {
		trial, err := Boot(e.state, e.host)
		if err != nil {
			t.Fatalf("boot within the limit: %v", err)
		}
		if deadline, merr := trial.Migrated(); merr != nil || deadline.IsZero() {
			t.Fatalf("a trial start has no deadline (%v)", merr)
		}
	}
	_, err := Boot(e.state, e.host)
	if err == nil {
		t.Fatal("the start past the limit did not roll back")
	}
	if readFile(t, e.server) != "old server" || readFile(t, e.cli) != "old cli" {
		t.Fatal("the previous binaries were not restored")
	}
	if len(e.execs) != 1 || e.execs[0] != e.server {
		t.Fatalf("execs = %v, want the restored server", e.execs)
	}
	rec := e.record(t)
	if rec.Phase != recordRolledBack || rec.Recorded {
		t.Fatalf("record = %+v, want rolled_back not yet recorded", rec)
	}
	if !strings.Contains(rec.Error, "started 2 times without finishing its boot") || !strings.Contains(rec.Error, "store: apply migration 91: boom") {
		t.Fatalf("error = %q, want the count and the last real error", rec.Error)
	}
}

// v0.10.0 applies every release by itself, so nobody there was asked about
// an update that deletes kept sandboxes. One a person started goes on, and
// so does one of a server whose admin chose automatic updates.
func TestBootSendsBackAnUpdateNobodyAskedFor(t *testing.T) {
	for _, tc := range []struct {
		name   string
		by     string
		schema int
		back   bool
	}{
		{"scheduled by v0.10.0 itself", string(ServerActor), 120, true},
		{"started by a member", "mem-1", 120, false},
		{"started on the server", "", 120, false},
		{"automatic by an admin's choice", string(ServerActor), unaskedBefore, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTrialEnv(t)
			e.write(t, swapRecord{RequestedBy: tc.by, SchemaBefore: tc.schema})
			_, err := Boot(e.state, e.host)
			rec := e.record(t)
			if !tc.back {
				if err != nil || rec.Phase != recordVerifying || readFile(t, e.server) != "new server" {
					t.Fatalf("Boot = %v, record = %+v, want the trial to go on", err, rec)
				}
				return
			}
			if err == nil || rec.Phase != recordRolledBack || !strings.Contains(rec.Error, "requires a fresh installation") {
				t.Fatalf("Boot = %v, record = %+v, want it rolled back with why", err, rec)
			}
			if readFile(t, e.server) != "old server" || readFile(t, e.cli) != "old cli" || len(e.execs) != 1 {
				t.Fatalf("execs = %v, want the previous release back and running", e.execs)
			}
		})
	}
}

func TestBootRollsBackPastTheDeadline(t *testing.T) {
	e := newTrialEnv(t)
	e.write(t, swapRecord{Boots: 1, Deadline: time.Now().Add(-time.Minute)})
	if _, err := Boot(e.state, e.host); err == nil {
		t.Fatal("a start past the deadline did not roll back")
	}
	if rec := e.record(t); rec.Phase != recordRolledBack || !strings.Contains(rec.Error, "did not finish its boot within") {
		t.Fatalf("record = %+v", rec)
	}
}

// A failed trial start exits with its error; the start that rolls back
// reports it.
func TestFailedStartsRollBackWithTheRealError(t *testing.T) {
	e := newTrialEnv(t)
	e.write(t, swapRecord{})
	cause := errors.New("server: sshd: listen tcp :2222: bind: address already in use")
	for range maxTrialBoots {
		trial, err := Boot(e.state, e.host)
		if err != nil {
			t.Fatal(err)
		}
		if err := trial.Fail(cause); !errors.Is(err, cause) {
			t.Fatalf("Fail = %v, want the cause", err)
		}
		if readFile(t, e.server) != "new server" {
			t.Fatal("a failed start within the limit rolled back")
		}
	}
	if _, err := Boot(e.state, e.host); err == nil {
		t.Fatal("expected a rollback")
	}
	if readFile(t, e.server) != "old server" {
		t.Fatal("the previous server binary was not restored")
	}
	if rec := e.record(t); !strings.Contains(rec.Error, cause.Error()) {
		t.Fatalf("recorded error = %q, want it to carry %q", rec.Error, cause)
	}
}

// database is a store under e.dir with a snapshot of it at its current
// schema, and, when migrated, a later migration applied as a new binary
// would.
func (e *trialEnv) database(t *testing.T, migrated bool) (dbPath, snap string, before int) {
	t.Helper()
	dbPath = filepath.Join(e.dir, "cloudfield.db")
	db, err := storetest.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if before, err = db.SchemaVersion(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(e.state, 0o700); err != nil {
		t.Fatal(err)
	}
	snap = snapshotPath(e.state)
	if err = store.SnapshotFile(dbPath, snap); err != nil {
		t.Fatal(err)
	}
	if migrated {
		raw, oerr := sql.Open("sqlite", dbPath)
		if oerr != nil {
			t.Fatal(oerr)
		}
		if _, oerr = raw.Exec(`INSERT INTO schema_migrations (version, applied_at) VALUES (?, 0)`, before+1); oerr != nil {
			t.Fatal(oerr)
		}
		_ = raw.Close()
	}
	return dbPath, snap, before
}

func schemaOf(t *testing.T, dbPath string) int {
	t.Helper()
	got, err := store.ReadSchemaVersion(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// The database copy goes back only when the new binary already migrated
// past it; otherwise writes made since the copy would be lost for nothing.
func TestRollbackRestoresTheDatabaseOnlyWhenTheSchemaMoved(t *testing.T) {
	for _, migrated := range []bool{false, true} {
		e := newTrialEnv(t)
		dbPath, snap, before := e.database(t, migrated)
		e.write(t, swapRecord{Boots: maxTrialBoots, Database: dbPath, Snapshot: snap, SchemaBefore: before})
		if _, err := Boot(e.state, e.host); err == nil {
			t.Fatal("expected a rollback")
		}
		if got := schemaOf(t, dbPath); got != before {
			t.Fatalf("migrated=%v: schema after rollback = %d, want %d", migrated, got, before)
		}
		if _, err := os.Stat(snap); migrated == (err == nil) {
			t.Fatalf("migrated=%v: snapshot present = %v", migrated, err == nil)
		}
		if restored := strings.Contains(e.record(t).Error, "database restored to the copy taken at"); restored != migrated {
			t.Fatalf("migrated=%v: error %q, want the restore named only when it happened", migrated, e.record(t).Error)
		}
	}
}

// The database goes back before the binaries, and a rollback that cannot
// put a binary back records it and executes nothing: the file at the
// server's path may still be the release that failed.
func TestAnIncompleteRollbackDoesNotExecute(t *testing.T) {
	e := newTrialEnv(t)
	dbPath, snap, before := e.database(t, true)
	if err := os.Remove(prevPath(e.server)); err != nil {
		t.Fatal(err)
	}
	e.write(t, swapRecord{Boots: maxTrialBoots, Database: dbPath, Snapshot: snap, SchemaBefore: before})
	_, err := Boot(e.state, e.host)
	if err == nil || !strings.Contains(err.Error(), "restore "+e.server) {
		t.Fatalf("Boot = %v, want the failed restore named", err)
	}
	if len(e.execs) != 0 {
		t.Fatalf("execs = %v, want none after an incomplete rollback", e.execs)
	}
	if got := schemaOf(t, dbPath); got != before {
		t.Fatalf("schema = %d, want the database restored to %d first", got, before)
	}
	if rec := e.record(t); rec.Phase != recordRolledBack || !rec.RollbackIncomplete || !strings.Contains(rec.Error, "rollback incomplete: restore "+e.server) {
		t.Fatalf("record = %+v, want the incomplete rollback recorded", rec)
	}
	// The service manager starts the binary at the server path again. It
	// is still the failed release, so Boot must refuse to start it.
	if _, err = Boot(e.state, e.host); err == nil || !strings.Contains(err.Error(), "restore the v0.1.0 binaries by hand") {
		t.Fatalf("second Boot = %v, want the incomplete rollback refused", err)
	}
	if len(e.execs) != 0 {
		t.Fatalf("execs = %v, want none after an incomplete rollback", e.execs)
	}
}

// An incomplete rollback is not finished until the companion cloudfield
// binary is restored too; the previous server binary starting is not enough.
func TestBootRefusesAnUnrestoredCompanionBinary(t *testing.T) {
	setVersion(t, "v0.2.0")
	e := newTrialEnv(t)
	if err := os.Remove(prevPath(e.cli)); err != nil {
		t.Fatal(err)
	}
	e.write(t, swapRecord{ToVersion: "v0.2.0", FromVersion: "v0.1.0", Boots: maxTrialBoots})
	if _, err := Boot(e.state, e.host); err == nil {
		t.Fatal("the incomplete rollback was not reported")
	}
	if got := readFile(t, e.server); got != "old server" {
		t.Fatalf("cloudfield-server = %q, want the previous binary restored", got)
	}
	setVersion(t, "v0.1.0")
	if _, err := Boot(e.state, e.host); err == nil || !strings.Contains(err.Error(), "restore the remaining binaries: restore "+e.cli) {
		t.Fatalf("Boot = %v, want the missing companion refused", err)
	}
}

// Once the previous server binary is in place by hand, Boot finishes a
// rollback whose database snapshot restore is still missing and lets it
// start. The new binary is still refused.
func TestRecoveredRollbackPersistsRestoredCompanion(t *testing.T) {
	setVersion(t, "v0.1.0")
	e := newTrialEnv(t)
	e.write(t, swapRecord{Phase: recordRolledBack, FromVersion: "v0.1.0", ToVersion: "v0.2.0",
		RollbackIncomplete: true, Error: "update failed; rollback incomplete: restore " + e.cli})
	if _, err := Boot(e.state, e.host); err != nil {
		t.Fatalf("Boot: %v", err)
	}
	if got := readFile(t, e.cli); got != "old cli" {
		t.Fatalf("cloudfield = %q, want the previous binary", got)
	}
	if rec := e.record(t); !slices.Contains(rec.RestoredBinaries, e.cli) {
		t.Fatalf("restored binaries = %v, want %s recorded", rec.RestoredBinaries, e.cli)
	}
	if _, err := Boot(e.state, e.host); err != nil {
		t.Fatalf("Boot after the recovery: %v", err)
	}
}

func TestBootFinishesAnIncompleteRollbackForThePreviousBinary(t *testing.T) {
	setVersion(t, "v0.2.0")
	e := newTrialEnv(t)
	dbPath, snap, before := e.database(t, true)
	if err := os.Remove(prevPath(e.server)); err != nil {
		t.Fatal(err)
	}
	e.write(t, swapRecord{ToVersion: "v0.2.0", FromVersion: "v0.1.0", Boots: maxTrialBoots, Database: dbPath, Snapshot: snap, SchemaBefore: before})
	if _, err := Boot(e.state, e.host); err == nil {
		t.Fatal("the incomplete rollback was not reported")
	}
	if got := schemaOf(t, dbPath); got != before {
		t.Fatalf("schema = %d, want the database restored first to %d", got, before)
	}
	if err := os.WriteFile(e.server, []byte("old server"), 0o755); err != nil {
		t.Fatal(err)
	}
	setVersion(t, "v0.1.0")
	if _, err := Boot(e.state, e.host); err != nil {
		t.Fatalf("Boot after restoring the previous binary by hand: %v", err)
	}
	if got := schemaOf(t, dbPath); got != before {
		t.Fatalf("schema after the second start = %d, want %d", got, before)
	}
	// The recovery progress is persisted, so a start that fails before
	// Commit does not try to rename the restored companion's missing .prev.
	if _, err := Boot(e.state, e.host); err != nil {
		t.Fatalf("Boot after a restart before Commit: %v", err)
	}
}

// The previous binary started by hand, or by a rollback cut short after
// the binaries, must not run on the schema the new one migrated to.
func TestThePreviousBinaryRestoresAMigratedDatabase(t *testing.T) {
	setVersion(t, "v0.1.0")
	e := newTrialEnv(t)
	dbPath, snap, before := e.database(t, true)
	e.write(t, swapRecord{ToVersion: "v0.2.0", FromVersion: "v0.1.0", Database: dbPath, Snapshot: snap, SchemaBefore: before})
	if _, err := Boot(e.state, e.host); err != nil {
		t.Fatal(err)
	}
	if got := schemaOf(t, dbPath); got != before {
		t.Fatalf("schema = %d, want %d", got, before)
	}
	if rec := e.record(t); rec.Phase != recordRolledBack || !strings.Contains(rec.Error, "database restored to the copy taken at") {
		t.Fatalf("record = %+v", rec)
	}
}

// A swap cut short between renames puts every previous binary back, and
// a start of the new server executes the restored one.
func TestBootUndoesAnInterruptedSwap(t *testing.T) {
	for _, running := range []string{"v0.1.0", "v0.2.0"} {
		setVersion(t, running)
		e := newTrialEnv(t)
		e.write(t, swapRecord{Phase: recordSwapping, ToVersion: "v0.2.0", FromVersion: "v0.1.0"})
		_, err := Boot(e.state, e.host)
		if readFile(t, e.server) != "old server" || readFile(t, e.cli) != "old cli" {
			t.Fatalf("running %s: the previous binaries were not restored", running)
		}
		if rec := e.record(t); rec.Phase != recordRolledBack || !strings.Contains(rec.Error, "stopped while it replaced the binaries") {
			t.Fatalf("running %s: record = %+v", running, rec)
		}
		if running == "v0.1.0" && (err != nil || len(e.execs) != 0) {
			t.Fatalf("the previous binary: Boot = %v, execs %v; want it to go on starting", err, e.execs)
		}
		if running == "v0.2.0" && len(e.execs) != 1 {
			t.Fatalf("the new binary: execs = %v, want the restored server executed", e.execs)
		}
	}
}

// The deadline starts once the store is migrated: a slow migration is
// never cut short, and a start that misses the deadline after it records
// why.
func TestTheDeadlineStartsAfterTheMigration(t *testing.T) {
	e := newTrialEnv(t)
	e.write(t, swapRecord{At: time.Now().Add(-time.Hour)})
	trial, err := Boot(e.state, e.host)
	if err != nil {
		t.Fatal(err)
	}
	if rec := e.record(t); !rec.Deadline.IsZero() {
		t.Fatalf("deadline before the migration = %v, want none", rec.Deadline)
	}
	if _, err = Boot(e.state, e.host); err != nil {
		t.Fatalf("a second start an hour into a migration rolled back: %v", err)
	}
	started := time.Now()
	deadline, err := trial.Migrated()
	if err != nil {
		t.Fatal(err)
	}
	if deadline.Before(started.Add(trialDeadline-time.Second)) || deadline.After(time.Now().Add(trialDeadline)) {
		t.Fatalf("deadline = %v, want %s after the migration", deadline, trialDeadline)
	}
	if again, _ := trial.Migrated(); !again.Equal(deadline) {
		t.Fatalf("second Migrated = %v, want the first deadline kept", again)
	}
	err = trial.Expire()
	if err == nil || !strings.Contains(err.Error(), "of migrating the database") {
		t.Fatalf("Expire = %v, want the missed deadline", err)
	}
	if rec := e.record(t); rec.Error != err.Error() || !rec.Deadline.Equal(deadline) {
		t.Fatalf("record = %+v, want the deadline and the error", rec)
	}
}

// The swap record is marked applied before the outcome goes to the store,
// so a store that refuses the write never leaves a record a later start
// would roll back; that start records the outcome instead.
func TestCommitMarksTheSwapAppliedBeforeTheStore(t *testing.T) {
	e := newTrialEnv(t)
	e.write(t, swapRecord{})
	db, bus := commitDeps(t, e)
	trial, err := Boot(e.state, e.host)
	if err != nil {
		t.Fatal(err)
	}
	refusing := &refusingStore{Store: db}
	if err = trial.Commit(t.Context(), refusing, bus); err == nil {
		t.Fatal("Commit over a refusing store succeeded")
	}
	if refusing.calls != storeAttempts {
		t.Fatalf("store writes = %d, want %d", refusing.calls, storeAttempts)
	}
	if rec := e.record(t); rec.Phase != recordApplied || rec.Recorded {
		t.Fatalf("record = %+v, want applied and not yet recorded", rec)
	}
	if err = trial.Expire(); err != nil {
		t.Fatalf("Expire after the swap record was marked applied: %v", err)
	}
	for range maxTrialBoots + 1 {
		again, berr := Boot(e.state, e.host)
		if berr != nil {
			t.Fatalf("a start after the commit rolled back: %v", berr)
		}
		trial = again
	}
	if err = trial.Commit(t.Context(), db, bus); err != nil {
		t.Fatal(err)
	}
	state, err := db.GetServerUpdate(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.Last == nil || state.Last.Outcome != store.ServerUpdateApplied || !e.record(t).Recorded {
		t.Fatalf("last = %+v, want applied recorded by the later start", state.Last)
	}
}

type refusingStore struct {
	store.Store
	calls int
}

func (r *refusingStore) RecordServerUpdateOutcome(context.Context, store.ServerUpdateAttempt, time.Time, domain.MemberID) error {
	r.calls++
	return errors.New("database is locked")
}

func TestCommitRecordsAppliedOnceFromTheNewProcess(t *testing.T) {
	e := newTrialEnv(t)
	snap := snapshotPath(e.state)
	e.write(t, swapRecord{RequestedBy: "mem-admin", Snapshot: snap})
	if err := os.WriteFile(snap, []byte("the old database"), 0o600); err != nil {
		t.Fatal(err)
	}
	db, bus := commitDeps(t, e)
	trial, err := Boot(e.state, e.host)
	if err != nil {
		t.Fatal(err)
	}
	if err = trial.Commit(t.Context(), db, bus); err != nil {
		t.Fatal(err)
	}
	if err = trial.Expire(); err != nil {
		t.Fatalf("a committed start expired: %v", err)
	}
	if _, err = os.Stat(snap); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the pre-update snapshot outlived the commit: %v", err)
	}
	state, err := db.GetServerUpdate(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.Last == nil || state.Last.Outcome != store.ServerUpdateApplied || state.Last.Version != version.Version {
		t.Fatalf("last = %+v, want applied %s", state.Last, version.Version)
	}
	if rec := e.record(t); rec.Phase != recordApplied || !rec.Recorded {
		t.Fatalf("record = %+v", rec)
	}
	// The next start is an ordinary one.
	again, err := Boot(e.state, e.host)
	if err != nil {
		t.Fatal(err)
	}
	if deadline, _ := again.Migrated(); !deadline.IsZero() {
		t.Fatalf("start after commit has a deadline %v", deadline)
	}
}

// A binary the record does not expect - the operator restored the old
// one by hand - closes the trial as rolled back and records it.
func TestBootOfAnotherBinaryRecordsARollbackByHand(t *testing.T) {
	e := newTrialEnv(t)
	e.write(t, swapRecord{ToVersion: "v9.9.9"})
	db, bus := commitDeps(t, e)
	trial, err := Boot(e.state, e.host)
	if err != nil {
		t.Fatal(err)
	}
	if err = trial.Commit(t.Context(), db, bus); err != nil {
		t.Fatal(err)
	}
	state, err := db.GetServerUpdate(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.Last == nil || state.Last.Outcome != store.ServerUpdateRolledBack || !strings.Contains(state.Last.Detail, "started instead of v9.9.9") {
		t.Fatalf("last = %+v, want a rollback naming v9.9.9", state.Last)
	}
	if len(e.execs) != 0 {
		t.Fatal("a rollback by hand re-executed")
	}
}

func commitDeps(t *testing.T, e *trialEnv) (*store.DB, events.Bus) {
	t.Helper()
	db, err := storetest.Open(filepath.Join(e.dir, "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, newTestBus(t)
}

// Under a unit that restarts on status 75, an update must leave through
// systemd instead of re-executing, so the restart shows in the journal.
func TestRestartThroughTheUnitInsteadOfExec(t *testing.T) {
	e := newTrialEnv(t)
	e.write(t, swapRecord{})
	e.host.RestartsOnExit75 = func() bool { return true }
	runnable := filepath.Join(t.TempDir(), "cloudfield-server")
	if err := os.WriteFile(runnable, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	err := ExecAfterDrain(e.state, e.host, []string{runnable, "serve"})
	if !errors.Is(err, ErrRestartUnit) || !strings.Contains(err.Error(), version.Version) {
		t.Fatalf("ExecAfterDrain = %v, want ErrRestartUnit naming %s", err, version.Version)
	}
	f := newTrialEnv(t)
	f.host.RestartsOnExit75 = func() bool { return true }
	f.write(t, swapRecord{})
	broken := filepath.Join(t.TempDir(), "cloudfield-server")
	if err = os.WriteFile(broken, []byte("#!/bin/sh\necho exec format\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	err = ExecAfterDrain(f.state, f.host, []string{broken, "serve"})
	if !errors.Is(err, ErrRestartUnit) || !strings.Contains(err.Error(), "does not run") || !strings.Contains(err.Error(), "exec format") ||
		readFile(t, f.server) != "old server" || f.record(t).Phase != recordRolledBack {
		t.Fatalf("a new binary that does not run was not rolled back: %v", err)
	}
	e.write(t, swapRecord{Boots: maxTrialBoots})
	if _, err = Boot(e.state, e.host); !errors.Is(err, ErrRestartUnit) {
		t.Fatalf("rollback Boot = %v, want ErrRestartUnit", err)
	}
	if readFile(t, e.server) != "old server" || e.record(t).Phase != recordRolledBack {
		t.Fatal("the rollback did not restore the binaries and record itself")
	}
	if len(e.execs) != 0 {
		t.Fatalf("execs = %v, want none", e.execs)
	}

	e.write(t, swapRecord{})
	e.host.RestartsOnExit75 = nil
	if err = ExecAfterDrain(e.state, e.host, []string{e.server, "serve"}); errors.Is(err, ErrRestartUnit) || len(e.execs) == 0 {
		t.Fatalf("a foreground server must exec in place: err = %v, execs = %v", err, e.execs)
	}
}

func TestRestartsOnExit75(t *testing.T) {
	for show, want := range map[string]bool{
		"Restart=on-failure\nRestartForceExitStatus=\nSuccessExitStatus=\n":     true,
		"Restart=on-failure\nRestartForceExitStatus=75\nSuccessExitStatus=75\n": true,
		"Restart=on-failure\nRestartForceExitStatus=\nSuccessExitStatus=75\n":   false,
		"Restart=always\nRestartForceExitStatus=\nSuccessExitStatus=75\n":       true,
		"Restart=no\nRestartForceExitStatus=\nSuccessExitStatus=\n":             false,
		"Restart=no\nRestartForceExitStatus=75\nSuccessExitStatus=\n":           true,
		"Restart=always\nRestartPreventExitStatus=75\n":                         false,
		"": false,
	} {
		if got := restartsOnExit75(show); got != want {
			t.Errorf("restartsOnExit75(%q) = %v, want %v", show, got, want)
		}
	}
}

// A reboot between the swap and the snapshot starts the new binary with
// no snapshot; it takes one before the store can migrate, and rolls back
// when it cannot.
func TestBootTakesTheSnapshotAnInterruptedUpdateSkipped(t *testing.T) {
	e := newTrialEnv(t)
	dbPath, snap, before := e.database(t, false)
	if err := os.Remove(snap); err != nil {
		t.Fatal(err)
	}
	e.write(t, swapRecord{Database: dbPath, Snapshot: snap, SchemaBefore: before})
	if _, err := Boot(e.state, e.host); err != nil {
		t.Fatalf("Boot: %v", err)
	}
	if got := schemaOf(t, snap); got != before {
		t.Fatalf("snapshot schema = %d, want %d", got, before)
	}

	e = newTrialEnv(t)
	dbPath, _, before = e.database(t, false)
	e.write(t, swapRecord{Database: dbPath, Snapshot: filepath.Join(e.dir, "missing", "cloudfield.db.pre-update"), SchemaBefore: before})
	if _, err := Boot(e.state, e.host); err == nil {
		t.Fatal("Boot without a snapshot it can take did not roll back")
	}
	if readFile(t, e.server) != "old server" || e.record(t).Phase != recordRolledBack {
		t.Fatalf("server = %q, record = %+v; want the previous binary restored", readFile(t, e.server), e.record(t))
	}
}

// stagingStore stages another update while the outcome is written, as a
// second `cloudfield-server update` can once the first saw the record applied.
type stagingStore struct {
	store.Store
	stage func()
}

func (s stagingStore) RecordServerUpdateOutcome(ctx context.Context, a store.ServerUpdateAttempt, swapped time.Time, by domain.MemberID) error {
	s.stage()
	return s.Store.RecordServerUpdateOutcome(ctx, a, swapped, by)
}

func TestCommitKeepsTheRecordOfAnUpdateStagedMeanwhile(t *testing.T) {
	e := newTrialEnv(t)
	e.write(t, swapRecord{})
	db, bus := commitDeps(t, e)
	trial, err := Boot(e.state, e.host)
	if err != nil {
		t.Fatal(err)
	}
	staging := stagingStore{Store: db, stage: func() { e.write(t, swapRecord{ToVersion: "v9.9.9", FromVersion: version.Version}) }}
	if err = trial.Commit(t.Context(), staging, bus); err != nil {
		t.Fatal(err)
	}
	if rec := e.record(t); rec.Phase != recordVerifying || rec.ToVersion != "v9.9.9" {
		t.Fatalf("record = %+v, want the update staged during the commit", rec)
	}
}

// hookStore runs afterGet once after the first read of the update state
// and beforeRecord before each outcome is written.
type hookStore struct {
	store.Store
	afterGet     func()
	beforeRecord func()
}

func (h *hookStore) GetServerUpdate(ctx context.Context) (store.ServerUpdate, error) {
	state, err := h.Store.GetServerUpdate(ctx)
	if after := h.afterGet; after != nil {
		h.afterGet = nil
		after()
	}
	return state, err
}

func (h *hookStore) SetLastServerUpdate(ctx context.Context, last store.ServerUpdateAttempt) error {
	if h.beforeRecord != nil {
		h.beforeRecord()
	}
	return h.Store.SetLastServerUpdate(ctx, last)
}

// slotHeld reports whether an update is still applying.
func (s *Service) slotHeld() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applying
}

func TestFailedUpdateIsRecordedBeforeTheSlotIsReleased(t *testing.T) {
	e := newEnv(t, true)
	held := false
	e.svc.cfg.Store = &hookStore{Store: e.db, beforeRecord: func() { held = e.svc.slotHeld() }}
	if _, _, err := e.svc.Update(t.Context(), "mem_a", protocol.ServerUpdateParams{Version: "v0.2.0", When: protocol.ServerUpdateNow}); err == nil {
		t.Fatal("the update of a poisoned release succeeded")
	}
	if !held {
		t.Fatal("the applying slot was released before the failure was recorded")
	}
	if e.svc.slotHeld() {
		t.Fatal("the applying slot is still held after the failure")
	}
}

func TestUndoneUpdateIsRecordedBeforeTheSlotIsReleased(t *testing.T) {
	e := newEnv(t, false)
	held := false
	e.svc.cfg.Store = &hookStore{Store: e.db, beforeRecord: func() { held = e.svc.slotHeld() }}
	_, restart, err := e.svc.Update(t.Context(), "mem_a", protocol.ServerUpdateParams{Version: "v0.2.0", When: protocol.ServerUpdateNow})
	if err != nil {
		t.Fatal(err)
	}
	restart()
	if !held {
		t.Fatal("the applying slot was released before the rollback was recorded")
	}
	if e.svc.slotHeld() {
		t.Fatal("the applying slot is still held after the rollback")
	}
}

func TestTrialCommitsOnlyAfterASuccessfulStart(t *testing.T) {
	e := newTrialEnv(t)
	boot := func() *Trial {
		t.Helper()
		trial, err := Boot(e.state, e.host)
		if err != nil {
			t.Fatal(err)
		}
		return trial
	}
	if !boot().Committed() {
		t.Fatal("a start with no swap record is not committed")
	}
	e.write(t, swapRecord{})
	db, bus := commitDeps(t, e)
	first := boot()
	if first.Committed() {
		t.Fatal("a trial start is marked committed before it commits")
	}
	if _, err := first.Migrated(); err != nil || first.Committed() {
		t.Fatalf("after Migrated the trial is marked committed (%v)", err)
	}
	_ = first.Fail(errors.New("bind: address already in use"))
	if first.Committed() {
		t.Fatal("a failed trial start is marked committed")
	}
	second := boot()
	if second.Committed() {
		t.Fatal("the second start of an uncommitted trial is marked committed")
	}
	if err := second.Commit(t.Context(), db, bus); err != nil {
		t.Fatal(err)
	}
	if !second.Committed() {
		t.Fatal("Commit left the trial uncommitted")
	}
	if !boot().Committed() {
		t.Fatal("the start after a commit is not committed")
	}
}

// A swap record that cannot be read may still say verifying, so the start
// must not be treated as committed.
func TestTrialIsUncommittedWithAnUnreadableRecord(t *testing.T) {
	e := newTrialEnv(t)
	if err := os.MkdirAll(recordPath(e.state), 0o700); err != nil {
		t.Fatal(err)
	}
	trial, err := Boot(e.state, e.host)
	if err != nil {
		t.Fatal(err)
	}
	if trial.Committed() {
		t.Fatal("a start over an unreadable swap record is marked committed")
	}
}

func TestTrialIsCommittedAfterARollbackByHand(t *testing.T) {
	e := newTrialEnv(t)
	e.write(t, swapRecord{ToVersion: "v9.9.9"})
	trial, err := Boot(e.state, e.host)
	if err != nil {
		t.Fatal(err)
	}
	if !trial.Committed() {
		t.Fatal("a binary started instead of the one under trial is not marked committed")
	}
}

// The gate opens with the applied swap record, from which no rollback
// follows, not when the outcome reaches the store; and it is read without
// waiting for a Commit that is still running.
func TestTrialIsCommittedOnceTheSwapIsApplied(t *testing.T) {
	e := newTrialEnv(t)
	e.write(t, swapRecord{})
	db, bus := commitDeps(t, e)
	trial, err := Boot(e.state, e.host)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := Lock(e.state)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- trial.Commit(t.Context(), db, bus) }()
	deadline := time.Now().Add(10 * time.Second)
	for !trial.Committed() {
		if time.Now().After(deadline) {
			t.Fatal("the gate did not open while Commit waited for the update lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case err = <-done:
		t.Fatalf("Commit returned %v while another holder had the update lock", err)
	default:
	}
	unlock()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}

func TestTrialIsUncommittedWhenSavingFails(t *testing.T) {
	e := newTrialEnv(t)
	e.write(t, swapRecord{})
	db, bus := commitDeps(t, e)
	trial, err := Boot(e.state, e.host)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(recordPath(e.state)); err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(recordPath(e.state), "blocks-the-rename"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = trial.Commit(t.Context(), db, bus); err == nil {
		t.Fatal("Commit succeeded without saving the swap record")
	}
	if trial.Committed() {
		t.Fatal("the gate opened though the swap record still says verifying")
	}
}

// Restore follows links without replacing them and refuses broken links.
// A file of the operator's named like a staging file is never touched.
func TestRestoreDatabaseThroughALink(t *testing.T) {
	for _, tc := range []struct {
		name  string
		links map[string]string
		file  string
		fails string
	}{
		{name: "regular file", file: "cloudfield.db"},
		{name: "link", links: map[string]string{"cloudfield.db": "volume.db"}, file: "volume.db"},
		{name: "link chain", links: map[string]string{"cloudfield.db": "middle.db", "middle.db": "volume.db"}, file: "volume.db"},
		{name: "dangling link", links: map[string]string{"cloudfield.db": "gone.db"}, fails: "no such file or directory"},
		{name: "self-link", links: map[string]string{"cloudfield.db": "cloudfield.db"}, fails: "too many links"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			db, snap := filepath.Join(dir, "cloudfield.db"), filepath.Join(dir, "cloudfield.db.pre-update")
			for name, target := range tc.links {
				if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
					t.Fatal(err)
				}
			}
			kept := []string{filepath.Join(dir, "cloudfield.db.restore"), filepath.Join(dir, "volume.db.restore")}
			files := append([]string{snap, db + "-wal", db + "-shm", filepath.Join(dir, "volume.db-wal"), filepath.Join(dir, "volume.db-shm")}, kept...)
			if tc.file != "" {
				files = append(files, filepath.Join(dir, tc.file))
			}
			for _, f := range files {
				if err := os.WriteFile(f, []byte(filepath.Base(f)), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			err := restoreDatabase(db, snap)
			for _, f := range kept {
				if got, rerr := os.ReadFile(f); rerr != nil || string(got) != filepath.Base(f) {
					t.Errorf("%s holds %q, %v; want it untouched", f, got, rerr)
				}
			}
			if tc.fails != "" {
				if err == nil || !strings.Contains(err.Error(), tc.fails) {
					t.Fatalf("restoreDatabase = %v, want an error with %q", err, tc.fails)
				}
				if _, serr := os.Stat(snap); serr != nil {
					t.Fatalf("the snapshot went somewhere: %v", serr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got, rerr := os.ReadFile(filepath.Join(dir, tc.file)); rerr != nil || string(got) != "cloudfield.db.pre-update" {
				t.Fatalf("%s holds %q, %v; want the snapshot", tc.file, got, rerr)
			}
			for name, target := range tc.links {
				if got, lerr := os.Readlink(filepath.Join(dir, name)); lerr != nil || got != target {
					t.Fatalf("%s links to %q, %v; want %q", name, got, lerr, target)
				}
			}
			sides := []string{snap, db + "-wal", db + "-shm"}
			if tc.file != "cloudfield.db" {
				sides = append(sides, filepath.Join(dir, "volume.db-wal"), filepath.Join(dir, "volume.db-shm"))
			}
			for _, side := range sides {
				if _, serr := os.Lstat(side); !errors.Is(serr, os.ErrNotExist) {
					t.Fatalf("%s is still there: %v", side, serr)
				}
			}
		})
	}
}

// The file the link reaches may be on another filesystem than the snapshot,
// where no rename can put the snapshot back: the restore is refused before
// anything is removed.
func TestRestoreDatabaseThroughALinkToAnotherFilesystem(t *testing.T) {
	dir, other := t.TempDir(), "/dev/shm"
	var a, b syscall.Stat_t
	if syscall.Stat(dir, &a) != nil || syscall.Stat(other, &b) != nil || a.Dev == b.Dev {
		t.Skipf("%s is not on another filesystem than %s", other, dir)
	}
	other, err := os.MkdirTemp(other, "restore")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(other) })
	db, snap, file := filepath.Join(dir, "cloudfield.db"), filepath.Join(dir, "cloudfield.db.pre-update"), filepath.Join(other, "cloudfield.db")
	if err = os.Symlink(file, db); err != nil {
		t.Fatal(err)
	}
	files := []string{snap, file, file + "-wal", file + "-shm", db + "-wal", db + "-shm"}
	for _, f := range files {
		if err = os.WriteFile(f, []byte(filepath.Base(f)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	err = restoreDatabase(db, snap)
	if err == nil || !strings.Contains(err.Error(), "on different filesystems") || !strings.Contains(err.Error(), snap) || !strings.Contains(err.Error(), other) {
		t.Fatalf("restoreDatabase = %v, want a refusal naming %s and %s on different filesystems", err, snap, other)
	}
	for _, f := range files {
		if got, rerr := os.ReadFile(f); rerr != nil || string(got) != filepath.Base(f) {
			t.Errorf("%s holds %q, %v; want it untouched", f, got, rerr)
		}
	}
	if got, lerr := os.Readlink(db); lerr != nil || got != file {
		t.Errorf("%s links to %q, %v; want %q", db, got, lerr, file)
	}
}

// A rename that fails after the checks leaves the snapshot where it was,
// and the error says so. A directory where the database should be makes
// the rename fail.
func TestRestoreDatabaseKeepsTheSnapshotWhenTheRenameFails(t *testing.T) {
	dir := t.TempDir()
	db, snap, file := filepath.Join(dir, "cloudfield.db"), filepath.Join(dir, "cloudfield.db.pre-update"), filepath.Join(dir, "volume.db")
	if err := os.Symlink("volume.db", db); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(file, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(snap, []byte("snapshot"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := restoreDatabase(db, snap)
	if err == nil || !strings.Contains(err.Error(), "the snapshot is intact at "+snap) {
		t.Fatalf("restoreDatabase = %v, want an error saying the snapshot is intact at %s", err, snap)
	}
	if got, rerr := os.ReadFile(snap); rerr != nil || string(got) != "snapshot" {
		t.Fatalf("the snapshot holds %q, %v; want it intact", got, rerr)
	}
}

// Without cp the snapshot is written by VACUUM INTO.
func TestSnapshotAndRestoreKeepTheDatabaseFileMode(t *testing.T) {
	old := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(old) })
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	db, snap := filepath.Join(dir, "cloudfield.db"), filepath.Join(dir, "cloudfield.db.pre-update")
	opened, err := storetest.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	if err = opened.Close(); err != nil {
		t.Fatal(err)
	}
	wantMode := func(path string, want os.FileMode) {
		t.Helper()
		info, serr := os.Stat(path)
		if serr != nil {
			t.Fatal(serr)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s has mode %v, want %v", filepath.Base(path), got, want)
		}
	}
	wantMode(db, 0o600)
	if err = store.SnapshotFile(db, snap); err != nil {
		t.Fatal(err)
	}
	wantMode(snap, 0o600)
	if err = os.Chmod(snap, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = restoreDatabase(db, snap); err != nil {
		t.Fatal(err)
	}
	wantMode(db, 0o600)
	opened, err = storetest.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close() //nolint:errcheck // read-only
	if _, err = opened.SchemaVersion(t.Context()); err != nil {
		t.Fatal(err)
	}
	wantMode(db+"-wal", 0o600)
	wantMode(db+"-shm", 0o600)
}
