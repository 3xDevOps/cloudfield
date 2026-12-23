// Package children lets a run start child runs on other agents and models,
// within the accounts, limits and budgets its owner already authorized.
package children

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/ctxlock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/fallback"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// Runs is the scheduler side of a child run.
type Runs interface {
	LaunchWithOptions(ctx context.Context, workspace domain.WorkspaceID, member, account domain.MemberID, task, harness string, mode domain.LaunchMode, opts domain.LaunchOptions) (*domain.Run, error)
	WakeRefusal(agent string, mode domain.LaunchMode) error
	// HelperPlacement reports why a subsession of parent, launched for
	// owner on account under permission, takes a VM of its own, or the empty string when it
	// runs beside parent in parent's VM.
	HelperPlacement(ctx context.Context, parent *domain.Run, owner domain.MemberID, account domain.Account, harness string, mode domain.LaunchMode, permission domain.Permission, maxLive int) string
	// PublishHelper publishes the work of run where run runs beside its
	// parent, and reports whether it does: such a subsession has no
	// checkout to publish from.
	PublishHelper(ctx context.Context, run domain.RunID) (bool, error)
	// BesideParent reports whether open run runs in its parent's VM, or did
	// until that VM ended.
	BesideParent(run domain.RunID) bool
	StopForParent(ctx context.Context, run, parent domain.RunID, attached func() error) error
	SettleForParent(ctx context.Context, run, parent domain.RunID, attached func() error) error
	// CloseForParent closes a child as its closed parent's outcome, a
	// completed one accepted; attached is asked where the close commits,
	// and its error refuses it.
	CloseForParent(ctx context.Context, run domain.RunID, actor domain.MemberID, outcome domain.RunStatus, attached func() error) error
	// DiscardKeptForParent deletes the checkouts the server keeps of the
	// ended child run on its parent's say-so and returns what each held;
	// attached is asked while nothing can start in them, and its error
	// refuses it.
	DiscardKeptForParent(ctx context.Context, run, parent domain.RunID, attached func() error) ([]protocol.ChildKept, error)
	DefaultMode(ctx context.Context, member, account domain.MemberID, harnessName string) (domain.LaunchMode, error)
	// ReserveSpare returns the session ID of a spare session of member that
	// a subsession can start as, for it to be reserved under, or "". launch
	// gives the account and the options LaunchWithOptions is then called
	// with, and is asked only while member has a spare. DropReservedSpare
	// removes one no subsession starts as.
	ReserveSpare(ctx context.Context, workspace domain.WorkspaceID, member domain.MemberID, task, harness string, mode domain.LaunchMode, launch func() (domain.MemberID, domain.LaunchOptions, error)) domain.RunID
	DropReservedSpare(member domain.MemberID, run domain.RunID)
	// FinalizeBranch makes run's branch name final as it stands.
	FinalizeBranch(ctx context.Context, run domain.RunID) error
	// SpareMissed reports whether a launch failed only because the spare
	// session the subsession was reserved under differs from it and is
	// being removed. AwaitSpare returns once it is gone, or after a
	// minute, and the launch is tried again.
	SpareMissed(err error) bool
	AwaitSpare(ctx context.Context, run domain.RunID)
	// ChildLogin resolves the first login to check at dispatch.
	ChildLogin(ctx context.Context, workspace domain.WorkspaceID, owner, account domain.MemberID, inherited domain.LoginID, harness string, mode domain.LaunchMode, permission domain.Permission) (domain.LoginID, error)
	LoginPayer(ctx context.Context, workspace domain.WorkspaceID, home domain.MemberID, harness string, mode domain.LaunchMode) (string, error)
	LoginUsageUnknown(ctx context.Context, home domain.MemberID, login domain.Account, harness string) (bool, error)
	FallbackLaunchable(ctx context.Context, member, requested domain.MemberID, account domain.Account, harnessName string, mode domain.LaunchMode, permission domain.Permission) (bool, error)
	AgentModels(ctx context.Context, member, account domain.MemberID, name string, refresh bool) (protocol.AgentModelsResult, error)
	Paused(run domain.RunID) bool
	// ReturnToParent ends run, a subsession of parent whose success report
	// stands, once all its work is proven to be on a branch; still is asked
	// of the commits it is proven at, last as the end is written. adopt is
	// for a success with no return recorded. domain.KeptOpenError is why it stays open and
	// domain.ErrReturnLater asks for another try.
	ReturnToParent(ctx context.Context, run, parent domain.RunID, report string, adopt bool, still func(saved []domain.SavedCheckout) error) error
	// ReturnReport is what ReturnToParent would find, changing nothing.
	ReturnReport(ctx context.Context, run, parent domain.RunID, report string) ([]domain.SavedCheckout, error)
	// CheckSaved reports whether run can be opened again with saved, and
	// whether its own branches hold it.
	CheckSaved(ctx context.Context, run *domain.Run, saved []domain.SavedCheckout) (onBranch bool, err error)
	// Sandbox is run's sandbox as the scheduler knows it.
	Sandbox(run domain.RunID) protocol.RunSandbox
	// CapacityRefused reports whether a launch failed only because the
	// server had no room for it.
	CapacityRefused(err error) bool
	// AwakeSettings are the awake settings in force.
	AwakeSettings(ctx context.Context) (domain.AwakeSettings, error)
	// StartOrder notes that asks are the starts queue can try now, drops
	// the place of each it named before and not now, and returns their sessions in
	// the order free awake sessions go to them.
	StartOrder(ctx context.Context, queue string, asks []domain.StartAsk) ([]domain.RunID, error)
	// RunCLI is the name of the coordination command in run's container,
	// for text the server sends that run.
	RunCLI(ctx context.Context, run domain.RunID) string
}

