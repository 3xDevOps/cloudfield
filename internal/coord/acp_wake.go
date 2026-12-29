package coord

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const enhancedWakeTimeout = 20 * time.Second

// wakeSweepInterval bounds how long an idle Enhanced session waits for a
// wake it is owed when no event retries it.
const wakeSweepInterval = 30 * time.Second

// enhancedWakeRetries spaces the retries of a wake that admission refused,
// such as for busy run control, which announces no release.
var enhancedWakeRetries = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}

const maxWaitNotices = 4

// SessionWaker prompts the agent sessions the server drives itself.
type SessionWaker interface {
	// Wakeable reports whether run's session takes a prompt now: an
	// enhanced session with no turn running and no prompt queued, a
	// Standard Codex terminal attached to its app-server, which takes one
	// mid-turn as a steer, or a Standard session woken by typing.
	Wakeable(run domain.RunID) bool
	// Wake hands the session prompt, and fails unless it is still
	// wakeable. A session with no sandbox is built one first.
	Wake(ctx context.Context, run domain.RunID, prompt string) error
	// Sandbox reports run's sandbox: a wakeable session with none is one
	// the wake builds a sandbox for.
	Sandbox(run domain.RunID) protocol.RunSandbox
	// InTurn reports a wakeable session in a turn, which takes a prompt as
	// a steer.
	InTurn(run domain.RunID) bool
	// TypedWake reports a session whose wake is one line typed into its
	// terminal, which a draft in its input box is submitted with.
	TypedWake(run domain.RunID) bool
	// Printing reports a TypedWake session whose terminal printed too
	// recently to take the line: its agent is working.
	Printing(run domain.RunID) bool
	// AgentTurn names the turn in flight of run's Enhanced agent session:
	// when the session was opened, the agent's own ID of the conversation
	// and the turn's number. ok is false when none is in flight.
	AgentTurn(run domain.RunID) (opened time.Time, conversation string, turn int64, ok bool)
	// AgentTurnStop is the stop reason turn ended with in the session
	// opened at opened, ok false when that session is no longer the open
	// one or the turn has not ended.
	AgentTurnStop(run domain.RunID, opened time.Time, turn int64) (reason string, ok bool)
	// AgentConversation is the agent's own ID of run's conversation, which
	// a resume keeps and a conversation started anew replaces.
	AgentConversation(run domain.RunID) string
	// ProviderRefused is how many turns in a row the model provider refused
	// in run and since when mail starts none in it, zero while mail does.
	ProviderRefused(run domain.RunID) (turns int, since time.Time)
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
	ticker := time.NewTicker(s.cfg.WakeSweep)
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
				s.steerEnhancedOverlap(run)
				s.mu.Lock()
				delete(s.enhancedSweeps, run)
				s.mu.Unlock()
			}()
		}
		s.mu.Unlock()
	}
}

