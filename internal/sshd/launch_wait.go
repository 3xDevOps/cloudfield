package sshd

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerMethod(protocol.MethodLaunchWaitingList, (*Server).launchWaitingList)
	registerMethod(protocol.MethodLaunchWaitingCancel, (*Server).launchWaitingCancel)
}

const (
	// launchRetryEvery is how often the oldest waiting launch is tried
	// with no sign of room, and launchRoomGap the least time between two
	// tries that a sign of room asks for.
	launchRetryEvery = 30 * time.Second
	launchRoomGap    = 5 * time.Second
	// launchEndedShown is how long launch.waiting.list shows a launch
	// that ended without a session.
	launchEndedShown = 24 * time.Hour
	// launchReclaimEvery is how often a try may free disk as a launch
	// somebody asks for does. Reclaim removes what closed and sleeping
	// sessions keep, so the other tries leave it alone.
	launchReclaimEvery = 10 * time.Minute
	// launchIntentsKept is how long an ended waiting launch is kept, to
	// answer its idempotency key.
	launchIntentsKept = 7 * 24 * time.Hour
	// launchQueue names the waiting launches to the scheduler's start order.
	launchQueue = "launches"
	// maxWaitingParams bounds the request a waiting launch stores, so that
	// every launch the dashboard's gateway or a connector's edge accepts,
	// a body of 1 MiB (webgate.MaxRequestBody), can wait: stored as
	// launchRequest writes it, such a body is at most three times its
	// size, when every byte of it is one that is not UTF-8 and is kept as
	// U+FFFD. A larger one is refused as a launch always was.
	maxWaitingParams = 3 << 20
	// maxDailyWaiting bounds the waiting launches one member may make in
	// a day, cancelled and ended ones included: they are kept a while.
	maxDailyWaiting = 200
	// maxLaunchFailures is how many tries in a row may fail on something
	// that is neither room nor a refusal before the launch ends refused.
	maxLaunchFailures = 5
	// waitingTaskBytes is how much of the task stays on an ended launch.
	waitingTaskBytes = 200
	// waitingLaunchOp names top-level launches in the capacity counters.
	waitingLaunchOp = "launch"
)

// launchAttempt is on the context of the request that starts a waiting
// launch: the intent it starts, and the launch's own error when it fails.
type launchAttempt struct {
	intent             *domain.LaunchIntent
	promptsRequestedAt int64
	// reclaim, when set, lets this try free disk when disk is what it
	// lacks, and spends the allowance when it does.
	reclaim func()
	// recheck verifies again what admitted the request.
	recheck func(context.Context) error
	// created closes once the session's row exists, and refused is the
	// launch's own error when it fails.
	created chan struct{}
	refused error
}

type launchAttemptKey struct{}

func attemptOf(ctx context.Context) *launchAttempt {
	a, _ := ctx.Value(launchAttemptKey{}).(*launchAttempt)
	return a
}

// awakeSettings reads the settings in force that say how many launches a
// member may have waiting and for how long; stored ones that cannot be
// read leave the defaults.
func (s *Server) awakeSettings(ctx context.Context) domain.AwakeSettings {
	settings, err := s.cfg.Store.AwakeSettings(ctx)
	if err != nil {
		slog.Warn("launch: read the awake settings; waiting launches keep the defaults", "error", err)
	}
	return scheduler.EffectiveAwake(settings, s.cfg.Operator.Status())
}

// wireWaiting is in on the wire, expiring wait after it was made.
func wireWaiting(in *domain.LaunchIntent, wait time.Duration) *protocol.LaunchWaiting {
	w := &protocol.LaunchWaiting{
		ID: string(in.ID), WorkspaceID: string(in.WorkspaceID), Harness: in.Harness, Task: in.Task, State: string(in.State), Refusal: in.Refusal,
		Attempts: in.Attempts, Passed: in.Passed, IdempotencyKey: in.IdempotencyKey,
		CreatedAt: in.CreatedAt.UTC().Format(time.RFC3339), ExpiresAt: in.CreatedAt.Add(wait).UTC().Format(time.RFC3339),
	}
	if in.EndedAt != nil {
		w.EndedAt = in.EndedAt.UTC().Format(time.RFC3339)
	}
	return w
}

