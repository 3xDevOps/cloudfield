package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// ErrAwakeLimit matches every *AwakeRefusal.
var ErrAwakeLimit = domain.ErrNoAwakeSession

// AwakeRefusal refuses a start, or a wake that is not from memory, while
// the server's awake sessions are all taken. It says which the start lacks:
// the limit on sessions awake at once, or the CPU for one more.
type AwakeRefusal struct {
	Awake, Limit int
	// Room says the server lacks the CPU the floor keeps for one more awake
	// session; otherwise the start lacks the limit.
	Room bool
	// Behind says a session is free and a start asked for earlier takes it.
	Behind bool
	// Cores, Floor and Reserve are the figures of a Room refusal, in
	// physical cores; Threads says Cores counts logical CPUs, where the
	// host's cores could not be counted.
	Cores          int
	Threads        bool
	Floor, Reserve float64
}

func (e *AwakeRefusal) Error() string {
	switch {
	case e.Room:
		has := "cores"
		if e.Threads {
			has = "CPU threads (its cores could not be counted)"
		}
		return fmt.Sprintf("Waiting for room on the server. %d awake sessions at %s cores each leave no core for another: the server has %d %s, %s kept for the host.",
			e.Awake, strconv.FormatFloat(e.Floor, 'f', -1, 64), e.Cores, has, strconv.FormatFloat(e.Reserve, 'f', -1, 64))
	case e.Behind && e.Limit == 0:
		return "Waiting for room on the server. A start asked for earlier goes first."
	case e.Behind:
		return fmt.Sprintf("Waiting for a free session. %d of %d awake. A start asked for earlier goes first.", e.Awake, e.Limit)
	}
	return fmt.Sprintf("Waiting for a free session. %d of %d awake.", e.Awake, e.Limit)
}

func (e *AwakeRefusal) Is(target error) bool { return target == ErrAwakeLimit }

// awakeWaitKept is how long a start that waits keeps its place in the order
// after its last try. Both queues try or name their starts more often.
const awakeWaitKept = 2 * time.Minute

// returnRetryGap is the least time between two tries of one wake that
// waits: room is asked after when a session stops being awake and on the
// sweep, and never more often than this.
const returnRetryGap = 30 * time.Second

// sessionWakeLimit is how long one wake of a session that waited may take.
const sessionWakeLimit = 30 * time.Minute

// peopleBeforeUnattended is how many starts for people go before one
// unattended start that waits.
const peopleBeforeUnattended = 4

// awakeGate holds what the scheduler's own session state does not show of
// the awake sessions: the starts and wakes admitted and not yet up, and the
// starts that wait, so that one order serves every queue. Its lock is taken
// before Scheduler.mu, never under it.
type awakeGate struct {
	// Serialize observations through delivery without holding either
	// admission or scheduler state locks during a database write.
	records  sync.Mutex
	mu       sync.Mutex
	admitted map[*domain.AwakeSession]struct{}
	waiting  map[domain.RunID]awakeWait
	// known is the sessions awake at the last noteAwake, each with the
	// time it was first seen awake.
	known map[domain.RunID]domain.AwakeSession
	// people counts the starts for people admitted since the last
	// unattended one.
	people int
	// starts is when each new session of the last day was admitted, the
	// oldest first, kept while the start brakes are on.
	starts []time.Time
}

type awakeWait struct {
	ask  domain.StartAsk
	seen time.Time
	// queue names the queue that tries the start again (StartOrder), ""
	// for a wake.
	queue string
	// placed marks a place StartWaits gave that no StartOrder has seen: the
	// list of a pass under way may be older than it.
	placed bool
	// wake marks a sleeping session's wake, which no queue tries again:
	// the scheduler does, when its turn comes. trying is set while it does.
	wake, trying bool
	tried        time.Time
	// returns marks an open session's new sandbox, which waits until it
	// is built, the session ends or a build fails for another reason.
	returns bool
}

// EffectiveAwake is local under one generation of the operator's policy:
// the operator's limit on awake sessions caps the local one, and each
// setting the operator sets takes the place of the local one.
func EffectiveAwake(local domain.AwakeSettings, op operator.Status) domain.AwakeSettings {
	if limit := op.Limits.AwakeSessions; limit > 0 && (local.MaxAwakeSessions == 0 || limit < local.MaxAwakeSessions) {
		local.MaxAwakeSessions = limit
	}
	set := op.Settings
	if set.CPUFloorMillicores > 0 {
		local.CPUFloor = float64(set.CPUFloorMillicores) / 1000
	}
	if set.HostReserveMillicores > 0 {
		local.HostCPUReserve = float64(set.HostReserveMillicores) / 1000
	}
	if set.SessionSliceWeight > 0 {
		local.SessionSliceWeight = set.SessionSliceWeight
	}
	if set.WaitingPerMember > 0 {
		local.MaxWaitingStarts = set.WaitingPerMember
	}
	if set.WaitSeconds > 0 {
		local.StartWait = min(time.Duration(set.WaitSeconds), domain.MaxStartWait/time.Second) * time.Second
	}
	if set.Spares > 0 {
		local.MaxSpares = set.Spares
	}
	return local
}

