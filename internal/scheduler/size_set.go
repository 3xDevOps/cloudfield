package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Size is a size above the launch size: the memory limit a session's
// sandbox restarts with, on the vCPUs it has.
type Size struct {
	Name        string
	MemoryBytes int64
}

// sizeReasonMax bounds the reason an ask carries onto a card.
const sizeReasonMax = 300

// ParseSizes reads the session-sizes setting: names of the form mem-<n>,
// each n GiB of memory, separated by commas, smallest first in the result.
func ParseSizes(list string) ([]Size, error) {
	var sizes []Size
	for _, name := range strings.Split(list, ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		digits, ok := strings.CutPrefix(name, "mem-")
		gib, err := strconv.ParseInt(digits, 10, 64)
		if !ok || err != nil || gib <= 0 || gib > 4096 || strconv.FormatInt(gib, 10) != digits {
			return nil, fmt.Errorf("session size %q: a size is named mem-<n>, for n GiB of memory, such as mem-32", name)
		}
		if slices.ContainsFunc(sizes, func(s Size) bool { return s.Name == name }) {
			return nil, fmt.Errorf("session size %q is listed twice", name)
		}
		sizes = append(sizes, Size{Name: name, MemoryBytes: gib << 30})
	}
	slices.SortFunc(sizes, func(a, b Size) int { return cmp.Compare(a.MemoryBytes, b.MemoryBytes) })
	return sizes, nil
}

// errNoSizes refuses a size change on a server that lists none.
var errNoSizes = &protocol.Error{Code: protocol.CodeUnavailable, Message: protocol.SessionSizesOff}

// resizable reports whether cid is a session VM that takes another memory
// limit while stopped.
func (s *Scheduler) resizable(cid runtime.ID) (runtime.MemoryLimitRuntime, bool) {
	limits, ok := s.cfg.Runtime.(runtime.MemoryLimitRuntime)
	if _, saves := s.saver(cid); !ok || !saves || s.cfg.ControllerOnly || s.warmWakeOnly(cid) {
		return nil, false
	}
	return limits, true
}

// checkSizeStart is checked again at the stop and on recovery. The
// operator's ceilings or the configured sizes may have changed since consent.
func (s *Scheduler) checkSizeStart(op *store.SizeOp) error {
	if err := s.checkCompute(); err != nil {
		return err
	}
	if len(s.cfg.Sizes) == 0 || op.ToSize != launchSize && !slices.Contains(s.cfg.Sizes, Size{Name: op.ToSize, MemoryBytes: op.ToMemory}) {
		return fmt.Errorf("the server no longer offers size %s", op.ToSize)
	}
	if s.cfg.Operator.SessionBoot(true).Clamp(domain.RunLimits{MemoryBytes: op.ToMemory}).MemoryBytes < op.ToMemory {
		return fmt.Errorf("size %s exceeds the current memory limit", op.ToSize)
	}
	return nil
}

// runSizes lists the sizes row's session may have, smallest first, and
// names the one it has. A VM keeps its launch memory through changes
// to the server defaults and any number of restarts at another size.
func (s *Scheduler) runSizes(ctx context.Context, row *domain.Run, cid runtime.ID) (sizes []protocol.RunSize, current string, err error) {
	limits, err := s.runLimits(ctx, row)
	if err != nil {
		return nil, "", err
	}
	sizes, current = []protocol.RunSize{{Name: launchSize, VCPUs: limits.CPUs, MemoryBytes: limits.MemoryBytes}}, launchSize
	held, err := s.cfg.Store.HeldSizeOp(ctx, row.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, "", fmt.Errorf("scheduler: size of %s: %w", row.ID, err)
	}
	listed := s.cfg.Sizes
	vm, ok := s.resizable(cid)
	if !ok {
		listed = nil
	}
	if held != nil && held.VMGeneration == row.VMGeneration {
		limits.MemoryBytes = held.ReturnMemory
		sizes[0].MemoryBytes = limits.MemoryBytes
		current = held.ToSize
		if !slices.ContainsFunc(listed, func(size Size) bool { return size.Name == held.ToSize }) {
			listed = append(slices.Clone(listed), Size{Name: held.ToSize, MemoryBytes: held.ToMemory})
			slices.SortFunc(listed, func(a, b Size) int { return cmp.Compare(a.MemoryBytes, b.MemoryBytes) })
		}
	} else if len(listed) > 0 {
		memory, err := vm.MemoryLimit(ctx, cid)
		if err != nil {
			return nil, "", fmt.Errorf("scheduler: read the session's memory limit: %w", err)
		}
		limits.MemoryBytes = memory
		sizes[0].MemoryBytes = memory
	}
	boot := s.cfg.Operator.SessionBoot(true)
	for _, size := range listed {
		if size.Name != current && boot.Clamp(domain.RunLimits{MemoryBytes: size.MemoryBytes}).MemoryBytes < size.MemoryBytes {
			continue
		}
		if size.MemoryBytes > limits.MemoryBytes {
			sizes = append(sizes, protocol.RunSize{Name: size.Name, VCPUs: limits.CPUs, MemoryBytes: size.MemoryBytes})
		}
	}
	if sizeRank(sizes, current) < 0 {
		current = launchSize
	}
	return sizes, current, nil
}

