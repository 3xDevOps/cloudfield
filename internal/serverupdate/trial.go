package serverupdate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/stoplog"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/version"
	"golang.org/x/sys/unix"
)

// maxTrialBoots is how many times the new binary may start without
// committing before the next start rolls it back.
const maxTrialBoots = 2

// trialDeadline is how long the new binary has, once it has migrated the
// store, to bind its listeners and commit.
const trialDeadline = 5 * time.Minute

// unaskedBefore is the first schema whose servers apply a release by
// themselves only when an admin chose that (store migration v124). Older
// ones, v0.10.0 among them, always do.
const unaskedBefore = 124

// storeAttempts is how many times Commit tries to record the outcome.
const storeAttempts = 3

// Record phases. The record outlives the swap so the status call can name
// both versions of the last update.
const (
	recordSwapping   = "swapping"
	recordVerifying  = "verifying"
	recordApplied    = "applied"
	recordRolledBack = "rolled_back"
)

// swapRecord is what an update swapped, written before the restart. It is
// a file rather than a store row because the process that has to read it
// may be the old binary after a rollback, which must decide before it
// opens a database the new binary may have migrated.
type swapRecord struct {
	Phase       string `json:"phase"`
	FromVersion string `json:"from_version"`
	ToVersion   string `json:"to_version"`
	ToBuild     int    `json:"to_build,omitempty"`
	ToHotfix    int    `json:"to_hotfix,omitempty"`
	RequestedBy string `json:"requested_by,omitempty"`
	// Rule is the automatic-updates setting that applied an update the
	// server scheduled itself.
	Rule string `json:"rule,omitempty"`
	// Binaries are the replaced files, the server first; each previous
	// file sits beside it as <path>.prev.
	Binaries []string `json:"binaries"`
	// Database and Snapshot are set when the release migrates the schema:
	// Snapshot is a copy of Database at SchemaBefore, taken once the server
	// has drained, right before the exec.
	Database     string    `json:"database,omitempty"`
	Snapshot     string    `json:"snapshot,omitempty"`
	SchemaBefore int       `json:"schema_before,omitempty"`
	Boots        int       `json:"boots"`
	Deadline     time.Time `json:"deadline,omitzero"`
	Error        string    `json:"error,omitempty"`
	// RollbackIncomplete marks a rollback that left a binary or the
	// database snapshot unrestored. Later starts must not run a binary
	// other than FromVersion while it is set.
	RollbackIncomplete bool `json:"rollback_incomplete,omitempty"`
	// RestoredBinaries records the binaries restorePrevious already put
	// back, so a retry does not rename a missing .prev file again.
	RestoredBinaries []string  `json:"restored_binaries,omitempty"`
	At               time.Time `json:"at"`
	// Recorded is set once the outcome is in the store and on the feed.
	Recorded bool `json:"recorded"`
	// unbook gives back the room swap booked for Snapshot. It is set only
	// on the record swap returns.
	unbook func()
}

func recordPath(dir string) string   { return filepath.Join(dir, "swap.json") }
func snapshotPath(dir string) string { return filepath.Join(dir, "cloudfield.db.pre-update") }
func prevPath(path string) string    { return path + ".prev" }

func loadRecord(dir string) (*swapRecord, error) {
	data, err := os.ReadFile(recordPath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("serverupdate: read %s: %w", recordPath(dir), err)
	}
	var rec swapRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, fmt.Errorf("serverupdate: parse %s: %w", recordPath(dir), err)
	}
	return &rec, nil
}

func saveRecord(dir string, rec *swapRecord) error {
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return selfupdate.WriteFileAtomic(recordPath(dir), data)
}

