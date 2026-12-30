package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const (
	// sizePendingFor is how long an accepted size change waits for its
	// turn to end and for everyone asked to allow it.
	sizePendingFor = 30 * time.Minute
	// sizeTurnPoll and sizeAskPoll are how often an accepted size change
	// looks for the end of its turn and, once that came, at its answers.
	sizeTurnPoll = time.Second
	sizeAskPoll  = 5 * time.Second
	// sizeSavedMax is the memory limit above which a session VM is stopped
	// where a smaller one is saved to disk.
	sizeSavedMax = 16 << 30
)

// sizeAsking is the accepted size change of a session, with the turn that
// was under way when it was asked. A server restart forgets it, and drops
// the operation.
type sizeAsking struct {
	op          string
	turn        time.Time
	sleepGen    uint64
	cid         runtime.ID
	answered    chan struct{}
	interrupted bool
}

// sizeWake marks the wake that starts a sandbox stopped for a size change.
type sizeWake struct{}

// driveSize takes run's pending size change op to its end: dropped, or
// the restart.
func (s *Scheduler) driveSize(run domain.RunID, ask *sizeAsking) {
	defer func() {
		s.mu.Lock()
		if e := s.runs[run]; e != nil && e.sizeAsk == ask {
			e.sizeAsk = nil
		}
		s.mu.Unlock()
	}()
	for wait := sizeTurnPoll; ; {
		select {
		case <-s.superCtx.Done():
			return
		case <-ask.answered:
		case <-time.After(wait):
		}
		var done bool
		if done, wait = s.settleSize(s.superCtx, run, ask.op); done {
			return
		}
	}
}

// settleSize takes one look at run's pending size change id. It reports
// whether the change ended, and else how long until the next look.
func (s *Scheduler) settleSize(ctx context.Context, run domain.RunID, id string) (done bool, wait time.Duration) {
	op, err := s.cfg.Store.OpenSizeOp(ctx, run)
	if errors.Is(err, store.ErrNotFound) || err == nil && (op.ID != id || op.State != store.SizeOpPending) {
		return true, 0
	}
	if err != nil {
		slog.Warn("scheduler: read a session's size change", "run", run, "error", err)
		return false, sizeAskPoll
	}
	s.mu.Lock()
	entry := s.runs[run]
	var why string
	quiet := false
	switch {
	case entry == nil || entry.gone || !entry.status.Live() || entry.endingLocked() || entry.finalizing:
		why = "the session's sandbox ended first"
	case entry.sizeAsk == nil || entry.sizeAsk.op != id:
		why = "the server lost track of the turn that asked"
	case entry.containerID != entry.sizeAsk.cid || entry.sleepGen != entry.sizeAsk.sleepGen:
		why, quiet = "the session's sandbox changed before the restart", true
	case entry.helper != nil || entry.sharesVMLocked():
		why = SizeRunning + ": " + sizeSharedVM
	case entry.sizeAsk.interrupted:
		why, quiet = "the turn that asked was interrupted", true
	case !entry.turnStartedAt.Equal(entry.sizeAsk.turn):
		why, quiet = "another turn began before the restart", true
	}
	var enhanced bool
	var facts idleFacts
	if entry != nil {
		enhanced, facts = entry.acp && entry.launchMode == domain.LaunchACP, s.factsLocked(entry, entry.awake-entry.conns)
	}
	s.mu.Unlock()
	if why != "" {
		s.dropSize(ctx, op, why, quiet)
		return true, 0
	}
	postpone := func(until, now time.Time) (bool, time.Duration) {
		if deferErr := s.deferSize(ctx, op, until, now); deferErr != nil {
			slog.Warn("scheduler: defer a size change", "run", run, "error", deferErr)
			return false, sizeAskPoll
		}
		return true, 0
	}
	if op.AskedAt != nil {
		answers, readErr := s.cfg.Store.SizeConsents(ctx, op.ID)
		if readErr != nil {
			slog.Warn("scheduler: read answers to a size change", "run", run, "error", readErr)
			return false, sizeAskPoll
		}
		now := s.cfg.Now()
		if state, until, _ := sizeConsent(now, *op.AskedAt, nil, answers); state == sizeConsentDeferred {
			return postpone(until, now)
		}
	}
	if s.cfg.Now().Sub(op.CreatedAt) >= sizePendingFor {
		if op.AskedAt != nil {
			now := s.cfg.Now()
			return postpone(now.Add(sizeAskDefers), now)
		}
		s.dropSize(ctx, op, "30 minutes passed before the turn that asked ended", false)
		return true, 0
	}
	if facts.busy != "" || s.agentAtWork(entry) || s.sessionFacts(run, enhanced, true, facts).busy != "" {
		return false, sizeTurnPoll
	}
	f, err := s.readSizeFacts(ctx, run, op.AskedBy, op.ToSize)
	if err != nil {
		slog.Warn("scheduler: read what a size change is judged on", "run", run, "error", err)
		return false, sizeAskPoll
	}
	if err = s.checkSizeStart(op); err != nil {
		s.dropSize(ctx, op, err.Error(), false)
		return true, 0
	}
	if op.VMGeneration != f.generation || f.from.Name != op.FromSize || f.from.MemoryBytes != op.FromMemory || f.to.MemoryBytes != op.ToMemory {
		s.dropSize(ctx, op, "the session's sandbox or its sizes changed", true)
		return true, 0
	}
	f.ask.recent = slices.DeleteFunc(f.ask.recent, func(o *store.SizeOp) bool { return o.ID == op.ID })
	verdict, err := judgeSize(f.ask)
	if err != nil || verdict.Outcome != SizeAccepted {
		refused := verdict.Outcome + ": " + verdict.Detail
		if err != nil {
			refused = err.Error()
		}
		s.dropSize(ctx, op, refused, false)
		return true, 0
	}
	state, err := s.settleSizeAsk(ctx, op, f.card(ctx, s, op), f.asked)
	switch {
	case err != nil:
		slog.Warn("scheduler: ask about a session's size change", "run", run, "error", err)
		return false, sizeAskPoll
	case state == sizeConsentDeferred:
		return true, 0
	case state == sizeConsentWaiting:
		return false, sizeAskPoll
	}
	return s.restartAtSize(ctx, entry, op, f), sizeTurnPoll
}