// AwakeSettings are the awake settings in force: the stored ones under the
// operator's policy (EffectiveAwake).
func (s *Scheduler) AwakeSettings(ctx context.Context) (domain.AwakeSettings, error) {
	local, err := s.cfg.Store.AwakeSettings(ctx)
	if err != nil {
		return domain.AwakeSettings{}, fmt.Errorf("scheduler: read the awake settings: %w", err)
	}
	return EffectiveAwake(local, s.cfg.Operator.Status()), nil
}

// ApplyOperator puts a new generation of the operator's policy into force
// for the settings that are not read at each admission, and reports whether
// it did. A generation that could not be applied is tried again at the next
// call.
func (s *Scheduler) ApplyOperator(ctx context.Context) (bool, error) {
	s.operatorMu.Lock()
	defer s.operatorMu.Unlock()
	digest := s.cfg.Operator.Current().Digest
	if digest == s.operatorApplied {
		return false, nil
	}
	if err := s.ApplyAwakeSettings(ctx); err != nil {
		return false, err
	}
	s.operatorApplied = digest
	s.wakeWaiting()
	return true, nil
}

// awakeLimit is the most sessions awake at once, 0 for no limit.
func awakeLimit(settings domain.AwakeSettings) int { return settings.MaxAwakeSessions }

// A sleep is recorded before the sandbox stops. A failed halt or a
// partial wake can leave the VM's CPUs running with the session frozen.
func (e *supervised) sleepingButRunningLocked() bool {
	return !e.asleepSince.IsZero() && (e.asleepUnstopped || e.asleepRunning && !e.asleepHalted)
}

// awakeByState counts a pause or sleep until the sandbox has stopped.
func (s *Scheduler) awakeByState() []domain.AwakeSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.AwakeSession
	for _, e := range s.runs {
		stopping := e.pausing || e.sleeping && !e.asleepHalted || e.sleepingButRunningLocked()
		stopped := (e.paused || !e.asleepSince.IsZero()) && !stopping
		if e.spare != nil || e.gone || stopped || e.status.Terminal() {
			continue
		}
		out = append(out, domain.AwakeSession{Run: e.runID, Member: e.memberID, Since: e.startedAt, OnMachine: e.onMachine, Working: s.liveFactsLocked(e).busy != ""})
	}
	return out
}

// awakeLocked adds the admitted starts and wakes that state does not show
// yet. Caller holds g.mu.
func (s *Scheduler) awakeLocked() []domain.AwakeSession {
	awake := s.awakeByState()
	for a := range s.awake.admitted {
		if a.Run == "" || !slices.ContainsFunc(awake, func(h domain.AwakeSession) bool { return h.Run == a.Run }) {
			awake = append(awake, *a)
		}
	}
	return awake
}

// AwakeSessions lists the sessions that hold an awake session, the oldest
// first.
func (s *Scheduler) AwakeSessions() []domain.AwakeSession {
	s.awake.mu.Lock()
	awake := s.awakeLocked()
	for i, h := range awake {
		if was, ok := s.awake.known[h.Run]; ok {
			awake[i].Since = was.Since
		}
	}
	s.awake.mu.Unlock()
	slices.SortFunc(awake, func(a, b domain.AwakeSession) int {
		return cmp.Or(a.Since.Compare(b.Since), cmp.Compare(a.Run, b.Run))
	})
	return awake
}

// awakeHold is an admitted start's or wake's awake session until the
// scheduler's state shows it.
type awakeHold struct {
	s       *Scheduler
	session *domain.AwakeSession
	ask     domain.StartAsk
	// charge is what a new session's admission counted, until the session
	// exists: a launch that fails before then gives it back.
	charge *startCharge
}

// startCharge is one admitted launch's count against the start brakes and
// in the turns of people and unattended starts.
type startCharge struct {
	at     time.Time
	braked bool
	// people is the count of starts for people the admission found.
	people int
}

// name gives the hold the session a launch made, so that it and the
// session's own state count once.
func (h awakeHold) name(run domain.RunID) {
	if h.s == nil {
		return
	}
	h.s.awake.mu.Lock()
	h.session.Run = run
	if h.charge != nil {
		*h.charge = startCharge{}
	}
	h.s.awake.mu.Unlock()
	h.s.noteUsage("admitted")
}

