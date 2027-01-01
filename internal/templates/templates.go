// Package templates is task templates and their cron schedules.
//
// A template is a named, parameterized run definition stored on a
// workspace:
// agent, task prompt with {{placeholders}}, launch mode, and an advisory
// budget hint. Any collaborator may launch one; only an admin may create,
// change, or delete one. Launching a template is not a second launch path
// - it renders the prompt and calls the same scheduler entry point a
// hand-launched run takes, so the resulting run is indistinguishable.
//
// A schedule fires its template unattended on a cron rule. Two properties
// matter and are deliberate:
//
//   - Missed slots are skipped, never caught up. Next fire times are
//     computed forward from the moment the service first sees a schedule,
//     so a server that was down all night wakes up with nothing owed and
//     no storm of overdue runs.
//   - Every fire re-checks the launch capability against the creating
//     member's current row. The scheduler is permission-gated only at the
//     RPC boundary, so without this a demoted or removed member would keep
//     launching runs forever through their schedule.
//   - A fire supplies no parameters, so only a template that renders from
//     its defaults alone may be scheduled, and a scheduled template may not
//     be edited into a prompt it can no longer render. Otherwise a schedule
//     reports a next fire time it can never honour.
//
// Cron-fired runs start from a base captured by the scheduler at launch time.
// The immutable provenance is stored on the run and reported in timeline
// entries, rather than pre-reading mutable workspace state here.
//
// The scheduler owns base capture and checkout pinning; this package only
// renders templates and delegates launches through that same seam.
package templates

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/linear"
	"github.com/cloudfield-ai/cloudfield/internal/secretstore"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// DefaultInterval is how often the cron loop looks for due schedules.
const DefaultInterval = 30 * time.Second

// ErrUnknownParam is returned when a launch supplies a parameter the
// template's prompt does not use.
var ErrUnknownParam = errors.New("templates: unknown parameter")

// ErrMissingParam is returned when a template's prompt has a placeholder
// with neither a default nor a supplied value.
var ErrMissingParam = errors.New("templates: missing parameter")

// ErrInvalidDefinition is returned when a template or schedule is
// malformed: a missing field, a bad name or mode, an unparseable cron
// rule.
var ErrInvalidDefinition = errors.New("templates: invalid definition")

// ErrChanged is returned when a launch expects a version of the template
// that has since been saved over.
var ErrChanged = errors.New("templates: template changed")

// Version identifies what a launch of t runs: its task, agent, mode, model,
// effort and parameter defaults. An empty effort is left out, so templates
// saved before effort existed keep their versions.
func Version(t *store.Template) string {
	return Digest(t)[:16]
}