// dropSize ends pending op with nothing stopped and tells its session's
// agent why. A quiet notice starts no turn: a person drives the session.
func (s *Scheduler) dropSize(ctx context.Context, op *store.SizeOp, why string, quiet bool) {
	if _, err := s.cfg.Store.AdvanceSizeOp(ctx, op.ID, store.SizeOpPending, store.SizeOpDropped, why, s.cfg.Now()); err != nil {
		if !errors.Is(err, store.ErrConflict) {
			slog.Warn("scheduler: drop a session's size change", "run", op.RunID, "error", err)
		}
		return
	}
	if err := s.HideSizeRequests(ctx, op.RunID); err != nil {
		slog.Warn("scheduler: take down the requests of a dropped size change", "run", op.RunID, "error", err)
	}
	s.sizeNotice(ctx, op, "dropped", quiet,
		"Dropped: the restart of this session's sandbox at "+op.ToSize+" did not happen: "+strings.TrimSuffix(why, ".")+". Nothing stopped: it keeps "+op.FromSize+".")
}

// sizeNotice writes op's session's agent body, once per what. A quiet one
// starts no turn.
func (s *Scheduler) sizeNotice(ctx context.Context, op *store.SizeOp, what string, quiet bool, body string) {
	key := "size:" + op.ID + ":" + what
	var err error
	if quiet {
		c, cerr := s.RequireCoordination()
		inbox, ok := c.(interface {
			NotifyQuiet(ctx context.Context, run domain.RunID, body, key string) (string, error)
		})
		if cerr != nil || !ok {
			return
		}
		_, err = inbox.NotifyQuiet(ctx, op.RunID, body, key)
	} else {
		err = carrySessions{s}.Message(ctx, op.RunID, body, key)
	}
	if err != nil {
		slog.Warn("scheduler: tell a session's agent of its size change", "run", op.RunID, "what", what, "error", err)
	}
}

// reserveSize sets aside, before the stop, the memory cid's VM does not
// hold yet of what it may hold at a limit of to bytes. The session's
// standing claim at its present size gives way to it in the same step.
func (s *Scheduler) reserveSize(ctx context.Context, run domain.RunID, cid runtime.ID, limits runtime.MemoryLimitRuntime, to int64) (release func(), err error) {
	held, limit := int64(s.vmMemoryUse(ctx)[cid]), limits.HostMemory(to)
	return s.tryReserveCapacity(ctx, &memoryClaim{bytes: uint64(max(0, limit-held)), limit: uint64(limit), op: opSize, run: run, wake: true, resizes: cid})
}

// sizeReserved reports whether a restart of cid at another size holds a
// claim; with a limit it first makes that claim count for a VM that may
// hold limit bytes, as for its start at the old size.
func (s *Scheduler) sizeReserved(cid runtime.ID, limit int64) bool {
	s.capacityGate <- struct{}{}
	defer func() { <-s.capacityGate }()
	i := slices.IndexFunc(s.memoryClaims, func(c *memoryClaim) bool { return c.resizes == cid })
	if i >= 0 && limit > 0 {
		s.memoryClaims[i].limit = uint64(limit)
	}
	return i >= 0
}

