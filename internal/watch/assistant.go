package watch

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// AssistantNotice is a notice of a watch the assistant created, for its
// owner's assistant conversation.
type AssistantNotice struct {
	WatchID     string
	WorkspaceID domain.WorkspaceID
	TargetKind  string
	RunID       domain.RunID
	Condition   string
	Key         string
	Title       string
	Body        string
	Link        string
	WatchLink   string
}

// ErrNotAnnounced is a notice written into the conversation whose toast
// could not be raised; it is recorded delivered, with the reason.
var ErrNotAnnounced = errors.New("written to the conversation, but its toast was not raised")

// Assistant writes notices into a member's assistant conversation.
type Assistant interface {
	Transcribe(ctx context.Context, member domain.MemberID, n AssistantNotice) error
}

// UseAssistant has the notices of watches whose source is the assistant
// written into their owner's assistant conversation. Call it before Start.
func (s *Service) UseAssistant(a Assistant) { s.assistant = a }

// followKeyPrefix starts the idempotency key of every watch Follow makes.
const followKeyPrefix = protocol.WatchServerKeyPrefix

// Follow watches run for member on the assistant's behalf, on the run's
// default conditions: one assistant watch per member and run, returned as
// it stands, paused or not, when there is one, and renewed if it expired.
// A run relaunched after its watch was done gets a new watch, keyed by the
// one before, since a done watch never announces the same end twice. A
// need the run stands in now is taken as seen: the assistant just launched
// the run or wrote to it, so only the next one is news. A live assistant
// watch on the run's default conditions without the key, such as one
// aether_watch made an assistant watch, is that watch too.
//
// On the member's own live run in a workspace where their grant observes,
// the watch is held: followGranted keeps its expiry DefaultExpiry ahead
// until that stops holding, and a renewal does not take the run's need as
// seen. A new held watch does, since the session's own notification
// already told the member; the needs it takes as seen are recorded as
// events here instead.
func (s *Service) Follow(ctx context.Context, member domain.MemberID, run domain.RunID) (protocol.WatchResult, error) {
	r, held, err := s.granted(ctx, member, run)
	if err != nil {
		return protocol.WatchResult{}, err
	}
	res, err := s.follow(ctx, member, run, held)
	if err != nil || !held || res.Watch.State == protocol.WatchDone {
		return res, err
	}
	if err = s.store.HoldWatch(ctx, res.Watch.ID); err != nil {
		return protocol.WatchResult{}, err
	}
	if err = s.recordNeeds(ctx, member, r); err != nil {
		return protocol.WatchResult{}, err
	}
	return res, nil
}

func (s *Service) follow(ctx context.Context, member domain.MemberID, run domain.RunID, held bool) (protocol.WatchResult, error) {
	conditions, err := s.normalize(protocol.WatchTargetRun, nil)
	if err != nil {
		return protocol.WatchResult{}, err
	}
	watches, err := s.store.ListWatches(ctx, store.WatchFilter{MemberID: member, TargetKind: protocol.WatchTargetRun, RunID: run})
	if err != nil {
		return protocol.WatchResult{}, err
	}
	if i := slices.IndexFunc(watches, func(w *store.Watch) bool {
		return w.Source == protocol.WatchSourceAssistant && slices.Equal(w.Conditions, conditions) &&
			w.State != protocol.WatchDone && w.State != protocol.WatchExpired
	}); i >= 0 {
		return s.result(ctx, watches[i])
	}
	key := followKeyPrefix + string(run)
	for {
		res, err := s.create(ctx, member, protocol.WatchCreateParams{
			Target:         protocol.WatchTarget{Kind: protocol.WatchTargetRun, RunID: string(run)},
			Source:         protocol.WatchSourceAssistant,
			IdempotencyKey: key,
		}, true)
		if err != nil {
			return res, err
		}
		switch {
		case res.Watch.Source != protocol.WatchSourceAssistant:
			// A watch another client made under this key stays its own.
			key = followKeyPrefix + string(run) + "|" + res.Watch.ID
			continue
		case res.Watch.State == protocol.WatchExpired:
			return s.renew(ctx, member, res.Watch.ID, !held)
		case res.Watch.State == protocol.WatchDone:
			r, err := s.store.GetRun(ctx, run)
			if err != nil {
				return protocol.WatchResult{}, fmt.Errorf("session %s: %w", run, err)
			}
			if r.Status.Final() {
				return res, nil
			}
			key = followKeyPrefix + string(run) + "|" + res.Watch.ID
			continue
		}
		return res, nil
	}
}