// keepPrevious links each binary to <path>.prev before it is replaced, so
// the rename that installs the release leaves the old file reachable.
func keepPrevious(paths []string) error {
	for _, p := range paths {
		prev := prevPath(p)
		if err := os.Remove(prev); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", prev, err)
		}
		if err := os.Link(p, prev); err != nil {
			if cerr := copyFile(p, prev); cerr != nil {
				return fmt.Errorf("keep %s: %w", prev, errors.Join(err, cerr))
			}
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close() //nolint:errcheck // read-only
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// restorePrevious renames each <path>.prev back over path.
func restorePrevious(paths []string) error {
	var errs []error
	for _, p := range paths {
		if err := os.Rename(prevPath(p), p); err != nil {
			errs = append(errs, fmt.Errorf("restore %s: %w", p, err))
		}
	}
	return errors.Join(errs...)
}

// restorePreviousRecorded is restorePrevious that skips binaries already
// recorded as restored and records each one it puts back, so a retry after
// a partial failure finishes the rest.
func restorePreviousRecorded(rec *swapRecord) error {
	var errs []error
	for _, p := range rec.Binaries {
		if slices.Contains(rec.RestoredBinaries, p) {
			continue
		}
		if err := os.Rename(prevPath(p), p); err != nil {
			errs = append(errs, fmt.Errorf("restore %s: %w", p, err))
			continue
		}
		rec.RestoredBinaries = append(rec.RestoredBinaries, p)
	}
	return errors.Join(errs...)
}

// rollBack restores the database snapshot when the new binary already
// migrated past it, then the previous binaries, and records cause. The
// database goes first so a rollback cut short leaves the new binary on its
// own schema, and a rerun finds the schema back at SchemaBefore. The store
// must not be open in this process. An error means the rollback is
// incomplete; it is recorded, and the caller must not execute Binaries[0].
func rollBack(dir string, rec *swapRecord, cause string) error {
	restored, err := restoreSnapshot(rec)
	if err == nil {
		err = restorePreviousRecorded(rec)
	}
	rec.Phase, rec.Error, rec.Recorded = recordRolledBack, cause, false
	rec.RollbackIncomplete = err != nil
	if restored != "" {
		rec.Error += "; " + restored
	}
	if err != nil {
		rec.Error += "; rollback incomplete: " + err.Error()
	}
	return errors.Join(err, saveRecord(dir, rec))
}

func rollbackIncomplete(rec *swapRecord) bool {
	return rec.RollbackIncomplete || strings.Contains(rec.Error, "rollback incomplete: ")
}

// recoverIncompleteRollback refuses to start a release whose rollback left
// a file unrestored. Once the previous server binary is running again, it
// finishes restoring the database snapshot and the companion binaries.
func recoverIncompleteRollback(dir string, rec *swapRecord) error {
	if version.Version != rec.FromVersion {
		return fmt.Errorf("serverupdate: the update to %s did not roll back cleanly: %s; restore the %s binaries by hand, then start the server again", rec.ToVersion, rec.Error, rec.FromVersion)
	}
	if _, err := restoreSnapshot(rec); err != nil {
		return fmt.Errorf("serverupdate: the update to %s did not roll back cleanly: %s; restore the database snapshot: %w", rec.ToVersion, rec.Error, err)
	}
	if len(rec.Binaries) > 0 && !slices.Contains(rec.RestoredBinaries, rec.Binaries[0]) {
		// The server binary is running the previous version, so it is back
		// even when the operator restored it by hand.
		rec.RestoredBinaries = append(rec.RestoredBinaries, rec.Binaries[0])
	}
	if err := restorePreviousRecorded(rec); err != nil {
		return fmt.Errorf("serverupdate: the update to %s did not roll back cleanly: %s; restore the remaining binaries: %w", rec.ToVersion, rec.Error, err)
	}
	if err := saveRecord(dir, rec); err != nil {
		return fmt.Errorf("serverupdate: save the recovered rollback: %w", err)
	}
	return nil
}

// restoreSnapshot puts the pre-update database back when the database is
// past SchemaBefore, and says what was restored: every write made after
// the snapshot is gone. Otherwise those writes would be lost for nothing,
// so it does nothing.
func restoreSnapshot(rec *swapRecord) (string, error) {
	if rec.Snapshot == "" {
		return "", nil
	}
	// An unreadable database is restored too: the old binary cannot use it
	// either way.
	if current, err := store.ReadSchemaVersion(rec.Database); err == nil && current <= rec.SchemaBefore {
		return "", nil
	}
	info, err := os.Stat(rec.Snapshot)
	if err != nil {
		return "", fmt.Errorf("restore %s: %w", rec.Database, err)
	}
	if err := restoreDatabase(rec.Database, rec.Snapshot); err != nil {
		return "", err
	}
	taken := info.ModTime().UTC()
	return fmt.Sprintf("database restored to the copy taken at %s; everything the server stored in the %s since is lost, including what sessions reported",
		taken.Format(time.RFC3339), time.Since(taken).Round(time.Second)), nil
}

// restoreDatabase replaces the database at the target of any link. The
// migrated database's WAL and shared-memory files must go. The target
// may be on another filesystem than the snapshot, where no rename can put
// it back, so that is refused before anything is removed. The restored
// file keeps the mode of the file it replaces.
func restoreDatabase(db, snapshot string) error {
	file, err := databaseFile(db)
	if err != nil {
		return err
	}
	if err := canRename(snapshot, file); err != nil {
		return fmt.Errorf("restore %s: nothing was changed: %w", db, err)
	}
	if info, serr := os.Stat(file); serr == nil {
		if err := os.Chmod(snapshot, info.Mode().Perm()); err != nil {
			return fmt.Errorf("restore %s: nothing was changed: %w", db, err)
		}
	} else if !errors.Is(serr, os.ErrNotExist) {
		return fmt.Errorf("restore %s: nothing was changed: %w", db, serr)
	}
	sides := []string{file + "-wal", file + "-shm"}
	if file != db {
		sides = append(sides, db+"-wal", db+"-shm")
	}
	for _, side := range sides {
		if err := os.Remove(side); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", side, err)
		}
	}
	if err := os.Rename(snapshot, file); err != nil {
		return fmt.Errorf("restore %s from %s: %w; the -wal and -shm files of the failed database were already removed; the snapshot is intact at %s, so a second attempt or the by-hand steps in docs/install.md can still restore it", file, snapshot, err, snapshot)
	}
	return nil
}

// canRename reports why snapshot cannot be renamed onto file in one step.
func canRename(snapshot, file string) error {
	info, err := os.Lstat(snapshot)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("the snapshot %s is not a regular file", snapshot)
	}
	dir := filepath.Dir(file)
	var d syscall.Stat_t
	if err := syscall.Stat(dir, &d); err != nil {
		return fmt.Errorf("stat %s: %w", dir, err)
	}
	if info.Sys().(*syscall.Stat_t).Dev != d.Dev {
		return fmt.Errorf("the snapshot %s and %s are on different filesystems, so the snapshot cannot be renamed onto %s. Copy it into %s, then put the database back by hand with the steps in docs/install.md", snapshot, dir, file, dir)
	}
	if err := unix.Access(dir, unix.W_OK); err != nil {
		return fmt.Errorf("%s is not writable: %w", dir, err)
	}
	return nil
}