// An agent waiting in cloudfield-internal inbox takes new mail from that call.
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
	var read map[string]struct{}
	// A full inbox refuses new mail, child reports included, so only a wake
	// for the mail already read can get it acknowledged.
	if len(ids) < protocol.CoordMaxUnread {
		read = s.readInTurn(run)
	}
	quietIDs, err := s.quietMail(ctx, run, ids)
	if err != nil {
		slog.Warn("coord: enhanced wake: list quiet mail", "run", run, "error", err)
		return false
	}
	loud, quiet := s.unwoken(run, ids, read, quietIDs)
	// Like the hooks, tell only a working agent about overlapping edits, once
	// per set of them.
	var overlap string
	inTurn := s.cfg.Waker.InTurn(run)
	// Quiet mail starts no turn: only a turn in flight takes it, as a steer.
	freshMail := loud || quiet && inTurn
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
	// Mail left to a reader stays owed: the reader may leave without it.
	// So does quiet mail whose turn ended while admission waited: the next
	// turn takes it.
	reading, quietHeld, clears := false, false, uint64(0)
	err = admit(ctx, run, func() error {
		// An agent waiting in cloudfield-internal inbox takes the mail from that
		// call; the admission lock orders this against the wait's start.
		admission := s.inboxAdmissionLock(run)
		admission.Lock()
		defer admission.Unlock()
		s.mu.Lock()
		reading, clears = s.inboxConsumers[run] > 0, s.enhancedClears[run]
		s.mu.Unlock()
		var prompt strings.Builder
		// The turn may have ended while admission waited, and a success
		// reported in it made a subsession's mail quiet.
		steers := s.cfg.Waker.InTurn(run)
		if loud {
			quietNow, quietErr := s.quietMail(ctx, run, ids)
			if quietErr != nil {
				return quietErr
			}
			loud, quiet = s.unwoken(run, ids, read, quietNow)
		}
		quietHeld = quiet && !loud && !steers
		if len(ids) > 0 && !reading && !quietHeld {
			prompt.WriteString(protocol.CoordInboxContext(len(ids)))
			// A typed wake is one line.
			if waits, ok := s.cfg.Mail.(store.UnackedWaitNoticesStore); ok && !typed {
				notices, listErr := waits.ListUnackedWaitNotices(ctx, run, maxWaitNotices)
				if listErr != nil {
					slog.Warn("coord: enhanced wake: list wait notices", "run", run, "error", listErr)
				}
				for _, n := range notices {
					prompt.WriteString(protocol.CoordWaitContext(n.Wait, n.Read, s.now().Sub(n.CreatedAt)))
				}
			}
		}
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
		if !loud || reading {
			return s.cfg.Waker.Wake(domain.WithSteerOnly(promptCtx), run, prompt.String())
		}
		return s.wakeForMail(promptCtx, run, ids, func() error {
			return s.cfg.Waker.Wake(promptCtx, run, prompt.String())
		})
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
	// Refusals that ended since the prompt may have refused its turn too, so
	// its mail stays owed, at worst to be announced twice.
	if !reading && !quietHeld && s.enhancedClears[run] == clears {
		s.markWokenLocked(run, ids)
	}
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
	quiet, err := s.quietMail(ctx, run, ids)
	if err != nil {
		return false, fmt.Errorf("coord: typed wake: list quiet mail: %w", err)
	}
	// Quiet mail alone is typed no line: it starts no turn.
	if len(ids) == len(quiet) || reading {
		return false, nil
	}
	if err = s.wakeForMail(ctx, run, ids, func() error {
		return s.cfg.Waker.Wake(ctx, run, protocol.CoordInboxContext(len(ids)))
	}); err != nil {
		return false, err
	}
	s.mu.Lock()
	s.markWokenLocked(run, ids)
	s.mu.Unlock()
	return true, nil
}

// overlapState uses the same warnings as the native hooks. Avoid loading
// any session details on the sweep's common path, with no overlapping work.
func (s *Service) overlapState(ctx context.Context, run domain.RunID) string {
	active, err := s.radar.authorizedSet(ctx, run)
	if err != nil {
		slog.Debug("coord: enhanced wake: read overlaps", "run", run, "error", err)
		return ""
	}
	alerts, pending := s.overlapAlerts(ctx, run, active)
	if pending {
		s.mu.Lock()
		previous := s.enhancedOverlaps[run]
		s.mu.Unlock()
		if protocol.KnownOverlaps(alerts, previous) {
			return previous
		}
	}
	return protocol.CoordOverlapState(alerts)
}

// wakeRefusal is a wake the agent refused. It counts as delivered only to
// the opens sessions opened before it; a later session is woken for its mail.
type wakeRefusal struct {
	opens uint64
}

// EnhancedWakeEnded records a sign-in refusal even after the agent streamed
// a reply. A successful wake can have begun admission in the old opening
// but reached the replacement: its delivery supersedes the old refusal.
func (s *Service) EnhancedWakeEnded(run domain.RunID, refused bool) {
	if s.cfg.Disabled || !s.enterRun(run) {
		return
	}
	defer s.leaveRun(run)
	s.mu.Lock()
	defer s.mu.Unlock()
	if refused {
		s.enhancedRefusals[run] = wakeRefusal{opens: s.enhancedOpens[run]}
	} else {
		delete(s.enhancedRefusals, run)
	}
}

func (s *Service) EnhancedSessionOpened(run domain.RunID) {
	if s.cfg.Disabled || !s.enterRun(run) {
		return
	}
	defer s.leaveRun(run)
	s.mu.Lock()
	s.enhancedOpens[run]++
	s.mu.Unlock()
}

// MailOwedAgain forgets which unread mail run was woken for: the model
// provider refused the turns those wakes started. It takes no
// enhancedWakeLock, which a wake holds while it waits for locks the caller
// may have; the count it moves keeps such a wake from marking its mail.
func (s *Service) MailOwedAgain(run domain.RunID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.enhancedWoken, run)
	s.enhancedClears[run]++
}

