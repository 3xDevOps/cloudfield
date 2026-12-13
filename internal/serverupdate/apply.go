package serverupdate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/version"
)

// maxRetries is how many consecutive retryable failures a pending update
// gets before it is recorded failed.
const maxRetries = 3

// retryPause is how long a scheduled update waits before its next attempt
// after one was taken back for a session that was starting or for room
// that writes under way have booked, doubling with each in a row up to
// retryPauseMax, so a server that launches or writes all the time does not
// download the release every poll.
const (
	retryPause    = 5 * time.Minute
	retryPauseMax = time.Hour
)

// Tick is the idle poll: the scheduler calls it once per poll interval. A
// pending update applies the first time the server is idle, and applying
// it does not return - the process re-executes on the new binary.
//
// The pending row is read first, so a deployment with no update waiting
// never pays for the run-table scan behind Config.Busy.
func (s *Service) Tick(ctx context.Context) {
	pending, rule := s.due(ctx)
	if pending == nil || holds(s.busyNow(ctx), rule) {
		return
	}
	restart, err := s.apply(ctx, *pending, false, true, rule)
	if err != nil {
		if !errors.Is(err, ErrBusy) && !errors.Is(err, ErrHeld) && !errors.Is(err, errBecameBusy) && !errors.Is(err, errStarting) && !errors.Is(err, errNoLongerPending) && !bookedOnly(err) {
			slog.Error("serverupdate: scheduled update failed", "version", pending.Version, "error", err)
		}
		return
	}
	restart()
}

// Waiting reports whether a pending update would apply at this poll if no
// session were starting.
func (s *Service) Waiting(ctx context.Context) bool {
	pending, rule := s.due(ctx)
	if pending == nil || s.cfg.Hold != nil && s.cfg.Hold() != "" || ensureSettled(s.cfg.StateDir) != nil {
		return false
	}
	busy := s.busyNow(ctx)
	busy.Starting = 0
	return !holds(busy, rule)
}

// due is the pending update Tick tries at this poll, busy aside, and the
// automatic-updates rule it applies under; nil when there is none.
func (s *Service) due(ctx context.Context) (*store.PendingServerUpdate, string) {
	state, err := s.cfg.Store.GetServerUpdate(ctx)
	if err != nil {
		slog.Warn("serverupdate: read pending update", "error", err)
		return nil, ""
	}
	if state.Pending == nil {
		return nil, ""
	}
	// With release checks or automatic updates off the server applies
	// nothing it scheduled itself; a member's update still applies, when
	// the server is idle.
	rule := ""
	if state.Pending.RequestedBy == ServerActor {
		if !s.checks() || state.AutoUpdate == store.AutoUpdateOff {
			return nil, ""
		}
		rule = state.AutoUpdate
	}
	// A pending update can only be scheduled by a capable server, but the
	// row outlives the process: an install moved to unprivileged mode
	// between the schedule and the restart leaves one that can never
	// apply. Retire it with the reason rather than refusing it quietly
	// every poll interval for the rest of time.
	if reason := s.incapableReason(); reason != "" {
		s.retire(ctx, *state.Pending, reason)
		return nil, ""
	}
	s.mu.Lock()
	paused := sameRequest(s.pausedFor, *state.Pending) && s.cfg.Now().Before(s.pausedUntil)
	s.mu.Unlock()
	if paused {
		return nil, ""
	}
	return state.Pending, rule
}

// retire records a pending update that can never apply and clears it, so
// an admin reads the reason on server.update_status instead of watching a
// pending update that never lands.
func (s *Service) retire(ctx context.Context, pending store.PendingServerUpdate, reason string) {
	detail := "this server can no longer update itself: " + reason
	slog.Error("serverupdate: retiring a pending update", "version", pending.Version, "reason", reason)
	s.decideMu.Lock()
	retired, err := s.cfg.Store.RetirePendingServerUpdate(ctx, pending, store.ServerUpdateAttempt{
		Version: pending.Version, Outcome: store.ServerUpdateFailed, Detail: detail, Rule: s.rule(ctx, pending.RequestedBy), At: s.cfg.Now().UTC(),
	})
	s.decideMu.Unlock()
	if err != nil {
		slog.Error("serverupdate: record update outcome", "outcome", store.ServerUpdateFailed, "error", err)
	}
	if retired {
		s.publish(ctx, pending.RequestedBy, events.ServerUpdateFailed, pending.Version, detail)
	}
}

