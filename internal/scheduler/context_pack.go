package scheduler

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/coord"
	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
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

// standardChannel is the route a Standard command of profile gives the
// pack: its instructions route, or its task when it has one and a place
// for it. An open's pack on no route leaves the running agent unreached.
func standardChannel(profile harness.Profile, task bool) string {
	switch {
	case profile.CarriesInstructions():
		return instructionChannel(profile)
	case task:
		return channelFirstMessage
	}
	return channelNone
}

// acpChannel is the route an Enhanced agent of profile gets the pack on.
func acpChannel(profile harness.Profile) string {
	if profile.ACPSystemPrompt {
		return channelSystemPrompt
	}
	return channelFirstMessage
}

// taskSlot reports whether run's Standard command has a place for its
// task: a custom command may have none.
func (s *Scheduler) taskSlot(ctx context.Context, run *domain.Run) (bool, error) {
	_, argvs, err := s.launchProfile(ctx, run.MemberID, run.AccountMember(), run.Harness)
	if err != nil {
		return false, err
	}
	argv := argvs[run.Mode]
	if run.Harness == "fake" && len(argv) == 0 {
		argv = strings.Fields(envname.Getenv(fakeAgentEnv))
	}
	return slices.ContainsFunc(argv, func(a string) bool { return strings.Contains(a, harness.TaskPlaceholder) }), nil
}

// contextPack is what a launch or open carries in the brief's slot: the
// pack recorded as delivery, with text the form its route gives and file
// the form context.md holds; when it could not be built for an open, no
// pack and the error; or, for an open after the workspace turned its
// knowledge switch off, off.
type contextPack struct {
	channel    string
	text, file string
	delivery   *store.KnowledgeDelivery
	failed     error
	off        bool
}

// render is the pack as the session's instructions carry it.
func (p *contextPack) render(cli string) string {
	if p.failed != nil {
		return "Cloudfield could not build your context: " + p.failed.Error() + ". " +
			coordhooks.Named("Run `aether-internal context` before you act.", cli)
	}
	return p.text
}

// packOffLine replaces the context.md of a session whose workspace turned
// its knowledge switch off since its last pack.
const packOffLine = "This workspace's knowledge switch is off, so Cloudfield gives this session no context pack. Nothing from an earlier pack applies.\n"

// packFiles is the session directory file p leaves: its file form, the
// failure line or packOffLine; nil when it leaves the file as it is.
func (p *contextPack) packFiles(cli string) map[string][]byte {
	var body string
	switch {
	case p == nil:
		return nil
	case p.off:
		body = packOffLine
	case p.failed != nil:
		body = p.render(cli) + "\n"
	default:
		body = p.file
	}
	return map[string][]byte{coord.ContextName: []byte(body)}
}

// packsIn reports whether sessions in ws carry the context pack in place
// of the team memory brief: its knowledge switch selects the pack, and
// the server has the knowledge service and the session directory to give
// it.
func (s *Scheduler) packsIn(ws *domain.Workspace) bool {
	c := s.coordinationSeam()
	return ws.Knowledge && s.cfg.Memory != nil && c != nil && c.svc != nil
}

// carriesPack is packsIn for workspace as it is now.
func (s *Scheduler) carriesPack(ctx context.Context, workspace domain.WorkspaceID) (bool, error) {
	if c := s.coordinationSeam(); s.cfg.Memory == nil || c == nil || c.svc == nil {
		return false, nil
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, workspace)
	if err != nil {
		return false, fmt.Errorf("read the session's workspace: %w", err)
	}
	return s.packsIn(ws), nil
}

// maxPackResolves bounds how often one launch or open resolves its pack
// again when the store finds it older than another delivery or a purge.
const maxPackResolves = 3

// givePack gives run its context pack on route where packed, and has
// publish write what the session reads: see resolvePack. Unpacked,
// publish gets nil, or, for an open of a session an earlier pack reached,
// a pack that is off, so its context.md no longer serves that pack.
func (s *Scheduler) givePack(ctx context.Context, run *domain.Run, packed bool, route *packRoute, publish func(*contextPack) error) (*contextPack, error) {
	if packed {
		return s.resolvePack(ctx, run, route, publish)
	}
	var pack *contextPack
	if route.event == store.KnowledgeOpen {
		latest, err := s.cfg.Store.LatestKnowledgeDelivery(ctx, run.ID)
		if err != nil {
			return nil, err
		}
		if latest != nil {
			pack = &contextPack{off: true}
		}
	}
	return pack, publish(pack)
}

