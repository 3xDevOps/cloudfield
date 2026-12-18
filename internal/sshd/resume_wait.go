package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
)

// resumeQueue names the resumes that wait to the scheduler's start order.
const resumeQueue = "resumes"

// resumeWaitsNote ends the refusal of a Resume that was kept to wait.
const resumeWaitsNote = " The session resumes by itself when one is free. Pause it again to stop waiting."

// resumeWait is a person's Resume of a paused session that found no awake
// session free. It is tried again as that person, by what asked for it, and
// only while the session stays paused as it was: a pause or a resume of the
// session since ends it. It is kept in memory.
type resumeWait struct {
	member    domain.MemberID
	via       string
	connector string
	device    domain.DeviceID
	inPerson  bool
	askedAt   time.Time
}

// resumeTry marks the context of a try of a resume that waits, and takes
// the refusal for room the try met.
type resumeTry struct{ refused error }

type resumeTryKey struct{}

// keepResume keeps member's refused Resume of run to be tried again, and
// reports whether it did: a try of one that waits already is only noted.
// The time the first one was asked at stays.
func (s *Server) keepResume(ctx context.Context, run domain.RunID, member domain.MemberID, refusal error) bool {
	if try, ok := ctx.Value(resumeTryKey{}).(*resumeTry); ok {
		try.refused = refusal
		return false
	}
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	w := &resumeWait{member: member, via: domain.ViaFrom(ctx), connector: id.connector, device: id.device, inPerson: domain.InPersonFrom(ctx), askedAt: time.Now().UTC()}
	s.resumeMu.Lock()
	if was := s.resumeWaits[run]; was != nil {
		w.askedAt = was.askedAt
	}
	s.resumeWaits[run] = w
	s.resumeMu.Unlock()
	if err := s.cfg.Runs.StartWaits(ctx, resumeQueue, domain.StartAsk{Run: run, Member: member, AskedAt: w.askedAt}); err != nil {
		slog.Warn("resume: give a resume that waits its place in the order", "run", run, "error", err)
	}
	return true
}

// dropResume ends the wait of run's Resume, and reports whether one waited.
// A try of that wait, which holds resumeMu, ends it itself.
func (s *Server) dropResume(ctx context.Context, run domain.RunID) bool {
	if _, ok := ctx.Value(resumeTryKey{}).(*resumeTry); ok {
		return false
	}
	s.resumeMu.Lock()
	defer s.resumeMu.Unlock()
	_, waited := s.resumeWaits[run]
	delete(s.resumeWaits, run)
	return waited
}

// resumeWaiting tries the resumes that wait, in the order awake sessions go
// to them, until one is refused for room. Each is the run.resume of its
// member, so every check that call makes is made again now. One whose
// session is no longer paused, whose wait is over or that anything but room
// refuses no longer waits. A pause of the session waits for a try under way
// and then stands.
func (s *Server) resumeWaiting(ctx context.Context, now time.Time) {
	s.resumeMu.Lock()
	defer s.resumeMu.Unlock()
	wait := s.awakeSettings(ctx).Wait()
	var asks []domain.StartAsk
	for run, w := range s.resumeWaits {
		if now.Sub(w.askedAt) >= wait || !s.cfg.Runs.Paused(run) {
			delete(s.resumeWaits, run)
			continue
		}
		asks = append(asks, domain.StartAsk{Run: run, Member: w.member, AskedAt: w.askedAt})
	}
	order, err := s.cfg.Runs.StartOrder(ctx, resumeQueue, asks)
	if err != nil {
		slog.Warn("resume: order the resumes that wait", "error", err)
		return
	}
	for _, run := range order {
		w := s.resumeWaits[run]
		local, err := s.launchIdentity(ctx, &domain.LaunchIntent{MemberID: w.member, Via: w.via, Connector: w.connector, Device: w.device}, now)
		if errors.Is(err, errUnverified) {
			continue
		}
		if err != nil {
			slog.Info("resume: a resume that waited is no longer admitted", "run", run, "member", w.member, "error", err)
			delete(s.resumeWaits, run)
			continue
		}
		params, err := json.Marshal(protocol.RunResumeParams{RunID: string(run)})
		if err != nil {
			delete(s.resumeWaits, run)
			continue
		}
		try := &resumeTry{}
		tryCtx := domain.WithInPersonAs(domain.WithVia(context.WithValue(ctx, resumeTryKey{}, try), w.via), w.inPerson)
		_, perr := local.Call(tryCtx, protocol.MethodRunResume, params)
		if perr != nil && scheduler.IsCapacityRefusal(try.refused) {
			return
		}
		if perr != nil {
			slog.Info("resume: a resume that waited was refused and no longer waits", "run", run, "member", w.member, "error", perr.Message)
		}
		delete(s.resumeWaits, run)
	}
}