// holds reports whether busy keeps back a scheduled update applying under
// rule. An update the server scheduled under AutoUpdateAvailable waits only
// for a session that is starting, which a restart fails; every other one
// waits for an idle server.
func holds(busy domain.ServerBusy, rule string) bool {
	if rule == store.AutoUpdateAvailable {
		return busy.Unknown || busy.Starting > 0
	}
	return !busy.Idle()
}

// busyNow asks the run engine what it is doing. A deployment wired without
// one - anything embedding the server for a test - has nothing to wait for.
func (s *Service) busyNow(ctx context.Context) domain.ServerBusy {
	if s.cfg.Busy == nil {
		return domain.ServerBusy{}
	}
	return s.cfg.Busy(ctx)
}

// apply checks, downloads, and swaps the release, and returns the restart,
// which re-executes the server and never returns on success. The update is
// pending until the swap is recorded, so a process that dies mid-download
// retries it at the next idle moment; a scheduled update whose preflight
// or download fails on the network, or whose database copy has no room, is
// retried up to maxRetries polls, and
// one that finds the server busy again after the download is undone and
// waits for the next idle moment. Any other failure leaves the running
// binaries untouched, clears the pending row, and is reported as `last` on
// server.update_status.
func (s *Service) apply(ctx context.Context, pending store.PendingServerUpdate, allowDowngrade, scheduled bool, rule string) (func(), error) {
	// The invariant every caller depends on, checked where it is used
	// rather than at each call site: nothing downloads a release or
	// replaces a binary on a server that cannot restart onto it.
	if reason := s.incapableReason(); reason != "" {
		return nil, fmt.Errorf("%w: %s", ErrIncapable, reason)
	}
	if s.cfg.Hold != nil {
		if reason := s.cfg.Hold(); reason != "" {
			return nil, fmt.Errorf("%w: %s", ErrHeld, reason)
		}
	}
	if !s.claim(pending.Version) {
		return nil, ErrBusy
	}
	unlock, err := Lock(s.cfg.StateDir)
	if err != nil {
		s.release()
		return nil, err
	}
	s.mu.Lock()
	s.unlock, s.applyRule = unlock, rule
	s.mu.Unlock()
	// The trial of the last update has not committed: a new swap record
	// would be overwritten by that Commit. Checked under the lock, so
	// `aether-server update` cannot stage a release in between.
	if err = ensureSettled(s.cfg.StateDir); err != nil {
		s.release()
		return nil, err
	}
	// A downgrade is applied by hand, now, so one cut short is not left
	// pending for an idle moment.
	if !scheduled {
		s.decideMu.Lock()
		if !allowDowngrade {
			err = s.cfg.Store.SetPendingServerUpdate(ctx, &pending)
		}
		s.setCommitted()
		s.decideMu.Unlock()
		if err != nil {
			s.release()
			return nil, err
		}
	}
	s.publish(ctx, pending.RequestedBy, events.ServerUpdatePreflight, pending.Version, "")
	plan := s.plan(pending)
	plan.Rule = rule
	m, err := preflight(ctx, plan, pending.Version, allowDowngrade)
	if err == nil && scheduled && !s.stillPending(ctx, pending) {
		s.release()
		return nil, errNoLongerPending
	}
	if err == nil && scheduled {
		err = s.stillTaken(ctx, pending, m)
	}
	if err != nil {
		return nil, s.failOrRetry(ctx, pending, scheduled, err)
	}
	if reason := s.replacedOnDisk(); reason != "" {
		return nil, s.failOrRetry(ctx, pending, scheduled, fmt.Errorf("%w: %s", ErrIncapable, reason))
	}
	s.setPhase(protocol.ServerUpdatePhaseApplying)
	s.publish(ctx, pending.RequestedBy, events.ServerUpdateApplying, pending.Version, "")
	rec, err := swap(ctx, plan, pending.Version, m)
	if err != nil {
		return nil, s.failOrRetry(ctx, pending, scheduled, err)
	}
	s.mu.Lock()
	s.unbook = rec.unbook
	s.mu.Unlock()
	slog.Info("serverupdate: binaries replaced", "version", pending.Version, "paths", rec.Binaries)
	if _, err := s.cfg.Host.LinkUnit(); err != nil {
		slog.Warn("serverupdate: link the unit's second name", "error", err)
	}
	held := ""
	if scheduled && s.cfg.Hold != nil {
		held = s.cfg.Hold()
	}
	if held != "" {
		if err := unswap(s.cfg.StateDir, rec); err != nil {
			return nil, s.undoFailed(ctx, pending, fmt.Errorf("%s, and undoing the swap failed: %w", held, err))
		}
		s.release()
		if s.stillPending(ctx, pending) {
			s.publish(ctx, pending.RequestedBy, events.ServerUpdateScheduled, pending.Version, held)
		}
		return nil, fmt.Errorf("%w: %s", ErrHeld, held)
	}
	// From here no launch or wake is admitted: the restart would cut it. A
	// scheduled update that a first look already holds back closes nothing.
	var busy domain.ServerBusy
	if scheduled {
		busy = s.busyNow(ctx)
	}
	if !holds(busy, rule) {
		busy = s.closeStarts(context.WithoutCancel(ctx), !scheduled)
	}
	if scheduled && holds(busy, rule) {
		if err := unswap(s.cfg.StateDir, rec); err != nil {
			return nil, s.undoFailed(ctx, pending, fmt.Errorf("a session started during the download, and undoing the swap failed: %w", err))
		}
		s.release()
		became := errBecameBusy
		attrs := []any{"version", pending.Version, "busy", busy}
		if rule == store.AutoUpdateAvailable {
			became = errStarting
			attrs = append(attrs, "retry_at", s.pause(pending), "reason", became)
		}
		slog.Info("serverupdate: binaries put back", attrs...)
		// The feed said applying; this takes it back.
		if s.stillPending(ctx, pending) {
			s.publishRule(ctx, pending.RequestedBy, events.ServerUpdateScheduled, pending.Version, became.Error(), rule)
		}
		return nil, became
	}
	if !s.takePending(ctx, pending, scheduled, rule, m) {
		if err := unswap(s.cfg.StateDir, rec); err != nil {
			return nil, s.undoFailed(ctx, pending, fmt.Errorf("the update was cancelled or replaced during the download, and undoing the swap failed: %w", err))
		}
		s.release()
		// The row is still there when only the setting or the channel
		// changed: the feed said applying, and the next poll judges it.
		if s.stillPending(ctx, pending) {
			s.publish(ctx, pending.RequestedBy, events.ServerUpdateScheduled, pending.Version, "the automatic-updates setting or the release channel changed during the download")
		}
		return nil, errNoLongerPending
	}
	// Until here the record says swapping, so a crash before the update
	// was committed puts the previous binaries back at the next start.
	if err := commitSwap(s.cfg.StateDir, rec); err != nil {
		return nil, s.fail(ctx, pending, false, err)
	}
	// The restart runs after the RPC response has been written, by which
	// point the request context may be on its way out; the restarting
	// phase still has to reach the feed, so it is detached from it.
	restartCtx := context.WithoutCancel(ctx)
	return func() {
		if !scheduled {
			s.awaitStarts(restartCtx)
		}
		s.restart(restartCtx, pending, rec)
	}, nil
}