// wait keeps the place of a wake from disk that was admitted and then
// refused for room, so that the scheduler wakes the session when there is.
func (h awakeHold) wait() {
	if h.s == nil {
		return
	}
	now := time.Now().UTC()
	h.s.awake.mu.Lock()
	h.s.awake.waiting[h.ask.Run] = awakeWait{ask: h.ask, seen: now, wake: true, tried: now}
	h.s.awake.mu.Unlock()
}

// release ends the hold: the session's state shows it awake, or its start
// failed.
func (h awakeHold) release() {
	if h.s == nil {
		return
	}
	g := &h.s.awake
	g.mu.Lock()
	delete(g.admitted, h.session)
	if c := h.charge; c != nil && !c.at.IsZero() {
		if i := slices.Index(g.starts, c.at); c.braked && i >= 0 {
			g.starts = slices.Delete(g.starts, i, i+1)
		}
		switch {
		case !h.ask.Unattended:
			g.people = max(g.people-1, 0)
		case g.people == 0:
			g.people = c.people
		}
		*c = startCharge{}
	}
	g.mu.Unlock()
	h.s.noteAwake("start settled")
}

// countAwake holds an awake session for a wake from memory, which is never
// refused, until the session's state shows it awake.
func (s *Scheduler) countAwake(run *domain.Run) awakeHold {
	return s.keepAwakePlace(domain.AwakeSession{Run: run.ID, Member: run.HomeMember(), OnMachine: run.ChosenMachine != "", Since: time.Now().UTC(), Working: true})
}

func (s *Scheduler) keepAwakePlace(session domain.AwakeSession) awakeHold {
	s.awake.mu.Lock()
	s.awake.admitted[&session] = struct{}{}
	s.awake.mu.Unlock()
	return awakeHold{s: s, session: &session}
}

// admitAwake takes an awake session for ask. With none free it puts to
// sleep the sessions that only linger, keeps ask's place in the order and
// returns an *AwakeRefusal. A wake from memory never passes here.
func (s *Scheduler) admitAwake(ctx context.Context, ask domain.StartAsk) (awakeHold, error) {
	return s.takeAwake(ctx, ask, awakeResume)
}

// admitLaunch is admitAwake for a new session, which the start brakes
// count.
func (s *Scheduler) admitLaunch(ctx context.Context, ask domain.StartAsk) (awakeHold, error) {
	return s.takeAwake(ctx, ask, awakeLaunch)
}

// admitWake is admitAwake for a sleeping session's wake from disk or the
// new sandbox of an open one. Refused, it keeps its place until the session
// is awake, has ended or the start wait is over, and the scheduler wakes
// the session when its turn comes.
func (s *Scheduler) admitWake(ctx context.Context, ask domain.StartAsk) (awakeHold, error) {
	return s.takeAwake(ctx, ask, awakeWake)
}

type awakeKind int

const (
	awakeResume awakeKind = iota
	awakeWake
	awakeLaunch
)