// The server received a pick before it warmed or captured the base. Keep
// that time out of the client's request, its fingerprint and queue order.
type waitingLaunchRequest struct {
	protocol.RunLaunchParams
	PromptsRequestedAt int64 `json:"prompts_requested_at,omitempty"`
}

// waitForRoom keeps the launch p, which refusal refused for want of room,
// to start when there is room. The base is captured now, so the wait does
// not move it. Over the member's cap the refusal stands; a launch that was
// only sent behind the waiting ones then has none, and comes back untried.
func (s *Server) waitForRoom(ctx context.Context, member domain.MemberID, key string, p protocol.RunLaunchParams, granted domain.RunLimits, refusal error, selected *domain.LaunchBase, requested time.Time) (kept *domain.LaunchIntent, untried string, perr *protocol.Error) {
	// What is refused here was not kept, so its refusal must not say it
	// waits. A launch sent behind the waiting ones was never tried: it is
	// neither kept nor refused, and its caller tries it, with untried as
	// why it could not wait, as a launch that did not ask to.
	notKept := func(why string) (*domain.LaunchIntent, string, *protocol.Error) {
		if errors.Is(refusal, scheduler.ErrLaunchesWaiting) {
			return nil, why, nil
		}
		return nil, "", &protocol.Error{Code: protocol.CodeUnavailable, Message: fmt.Sprintf("%s: %s; %s", protocol.MethodRunLaunch, refusal.Error(), why)}
	}
	stored := waitingLaunchRequest{RunLaunchParams: p}
	if p.RememberPermissionPrompts {
		stored.PromptsRequestedAt = requested.UnixNano()
	}
	params, err := launchRequest(stored)
	if err != nil {
		return nil, "", rpcError(err)
	}
	if len(params) > maxWaitingParams {
		return notKept(fmt.Sprintf("this launch was not kept to wait: its request is %d bytes, and a launch that waits may be at most %d bytes", len(params), maxWaitingParams))
	}
	if selected == nil {
		base, captureErr := s.cfg.Runs.CaptureLaunchBase(ctx, domain.WorkspaceID(p.WorkspaceID), p.CachedBase)
		if captureErr != nil {
			return nil, "", rpcError(captureErr)
		}
		selected = &base
	}
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	// One more than a member may have waiting is refused as it was before
	// launches waited.
	maxWaiting := s.awakeSettings(ctx).WaitingStarts()
	in, existing, err := s.cfg.Store.CreateLaunchIntent(ctx, &domain.LaunchIntent{
		MemberID: member, WorkspaceID: domain.WorkspaceID(p.WorkspaceID), IdempotencyKey: key, Method: protocol.MethodRunLaunch, Params: params,
		Harness: p.Harness, Task: strings.ToValidUTF8(p.Task[:min(len(p.Task), waitingTaskBytes)], ""),
		Base: *selected, Limits: &granted, Via: domain.ViaFrom(ctx), Connector: id.connector, Device: id.device, InPerson: domain.InPersonFrom(ctx), Refusal: refusal.Error(),
	}, maxWaiting, maxDailyWaiting)
	switch {
	case errors.Is(err, store.ErrTooManyWaiting):
		return notKept(fmt.Sprintf("this launch was not kept to wait: you already have %d launches waiting for room, the most one member may have", maxWaiting))
	case errors.Is(err, store.ErrTooManyWaitingToday):
		return notKept(fmt.Sprintf("this launch was not kept to wait: %d of your launches have waited for room in the last 24 hours, the most one member may have", maxDailyWaiting))
	}
	if err != nil {
		return nil, "", rpcError(err)
	}
	if !existing {
		s.countLaunchWait(ctx, domain.CapacityEvent{Kind: domain.CapacityWait, Op: waitingLaunchOp, Run: in.ID, Text: in.Refusal})
		// Its place in the order is taken now, not at the next pass: a
		// start asked for after it must not go first meanwhile.
		ask := domain.StartAsk{
			Run: in.ID, Member: in.MemberID, AskedAt: in.CreatedAt,
			OnMachine:    p.MachineID != "" && p.MachineID != protocol.RunMachineServer,
			LocalRefusal: !errors.Is(refusal, scheduler.ErrAwakeLimit) && s.localCapacityOnly(ctx, refusal),
		}
		if err = s.cfg.Runs.StartWaits(ctx, launchQueue, ask); err != nil {
			slog.Warn("launch: give a launch that waits its place in the order", "launch", in.ID, "error", err)
		}
	}
	// One sent behind the others was refused no room: it is tried soon.
	if errors.Is(refusal, scheduler.ErrLaunchesWaiting) {
		s.RoomAppeared()
	}
	return in, "", nil
}