// pause holds back the next scheduled attempt at pending, until the time it
// returns.
func (s *Service) pause(pending store.PendingServerUpdate) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !sameRequest(s.pausedFor, pending) {
		s.pausedFor, s.pauses = pending, 0
	}
	pause := min(retryPause<<min(s.pauses, 4), retryPauseMax)
	s.pauses++
	s.pausedUntil = s.cfg.Now().Add(pause)
	return s.pausedUntil
}

// errNoLongerPending is a scheduled update cancelled or replaced during
// its preflight or download.
var errNoLongerPending = errors.New("the scheduled update was cancelled or replaced before it applied")

// errBecameBusy is a scheduled update undone because the server stopped
// being idle while the release downloaded.
var errBecameBusy = errors.New("a session started while the release downloaded; the update applies at the next idle moment")

// errStarting is an update under AutoUpdateAvailable undone because a
// session was starting once the release had downloaded.
var errStarting = errors.New("a session was starting when the release had downloaded; the server tries again by itself")

// retryable marks a failure of the network or the release host, or a
// database copy with no room while other writes hold some, which a
// scheduled update retries at a later idle poll.
type retryable struct{ error }

func (r retryable) Unwrap() error { return r.error }

// failOrRetry records err, except that a scheduled update whose failure is
// retryable stays pending for the next idle poll, up to maxRetries times. A
// database copy refused only for what writes under way have booked counts
// toward none of them: the room is booked, not missing. Its
// attempt is taken back on the feed as scheduled, with the refusal, and
// the next one waits out a pause.
func (s *Service) failOrRetry(ctx context.Context, pending store.PendingServerUpdate, scheduled bool, err error) error {
	switch booked := bookedOnly(err); {
	case booked && scheduled:
		s.pause(pending)
		err = fmt.Errorf("%w; the server tries again by itself", err)
		slog.Info("serverupdate: scheduled update waits for writes under way", "version", pending.Version, "error", err)
		rule := s.rule(ctx, pending.RequestedBy)
		s.release()
		// The feed said applying; this takes it back.
		if s.stillPending(ctx, pending) {
			s.publishRule(ctx, pending.RequestedBy, events.ServerUpdateScheduled, pending.Version, err.Error(), rule)
		}
		return err
	case booked:
		err = fmt.Errorf("%w; update again then", err)
	case scheduled && errors.As(err, new(retryable)):
		s.mu.Lock()
		if !sameRequest(s.retrying, pending) {
			s.retrying, s.retries = pending, 0
		}
		s.retries++
		again := s.retries < maxRetries
		s.mu.Unlock()
		if again {
			slog.Warn("serverupdate: scheduled update failed; retrying at the next idle poll", "version", pending.Version, "error", err)
			s.release()
			return err
		}
	}
	if scheduled && !errors.Is(err, errNotTaken) {
		// Declined only while the row is still this update's, as one
		// decision: a setting change that retired it declines nothing.
		r := s.resolve(ctx, pending.Version)
		s.decideMu.Lock()
		if s.stillPendingLocked(ctx, pending) {
			if _, derr := raiseDeclined(ctx, s.cfg.Store, r); derr != nil {
				slog.Error("serverupdate: a failed scheduled update stays eligible", "version", pending.Version, "error", derr)
			}
		}
		s.decideMu.Unlock()
	}
	return s.fail(ctx, pending, scheduled, err)
}