func (s *Scheduler) takeAwake(ctx context.Context, ask domain.StartAsk, kind awakeKind) (awakeHold, error) {
	settings, err := s.AwakeSettings(ctx)
	if err != nil {
		return awakeHold{}, err
	}
	limit := awakeLimit(settings)
	braked := settings.StartBrakes && kind == awakeLaunch
	if limit == 0 && settings.CPUFloor == 0 && !braked {
		return awakeHold{}, nil
	}
	now := time.Now().UTC()
	brakes, err := s.brakes(ctx, settings)
	if err != nil {
		return awakeHold{}, err
	}
	if kind != awakeLaunch && s.cfg.Machines != nil && ask.Run != "" {
		machine, readErr := s.cfg.Store.PlacedMachine(ctx, ask.Run)
		if readErr != nil {
			return awakeHold{}, readErr
		}
		ask.OnMachine = machine != ""
	}
	cores := s.awakeRefusal(settings)
	g := &s.awake
	g.mu.Lock()
	waited := g.waiting[ask.Run]
	if ask.AskedAt.IsZero() {
		ask.AskedAt = cmp.Or(waited.ask.AskedAt, now)
	}
	awake := s.awakeLocked()
	refusal := &AwakeRefusal{Limit: limit, Awake: len(awake)}
	localFull := !s.cfg.ControllerOnly && cores.lacksCores(awake)
	var over int
	if braked {
		// A start a brake holds takes no place in the order: its queue
		// tries it again.
		brake := g.brakeLocked(brakes, ask, now)
		if _, ranked := g.waiting[ask.Run]; brake == nil && !ranked {
			brake = g.waitingCapLocked(ask, limit, now, settings.Wait())
		}
		if brake != nil {
			delete(g.waiting, ask.Run)
			g.mu.Unlock()
			return awakeHold{}, brake
		}
	}
	switch {
	case ask.Run != "" && slices.ContainsFunc(awake, func(h domain.AwakeSession) bool { return h.Run == ask.Run }):
		// A resize using its existing place takes no turn in the queue.
		if kind == awakeWake && ctx.Value(sizeWake{}) != nil {
			g.mu.Unlock()
			return awakeHold{}, nil
		}
		refusal = nil
	case limit > 0 && len(awake) >= limit:
		over = len(awake) - limit + 1
	case !ask.OnMachine && localFull:
		refusal, over = cores, 1
	case g.firstLocked(ask, awake, now, settings.Wait(), brakes, localFull) != ask.Run:
		refusal.Behind = true
	default:
		refusal = nil
	}
	if refusal != nil {
		// A resume takes its place through its queue (StartWaits), which
		// tries it again; one no queue holds keeps none.
		if ask.Run != "" && kind != awakeResume {
			waited.ask, waited.seen, waited.wake = ask, now, kind == awakeWake || waited.wake
			g.waiting[ask.Run] = waited
		}
		g.mu.Unlock()
		if over > 0 {
			s.yieldAwake(over, refusal.Room)
		}
		return awakeHold{}, refusal
	}
	delete(g.waiting, ask.Run)
	hold := awakeHold{s: s, ask: ask, session: &domain.AwakeSession{Run: ask.Run, Member: ask.Member, Since: now, Working: true, OnMachine: ask.OnMachine}}
	if kind == awakeLaunch {
		hold.charge = &startCharge{at: now, braked: braked, people: g.people}
	}
	if braked {
		g.starts = append(g.starts, now)
	}
	if ask.Unattended {
		g.people = 0
	} else {
		g.people++
	}
	g.admitted[hold.session] = struct{}{}
	g.mu.Unlock()
	s.noteAwake("admitted")
	return hold, nil
}

func (s *Scheduler) awakeRefusal(settings domain.AwakeSettings) *AwakeRefusal {
	cores, physical := hostCores()
	if s.checkoutRescuer() != nil {
		settings.HostCPUReserve++
	}

	return &AwakeRefusal{Limit: awakeLimit(settings), Cores: cores, Threads: !physical, Floor: settings.CPUFloor, Reserve: settings.HostCPUReserve}
}

func (r *AwakeRefusal) lacksCores(awake []domain.AwakeSession) bool {
	if r.Floor == 0 {
		return false
	}
	local := 0
	for _, h := range awake {
		if !h.OnMachine {
			local++
		}
	}
	if (local+1)*millicores(r.Floor) <= r.Cores*1000-millicores(r.Reserve) {
		return false
	}
	r.Awake, r.Room = local, true
	return true
}

// A launch coming back from a machine already holds an awake session.
// Claim its local cores under the same lock as a new launch, whether
// it has a supervised entry yet or only the admission.
func (s *Scheduler) takeLocalCores(ctx context.Context, entry *supervised, hold awakeHold) error {
	settings, err := s.AwakeSettings(ctx)
	if err != nil {
		return err
	}
	refusal := s.awakeRefusal(settings)
	s.awake.mu.Lock()
	defer s.awake.mu.Unlock()
	if !s.cfg.ControllerOnly && refusal.lacksCores(s.awakeLocked()) {
		return refusal
	}
	if entry != nil {
		s.mu.Lock()
		entry.onMachine = false
		s.mu.Unlock()
	} else if hold.session != nil {
		hold.session.OnMachine = false
	}
	return nil
}

// checkCPUFloor refuses a new session whose own CPU limit, override over
// the server's, is under the cores the floor counts for each awake session:
// admitted, it would hold a share it can never use. It is no refusal for
// room, so the launch does not wait.
func (s *Scheduler) checkCPUFloor(ctx context.Context, override domain.RunLimits) error {
	settings, err := s.AwakeSettings(ctx)
	if err != nil || settings.CPUFloor == 0 {
		return err
	}
	limits, err := s.runLimits(ctx, &domain.Run{Limits: override})
	// The limit is compared as it reaches the runtime, not rounded to the
	// floor's thousandths.
	if err != nil || limits.CPUs >= settings.CPUFloor {
		return err
	}
	return &CPUFloorRefusal{Limit: limits.CPUs, Floor: settings.CPUFloor}
}

// CPUFloorRefusal refuses a new session whose CPU limit is under the CPU
// floor. It matches ErrInvalidTransition: the request is right, and the
// server's settings do not take it.
type CPUFloorRefusal struct{ Limit, Floor float64 }

