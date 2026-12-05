package scheduler

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"

	"github.com/3xDevOps/cloudfield/internal/coord"
	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// packRoute is the launch or open that gives a session its context pack:
// attempt is the same on every retry of that launch or open, channel the
// route the pack rides, and unreached an open whose route does not give
// the running agent the pack.
type packRoute struct {
	event     store.KnowledgeDeliveryEvent
	attempt   string
	channel   string
	unreached bool
}

// A session has one launch; each open is its own attempt.
const launchAttempt = "launch"

func launchRoute(channel string) *packRoute {
	return &packRoute{event: store.KnowledgeLaunch, attempt: launchAttempt, channel: channel}
}

func openRoute(channel string, unreached bool) *packRoute {
	return &packRoute{event: store.KnowledgeOpen, attempt: "open-" + rand.Text(), channel: channel, unreached: unreached}
}

// The channels a delivery names. A pack on no route is only written to
// the session's context.md.
const (
	channelSystemPrompt = "system prompt"
	channelDeveloper    = "developer instructions"
	channelFile         = "instructions file"
	channelFirstMessage = "first message"
	channelNone         = "none"
)

// instructionChannel is the route a profile that carries instructions
// gives them.
func instructionChannel(profile harness.Profile) string {
	switch {
	case profile.InstructionsConfig != "":
		return channelDeveloper
	case len(profile.InstructionArgs) > 0:
		return channelSystemPrompt
	}
	return channelFile
}

// contextPack is what a launch or open carries in the brief's slot: the
// pack, recorded as delivery, or, when it could not be built for an
// open, no pack and the error.
type contextPack struct {
	text     string
	delivery *store.KnowledgeDelivery
	failed   error
}

// render is the pack as the session's instructions carry it.
func (p *contextPack) render(cli string) string {
	if p.failed != nil {
		return "Cloudfield could not build your context: " + p.failed.Error() + ". " +
			coordhooks.Named("Run `aether-internal context` before you act.", cli)
	}
	return p.text
}

// carriesPack reports whether sessions in workspace carry the context
// pack in place of the team memory brief: its knowledge switch selects
// the pack, and the server has the knowledge service and the session
// directory to give it.
func (s *Scheduler) carriesPack(ctx context.Context, workspace domain.WorkspaceID) (bool, error) {
	if c := s.coordinationSeam(); s.cfg.Memory == nil || c == nil || c.svc == nil {
		return false, nil
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, workspace)
	if err != nil {
		return false, fmt.Errorf("read the session's workspace: %w", err)
	}
	return ws.Knowledge, nil
}

// maxPackResolves bounds how often one launch or open resolves its pack
// again when the store finds it older than another delivery.
const maxPackResolves = 3

// resolvePack resolves run's context pack and records it as route gives
// it. A launch whose pack cannot be built is refused with the error. An
// open gets no pack, only the error: a stored pack is never given again,
// since it may hold what has expired or is out of reach. So does an
// attempt a newer delivery replaced, which resolves nothing more.
func (s *Scheduler) resolvePack(ctx context.Context, run *domain.Run, route *packRoute) (*contextPack, error) {
	for try := 1; ; try++ {
		pack, gen, err := s.recordPack(ctx, run, route)
		switch {
		case err == nil:
			return pack, nil
		case errors.Is(err, store.ErrKnowledgeAttemptSuperseded):
			return s.packFailed(ctx, run, err), nil
		case errors.Is(err, store.ErrConflict) && try < maxPackResolves:
			continue
		}
		if gen > 0 {
			if ferr := s.cfg.Store.FailKnowledgeResolve(ctx, run.ID, gen, err); ferr != nil {
				err = errors.Join(err, ferr)
			}
		}
		if route.event == store.KnowledgeLaunch {
			return nil, fmt.Errorf("build the context pack: %w", err)
		}
		return s.packFailed(ctx, run, err), nil
	}
}

// recordPack is one resolve of run's pack under a new resolve mark, which
// it returns, 0 when none was given.
func (s *Scheduler) recordPack(ctx context.Context, run *domain.Run, route *packRoute) (*contextPack, int64, error) {
	gen, err := s.cfg.Store.MarkKnowledgeResolve(ctx, run.ID, string(route.event))
	if err != nil {
		return nil, 0, err
	}
	latest, err := s.cfg.Store.LatestKnowledgeDelivery(ctx, run.ID)
	if err != nil {
		return nil, gen, err
	}
	res, err := s.cfg.Memory.KnowledgeContext(ctx, run.MemberID, protocol.KnowledgeContextParams{RunID: string(run.ID)})
	if err != nil {
		return nil, gen, err
	}
	p := &store.KnowledgePack{RunID: run.ID, Resolve: gen, Seq: store.NextKnowledgeSeq(latest, res.Hash), Hash: res.Hash,
		Event: route.event, Channel: route.channel, Attempt: route.attempt, Unreached: route.unreached, Body: res.Text}
	if latest != nil {
		p.After = latest.ID
	}
	for _, l := range res.Lines {
		line := store.KnowledgePackLine{ItemID: l.ID, Version: l.Version, Block: l.Block, Shown: l.Shown, Why: l.Why}
		if l.Session {
			line.ItemID, line.RunID = "", domain.RunID(l.ID)
		}
		p.Lines = append(p.Lines, line)
	}
	d, err := s.cfg.Store.RecordKnowledgePack(ctx, p)
	if err != nil {
		return nil, gen, err
	}
	return &contextPack{text: res.Text, delivery: d}, gen, nil
}

func (s *Scheduler) packFailed(ctx context.Context, run *domain.Run, err error) *contextPack {
	s.publishTimeline(ctx, run.WorkspaceID, run.ID, "", events.TimelineNote, "context pack not given: "+err.Error())
	return &contextPack{failed: err}
}

// packFiles is the session directory file a recorded pack is written to.
func (p *contextPack) packFiles() map[string][]byte {
	if p == nil || p.delivery == nil {
		return nil
	}
	return map[string][]byte{coord.ContextName: []byte(p.text)}
}

// recordPackWrite records how writing a recorded pack to the session's
// context.md went. A write a newer delivery replaced is not recorded.
func (s *Scheduler) recordPackWrite(ctx context.Context, run domain.RunID, p *contextPack, writeErr error) {
	if p == nil || p.delivery == nil {
		return
	}
	if err := s.cfg.Store.RecordKnowledgeWrite(ctx, p.delivery.ID, writeErr); err != nil {
		slog.Warn("scheduler: record the context pack's write", "run", run, "error", err)
	}
}

// writePack writes a recorded pack to the provisioned session directory
// of run. A write that fails is recorded on the delivery and fails
// nothing else.
func (s *Scheduler) writePack(ctx context.Context, run domain.RunID, p *contextPack) {
	files := p.packFiles()
	c := s.coordinationSeam()
	if files == nil || c == nil || c.svc == nil {
		return
	}
	s.recordPackWrite(ctx, run, p, c.svc.WriteFiles(run, files))
}
