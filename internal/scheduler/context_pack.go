package scheduler

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/ctxlock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// A session's launch gives its pack under this attempt: every retry of
// that launch, and a launch given its pack again for a new owner, records
// under it. Each open after it is its own attempt.
const launchAttempt = "launch"

// packRoute is the launch or open that gives a session its context pack:
// attempt is the same on every retry of it, channel the route the pack
// rides, and unreached an open whose route gives the running agent
// nothing, so the pack is recorded with no route form and owes a notice.
// atStart is a route the agent's own start gives, an Enhanced
// conversation's system prompt: its write is recorded by startedPack once
// that start opened the conversation or failed.
type packRoute struct {
	event     store.KnowledgeDeliveryEvent
	attempt   string
	channel   string
	unreached bool
	atStart   bool
}

func launchRoute(channel string) packRoute {
	return packRoute{event: store.KnowledgeLaunch, attempt: launchAttempt, channel: channel}
}

func openRoute(channel string, unreached bool) packRoute {
	return packRoute{event: store.KnowledgeOpen, attempt: "open-" + rand.Text(), channel: channel, unreached: unreached}
}

// acpLaunchRoute is the route an Enhanced launch of profile gives the
// pack on.
func acpLaunchRoute(profile harness.Profile) packRoute {
	route := launchRoute(acpChannel(profile))
	route.atStart = profile.ACPSystemPrompt
	return route
}