func (e *CPUFloorRefusal) Error() string {
	cores := func(n float64) string { return strconv.FormatFloat(n, 'f', -1, 64) }
	return fmt.Sprintf("this session's CPU limit of %s cores is under the %s cores this server keeps for each awake session (cpu_floor), so it cannot start; raise the session's CPU limit to %[2]s or more, or have a super admin lower cpu_floor in Settings → Server → Awake sessions",
		cores(e.Limit), cores(e.Floor))
}

func (e *CPUFloorRefusal) Is(target error) bool { return target == ErrInvalidTransition }

// millicores is cores as the settings are stored: in thousandths.
func millicores(cores float64) int { return int(math.Round(cores * 1000)) }

// noteAwake is the one place that sees a session become awake or stop being
// awake: it compares the sessions awake now with those of its last call.
// Every path that changes a session's sandbox calls it with its cause, and
// the sweep calls it for the changes no path reports. A session that
// stopped being awake frees room for the wakes that wait.
func (s *Scheduler) noteAwake(cause string) {
	s.observeAwake(cause)
	s.observeSizes(context.WithoutCancel(s.superCtx))
	g := &s.awake
	now := time.Now().UTC()
	returns := s.returnsWaiting()
	g.mu.Lock()
	for _, r := range returns {
		w := g.waiting[r.ask.Run]
		w.ask, w.seen, w.wake, w.returns = r.ask, now, true, true
		if r.refused.After(w.tried) {
			w.tried = r.refused
		}
		g.waiting[r.ask.Run] = w
	}
	for run, w := range g.waiting {
		if w.returns && !w.trying && !slices.ContainsFunc(returns, func(r returnAsk) bool { return r.ask.Run == run }) {
			delete(g.waiting, run)
		}
	}
	wakes := false
	for _, w := range g.waiting {
		wakes = wakes || w.wake && !w.trying && now.Sub(w.tried) >= returnRetryGap
	}
	g.mu.Unlock()
	// Recovery only gives the returns their places: the first sweep tries.
	if wakes && !s.recovering.Load() {
		s.wakeWaiting()
	}
}

func (s *Scheduler) observeAwake(cause string) {
	g := &s.awake
	if s.cfg.AwakeChanged != nil {
		g.records.Lock()
		defer g.records.Unlock()
		// A partial inventory during recovery would close survivors.
		if s.recovering.Load() && cause != "recovery" {
			return
		}
	}
	var entered, left []AwakeChange
	g.mu.Lock()
	now := time.Now().UTC()
	awake := map[domain.RunID]domain.AwakeSession{}
	for _, h := range s.awakeLocked() {
		if _, seen := awake[h.Run]; h.Run == "" || seen {
			continue
		}
		h.Since = now
		if was, ok := g.known[h.Run]; ok {
			h.Since = was.Since
		} else {
			if s.cfg.AwakeChanged != nil {
				from := s.inactiveState(h.Run)
				if cause == "woke" || cause == "resumed" {
					from = "asleep"
				}
				entered = append(entered, AwakeChange{Run: h.Run, Member: h.Member, From: from, To: "awake", Cause: cause, At: now})
			}
			slog.Debug("scheduler: awake: a session is awake", "run", h.Run, "member", h.Member, "cause", cause)
		}
		awake[h.Run] = h
	}
	for run, was := range g.known {
		if _, still := awake[run]; !still {
			if s.cfg.AwakeChanged != nil {
				left = append(left, AwakeChange{Run: run, Member: was.Member, From: "awake", To: s.inactiveState(run), Cause: cause, At: now})
			}
			slog.Debug("scheduler: awake: a session is no longer awake", "run", run, "member", was.Member, "cause", cause)
		}
	}
	g.known = awake
	g.mu.Unlock()
	// A replacement seen in the same observation must not inflate the peak.
	for _, change := range left {
		s.cfg.AwakeChanged(change)
	}
	for _, change := range entered {
		s.cfg.AwakeChanged(change)
	}
}