// countLaunchWait logs e as the scheduler logs its capacity events and adds
// it to its counter.
func (s *Server) countLaunchWait(ctx context.Context, e domain.CapacityEvent) {
	e.At = time.Now().UTC()
	slog.Info("launch: capacity: "+e.Kind, "op", e.Op, "cause", e.Cause, "run", e.Run, "waited", e.Waited, "text", e.Text)
	if err := s.cfg.Store.CountCapacityEvent(context.WithoutCancel(ctx), e); err != nil {
		slog.Warn("launch: capacity: count "+e.Kind, "run", e.Run, "error", err)
	}
}

// endedLaunchError answers a request whose launch waited and ended without
// a session: the same key never launches again.
func endedLaunchError(in *domain.LaunchIntent) *protocol.Error {
	code := protocol.CodeUnavailable
	if in.State == domain.IntentCancelled {
		code = protocol.CodeConflict
	}
	return &protocol.Error{Code: code, Message: fmt.Sprintf("%s: the launch under idempotency_key %q waited for room and ended %s: %s; use a new key to launch again",
		protocol.MethodRunLaunch, in.IdempotencyKey, in.State, in.Refusal)}
}

func (s *Server) launchWaitingList(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.LaunchWaitingListParams](params)
	if perr != nil {
		return nil, perr
	}
	result := protocol.LaunchWaitingListResult{Waiting: []protocol.LaunchWaiting{}}
	if p.WholeTask && p.ID == "" {
		return nil, invalidParams(protocol.MethodLaunchWaitingList + ": whole_task needs id")
	}
	if p.ID != "" {
		in, perr := s.ownLaunchIntent(ctx, member, p.ID, protocol.MethodLaunchWaitingList)
		if perr != nil {
			return nil, perr
		}
		w := wireWaiting(in, s.awakeSettings(ctx).Wait())
		if p.WholeTask {
			if w.Task, perr = s.wholeTask(ctx, in, member); perr != nil {
				return nil, perr
			}
		}
		result.Waiting = append(result.Waiting, *w)
		return result, nil
	}
	wait := s.awakeSettings(ctx).Wait()
	list, err := s.cfg.Store.LaunchIntents(ctx, member, time.Now().Add(-launchEndedShown))
	if err != nil {
		return nil, rpcError(err)
	}
	for _, in := range list {
		// What its own member cancelled needs no telling.
		if in.State.Open() || in.Refusal != cancelledBy(in.MemberID) {
			result.Waiting = append(result.Waiting, *wireWaiting(in, wait))
		}
	}
	return result, nil
}

