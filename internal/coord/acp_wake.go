package coord

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const enhancedWakeTimeout = 20 * time.Second

// wakeSweepInterval bounds how long an idle Enhanced session waits for a
// wake it is owed when no event retries it.
const wakeSweepInterval = 30 * time.Second

// enhancedWakeRetries spaces the retries of a wake that admission refused,
// such as for busy run control, which announces no release.
var enhancedWakeRetries = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}

// SessionWaker prompts the agent sessions the server drives itself.
type SessionWaker interface {
	// Wakeable reports whether run's session takes a prompt now: an
	// enhanced session with no turn running and no prompt queued, a
	// Standard Codex terminal attached to its app-server, which takes one
	// mid-turn as a steer, or a Standard session woken by typing.
	Wakeable(run domain.RunID) bool
	// Wake hands the session prompt, and fails unless it is still
	// wakeable.
	Wake(ctx context.Context, run domain.RunID, prompt string) error
	// InTurn reports a wakeable session in a turn, which takes a prompt as
	// a steer.
	InTurn(run domain.RunID) bool
	// TypedWake reports a session whose wake is one line typed into its
	// terminal, which a draft in its input box is submitted with.
	TypedWake(run domain.RunID) bool
	// Printing reports a TypedWake session whose terminal printed too
	// recently to take the line: its agent is working.
	Printing(run domain.RunID) bool
}

// WakeIdle retries the run's owed wake: its hook observers rerun
// admission and a session the server drives is offered the prompt.
func (s *Service) WakeIdle(run domain.RunID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.offerWakeLocked(run)
}

func (s *Service) offerWakeLocked(run domain.RunID) {
	for waiter := range s.hookWaiters[run] {
		waiter.consumer = waiter.consumer || s.inboxConsumers[run] > 0
		waiter.signal()
	}
	s.wakeEnhancedLocked(run)
}

func (s *Service) sweepEnhancedWakes() {
	if s.cfg.Waker == nil || s.cfg.WakeAdmission == nil {
		return
	}
	ticker := time.NewTicker(s.cfg.wakeSweep)
	defer ticker.Stop()
	for {
		select {
		case <-s.serveCtx.Done():
			return
		case <-ticker.C:
		}
		s.mu.Lock()
		for key := range s.listeners {
			run := key.run
			if _, pending := s.enhancedSweeps[run]; pending {
				continue
			}
			s.enhancedSweeps[run] = struct{}{}
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				s.wakeEnhanced(run)
				s.mu.Lock()
				delete(s.enhancedSweeps, run)
				s.mu.Unlock()
			}()
		}
		s.mu.Unlock()
	}
}

// An agent waiting in aether-internal inbox takes new mail from that call.
func (s *Service) wakeEnhancedLocked(run domain.RunID) {
	if s.closed || s.cfg.Disabled || s.cfg.Waker == nil || s.cfg.WakeAdmission == nil || s.inboxConsumers[run] > 0 {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for _, delay := range enhancedWakeRetries {
			if !s.wakeEnhanced(run) {
				return
			}
			select {
			case <-s.serveCtx.Done():
				return
			case <-time.After(delay):
			}
		}
		s.wakeEnhanced(run)
	}()
}