// setSizeClaim makes cid's session count at limit bytes, what its VM may
// hold, in every memory test while its VM holds memory; 0 ends the claim.
func (s *Scheduler) setSizeClaim(cid runtime.ID, limit int64) {
	s.capacityGate <- struct{}{}
	defer func() { <-s.capacityGate }()
	if limit <= 0 {
		delete(s.sizeClaims, cid)
		return
	}
	if s.sizeClaims == nil {
		s.sizeClaims = map[runtime.ID]uint64{}
	}
	s.sizeClaims[cid] = uint64(limit)
}

// claimSize makes cid's session count at what its VM may hold at the size
// done op gave it. The launch size claims nothing.
func (s *Scheduler) claimSize(cid runtime.ID, op *store.SizeOp) {
	limits, ok := s.resizable(cid)
	if !ok || op.ToSize == launchSize {
		s.setSizeClaim(cid, 0)
		return
	}
	s.setSizeClaim(cid, limits.HostMemory(op.ToMemory))
}

// restartAtSize stops entry's sandbox and starts it at op's size, once
// nothing runs in the session, and reports whether op ended. A session that
// took up work again is left alone for the next look.
func (s *Scheduler) restartAtSize(ctx context.Context, entry *supervised, op *store.SizeOp, f *sizeFacts) (done bool) {
	entry.lifecycleMu.Lock()
	run := entry.runID
	s.mu.Lock()
	facts := s.factsLocked(entry, entry.awake-entry.conns)
	if s.runs[run] != entry || entry.changeHoldLocked() != "" || !entry.asleepSince.IsZero() || facts.busy != "" || entry.containerID != f.cid ||
		entry.resizing != nil || entry.sizeAsk == nil || entry.sizeAsk.op != op.ID || entry.sizeAsk.interrupted ||
		entry.sleepGen != entry.sizeAsk.sleepGen || !entry.turnStartedAt.Equal(entry.sizeAsk.turn) || s.heldLocked(run) != nil || s.guestsNeeded[f.cid] > 0 {
		s.mu.Unlock()
		entry.lifecycleMu.Unlock()
		return false
	}
	entry.sleeping = true
	entry.sleepDone = make(chan struct{})
	entry.resizing = make(chan struct{})
	defer s.endResize(entry)
	awake := domain.AwakeSession{Run: run, Member: entry.memberID, OnMachine: entry.onMachine, Since: entry.startedAt, Working: true}
	enhanced := entry.acp && entry.launchMode == domain.LaunchACP
	s.mu.Unlock()
	// The agent may have started a turn of its own since the look.
	if s.agentAtWork(entry) || s.sessionFacts(run, enhanced, true, facts).busy != "" {
		s.endSleep(entry, false)
		entry.lifecycleMu.Unlock()
		return false
	}
	release, err := s.reserveSize(ctx, run, f.cid, f.limits, op.ToMemory)
	if err != nil {
		s.endSleep(entry, false)
		entry.lifecycleMu.Unlock()
		s.dropSize(ctx, op, SizeNoRoom+": "+err.Error(), false)
		return true
	}
	// Keep the VM's place through both starts. Release memory before
	// returning the place to a waiting wake if neither start succeeds.
	defer s.keepAwakePlace(awake).release()
	defer release()
	keepClaim := func() {
		if op.FromSize != launchSize {
			s.setSizeClaim(f.cid, f.limits.HostMemory(op.FromMemory))
		}
	}
	// Nothing new can enter the sandbox through holdSandbox after sleeping
	// is set. Include every connection admitted before that boundary.
	last, err := s.readSizeFacts(ctx, run, op.AskedBy, op.ToSize)
	s.mu.Lock()
	// An admitted connection may still be registering its member.
	changed := last == nil || entry.conns > last.tracked || entry.sizeAsk == nil || entry.sizeAsk.interrupted || !entry.turnStartedAt.Equal(entry.sizeAsk.turn) ||
		entry.sharesVMLocked() || entry.endingLocked() || entry.killRequested || entry.finalizing || s.heldLocked(run) != nil
	s.mu.Unlock()
	if err != nil || changed || last.ask.terminalWait || last.ask.sharedVM || last.generation != op.VMGeneration ||
		!slices.Equal(last.asked, f.asked) || sizeCardGrew(op.Card, last.card(ctx, s, op)) {
		s.endSleep(entry, false)
		keepClaim()
		entry.lifecycleMu.Unlock()
		return false
	}
	now := s.cfg.Now()
	if now.Sub(op.CreatedAt) >= sizePendingFor {
		s.endSleep(entry, false)
		keepClaim()
		entry.lifecycleMu.Unlock()
		return false
	}
	if _, err = s.cfg.Store.AdvanceSizeOp(ctx, op.ID, store.SizeOpPending, store.SizeOpStopping, "", now); err != nil {
		s.endSleep(entry, false)
		keepClaim()
		entry.lifecycleMu.Unlock()
		if errors.Is(err, store.ErrSharedVM) {
			s.dropSize(ctx, op, SizeRunning+": "+sizeSharedVM, false)
			return true
		}
		slog.Warn("scheduler: record a size change before its stop", "run", run, "error", err)
		return false
	}
	if err = s.checkSizeStart(op); err == nil {
		err = s.markAsleep(entry, now)
	}
	if err != nil {
		s.endSleep(entry, false)
		keepClaim()
		entry.lifecycleMu.Unlock()
		if _, dropErr := s.cfg.Store.AdvanceSizeOp(ctx, op.ID, store.SizeOpStopping, store.SizeOpDropped, errLine(err), s.cfg.Now()); dropErr != nil {
			slog.Warn("scheduler: drop a size change whose stop could not be recorded", "run", run, "error", dropErr)
		}
		s.sizeNotice(ctx, op, "dropped", false, "The restart did not happen. Nothing changed. "+errLine(err))
		return true
	}
	if err = s.HideSizeRequests(ctx, run); err != nil {
		slog.Warn("scheduler: take down the requests of a size change", "run", run, "error", err)
	}
	stopErr := s.stopVMKeepingDisks(ctx, entry, "to restart it at another size",
		"Stopped this session's VM to restart it at "+op.ToSize+" ("+sizeLabel(f.to)+"), from "+op.FromSize+": the processes it ran have stopped; its disks, checkout and files are kept")
	s.endSleep(entry, true)
	stopped := stopErr == nil
	if !stopped {
		info, inspectErr := s.cfg.Runtime.Inspect(context.WithoutCancel(ctx), f.cid)
		stopped = inspectErr == nil && info.Exited
	}
	if !stopped {
		keepClaim()
		entry.lifecycleMu.Unlock()
		why := "the sandbox could not be stopped: " + errLine(stopErr)
		if _, err = s.cfg.Store.AdvanceSizeOp(ctx, op.ID, store.SizeOpStopping, store.SizeOpDropped, why, s.cfg.Now()); err != nil {
			slog.Warn("scheduler: drop a size change whose stop failed", "run", run, "error", err)
		}
		if err = s.wakeAfterSize(ctx, entry); err != nil {
			slog.Warn("scheduler: wake a session whose size change was dropped", "run", run, "error", err)
		}
		s.sizeNotice(ctx, op, "dropped", false, "Dropped: the restart of this session's sandbox at "+op.ToSize+" did not happen: "+why+". It keeps "+op.FromSize+".")
		return true
	}
	starting, err := s.cfg.Store.AdvanceSizeOp(ctx, op.ID, store.SizeOpStopping, store.SizeOpStarting, "", s.cfg.Now())
	if err == nil {
		err = s.checkSizeStart(op)
	}
	if err == nil {
		err = f.limits.SetMemoryLimit(ctx, f.cid, op.ToMemory)
	}
	entry.lifecycleMu.Unlock()
	if starting == nil {
		// The operation stays stopping with its sandbox stopped: the next
		// server start goes on with it.
		slog.Warn("scheduler: record that a size change stopped its sandbox", "run", run, "error", err)
		return true
	}
	s.finishSize(ctx, entry, starting, f.limits, f.cid, err, sizeStopLines(f.stops))
	return true
}