// Git publishes run branches and copies a child's into its parent.
type Git interface {
	PublishRunBranch(ctx context.Context, run domain.RunID) (string, error)
	// PublishKeptBranch publishes a session's kept checkout, not its
	// extra repositories', as checkout cleanup does, and fails while it
	// holds commits it cannot publish.
	PublishKeptBranch(ctx context.Context, run domain.RunID) error
	FetchRunBranch(ctx context.Context, ws domain.WorkspaceID, branch string, into domain.RunID, ref string) (string, error)
	// FetchSaved copies the commit a returned subsession was proven at, which
	// outlives its branch.
	FetchSaved(ctx context.Context, saved domain.SavedCheckout, into domain.RunID, ref string) (string, error)
	FetchCaptured(ctx context.Context, ws domain.WorkspaceID, tree artifact.Receipt, into domain.RunID, ref string) (string, error)
}

// Agents lists the agents member can launch on account, as agent.list does.
type Agents interface {
	ListAgents(ctx context.Context, member, account domain.MemberID) ([]protocol.AgentInfo, error)
}

// Mailer delivers a server-written message from one run to another and
// wakes the recipient. NotifyStored is for a notice sent on a clock: a
// recipient with no sandbox keeps it, and none is started for it. One that
// ended gets nothing, which NotifyStored returns as an error.
type Mailer interface {
	Notify(ctx context.Context, from, to domain.RunID, body, correlation, key string) error
	NotifyStored(ctx context.Context, from, to domain.RunID, body, correlation, key string) error
}

// Admitter is the workspace budget gate.
type Admitter interface {
	Admit(ctx context.Context, workspace domain.WorkspaceID, member domain.MemberID) error
}

// Store is what the service reads and writes.
type Store interface {
	store.Store
	store.ChildStore
	ReleasedTree(ctx context.Context, run domain.RunID) (artifact.Receipt, bool, error)
	store.ChildReturnStore
	KeptUntoldParents(ctx context.Context) ([]domain.PublishRefusal, error)
	TellKeptParent(ctx context.Context, run domain.RunID, keys []domain.RunID, at time.Time) error
	GetRunMessageByIdempotency(ctx context.Context, from domain.RunID, key string) (*store.RunMessage, error)
}