// Each set of unread message IDs wakes at most once. retry means admission refused the wake while the session stayed
// idle, which no turn end will retry.
func (s *Service) wakeEnhanced(run domain.RunID) (retry bool) {
	mail, ok := s.cfg.Mail.(store.UnackedRunMessageIDsStore)
	if !ok || !s.cfg.Waker.Wakeable(run) || !s.enterRun(run) {
		return false
	}
	defer s.leaveRun(run)
	lock := s.enhancedWakeLock(run)
	lock.Lock()
	defer lock.Unlock()
	s.mu.Lock()
	opens := s.enhancedOpens[run]
	if refusal, ok := s.enhancedRefusals[run]; ok && refusal.opens != opens {
		delete(s.enhancedWoken, run)
		delete(s.enhancedRefusals, run)
	}
	s.mu.Unlock()
	ctx, cancel := s.wakeContext(s.serveCtx, run, enhancedWakeTimeout)
	defer cancel()
	ids, err := mail.ListUnackedRunMessageIDs(ctx, run, protocol.CoordMaxUnread)
	if err != nil {
		slog.Warn("coord: enhanced wake: list unread mail", "run", run, "error", err)
		return false
	}
	freshMail := s.unwoken(run, ids)
	// Like the hooks, tell only a working agent about overlapping edits, once
	// per set of them.
	var overlap string
	inTurn := s.cfg.Waker.InTurn(run)
	if inTurn {
		overlap = s.overlapState(ctx, run)
	}
	s.mu.Lock()
	if inTurn && overlap == "" {
		delete(s.enhancedOverlaps, run)
	}
	freshOverlap := overlap != "" && overlap != s.enhancedOverlaps[run]
	s.mu.Unlock()
	if !freshMail && !freshOverlap {
		return false
	}
	overlapSent := false
	typed := s.cfg.Waker.TypedWake(run)
	admit := s.cfg.WakeAdmission
	if typed {
		// A member in control may be typing a prompt the line would join.
		admit = s.cfg.ReminderAdmission
		if s.cfg.HoldWake != nil {
			// No line is typed while the agent prints, so a notice now is
			// one the member can only dismiss, and an agent with hooks is
			// handed the mail at their next boundary.
			if s.cfg.Waker.Printing(run) {
				return true
			}
			set := sha256.Sum256([]byte(strings.Join(ids, "\n")))
			unread := fmt.Sprintf("%d unread messages from other agents", len(ids))
			if len(ids) == 1 {
				unread = "1 unread message from another agent"
			}
			held, settled, holdErr := s.cfg.HoldWake(ctx, run, "mail-wake-"+hex.EncodeToString(set[:]),
				unread+". Cloudfield will type a line telling the agent to read its inbox. It waits while someone is typing in the terminal.")
			if holdErr != nil {
				slog.Debug("coord: typed wake not held for the member in control", "run", run, "error", holdErr)
				return s.cfg.Waker.Wakeable(run)
			}
			// A notice that protection cancels, or that outlives the
			// session's typed wake, leaves its mail owed.
			if settled {
				s.mu.Lock()
				s.markWokenLocked(run, ids)
				s.mu.Unlock()
			}
			if held || settled {
				return false
			}
		}
	}
	err = admit(ctx, run, func() error {
		// An agent waiting in aether-internal inbox takes the mail from that
		// call; the admission lock orders this against the wait's start.
		admission := s.inboxAdmissionLock(run)
		admission.Lock()
		defer admission.Unlock()
		s.mu.Lock()
		reading := s.inboxConsumers[run] > 0
		s.mu.Unlock()
		var prompt strings.Builder
		if len(ids) > 0 && !reading {
			prompt.WriteString(protocol.CoordInboxContext(len(ids)))
		}
		// The turn may have ended while admission waited.
		steers := s.cfg.Waker.InTurn(run)
		overlapSent = freshOverlap && steers
		if overlapSent {
			prompt.WriteString(protocol.CoordOverlapContext(overlap))
		}
		if prompt.Len() == 0 {
			return nil
		}
		if !steers && !typed {
			prompt.WriteString(protocol.CoordReportReminder)
		}
		// Admission may have spent ctx waiting for a lock; a turn that starts
		// but times out unconfirmed goes unrecorded, and its mail wakes again.
		promptCtx, cancel := s.wakeContext(s.serveCtx, run, enhancedWakeTimeout)
		defer cancel()
		return s.cfg.Waker.Wake(promptCtx, run, prompt.String())
	})
	// An agent that refused the prompt still had it, and would refuse the
	// same wake again at once.
	if err != nil && !errors.Is(err, domain.ErrPromptRefused) {
		slog.Debug("coord: enhanced wake suppressed", "run", run, "error", err)
		return s.cfg.Waker.Wakeable(run)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, refused := s.enhancedRefusals[run]; err != nil && !refused {
		s.enhancedRefusals[run] = wakeRefusal{opens: opens}
	}
	s.markWokenLocked(run, ids)
	if overlapSent {
		s.enhancedOverlaps[run] = overlap
	}
	return false
}

func (s *Service) markWokenLocked(run domain.RunID, ids []string) {
	woken := s.enhancedWoken[run]
	if woken == nil {
		woken = make(map[string]struct{}, len(ids))
		s.enhancedWoken[run] = woken
	}
	for _, id := range ids {
		woken[id] = struct{}{}
	}
}

// TypeHeldWake types the wake a notice held back (Config.HoldWake) into
// run's terminal, worded for the mail unread now. It reports false when
// nothing is left to wake: the agent read its mail, or the session takes no
// typed wake any more. The caller holds the run's control admission.
func (s *Service) TypeHeldWake(ctx context.Context, run domain.RunID) (bool, error) {
	mail, ok := s.cfg.Mail.(store.UnackedRunMessageIDsStore)
	if !ok || s.cfg.Disabled || s.cfg.Waker == nil || !s.cfg.Waker.TypedWake(run) || !s.enterRun(run) {
		return false, nil
	}
	defer s.leaveRun(run)
	ctx, cancel := s.wakeContext(ctx, run, enhancedWakeTimeout)
	defer cancel()
	admission := s.inboxAdmissionLock(run)
	admission.Lock()
	defer admission.Unlock()
	ids, err := mail.ListUnackedRunMessageIDs(ctx, run, protocol.CoordMaxUnread)
	if err != nil {
		return false, fmt.Errorf("coord: typed wake: list unread mail: %w", err)
	}
	s.mu.Lock()
	reading := s.inboxConsumers[run] > 0
	s.mu.Unlock()
	if len(ids) == 0 || reading {
		return false, nil
	}
	if err = s.cfg.Waker.Wake(ctx, run, protocol.CoordInboxContext(len(ids))); err != nil {
		return false, err
	}
	s.mu.Lock()
	s.markWokenLocked(run, ids)
	s.mu.Unlock()
	return true, nil
}

// overlapState names the peers and files the run overlaps, the state the
// hooks announce once per change.
func (s *Service) overlapState(ctx context.Context, run domain.RunID) string {
	active, err := s.radar.authorizedSet(ctx, run)
	if err != nil {
		slog.Debug("coord: enhanced wake: read overlaps", "run", run, "error", err)
		return ""
	}
	var overlap []string
	for _, p := range active {
		for _, file := range p.files {
			overlap = append(overlap, string(p.run)+":"+file)
		}
	}
	slices.Sort(overlap)
	return strings.Join(overlap, "\n")
}

// wakeRefusal is a wake the agent refused. It counts as delivered only to
// the opens sessions opened before it; a later session is woken for its mail.
type wakeRefusal struct {
	opens uint64
}

func (s *Service) EnhancedSessionOpened(run domain.RunID) {
	if s.cfg.Disabled || !s.enterRun(run) {
		return
	}
	defer s.leaveRun(run)
	s.mu.Lock()
	s.enhancedOpens[run]++
	// An agent restarted or restored may not have what it read before.
	delete(s.enhancedReads, run)
	s.mu.Unlock()
}

// turnReads are the unacknowledged messages inbox reads returned to a
// session the server drives. A read counts as the agent having its mail
// only once the turn it happened in ended normally: until then, and for a
// read outside a turn, the mail still wakes the session.
type turnReads struct {
	turn    bool
	pending map[string]struct{}
	taken   map[string]struct{}
}

// EnhancedTurnStarted records that a turn of run's agent began.
func (s *Service) EnhancedTurnStarted(run domain.RunID) {
	if s.cfg.Disabled || !s.enterRun(run) {
		return
	}
	defer s.leaveRun(run)
	s.mu.Lock()
	defer s.mu.Unlock()
	reads := s.enhancedReads[run]
	if reads == nil {
		reads = &turnReads{pending: map[string]struct{}{}, taken: map[string]struct{}{}}
		s.enhancedReads[run] = reads
	}
	reads.turn = true
}

// EnhancedTurnEnded records the end of a turn of run's agent; normal says
// it ended on its own, not in an error, a cancel or a limit.
func (s *Service) EnhancedTurnEnded(run domain.RunID, normal bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	reads := s.enhancedReads[run]
	if reads == nil {
		return
	}
	if normal && reads.turn {
		maps.Copy(reads.taken, reads.pending)
	}
	reads.turn = false
	clear(reads.pending)
}

// noteRead records the messages an inbox read returned during a turn.
func (s *Service) noteRead(run domain.RunID, msgs []protocol.CoordMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	reads := s.enhancedReads[run]
	if reads == nil || !reads.turn {
		return
	}
	for _, m := range msgs {
		reads.pending[m.ID] = struct{}{}
	}
}

func (s *Service) unwoken(run domain.RunID, ids []string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	woken := s.enhancedWoken[run]
	var taken map[string]struct{}
	if reads := s.enhancedReads[run]; reads != nil {
		taken = reads.taken
	}
	current := make(map[string]struct{}, len(ids))
	fresh := false
	for _, id := range ids {
		current[id] = struct{}{}
		_, prompted := woken[id]
		if _, read := taken[id]; !prompted && !read {
			fresh = true
		}
	}
	maps.DeleteFunc(taken, func(id string, _ struct{}) bool {
		_, unread := current[id]
		return !unread
	})
	for id := range woken {
		if _, ok := current[id]; !ok {
			delete(woken, id)
		}
	}
	if len(woken) == 0 {
		delete(s.enhancedWoken, run)
	}
	return fresh
}

func (s *Service) enhancedWakeLock(run domain.RunID) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	lock := s.enhancedWakeLocks[run]
	if lock == nil {
		lock = &sync.Mutex{}
		s.enhancedWakeLocks[run] = lock
	}
	return lock
}

// RemindReport hands an idle session the server drives prompt, the reminder
// to report the turn that just ended, under ReminderAdmission: a protected
// run, a child run a human holds or a run a member controls is not prompted.
func (s *Service) RemindReport(ctx context.Context, run domain.RunID, prompt string) error {
	if s.cfg.Disabled || s.cfg.Waker == nil || s.cfg.ReminderAdmission == nil {
		return errors.New("coord: report reminder: no agent waker")
	}
	if !s.enterRun(run) {
		return errors.New("coord: report reminder: the session is closing")
	}
	defer s.leaveRun(run)
	return s.cfg.ReminderAdmission(ctx, run, func() error { return s.cfg.Waker.Wake(ctx, run, prompt) })
}