// The channels a delivery names.
const (
	channelSystemPrompt = "system prompt"
	channelDeveloper    = "developer instructions"
	channelFile         = "instructions file"
	channelFirstMessage = "first message"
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
// for it; "" for none, where the launch gives what it gives with the
// switch off.
func standardChannel(profile harness.Profile, task bool) string {
	switch {
	case profile.CarriesInstructions():
		return instructionChannel(profile)
	case task:
		return channelFirstMessage
	}
	return ""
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
// pack recorded as delivery, with text the bytes its route gives, "" for
// an open that reaches no agent, file the whole pack the session's
// context file holds, and owner the member it was resolved for. atStart
// is a pack whose write waits for its agent's start.
type contextPack struct {
	channel  string
	text     string
	file     string
	owner    domain.MemberID
	delivery *store.KnowledgeDelivery
	atStart  bool
}

// packsIn reports whether sessions in ws carry the context pack in place
// of the team memory brief: its knowledge switch selects the pack, and
// the server has the knowledge service and the coordination that carries
// the run instructions.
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

// holdForLaunch holds run's ownership for a launch, which reads the run's
// owner and gives the first delivery of the pack resolved for that owner
// under it, so a handoff never lands between the two. Only a launch waits
// for the hold, before it takes any other lock, and it takes no
// authorization or control lock while it holds it; a lock it takes then,
// such as the member's cache lock, is never held by one waiting for the
// hold. It waits at most launchOwnershipWait.
func (s *Scheduler) holdForLaunch(ctx context.Context, run domain.RunID) (func(), error) {
	ctx, cancel := context.WithTimeout(ctx, launchOwnershipWait)
	defer cancel()
	return s.holdOwnership(run, func(mu *ctxlock.Mutex) error { return mu.LockContext(ctx) })
}

// launchOwnershipWait bounds a launch's wait for the hold, which a
// handoff's transfer, or an open or first message that tried it, holds
// for a bounded time. It bounds nothing the launch does once it holds it.
var launchOwnershipWait = 2 * time.Minute

// keepLaunchHold keeps release, a launch's hold of run, for whoever gives
// the launch's first delivery to take.
func (s *Scheduler) keepLaunchHold(run domain.RunID, release func()) {
	if release == nil {
		return
	}
	s.ownersMu.Lock()
	defer s.ownersMu.Unlock()
	if s.launchHolds == nil {
		s.launchHolds = make(map[domain.RunID]func())
	}
	s.launchHolds[run] = release
}

// takeLaunchHold takes the release keepLaunchHold kept for run, nil when
// none is kept.
func (s *Scheduler) takeLaunchHold(run domain.RunID) func() {
	s.ownersMu.Lock()
	defer s.ownersMu.Unlock()
	release := s.launchHolds[run]
	delete(s.launchHolds, run)
	return release
}

// dropLaunchHold lets go of the hold kept for run, if one is.
func (s *Scheduler) dropLaunchHold(run domain.RunID) {
	if release := s.takeLaunchHold(run); release != nil {
		release()
	}
}

// TryHoldOwnership holds run's ownership, for a handoff's transfer of the
// run, and reports false at once while a launch's first delivery, or
// anyone else, holds it.
func (s *Scheduler) TryHoldOwnership(run domain.RunID) (func(), bool) {
	release, err := s.tryHoldOwnership(run)
	return release, err == nil
}

// errHandoffInProgress refuses what would otherwise wait for run's
// ownership: everything but a launch only tries the hold.
var errHandoffInProgress = errors.New("a handoff of this session is in progress; send it again")

// tryHoldOwnership is holdForLaunch that fails at once, with
// errHandoffInProgress, while someone else holds it.
func (s *Scheduler) tryHoldOwnership(run domain.RunID) (func(), error) {
	return s.holdOwnership(run, func(mu *ctxlock.Mutex) error {
		if !mu.TryLock() {
			return errHandoffInProgress
		}
		return nil
	})
}

// afterOwnership runs f in its own goroutine once run's ownership is next
// let go, at once when nobody holds it.
func (s *Scheduler) afterOwnership(run domain.RunID, f func()) {
	s.ownersMu.Lock()
	l := s.owners[run]
	if l != nil {
		l.freed = append(l.freed, f)
	}
	s.ownersMu.Unlock()
	if l == nil {
		s.goOwned(run, f)
	}
}

// goOwned runs f, which waited for run's ownership.
func (s *Scheduler) goOwned(run domain.RunID, f func()) {
	go s.handle("go on with a session whose handoff ended", run, "agent", f)
}

func (s *Scheduler) holdOwnership(run domain.RunID, lock func(*ctxlock.Mutex) error) (func(), error) {
	s.ownersMu.Lock()
	if s.owners == nil {
		s.owners = make(map[domain.RunID]*ownerLock)
	}
	l := s.owners[run]
	if l == nil {
		l = new(ownerLock)
		s.owners[run] = l
	}
	l.refs++
	s.ownersMu.Unlock()
	drop := func() {
		s.ownersMu.Lock()
		defer s.ownersMu.Unlock()
		if l.refs--; l.refs == 0 {
			delete(s.owners, run)
		}
	}
	if err := lock(&l.mu); err != nil {
		drop()
		return nil, err
	}
	return sync.OnceFunc(func() {
		l.mu.Unlock()
		s.ownersMu.Lock()
		freed := l.freed
		l.freed = nil
		s.ownersMu.Unlock()
		drop()
		for _, f := range freed {
			s.goOwned(run, f)
		}
	}), nil
}

// ownerLock lives only while someone holds or waits on it. freed runs
// once it is next let go.
type ownerLock struct {
	mu    ctxlock.Mutex
	refs  int
	freed []func()
}

// ownedRun is run with its owner as the store has it now, read under the
// session's ownership.
func (s *Scheduler) ownedRun(ctx context.Context, run *domain.Run) (*domain.Run, error) {
	stored, err := s.cfg.Store.GetRun(ctx, run.ID)
	if err != nil {
		return nil, fmt.Errorf("read the session's owner: %w", err)
	}
	owned := *run
	owned.MemberID = stored.MemberID
	return &owned, nil
}

// maxPackResolves bounds how often one launch resolves its pack again
// when the store finds it older than a purge.
const maxPackResolves = 3

// resolvePack resolves run's context pack, records it as its launch gives
// it on channel, puts it in the session's context file and, through
// publish when set, where the route reads it, and records that write. One
// session's packs are recorded, put in place and fenced one at a time, so
// only a purge between them reaches the store's fence after the bytes are
// in place: the pack is then resolved again, and its bytes replaced. A
// pack that cannot be built refuses the launch with the error. A failed
// write, or a failure to record it, is returned with the pack it was for.
// Whatever fails takes the session's context file out, so it never keeps
// an older pack, or one the store refused; a file that stays is
// errContextStayed.
func (s *Scheduler) resolvePack(ctx context.Context, run *domain.Run, route packRoute, publish func(*contextPack) error) (*contextPack, error) {
	unlock := s.lockPackFiles(run.ID)
	defer unlock()
	if publish == nil {
		publish = func(p *contextPack) error { return s.writeContext(run.ID, p) }
	}
	pack, err := s.resolvePackLocked(ctx, run, route, publish)
	if err != nil {
		if rerr := s.removeContextLocked(run.ID); rerr != nil {
			err = errors.Join(err, rerr)
		}
	}
	return pack, err
}

func (s *Scheduler) resolvePackLocked(ctx context.Context, run *domain.Run, route packRoute, publish func(*contextPack) error) (*contextPack, error) {
	for try := 1; ; try++ {
		pack, gen, err := s.recordPack(ctx, run, route)
		if err == nil {
			writeErr := publish(pack)
			if route.atStart && writeErr == nil {
				return pack, nil
			}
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
		if errors.Is(err, store.ErrConflict) && try < maxPackResolves {
			continue
		}
		if gen > 0 {
			if ferr := s.cfg.Store.FailKnowledgeResolve(ctx, run.ID, gen, err); ferr != nil {
				err = errors.Join(err, ferr)
			}
		}
		return nil, fmt.Errorf("build the context pack: %w", err)
	}
}

// errContextStayed is a session's context file that could not be taken
// out: an open that gives no pack fails rather than leave it.
var errContextStayed = errors.New("the session's context file still holds an earlier pack")

// packFileLock lives only while someone holds or waits on it.
type packFileLock struct {
	mu   sync.Mutex
	refs int
}

// lockPackFiles holds run's pack files: its context file, its
// instructions file where it carries the pack, and its instruction
// argument's value.
// It is held for the store reads and writes and the file writes of one
// pack's recording or clearing, or of building and writing an agent's
// command and the files it reads, and nobody waits on ownership, a swap
// or another session while holding it.
func (s *Scheduler) lockPackFiles(run domain.RunID) func() {
	s.ownersMu.Lock()
	if s.packFiles == nil {
		s.packFiles = make(map[domain.RunID]*packFileLock)
	}
	l := s.packFiles[run]
	if l == nil {
		l = new(packFileLock)
		s.packFiles[run] = l
	}
	l.refs++
	s.ownersMu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		s.ownersMu.Lock()
		defer s.ownersMu.Unlock()
		if l.refs--; l.refs == 0 {
			delete(s.packFiles, run)
		}
	}
}

// writeContext puts pack in run's context file, and takes out the
// instruction argument's value, which holds an earlier pack.
func (s *Scheduler) writeContext(run domain.RunID, pack *contextPack) error {
	c := s.coordinationSeam()
	if err := c.writeFiles(run, contextFiles(nil, pack)); err != nil {
		return fmt.Errorf("write the session's context file: %w", err)
	}
	if err := c.removeFile(run, coordtransport.InstructionArgName); err != nil {
		return fmt.Errorf("%w: %w", errContextStayed, err)
	}
	return nil
}

// contextFiles adds pack's context file to files.
func contextFiles(files map[string][]byte, pack *contextPack) map[string][]byte {
	if files == nil {
		files = make(map[string][]byte, 1)
	}
	files[coordtransport.ContextName] = []byte(pack.file)
	return files
}

// CurrentContextPack is the whole pack session run was given last, for a
// hook to give it again: "" while its workspace's knowledge switch is off,
// and when that delivery was not given, was resolved for a member other
// than the session's owner, or a purge deleted its text. Giving it again
// records nothing: the agent gets bytes a delivery already records.
func (s *Scheduler) CurrentContextPack(ctx context.Context, run domain.RunID) (string, error) {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return "", fmt.Errorf("read the session: %w", err)
	}
	packed, err := s.carriesPack(ctx, r.WorkspaceID)
	if err != nil || !packed {
		return "", err
	}
	latest, err := s.cfg.Store.LatestKnowledgeDelivery(ctx, run)
	if err != nil {
		return "", fmt.Errorf("read the session's context pack: %w", err)
	}
	if latest == nil || latest.Member != r.MemberID || latest.File != store.KnowledgeFileWritten {
		return "", nil
	}
	d, err := s.cfg.Store.GetKnowledgeDelivery(ctx, latest.ID)
	if err != nil {
		return "", fmt.Errorf("read the session's context pack: %w", err)
	}
	return d.Body, nil
}

// removeContext takes run's context file and its instruction argument's
// value out, so neither holds a pack: what an open that gives none, or
// gives what the switch off gives, leaves.
func (s *Scheduler) removeContext(run domain.RunID) error {
	unlock := s.lockPackFiles(run)
	defer unlock()
	return s.removeContextLocked(run)
}

func (s *Scheduler) removeContextLocked(run domain.RunID) error {
	c := s.coordinationSeam()
	if c == nil || c.svc == nil {
		return nil
	}
	for _, name := range []string{coordtransport.ContextName, coordtransport.InstructionArgName} {
		if err := c.removeFile(run, name); err != nil {
			return fmt.Errorf("%w: %w", errContextStayed, err)
		}
	}
	return nil
}

// openPack is resolvePack for an open, which gives no pack when it cannot
// build one: the open goes on without, and the session's timeline says
// why. It fails only when the session's context file could not be taken
// out.
func (s *Scheduler) openPack(ctx context.Context, run *domain.Run, route packRoute) (*contextPack, error) {
	pack, err := s.resolvePack(ctx, run, route, s.whileStanding(ctx, run, nil))
	if errors.Is(err, errContextStayed) {
		return nil, err
	}
	if err != nil {
		s.publishTimeline(ctx, run.WorkspaceID, run.ID, "", events.TimelineNote, "context pack not given: "+err.Error())
		return nil, nil
	}
	if !route.atStart {
		s.notePack(ctx, run, pack)
	}
	return pack, nil
}

var (
	errPackWithdrawn = errors.New("withdrawn")
	errKnowledgeOff  = errors.New("the knowledge switch is off")
	errPackPurged    = errors.New("a purge deleted its text")
	errPackReplaced  = errors.New("a newer pack replaced it")
)

// packWithdrawn is why pack, nil for none, may no longer be written to
// run's files: errKnowledgeOff, errPackPurged or errPackReplaced; nil
// while it stands. packed is the knowledge switch. The caller holds the
// session's pack files, so no switch-off or purge sweep falls between this
// read and the write.
func (s *Scheduler) packWithdrawn(ctx context.Context, run *domain.Run, pack *contextPack) (packed bool, why, err error) {
	if packed, err = s.carriesPack(ctx, run.WorkspaceID); err != nil {
		return false, nil, err
	}
	if !packed {
		return false, errKnowledgeOff, nil
	}
	if pack == nil {
		return true, nil, nil
	}
	latest, err := s.cfg.Store.LatestKnowledgeDelivery(ctx, run.ID)
	if err != nil {
		return true, nil, fmt.Errorf("read the session's context pack: %w", err)
	}
	if latest == nil || latest.ID != pack.delivery.ID {
		return true, errPackReplaced, nil
	}
	purged, err := s.packPurged(ctx, latest)
	if err != nil || !purged {
		return true, nil, err
	}
	return true, errPackPurged, nil
}

// whileStanding is publish, the context file's write when nil, once
// packWithdrawn finds the pack still standing; otherwise nothing is
// written and the write fails with errPackWithdrawn and why.
func (s *Scheduler) whileStanding(ctx context.Context, run *domain.Run, publish func(*contextPack) error) func(*contextPack) error {
	if publish == nil {
		publish = func(p *contextPack) error { return s.writeContext(run.ID, p) }
	}
	return func(p *contextPack) error {
		_, why, err := s.packWithdrawn(ctx, run, p)
		if err != nil {
			return err
		}
		if why != nil {
			return fmt.Errorf("%w: %w", errPackWithdrawn, why)
		}
		return publish(p)
	}
}

// startedPack records the write of a pack its agent's start gives:
// written once the conversation opened with it, failed with startErr, the
// error that kept the conversation from opening.
func (s *Scheduler) startedPack(ctx context.Context, run *domain.Run, pack *contextPack, startErr error) {
	ctx = context.WithoutCancel(ctx)
	if err := s.cfg.Store.RecordKnowledgeStart(ctx, pack.delivery.ID, startErr); err != nil {
		s.publishTimeline(ctx, run.WorkspaceID, run.ID, "", events.TimelineNote, "context pack not recorded: "+err.Error())
		return
	}
	s.notePack(ctx, run, pack)
}

// notePack says in the session's timeline that pack's delivery was
// recorded, which a mounted Context section reads again on.
func (s *Scheduler) notePack(ctx context.Context, run *domain.Run, pack *contextPack) {
	s.publishTimeline(ctx, run.WorkspaceID, run.ID, "", events.TimelineNote,
		fmt.Sprintf("context pack v%d recorded at %s", pack.delivery.Seq, pack.delivery.Event))
}

// recordPack is one resolve of run's pack under a new resolve mark, which
// it returns, 0 when none was given. Both forms come from one resolve.
func (s *Scheduler) recordPack(ctx context.Context, run *domain.Run, route packRoute) (*contextPack, int64, error) {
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
	whole, given, err := s.cfg.Memory.KnowledgePack(ctx, run.MemberID, protocol.KnowledgeContextParams{RunID: string(run.ID)}, quoted, func(hash string) int {
		seq = store.NextKnowledgeSeq(latest, hash)
		return seq
	})
	if err != nil {
		return nil, gen, err
	}
	if route.unreached {
		given = protocol.KnowledgeContextResult{}
	}
	p := &store.KnowledgePack{RunID: run.ID, Member: run.MemberID, Resolve: gen, Seq: seq, Hash: whole.Hash, Event: route.event, Channel: route.channel,
		Attempt: route.attempt, Unreached: route.unreached, Body: whole.Text, InlineBody: given.Text}
	if latest != nil {
		p.After = latest.ID
	}
	p.Lines = append(packLines(store.KnowledgeFormFile, whole.Lines), packLines(store.KnowledgeFormInline, given.Lines)...)
	d, err := s.cfg.Store.RecordKnowledgePack(ctx, p)
	if err != nil {
		return nil, gen, err
	}
	return &contextPack{channel: route.channel, text: given.Text, file: whole.Text, owner: run.MemberID, delivery: d, atStart: route.atStart}, gen, nil
}

// withPack is a session's instructions followed by the context pack they
// carry on its route. A session given no instructions is given no pack.
func withPack(instructions string, pack *contextPack) string {
	if instructions == "" || pack == nil || pack.text == "" {
		return instructions
	}
	return instructions + "\n\n" + pack.text
}

// packLines are a pack's lines in form.
func packLines(form string, lines []protocol.KnowledgeContextLine) []store.KnowledgePackLine {
	out := make([]store.KnowledgePackLine, 0, len(lines))
	for _, l := range lines {
		line := store.KnowledgePackLine{ItemID: l.ID, Version: l.Version, Form: form, Block: l.Block, Shown: l.Shown, Why: l.Why}
		if l.Session {
			line.ItemID, line.RunID = "", domain.RunID(l.ID)
		}
		out = append(out, line)
	}
	return out
}

// settleFirstMessage records the pack session run's newest delivery
// still waits to give with the first message as given, or as not given
// for reason: what gives the agent its instructions now gives what the
// switch off gives.
func (s *Scheduler) settleFirstMessage(ctx context.Context, run domain.RunID, given bool, reason string) error {
	latest, err := s.cfg.Store.LatestKnowledgeDelivery(ctx, run)
	if err != nil {
		return fmt.Errorf("read the session's context pack: %w", err)
	}
	if latest == nil || latest.FirstMessage != store.KnowledgeFirstMessageWaiting {
		return nil
	}
	if given {
		reason = ""
	}
	return s.cfg.Store.SettleKnowledgeFirstMessage(ctx, latest.ID, given, reason)
}

// restoreInstructionsFile gives the open of a Standard agent whose process
// survives what the switch off gives it: where an earlier launch or open
// gave the pack in its instructions file, the file gets what provision
// writes without the pack. It records no delivery.
func (s *Scheduler) restoreInstructionsFile(ctx context.Context, entry *supervised) error {
	latest, err := s.cfg.Store.LatestKnowledgeDelivery(ctx, entry.runID)
	if err != nil {
		return fmt.Errorf("read the session's context pack: %w", err)
	}
	if latest == nil || latest.Channel != channelFile {
		return nil
	}
	run, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		return fmt.Errorf("read the session: %w", err)
	}
	profile, _, err := s.launchProfile(ctx, run.MemberID, run.AccountMember(), run.Harness)
	if err != nil {
		return err
	}
	unlock := s.lockPackFiles(run.ID)
	defer unlock()
	return s.writeInstructionsFile(ctx, entry, run, profile, false, nil)
}