// bookedOnly reports whether err is a write refused only for what writes
// under way have booked: it would fit with nothing booked.
func bookedOnly(err error) bool {
	var short *disk.Shortage
	return errors.As(err, &short) && short.Lacking() == 0
}

// ensureSettled refuses while the last update's trial has not committed:
// a new swap record would be overwritten by that Commit.
func ensureSettled(dir string) error {
	last, err := loadRecord(dir)
	if err != nil {
		return err
	}
	switch {
	case last != nil && last.Phase == recordVerifying:
		return fmt.Errorf("%w: %s is still verifying its first start (%s); retry once it has started",
			ErrBusy, last.ToVersion, recordPath(dir))
	case last != nil && last.Phase == recordSwapping:
		// A swap whose undo failed: its .prev files are the binaries to
		// put back, which a new swap would overwrite. The next start of
		// aether-server rolls it back.
		return fmt.Errorf("%w: the update to %s was not undone (%s); restart the server, which puts the previous binaries back, then retry",
			ErrBusy, last.ToVersion, recordPath(dir))
	}
	return nil
}

// swap keeps each binary as <path>.prev, installs the release, and writes
// the swap record the next start reads. Before the first rename the record
// says swapping, so a start after a crash mid-swap puts the previous
// binaries back. When the release migrates the database the record names
// the snapshot the restart takes, whose room is booked before anything is
// replaced. A failure restores whatever it replaced.
func swap(ctx context.Context, p Plan, tag string, m selfupdate.Manifest) (_ *swapRecord, err error) {
	unbook := func() {}
	defer func() {
		if err != nil {
			unbook()
		}
	}()
	rec := &swapRecord{
		Phase:       recordSwapping,
		FromVersion: version.Version,
		ToVersion:   tag,
		ToBuild:     m.Build,
		ToHotfix:    m.Hotfix,
		RequestedBy: p.RequestedBy,
		Rule:        p.Rule,
		Binaries:    []string{p.Self},
		At:          p.Now().UTC(),
	}
	if sibling, ok := selfupdate.Beside(p.Self, "aether"); ok {
		rec.Binaries = append(rec.Binaries, sibling)
	}
	schema, err := p.Schema(ctx)
	if err != nil {
		return nil, err
	}
	if p.Database != "" && m.StoreSchema > schema {
		snap := snapshotPath(p.StateDir)
		for _, last := range []string{snap, oldSnapshotPath(p.StateDir)} {
			if err = os.Remove(last); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("remove the last database snapshot: %w", err)
			}
		}
		if p.Ledger != nil {
			if unbook, err = bookSnapshot(p, tag, snap, "Nothing was replaced or stopped"); err != nil {
				unbook = func() {}
				return nil, retryable{err}
			}
		}
		rec.Database, rec.Snapshot, rec.SchemaBefore = p.Database, snap, schema
	}
	if err = keepPrevious(rec.Binaries); err != nil {
		return nil, err
	}
	if err = saveRecord(p.StateDir, rec); err != nil {
		return nil, err
	}
	replaced, err := selfupdate.UpdateBinaries(ctx, p.BaseURL, tag, p.Self, "aether-server", "aether")
	if err != nil {
		if rerr := restorePrevious(replaced); rerr != nil {
			return nil, errors.Join(err, rerr)
		}
		return nil, errors.Join(retryable{fmt.Errorf("download failed: %w", err)}, removeRecord(p.StateDir))
	}
	if err := linkBinaries(rec.Binaries); err != nil {
		slog.Warn("serverupdate: give the binaries their second names", "error", err)
	}
	rec.unbook = unbook
	return rec, nil
}