func (s *Scheduler) endResize(entry *supervised) {
	s.mu.Lock()
	close(entry.resizing)
	entry.resizing = nil
	s.mu.Unlock()
}

// wakeAfterSize starts entry's sandbox, stopped for a size change, as it
// stands.
func (s *Scheduler) wakeAfterSize(ctx context.Context, entry *supervised) error {
	wakeCtx, cancel := context.WithTimeout(context.WithValue(context.WithoutCancel(ctx), sizeWake{}, true), wakeTimeout)
	defer cancel()
	return s.wake(context.WithValue(wakeCtx, noSandboxBuild{}, true), entry)
}

// lockSizeVM takes the lifecycle lock only if the VM still belongs to the
// resize. An end can remove it while the lock is let go for a wake.
func (s *Scheduler) lockSizeVM(entry *supervised, cid runtime.ID) bool {
	entry.lifecycleMu.Lock()
	s.mu.Lock()
	current := s.runs[entry.runID] == entry && !entry.gone && entry.containerID == cid
	s.mu.Unlock()
	if !current {
		entry.lifecycleMu.Unlock()
	}
	return current
}

// finishSize starts entry's stopped sandbox for op, which is starting and
// whose memory limit was set unless setErr says why not, and ends op: done
// at the new size, or undone at the old one on the same disks when the
// start at the new one fails. Then it sends the agent the one prompt that
// says which, and what stopped.
func (s *Scheduler) finishSize(ctx context.Context, entry *supervised, op *store.SizeOp, limits runtime.MemoryLimitRuntime, cid runtime.ID, setErr error, stops []string) {
	ctx = context.WithoutCancel(ctx)
	run := entry.runID
	startErr := setErr
	// A server restart forgot the claim the restart held.
	if startErr == nil && !s.sizeReserved(cid, 0) {
		release, err := s.reserveSize(ctx, run, cid, limits, op.ToMemory)
		if err == nil {
			defer release()
		}
		startErr = err
	}
	if startErr == nil {
		startErr = s.checkSizeStart(op)
	}
	if startErr == nil {
		startErr = s.wakeAfterSize(ctx, entry)
	}
	if startErr == nil {
		if !s.lockSizeVM(entry, cid) {
			return
		}
		s.claimSize(cid, op)
		_, err := s.cfg.Store.CompleteSizeOp(ctx, op.ID, s.recordsSizes(), s.cfg.Now())
		entry.lifecycleMu.Unlock()
		if err != nil {
			slog.Warn("scheduler: record a finished size change", "run", run, "error", err)
			return
		}
		s.sizeNotice(ctx, op, "done", false, sizeDonePrompt(op, stops))
		return
	}
	slog.Warn("scheduler: start a session's sandbox at its new size; starting it at the old one", "run", run, "size", op.ToSize, "error", startErr)
	why := "the start at " + op.ToSize + " failed: " + errLine(startErr)
	if _, err := s.cfg.Store.AdvanceSizeOp(ctx, op.ID, store.SizeOpStarting, store.SizeOpReverting, why, s.cfg.Now()); err != nil {
		slog.Warn("scheduler: record the undoing of a size change", "run", run, "error", err)
		return
	}
	s.revertSize(ctx, entry, op, limits, cid, why, stops)
}