type Config struct {
	Store Store
	// Self reads the row of the run that calls, which may be a spare
	// session no member can see; Store.GetRun when unset.
	Self func(context.Context, domain.RunID) (*domain.Run, error)
	Runs Runs
	Git  Git
	// Agents and Cost resolve at call time: their owners are built after
	// this service, as is the Mailer SetMailer installs.
	Agents func() Agents
	Cost   func() Admitter
	Usage  fallback.QuotaReader
	// Bus carries the session changes that wake the reconcile loop.
	Bus events.Bus
	// Controlled reports whether a member holds a session's control.
	Controlled func(domain.RunID) bool
	// Reopen opens ended subsession child again as its owner may, for a
	// message of parent; with check it only answers whether it would be
	// allowed.
	Reopen func(ctx context.Context, child *domain.Run, parent domain.RunID, check bool) error
	// Authorize is sshd.AuthorizeLaunch; AuthorizationMu the mutex callers
	// hold across it and the launch's durable boundary.
	Authorize       func(ctx context.Context, st store.Store, actor domain.MemberID, account string, workspaces []domain.WorkspaceID) (domain.MemberID, error)
	AuthorizationMu *ctxlock.Mutex
	// Now is the clock the idle notice measures a quiet spell against;
	// time.Now when unset.
	Now func() time.Time
	// Interval is how often queued and ended children are reconciled.
	Interval time.Duration
	// Recovered closes once the scheduler recovered the runs a restart left,
	// so no child launch races that recovery.
	Recovered <-chan struct{}
}

type Service struct {
	cfg  Config
	kick chan struct{}

	mu   sync.Mutex
	mail Mailer
	// retryAt is when a subsession the server had no room for may next be
	// tried. A restart forgets it and tries one at once.
	retryAt time.Time
	// inFlight are the reservations a launch goroutine holds.
	inFlight map[domain.RunID]bool
	// waiting is the open subsession count last published for each run
	// whose success waits for them, so a pass publishes the ones that
	// changed without an event: a handoff's detach, a reservation that
	// ended unlaunched, a deleted run or an event the bus dropped.
	waiting map[domain.RunID]int
	// kept are the finished subsessions that stay open, returning is set
	// while a pass over returns runs, and resumeTries counts the refusals of
	// each resume under way.
	kept map[domain.RunID]bool
	// checking are the subsessions whose check runs, true once something of
	// one changed meanwhile.
	checking map[domain.RunID]bool
	// starting are the open subsessions whose sandbox a try started again.
	starting    map[domain.RunID]bool
	returning   bool
	resumeTries map[domain.RunID]int
	passes      sync.WaitGroup
	// settingsMu serializes read-modify-write of member settings and
	// workspace limits.
	settingsMu sync.Mutex
	cancel     context.CancelFunc
	done       chan struct{}
}

func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Runs == nil || cfg.Git == nil || cfg.Authorize == nil || cfg.AuthorizationMu == nil {
		return nil, errors.New("subsessions: store, sessions, git and launch authorization are required")
	}
	if cfg.Self == nil {
		cfg.Self = cfg.Store.GetRun
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Interval <= 0 {
		cfg.Interval = 3 * time.Second
	}
	return &Service{cfg: cfg, kick: make(chan struct{}, 1), inFlight: map[domain.RunID]bool{}, waiting: map[domain.RunID]int{},
		kept: map[domain.RunID]bool{}, checking: map[domain.RunID]bool{}, starting: map[domain.RunID]bool{}, resumeTries: map[domain.RunID]int{}}, nil
}