// wakeWaiting wakes the sleeping sessions whose wake waited and whose turn
// has come: as many of the first starts in the order as awake sessions are
// free. A start a queue holds keeps its turn for that queue.
func (s *Scheduler) wakeWaiting() {
	settings, err := s.AwakeSettings(s.superCtx)
	if err != nil {
		slog.Warn("scheduler: awake: read the settings to wake the sessions that wait", "error", err)
		return
	}
	brakes, err := s.brakes(s.superCtx, settings)
	if err != nil {
		slog.Warn("scheduler: awake: read the start limits to wake the sessions that wait", "error", err)
		return
	}
	cores := s.awakeRefusal(settings)
	now := time.Now().UTC()
	g := &s.awake
	g.mu.Lock()
	awake := s.awakeLocked()
	localFull := !s.cfg.ControllerOnly && cores.lacksCores(awake)
	free := 1
	if limit := awakeLimit(settings); limit > 0 {
		free = limit - len(awake)
	} else if settings.CPUFloor == 0 {
		// Only memory and disk can refuse these, each on its own.
		free = len(g.waiting)
	}
	members := map[domain.MemberID]int{}
	holders := make(map[domain.RunID]bool, len(awake))
	for _, h := range awake {
		members[h.Member]++
		holders[h.Run] = true
	}
	var turn []domain.StartAsk
	yieldLocal := false
	for _, ask := range orderStarts(g.eligibleLocked(now, settings.Wait(), brakes), members, g.people) {
		// Reattaching to a still-running VM needs no additional place,
		// even when an earlier cold start must wait for one.
		w := g.waiting[ask.Run]
		retry := w.wake && !w.trying && now.Sub(w.tried) >= returnRetryGap
		if !holders[ask.Run] {
			if free <= 0 {
				continue
			}
			if s.cfg.Machines != nil && w.blockedHere(now, localFull) {
				// A waiting wake can ask an idle local session to yield
				// without taking the place a joined machine can use.
				yieldLocal = yieldLocal || (retry && localFull)
				continue
			}
			free--
		}
		if retry {
			w.trying, w.tried = true, now
			g.waiting[ask.Run] = w
			turn = append(turn, ask)
		}
	}
	g.mu.Unlock()
	if yieldLocal {
		s.yieldAwake(1, true)
	}
	for _, ask := range turn {
		s.goMove(func() { s.wakeWaited(ask) })
	}
}

func (s *Scheduler) wakeWaited(ask domain.StartAsk) {
	ctx, cancel := context.WithTimeout(s.superCtx, sessionWakeLimit)
	defer cancel()
	if ask.Unattended {
		ctx = context.WithValue(ctx, unattendedWake{}, true)
	}
	release, err := s.holdAwake(ctx, ask.Run)
	if err == nil {
		release()
	}
	again := IsCapacityRefusal(err) || s.returnWaits(ask.Run)
	g := &s.awake
	g.mu.Lock()
	defer g.mu.Unlock()
	w, waits := g.waiting[ask.Run]
	switch {
	case !waits:
	case again:
		w.trying = false
		g.waiting[ask.Run] = w
	default:
		// Awake, ended, or a failure that its own wake reports and retries.
		delete(g.waiting, ask.Run)
		if err != nil {
			slog.Info("scheduler: awake: a session whose wake waited did not wake, and no longer waits", "run", ask.Run, "error", err)
		}
	}
}

// A local start waiting for room, or a wake backing off after a
// capacity refusal, keeps its place but cannot use a joined machine.
func (w awakeWait) blockedHere(now time.Time, localFull bool) bool {
	return !w.ask.OnMachine && (localFull || w.ask.LocalRefusal || w.wake && !w.trying && now.Sub(w.tried) < returnRetryGap)
}

// firstLocked is the start a free awake session goes to, of ask and the
// starts that wait: a person's before an unattended one, then the member's
// with the fewest awake sessions, then the oldest. After
// peopleBeforeUnattended starts for people in a row, the first unattended
// one goes. Caller holds g.mu.
func (g *awakeGate) firstLocked(ask domain.StartAsk, awake []domain.AwakeSession, now time.Time, wait time.Duration, brakes []startBrake, localFull bool) domain.RunID {
	members := map[domain.MemberID]int{}
	for _, h := range awake {
		members[h.Member]++
	}
	asks := []domain.StartAsk{ask}
	for _, w := range g.eligibleLocked(now, wait, brakes) {
		if w.Run == ask.Run || ask.OnMachine && g.waiting[w.Run].blockedHere(now, localFull) {
			continue
		}
		asks = append(asks, w)
	}
	return orderStarts(asks, members, g.people)[0].Run
}

// eligibleLocked is asksLocked less the new sessions a start brake holds
// now: one that may not start takes no turn from one that may. Caller
// holds g.mu.
func (g *awakeGate) eligibleLocked(now time.Time, wait time.Duration, brakes []startBrake) []domain.StartAsk {
	return slices.DeleteFunc(g.asksLocked(now, wait), func(ask domain.StartAsk) bool {
		return !g.waiting[ask.Run].wake && g.brakeLocked(brakes, ask, now) != nil
	})
}