// resolvePack resolves run's context pack, records it as route gives it,
// has publish write it, and records that write: the store's fence comes
// after the bytes are written and before any agent reads them. A pack the
// store refuses at that fence, because a purge or a newer delivery came
// between, is resolved again. A launch whose pack cannot be built is
// refused with the error. An open gets no pack, only the error, which
// publish writes over the old pack: a stored pack is never given again,
// since it may hold what has expired or is out of reach. An attempt a
// newer delivery replaced gets the error and writes nothing. A failed
// write, or a failure to record it, is returned with the pack it was for.
func (s *Scheduler) resolvePack(ctx context.Context, run *domain.Run, route *packRoute, publish func(*contextPack) error) (*contextPack, error) {
	for try := 1; ; try++ {
		pack, gen, err := s.recordPack(ctx, run, route)
		if err == nil {
			writeErr := publish(pack)
			err = s.cfg.Store.RecordKnowledgeWrite(ctx, pack.delivery.ID, writeErr)
			switch {
			case err == nil && writeErr == nil:
				return pack, nil
			case err == nil:
				return pack, writeErr
			case !errors.Is(err, store.ErrConflict):
				return pack, errors.Join(writeErr, fmt.Errorf("record the context pack's write: %w", err))
			}
			gen = 0
		}
		switch {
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
		failed := s.packFailed(ctx, run, err)
		if err = publish(failed); err != nil {
			return nil, err
		}
		return failed, nil
	}
}

// recordPack is one resolve of run's pack under a new resolve mark, which
// it returns, 0 when none was given. Both forms come from one resolve, at
// the version the store gives its hash.
func (s *Scheduler) recordPack(ctx context.Context, run *domain.Run, route *packRoute) (*contextPack, int64, error) {
	gen, err := s.cfg.Store.MarkKnowledgeResolve(ctx, run.ID, string(route.event))
	if err != nil {
		return nil, 0, err
	}
	latest, err := s.cfg.Store.LatestKnowledgeDelivery(ctx, run.ID)
	if err != nil {
		return nil, gen, err
	}
	var seq int
	// Developer instructions reach the agent as a quoted string (codex's
	// -c developer_instructions=...), so that route is measured quoted.
	quoted := route.channel == channelDeveloper
	inline, file, err := s.cfg.Memory.KnowledgePack(ctx, run.MemberID, protocol.KnowledgeContextParams{RunID: string(run.ID)}, quoted, func(hash string) int {
		seq = store.NextKnowledgeSeq(latest, hash)
		return seq
	})
	if err != nil {
		return nil, gen, err
	}
	p := &store.KnowledgePack{RunID: run.ID, Resolve: gen, Seq: seq, Hash: file.Hash, Event: route.event, Channel: route.channel,
		Attempt: route.attempt, Unreached: route.unreached, Body: file.Text}
	if latest != nil {
		p.After = latest.ID
	}
	forms := []struct {
		name  string
		lines []protocol.KnowledgeContextLine
	}{{"file", file.Lines}}
	if route.channel != channelNone {
		p.InlineBody = inline.Text
		forms = append([]struct {
			name  string
			lines []protocol.KnowledgeContextLine
		}{{"inline", inline.Lines}}, forms...)
	}
	for _, form := range forms {
		for _, l := range form.lines {
			line := store.KnowledgePackLine{ItemID: l.ID, Version: l.Version, Form: form.name, Block: l.Block, Shown: l.Shown, Why: l.Why}
			if l.Session {
				line.ItemID, line.RunID = "", domain.RunID(l.ID)
			}
			p.Lines = append(p.Lines, line)
		}
	}
	d, err := s.cfg.Store.RecordKnowledgePack(ctx, p)
	if err != nil {
		return nil, gen, err
	}
	return &contextPack{channel: route.channel, text: inline.Text, file: file.Text, delivery: d}, gen, nil
}

func (s *Scheduler) packFailed(ctx context.Context, run *domain.Run, err error) *contextPack {
	s.publishTimeline(ctx, run.WorkspaceID, run.ID, "", events.TimelineNote, "context pack not given: "+err.Error())
	return &contextPack{failed: err}
}

// writePackFile is a publish that writes only run's context.md, where the
// server gives sessions one.
func (s *Scheduler) writePackFile(run domain.RunID, cli string) func(*contextPack) error {
	return func(p *contextPack) error {
		files, c := p.packFiles(cli), s.coordinationSeam()
		if files == nil || c == nil || c.svc == nil {
			return nil
		}
		if err := c.svc.WriteFiles(run, files); err != nil {
			return fmt.Errorf("write the context pack: %w", err)
		}
		return nil
	}
}

// reopenNotice owes run's agent a notice for p, given on an open whose
// route then failed while the agent went on with its earlier pack. One a
// newer delivery replaced owes nothing more.
func (s *Scheduler) reopenNotice(ctx context.Context, run domain.RunID, p *contextPack) error {
	if p == nil || p.delivery == nil {
		return nil
	}
	err := s.cfg.Store.ReopenKnowledgeNotice(ctx, run, p.delivery.ID)
	if err != nil && !errors.Is(err, store.ErrKnowledgeAttemptSuperseded) {
		return fmt.Errorf("owe the context notice: %w", err)
	}
	return nil
}

// refreshPack gives the running agent of a Standard session its context
// pack again after a reattach that sent it nothing, as after a memory
// restore or a server restart: one open on no route, written to
// context.md, whose notice tells the agent.
func (s *Scheduler) refreshPack(ctx context.Context, runID domain.RunID, cid runtime.ID) error {
	run, err := s.cfg.Store.GetRun(ctx, runID)
	if err != nil {
		return err
	}
	packed, err := s.carriesPack(ctx, run.WorkspaceID)
	if err != nil {
		return err
	}
	if c := s.coordinationSeam(); c == nil || c.svc == nil {
		return nil
	}
	_, err = s.givePack(ctx, run, packed, openRoute(channelNone, true), func(p *contextPack) error {
		if p == nil {
			return nil
		}
		return s.writePackFile(runID, s.containerCLI(ctx, cid))(p)
	})
	return err
}