// bookSnapshot books the copy of the database a migrating release rolls
// back to, at most the database file with its write-ahead log: a copy that
// does not fit is never started. after says what a refusal leaves done.
func bookSnapshot(p Plan, tag, snap, after string) (func(), error) {
	var size uint64
	for _, file := range []string{p.Database, p.Database + "-wal"} {
		if info, err := os.Stat(file); err == nil {
			size += uint64(info.Size())
		}
	}
	release, err := p.Ledger.Book(disk.Optional, size, "the database copy an update rolls back to")
	var short *disk.Shortage
	switch {
	case bookedOnly(err):
		return nil, fmt.Errorf("%s migrates the database, and its copy for a rollback (%s) does not fit: %w. %s. Nothing has to be freed for it now: writes under way have booked the room, and what they write may still leave too little free once they end",
			tag, snap, err, after)
	case errors.As(err, &short):
		return nil, fmt.Errorf("%s migrates the database, and its copy for a rollback (%s) does not fit: %w. %s. Free at least %d bytes there, by deleting sessions you no longer need (cloudfield delete <session-id>), then update again",
			tag, snap, err, after, short.Lacking())
	case err != nil:
		return nil, fmt.Errorf("%s migrates the database, and the room for its copy (%s) could not be checked: %w", tag, snap, err)
	}
	return release, nil
}