// asksLocked lists the starts that wait, less those that gave up: a queue's
// start not seen for awakeWaitKept, and a sleeping session's wake asked for
// more than wait ago. An open session's new sandbox never gives up. Caller
// holds g.mu.
func (g *awakeGate) asksLocked(now time.Time, wait time.Duration) []domain.StartAsk {
	var asks []domain.StartAsk
	for id, w := range g.waiting {
		kept := now.Sub(w.seen) <= awakeWaitKept
		if w.wake {
			kept = w.returns || now.Sub(w.ask.AskedAt) <= wait
		}
		if !kept {
			delete(g.waiting, id)
			continue
		}
		asks = append(asks, w.ask)
	}
	return asks
}

// orderStarts sorts asks into the order free awake sessions go to them.
func orderStarts(asks []domain.StartAsk, awake map[domain.MemberID]int, people int) []domain.StartAsk {
	turn := people >= peopleBeforeUnattended
	slices.SortStableFunc(asks, func(a, b domain.StartAsk) int {
		if a.Unattended != b.Unattended {
			if a.Unattended == turn {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(awake[a.Member], awake[b.Member]), a.AskedAt.Compare(b.AskedAt), cmp.Compare(a.Run, b.Run))
	})
	return asks
}

// StartOrder notes that asks are the starts queue can try now and returns
// their sessions in the order free awake sessions go to them, and after
// them the unattended ones past the start brakes' limit on waiting starts,
// which take no place in the order. A start of queue that is no longer
// among asks loses its place: one nothing tries must hold up no other. One
// placed since queue's last StartOrder keeps it until the next.
// With no limit, no CPU floor and no start brakes set it returns asks as
// given.
func (s *Scheduler) StartOrder(ctx context.Context, queue string, asks []domain.StartAsk) ([]domain.RunID, error) {
	settings, err := s.AwakeSettings(ctx)
	if err != nil {
		return nil, err
	}
	if limit := awakeLimit(settings); limit > 0 || settings.CPUFloor > 0 || settings.StartBrakes {
		now := time.Now().UTC()
		g := &s.awake
		g.mu.Lock()
		members := map[domain.MemberID]int{}
		for _, h := range s.awakeLocked() {
			members[h.Member]++
		}
		for id, w := range g.waiting {
			if w.queue != queue || slices.ContainsFunc(asks, func(ask domain.StartAsk) bool { return ask.Run == id }) {
				continue
			}
			if w.placed {
				w.placed = false
				g.waiting[id] = w
				continue
			}
			delete(g.waiting, id)
		}
		var ranked, held []domain.StartAsk
		for _, ask := range asks {
			previous, has := g.waiting[ask.Run]
			// A queue's list can omit the placement known at its last try.
			ask.OnMachine = ask.OnMachine || previous.ask.OnMachine
			if settings.StartBrakes && !has && g.waitingCapLocked(ask, limit, now, settings.Wait()) != nil {
				held = append(held, ask)
				continue
			}
			g.waiting[ask.Run] = awakeWait{ask: ask, seen: now, queue: queue}
			ranked = append(ranked, ask)
		}
		g.asksLocked(now, settings.Wait())
		asks = append(orderStarts(ranked, members, g.people), held...)
		g.mu.Unlock()
	}
	ids := make([]domain.RunID, len(asks))
	for i, ask := range asks {
		ids[i] = ask.Run
	}
	return ids, nil
}

// StartWaits gives ask, a start queue has just taken, its place in the
// order before queue's next StartOrder.
func (s *Scheduler) StartWaits(ctx context.Context, queue string, ask domain.StartAsk) error {
	settings, err := s.AwakeSettings(ctx)
	if err != nil {
		return err
	}
	limit := awakeLimit(settings)
	if limit == 0 && settings.CPUFloor == 0 && !settings.StartBrakes {
		return nil
	}
	now := time.Now().UTC()
	g := &s.awake
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, has := g.waiting[ask.Run]; !has && (!settings.StartBrakes || g.waitingCapLocked(ask, limit, now, settings.Wait()) == nil) {
		g.waiting[ask.Run] = awakeWait{ask: ask, seen: now, queue: queue, placed: true}
	}
	return nil
}

// yieldAwake puts to sleep at once sessions that are awake only because
// they linger or a connection to them is open, the one quiet longest first,
// until n sleep or are on their way to. A session that works is never put
// to sleep to make room, and one that stays awake after all leaves the next
// to yield.
func (s *Scheduler) yieldAwake(n int, localOnly bool) {
	now := time.Now().UTC()
	type lingering struct {
		c     sleepCandidate
		quiet time.Time
	}
	var idle []lingering
	s.mu.Lock()
	for _, e := range s.runs {
		if localOnly && e.onMachine {
			continue
		}
		if e.sleeping && e.spare == nil {
			n--
		}
		c, ok := s.sleepsLocked(e, now)
		if !ok || e.spare != nil {
			continue
		}
		if quiet, lingers := idleSince(s.factsLocked(e, e.awake-e.conns)); lingers {
			idle = append(idle, lingering{c: c, quiet: quiet})
		}
	}
	s.mu.Unlock()
	if n <= 0 || len(idle) == 0 {
		return
	}
	slices.SortFunc(idle, func(a, b lingering) int { return a.quiet.Compare(b.quiet) })
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		needed := n
		for _, l := range idle {
			if n == 0 {
				break
			}
			if s.yield(l.c, now) {
				n--
			}
		}
		if n < needed {
			s.noteAwake("asleep")
		}
	}()
}

