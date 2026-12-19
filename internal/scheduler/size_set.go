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

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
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
	if _, saves := s.saver(cid); !ok || !saves || cid == "" {
		return nil, false
	}
	return limits, true
}

// runSizes lists the sizes row's session may have, smallest first, and
// names the one it has: the launch size, whose ceilings are those a sandbox
// of it is created with now, and above it the server's sizes with more
// memory, for a sandbox that can restart at one.
func (s *Scheduler) runSizes(ctx context.Context, row *domain.Run, cid runtime.ID) (sizes []protocol.RunSize, current string, err error) {
	limits, err := s.runLimits(ctx, row.Limits)
	if err != nil {
		return nil, "", err
	}
	sizes, current = []protocol.RunSize{{Name: launchSize, VCPUs: limits.CPUs, MemoryBytes: limits.MemoryBytes}}, launchSize
	held, err := s.cfg.Store.HeldSizeOp(ctx, row.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, "", fmt.Errorf("scheduler: size of %s: %w", row.ID, err)
	}
	listed := s.cfg.Sizes
	if _, ok := s.resizable(cid); !ok {
		listed = nil
	}
	if held != nil {
		current = held.ToSize
		if !slices.ContainsFunc(listed, func(size Size) bool { return size.Name == held.ToSize }) {
			listed = append(slices.Clone(listed), Size{Name: held.ToSize, MemoryBytes: held.ToMemory})
			slices.SortFunc(listed, func(a, b Size) int { return cmp.Compare(a.MemoryBytes, b.MemoryBytes) })
		}
	}
	for _, size := range listed {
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
	ask     sizeAsk
	asked   []domain.MemberID
	stops   sizeStops
	from    protocol.RunSize
	to      protocol.RunSize
	cid     runtime.ID
	entry   *supervised
	limits  runtime.MemoryLimitRuntime
	byAgent bool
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
	var enhanced, setup bool
	var cards int
	if entry != nil {
		cid, enhanced = entry.containerID, entry.acp && entry.launchMode == domain.LaunchACP
		setup = entry.starting != nil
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
	f := &sizeFacts{cid: cid, entry: entry, limits: limits, byAgent: asker == ""}
	f.ask = sizeAsk{now: now, sizes: sizes, current: current, want: want, byAgent: f.byAgent, agentLine: s.cfg.AgentSizeLine, setupRunning: setup}
	if i, j := sizeRank(sizes, current), sizeRank(sizes, want); i >= 0 && j >= 0 {
		f.from, f.to = sizes[i], sizes[j]
	}
	f.ask.terminalWait = s.terminalWaitLive(ctx, run)
	if s.cfg.HelperSlots != nil {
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
	attachments, connections := s.sizeAttachments(run, s.memberNames(ctx))
	f.asked = sizeAsked(now, row.MemberID, asker, 0, attachments)
	f.ask.asked = len(f.asked)
	f.stops = sizeStops{connections: connections, containers: row.Permission != domain.PermissionIsolated, cards: cards}
	if f.stops.terminals, err = s.sizeTerminals(ctx, run); err != nil {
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
			f.stops.browser = f.stops.browser || domain.RunID(status.RunID) == run
		}
	}
	return f, nil
}

// sizeTerminals names run's terminals, each with how its command stands.
func (s *Scheduler) sizeTerminals(ctx context.Context, run domain.RunID) ([]string, error) {
	lock := s.lockForShell(run)
	lock.Lock()
	defer lock.Unlock()
	set, err := s.loadRunTerminalsLocked(ctx, run)
	if err != nil {
		return nil, fmt.Errorf("scheduler: read the terminals of %s: %w", run, err)
	}
	var out []string
	for id, terminal := range set.Terminals {
		state := "running"
		if terminal.State.Exited || terminalEnded(terminal) || terminal.Lost {
			state = "exited"
		}
		out = append(out, id+", "+state)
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

// sizeStopLines lists what a restart stops, as size set answers it.
func sizeStopLines(stops sizeStops) []string {
	var out []string
	for _, line := range strings.Split(sizeCard(&store.SizeOp{ByAgent: true}, "", "", "", stops), "\n") {
		if text, ok := strings.CutPrefix(line, "- "); ok {
			out = append(out, text)
		}
	}
	return out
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
	turn := f.entry.turnStartedAt
	s.mu.Unlock()
	if err = s.cfg.Store.CreateSizeOp(ctx, op); errors.Is(err, store.ErrConflict) {
		return protocol.RunSizeSetResult{Outcome: SizeTooSoon, Detail: "another size change of this session is accepted and has not happened yet"}, nil
	} else if err != nil {
		return protocol.RunSizeSetResult{}, fmt.Errorf("scheduler: record the size change of %s: %w", run, err)
	}
	s.mu.Lock()
	f.entry.sizeAsk = &sizeAsking{op: op.ID, turn: turn}
	s.mu.Unlock()
	s.goMove(func() { s.driveSize(run, op.ID) })
	out.Stops = sizeStopLines(f.stops)
	out.Detail = "the restart at " + op.ToSize + " comes once this turn has ended"
	if asker != "" {
		out.Detail = "the restart at " + op.ToSize + " comes once the agent's turn has ended"
	}
	if len(f.asked) > 0 {
		out.Detail += " and each person attached to the session allowed it"
	}
	return out, nil
}