// wholeTask is the task of waiting launch in as its request keeps it,
// for member, who must have made it.
func (s *Server) wholeTask(ctx context.Context, in *domain.LaunchIntent, member domain.MemberID) (string, *protocol.Error) {
	const method = protocol.MethodLaunchWaitingList
	if in.MemberID != member {
		return "", &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: no waiting launch %s", method, in.ID)}
	}
	kept, err := s.cfg.Store.LaunchIntentRequest(ctx, in.ID)
	if err != nil {
		return "", rpcError(err)
	}
	var p protocol.RunLaunchParams
	if len(kept.Params) == 0 || json.Unmarshal(kept.Params, &p) != nil {
		return "", &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: launch %s keeps no request; only a launch that waits does", method, in.ID)}
	}
	return p.Task, nil
}

// ownLaunchIntent returns the waiting launch id of member, or of anyone for
// a super admin. Another member's is not found.
func (s *Server) ownLaunchIntent(ctx context.Context, member domain.MemberID, id, method string) (*domain.LaunchIntent, *protocol.Error) {
	in, err := s.cfg.Store.GetLaunchIntent(ctx, domain.RunID(id))
	if err == nil && in.MemberID != member && !s.superAdmin(ctx, member) {
		err = store.ErrNotFound
	}
	if errors.Is(err, store.ErrNotFound) {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: no waiting launch %s", method, id)}
	}
	if err != nil {
		return nil, rpcError(err)
	}
	return in, nil
}

func (s *Server) launchWaitingCancel(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.LaunchWaitingCancelParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.ID == "" {
		return nil, invalidParams("id is required")
	}
	in, perr := s.ownLaunchIntent(ctx, member, p.ID, protocol.MethodLaunchWaitingCancel)
	if perr == nil {
		perr = assistantLaunchCancel(ctx, member, in)
	}
	if perr != nil {
		return nil, perr
	}
	now := time.Now()
	err := s.cfg.Store.EndLaunchIntent(ctx, in.ID, domain.IntentCancelled, cancelledBy(member), now)
	if errors.Is(err, store.ErrConflict) {
		if in, perr = s.ownLaunchIntent(ctx, member, p.ID, protocol.MethodLaunchWaitingCancel); perr != nil {
			return nil, perr
		}
		if in.State == domain.IntentStarted {
			return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: launch %s has started; stop session %s instead", protocol.MethodLaunchWaitingCancel, in.ID, in.ID)}
		}
		return *wireWaiting(in, s.awakeSettings(ctx).Wait()), nil
	}
	if err != nil {
		return nil, rpcError(err)
	}
	noteChange(ctx)
	s.cfg.Runs.StartLeft(launchQueue, in.ID)
	if member == in.MemberID {
		s.countLaunchWait(ctx, domain.CapacityEvent{Kind: domain.CapacityWaitEnd, Op: waitingLaunchOp, Cause: "cancelled", Run: in.ID, Waited: now.Sub(in.CreatedAt)})
	} else {
		s.launchEnded(s.authCtx(), in, domain.IntentCancelled, cancelledBy(member), now)
	}
	if in, perr = s.ownLaunchIntent(ctx, member, p.ID, protocol.MethodLaunchWaitingCancel); perr != nil {
		return nil, perr
	}
	return *wireWaiting(in, s.awakeSettings(ctx).Wait()), nil
}

func cancelledBy(member domain.MemberID) string { return "cancelled by " + string(member) }

// launchNotifier pushes a notice to a member's devices.
type launchNotifier interface {
	Notify(ctx context.Context, member domain.MemberID, title, body string, run domain.RunID, urgent bool, flush <-chan struct{}, current func(context.Context) bool) error
}

// launchEnded counts and tells the member of a waiting launch that ended
// without a session, as a session that needs them is pushed. It stays in
// launch.waiting.list for a day.
func (s *Server) launchEnded(ctx context.Context, in *domain.LaunchIntent, to domain.LaunchIntentState, reason string, now time.Time) {
	s.countLaunchWait(ctx, domain.CapacityEvent{Kind: domain.CapacityWaitEnd, Op: waitingLaunchOp, Cause: string(to), Run: in.ID, Waited: now.Sub(in.CreatedAt), Text: reason})
	notifier, ok := s.cfg.Services.Push.(launchNotifier)
	if !ok || !s.beginHandler() {
		return
	}
	go func() {
		defer s.wg.Done()
		if err := notifier.Notify(ctx, in.MemberID, "A waiting launch did not start", reason, in.ID, true, nil, nil); err != nil && ctx.Err() == nil {
			slog.Warn("launch: tell the member a waiting launch ended", "launch", in.ID, "member", in.MemberID, "error", err)
		}
	}()
}