func sizeLabel(size protocol.RunSize) string {
	return strconv.FormatFloat(size.VCPUs, 'f', -1, 64) + " vCPUs, " + strconv.FormatFloat(float64(size.MemoryBytes)/(1<<30), 'f', -1, 64) + " GiB"
}

// sizeFacts is what a size change of one session is judged and asked on,
// read at one moment.
type sizeFacts struct {
	ask        sizeAsk
	asked      []domain.MemberID
	stops      sizeStops
	from       protocol.RunSize
	to         protocol.RunSize
	cid        runtime.ID
	entry      *supervised
	limits     runtime.MemoryLimitRuntime
	byAgent    bool
	generation int64
	tracked    int
}

func (f *sizeFacts) card(ctx context.Context, s *Scheduler, op *store.SizeOp) string {
	asker := ""
	if !op.ByAgent {
		asker = string(op.AskedBy)
		if person, err := s.cfg.Store.GetMember(ctx, op.AskedBy); err == nil && person.DisplayName != "" {
			asker = person.DisplayName
		}
	}
	return sizeCard(op, asker, sizeLabel(f.from), sizeLabel(f.to), f.stops)
}

// readSizeFacts reads what an ask by asker, the agent when empty, to give
// run the size want is judged on.
func (s *Scheduler) readSizeFacts(ctx context.Context, run domain.RunID, asker domain.MemberID, want string) (*sizeFacts, error) {
	row, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return nil, fmt.Errorf("scheduler: size of %s: %w", run, err)
	}
	s.mu.Lock()
	entry := s.runs[run]
	var cid runtime.ID
	var enhanced, setup, shared bool
	var cards int
	if entry != nil {
		cid, enhanced = entry.containerID, entry.acp && entry.launchMode == domain.LaunchACP
		setup = entry.starting != nil || entry.launchStep != ""
		shared = entry.helper != nil || entry.sharesVMLocked()
		cards = len(entry.sudo) + len(entry.pendingInputs)
	}
	live := entry != nil && !entry.gone && entry.status.Live() && !entry.endingLocked() && !entry.finalizing
	s.mu.Unlock()
	if !live {
		return nil, fmt.Errorf("%w: only an open session with a sandbox changes size", ErrNoLiveEnvironment)
	}
	limits, ok := s.resizable(cid)
	if !ok {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "this session's sandbox is not a session VM: only a session VM restarts at another size"}
	}
	sizes, current, err := s.runSizes(ctx, row, cid)
	if err != nil {
		return nil, err
	}
	now := s.cfg.Now()
	f := &sizeFacts{cid: cid, entry: entry, limits: limits, byAgent: asker == "", generation: row.VMGeneration}
	f.ask = sizeAsk{now: now, sizes: sizes, current: current, want: want, byAgent: f.byAgent, sharedVM: shared, setupRunning: setup}
	if i, j := sizeRank(sizes, current), sizeRank(sizes, want); i >= 0 && j >= 0 {
		f.from, f.to = sizes[i], sizes[j]
	}
	f.ask.terminalWait = s.waitsOnTerminal(run)
	if !shared && s.cfg.HelperSlots != nil {
		if f.ask.sharedVM, err = s.cfg.HelperSlots.SharesVM(ctx, run); err != nil {
			return nil, err
		}
	}
	switch {
	case enhanced && !s.resumes(row.Harness):
		f.ask.cannotResume = "this agent's conversation is not known to come back after its sandbox restarts"
	case !enhanced && !s.bootStartsAgent(entry):
		f.ask.cannotResume = "the session records no conversation its agent could resume after its sandbox restarts"
	}
	if f.ask.recent, err = s.cfg.Store.SizeOpsSince(ctx, run, now.Add(-24*time.Hour)); err != nil {
		return nil, fmt.Errorf("scheduler: size of %s: %w", run, err)
	}
	episodes, err := s.cfg.Store.ListLimitEpisodes(ctx, run)
	if err != nil {
		return nil, fmt.Errorf("scheduler: size of %s: %w", run, err)
	}
	for _, ep := range episodes {
		if ep.Kind == store.LimitMemory && ep.LastAt.After(f.ask.lastKill) {
			f.ask.lastKill = ep.LastAt
		}
	}
	f.ask.hold = limits.HostMemory
	if f.ask.free, f.ask.room, err = s.sizeRoom(ctx, cid, limits.HostMemory(f.from.MemoryBytes)); err != nil {
		return nil, err
	}
	attachments, connections, tracked, err := s.sizeAttachments(run)
	if err != nil {
		return nil, fmt.Errorf("scheduler: read attachments of %s: %w", run, err)
	}
	var target permissions.Target
	for i, a := range attachments {
		if a.member == row.MemberID || a.ssh || a.forward || a.control {
			continue
		}
		if target.Workspace == "" {
			ws, workspaceErr := s.cfg.Store.GetWorkspace(ctx, row.WorkspaceID)
			if workspaceErr != nil {
				return nil, fmt.Errorf("scheduler: read workspace for size of %s: %w", run, workspaceErr)
			}
			target = permissions.RunTarget(row, ws.SteerOthers)
		}
		m, memberErr := s.cfg.Store.GetMember(ctx, a.member)
		if errors.Is(memberErr, store.ErrNotFound) {
			attachments[i] = sizeAttachment{}
			continue
		}
		if memberErr != nil {
			return nil, fmt.Errorf("scheduler: read member for size of %s: %w", run, memberErr)
		}
		if m.Pending || permissions.Check(permissions.Steer, permissions.ActorOf(m), target) != nil {
			attachments[i] = sizeAttachment{}
		}
	}
	f.tracked = tracked
	f.stops = sizeStops{connections: connections, containers: row.Permission != domain.PermissionIsolated, cards: cards}
	if f.stops.terminals, err = s.sizeTerminals(ctx, run, &attachments); err != nil {
		return nil, err
	}
	if sess := s.acp.session(run); sess != nil {
		st := sess.State()
		f.stops.cards += len(st.Pending)
		f.stops.prompts, f.stops.wakeup = st.Queued, st.WakeupPending
	}
	s.acp.mu.Lock()
	f.stops.prompts += len(s.acp.behind[run])
	s.acp.mu.Unlock()
	if d := s.developmentState(); d.manager != nil {
		journals, journalErr := d.manager.Journals()
		if journalErr != nil {
			return nil, fmt.Errorf("scheduler: read whether %s has a browser: %w", run, journalErr)
		}
		for _, status := range journals {
			if domain.RunID(status.RunID) == run {
				f.stops.browser = true
				s.addSizeController(run, browserSurface(status.SessionID), &attachments)
			}
		}
	}
	f.asked = sizeAsked(now, row.MemberID, attachments)
	return f, nil
}