// linkBinaries is selfupdate.LinkAll, a variable so a test can make it
// fail.
var linkBinaries = selfupdate.LinkAll

// commitSwap moves a swap to verifying: the next start runs the new
// binary as a trial instead of putting the previous one back.
func commitSwap(dir string, rec *swapRecord) error {
	rec.Phase = recordVerifying
	if err := saveRecord(dir, rec); err != nil {
		return errors.Join(err, unswap(dir, rec))
	}
	return nil
}

// undoFailed reports a swap that could not be undone. Its record still
// says swapping, so the next start puts the previous binaries back rather
// than running the release as a trial. The pending row is retired only
// while it is still this update's, so a member's replacement stays.
func (s *Service) undoFailed(ctx context.Context, pending store.PendingServerUpdate, err error) error {
	rule := s.rule(ctx, pending.RequestedBy)
	s.release()
	msg := err.Error()
	s.decideMu.Lock()
	_, rerr := s.cfg.Store.RetirePendingServerUpdate(ctx, pending, store.ServerUpdateAttempt{
		Version: pending.Version, Outcome: store.ServerUpdateFailed, Detail: msg, Rule: rule, At: s.cfg.Now().UTC(),
	})
	s.decideMu.Unlock()
	if rerr != nil {
		slog.Error("serverupdate: record a swap that could not be undone", "version", pending.Version, "error", rerr)
	}
	s.publishRule(ctx, pending.RequestedBy, events.ServerUpdateFailed, pending.Version, msg, rule)
	return err
}

// unswap puts the previous binaries back and drops the swap record.
func unswap(dir string, rec *swapRecord) error {
	if err := restorePrevious(rec.Binaries); err != nil {
		return err
	}
	return removeRecord(dir)
}

func removeRecord(dir string) error {
	if err := os.Remove(recordPath(dir)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("serverupdate: remove %s: %w", recordPath(dir), err)
	}
	return nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// fail records a failed attempt and frees the applying slot. The record
// clears the pending row; for a scheduled update only while it is still
// that update's, so one a member scheduled meanwhile stays.
func (s *Service) fail(ctx context.Context, pending store.PendingServerUpdate, scheduled bool, err error) error {
	msg := err.Error()
	rule := s.rule(ctx, pending.RequestedBy)
	// Released after the record: until then nothing can be scheduled, so
	// the record clears no member's update.
	defer s.release()
	if scheduled {
		s.mu.Lock()
		s.retries = 0
		s.mu.Unlock()
		s.decideMu.Lock()
		_, rerr := s.cfg.Store.RetirePendingServerUpdate(ctx, pending, store.ServerUpdateAttempt{
			Version: pending.Version, Outcome: store.ServerUpdateFailed, Detail: msg, Rule: rule, At: s.cfg.Now().UTC(),
		})
		s.decideMu.Unlock()
		if rerr != nil {
			slog.Error("serverupdate: record update outcome", "outcome", store.ServerUpdateFailed, "error", rerr)
		}
	} else {
		s.record(ctx, pending.Version, store.ServerUpdateFailed, msg, rule)
	}
	s.publishRule(ctx, pending.RequestedBy, events.ServerUpdateFailed, pending.Version, msg, rule)
	return err
}

func (s *Service) setCommitted() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.committed = true
}

// refuseWhileCommitted refuses a cancel or a new pending update while an
// update that can no longer be cancelled is applying.
func (s *Service) refuseWhileCommitted() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.committed {
		return nil
	}
	return fmt.Errorf("%w: %s is applying now and can no longer be cancelled", ErrBusy, s.target)
}