// RoomAppeared tells the server a session ended or fell asleep: the waiting
// launches are tried at the next launchRoomGap tick, before the clock would.
func (s *Server) RoomAppeared() {
	select {
	case s.launchRoom <- struct{}{}:
	default:
	}
}

// DispatchWaitingLaunches starts waiting launches until ctx ends: the
// oldest every launchRetryEvery, and at once, launchRoomGap apart, after
// RoomAppeared, so room that appears is offered to them first. The server
// that owns s runs it, once, beside Serve. Each pass first settles the
// launches a stopped server left claimed, so nothing else may.
func (s *Server) DispatchWaitingLaunches(ctx context.Context) {
	if s.cfg.Recovered != nil {
		select {
		case <-s.cfg.Recovered:
		case <-ctx.Done():
			return
		}
	}
	tick := time.NewTicker(launchRoomGap)
	defer tick.Stop()
	var tried time.Time
	signalled := true
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.launchRoom:
			signalled = true
			continue
		case now := <-tick.C:
			if !signalled && now.Sub(tried) < launchRetryEvery {
				continue
			}
			signalled, tried = false, now
			s.dispatchWaiting(ctx, now)
		}
	}
}

// dispatchWaiting is one pass at now: the resumes that wait, then the
// waiting launches. The resumes can take a while, so the launches are
// judged at their own time.
func (s *Server) dispatchWaiting(ctx context.Context, now time.Time) {
	began := time.Now()
	s.resumeWaiting(ctx, now)
	s.startWaitingLaunches(ctx, now.Add(time.Since(began)))
}

// startWaitingLaunches tries the waiting launches, the oldest first or in
// the order awake sessions go to them, until one is refused for want of
// room: the ones behind it need as much. One that waited the setting's wait
// ends expired; one a check refuses ends refused and does not hold up the
// next.
func (s *Server) startWaitingLaunches(ctx context.Context, now time.Time) {
	s.launchPass.Lock()
	defer s.launchPass.Unlock()
	// Passes do not overlap and a try holds its claim only within one, so
	// an intent still starting was left by a try whose last write failed.
	// Settling comes before deleting: it names a started launch's session in
	// its key's receipt, which must outlive the intent.
	if err := s.cfg.Store.RecoverLaunchIntents(ctx); err != nil {
		slog.Warn("launch: settle the launches a try left starting", "error", err)
	} else if last := time.Unix(0, s.launchPruned.Load()); now.Sub(last) >= time.Hour {
		s.launchPruned.Store(now.UnixNano())
		if err := s.cfg.Store.PruneLaunchIntents(ctx, now.Add(-launchIntentsKept)); err != nil {
			slog.Warn("launch: delete old waiting launches", "error", err)
		}
	}
	waiting, err := s.cfg.Store.LaunchIntents(ctx, "", time.Time{})
	if err != nil {
		slog.Warn("launch: list waiting launches", "error", err)
		return
	}
	wait := s.awakeSettings(ctx).Wait()
	expire := func(in *domain.LaunchIntent, at time.Time) {
		reason := fmt.Sprintf("no room within %s; the last refusal: %s", domain.WaitText(wait), in.Refusal)
		if err := s.cfg.Store.EndLaunchIntent(ctx, in.ID, domain.IntentExpired, reason, at); err == nil {
			s.cfg.Runs.StartLeft(launchQueue, in.ID)
			s.launchEnded(ctx, in, domain.IntentExpired, reason, at)
		} else if !errors.Is(err, store.ErrConflict) {
			slog.Warn("launch: expire a waiting launch", "launch", in.ID, "error", err)
		}
	}
	// One whose wait is over takes no place in the order.
	waiting = slices.DeleteFunc(waiting, func(in *domain.LaunchIntent) bool {
		if in.State == domain.IntentWaiting && now.Sub(in.CreatedAt) >= wait {
			expire(in, now)
			return true
		}
		return in.State != domain.IntentWaiting
	})
	asks := make([]domain.StartAsk, len(waiting))
	for i, in := range waiting {
		asks[i] = domain.StartAsk{Run: in.ID, Member: in.MemberID, AskedAt: in.CreatedAt}
	}
	if order, orderErr := s.cfg.Runs.StartOrder(ctx, launchQueue, asks); orderErr != nil {
		slog.Warn("launch: order the waiting launches; the oldest goes first", "error", orderErr)
	} else {
		slices.SortStableFunc(waiting, func(a, b *domain.LaunchIntent) int {
			return cmp.Compare(slices.Index(order, a.ID), slices.Index(order, b.ID))
		})
	}
	began := time.Now()
	for _, in := range waiting {
		if ctx.Err() != nil {
			return
		}
		// A try can take a while: the ones after it are judged at their own time.
		at := now.Add(time.Since(began))
		if at.Sub(in.CreatedAt) >= wait {
			expire(in, at)
			continue
		}
		if !s.startWaitingLaunch(ctx, in, at) {
			return
		}
	}
}