// yield puts c's session to sleep for a start that waits and reports
// whether it sleeps.
func (s *Scheduler) yield(c sleepCandidate, now time.Time) bool {
	ctx, cancel := context.WithTimeout(s.superCtx, wakeTimeout)
	defer cancel()
	s.mu.Lock()
	c.e.yielding = true
	s.mu.Unlock()
	if !s.stillIdle(ctx, c, now, 0) {
		s.mu.Lock()
		c.e.yielding = false
		s.mu.Unlock()
		return false
	}
	slog.Info("scheduler: awake: a session that lingered sleeps for a start that waits", "run", c.e.runID)
	err := s.sleepLive(ctx, c.e)
	if err != nil && !errors.Is(err, errStayAwake) {
		slog.Warn("scheduler: put an idle session to sleep", "run", c.e.runID, "error", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return !c.e.asleepSince.IsZero() && !c.e.sleepingButRunningLocked()
}

// ApplyAwakeSettings puts the settings that are not read at each
// admission into force: the most spares, and the session slice's CPU
// weight. Before it first sets a weight it saves the one the slice has,
// and puts that one back when no weight is set any more. The server calls
// it at its start and after a change.
func (s *Scheduler) ApplyAwakeSettings(ctx context.Context) error {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	settings, err := s.AwakeSettings(ctx)
	if err != nil {
		return err
	}
	s.maxSpares.Store(int32(min(settings.Spares(), math.MaxInt32)))
	s.sweepSpares()
	before, err := s.cfg.Store.SliceWeightBefore(ctx)
	if err != nil {
		return fmt.Errorf("scheduler: %w", err)
	}
	weight := settings.SessionSliceWeight
	if weight == 0 && before == 0 {
		return nil
	}
	slice, ok := s.cfg.Runtime.(runtime.SliceWeightRuntime)
	if !ok {
		return errors.New("scheduler: session_slice_weight is set, and this server's runtime runs its sessions in no slice whose CPU weight it can set")
	}
	if before == 0 {
		if before, err = slice.SessionSliceWeight(ctx); err != nil {
			return fmt.Errorf("scheduler: read the session slice's CPU weight before setting %d: %w", weight, err)
		}
		if err = s.cfg.Store.SetSliceWeightBefore(ctx, before); err != nil {
			return fmt.Errorf("scheduler: %w", err)
		}
	}
	if err = slice.SetSessionSliceWeight(ctx, cmp.Or(weight, before)); err != nil {
		return fmt.Errorf("scheduler: set the session slice's CPU weight to %d: %w", cmp.Or(weight, before), err)
	}
	if weight == 0 {
		if err = s.cfg.Store.SetSliceWeightBefore(ctx, 0); err != nil {
			return fmt.Errorf("scheduler: %w", err)
		}
	}
	return nil
}

// StartLeft drops the place of run, a start queue no longer tries: one
// cancelled, refused or over must hold up no other queue's start until
// queue's next StartOrder.
func (s *Scheduler) StartLeft(queue string, run domain.RunID) {
	g := &s.awake
	g.mu.Lock()
	w, waits := g.waiting[run]
	if waits = waits && w.queue == queue; waits {
		delete(g.waiting, run)
	}
	g.mu.Unlock()
	if waits {
		s.noteAwake("start left")
	}
}

// scheduledInTime refuses ask, a schedule's start, once it was asked for
// longer ago than starts wait, and drops its place: nothing else ends a
// start no queue holds.
func (s *Scheduler) scheduledInTime(ctx context.Context, ask domain.StartAsk) error {
	settings, err := s.AwakeSettings(ctx)
	if err != nil {
		return err
	}
	wait := settings.Wait()
	if ask.AskedAt.IsZero() || time.Since(ask.AskedAt) < wait {
		return nil
	}
	s.StartLeft("", ask.Run)
	return fmt.Errorf("%w: none in %s", domain.ErrStartWaitOver, domain.WaitText(wait))
}