// claim takes the one applying slot, so the RPC path and the idle poll can
// never download over each other.
func (s *Service) claim(target string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.applying {
		return false
	}
	s.applying, s.phase, s.target = true, protocol.ServerUpdatePhasePreflight, target
	return true
}

func (s *Service) setPhase(phase string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase = phase
}

func (s *Service) release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.applying, s.committed, s.phase, s.target, s.applyRule = false, false, "", "", ""
	if s.unlock != nil {
		s.unlock()
		s.unlock = nil
	}
	if s.unbook != nil {
		s.unbook()
		s.unbook = nil
	}
	if s.reopen != nil {
		s.reopen()
		s.reopen = nil
	}
}

// startsBound is how long an update a member applies now waits for the
// launches and wakes that were under way when it committed. One that takes
// longer is cut by the restart.
const startsBound = 2 * time.Minute

// closeStarts stops launches and wakes being admitted and returns what the
// server is doing. A scheduled update closes them only while nothing is
// starting; one applied now closes them whatever is.
func (s *Service) closeStarts(ctx context.Context, force bool) domain.ServerBusy {
	if s.cfg.CloseStarts == nil {
		return s.busyNow(ctx)
	}
	busy, reopen := s.cfg.CloseStarts(ctx, force)
	s.mu.Lock()
	s.reopen, s.closedAt = reopen, time.Now()
	s.mu.Unlock()
	return busy
}

