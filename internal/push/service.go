// Package push tells a member, on the devices they subscribed, that a run
// started needing them: the run's owner. It is a Web Push application server (RFC
// 8030, with RFC 8291 encryption and RFC 8292 VAPID): the browser vendor's
// push service relays each message, and only the subscribed browser can
// read it.
//
// The service is a bus consumer. Every event that can change what a run
// needs makes it read the run again, and decide from that, so what it
// announces is the run's state, not the event. A need is announced once, and only while it still stands.
// While its member is using a dashboard the announcement waits, and is sent
// once they have been away from it for DefaultQuiet.
//
// It also tells every admin, the same way, when a workspace's spend rises
// past its budget's warning or its cap.
package push

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// DefaultQuiet is how long a member must have left every dashboard alone
// before a notification is sent to their devices.
const DefaultQuiet = time.Minute

// retry is how long a watcher waits to try again what failed: reading
// its run, or telling the sink.
const retry = time.Minute

var (
	// ErrInvalid marks a subscription a browser could not have produced.
	ErrInvalid = errors.New("push: invalid subscription")
	// ErrDelivery marks a message the push service did not take.
	ErrDelivery = errors.New("push: the push service did not take the notification")
)

// Store is the persistence the service reads and writes.
type Store interface {
	GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error)
	GetWorkspace(ctx context.Context, id domain.WorkspaceID) (*domain.Workspace, error)
	GetMember(ctx context.Context, id domain.MemberID) (*domain.Member, error)
	ListMembers(ctx context.Context) ([]*domain.Member, error)
	RunQuestions(ctx context.Context, runs []domain.RunID, defaultedSince time.Time) ([]*store.Question, error)
	WithdrawnQuestions(ctx context.Context, run domain.RunID, since time.Time) (int, error)
	GetCarryRequest(ctx context.Context, id string) (*store.CarryRequest, error)
	NewestCarryStart(ctx context.Context, run domain.RunID, since time.Time) (*store.CarryRequest, error)
	SetCarryRequestPushes(ctx context.Context, id string, pushes int, first time.Time) error
	ListPublishRefusals(ctx context.Context, run domain.RunID) ([]domain.PublishRefusal, error)
	CheckoutRefusal(ctx context.Context, run domain.RunID) (store.CheckoutRefusal, bool, error)
	TellCheckoutRefusal(ctx context.Context, run, key domain.RunID, since, at time.Time) error
	KeptSubsessions(ctx context.Context, parent domain.RunID) ([]domain.PublishRefusal, error)
	TellKeptCheckouts(ctx context.Context, kept []domain.PublishRefusal, at time.Time) error
	UntoldCheckouts(ctx context.Context) ([]domain.RunID, error)
	store.PushStore
}

// Runs is what the scheduler knows about a live run that its row does not.
type Runs interface {
	// InputState is the run's open requests and whether its needs are
	// held back, read together.
	InputState(run domain.RunID) ([]domain.RunInputRequest, bool)
}

// Control is who controls a run, for whom its questions wait.
type Control interface {
	Status(run string) (control.Snapshot, bool)
}

// Config wires the service. Store, Bus, Runs, Budgets and KeyPath are
// required. Without Control, a run's questions wait on its owner.
type Config struct {
	Store   Store
	Bus     events.Bus
	Runs    Runs
	Control Control
	Budgets Budgets
	// KeyPath is the server's VAPID key file, created on first use.
	KeyPath string
	// Client replaces the public-addresses-only client, for tests.
	Client *http.Client
	// Quiet overrides DefaultQuiet.
	Quiet time.Duration
	// Recovered closes once the scheduler has reconciled the runs a restart
	// found; digests wait for it, since a session not yet recovered reads
	// as needing nothing. Nil starts them at once.
	Recovered <-chan struct{}
	// Now replaces time.Now when the quiet period, levels, digests and
	// bursts read it, for tests. The waits stay on real timers, which
	// re-read Now when they fire, so a clock that jumps does not wake a
	// waiting notice early.
	Now func() time.Time
	// Holds has a question's or a request's push wait while the member's
	// Assistant may answer it. Nil holds none.
	Holds Holds
}

// Need is a need as a Sink hears of it: Key identifies it, Body is the
// notification's line, Member is who it waits on, and Answer is the id of
// the request it waits on, empty for the run's status.
type Need struct {
	Key, Body, Answer string
	Member            domain.MemberID
}

// Sink is a second place a member hears of a run's needs, such as Slack.
// Need is called when a need is announced, after the member's devices;
// Clear whenever the run is read needing nothing. Either is called again
// after retry while it fails and the run stays as it was. Notice is a
// member's news of a workspace, after their devices, called again after
// retry while it fails with other than Final and the news still stands;
// ErrNoRecipient for a member it cannot reach.
type Sink interface {
	Need(ctx context.Context, run *domain.Run, n Need) error
	// Clear leaves shown a need whose key starts with stays, unless empty.
	Clear(ctx context.Context, run domain.RunID, stays string) error
	Notice(ctx context.Context, member domain.MemberID, n Notice) error
}

