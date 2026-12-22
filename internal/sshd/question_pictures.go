package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/contain"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// judgePictures refuses an answer that picks an option every picture of
// which has expired, and otherwise returns, once each, the revisions of
// the option's verified pictures that have not expired: an answer records
// the asking session's checkout, and marks by them, only when there is
// one. It reads the question again and judges
// only an answer the question would take: an option of the version it is
// at, named explicitly, that is not a replay, to a question open, or
// defaulted while its session is live. Every other answer is left to
// question.answer's own refusals.
func (s *Server) judgePictures(ctx context.Context, svc QuestionService, a store.QuestionAnswer) (live []string, perr *protocol.Error) {
	if a.OptionID == "" || a.Version == 0 {
		return nil, nil
	}
	q, err := svc.Question(ctx, a.ID)
	if err != nil {
		return nil, rpcError(err)
	}
	if a.Version != q.Version || (a.Key != "" && a.Key == q.AnswerKey) {
		return nil, nil
	}
	takes, err := s.takesAnswer(ctx, q)
	if err != nil {
		return nil, rpcError(err)
	}
	if !takes {
		return nil, nil
	}
	i := slices.IndexFunc(q.Options, func(o store.QuestionOption) bool { return o.ID == a.OptionID })
	if i < 0 || len(q.Options[i].Pictures) == 0 {
		return nil, nil
	}
	option := slices.Clone(q.Options[i : i+1])
	option[0].Pictures = slices.Clone(option[0].Pictures)
	if err = s.markExpiredPictures(ctx, q, option, map[string]bool{}); err != nil {
		return nil, rpcError(err)
	}
	for _, p := range option[0].Pictures {
		if !p.Expired && p.Verified && !slices.Contains(live, p.Revision) {
			live = append(live, p.Revision)
		}
	}
	if live != nil || slices.ContainsFunc(option[0].Pictures, func(p store.QuestionPicture) bool { return !p.Expired }) {
		return live, nil
	}
	data, _ := json.Marshal(protocol.QuestionRefusal{Reason: protocol.ErrorReasonPicturesExpired, Version: q.Version, State: q.State})
	return nil, &protocol.Error{Code: protocol.CodeConflict, Data: data, Message: fmt.Sprintf(
		"%s: every picture of option %s has expired; ask the session for new pictures, or answer in words",
		protocol.MethodQuestionAnswer, a.OptionID)}
}