// A refusal for local resources stops neither queue while a later
// request could use a joined machine. A shared limit stops the pass.
func (s *Server) localCapacityOnly(ctx context.Context, err error) bool {
	if !s.cfg.Runs.StartsOnMachines() {
		return false
	}
	var awake *scheduler.AwakeRefusal
	local := errors.As(err, &awake) && awake.Room || errors.Is(err, scheduler.ErrMemoryPressure) ||
		errors.Is(err, scheduler.ErrDiskFull) || errors.Is(err, scheduler.ErrCapacityUnknown)
	if !local {
		return false
	}
	hosts, err := s.cfg.Store.ListHosts(ctx)
	if err != nil {
		slog.Warn("start queue: list machines", "error", err)
		return false
	}
	return slices.ContainsFunc(hosts, func(h *domain.Host) bool {
		return h.LostAt == nil && (h.Mode == domain.HostOn || h.Mode == domain.HostNamed)
	})
}

// startWaitingLaunch replays in's request as its member, so every check a
// fresh launch makes is made again now. It reports false when the server
// still has no room.
func (s *Server) startWaitingLaunch(ctx context.Context, in *domain.LaunchIntent, now time.Time) bool {
	if err := s.cfg.Store.ClaimLaunchIntent(ctx, in.ID, now); err != nil {
		if !errors.Is(err, store.ErrConflict) {
			slog.Warn("launch: claim a waiting launch", "launch", in.ID, "error", err)
		}
		return true
	}
	// The row as it is now: the list carries no request, and a member merge
	// since may have given the launch to another member.
	in, err := s.cfg.Store.LaunchIntentRequest(ctx, in.ID)
	if err != nil {
		slog.Warn("launch: read a claimed launch; the next pass returns it to waiting", "error", err)
		return true
	}
	var p waitingLaunchRequest
	if err = json.Unmarshal(in.Params, &p); err != nil {
		s.endRefused(ctx, in, "the stored request cannot be read: "+err.Error(), now)
		return true
	}
	p.IdempotencyKey = in.IdempotencyKey
	params, err := json.Marshal(p.RunLaunchParams)
	if err != nil {
		s.endRefused(ctx, in, "the stored request cannot be written: "+err.Error(), now)
		return true
	}
	local, err := s.launchIdentity(ctx, in, false, now)
	if err != nil {
		s.unverified(ctx, in, err, now)
		return true
	}
	attempt := &launchAttempt{intent: in, promptsRequestedAt: p.PromptsRequestedAt, created: make(chan struct{})}
	// Again once the launch holds the admission lock: a revocation that
	// finished while it waited for the lock must stop it.
	attempt.recheck = func(ctx context.Context) error {
		_, err := s.launchIdentity(ctx, in, false, time.Now())
		return err
	}
	if now.Sub(time.Unix(0, s.launchReclaimed.Load())) >= launchReclaimEvery {
		attempt.reclaim = func() { s.launchReclaimed.Store(now.UnixNano()) }
	}
	if !s.beginHandler() {
		return false
	}
	done := make(chan *protocol.Error, 1)
	go func() {
		defer s.wg.Done()
		try := domain.WithInPersonAs(domain.WithVia(context.WithValue(ctx, launchAttemptKey{}, attempt), in.Via), in.InPerson)
		_, perr := local.Call(try, in.Method, params)
		done <- perr
	}()
	started := func() bool {
		slog.Info("launch: a waiting launch started", "launch", in.ID, "member", in.MemberID, "waited", now.Sub(in.CreatedAt), "attempts", in.Attempts, "passed", in.Passed)
		s.countLaunchWait(ctx, domain.CapacityEvent{Kind: domain.CapacityWaitEnd, Op: waitingLaunchOp, Cause: "started", Run: in.ID, Waited: now.Sub(in.CreatedAt)})
		return true
	}
	var perr *protocol.Error
	select {
	case <-attempt.created:
		// The session exists and goes on provisioning by itself: what
		// fails from here is the session's to show. The next launch need
		// not wait for it.
		return started()
	case perr = <-done:
	}
	// Both can be ready: a session that exists is a start whatever its
	// provisioning then returned.
	select {
	case <-attempt.created:
		return started()
	default:
	}
	switch {
	case perr == nil:
		switch _, err := s.cfg.Store.GetRun(ctx, in.ID); {
		case err == nil:
			// Its session existed already; the next pass settles the row.
			return started()
		case !errors.Is(err, store.ErrNotFound):
			// Not known whether it exists: the next pass settles the row.
			slog.Warn("launch: read the session of a launch that answered", "launch", in.ID, "error", err)
			return true
		}
		// Answered without this launch: its key already named a session.
		s.endRefused(ctx, in, "its idempotency key already answers with another session, so this one was not started", now)
		return true
	case ctx.Err() != nil:
		// A server stopping: the next one returns it to waiting.
		return false
	case scheduler.IsCapacityRefusal(attempt.refused):
		s.release(ctx, in, attempt.refused.Error(), false)
		return s.localCapacityOnly(ctx, attempt.refused)
	case (perr.Code == protocol.CodeInternal || perr.Code == protocol.CodeUnavailable) && in.Failures+1 < maxLaunchFailures:
		// Not a refusal: a read or write that failed, or something that
		// could not be reached. It is tried again, a few times.
		s.release(ctx, in, perr.Message, true)
		return true
	}
	s.endRefused(ctx, in, perr.Message, now)
	return true
}