// Final wraps a Sink error that trying again cannot cure, such as a Slack
// link that no longer works: a retried notice gives up on it, and Inform
// reports it.
type Final struct{ Err error }

func (f Final) Error() string { return f.Err.Error() }
func (f Final) Unwrap() error { return f.Err }

// ErrNoRecipient is a Sink's Notice for a member it has no way to reach,
// such as one with no Slack link: nothing was sent, and nothing failed.
var ErrNoRecipient = errors.New("push: the member is not reachable this way")

type noSink struct{}

func (noSink) Need(context.Context, *domain.Run, Need) error         { return nil }
func (noSink) Clear(context.Context, domain.RunID, string) error     { return nil }
func (noSink) Notice(context.Context, domain.MemberID, Notice) error { return ErrNoRecipient }

// Service announces needs and manages subscriptions.
type Service struct {
	store   Store
	bus     events.Bus
	runs    Runs
	control Control
	budgets Budgets
	key     *vapidKey
	client  *http.Client
	quiet   time.Duration
	now     func() time.Time
	sink    Sink
	sources map[string]DigestSource
	cards   Cards
	holds   Holds
	// recovered is Config.Recovered.
	recovered <-chan struct{}
	// started is when Start ran. A run standing in a need it entered before
	// then was announced, if at all, by the server before this one.
	started time.Time

	wg    sync.WaitGroup
	stop  context.CancelFunc
	carry carryWatch

	mu  sync.Mutex
	sub events.Subscription
	// loop is the context the watchers run in, set by Start.
	loop   context.Context
	closed bool
	active map[domain.MemberID]time.Time
	// watched holds, for every run with a watcher, the signal that has it
	// read the run again.
	watched map[domain.RunID]chan struct{}
	// refused holds the watched runs last read as a subsession refused at
	// launch: only their finish-opened event has them read again.
	refused map[domain.RunID]bool
	// notices holds, for every admin with a workspace's budget notice
	// to send, what hands its watcher the state to announce.
	notices map[budgetKey]chan budgetDue
	bursts  map[domain.MemberID][]*burst
	// cardPushes has a lock of its own: reading cards and pushing them
	// must not hold mu.
	cardPushes cardPushes
	// digestRetry and digestAttempts hold, for a member whose digest no
	// device took, when to try again and how often it was tried.
	digestRetry    map[domain.MemberID]time.Time
	digestAttempts map[domain.MemberID]int
}