// A failed wake can leave the new VM running or saved. Its memory belongs
// to the failed start and cannot be used at the old limit. Caller holds
// entry.lifecycleMu.
func (s *Scheduler) stopFailedSizeStart(ctx context.Context, entry *supervised, cid runtime.ID) error {
	if err := s.stopSandbox(ctx, entry, cid); err != nil {
		return err
	}
	return s.recordSaved(entry, vmStoppedForSize, nil)
}

// revertSize starts entry's sandbox at op's old size, on the same disks,
// and ends op, which is reverting, as undone. A sandbox that does not
// start stays stopped at the old size for the session's next use.
func (s *Scheduler) revertSize(ctx context.Context, entry *supervised, op *store.SizeOp, limits runtime.MemoryLimitRuntime, cid runtime.ID, why string, stops []string) {
	run := entry.runID
	if !s.lockSizeVM(entry, cid) {
		return
	}
	err := s.stopFailedSizeStart(ctx, entry, cid)
	if err == nil {
		err = limits.SetMemoryLimit(ctx, cid, op.FromMemory)
	}
	entry.lifecycleMu.Unlock()
	if err != nil {
		// The operation stays open: the next server start undoes it.
		slog.Warn("scheduler: give a session's sandbox its old memory limit back", "run", run, "error", err)
		return
	}
	s.sizeReserved(cid, limits.HostMemory(op.FromMemory))
	wakeErr := s.wakeAfterSize(ctx, entry)
	if !s.lockSizeVM(entry, cid) {
		return
	}
	if op.FromSize != launchSize {
		s.setSizeClaim(cid, limits.HostMemory(op.FromMemory))
	}
	_, err = s.cfg.Store.AdvanceSizeOp(ctx, op.ID, store.SizeOpReverting, store.SizeOpUndone, why, s.cfg.Now())
	entry.lifecycleMu.Unlock()
	if err != nil {
		slog.Warn("scheduler: record an undone size change", "run", run, "error", err)
		return
	}
	s.sizeNotice(ctx, op, "undone", false, sizeUndonePrompt(op, why, wakeErr, stops))
}

func errLine(err error) string {
	if err == nil {
		return ""
	}
	line, _, _ := strings.Cut(err.Error(), "\n")
	return line
}

func sizeStopped(stops []string) string {
	return "These stopped: " + strings.Join(append(slices.Clone(stops), "every process the session ran"), "; ") +
		". Kept: every file on disk, the checkout and the conversation. Cloudfield started nothing again: start what you still need."
}