// Digest is the whole SHA-256, in hex, of what Version identifies.
func Digest(t *store.Template) string {
	b, _ := json.Marshal(struct {
		Task, Harness, Mode, Model string
		Params                     map[string]string
		Effort                     string `json:",omitempty"`
		Permission                 string `json:",omitempty"`
	}{t.Task, t.Harness, string(t.Mode), t.Model, t.Params, t.Effort, string(t.Permission)})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Launcher is the scheduler seam: the one entry point every run comes
// through, hand-launched or fired by cron. The server supplies the same
// guarded controller its RPC handlers use, so a template launch and a
// cron fire are admitted against the workspace budget like any other run.
type Launcher interface {
	LaunchWithOptions(ctx context.Context, workspace domain.WorkspaceID, member, account domain.MemberID, task, harness string, mode domain.LaunchMode, opts domain.LaunchOptions) (*domain.Run, error)
}

// Config wires the service. Store, Bus, Runs and Keys are required.
type Config struct {
	Store store.Store
	Bus   events.Bus
	Runs  Launcher
	// Keys keeps the triggers' keys, one file per workspace.
	Keys *secretstore.Store
	// Notify leaves a session's agent a note, which starts a turn only with
	// wake; nil leaves none.
	Notify func(ctx context.Context, run domain.RunID, body, key string, wake bool) error
	// RefusedForNow reports whether a refused launch can succeed later
	// with nothing changed but the server's load; nil knows of none.
	RefusedForNow func(error) bool
	// Interval overrides DefaultInterval, the cron scan period.
	Interval time.Duration
	// Now overrides the clock; tests drive schedules through it.
	Now func() time.Time
}

// Service is template CRUD plus the cron loop. Its exported method set
// satisfies the sshd.TemplateService seam.
type Service struct {
	store    store.Store
	bus      events.Bus
	runs     Launcher
	keys     *secretstore.Store
	notify   func(ctx context.Context, run domain.RunID, body, key string, wake bool) error
	refused  func(error) bool
	interval time.Duration
	now      func() time.Time

	wg   sync.WaitGroup
	stop context.CancelFunc

	mu     sync.Mutex
	timers map[string]*timer
	closed bool

	// triggerMu orders what decides a request's fate: taking one, starting
	// its session and changing a trigger. It is not held during a launch;
	// starting names the request being launched.
	triggerMu sync.Mutex
	starting  string
	// queued wakes triggerLoop.
	queued chan struct{}
}

// timer is one schedule's parsed rule and the next instant it is due.
type timer struct {
	spec string
	rule cron.Schedule
	next time.Time
	// waits is set while the last fire was refused for want of an awake
	// session: each scan tries it again until it starts, another refusal
	// ends it or the next slot is due. reserved is the session that fire
	// starts and asked when it was due, which keep its place among the
	// starts that wait and end its wait.
	waits    bool
	reserved domain.RunID
	asked    time.Time
}

// Launched is a template launch and the run carrying its immutable base
// provenance.
type Launched struct {
	Run *domain.Run
}

// ScheduleInfo is a stored schedule plus the next instant it is due. Next
// is zero when the service has not started.
type ScheduleInfo struct {
	Schedule *store.Schedule
	Next     time.Time
}

// New builds the service; call Start to begin firing schedules.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Bus == nil || cfg.Runs == nil || cfg.Keys == nil {
		return nil, errors.New("templates: Store, Bus, Runs and Keys are required")
	}
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultInterval
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	return &Service{
		store:    cfg.Store,
		bus:      cfg.Bus,
		runs:     cfg.Runs,
		keys:     cfg.Keys,
		notify:   cfg.Notify,
		refused:  cfg.RefusedForNow,
		interval: cfg.Interval,
		now:      cfg.Now,
		timers:   make(map[string]*timer),
		queued:   make(chan struct{}, 1),
	}, nil
}

// Start seeds every stored schedule's next fire time from now - which is
// what makes downtime skip rather than accumulate - and begins the cron
// loop. ctx bounds only the setup; the loop runs until Close.
func (s *Service) Start(ctx context.Context) error {
	if err := s.scan(ctx, false); err != nil {
		return err
	}
	loopCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.stop = cancel
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.loop(loopCtx)
	}()
	s.wg.Go(func() { s.triggerLoop(loopCtx) })
	return nil
}

// Close stops the cron loop and waits for an in-flight fire to finish.
// Idempotent.
func (s *Service) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	if s.stop != nil {
		s.stop()
	}
	s.wg.Wait()
	return nil
}

// List returns a workspace's templates by name.
func (s *Service) List(ctx context.Context, workspace domain.WorkspaceID) ([]*store.Template, error) {
	return s.store.ListTemplates(ctx, workspace)
}

// Save creates or replaces a template after validating its prompt,
// parameters, and mode. An empty mode becomes headless: templates exist
// for unattended work.
func (s *Service) Save(ctx context.Context, t *store.Template) error {
	if err := s.Check(ctx, t); err != nil {
		return err
	}
	if err := s.store.SaveTemplate(ctx, t); err != nil {
		return fmt.Errorf("templates: save %s: %w", t.Name, err)
	}
	return nil
}

// settlePermission sets the tier a save of t stores. A save that names none
// keeps the saved template's: a client older than tiers names none, and
// must not widen an isolated template by editing its task. Default is
// stored empty, as templates saved before tiers have it.
func (s *Service) settlePermission(ctx context.Context, t *store.Template) error {
	if t.Permission == "" {
		saved, err := s.store.GetTemplate(ctx, t.WorkspaceID, t.Name)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("templates: read %s: %w", t.Name, err)
		}
		t.Permission = saved.Permission
		return nil
	}
	if _, err := domain.ParsePermission(string(t.Permission)); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidDefinition, err)
	}
	if t.Permission == domain.PermissionDefault {
		t.Permission = ""
	}
	return nil
}