// databaseFile is the file db names through any links, or db when nothing
// is there, so a missing database is restored under its own name.
func databaseFile(db string) (string, error) {
	if _, err := os.Lstat(db); errors.Is(err, os.ErrNotExist) {
		return db, nil
	}
	file, err := filepath.EvalSymlinks(db)
	if err != nil {
		return "", fmt.Errorf("restore %s: follow its link: %w", db, err)
	}
	return file, nil
}

// takeSnapshot copies the database the swap record names, if any, once
// nothing writes to it any more.
func takeSnapshot(rec *swapRecord) error {
	if rec.Snapshot == "" {
		return nil
	}
	if err := store.SnapshotFile(rec.Database, rec.Snapshot); err != nil {
		return fmt.Errorf("snapshot the database before the update: %w", err)
	}
	return nil
}

// Trial is one server start seen against the last update's swap record.
// cmd/cloudfield-server begins it before it opens the store, starts its
// deadline once the store is migrated, commits it once the server serves,
// and fails it when the start does not get that far.
type Trial struct {
	dir  string
	host Host

	mu  sync.Mutex
	rec *swapRecord

	committed atomic.Bool
}

// Committed reports whether the edge can require signed messages without
// preventing a rollback. It never blocks, even during Commit.
func (t *Trial) Committed() bool {
	return t.committed.Load()
}