// Start recovers reservations a restart interrupted, then reconciles until
// Close.
func (s *Service) Start(ctx context.Context) error {
	waiting, err := s.cfg.Store.WaitingParents(ctx)
	if err != nil {
		return fmt.Errorf("subsessions: read the sessions waiting for subsessions: %w", err)
	}
	s.mu.Lock()
	s.waiting = waiting
	s.mu.Unlock()
	if err := s.recover(ctx); err != nil {
		return fmt.Errorf("subsessions: recover reservations: %w", err)
	}
	if err := s.loadKept(ctx); err != nil {
		return fmt.Errorf("subsessions: read the finished subsessions that stay open: %w", err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.mu.Lock()
	s.cancel, s.done = cancel, done
	s.mu.Unlock()
	var changes <-chan events.Event
	if s.cfg.Bus != nil {
		sub, err := s.cfg.Bus.Subscribe(runCtx, events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRunStatus, events.TypeRunController, events.TypeRunDiff, events.TypeGitBranch, events.TypeRunProtected, events.TypeRunSleep}}})
		if err != nil {
			cancel()
			return fmt.Errorf("subsessions: subscribe to session changes: %w", err)
		}
		changes = sub.Events()
	}
	go func() {
		defer close(done)
		if s.cfg.Recovered != nil {
			select {
			case <-s.cfg.Recovered:
			case <-runCtx.Done():
				return
			}
		}
		ticker := time.NewTicker(s.cfg.Interval)
		defer ticker.Stop()
		for {
			s.reconcile(runCtx)
			for due := false; !due; {
				due = true
				select {
				case <-runCtx.Done():
					return
				case <-ticker.C:
				case <-s.kick:
				case ev, ok := <-changes:
					if !ok {
						changes = nil
						continue
					}
					if _, moved := ev.Payload.(events.RunStatusPayload); !moved {
						due = s.recheck(runCtx, ev)
						continue
					}
					s.statusMoved(runCtx, ev)
				}
			}
		}
	}()
	return nil
}

func (s *Service) Close() error {
	s.mu.Lock()
	cancel, done := s.cancel, s.done
	s.cancel, s.done = nil, nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
		s.passes.Wait()
	}
	return nil
}

// SetMailer installs the coordination mailbox the parents' notices go to.
func (s *Service) SetMailer(m Mailer) {
	s.mu.Lock()
	s.mail = m
	s.mu.Unlock()
}

// Kick asks for a reconcile pass, as when a run's status changed.
func (s *Service) Kick() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// recover returns a launching reservation whose run never got a row to the
// queue, and marks one whose row exists started.
func (s *Service) recover(ctx context.Context) error {
	launching, err := s.cfg.Store.ChildrenInState(ctx, domain.ChildLaunching)
	if err != nil {
		return err
	}
	for _, c := range launching {
		to := domain.ChildQueued
		if _, getErr := s.cfg.Store.GetRun(ctx, c.RunID); getErr == nil {
			to = domain.ChildStarted
		}
		// One returned to the queue keeps the refusal it waited on.
		errText := ""
		if to == domain.ChildQueued {
			errText = c.Error
		}
		if err := s.cfg.Store.SetChildState(ctx, c.RunID, to, errText, domain.ChildLaunching); err != nil {
			return err
		}
	}
	return nil
}

// repairStarted marks started a launching reservation whose run row
// exists, in case recording it at creation failed, and returns to the queue
// one no launch holds any more, whose last state could not be written.
func (s *Service) repairStarted(ctx context.Context) error {
	launching, err := s.cfg.Store.ChildrenInState(ctx, domain.ChildLaunching)
	if err != nil {
		return err
	}
	for _, c := range launching {
		// Read before the row: a launch that ends between the two reads
		// may have created it.
		held := s.held(c.RunID)
		if _, getErr := s.cfg.Store.GetRun(ctx, c.RunID); getErr != nil {
			if errors.Is(getErr, store.ErrNotFound) && !held {
				if err := s.cfg.Store.SetChildState(ctx, c.RunID, domain.ChildQueued, c.Error, domain.ChildLaunching); err != nil && !errors.Is(err, store.ErrConflict) {
					return err
				}
			}
			continue
		}
		if err := s.cfg.Store.SetChildState(ctx, c.RunID, domain.ChildStarted, "", domain.ChildLaunching); err != nil && !errors.Is(err, store.ErrConflict) {
			return err
		}
	}
	return nil
}

func (s *Service) reconcile(ctx context.Context) {
	if err := s.repairStarted(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("subsessions: repair started reservations", "error", err)
	}
	if err := s.dispatch(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("subsessions: dispatch failed", "error", err)
	}
	if err := s.settle(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("subsessions: settle failed", "error", err)
	}
	if err := s.noticeIdle(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("children: idle notices failed", "error", err)
	}
	if err := s.noticeStopped(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("children: stopped notices failed", "error", err)
	}
	if err := s.noticeKept(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("subsessions: kept checkout notices failed", "error", err)
	}
	s.goReturns(ctx)
	if err := s.publishWaiting(ctx); err != nil && ctx.Err() == nil {
		slog.Warn("subsessions: publish waiting sessions", "error", err)
	}
}