func sizeDonePrompt(op *store.SizeOp, stops []string) string {
	return "Restarted: this session's sandbox now has the size " + op.ToSize + ", " + formatGiB(uint64(op.ToMemory)) + " of memory, in place of " +
		op.FromSize + ", " + formatGiB(uint64(op.FromMemory)) + ". " + sizeStopped(stops)
}

func sizeUndonePrompt(op *store.SizeOp, why string, wakeErr error, stops []string) string {
	text := "Not restarted at " + op.ToSize + ": " + why + ". This session's sandbox keeps the size " + op.FromSize + ", " +
		formatGiB(uint64(op.FromMemory)) + " of memory, on the same disks. " + sizeStopped(stops)
	if wakeErr != nil {
		text += " The sandbox did not start at " + op.FromSize + " either: " + errLine(wakeErr) + "."
	}
	return text
}

// recoverSizes goes on, after a server restart, with every size change the
// last server left open, as recoverSizeOp says, and counts the sizes
// sessions hold. Starts it owes run once recovery is over.
func (s *Scheduler) recoverSizes(ctx context.Context) {
	// A previous server may have left clocks open even when sizes are off now.
	defer s.recoverSizeUsage(ctx)
	open, err := s.cfg.Store.OpenSizeOps(ctx)
	if err != nil {
		slog.Warn("scheduler: list the size changes a restart left open", "error", err)
		return
	}
	for _, op := range open {
		s.recoverSize(ctx, op)
	}
	held, err := s.cfg.Store.HeldSizeOps(ctx)
	if err != nil {
		slog.Warn("scheduler: list the sizes sessions hold", "error", err)
		return
	}
	for _, op := range held {
		s.mu.Lock()
		entry := s.runs[op.RunID]
		var cid runtime.ID
		if entry != nil && !entry.gone {
			cid = entry.containerID
		}
		s.mu.Unlock()
		if cid != "" {
			row, err := s.cfg.Store.GetRun(ctx, op.RunID)
			if err != nil {
				slog.Warn("scheduler: read the session holding a size", "run", op.RunID, "error", err)
				continue
			}
			if row.VMGeneration == op.VMGeneration {
				s.claimSize(cid, op)
				continue
			}
		}
		s.returnSize(ctx, op.RunID, "", true)
	}
}

func (s *Scheduler) recoverSize(ctx context.Context, op *store.SizeOp) {
	s.mu.Lock()
	entry := s.runs[op.RunID]
	var cid runtime.ID
	if entry != nil && !entry.gone {
		cid = entry.containerID
	}
	s.mu.Unlock()
	limits, resizable := s.resizable(cid)
	if resizable && op.State == store.SizeOpReverting {
		entry.lifecycleMu.Lock()
		defer entry.lifecycleMu.Unlock()
	}
	if resizable {
		row, err := s.cfg.Store.GetRun(ctx, op.RunID)
		if err != nil {
			slog.Warn("scheduler: read the session of a size change", "run", op.RunID, "error", err)
			return
		}
		resizable = row.VMGeneration == op.VMGeneration
	}
	var running int64
	if resizable {
		info, err := s.cfg.Runtime.Inspect(ctx, cid)
		// Recovery may have saved a VM between Start and recordAwake.
		// Inspect reports it exited, but it still holds all its processes.
		var saved uint64
		if err == nil && info.Exited && op.State != store.SizeOpPending {
			saver, _ := s.saver(cid)
			saved, err = saver.SavedMemory(ctx, cid)
		}
		if err == nil && (!info.Exited || saved > 0) {
			if running, err = limits.MemoryLimit(ctx, cid); err != nil {
				slog.Warn("scheduler: read the memory limit of a sandbox whose size change a restart left open", "run", op.RunID, "error", err)
				return
			}
		} else if errors.Is(err, runtime.ErrNotFound) {
			resizable = false
		} else if err != nil {
			slog.Warn("scheduler: inspect a sandbox whose size change a restart left open", "run", op.RunID, "error", err)
			return
		}
	}
	if op.State == store.SizeOpReverting && running != 0 && running != op.FromMemory {
		s.mu.Lock()
		ours := s.runs[op.RunID] == entry && entry.containerID == cid && !entry.gone && entry.asleep() &&
			entry.changeHoldLocked() == "" && entry.helper == nil && !entry.sharesVMLocked() && s.heldLocked(op.RunID) == nil
		s.mu.Unlock()
		if !ours || running != op.ToMemory {
			slog.Warn("scheduler: cannot identify the failed start of a size change", "run", op.RunID)
			return
		}
		if err := s.stopFailedSizeStart(ctx, entry, cid); err != nil {
			slog.Warn("scheduler: stop the failed start of a size change after a restart", "run", op.RunID, "error", err)
			return
		}
		running = 0
	}
	next, step, detail := recoverSizeOp(op, running)
	if !resizable && next != store.SizeOpDropped {
		// The sandbox is gone: nothing is left to start at either size.
		next, step, detail = store.SizeOpUndone, sizeStepNone, "the session's sandbox was removed during the size change"
	}
	if resizable && running == 0 && (next == store.SizeOpUndone || next == store.SizeOpReverting) {
		if err := limits.SetMemoryLimit(ctx, cid, op.FromMemory); err != nil {
			slog.Warn("scheduler: give a sandbox its old memory limit back after a restart", "run", op.RunID, "error", err)
			return
		}
	}
	var setErr error
	if step == sizeStepStartNew {
		if setErr = s.checkSizeStart(op); setErr == nil {
			setErr = limits.SetMemoryLimit(ctx, cid, op.ToMemory)
		}
	}
	var moved *store.SizeOp
	var err error
	if next == store.SizeOpDone {
		moved, err = s.cfg.Store.CompleteSizeOp(ctx, op.ID, s.recordsSizes(), s.cfg.Now())
	} else {
		moved, err = s.cfg.Store.AdvanceSizeOp(ctx, op.ID, op.State, next, detail, s.cfg.Now())
	}
	if err != nil {
		slog.Warn("scheduler: go on with a size change a restart left open", "run", op.RunID, "error", err)
		return
	}
	switch {
	case next == store.SizeOpDropped:
		s.sizeNotice(ctx, moved, "dropped", false,
			"Dropped: the restart of this session's sandbox at "+op.ToSize+" did not happen: "+detail+". It keeps "+op.FromSize+".")
	case next == store.SizeOpDone:
		s.claimSize(cid, op)
		s.sizeNotice(ctx, moved, "done", false, sizeDonePrompt(moved, nil))
	case next == store.SizeOpUndone:
		s.sizeNotice(ctx, moved, "undone", false, sizeUndonePrompt(moved, detail, nil, nil))
	case step == sizeStepStartNew || step == sizeStepStartOld:
		s.mu.Lock()
		entry.resizing = make(chan struct{})
		s.mu.Unlock()
		s.afterRecovery(func() {
			defer s.endResize(entry)
			if step == sizeStepStartNew {
				s.finishSize(s.superCtx, entry, moved, limits, cid, setErr, nil)
			} else {
				s.revertSize(s.superCtx, entry, moved, limits, cid, detail, nil)
			}
		})
	}
}