// Boot reads the swap record under dir before anything else starts. A
// start of the new binary is counted, and one past maxTrialBoots or the
// deadline rolls back and re-executes the previous binary, so Boot only
// returns in that case with the error that stopped it; the caller exits
// and the service manager starts the restored binary. A start of a binary
// the record does not expect - the operator put another one in place -
// closes the trial as rolled back by hand. A swap that stopped halfway is
// undone, and so is an update that a server from before unaskedBefore
// scheduled itself.
func Boot(dir string, host Host) (*Trial, error) {
	t := &Trial{dir: dir, host: host}
	rec, err := loadRecord(dir)
	if err != nil {
		// Refusing to start over an unreadable record would turn a torn
		// file into an outage; the start is simply not a trial. It may
		// still be one, so it cannot require signed messages.
		slog.Error("serverupdate: ignoring the swap record", "error", err)
		return t, nil
	}
	defer func() { t.committed.Store(t.rec == nil || t.rec.Phase != recordVerifying) }()
	t.rec = rec
	switch {
	case rec == nil:
		return t, nil
	case rec.Phase == recordSwapping:
		cause := fmt.Sprintf("the update to %s stopped while it replaced the binaries", rec.ToVersion)
		if version.Version == rec.FromVersion {
			return t, rollBack(dir, rec, cause)
		}
		return t, t.rollBackAndExec(cause)
	case rec.Phase == recordRolledBack && rollbackIncomplete(rec):
		return t, recoverIncompleteRollback(dir, rec)
	case rec.Phase != recordVerifying:
		return t, nil
	case version.Version != rec.ToVersion:
		return t, t.closeByHand()
	case domain.MemberID(rec.RequestedBy) == ServerActor && rec.SchemaBefore > 0 && rec.SchemaBefore < unaskedBefore:
		// Nothing has opened the store yet, so the old release goes on as
		// it was.
		return t, t.rollBackAndExec(fmt.Sprintf("automatic update from %s to %s refused. This release requires a fresh installation. "+
			"Keep the previous installation to preserve ended sessions, ignored files and SSH access.", rec.FromVersion, rec.ToVersion))
	}
	// An update cut short between its swap and its snapshot - a reboot,
	// or a killed `cloudfield-server update` - starts the new binary with no
	// copy to roll a migration back to. Nothing has opened the store yet,
	// so the copy is taken now, while the schema is still SchemaBefore.
	if rec.Snapshot != "" && !fileExists(rec.Snapshot) {
		if current, serr := store.ReadSchemaVersion(rec.Database); serr == nil && current <= rec.SchemaBefore {
			if serr = takeSnapshot(rec); serr != nil {
				return t, t.rollBackAndExec(serr.Error())
			}
		}
	}
	rec.Boots++
	switch {
	case rec.Boots > maxTrialBoots:
		cause := fmt.Sprintf("%s started %d times without finishing its boot", rec.ToVersion, rec.Boots-1)
		if rec.Error != "" {
			cause += ": " + rec.Error
		}
		return t, t.rollBackAndExec(cause)
	case !rec.Deadline.IsZero() && time.Now().After(rec.Deadline):
		return t, t.rollBackAndExec(fmt.Sprintf("%s did not finish its boot within %s of migrating the database", rec.ToVersion, trialDeadline))
	}
	return t, saveRecord(dir, rec)
}

// closeByHand records a start of a binary other than the one under trial.
// When it is the previous one, the database goes back to the snapshot
// first if the new binary migrated it, since the previous binary cannot
// run on that schema; if that fails the record stays as it is, so every
// start retries rather than serving on the migrated database.
func (t *Trial) closeByHand() error {
	rec := t.rec
	detail := fmt.Sprintf("%s %s started instead of %s before the update finished", selfupdate.ServerCommand(), version.Version, rec.ToVersion)
	if version.Version == rec.FromVersion {
		restored, err := restoreSnapshot(rec)
		if err != nil {
			return fmt.Errorf("serverupdate: %s: %w", detail, err)
		}
		if restored != "" {
			detail += "; " + restored
		}
	}
	rec.Phase, rec.Error, rec.Recorded = recordRolledBack, detail, false
	return saveRecord(t.dir, rec)
}