// TellRefusedSenders tells each session whose mail run has not read that the
// model provider refused run's last turns, once for each since. One whose
// owner no longer reaches run's workspace is not told.
func (s *Service) TellRefusedSenders(ctx context.Context, run domain.RunID, turns int, since time.Time) error {
	mail, ok := s.cfg.Mail.(store.UnreadSendersStore)
	if !ok {
		return nil
	}
	senders, err := mail.ListUnreadSenders(ctx, run)
	if err != nil {
		return err
	}
	self, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return err
	}
	body := fmt.Sprintf("Session %s could not read your message: the model provider refused its last %d turns.", run, turns)
	var errs []error
	for _, sender := range senders {
		from, err := s.cfg.Store.GetRun(ctx, sender)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if s.reachable(ctx, protocol.MethodCoordSend, from, self) != nil {
			continue
		}
		// A sender that ended reads no mail.
		if _, err := s.notifyRun(ctx, run, sender, "", body, "", "provider-refused:"+since.UTC().Format(time.RFC3339Nano)+":"+string(sender), true, true, nil); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// unwoken reports whether ids holds mail the session was neither prompted
// for nor has read: loud for mail that wakes, quiet for mail in quietIDs.
func (s *Service) unwoken(run domain.RunID, ids []string, read, quietIDs map[string]struct{}) (loud, quiet bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	woken := s.enhancedWoken[run]
	current := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		current[id] = struct{}{}
		_, prompted := woken[id]
		if _, taken := read[id]; prompted || taken {
			continue
		}
		if _, ok := quietIDs[id]; ok {
			quiet = true
		} else {
			loud = true
		}
	}
	for id := range woken {
		if _, ok := current[id]; !ok {
			delete(woken, id)
		}
	}
	if len(woken) == 0 {
		delete(s.enhancedWoken, run)
	}
	return loud, quiet
}

// wakeForMail starts run's turn for ids, its unread mail, with wake, and
// has the scheduler set a success that stands aside when that mail reopens
// it. Mail that cannot be told apart does.
func (s *Service) wakeForMail(ctx context.Context, run domain.RunID, ids []string, wake func() error) error {
	reopens, err := s.reopens(ctx, run, ids)
	if err != nil {
		slog.Warn("coord: read whether mail reopens a session", "run", run, "error", err)
		reopens = true
	}
	sent := s.now()
	err = wake()
	// An agent that refused the prompt still had it.
	if reopens && (err == nil || errors.Is(err, domain.ErrPromptRefused)) {
		s.reopen(run, sent)
	}
	if !reopens && err == nil && s.cfg.KeepSuccess != nil {
		if keepErr := s.cfg.KeepSuccess(run, sent); keepErr != nil {
			slog.Warn("coord: keep a success through a notice's turn", "run", run, "error", keepErr)
		}
	}
	return err
}

// reopens reports whether ids, mail to run, put it back to work: any mail
// does unless its success stands.
func (s *Service) reopens(ctx context.Context, run domain.RunID, ids []string) (bool, error) {
	mail, ok := s.cfg.Mail.(store.ReopeningRunMessageIDsStore)
	if !ok || s.cfg.SuccessStands == nil || !s.cfg.SuccessStands(ctx, run) {
		return true, nil
	}
	found, err := mail.ListReopeningRunMessageIDs(ctx, ids)
	return len(found) > 0, err
}

func (s *Service) reopen(run domain.RunID, sent time.Time) {
	if s.cfg.Reopen == nil {
		return
	}
	if err := s.cfg.Reopen(run, sent); err != nil {
		slog.Warn("coord: reopen a session whose success stood", "run", run, "error", err)
	}
}

// quietMail is those of ids, mail to run, that start no turn now. Mail that
// waits while run's success stands wakes it once that success no longer
// does, so it is asked at each wake, not when the mail is stored. A full
// inbox refuses new mail, questions included, so its mail waits for no
// success: a turn has to read it.
func (s *Service) quietMail(ctx context.Context, run domain.RunID, ids []string) (map[string]struct{}, error) {
	mail, ok := s.cfg.Mail.(store.QuietRunMessageIDsStore)
	if !ok || len(ids) == 0 {
		return nil, nil
	}
	stands := len(ids) < protocol.CoordMaxUnread && s.cfg.SuccessStands != nil && s.cfg.SuccessStands(ctx, run)
	return mail.ListQuietRunMessageIDs(ctx, ids, stands)
}