// afterRecovery runs work once the sessions a restart left are reconciled.
func (s *Scheduler) afterRecovery(work func()) {
	s.goMove(func() {
		select {
		case <-s.recoveryReady:
			work()
		case <-s.superCtx.Done():
		}
	})
}

// returnSize ends the size run's sandbox has, at a stop that keeps its
// disks or, with removed, at the sandbox's removal, and reports whether a
// size ended. cid is the stopped sandbox, which gets its launch memory
// back; a size a person took outlasts a stop. The agent is told at its next
// turn of a size it took.
func (s *Scheduler) returnSize(ctx context.Context, run domain.RunID, cid runtime.ID, removed bool) bool {
	held, err := s.cfg.Store.HeldSizeOp(ctx, run)
	var returned *store.SizeOp
	switch {
	case errors.Is(err, store.ErrNotFound):
		if !removed || len(s.cfg.Sizes) == 0 {
			return false
		}
		_, err = s.cfg.Store.ReturnRunSize(ctx, run, "", true, s.recordsSizes(), s.cfg.Now())
	case err == nil:
		returned, err = s.cfg.Store.ReturnRunSize(ctx, run, held.ID, removed, s.recordsSizes(), s.cfg.Now())
	}
	if err != nil {
		slog.Warn("scheduler: end the size of a session's sandbox", "run", run, "error", err)
		return false
	}
	if cid != "" && (removed || returned != nil) {
		s.setSizeClaim(cid, 0)
	}
	if returned == nil {
		return false
	}
	if !removed {
		if err = s.settleSizeReturn(ctx, returned, cid); err != nil {
			slog.Warn("scheduler: a stopped sandbox keeps its size's memory until its next start", "run", run, "error", err)
		}
	}
	s.tellSizeReturned(ctx, returned)
	return true
}

// settleSizeReturn gives op's stopped sandbox cid its launch memory. One
// that could not be given it stays owed: wakeLive settles it before the
// sandbox starts.
func (s *Scheduler) settleSizeReturn(ctx context.Context, op *store.SizeOp, cid runtime.ID) error {
	limits, ok := s.resizable(cid)
	if !ok {
		return fmt.Errorf("scheduler: the sandbox of %s takes no memory limit", op.RunID)
	}
	if err := limits.SetMemoryLimit(ctx, cid, op.ReturnMemory); err != nil {
		return fmt.Errorf("scheduler: give the sandbox of %s its launch memory: %w", op.RunID, err)
	}
	return s.cfg.Store.SettleSizeReturn(ctx, op.ID)
}