// instructionFiles are the session-directory files that give profile's
// Standard agent its instructions: its instructions file, and the value
// of its instruction argument.
func instructionFiles(profile harness.Profile, instructions string) map[string][]byte {
	files := map[string][]byte{}
	if profile.InstructionsFile != "" {
		files[profile.InstructionsFile] = []byte(instructions + "\n")
	}
	if len(profile.InstructionArgs) > 0 {
		files[coordtransport.InstructionArgName] = []byte(profile.InstructionArgValue(instructions))
	}
	return files
}

// writeInstructionsFile writes the instruction files of entry's Standard
// agent of profile with what provision writes for run, with pack where
// packed, and pack in the session's context file. With no pack, the
// context file is taken out. The caller holds the session's pack files,
// and only resolvePack writes a pack.
func (s *Scheduler) writeInstructionsFile(ctx context.Context, entry *supervised, run *domain.Run, profile harness.Profile, packed bool, pack *contextPack) error {
	s.mu.Lock()
	native, cid := harness.NativeLaunch{IdleWake: entry.idleWake}, entry.containerID
	s.mu.Unlock()
	instructions, err := s.launchInstructions(ctx, run, profile, native, s.createdCLI(), s.containerDir(ctx, cid), packed, pack)
	if err != nil {
		return err
	}
	files := instructionFiles(profile, instructions)
	if pack == nil {
		if err = s.removeContextLocked(run.ID); err != nil {
			return err
		}
	} else {
		contextFiles(files, pack)
	}
	if err = s.coordinationSeam().writeFiles(run.ID, files); err != nil {
		return fmt.Errorf("write the session's instructions: %w", err)
	}
	return nil
}