// awaitStarts waits until no launch or wake admitted before the update
// committed is still starting, and no longer than startsBound after
// admission closed.
func (s *Service) awaitStarts(ctx context.Context) {
	s.mu.Lock()
	deadline := s.closedAt.Add(startsBound)
	s.mu.Unlock()
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	for busy := s.busyNow(ctx); busy.Starting > 0 || busy.Unknown; busy = s.busyNow(ctx) {
		if !time.Now().Before(deadline) {
			slog.Warn("serverupdate: restarting with a session still starting", "starting", busy.Starting, "waited", startsBound)
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// restart re-executes the new binary in place. syscall.Exec keeps the PID
// and is what makes a foreground `aether-server serve` come back. Runs survive because the scheduler
// reattaches to live containers on boot; attached terminals and live syncs
// drop and reconnect. With Config.Drain the restart happens in
// cmd/aether-server once the server has closed, and under systemd it exits
// 75 instead of exec'ing.
func (s *Service) restart(ctx context.Context, pending store.PendingServerUpdate, rec *swapRecord) {
	s.setPhase(protocol.ServerUpdatePhaseRestarting)
	s.publish(ctx, pending.RequestedBy, events.ServerUpdateRestarting, pending.Version, "")
	argv := append([]string{s.self}, os.Args[1:]...)
	if s.cfg.Drain != nil {
		s.cfg.Drain(argv)
		return
	}
	if err := takeSnapshot(rec); err != nil {
		s.undo(ctx, pending, rec, err)
		return
	}
	err := s.cfg.Host.Exec(s.self, argv, os.Environ())
	if err == nil {
		// syscall.Exec never returns on success, so reaching here at all
		// means the process was not replaced, whatever the seam reported.
		err = errors.New("returned without replacing the process")
	}
	// Under systemd the unit can still be restarted onto the new binary,
	// whose own start decides whether it stays. Anywhere else nothing
	// will start it, so the swap is undone here.
	if s.cfg.Host.UnderSystemd() {
		slog.Error("serverupdate: re-exec failed, asking systemd to restart", "error", err)
		rerr := s.cfg.Host.Restart()
		if rerr == nil {
			return
		}
		err = fmt.Errorf("re-exec failed (%v) and systemctl restart failed: %w", err, rerr)
	} else {
		err = fmt.Errorf("re-exec %s: %w", s.self, err)
	}
	s.undo(ctx, pending, rec, err)
}

// undo restores the previous binaries after a restart that never reached
// the new one. Nothing migrated the database, so any snapshot is dropped.
func (s *Service) undo(ctx context.Context, pending store.PendingServerUpdate, rec *swapRecord, cause error) {
	detail := fmt.Sprintf("%v; restored %s", cause, rec.FromVersion)
	if err := restorePrevious(rec.Binaries); err != nil {
		detail = fmt.Sprintf("%v; restoring %s failed: %v", cause, rec.FromVersion, err)
	}
	if rec.Snapshot != "" {
		_ = os.Remove(rec.Snapshot)
		rec.Snapshot = ""
	}
	rec.Phase, rec.Error, rec.Recorded, rec.At = recordRolledBack, detail, true, s.cfg.Now().UTC()
	if err := saveRecord(s.cfg.StateDir, rec); err != nil {
		slog.Error("serverupdate: write the swap record", "error", err)
	}
	if pending.RequestedBy == ServerActor {
		if err := s.decline(ctx, selfupdate.Release{Version: rec.ToVersion, Build: rec.ToBuild, Hotfix: rec.ToHotfix}); err != nil {
			slog.Error("serverupdate: a rolled-back update stays eligible", "version", rec.ToVersion, "error", err)
		}
	}
	s.record(ctx, pending.Version, store.ServerUpdateRolledBack, detail, rec.Rule)
	s.release()
	s.publishRule(ctx, pending.RequestedBy, events.ServerUpdateRolledBack, pending.Version, detail, rec.Rule)
}

// record stores the attempt's outcome, which also clears the pending row.
func (s *Service) record(ctx context.Context, version, outcome, detail, rule string) {
	s.mu.Lock()
	s.retries = 0
	s.mu.Unlock()
	if err := s.cfg.Store.SetLastServerUpdate(ctx, store.ServerUpdateAttempt{
		Version: version,
		Outcome: outcome,
		Detail:  detail,
		Rule:    rule,
		At:      s.cfg.Now().UTC(),
	}); err != nil {
		slog.Error("serverupdate: record update outcome", "outcome", outcome, "error", err)
	}
}

func (s *Service) publish(ctx context.Context, actor domain.MemberID, phase events.ServerUpdatePhase, target, detail string) {
	s.publishRule(ctx, actor, phase, target, detail, s.rule(ctx, actor))
}

func (s *Service) publishRule(ctx context.Context, actor domain.MemberID, phase events.ServerUpdatePhase, target, detail, rule string) {
	publish(ctx, s.cfg.Store, s.cfg.Bus, events.ServerUpdatePayload{
		Phase: phase, Version: target, FromVersion: version.Version, ActorID: actor, Detail: detail, Rule: rule,
	})
}

// rule is the automatic-updates setting behind what the server does by
// itself, "" for a member's act: the one the update being applied was
// decided under, else the stored one, "" when it cannot be read.
func (s *Service) rule(ctx context.Context, actor domain.MemberID) string {
	if actor != ServerActor {
		return ""
	}
	s.mu.Lock()
	applying, rule := s.applying, s.applyRule
	s.mu.Unlock()
	if applying {
		return rule
	}
	state, err := s.cfg.Store.GetServerUpdate(ctx)
	if err != nil {
		return ""
	}
	return state.AutoUpdate
}

// publish stamps one phase into every workspace's timeline. A server
// update touches every workspace, and the timeline is per-workspace, so
// the act is attributed everywhere it is felt. A server with no workspaces
// yet has nowhere to record it; server.update_status still reports the
// phase.
func publish(ctx context.Context, st store.Store, bus events.Bus, payload events.ServerUpdatePayload) {
	workspaces, err := st.ListWorkspaces(ctx)
	if err != nil {
		slog.Warn("serverupdate: list workspaces for the update feed", "error", err)
		return
	}
	for _, ws := range workspaces {
		if _, perr := bus.Publish(ctx, events.Event{
			WorkspaceID: ws.ID,
			ActorID:     payload.ActorID,
			Payload:     payload,
		}); perr != nil {
			slog.Warn("serverupdate: publish update phase", "phase", payload.Phase, "workspace", ws.ID, "error", perr)
		}
	}
}