// wakingMail is run's unread mail that may start a turn: all of it but the
// quiet mail.
func (s *Service) wakingMail(ctx context.Context, run domain.RunID) ([]string, error) {
	ids, err := s.cfg.Mail.(store.UnackedRunMessageIDsStore).ListUnackedRunMessageIDs(ctx, run, protocol.CoordMaxUnread)
	if err != nil {
		return nil, err
	}
	quiet, err := s.quietMail(ctx, run, ids)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(ids, func(id string) bool {
		_, ok := quiet[id]
		return ok
	}), nil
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

// turnRead is the batch the latest inbox read returned to a session the
// server drives, and the turn of its agent the read happened in. The batch
// counts as read, and no longer wakes the session, once that turn ended with
// end_turn in the agent session it ran in and while the agent keeps that
// conversation: until then, and whenever any of it cannot be shown, the
// mail still wakes the session.
type turnRead struct {
	ids          map[string]struct{}
	opened       time.Time
	conversation string
	turn         int64
	// written is set once the read's response was written to the agent.
	written bool
	// settled is set once the turn's end was read; normal is whether it
	// ended with end_turn.
	settled, normal bool
}

// noteRead records the batch an inbox read returns with begun, the turn of
// run's agent in flight when the read began, the zero turn when none was.
// Every read acknowledges the batch before it, so only the latest matters.
func (s *Service) noteRead(ctx context.Context, run domain.RunID, begun turnRead, msgs []protocol.CoordMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(msgs) == 0 {
		delete(s.enhancedReads, run)
		return
	}
	begun.ids = make(map[string]struct{}, len(msgs))
	for _, m := range msgs {
		begun.ids[m.ID] = struct{}{}
	}
	s.enhancedReads[run] = &begun
	if noted, ok := ctx.Value(notedRead{}).(**turnRead); ok {
		*noted = &begun
	}
}

// notedRead is the context key of the slot a socket request offers for the
// read its inbox call records.
type notedRead struct{}

// ConversationCleared forgets what run's agent read: it started a new
// conversation under the session ID it had.
func (s *Service) ConversationCleared(run domain.RunID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.enhancedReads, run)
}

// turnBegun names the turn of run's agent in flight, the zero value when
// none is.
func (s *Service) turnBegun(run domain.RunID) turnRead {
	if s.cfg.Waker == nil {
		return turnRead{}
	}
	opened, conversation, turn, ok := s.cfg.Waker.AgentTurn(run)
	if !ok {
		return turnRead{}
	}
	return turnRead{opened: opened, conversation: conversation, turn: turn}
}

// readWritten marks noted, the read a request recorded, as having reached
// the agent, if it is still run's latest and the turn it began in is still
// the one in flight.
func (s *Service) readWritten(run domain.RunID, noted *turnRead) {
	now := s.turnBegun(run)
	s.mu.Lock()
	defer s.mu.Unlock()
	read := s.enhancedReads[run]
	switch {
	case read != noted:
	case now.turn == read.turn && now.opened.Equal(read.opened) && now.conversation == read.conversation:
		read.written = true
	default:
		delete(s.enhancedReads, run)
	}
}

// readInTurn is the mail run's agent read in a turn that ended normally.
func (s *Service) readInTurn(run domain.RunID) map[string]struct{} {
	s.mu.Lock()
	read := s.enhancedReads[run]
	var pending turnRead
	if read != nil {
		pending = *read
	}
	s.mu.Unlock()
	if read == nil || !pending.written {
		return nil
	}
	if !pending.settled {
		reason, ended := s.cfg.Waker.AgentTurnStop(run, pending.opened, pending.turn)
		if !ended {
			return nil
		}
		s.mu.Lock()
		// A later read replaced the record meanwhile.
		if s.enhancedReads[run] == read {
			read.settled, read.normal = true, reason == "end_turn"
		}
		s.mu.Unlock()
		pending.normal = reason == "end_turn"
	}
	if !pending.normal || s.cfg.Waker.AgentConversation(run) != pending.conversation {
		return nil
	}
	return pending.ids
}