// renew restarts member's expired assistant watch id for DefaultExpiry,
// with baseline taking the need its run stands in now as seen, as a new
// watch would.
func (s *Service) renew(ctx context.Context, member domain.MemberID, id string, baseline bool) (protocol.WatchResult, error) {
	for range 4 {
		w, err := s.owned(ctx, member, id)
		if err != nil {
			return protocol.WatchResult{}, err
		}
		if w.State != protocol.WatchExpired {
			return s.result(ctx, w)
		}
		now := s.now()
		w.State, w.EndedAt, w.UpdatedAt, w.ExpiresAt, w.NextCheckAt = protocol.WatchActive, nil, now, now.Add(DefaultExpiry), &now
		if baseline {
			if err = s.baseline(ctx, w); err != nil {
				return protocol.WatchResult{}, err
			}
		}
		err = s.store.UpdateWatch(ctx, w)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		if err != nil {
			return protocol.WatchResult{}, err
		}
		return s.settled(context.WithoutCancel(ctx), w.ID)
	}
	return protocol.WatchResult{}, fmt.Errorf("watch %s: changed by every concurrent update", id)
}

// baseline records the need w's target stands in now as already fired.
func (s *Service) baseline(ctx context.Context, w *store.Watch) error {
	r, err := s.read(ctx, w, protocol.WatchObserved{})
	if err != nil {
		return err
	}
	if w.Fired == nil {
		w.Fired = map[string]string{}
	}
	var keys []string
	for _, n := range r.notices {
		if n.Condition == protocol.WatchNeedsYou {
			keys = append(keys, n.Key)
		}
	}
	if len(keys) > 0 {
		w.Fired[protocol.WatchNeedsYou] = strings.Join(keys, firedSep)
	}
	return nil
}

// ownerPushed reports whether internal/push already pushes n to w's owner
// as the run's own notification. The owner of a run is
// pushed what push.needOf finds: every need of it, a reported success
// while it waits for review and a failure nobody has seen, so only its
// other ends are news to their devices. A success the owner already put
// off or accepted, or a subsession's outcome, is not pushed by the run. Push, started before the watch
// service, does not announce a standing entered before it started, which
// a watch evaluated on recovery then pushes itself.
func ownerPushed(w *store.Watch, run *domain.Run, n Notice, started time.Time) bool {
	if run == nil || run.MemberID != w.MemberID {
		return false
	}
	if strings.HasPrefix(n.Key, "input:") {
		return true
	}
	if run.StatusChangedAt != nil && run.StatusChangedAt.Before(started) {
		return false
	}
	switch n.Condition {
	case protocol.WatchNeedsYou:
		return true
	case protocol.WatchFinished:
		return !run.OutcomeHeld() && (strings.HasPrefix(n.Key, "reported|") && run.Review == domain.ReviewReady || n.Key == "failed" && run.OutcomeUnseen)
	}
	return false
}

// deliverAssistant writes the pending assistant notices, each member's in
// order on a goroutine of its own, so one member's busy conversation does
// not hold back another's. The list is read under amu, so a notice a
// member's goroutine is writing is either still owned by it or already
// recorded.
func (s *Service) deliverAssistant(ctx context.Context) {
	if s.assistant == nil {
		return
	}
	s.amu.Lock()
	defer s.amu.Unlock()
	byMember, order, err := s.pendingAssistant(ctx)
	if err != nil {
		return
	}
	for _, member := range order {
		if s.transcribing[member] {
			continue
		}
		s.transcribing[member] = true
		notes := byMember[member]
		s.wg.Go(func() {
			for {
				for _, n := range notes {
					if err := s.transcribe(ctx, n); err != nil {
						if ctx.Err() == nil {
							slog.Warn("watch: record an assistant delivery", "notification", n.ID, "error", err)
						}
						s.amu.Lock()
						delete(s.transcribing, member)
						s.amu.Unlock()
						return
					}
				}
				s.amu.Lock()
				byMember, _, err := s.pendingAssistant(ctx)
				if notes = byMember[member]; err != nil || len(notes) == 0 {
					delete(s.transcribing, member)
					s.amu.Unlock()
					return
				}
				s.amu.Unlock()
			}
		})
	}
}

