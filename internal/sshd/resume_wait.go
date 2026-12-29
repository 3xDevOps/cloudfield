package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// resumeQueue names the resumes that wait to the scheduler's start order.
const resumeQueue = "resumes"

// resumeWaitsNote ends the refusal of a Resume that was kept to wait.
const resumeWaitsNote = " The session resumes by itself when one is free; pausing it stops the wait."

// waitingRefusal is perr as the refusal of a Resume that was kept to wait:
// it says so, and its data marks it for a client with resume_waits and
// carries the refusal alone as waiting, for a client with its own way to
// stop the wait.
func waitingRefusal(perr *protocol.Error) *protocol.Error {
	data := map[string]json.RawMessage{}
	if len(perr.Data) > 0 {
		if err := json.Unmarshal(perr.Data, &data); err != nil {
			data = map[string]json.RawMessage{}
		}
	}
	data["resume_waits"] = json.RawMessage("true")
	if reason, err := json.Marshal(perr.Message); err == nil {
		data["waiting"] = reason
	}
	out := &protocol.Error{Code: perr.Code, Message: perr.Message + resumeWaitsNote, Data: perr.Data}
	if raw, err := json.Marshal(data); err == nil {
		out.Data = raw
	}
	return out
}

// resumeWait is a person's Resume of a paused or an ended session that
// found no awake session free. It is tried again as that person, by what
// asked for it and with what it chose, and only while the session stays as
// that Resume found it: a pause or a resume of the session since ends it,
// and so does a later ending of a session that was reopened in between.
// It is kept in memory and holds the names of the choices, never a login's
// secrets.
type resumeWait struct {
	// An admin's request may end only the detector hold it was admitted under.
	admin     bool
	holdRev   int64
	workspace domain.WorkspaceID
	member    domain.MemberID
	via       string
	connector string
	device    domain.DeviceID
	// direct is set for a device on a direct or tailnet connection, which
	// is admitted only within its lease.
	direct   bool
	inPerson bool
	askedAt  time.Time
	method   string
	// reopen is set for an ended session, with when it ended; account,
	// login and detach are that request's choices.
	reopen  bool
	endedAt time.Time
	account string
	login   string
	detach  bool
}

// resumeTry marks the context of a try of a resume that waits, and takes
// the refusal for room the try met. recheck verifies again what admitted
// the request, and unadmitted takes its error.
type resumeTry struct {
	wait       *resumeWait
	refused    error
	stale      bool
	recheck    func(context.Context) error
	unadmitted error
}

type resumeTryKey struct{}

func resumeTryFrom(ctx context.Context) *resumeTry {
	try, _ := ctx.Value(resumeTryKey{}).(*resumeTry)
	return try
}

func endedAt(run *domain.Run) time.Time {
	if run.FinishedAt == nil {
		return time.Time{}
	}
	return *run.FinishedAt
}

// asFound reports whether run is still the paused session, or the ending
// of the ended one, that w's Resume found.
func (w *resumeWait) asFound(run *domain.Run, paused bool) bool {
	if w.reopen {
		return run.Status.Terminal() && endedAt(run).Equal(w.endedAt)
	}
	return !run.Status.Terminal() && paused
}

// staleResume refuses a try whose session is no longer as its Resume found
// it, so the resume of a paused session never reopens one that ended since,
// and the resume of an ended one never acts on a later ending or on the
// session open again. Any other call passes.
func (s *Server) staleResume(ctx context.Context, run *domain.Run) *protocol.Error {
	try := resumeTryFrom(ctx)
	if try == nil || try.wait.asFound(run, s.cfg.Runs.Paused(run.ID)) {
		return nil
	}
	try.stale = true
	return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: session %s is no longer as the resume that waited found it", try.wait.method, run.ID)}
}

// readmitResume checks again, for a try that holds the admission lock, what
// admitted the resume that waits: a revocation that finished while the try
// waited for the lock must stop it. Any other call passes.
func readmitResume(ctx context.Context) *protocol.Error {
	try := resumeTryFrom(ctx)
	if try == nil {
		return nil
	}
	if try.unadmitted = try.recheck(ctx); try.unadmitted != nil {
		return &protocol.Error{Code: protocol.CodeDenied, Message: try.unadmitted.Error()}
	}
	return nil
}