// settleOwedSize gives entry's stopped sandbox the launch memory a size
// return still owes it. Caller holds entry.lifecycleMu.
func (s *Scheduler) settleOwedSize(ctx context.Context, entry *supervised, cid runtime.ID) error {
	if len(s.cfg.Sizes) == 0 {
		return nil
	}
	if ctx.Value(sizeWake{}) == nil {
		// A failed rollback can leave a stopped VM at its uncommitted
		// limit until recovery. Never boot it on an ordinary wake.
		op, err := s.cfg.Store.OpenSizeOp(ctx, entry.runID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if op != nil && op.State != store.SizeOpPending {
			return fmt.Errorf("scheduler: the session's size change needs recovery before it can wake")
		}
	}
	owed, err := s.cfg.Store.OwedSizeReturn(ctx, entry.runID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.settleSizeReturn(ctx, owed, cid)
}

// tellSizeReturned writes op's agent the one line that its size ended, for
// a size it took. It starts no turn; retellSizes writes one that failed.
func (s *Scheduler) tellSizeReturned(ctx context.Context, op *store.SizeOp) {
	if !op.LineOwed {
		return
	}
	s.mu.Lock()
	entry := s.runs[op.RunID]
	open := entry != nil && entry.status.Live() && !entry.finalizing && (entry.end == nil || entry.end.Kind != endKindEnding)
	s.mu.Unlock()
	if !open {
		// A session that ended has no next turn to tell.
		if err := s.cfg.Store.MarkSizeLineTold(ctx, op.ID); err != nil {
			slog.Warn("scheduler: settle the size line of an ended session", "run", op.RunID, "error", err)
		}
		return
	}
	c, err := s.RequireCoordination()
	inbox, ok := c.(interface {
		NotifyQuiet(ctx context.Context, run domain.RunID, body, key string) (string, error)
	})
	if err != nil || !ok {
		return
	}
	body := "Back at " + launchSize + ": this session's sandbox was stopped or released, which ended the size " + op.ToSize + ", " +
		formatGiB(uint64(op.ToMemory)) + " of memory. Its next start has " + launchSize + ", " + formatGiB(uint64(op.ReturnMemory)) + ".\n" +
		"Next: cloudfield-internal size"
	if _, err = inbox.NotifyQuiet(ctx, op.RunID, body, "size:"+op.ID+":returned"); err == nil {
		err = s.cfg.Store.MarkSizeLineTold(ctx, op.ID)
	}
	if err != nil {
		slog.Warn("scheduler: tell a session's agent its size ended", "run", op.RunID, "error", err)
	}
}

// retellSizes writes the notices of size changes that could not be written
// when they were due.
func (s *Scheduler) retellSizes(ctx context.Context) {
	if len(s.cfg.Sizes) == 0 {
		return
	}
	s.retellSizeDeferrals(ctx)
	owed, err := s.cfg.Store.OwedSizeLines(ctx)
	if err != nil {
		slog.Warn("scheduler: list untold size returns", "error", err)
		return
	}
	for _, op := range owed {
		s.tellSizeReturned(ctx, op)
	}
}

// stopAboveSaved stops entry's idle VM, whose memory limit is above what a
// sleep saves to disk, keeping its disks, and ends a size its agent took.
// Caller holds entry.lifecycleMu and marked the run asleep.
func (s *Scheduler) stopAboveSaved(ctx context.Context, entry *supervised, cid runtime.ID) error {
	err := s.stopVMKeepingDisks(ctx, entry, "whose memory is above what a sleep saves",
		"Stopped this idle session's VM instead of saving its memory to disk, as its memory limit is above "+formatGiB(sizeSavedMax)+
			": the processes it ran have stopped, and it starts again from its disk when it next wakes")
	if err != nil {
		return err
	}
	// The stop happened: its return is recorded whatever became of ctx.
	s.returnSize(context.WithoutCancel(ctx), entry.runID, cid, false)
	return nil
}

// aboveSaved reports whether cid's memory limit is above what a sleep saves
// to disk, on a server that has sizes.
func (s *Scheduler) aboveSaved(ctx context.Context, cid runtime.ID) bool {
	if len(s.cfg.Sizes) == 0 {
		return false
	}
	s.capacityGate <- struct{}{}
	sized := s.sizeClaims[cid] != 0
	<-s.capacityGate
	if !sized {
		return false
	}
	limits, ok := s.resizable(cid)
	if !ok {
		return false
	}
	limit, err := limits.MemoryLimit(ctx, cid)
	return err == nil && limit > sizeSavedMax
}