// launchRequest is p as a waiting launch stores it. It leaves <, > and &
// as they are: escaped, as json.Marshal writes them, a task of markup
// would be stored at six times its size.
func launchRequest(p waitingLaunchRequest) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(p); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// sameRequest is whether stored, the request a waiting launch keeps, is p.
// Both are written anew, so one stored by a server that escaped it compares.
func sameRequest(stored json.RawMessage, p protocol.RunLaunchParams) bool {
	var kept protocol.RunLaunchParams
	if err := json.Unmarshal(stored, &kept); err != nil {
		return false
	}
	was, err := launchRequest(waitingLaunchRequest{RunLaunchParams: kept})
	if err != nil {
		return false
	}
	sent, err := launchRequest(waitingLaunchRequest{RunLaunchParams: p})
	return err == nil && bytes.Equal(was, sent)
}

// errUnverified marks a check of what admitted a launch that could not be
// made, as opposed to one that refused it.
var errUnverified = errors.New("could not be checked")

// launchIdentity is who starts in: its member, or the connector that asked
// for it with the grant and scopes it has now, and only while the edge
// device it was asked from is admitted, within its lease when direct is
// set. What admitted the request must still admit it. An error is a refusal unless it is errUnverified.
func (s *Server) launchIdentity(ctx context.Context, in *domain.LaunchIntent, direct bool, now time.Time) (*Local, error) {
	// A read that failed says nothing about access; a missing row, or a
	// grant refused for good, does.
	read := func(what string, err error) error {
		if !errors.As(err, new(GrantRefused)) && errors.Unwrap(err) != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, permissions.ErrNoAccess) {
			return fmt.Errorf("%w: %s: %w", errUnverified, what, err)
		}
		return fmt.Errorf("%s is no longer admitted: %w", what, err)
	}
	switch {
	case in.Connector != "":
		what := fmt.Sprintf("the connector that asked for it (%s)", in.Via)
		connectors, ok := s.cfg.Store.(store.ConnectorStore)
		if !ok {
			return nil, fmt.Errorf("%s cannot be checked on this server", what)
		}
		c, err := connectors.GetConnector(ctx, in.Connector)
		if err == nil && (c.Member != in.MemberID || !c.RefreshExpiresAt.After(now)) {
			err = store.ErrNotFound
		}
		if err != nil {
			return nil, read(what, err)
		}
		grant := ConnectorGrant{Member: c.Member, Device: c.Device, Provider: c.Provider, Subject: c.Subject}
		if err = s.CheckConnectorGrant(ctx, grant); err != nil {
			return nil, read(what, err)
		}
		return s.ConnectorLocal(grant, c.ID, c.ClientName, c.Scopes), nil
	case in.Device != "":
		if err := s.checkConnIdentity(ctx, connIdentity{member: in.MemberID, device: in.Device, direct: direct}); err != nil {
			return nil, read("the device that asked for it", err)
		}
	}
	return s.Local(in.MemberID), nil
}