// keepResume keeps member's Resume of run, by method with choices p, to be
// tried again where refusal is of an awake session, and reports whether it
// did. A try of one that waits already only notes a refusal for room of
// any kind, so one whose turn came waits on for the memory it then lacks.
// The time the first one was asked at stays. The Assistant's resumes do
// not wait, as its launches do not: nothing of the turn that asked for one
// would be there to check again when it is made.
func (s *Server) keepResume(ctx context.Context, run *domain.Run, member domain.MemberID, method string, p protocol.RunResumeParams, refusal error) bool {
	if try := resumeTryFrom(ctx); try != nil {
		if scheduler.IsCapacityRefusal(refusal) {
			try.refused = refusal
		}
		return false
	}
	if !errors.Is(refusal, scheduler.ErrAwakeLimit) || fromAssistant(ctx) {
		return false
	}
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	w := &resumeWait{workspace: run.WorkspaceID, member: member, via: domain.ViaFrom(ctx), connector: id.connector, device: id.device, direct: id.direct, inPerson: domain.InPersonFrom(ctx), askedAt: time.Now().UTC(), method: method}
	if h, ok := scheduler.AdminResume(ctx); ok {
		w.admin, w.holdRev = true, h.Rev
	}
	if run.Status.Terminal() {
		w.reopen, w.endedAt, w.account, w.login, w.detach = true, endedAt(run), p.AccountMemberID, p.Login, p.Detach
	}
	s.resumeMu.Lock()
	was := s.resumeWaits[run.ID]
	if was != nil {
		w.askedAt = was.askedAt
	}
	s.resumeWaits[run.ID] = w
	s.resumeMu.Unlock()
	if was == nil {
		s.publishResumeWaiting(ctx, run.ID, w, true)
	}
	if err := s.cfg.Runs.StartWaits(ctx, resumeQueue, domain.StartAsk{Run: run.ID, Member: member, OnMachine: run.ChosenMachine != "", AskedAt: w.askedAt}); err != nil {
		slog.Warn("resume: give a resume that waits its place in the order", "run", run.ID, "error", err)
	}
	return true
}

// resumeWaitsFor reports whether a Resume of run waits.
func (s *Server) resumeWaitsFor(run domain.RunID) bool {
	s.resumeMu.Lock()
	defer s.resumeMu.Unlock()
	return s.resumeWaits[run] != nil
}

// publishResumeWaiting tells clients that w, a Resume of run, waits or
// waits no more.
func (s *Server) publishResumeWaiting(ctx context.Context, run domain.RunID, w *resumeWait, waiting bool) {
	if _, err := s.cfg.Bus.Publish(ctx, events.Event{WorkspaceID: w.workspace, RunID: run, Payload: events.RunResumeWaitingPayload{Waiting: waiting}}); err != nil {
		slog.Warn("resume: publish that a resume waits or no longer does", "run", run, "error", err)
	}
}

// endResume ends the wait of run's Resume and its place in the order, only w's when w is set so that
// a newer one stays, and reports whether one ended. The try of that wait
// under way, if any, is returned still running.
func (s *Server) endResume(ctx context.Context, run domain.RunID, w *resumeWait) (ended bool, trying <-chan struct{}) {
	s.resumeMu.Lock()
	was := s.resumeWaits[run]
	if was != nil && (w == nil || w == was) {
		delete(s.resumeWaits, run)
		ended = true
	}
	trying = s.resumeTrying[run]
	s.resumeMu.Unlock()
	if ended {
		s.cfg.Runs.StartLeft(resumeQueue, run)
		s.publishResumeWaiting(ctx, run, was, false)
	}
	return ended, trying
}

// stopResume ends the wait of run's Resume for a pause of the session, and
// reports whether one waited. A try of that wait under way is over when it
// returns, so the pause that follows stands.
func (s *Server) stopResume(ctx context.Context, run domain.RunID) (bool, error) {
	waited, trying := s.endResume(ctx, run, nil)
	if trying == nil {
		return waited, nil
	}
	select {
	case <-trying:
		return true, nil
	case <-ctx.Done():
		return true, ctx.Err()
	}
}

// resumeEnded tells the member of a resume that waited why it was not made.
func (s *Server) resumeEnded(ctx context.Context, run domain.RunID, w *resumeWait, reason string) {
	slog.Info("resume: a resume that waited was not made", "run", run, "member", w.member, "reason", reason)
	notifier, ok := s.cfg.Services.Push.(launchNotifier)
	if !ok || !s.beginHandler() {
		return
	}
	go func() {
		defer s.wg.Done()
		if err := notifier.Notify(ctx, w.member, "A waiting resume did not start", reason, run, true, nil, nil); err != nil && ctx.Err() == nil {
			slog.Warn("resume: tell the member a waiting resume ended", "run", run, "member", w.member, "error", err)
		}
	}()
}