// pendingAssistant is the pending assistant notices by member, and the
// members in the order of their oldest.
func (s *Service) pendingAssistant(ctx context.Context) (map[domain.MemberID][]*store.WatchNotification, []domain.MemberID, error) {
	pending, err := s.store.PendingWatchAssistantNotices(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("watch: list pending assistant notices", "error", err)
		}
		return nil, nil, err
	}
	byMember := map[domain.MemberID][]*store.WatchNotification{}
	var order []domain.MemberID
	for _, n := range pending {
		if byMember[n.MemberID] == nil {
			order = append(order, n.MemberID)
		}
		byMember[n.MemberID] = append(byMember[n.MemberID], n)
	}
	return byMember, order, nil
}

// transcribe writes n into its owner's assistant conversation and records
// the result, even when ctx ended after the write. A notice cut short by
// shutdown stays pending for the next start, and one of a paused watch
// until it is resumed.
func (s *Service) transcribe(ctx context.Context, n *store.WatchNotification) error {
	w, err := s.store.GetWatch(ctx, n.WatchID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if w.State == protocol.WatchPaused {
		return nil
	}
	st, err := s.store.AssistantSettings(ctx, n.MemberID)
	if err != nil {
		return err
	}
	if st.Off {
		err = errAssistantOff
	} else if err = s.allowed(ctx, w); err == nil {
		title, body := s.carriedNotice(ctx, carry.Viewer{Member: n.MemberID}, w, w.TargetTitle, n.Body)
		err = s.assistant.Transcribe(ctx, n.MemberID, AssistantNotice{
			WatchID: w.ID, WorkspaceID: w.WorkspaceID, TargetKind: w.TargetKind, RunID: w.RunID,
			Condition: n.Condition, Key: n.Key, Title: title, Body: body, Link: n.Link, WatchLink: WatchLink(w.ID),
		})
	} else if !errors.Is(err, errRevoked) {
		return err
	}
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	d := store.WatchDelivery{Channel: protocol.WatchChannelAssistant, Status: protocol.WatchStatusDelivered, At: s.now()}
	switch {
	case errors.Is(err, ErrNotAnnounced):
		d.Detail = err.Error()
	case errors.Is(err, errAssistantOff):
		d.Status, d.Detail = protocol.WatchStatusSkipped, err.Error()
	case err != nil:
		d.Status, d.Detail = protocol.WatchStatusFailed, err.Error()
	}
	if err := s.store.SetWatchDelivery(ctx, n.ID, d); err != nil {
		return err
	}
	s.changed(ctx, w, "")
	return nil
}

// errAssistantOff skips writing a notice that was pending when its member
// turned the assistant off.
var errAssistantOff = errors.New("the assistant is off: turn on Settings → Assistant → Use the Assistant")

// pausedForAssistant drops notes of a watch the assistant made while its
// member has the assistant off: no notice is recorded, written, shown or
// pushed. Their keys still count as fired, so turning the assistant on
// again delivers nothing that happened while it was off.
func (s *Service) pausedForAssistant(ctx context.Context, w *store.Watch, notes []*store.WatchNotification) ([]*store.WatchNotification, error) {
	if len(notes) == 0 {
		return notes, nil
	}
	if off, err := s.assistantPaused(ctx, w); err != nil || off {
		return nil, err
	}
	return notes, nil
}

// assistantPaused is whether w is a watch the assistant made, not one its
// member made and the assistant adopted, and its member has the assistant
// off.
func (s *Service) assistantPaused(ctx context.Context, w *store.Watch) (bool, error) {
	if w.Source != protocol.WatchSourceAssistant || w.Adopted {
		return false, nil
	}
	st, err := s.store.AssistantSettings(ctx, w.MemberID)
	if err != nil {
		return false, fmt.Errorf("watch %s: %w", w.ID, err)
	}
	return st.Off, nil
}

// carriedNotice is a notice's title and body as reader, an agent, reads
// them: of a run a carried session outside reader's tree runs, its title
// as carry.Reads.Title reads it and the line in place of the body, which
// may hold what the session wrote.
func (s *Service) carriedNotice(ctx context.Context, reader carry.Viewer, w *store.Watch, title, body string) (string, string) {
	if w.TargetKind != protocol.WatchTargetRun {
		return title, body
	}
	reads := s.carried.Reads(reader)
	if line := reads.Line(ctx, w.RunID); line != "" {
		title, _ = reads.Title(ctx, w.RunID, title)
		return title, line
	}
	return title, body
}