// unverified settles a claimed launch whose identity check did not pass:
// refused when the check refused it, and waiting again, a few times, when
// the check could not be made.
func (s *Server) unverified(ctx context.Context, in *domain.LaunchIntent, err error, now time.Time) {
	if errors.Is(err, errUnverified) && in.Failures+1 < maxLaunchFailures {
		s.release(ctx, in, err.Error(), true)
		return
	}
	s.endRefused(ctx, in, err.Error(), now)
}

// release returns a claimed launch to waiting with the reason its try did
// not start it.
func (s *Server) release(ctx context.Context, in *domain.LaunchIntent, reason string, failed bool) {
	if err := s.cfg.Store.ReleaseLaunchIntent(ctx, in.ID, reason, failed); err != nil && !errors.Is(err, store.ErrConflict) {
		slog.Warn("launch: return a launch to waiting", "launch", in.ID, "error", err)
	}
}

// endRefused ends a claimed launch refused, unless a cancel or its own
// session's creation settled it first.
func (s *Server) endRefused(ctx context.Context, in *domain.LaunchIntent, reason string, now time.Time) {
	// A member merge during the try gave the launch to another member: what
	// refused the old one says nothing about the new, who is tried next.
	err := s.cfg.Store.RefuseLaunchIntent(ctx, in.ID, in.MemberID, reason, now)
	if fresh, getErr := s.cfg.Store.GetLaunchIntent(ctx, in.ID); errors.Is(err, store.ErrConflict) && getErr == nil && fresh.State == domain.IntentStarting && fresh.MemberID != in.MemberID {
		s.release(ctx, in, "its member was merged into another while it was tried", false)
		return
	}
	switch {
	case err == nil:
		s.cfg.Runs.StartLeft(launchQueue, in.ID)
		s.launchEnded(ctx, in, domain.IntentRefused, reason, now)
	case errors.Is(err, store.ErrConflict):
		// A cancel settled it first.
	default:
		slog.Warn("launch: end a waiting launch refused", "launch", in.ID, "error", err)
	}
}