// sizeTerminals names run's terminals, each with how its command stands.
func (s *Scheduler) sizeTerminals(ctx context.Context, run domain.RunID, attached *[]sizeAttachment) ([]string, error) {
	lock := s.lockForShell(run)
	lock.Lock()
	set, err := s.loadRunTerminalsLocked(ctx, run)
	if err != nil {
		lock.Unlock()
		return nil, fmt.Errorf("scheduler: read the terminals of %s: %w", run, err)
	}
	var out []string
	var running []control.Surface
	for id, terminal := range set.Terminals {
		state := "running"
		if terminal.State.Exited || terminalEnded(terminal) || terminal.Lost {
			state = "exited"
		}
		if state == "running" {
			running = append(running, control.Surface{Kind: control.SurfaceTerminal, ID: id, Incarnation: terminal.Incarnation})
		}
		out = append(out, id+", "+state)
	}
	lock.Unlock()
	// Acquiring or expiring a lease takes the shell lock to persist it.
	for _, surface := range running {
		s.addSizeController(run, surface, attached)
	}
	slices.Sort(out)
	return out, nil
}

// sizeRoom is the memory this machine can still give cid's session above
// its floor and every claim, for a size above the one it has, whose VM may
// hold fromHeld bytes: what the session does not hold of that is not room
// it has. said tells what holds the machine's memory, a line for each
// total, naming no session and no person.
func (s *Scheduler) sizeRoom(ctx context.Context, cid runtime.ID, fromHeld int64) (room int64, said string, err error) {
	held := int64(s.vmMemoryUse(ctx)[cid])
	s.capacityGate <- struct{}{}
	defer func() { <-s.capacityGate }()
	available, floor, err := s.hostMemory()
	if err != nil {
		return 0, "", fmt.Errorf("%w: %w", ErrCapacityUnknown, err)
	}
	floor += s.rescueMemory()
	own, has := s.sizeClaims[cid]
	delete(s.sizeClaims, cid)
	claimed := s.claimedMemory(ctx)
	if has {
		s.sizeClaims[cid] = own
	}
	unheld := max(0, fromHeld-held)
	room = max(0, int64(available)-int64(floor)-int64(claimed)-unheld)
	said = "Available on this machine: " + formatGiB(available) + ".\nKept free: " + formatGiB(floor) + ".\nSet aside for other sandboxes: " + formatGiB(claimed) +
		".\nSet aside for what this session does not use of its size: " + formatGiB(uint64(unheld)) + "."
	return room, said, nil
}