type notification struct {
	Title     string `json:"title"`
	Body      string `json:"body"`
	Run       string `json:"run,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	// Clear replaces the run's notification quietly: its need ended.
	Clear bool `json:"clear,omitempty"`
	// Notice marks news, which a clear leaves shown: an assistant's, a
	// digest or a burst's summary.
	Notice bool `json:"notice,omitempty"`
	// Quiet replaces a notification without alerting again.
	Quiet bool `json:"quiet,omitempty"`
	// Card is the assistant card a notification asks to decide, which the
	// device approves or declines with its own sign-in.
	Card string `json:"card,omitempty"`
	// Answer is the carry request a notification answers from the device,
	// with that device's own sign-in.
	Answer *Answer `json:"answer,omitempty"`
}

// Answer is a carry request of Run and the labels of its two answers,
// allow-once and deny-once.
type Answer struct {
	Run     string `json:"run"`
	Request string `json:"request"`
	Allow   string `json:"allow"`
	Deny    string `json:"deny"`
}

// clearedBody is what a device shows in place of a need that ended, and
// clearedFinishedBody in place of a finished session's notice.
const (
	clearedBody         = "No longer needs you"
	clearedFinishedBody = "No longer awaiting review"
)

// New loads the server's VAPID key, creating it on first use; call Start to
// begin consuming events.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Bus == nil || cfg.Runs == nil || cfg.Budgets == nil || cfg.KeyPath == "" {
		return nil, errors.New("push: Store, Bus, Runs, Budgets and KeyPath are required")
	}
	key, err := loadOrCreateKey(cfg.KeyPath)
	if err != nil {
		return nil, err
	}
	if cfg.Client == nil {
		cfg.Client = newClient()
	}
	if cfg.Quiet <= 0 {
		cfg.Quiet = DefaultQuiet
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{
		store:   cfg.Store,
		bus:     cfg.Bus,
		runs:    cfg.Runs,
		control: cfg.Control,
		budgets: cfg.Budgets,
		key:     key,
		client:  cfg.Client,
		quiet:   cfg.Quiet,
		now:     cfg.Now,
		holds:   cfg.Holds,

		recovered: cfg.Recovered,
		sink:      noSink{},
		sources:   map[string]DigestSource{},
		active:    map[domain.MemberID]time.Time{},
		watched:   map[domain.RunID]chan struct{}{},
		refused:   map[domain.RunID]bool{},
		notices:   map[budgetKey]chan budgetDue{},
		bursts:    map[domain.MemberID][]*burst{},

		cardPushes: cardPushes{cards: map[domain.MemberID]map[string]announced{}, held: map[domain.MemberID]bool{}, members: map[domain.MemberID]*sync.Mutex{}},

		digestRetry:    map[domain.MemberID]time.Time{},
		digestAttempts: map[domain.MemberID]int{},
	}, nil
}

// UseSink announces every need to sink too. Call it before Start.
func (s *Service) UseSink(sink Sink) { s.sink = sink }

// Start subscribes to the events that can change a run's need, and to
// workspace budgets; a pause, a resume and a handoff are timeline entries.
// ctx bounds only the setup; the service runs until Close.
func (s *Service) Start(ctx context.Context) error {
	sub, err := s.bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{
		events.TypeRunStatus, events.TypeRunInput, events.TypeRunOutcomeSeen, events.TypeRunFinishOpened,
		events.TypeRunReview, events.TypeRunMode, events.TypeTimeline, events.TypeRunDeleted,
		events.TypeRunArchived, events.TypeBudget, events.TypeAssistantCards, events.TypeRunQuestion, events.TypeRunController,
		events.TypeRunDiff, events.TypeRunChildren,
	}}})
	if err != nil {
		return fmt.Errorf("push: subscribe: %w", err)
	}
	loopCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.mu.Lock()
	s.sub, s.stop, s.started, s.loop = sub, cancel, time.Now(), loopCtx
	s.mu.Unlock()
	restored := s.restoreCards(ctx)
	s.wg.Go(func() { s.consume(loopCtx, sub) })
	s.wg.Go(func() { s.digests(loopCtx) })
	if s.holds != nil {
		s.wg.Go(func() { s.recheckOwed(loopCtx) })
	}
	s.wg.Go(func() { s.untold(loopCtx) })
	s.wg.Go(func() {
		for _, member := range restored {
			s.cardsChanged(loopCtx, member)
		}
	})
	return nil
}

// Close stops consuming, abandons sends in flight and waits for them.
// Idempotent.
func (s *Service) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	sub, stop := s.sub, s.stop
	s.mu.Unlock()
	if stop != nil {
		stop()
	}
	if sub != nil {
		_ = sub.Close()
	}
	s.wg.Wait()
	return nil
}

// A dropped event costs at most one announcement, so a slow consumer is not
// replayed: an old need would be announced late.
func (s *Service) consume(ctx context.Context, sub events.Subscription) {
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-sub.Events():
			if !ok {
				return
			}
			switch p := e.Payload.(type) {
			case events.BudgetPayload:
				s.budget(ctx, e, p)
			case events.AssistantCardsPayload:
				s.wg.Go(func() { s.cardsChanged(ctx, p.MemberID) })
			case events.RunDiffPayload:
				// Only a refusal can start a need; any other diff can end only
				// one a watcher already follows.
				if p.NotCurrent != nil && p.NotCurrent.Refused {
					s.changed(ctx, e.RunID)
				} else {
					s.signal(e.RunID)
				}
			case events.RunFinishOpenedPayload:
				s.opened(e.RunID)
			default:
				s.changed(ctx, e.RunID)
			}
		}
	}
}

// changed has the run read again, by its watcher or by a new one.
func (s *Service) changed(ctx context.Context, id domain.RunID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	signal, watching := s.watched[id]
	if !watching {
		signal = make(chan struct{}, 1)
		s.watched[id] = signal
		s.wg.Go(func() { s.watch(ctx, id, signal) })
		return
	}
	select {
	case signal <- struct{}{}:
	default:
	}
}

// signal has the run's watcher, if it has one, read it again.
func (s *Service) signal(id domain.RunID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case s.watched[id] <- struct{}{}:
	default:
	}
}

// watch follows one run from the event that brought it up until it needs
// nothing. Every notification for a run replaces the last one on a device,
// so this goroutine alone decides and sends them, one device at a turn: none
// overtakes another, and each is decided from the run as it stands when it
// is sent.
func (s *Service) watch(ctx context.Context, id domain.RunID, signal chan struct{}) {
	announced := map[string]bool{}
	// offered is every need a device was sent, as {need, endpoint}, so one
	// that was interrupted goes on with the devices still without it. Each
	// maps to the member whose device may show it, empty when the push
	// service surely did not take it, so only such a device is cleared.
	offered := map[[2]string]domain.MemberID{}
	// shown is the need the sink last took, so one announced before and
	// back after another is shown again.
	var shown string
	// pushNow is every need whose push no longer waits on a hold.
	pushNow := map[string]bool{}
	// stamped is every need this watcher recorded told, as it set out to
	// hand it on.
	stamped := map[string]bool{}
	// inFlight is the need recorded told last, until it is handed on.
	var inFlight string
	// settled is whether devices and the sink show nothing of the run but
	// its stamped need: no other need was read since it was stamped or
	// what showed in its place was cleared.
	settled := false
	for {
		run, needs, inputs, held, err := s.readInputs(ctx, id)
		var n *need
		var holding time.Duration
		if err == nil {
			s.carrySeen(ctx, id, inputs)
			// What the server keeps of an ended subsession is its parent's
			// need, and no longer once it is resumed or detached.
			switch {
			case run == nil || run.ParentRunID == "":
			case run.OutcomeHeld() && run.Status.Terminal():
				s.changed(ctx, run.ParentRunID)
			default:
				s.signal(run.ParentRunID)
			}
			n, holding = s.pick(ctx, run, needs, announced, pushNow)
			s.markRefused(id, run, n)
		}
		if n != nil && n.stamp == nil {
			settled = false
		}
		// One recorded told and not handed on to every device yet can become
		// another of its kind, as a session's kept checkouts become its
		// subsessions' too: that one is handed on in its place, to the devices
		// not sent the first.
		if n != nil && n.told && !stamped[n.key] && inFlight != "" && needClass(inFlight) == needClass(n.key) {
			moved := map[[2]string]domain.MemberID{}
			for device, member := range offered {
				if device[0] == inFlight {
					moved[[2]string{n.key, device[1]}] = member
					delete(offered, device)
				}
			}
			maps.Copy(offered, moved)
			clear(stamped)
			stamped[n.key], inFlight = true, n.key
		}
		// A need the store keeps was told when it says so; pick judges any
		// other one entered before this server started.
		if n != nil && !stamped[n.key] && n.told {
			announced[n.key] = true
		}
		// A stamped need is shown once: for what was shown in its place
		// since, the run needs nothing, while what shows a need of its kind
		// stays and a handoff of it under way goes on.
		var stays string
		if n != nil && n.stamp != nil && (announced[n.key] || stamped[n.key] || n.quietUntil.After(s.now())) {
			stays = needClass(n.key)
		}
		var wake <-chan time.Time
		switch {
		case err != nil:
			slog.Warn("push: read session; trying again later", "run", id, "in", retry, "error", err)
			wake = time.After(retry)
		case n == nil && holding > 0:
			wake = time.After(holding)
		case n == nil || stays != "" && !settled:
			// Devices and the sink are cleared independently, each tried
			// again while it fails.
			devicesErr := s.withdraw(ctx, run, id, offered, "", stays)
			if devicesErr != nil {
				slog.Warn("push: a device was not told a need ended; trying again later", "run", id, "in", retry, "error", devicesErr)
			}
			// A summary is updated only once this need's own clear went
			// out, so a clear retried later never lands over it.
			if devicesErr == nil {
				s.unjoin(ctx, string(id), "")
			}
			if err = s.sinkClear(ctx, run, id, inputs, held, stays); err != nil {
				slog.Warn("push: the sink did not clear a need; trying again later", "run", id, "in", retry, "error", err)
			}
			if devicesErr != nil || err != nil {
				wake = time.After(retry)
			} else if n != nil {
				settled = true
			} else if s.unwatch(id, signal) {
				return
			}
			for key := range announced {
				if n == nil || key != n.key {
					delete(announced, key)
				}
			}
			if n == nil {
				clear(stamped)
				inFlight = ""
			}
			// A device still to be told keeps its entry for the next try.
			for device, member := range offered {
				if member == "" {
					delete(offered, device)
				}
			}
			shown = ""
		}
		if n != nil {
			// A handed-off run's need is its new owner's alone. A former
			// owner whose devices were told so hears of it again if it
			// comes back to them.
			moved := false
			for _, member := range offered {
				moved = moved || member != "" && member != n.member
			}
			if err = s.withdraw(ctx, run, id, offered, n.member, ""); err != nil {
				slog.Warn("push: a former owner's device was not told a need moved; trying again later", "run", id, "in", retry, "error", err)
				wake = time.After(retry)
			}
			for key := range announced {
				if former, _, _ := strings.Cut(key, "|"); former != string(n.member) {
					delete(announced, key)
					// The former owner's summary no longer shows the
					// run's need; other members' watches keep theirs.
					s.unjoin(ctx, string(id), domain.MemberID(former))
				}
			}
			// Clearing can take a while: announce what the run needs then.
			if moved && err == nil {
				continue
			}
		}
		if n != nil && !announced[n.key] && !stamped[n.key] && n.quietUntil.After(s.now()) {
			wake = time.After(n.quietUntil.Sub(s.now()))
		} else if n != nil && (!announced[n.key] || shown != "" && shown != n.key && n.stamp == nil) {
			wait := s.freeAt(n.member).Sub(s.now())
			if wait <= 0 && !announced[n.key] {
				wait = s.holdFor(ctx, run, n, pushNow)
			}
			if wait > 0 {
				wake = time.After(wait)
			} else if !announced[n.key] && n.stamp != nil && !stamped[n.key] {
				// Recorded before it is sent: a server that stops between
				// the two misses this push rather than sending it twice.
				if err = n.stamp(ctx, s.now()); err != nil {
					slog.Warn("push: record a need told; trying again later", "run", id, "in", retry, "error", err)
					wake = time.After(retry)
				} else {
					// At most one refusal push an hour for a session,
					// on every device.
					clear(stamped)
					stamped[n.key], settled, inFlight = true, true, n.key
					continue
				}
			} else if !announced[n.key] && s.offer(ctx, run, n, offered) {
				continue
			} else if err = s.sink.Need(ctx, run, Need{Key: n.key, Body: n.body, Answer: n.answer, Member: n.member}); err != nil {
				slog.Warn("push: the sink did not take a need; trying again later", "run", id, "in", retry, "error", err)
				wake = time.After(retry)
			} else {
				if !announced[n.key] {
					s.pushed(ctx, run, n)
				}
				announced[n.key], shown, inFlight = true, n.key, ""
			}
		}
		if wake == nil && holding > 0 {
			wake = time.After(holding)
		}
		select {
		case <-ctx.Done():
			return
		case <-signal:
		case <-wake:
		}
	}
}

// pick is the first of needs whose push does not wait on its hold or its
// due time, and how long until the soonest of those waits before it ends:
// a need that waits is passed over, so each need is pushed on its own. A
// need announced, or one its member's dashboard still holds back, does
// not wait on its hold.
func (s *Service) pick(ctx context.Context, run *domain.Run, needs []*need, announced, pushNow map[string]bool) (*need, time.Duration) {
	var holding time.Duration
	for _, n := range needs {
		// A need whose hold a restart released is still owed its push.
		if began := cmp.Or(n.began, n.since); n.stamp == nil && !announced[n.key] && !began.IsZero() && began.Before(s.startedAt()) && !s.owed(ctx, run, n) {
			announced[n.key] = true
		}
		if announced[n.key] {
			return n, holding
		}
		if wait := n.due.Sub(s.now()); wait > 0 {
			if holding == 0 || wait < holding {
				holding = wait
			}
			continue
		}
		if s.freeAt(n.member).After(s.now()) {
			return n, holding
		}
		wait := s.holdFor(ctx, run, n, pushNow)
		if wait <= 0 {
			return n, holding
		}
		if holding == 0 || wait < holding {
			holding = wait
		}
	}
	return nil, holding
}

// withdraw sends every device that took a need of the run, except those of
// keep and those that took only needs whose key starts with stays, a quiet
// replacement under the run's tag and topic, so a need that ended stops
// reading as one, or is never shown if it was still queued. It forgets,
// but for needs whose key starts with stays, each device it cleared or
// that is no longer subscribed, and returns what kept the others for
// another try. run is nil when it was deleted.
func (s *Service) withdraw(ctx context.Context, run *domain.Run, id domain.RunID, offered map[[2]string]domain.MemberID, keep domain.MemberID, stays string) error {
	devices := map[domain.MemberID]map[string]bool{}
	body := clearedFinishedBody
	for device, member := range offered {
		if member == "" || member == keep || stays != "" && strings.HasPrefix(device[0], stays) {
			continue
		}
		if !strings.HasPrefix(device[0], string(member)+"|finished:") {
			body = clearedBody
		}
		if devices[member] == nil {
			devices[member] = map[string]bool{}
		}
		devices[member][device[1]] = true
	}
	if len(devices) == 0 {
		return nil
	}
	message := notification{Body: body, Run: string(id), Clear: true}
	if run != nil {
		message.Title = RunTitle(run)
	}
	payload, err := json.Marshal(message)
	if err != nil {
		return fmt.Errorf("push: encode a cleared notification: %w", err)
	}
	forget := func(member domain.MemberID, endpoint string) {
		for device, took := range offered {
			if took == member && device[1] == endpoint && (stays == "" || !strings.HasPrefix(device[0], stays)) {
				delete(offered, device)
			}
		}
	}
	var errs []error
	for member, endpoints := range devices {
		subs, err := s.store.ListPushSubscriptions(ctx, member)
		if err != nil {
			errs = append(errs, fmt.Errorf("push: list the subscriptions of %s to clear a notification: %w", member, err))
			continue
		}
		subscribed := map[string]*store.PushSubscription{}
		for _, sub := range subs {
			subscribed[sub.Endpoint] = sub
		}
		for endpoint := range endpoints {
			sub := subscribed[endpoint]
			if sub == nil {
				forget(member, endpoint)
				continue
			}
			if err := s.send(ctx, sub, payload, topicOf(string(id)), urgencyNormal); err != nil && !errors.Is(err, errGone) {
				errs = append(errs, fmt.Errorf("push: clear a notification on a device of %s: %w", member, err))
				continue
			}
			forget(member, endpoint)
		}
	}
	return errors.Join(errs...)
}

func (s *Service) markRefused(id domain.RunID, run *domain.Run, n *need) {
	refused := false
	if run != nil && n != nil {
		_, refused = refusedChild(run)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if refused {
		s.refused[id] = true
	} else {
		delete(s.refused, id)
	}
}

func (s *Service) startedAt() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.started
}

// opened has a run read again when it was last read as a refused
// subsession, whose need ends once it is opened.
func (s *Service) opened(id domain.RunID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.refused[id] {
		return
	}
	select {
	case s.watched[id] <- struct{}{}:
	default:
	}
}

// unwatch ends a run's watcher unless an event is waiting for it.
func (s *Service) unwatch(id domain.RunID, signal chan struct{}) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(signal) > 0 {
		return false
	}
	delete(s.watched, id)
	delete(s.refused, id)
	return true
}

// offer sends n to the next device of its member that has not had it, and
// reports whether there was one. Before the first device it routes n by
// the member's level: queued for their digest, or joined to their last
// push as its summary, n has no device to offer it to.
func (s *Service) offer(ctx context.Context, run *domain.Run, n *need, offered map[[2]string]domain.MemberID) bool {
	started := false
	for device := range offered {
		started = started || device[0] == n.key
	}
	if !started && s.routed(ctx, run, n) {
		return false
	}
	m := message{notification: notification{Title: RunTitle(run), Body: n.body, Run: string(run.ID)}, URL: n.url}
	if n.stamp != nil {
		m.Since = n.since.UnixMilli()
	}
	payload, err := json.Marshal(m)
	if err != nil {
		slog.Warn("push: encode notification", "run", run.ID, "error", err)
		return false
	}
	subs, err := s.store.ListPushSubscriptions(ctx, n.member)
	if err != nil {
		slog.Warn("push: list subscriptions", "member", n.member, "error", err)
		return false
	}
	for _, sub := range subs {
		device := [2]string{n.key, sub.Endpoint}
		if _, sent := offered[device]; sent {
			continue
		}
		offered[device] = n.member
		if err := s.send(ctx, sub, payload, topicOf(string(run.ID)), n.urgency); err != nil {
			slog.Warn("push: notification not delivered", "member", n.member, "error", err)
			if !errors.As(err, new(unsure)) {
				offered[device] = ""
			}
		}
		return true
	}
	return false
}

// routed queues n for its member's digest, or sends it as the summary of
// their last push, and reports whether it did either. One it could not
// queue is pushed at once.
func (s *Service) routed(ctx context.Context, run *domain.Run, n *need) bool {
	kind := needKind(run, n)
	if kind != KindNeed {
		// The run stopped asking: a question it had in a summary goes.
		s.unjoin(ctx, string(run.ID), "")
	}
	prefs, err := s.store.GetNotifyPrefs(ctx, n.member)
	if err != nil {
		slog.Warn("push: read notification settings; pushing at once", "member", n.member, "error", err)
		prefs.Level = protocol.NotifyAll
	}
	// Routed as of when the need began and as of now, the later of the
	// two: one that began in quiet hours stays theirs though the
	// member's dashboard held it past their end, and one held into them
	// waits for them to end.
	now := s.now()
	route := RouteOf(prefs, kind, now)
	if !n.since.IsZero() && n.since.Before(now) {
		route = max(route, RouteOf(prefs, kind, n.since))
	}
	if n.digest && route == RouteNow {
		route = RouteDigest
	}
	if route != RouteNow {
		if err = s.queueNeed(ctx, run, n, kind, route == RouteOvernight); err == nil {
			return true
		}
		slog.Warn("push: queue a notification for the digest; pushing at once", "run", run.ID, "error", err)
	}
	sum, err := s.join(n.member, string(run.ID), string(run.ID), topicOf(string(run.ID)), RunTitle(run), lineBody(n), kind == KindNeed, false)
	if err != nil || sum == nil {
		return false
	}
	if results, err := s.deliverPayload(ctx, n.member, sum.payload, sum.topic, sum.urgency, nil); failed(results, err) {
		slog.Warn("push: summary not delivered", "member", n.member, "error", errors.Join(err, deviceErrors(results)))
	}
	return true
}

// read is the run as it stands and what it needs, if anything, in the
// dashboard's order: its own requests, then its status. The need is keyed to the member it waits on: a run handed to
// another member is theirs to hear about. held is whether the same read
// found the run's needs held.
func (s *Service) read(ctx context.Context, id domain.RunID) (*domain.Run, *need, bool, error) {
	run, needs, _, held, err := s.readInputs(ctx, id)
	if len(needs) == 0 {
		return run, nil, held, err
	}
	return run, needs[0], held, err
}

// readInputs is each need read reads, in its order, with the run's open
// requests it read them from.
func (s *Service) readInputs(ctx context.Context, id domain.RunID) (*domain.Run, []*need, []domain.RunInputRequest, bool, error) {
	run, err := s.store.GetRun(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, nil, false, err
	}
	var needs []*need
	var held bool
	var inputs []domain.RunInputRequest
	for {
		inputs, held = s.runs.InputState(id)
		// The requests belong with the row only if nothing the need is
		// read from changed between a row read before them and one after.
		before := needFactsOf(run)
		if run, err = s.store.GetRun(ctx, id); err != nil {
			return nil, nil, nil, false, fmt.Errorf("read session %s: %w", id, err)
		}
		if needFactsOf(run) == before {
			needs = needsOf(run, inputs, held)
			break
		}
	}
	// A session refused a start it can only make carried is announced to
	// its member by the request to start it when that request waits on
	// them, which is raised after the refusal is written: its status waits
	// startAskSettle for that request, and is not pushed once its owner
	// kept the held start stopped.
	if len(needs) == 1 && strings.HasPrefix(needs[0].key, "status:") && domain.CarriedRefusal(run.Reason) {
		quiet, werr := s.startWaits(ctx, run, inputs)
		if werr == nil && !quiet {
			quiet, werr = s.keptStopped(ctx, run)
		}
		if werr != nil {
			return nil, nil, nil, false, werr
		}
		if quiet {
			needs = nil
		} else if run.StatusChangedAt != nil {
			needs[0].due = run.StatusChangedAt.Add(startAskSettle)
		}
	}
	// A question follows the agent's own requests and the run's status,
	// and comes before a finished run's notice.
	if !held {
		if needs, err = s.asked(ctx, run, needs); err != nil {
			return nil, nil, nil, false, err
		}
	}
	var first *need
	if len(needs) > 0 {
		first = needs[0]
	}
	checkout, err := s.checkoutNeed(ctx, run, first, held)
	if err != nil {
		return nil, nil, nil, false, err
	}
	switch {
	case checkout == first:
	case first == nil:
		needs = []*need{checkout}
	default:
		needs[0] = checkout
	}
	if len(needs) == 0 {
		return run, nil, inputs, held, nil
	}
	reaches := map[domain.MemberID]bool{}
	kept := make([]*need, 0, len(needs))
	for _, n := range needs {
		if n.member == "" {
			n.member = run.MemberID
		}
		n.key = string(n.member) + "|" + n.key
		reached, ok := reaches[n.member]
		if !ok {
			if reached, err = s.reachesRun(ctx, n.member, run); err != nil {
				return run, nil, inputs, false, err
			}
			reaches[n.member] = reached
		}
		if reached {
			kept = append(kept, n)
		}
	}
	return run, kept, inputs, false, nil
}

// needFacts is every field of a run's row that read and needOf depend on.
// status_seq covers its status, activity, reason, review and outcome; a
// handoff, a mode switch, a detach and an added repository move none of it.
type needFacts struct {
	statusSeq  int64
	member     domain.MemberID
	mode       domain.LaunchMode
	acp        bool
	parent     domain.RunID
	detached   bool
	workspaces string
}

func needFactsOf(run *domain.Run) needFacts {
	var workspaces strings.Builder
	for _, ws := range append([]domain.WorkspaceID{run.WorkspaceID}, run.ExtraWorkspaces()...) {
		workspaces.WriteString(string(ws) + "\x00")
	}
	return needFacts{run.StatusSeq, run.MemberID, run.Mode, run.ACP, run.ParentRunID, run.Detached, workspaces.String()}
}

// reachesRun reports whether member still reaches every workspace of run:
// a need it raised is no longer theirs to hear once they lost one.
func (s *Service) reachesRun(ctx context.Context, member domain.MemberID, run *domain.Run) (bool, error) {
	m, err := s.store.GetMember(ctx, member)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	actor := permissions.ActorOf(m)
	for _, ws := range append([]domain.WorkspaceID{run.WorkspaceID}, run.ExtraWorkspaces()...) {
		if !actor.Reaches(ws) {
			return false, nil
		}
	}
	return true, nil
}

func topicOf(id string) string {
	digest := sha256.Sum256([]byte(id))
	return b64.EncodeToString(digest[:])[:32]
}

// Notify sends an assistant notice to member's devices; only an urgent one
// wakes them. A notice with no current check is news, which a later clear of
// the run's need leaves shown; one with a check is a need, which it replaces.
func (s *Service) Notify(ctx context.Context, member domain.MemberID, title, body string, run domain.RunID, urgent bool, flush <-chan struct{}, current func(context.Context) bool) error {
	for flushed := false; !flushed; {
		wait := s.freeAt(member).Sub(s.now())
		if wait <= 0 {
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("push: wait for %s to leave the dashboard: %w", member, ctx.Err())
		case <-flush:
			flushed = true
		case <-time.After(wait):
		}
	}
	if current != nil && !current(ctx) {
		return nil
	}
	payload, err := json.Marshal(notification{Title: clip(title, fallbackTitleRunes), Body: clip(body, maxBodyRunes), Run: string(run), Notice: current == nil})
	if err != nil {
		return fmt.Errorf("push: encode notification: %w", err)
	}
	subs, err := s.store.ListPushSubscriptions(ctx, member)
	if err != nil {
		return fmt.Errorf("push: list subscriptions: %w", err)
	}
	urgency := urgencyNormal
	if urgent {
		urgency = urgencyHigh
	}
	var errs []error
	for _, sub := range subs {
		errs = append(errs, s.send(ctx, sub, payload, topicOf(string(run)), urgency))
	}
	return errors.Join(errs...)
}

// freeAt is when member will have been away from every dashboard for the
// quiet period.
func (s *Service) freeAt(member domain.MemberID) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active[member].Add(s.quiet)
}

func (s *Service) send(ctx context.Context, sub *store.PushSubscription, payload []byte, topic, urgency string) error {
	to, err := parseTarget(sub.Endpoint, sub.P256DH, sub.Auth)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	err = s.key.send(ctx, s.client, to, payload, topic, urgency)
	if errors.Is(err, errGone) {
		if derr := s.store.DeletePushSubscription(ctx, sub.MemberID, sub.Endpoint); derr != nil && !errors.Is(derr, store.ErrNotFound) {
			return errors.Join(fmt.Errorf("%w: %w", ErrDelivery, err), derr)
		}
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDelivery, err)
	}
	return nil
}

// PublicKey is the key a browser subscribes with, as unpadded base64url.
func (s *Service) PublicKey() string { return s.key.public }

// Subscribed reports whether member has a subscription with endpoint.
func (s *Service) Subscribed(ctx context.Context, member domain.MemberID, endpoint string) (bool, error) {
	sub, err := s.find(ctx, member, endpoint)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return sub != nil, err
}

// Subscribe stores a browser's subscription for member.
func (s *Service) Subscribe(ctx context.Context, member domain.MemberID, endpoint, p256dh, auth string) error {
	if _, err := parseTarget(endpoint, p256dh, auth); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	err := s.store.PutPushSubscription(ctx, &store.PushSubscription{
		Endpoint: endpoint, MemberID: member, P256DH: p256dh, Auth: auth,
	})
	if errors.Is(err, store.ErrLimit) {
		return fmt.Errorf("push: %d devices already receive your notifications; turn one off first: %w", store.MaxPushSubscriptions, err)
	}
	return err
}

// Unsubscribe removes member's subscription with endpoint.
func (s *Service) Unsubscribe(ctx context.Context, member domain.MemberID, endpoint string) error {
	return s.store.DeletePushSubscription(ctx, member, endpoint)
}

// Test sends a notification to one of member's devices now, and returns
// what the push service said when it did not take it.
func (s *Service) Test(ctx context.Context, member domain.MemberID, endpoint string) error {
	sub, err := s.find(ctx, member, endpoint)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(notification{Title: "Cloudfield", Body: "Notifications work on this device."})
	if err != nil {
		return err
	}
	return s.send(ctx, sub, payload, "", urgencyHigh)
}

// Active records that member is using a dashboard now.
func (s *Service) Active(member domain.MemberID) {
	s.mu.Lock()
	s.active[member] = s.now()
	s.mu.Unlock()
}

func (s *Service) find(ctx context.Context, member domain.MemberID, endpoint string) (*store.PushSubscription, error) {
	subs, err := s.store.ListPushSubscriptions(ctx, member)
	if err != nil {
		return nil, err
	}
	for _, sub := range subs {
		if sub.Endpoint == endpoint {
			return sub, nil
		}
	}
	return nil, fmt.Errorf("push: this device is not subscribed: %w", store.ErrNotFound)
}