// Migrated starts the deadline once this start has opened and migrated the
// store, so a slow migration is never cut short, and returns it; zero when
// this start is not a trial. A later start of the same trial keeps the
// first deadline.
func (t *Trial) Migrated() (time.Time, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.rec == nil || t.rec.Phase != recordVerifying {
		return time.Time{}, nil
	}
	if t.rec.Deadline.IsZero() {
		next := *t.rec
		next.Deadline = time.Now().UTC().Add(trialDeadline)
		if err := saveRecord(t.dir, &next); err != nil {
			return time.Time{}, err
		}
		t.rec = &next
	}
	return t.rec.Deadline, nil
}

// Expire runs at the deadline: a start that has not committed records why
// and returns the error to exit with, so the next start rolls back. It
// returns nil once the start committed.
func (t *Trial) Expire() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.rec == nil || t.rec.Phase != recordVerifying {
		return nil
	}
	return t.failLocked(fmt.Errorf("%s did not finish its boot within %s of migrating the database", t.rec.ToVersion, trialDeadline))
}

// Fail records why a trial start stopped before it committed, so the
// start that rolls back can report the real error, and returns cause. The
// service manager restarts the binary; a start past maxTrialBoots or the
// deadline rolls back.
func (t *Trial) Fail(cause error) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.failLocked(cause)
}

func (t *Trial) failLocked(cause error) error {
	if t.rec == nil || t.rec.Phase != recordVerifying {
		return cause
	}
	t.rec.Error = cause.Error()
	return errors.Join(cause, saveRecord(t.dir, t.rec))
}

const probeTimeout = 30 * time.Second

// ErrRestartUnit is returned instead of re-executing when the systemd unit
// will start the next binary itself. The caller exits with status 75.
var ErrRestartUnit = errors.New("exiting with status 75 so systemd starts the server")

func (h Host) restartsUnit() bool {
	return h.RestartsOnExit75 != nil && h.RestartsOnExit75()
}

func (t *Trial) rollBackAndExec(cause string) error {
	slog.Error("serverupdate: rolling back", "from", t.rec.ToVersion, "to", t.rec.FromVersion, "cause", cause)
	if err := rollBack(t.dir, t.rec, cause); err != nil {
		return fmt.Errorf("serverupdate: %s: %w", t.rec.Error, err)
	}
	if !t.host.complete() {
		return errors.New("serverupdate: rolled back, but this build cannot re-execute; start the server again")
	}
	if t.host.restartsUnit() {
		return fmt.Errorf("%w %s", ErrRestartUnit, t.rec.FromVersion)
	}
	self := t.rec.Binaries[0]
	err := t.host.Exec(self, append([]string{self}, os.Args[1:]...), os.Environ())
	return fmt.Errorf("serverupdate: re-exec %s after the rollback: %w", self, err)
}