// SetRunSize answers run.size.set: an ask by asker, or by run's agent when
// asker is empty, to restart run's sandbox at the size want. An accepted
// ask is recorded and nothing stops: the restart comes once the asking
// turn has ended (driveSize).
func (s *Scheduler) SetRunSize(ctx context.Context, run domain.RunID, asker domain.MemberID, want, reason string) (protocol.RunSizeSetResult, error) {
	if len(s.cfg.Sizes) == 0 {
		return protocol.RunSizeSetResult{}, errNoSizes
	}
	reason = strings.Join(strings.Fields(reason), " ")
	if reason == "" || len(reason) > sizeReasonMax {
		return protocol.RunSizeSetResult{}, &protocol.Error{Code: protocol.CodeInvalidParams,
			Message: fmt.Sprintf("a size change needs a reason of at most %d bytes", sizeReasonMax)}
	}
	f, err := s.readSizeFacts(ctx, run, asker, want)
	if err != nil {
		return protocol.RunSizeSetResult{}, err
	}
	if f.to.Name != "" && f.ask.current != want {
		if err = s.checkSizeStart(&store.SizeOp{ToSize: want, ToMemory: f.to.MemoryBytes}); err != nil {
			return protocol.RunSizeSetResult{Outcome: SizeNotAllowed, Detail: err.Error()}, nil
		}
	}
	verdict, err := judgeSize(f.ask)
	if err != nil {
		return protocol.RunSizeSetResult{}, &protocol.Error{Code: protocol.CodeInvalidParams, Message: err.Error()}
	}
	out := protocol.RunSizeSetResult{Outcome: verdict.Outcome, Detail: verdict.Detail}
	if !verdict.Until.IsZero() {
		out.Until = verdict.Until.UTC().Format(time.RFC3339)
	}
	if verdict.Outcome != SizeAccepted {
		return out, nil
	}
	op := &store.SizeOp{
		RunID: run, WorkspaceID: f.entry.workspaceID, FromSize: f.from.Name, FromMemory: f.from.MemoryBytes,
		ToSize: f.to.Name, ToMemory: f.to.MemoryBytes, ByAgent: f.byAgent, AskedBy: asker, Reason: reason, CreatedAt: f.ask.now,
	}
	s.mu.Lock()
	ask := &sizeAsking{turn: f.entry.turnStartedAt, cid: f.cid, sleepGen: f.entry.sleepGen, answered: make(chan struct{}, 1)}
	s.mu.Unlock()
	if err = s.cfg.Store.CreateSizeOp(ctx, op); errors.Is(err, store.ErrConflict) {
		return protocol.RunSizeSetResult{Outcome: SizeTooSoon, Detail: "another size change of this session is accepted and has not happened yet"}, nil
	} else if err != nil {
		return protocol.RunSizeSetResult{}, fmt.Errorf("scheduler: record the size change of %s: %w", run, err)
	}
	s.mu.Lock()
	if s.runs[run] != f.entry || f.entry.gone || f.entry.containerID != f.cid || f.entry.changeHoldLocked() != "" || !f.entry.asleepSince.IsZero() || op.VMGeneration != f.generation {
		s.mu.Unlock()
		s.dropSize(ctx, op, "the session's sandbox changed before the request was recorded", true)
		return protocol.RunSizeSetResult{Outcome: SizeRunning, Detail: "the session's sandbox is not ready for a restart"}, nil
	}
	ask.op = op.ID
	f.entry.sizeAsk = ask
	s.mu.Unlock()
	s.goMove(func() { s.driveSize(run, ask) })
	out.Stops = sizeStopLines(f.stops)
	out.Detail = "the restart at " + op.ToSize + " requires the session owner and everyone attached to approve it under Needs you after the agent's turn ends"
	return out, nil
}