// resumeWaiting tries the resumes that wait, in the order awake sessions go
// to them, until one is refused for room. Each is the call its member
// made, so every check that call makes is made again now. One whose session
// is no longer as it was found no longer waits; one whose wait is over, or
// that anything but room refuses, ends and its member is told why; one that
// went stale ends without a word. A try can take a while, so each one after
// it is judged at its own time. No lock is held over a try: a pause of the
// session waits for it instead.
func (s *Server) resumeWaiting(ctx context.Context, now time.Time) {
	wait := s.awakeSettings(ctx).Wait()
	s.resumeMu.Lock()
	waits := make(map[domain.RunID]*resumeWait, len(s.resumeWaits))
	for run, w := range s.resumeWaits {
		waits[run] = w
	}
	s.resumeMu.Unlock()
	expire := func(run domain.RunID, w *resumeWait) {
		if ended, _ := s.endResume(ctx, run, w); ended {
			s.resumeEnded(ctx, run, w, fmt.Sprintf("no awake session came free within %s, so session %s was not resumed; resume it again to wait again", domain.WaitText(wait), run))
		}
	}
	var asks []domain.StartAsk
	unread := map[domain.RunID]bool{}
	for run, w := range waits {
		row, err := s.cfg.Store.GetRun(ctx, run)
		switch {
		case errors.Is(err, store.ErrNotFound) || err == nil && !w.asFound(row, s.cfg.Runs.Paused(run)):
			s.endResume(ctx, run, w)
		case err != nil:
			// A session that cannot be read now keeps its wait and its
			// place, and is not resumed until it can be.
			slog.Warn("resume: read the session of a resume that waits", "run", run, "error", err)
			unread[run] = true
			asks = append(asks, domain.StartAsk{Run: run, Member: w.member, AskedAt: w.askedAt})
		case now.Sub(w.askedAt) >= wait:
			expire(run, w)
		default:
			asks = append(asks, domain.StartAsk{Run: run, Member: w.member, OnMachine: row.ChosenMachine != "", AskedAt: w.askedAt})
		}
	}
	order, err := s.cfg.Runs.StartOrder(ctx, resumeQueue, asks)
	if err != nil {
		slog.Warn("resume: order the resumes that wait", "error", err)
		return
	}
	began := time.Now()
	for _, run := range order {
		if unread[run] {
			continue
		}
		w := waits[run]
		at := now.Add(time.Since(began))
		if at.Sub(w.askedAt) >= wait {
			expire(run, w)
			continue
		}
		s.resumeMu.Lock()
		if s.resumeWaits[run] != w {
			s.resumeMu.Unlock()
			continue
		}
		done := make(chan struct{})
		s.resumeTrying[run] = done
		s.resumeMu.Unlock()
		stays, room, reason := s.tryResume(ctx, run, w, at)
		s.resumeMu.Lock()
		delete(s.resumeTrying, run)
		s.resumeMu.Unlock()
		close(done)
		if room {
			return
		}
		if stays {
			continue
		}
		if ended, _ := s.endResume(ctx, run, w); ended && reason != "" {
			s.resumeEnded(ctx, run, w, reason)
		}
	}
}

// tryResume makes the call that w waits with. It reports whether the wait
// stays, whether room refused the call, and why the call was refused where
// the wait ends unmade.
func (s *Server) tryResume(ctx context.Context, run domain.RunID, w *resumeWait, now time.Time) (stays, room bool, reason string) {
	asked := &domain.LaunchIntent{MemberID: w.member, Via: w.via, Connector: w.connector, Device: w.device}
	unadmitted := func(err error) (bool, bool, string) {
		if errors.Is(err, errUnverified) {
			return true, false, ""
		}
		return false, false, fmt.Sprintf("the resume of session %s that waited is no longer admitted: %s", run, err)
	}
	local, err := s.launchIdentity(ctx, asked, w.direct, now)
	if err != nil {
		return unadmitted(err)
	}
	params, err := json.Marshal(protocol.RunResumeParams{RunID: string(run), AccountMemberID: w.account, Login: w.login, Detach: w.detach})
	if err != nil {
		return false, false, err.Error()
	}
	try := &resumeTry{wait: w, recheck: func(ctx context.Context) error {
		_, err := s.launchIdentity(ctx, asked, w.direct, time.Now())
		return err
	}}
	tryCtx := domain.WithInPersonAs(domain.WithVia(context.WithValue(ctx, resumeTryKey{}, try), w.via), w.inPerson)
	_, perr := local.Call(tryCtx, w.method, params)
	switch {
	case perr == nil:
		return false, false, ""
	case try.refused != nil:
		return true, !s.localCapacityOnly(ctx, try.refused), ""
	case try.stale:
		return false, false, ""
	case try.unadmitted != nil:
		return unadmitted(try.unadmitted)
	}
	return false, false, perr.Message
}