// Commit finishes the start once the store is migrated and the listeners
// are bound: the new binary records the update applied, and a restored
// one records the rollback. The swap record is marked applied before
// anything else, since a start that finds it verifying rolls back; the
// pre-update snapshot is deleted with it. The outcome then goes to the
// store and the feed once; a start that could not write it tries again.
func (t *Trial) Commit(ctx context.Context, st store.Store, bus events.Bus) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.rec == nil || t.rec.Recorded || t.rec.Phase == recordSwapping {
		return nil
	}
	rec := *t.rec
	swapped := rec.At
	rec.At = time.Now().UTC()
	outcome, phase := store.ServerUpdateRolledBack, events.ServerUpdateRolledBack
	if rec.Phase != recordRolledBack {
		outcome, phase = store.ServerUpdateApplied, events.ServerUpdateApplied
	}
	if rec.Phase == recordVerifying {
		snapshot := rec.Snapshot
		rec.Phase, rec.Error, rec.Snapshot = recordApplied, "", ""
		if err := saveRecord(t.dir, &rec); err != nil {
			return err
		}
		t.rec = &rec
		t.committed.Store(true)
		if snapshot != "" {
			if err := os.Remove(snapshot); err != nil && !errors.Is(err, os.ErrNotExist) {
				slog.Warn("serverupdate: remove the pre-update database snapshot", "path", snapshot, "error", err)
			}
		}
	}
	attempt := store.ServerUpdateAttempt{Version: rec.ToVersion, Outcome: outcome, Detail: rec.Error, Rule: rec.Rule, At: rec.At}
	var err error
	for i := range storeAttempts {
		if err = st.RecordServerUpdateOutcome(ctx, attempt, swapped, domain.MemberID(rec.RequestedBy)); err == nil {
			break
		}
		if i < storeAttempts-1 {
			select {
			case <-ctx.Done():
				return errors.Join(err, ctx.Err())
			case <-time.After(time.Second):
			}
		}
	}
	if err != nil {
		return err
	}
	// An update the server scheduled itself that rolled back is declined,
	// so the next check does not schedule it again.
	if outcome == store.ServerUpdateRolledBack && domain.MemberID(rec.RequestedBy) == ServerActor {
		if _, err = raiseDeclined(ctx, st, selfupdate.Release{Version: rec.ToVersion, Build: rec.ToBuild, Hotfix: rec.ToHotfix}); err != nil {
			return err
		}
	}
	publish(ctx, st, bus, events.ServerUpdatePayload{
		Phase: phase, Version: rec.ToVersion, FromVersion: rec.FromVersion,
		ActorID: domain.MemberID(rec.RequestedBy), Detail: rec.Error, Rule: rec.Rule,
	})
	rec.Recorded = true
	t.rec = &rec
	// The applied record above already let `cloudfield-server update` return,
	// so another update may have staged since. Its record is left alone;
	// the lock keeps one from being staged while this one is checked.
	var unlock func()
	for {
		if unlock, err = Lock(t.dir); err == nil {
			break
		}
		if !errors.Is(err, ErrBusy) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	defer unlock()
	current, err := loadRecord(t.dir)
	if err != nil || current == nil || current.Phase != rec.Phase || current.ToVersion != rec.ToVersion || current.FromVersion != rec.FromVersion {
		return err
	}
	return saveRecord(t.dir, &rec)
}

// ExecAfterDrain snapshots the database when the update migrates it and
// re-executes argv once the server has shut down for an update. It
// returns only when either failed, or with ErrRestartUnit when the systemd
// unit starts the new binary instead; the swap is then rolled back and the
// previous binary executed instead, and the returned error says both what
// failed and what was restored.
func ExecAfterDrain(dir string, host Host, argv []string) error {
	rec, err := loadRecord(dir)
	if err != nil || rec == nil || rec.Phase != recordVerifying {
		return errors.Join(fmt.Errorf("serverupdate: no swap to restart onto in %s", dir), err)
	}
	cause := stoplog.Step("database snapshot", "the copy of the database a rollback restores, which is every page of it where the filesystem cannot clone the file", func() error {
		return takeSnapshot(rec)
	})
	if cause == nil {
		if host.restartsUnit() {
			// systemd cannot roll back a binary it fails to exec, and no
			// Boot would run, so prove the new one starts first.
			var out []byte
			perr := stoplog.Step("new binary check", "the new server binary to print its version, for 30 seconds at most", func() error {
				ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
				defer cancel()
				var runErr error
				out, runErr = exec.CommandContext(ctx, argv[0], "version").CombinedOutput()
				return runErr
			})
			if perr == nil {
				return fmt.Errorf("%w %s", ErrRestartUnit, rec.ToVersion)
			}
			cause = fmt.Errorf("the new server binary does not run: %w: %s", perr, bytes.TrimSpace(out))
		} else {
			err = host.Exec(argv[0], argv, os.Environ())
			if err == nil {
				err = errors.New("returned without replacing the process")
			}
			cause = fmt.Errorf("re-exec %s: %w", argv[0], err)
		}
	}
	t := &Trial{dir: dir, host: host, rec: rec}
	return errors.Join(cause, t.rollBackAndExec(cause.Error()))
}