// takesAnswer reports whether q would record an answer now: its workspace
// has questions on, and it is open while its session is live or, for mail,
// while that session is an ended attached subsession whose parent is live,
// or it is defaulted while its session is live.
func (s *Server) takesAnswer(ctx context.Context, q *store.Question) (bool, error) {
	if q.State != protocol.QuestionOpen && q.State != protocol.QuestionDefaulted {
		return false, nil
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, q.WorkspaceID)
	if err != nil || !ws.Questions {
		return false, err
	}
	run, err := s.cfg.Store.GetRun(ctx, q.RunID)
	if err != nil || !run.Status.Terminal() {
		return err == nil, err
	}
	if q.State == protocol.QuestionDefaulted || q.Source == store.QuestionFromNeedsInput || !run.OutcomeHeld() {
		return false, nil
	}
	parent, err := s.cfg.Store.GetRun(ctx, run.ParentRunID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil && !parent.Status.Terminal(), err
}

// markExpiredPictures marks each picture of q's options whose packet is
// gone or past its expiry; only q's session's packets in its workspace
// count. expired holds what it read, so a reply reads each packet once.
func (s *Server) markExpiredPictures(ctx context.Context, q *store.Question, options []store.QuestionOption, expired map[string]bool) error {
	now := time.Now()
	for i := range options {
		for j := range options[i].Pictures {
			p := &options[i].Pictures[j]
			key := string(q.RunID) + "/" + p.PacketID
			gone, read := expired[key]
			if !read {
				packet, err := s.cfg.Store.GetRunEvidencePacket(ctx, q.WorkspaceID, q.RunID, p.PacketID)
				if err != nil && !errors.Is(err, store.ErrNotFound) {
					return err
				}
				gone = err != nil || packet == nil || packet.Expired(now)
				expired[key] = gone
			}
			p.Expired = gone
		}
	}
	return nil
}

// assistantPictures leaves out, for the Assistant, the reference of each
// picture of options taken in a desktop preview: the Assistant reads only
// the server browser. The picture stays listed, so its question stays one
// a person answers.
func (s *Server) assistantPictures(ctx context.Context, q *store.Question, options []store.QuestionOption) error {
	if !fromAssistant(ctx) {
		return nil
	}
	packets := map[string]*store.EvidencePacket{}
	for i := range options {
		for j := range options[i].Pictures {
			p := &options[i].Pictures[j]
			packet, read := packets[p.PacketID]
			if !read {
				var err error
				packet, err = s.cfg.Store.GetRunEvidencePacket(ctx, q.WorkspaceID, q.RunID, p.PacketID)
				if err != nil && !errors.Is(err, store.ErrNotFound) {
					return err
				}
				packets[p.PacketID] = packet
			}
			if packet != nil && slices.ContainsFunc(packet.Captures, func(c store.DevelopmentArtifact) bool {
				return c.ID == p.ArtifactID && scheduler.PreviewCapture(c)
			}) {
				*p = store.QuestionPicture{Viewport: p.Viewport, Caption: p.Caption, Alt: p.Alt, Expired: p.Expired}
			}
		}
	}
	return nil
}

type checkoutObserver interface {
	ObserveRun(ctx context.Context, run domain.RunID) (gitengine.CheckoutObservation, error)
}

const (
	// observeTimeout bounds one checkout read attention.list starts.
	observeTimeout = 2 * time.Second
	// listObserveBudget bounds what one attention.list waits for reads.
	listObserveBudget = time.Second
	// revisionFresh is how long attention.list reuses a read.
	revisionFresh = 5 * time.Second
)

// observe reads run's checkout now; known is false when it could not be
// read.
func (s *Server) observe(ctx context.Context, run domain.RunID) (seen gitengine.CheckoutObservation, known bool) {
	observer, ok := s.cfg.Git.(checkoutObserver)
	if !ok {
		return seen, false
	}
	bounded, cancel := context.WithTimeout(ctx, observeTimeout)
	defer cancel()
	seen, err := observer.ObserveRun(bounded, run)
	return seen, err == nil
}

// shownObservation is the newest reading of run's checkout kept for a
// Needs you list that equals shown.
func (s *Server) shownObservation(run domain.RunID, shown *protocol.ShownCheckout) (observedCheckout, bool) {
	if shown == nil {
		return observedCheckout{}, false
	}
	r := &s.revisions
	r.mu.Lock()
	defer r.mu.Unlock()
	kept := r.seen[run]
	for i := len(kept) - 1; i >= 0; i-- {
		if kept[i].Head == shown.Revision && kept[i].Clean != shown.Dirty {
			return kept[i], true
		}
	}
	return observedCheckout{}, false
}

// keptReads bounds the readings of one run's checkout kept for answers:
// as many as can start within store.AnswerCheckoutMaxAge, one per
// revisionFresh.
const keptReads = 1 + int(store.AnswerCheckoutMaxAge/revisionFresh)

// revisionReads shares checkout reads between attention.list calls: a read
// is reused for revisionFresh, known or not, and one still running is
// joined rather than started again. seen keeps each run's last keptReads
// reads that returned to the list without an error, oldest start first,
// for an answer to match what its list showed, until they are older than
// an answer records.
type revisionReads struct {
	mu   sync.Mutex
	runs map[domain.RunID]*revisionRead
	seen map[domain.RunID][]observedCheckout
}

// observedCheckout is a checkout reading and when its read started.
type observedCheckout struct {
	gitengine.CheckoutObservation
	at time.Time
}

func (r *revisionReads) keep(run domain.RunID, seen observedCheckout) {
	r.mu.Lock()
	defer r.mu.Unlock()
	kept := r.seen[run]
	i := len(kept)
	for i > 0 && kept[i-1].at.After(seen.at) {
		i--
	}
	kept = slices.Insert(kept, i, seen)
	if len(kept) > keptReads {
		kept = kept[len(kept)-keptReads:]
	}
	r.seen[run] = kept
}

type revisionRead struct {
	done chan struct{}
	at   time.Time
}

// listedRevisions returns, for each of runs whose checkout the server saw
// at most store.AnswerCheckoutMaxAge ago, what an answer would record now,
// waiting at most listObserveBudget in all for this list's reads; a read
// that takes longer goes on for the next list.
func (s *Server) listedRevisions(ctx context.Context, runs []domain.RunID) map[domain.RunID]gitengine.CheckoutObservation {
	out := map[domain.RunID]gitengine.CheckoutObservation{}
	if _, ok := s.cfg.Git.(checkoutObserver); !ok || len(runs) == 0 {
		return out
	}
	now := time.Now()
	r := &s.revisions
	reads := make(map[domain.RunID]*revisionRead, len(runs))
	r.mu.Lock()
	if r.runs == nil {
		r.runs = map[domain.RunID]*revisionRead{}
	}
	if r.seen == nil {
		r.seen = map[domain.RunID][]observedCheckout{}
	}
	for run, read := range r.runs {
		if read.finished() && now.Sub(read.at) > time.Minute {
			delete(r.runs, run)
		}
	}
	for run, kept := range r.seen {
		if kept = slices.DeleteFunc(kept, func(seen observedCheckout) bool { return now.Sub(seen.at) > store.AnswerCheckoutMaxAge }); len(kept) == 0 {
			delete(r.seen, run)
		} else {
			r.seen[run] = kept
		}
	}
	for _, run := range runs {
		read := r.runs[run]
		if read == nil || read.finished() && now.Sub(read.at) >= revisionFresh {
			read = &revisionRead{done: make(chan struct{})}
			r.runs[run] = read
			go func() {
				started := time.Now()
				contain.Run("read a session's checkout", string(run), func() {
					if seen, known := s.observe(context.WithoutCancel(ctx), run); known {
						r.keep(run, observedCheckout{CheckoutObservation: seen, at: started})
					}
				}, nil)
				read.at = time.Now()
				close(read.done)
			}()
		}
		reads[run] = read
	}
	r.mu.Unlock()
	budget := time.NewTimer(listObserveBudget)
	defer budget.Stop()
wait:
	for _, read := range reads {
		select {
		case <-read.done:
		case <-budget.C:
			break wait
		case <-ctx.Done():
			break wait
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now = time.Now()
	for _, run := range runs {
		if kept := r.seen[run]; len(kept) > 0 && now.Sub(kept[len(kept)-1].at) <= store.AnswerCheckoutMaxAge {
			out[run] = kept[len(kept)-1].CheckoutObservation
		}
	}
	return out
}

// listCurrentRevisions sets current_revision and current_dirty on each
// question with pictures in member's Needs you list, from one
// listedRevisions for all of them, and drops those of sessions member no
// longer answers once the reads end.
func (s *Server) listCurrentRevisions(ctx context.Context, member domain.MemberID, items, defaulted []protocol.AttentionItem) ([]protocol.AttentionItem, []protocol.AttentionItem, error) {
	var runs []domain.RunID
	for _, item := range slices.Concat(items, defaulted) {
		if run := domain.RunID(item.RunID); pictured(item) && !slices.Contains(runs, run) {
			runs = append(runs, run)
		}
	}
	if len(runs) == 0 {
		return items, defaulted, nil
	}
	revisions := s.listedRevisions(ctx, runs)
	answers, unsettled, err := s.answeredBy(ctx, member, runs)
	if err != nil {
		return nil, nil, err
	}
	set := func(list []protocol.AttentionItem) []protocol.AttentionItem {
		list = slices.DeleteFunc(list, func(item protocol.AttentionItem) bool {
			run := domain.RunID(item.RunID)
			return pictured(item) && !answers[run] && !slices.Contains(unsettled, run)
		})
		for i := range list {
			if seen, ok := revisions[domain.RunID(list[i].RunID)]; ok && pictured(list[i]) && answers[domain.RunID(list[i].RunID)] {
				list[i].Question.CurrentRevision, list[i].Question.CurrentDirty = seen.Head, !seen.Clean
			}
		}
		return list
	}
	return set(items), set(defaulted), nil
}

func pictured(item protocol.AttentionItem) bool {
	return item.Question != nil && slices.ContainsFunc(item.Question.Options, func(o protocol.CoordQuestionOption) bool { return len(o.Pictures) > 0 })
}

const (
	// recheckTries bounds how often a list checks again the recipients of
	// sessions whose control admission was busy.
	recheckTries = 5
	// recheckPause is how long a list waits, holding no lock, before it
	// checks such sessions again.
	recheckPause = 50 * time.Millisecond
)

// answeredBy reports, for each of runs, whether member answers its
// questions now; unsettled are those whose control admission stayed busy,
// such as behind an agent's option change, through every try.
func (s *Server) answeredBy(ctx context.Context, member domain.MemberID, runs []domain.RunID) (answers map[domain.RunID]bool, unsettled []domain.RunID, err error) {
	answers = make(map[domain.RunID]bool, len(runs))
	for try := 0; len(runs) > 0 && try < recheckTries; try++ {
		if try > 0 {
			select {
			case <-time.After(recheckPause):
			case <-ctx.Done():
				return answers, runs, nil
			}
		}
		if runs, err = s.recheckRecipients(ctx, member, runs, answers); err != nil {
			return nil, nil, err
		}
	}
	return answers, runs, nil
}

// recheckRecipients sets answers for each of runs whose control admission
// it takes without waiting, and returns the rest.
func (s *Server) recheckRecipients(ctx context.Context, member domain.MemberID, runs []domain.RunID, answers map[domain.RunID]bool) (busy []domain.RunID, err error) {
	// A handoff moves the owner and clears the controller under this lock,
	// so the owner and controller read here are one moment's.
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, err
	}
	current, err := s.cfg.Store.ListRunsByID(ctx, runs)
	if err != nil {
		return nil, err
	}
	workspaces := map[domain.WorkspaceID]*domain.Workspace{}
	for _, run := range current {
		ws, ok := workspaces[run.WorkspaceID]
		if !ok {
			if ws, err = s.cfg.Store.GetWorkspace(ctx, run.WorkspaceID); err != nil && !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
			workspaces[run.WorkspaceID] = ws
		}
		if ws == nil {
			continue
		}
		if s.cfg.Control == nil {
			answers[run.ID] = recipientIs(actor, ws, run, "")
			continue
		}
		err = s.cfg.Control.TryAdmitSnapshot(string(run.ID), func(holder control.Snapshot, held bool) error {
			var controller domain.MemberID
			if held {
				controller = holder.MemberID
			}
			answers[run.ID] = recipientIs(actor, ws, run, controller)
			return nil
		})
		if errors.Is(err, control.ErrAdmissionBusy) {
			busy = append(busy, run.ID)
		} else if err != nil {
			return nil, err
		}
	}
	return busy, nil
}

func (r *revisionRead) finished() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}