// Check validates t as Save does, changing nothing but an empty mode and
// the permission (settlePermission).
func (s *Service) Check(ctx context.Context, t *store.Template) error {
	if t.Name == "" || t.Task == "" || t.Harness == "" {
		return fmt.Errorf("%w: name, task, and agent are required", ErrInvalidDefinition)
	}
	if err := validName(t.Name); err != nil {
		return err
	}
	if t.Mode == "" {
		t.Mode = domain.LaunchHeadless
	}
	if !t.Mode.Valid() {
		return fmt.Errorf("%w: invalid mode %q", ErrInvalidDefinition, t.Mode)
	}
	if err := domain.ValidModel(t.Model); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidDefinition, err)
	}
	if err := domain.ValidEffort(t.Effort); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidDefinition, err)
	}
	if err := s.settlePermission(ctx, t); err != nil {
		return err
	}
	if err := checkParams(t.Task, t.Params); err != nil {
		return err
	}
	if _, err := Render(t.Task, t.Params, nil); err != nil {
		alone, serr := s.launchesAlone(ctx, t.WorkspaceID, t.Name)
		if serr != nil {
			return fmt.Errorf("templates: save %s: %w", t.Name, serr)
		}
		if alone != "" {
			return fmt.Errorf("%w: template %q has %s and could no longer fire unattended: %s",
				ErrInvalidDefinition, t.Name, alone, err)
		}
	}
	if _, err := s.store.GetWorkspace(ctx, t.WorkspaceID); err != nil {
		return fmt.Errorf("templates: save %s: %w", t.Name, err)
	}
	return nil
}

// launchesAlone names what launches a template with nobody there to fill
// in its parameters, empty when nothing does.
func (s *Service) launchesAlone(ctx context.Context, workspace domain.WorkspaceID, name string) (string, error) {
	schedules, err := s.store.ListSchedules(ctx, workspace)
	if err != nil {
		return "", fmt.Errorf("list schedules: %w", err)
	}
	if slices.ContainsFunc(schedules, func(sc *store.Schedule) bool { return sc.Template == name }) {
		return "a schedule", nil
	}
	triggers, err := s.store.ListTriggers(ctx, workspace)
	if err != nil {
		return "", fmt.Errorf("list triggers: %w", err)
	}
	if slices.ContainsFunc(triggers, func(g *store.Trigger) bool { return g.Template == name }) {
		return "a web request trigger", nil
	}
	return "", nil
}

// Delete removes a template and, with it, its schedule and triggers.
func (s *Service) Delete(ctx context.Context, workspace domain.WorkspaceID, name string) error {
	s.triggerMu.Lock()
	defer s.triggerMu.Unlock()
	if err := s.store.DeleteTemplate(ctx, workspace, name); err != nil {
		return fmt.Errorf("templates: delete %s: %w", name, err)
	}
	return s.dropKeysLocked(ctx, workspace)
}

// Launch renders a template and launches it as member. Permission is the
// caller's business: this is the manually invoked path, guarded at the RPC
// boundary like any other launch.
func (s *Service) Launch(ctx context.Context, workspace domain.WorkspaceID, name string, member domain.MemberID, params map[string]string, version string,
	opts domain.LaunchOptions) (*Launched, error) {
	t, err := s.store.GetTemplate(ctx, workspace, name)
	if err != nil {
		return nil, fmt.Errorf("templates: launch %s: %w", name, err)
	}
	if current := Version(t); version != "" && version != current {
		return nil, fmt.Errorf("%w: %s was saved again and is now version %s, not %s", ErrChanged, name, current, version)
	}
	return s.launch(ctx, t, member, params, "", opts)
}

// launch renders t and launches it. note, when set, follows the task as a
// paragraph of its own: nothing in it is read as part of the template.
func (s *Service) launch(ctx context.Context, t *store.Template, member domain.MemberID, params map[string]string, note string, opts domain.LaunchOptions) (*Launched, error) {
	task, err := Render(t.Task, t.Params, params)
	if err != nil {
		return nil, fmt.Errorf("templates: launch %s: %w", t.Name, err)
	}
	opts.Model, opts.Effort, opts.Permission, opts.LinearIssueURL = t.Model, t.Effort, t.Permission, linear.FindIssueURL(task)
	if note != "" {
		task += "\n\n" + note
	}
	run, err := s.runs.LaunchWithOptions(ctx, t.WorkspaceID, member, member, task, t.Harness, t.Mode, opts)
	if err != nil {
		return nil, fmt.Errorf("templates: launch %s: %w", t.Name, err)
	}
	return &Launched{Run: run}, nil
}

func (s *Service) publish(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, actor domain.MemberID, message string) {
	if _, err := s.bus.Publish(ctx, events.Event{
		WorkspaceID: workspace,
		RunID:       run,
		ActorID:     actor,
		Payload:     events.TimelinePayload{Kind: events.TimelineNote, Message: message},
	}); err != nil {
		slog.Warn("templates: publish timeline entry", "workspace", workspace, "error", err)
	}
}