// publishWaiting publishes run.children for each run whose success waits
// for subsessions and whose open count moved since it was last published,
// down to none.
func (s *Service) publishWaiting(ctx context.Context) error {
	now, err := s.cfg.Store.WaitingParents(ctx)
	if err != nil {
		return err
	}
	var moved []domain.RunID
	s.mu.Lock()
	for run, open := range s.waiting {
		if now[run] != open {
			moved = append(moved, run)
		}
	}
	for run, open := range now {
		if last, ok := s.waiting[run]; !ok || last != open {
			moved = append(moved, run)
		}
	}
	s.mu.Unlock()
	for _, run := range slices.Compact(slices.Sorted(slices.Values(moved))) {
		s.publish(ctx, run, "")
	}
	return nil
}

func (s *Service) notify(ctx context.Context, from, to domain.RunID, body, key string) error {
	return s.mailTo(ctx, from, to, body, key, false)
}

// mailTo is notify; stored, it starts no sandbox for a parent that has none.
func (s *Service) mailTo(ctx context.Context, from, to domain.RunID, body, key string, stored bool) error {
	s.mu.Lock()
	mail := s.mail
	s.mu.Unlock()
	if mail == nil {
		return errors.New("subsessions: the coordination mailbox is not connected")
	}
	send := mail.Notify
	if stored {
		send = mail.NotifyStored
	}
	if err := send(ctx, from, to, body, "", key); err != nil {
		slog.Warn("children: notify parent", "child", from, "parent", to, "error", err)
		return err
	}
	return nil
}

func denied(format string, args ...any) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(format, args...)}
}

func invalid(format string, args ...any) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf(format, args...)}
}

func rpcErr(method string, err error) *protocol.Error {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		return pe
	}
	code := protocol.CodeInternal
	switch {
	case errors.Is(err, store.ErrConflict):
		code = protocol.CodeConflict
	case errors.Is(err, store.ErrNotFound):
		code = protocol.CodeNotFound
	case errors.Is(err, permissions.ErrDenied):
		code = protocol.CodeDenied
	}
	return &protocol.Error{Code: code, Message: method + ": " + err.Error()}
}

// statusMoved tells subscribers an attached child's parent has one
// subsession more or fewer open, when the child's run starts, ends or is
// resumed.
func (s *Service) statusMoved(ctx context.Context, ev events.Event) {
	p, ok := ev.Payload.(events.RunStatusPayload)
	if !ok || p.From != "" && p.From.Terminal() == p.To.Terminal() {
		return
	}
	parent, err := s.ReportRecipient(ctx, ev.RunID)
	if err != nil {
		slog.Warn("subsessions: read the parent of a session whose status moved", "run", ev.RunID, "error", err)
		return
	}
	if parent != "" {
		s.publish(ctx, parent, "")
		// A parent that is a subsession itself can wait for this end.
		if s.recheck(ctx, events.Event{RunID: parent}) {
			s.Kick()
		}
	}
}

// publish tells subscribers a run's child-run fields changed.
func (s *Service) publish(ctx context.Context, run domain.RunID, actor domain.MemberID) {
	if s.cfg.Bus == nil {
		return
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if errors.Is(err, store.ErrNotFound) {
		s.mu.Lock()
		delete(s.waiting, run)
		s.mu.Unlock()
		return
	}
	if err != nil {
		slog.Warn("subsessions: read session for its event", "run", run, "error", err)
		return
	}
	if _, err := s.cfg.Bus.Publish(ctx, events.Event{
		WorkspaceID: r.WorkspaceID, RunID: r.ID, ActorID: actor,
		Payload: events.RunChildrenPayload{Children: r.Children, Detached: r.Detached, OpenSubsessions: r.OpenSubsessions},
	}); err != nil {
		slog.Warn("subsessions: publish run.children", "run", run, "error", err)
		return
	}
	s.mu.Lock()
	if r.OpenSubsessions > 0 && (r.Review == domain.ReviewReady || r.Review == domain.ReviewLater) {
		s.waiting[run] = r.OpenSubsessions
	} else {
		delete(s.waiting, run)
	}
	s.mu.Unlock()
}
