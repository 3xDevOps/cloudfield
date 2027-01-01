package templates

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Schedules returns a workspace's schedules with the next instant each is
// due.
func (s *Service) Schedules(ctx context.Context, workspace domain.WorkspaceID) ([]ScheduleInfo, error) {
	schedules, err := s.store.ListSchedules(ctx, workspace)
	if err != nil {
		return nil, err
	}
	out := make([]ScheduleInfo, 0, len(schedules))
	for _, sc := range schedules {
		out = append(out, ScheduleInfo{Schedule: sc, Next: s.nextFire(sc.ID)})
	}
	return out, nil
}

// SaveSchedule creates or replaces the cron rule firing a template. member
// is recorded as the schedule's owner: fires are attributed to them and
// re-checked against their role, so this is not a way to launch runs as
// somebody else. Unless replaceAny, it replaces only a schedule member
// created and returns store.ErrScheduleOwner for another member's.
func (s *Service) SaveSchedule(ctx context.Context, workspace domain.WorkspaceID, template, spec string, member domain.MemberID, replaceAny bool) (*ScheduleInfo, error) {
	rule, _, err := s.Rule(spec)
	if err != nil {
		return nil, err
	}
	t, err := s.store.GetTemplate(ctx, workspace, template)
	if err != nil {
		return nil, fmt.Errorf("templates: schedule %s: %w", template, err)
	}
	if _, err = Unattended(t); err != nil {
		return nil, err
	}
	sc := &store.Schedule{TemplateID: t.ID, Cron: spec, MemberID: member}
	if err := s.store.SaveSchedule(ctx, sc, replaceAny); err != nil {
		return nil, fmt.Errorf("templates: schedule %s: %w", template, err)
	}
	sc.WorkspaceID, sc.Template = t.WorkspaceID, t.Name
	return &ScheduleInfo{Schedule: sc, Next: s.seed(sc.ID, spec, rule)}, nil
}

// Unattended is the task a schedule of t runs. A fire supplies no
// parameters, so a schedule is only honest for a template that renders
// from its defaults alone.
func Unattended(t *store.Template) (string, error) {
	task, err := Render(t.Task, t.Params, nil)
	if err != nil {
		return "", fmt.Errorf("%w: template %q cannot fire unattended: %s", ErrInvalidDefinition, t.Name, err)
	}
	return task, nil
}

// Rule parses spec as SaveSchedule does and returns the instant it would
// fire next on the scheduler's clock.
func (s *Service) Rule(spec string) (cron.Schedule, time.Time, error) {
	// robfig/cron v3.0.1 panics on a zone prefix with no space after it.
	if (strings.HasPrefix(spec, "TZ=") || strings.HasPrefix(spec, "CRON_TZ=")) && !strings.Contains(spec, " ") {
		return nil, time.Time{}, fmt.Errorf("%w: cron %q: a time-zone prefix needs a space and a rule after it, such as \"CRON_TZ=Europe/Berlin 0 9 * * *\"", ErrInvalidDefinition, spec)
	}
	rule, err := cron.ParseStandard(spec)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("%w: cron %q: %s", ErrInvalidDefinition, spec, err)
	}
	// Field-valid but calendar-impossible rules ("0 0 31 4 *") parse
	// fine and then have no next slot at all. Rejecting them here is the
	// only place a person sees the mistake.
	next := rule.Next(s.now())
	if next.IsZero() {
		return nil, time.Time{}, fmt.Errorf("%w: cron %q never occurs", ErrInvalidDefinition, spec)
	}
	return rule, next, nil
}

// DeleteSchedule removes a template's cron rule, leaving the template. A
// non-empty owner removes only a schedule owner created, and another
// member's returns store.ErrScheduleOwner.
func (s *Service) DeleteSchedule(ctx context.Context, workspace domain.WorkspaceID, template string, owner domain.MemberID) error {
	t, err := s.store.GetTemplate(ctx, workspace, template)
	if err != nil {
		return fmt.Errorf("templates: unschedule %s: %w", template, err)
	}
	if err := s.store.DeleteSchedule(ctx, t.ID, owner); err != nil {
		return fmt.Errorf("templates: unschedule %s: %w", template, err)
	}
	return nil
}

func (s *Service) loop(ctx context.Context) {
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.scan(ctx, true); err != nil && ctx.Err() == nil {
				slog.Warn("templates: cron scan", "error", err)
			}
		}
	}
}

// scan advances every schedule's timer and fires the due ones. A schedule
// the service has not seen before is only seeded: its first fire is the
// next slot from now, which is how a schedule missed while the server was
// down is skipped instead of caught up.
func (s *Service) scan(ctx context.Context, fire bool) error {
	// SaveSchedule seeds a timer after its row is committed, so a schedule
	// saved while this listing is in flight is missing from the listing and
	// present in the map. Both halves of that window are decided against
	// this snapshot: a timer absent from it was seeded during the listing
	// and must not be pruned, and a timer whose rule has moved since it was
	// taken must not be rebuilt from the listing's older row.
	s.mu.Lock()
	before := make(map[string]string, len(s.timers))
	for id, t := range s.timers {
		before[id] = t.spec
	}
	s.mu.Unlock()
	schedules, err := s.store.ListSchedules(ctx, "")
	if err != nil {
		return fmt.Errorf("templates: list schedules: %w", err)
	}
	now := s.now()
	live := make(map[string]struct{}, len(schedules))
	var due []*store.Schedule

	s.mu.Lock()
	for _, sc := range schedules {
		live[sc.ID] = struct{}{}
		t, ok := s.timers[sc.ID]
		if !ok || t.spec != sc.Cron {
			// The timer moved since the snapshot: SaveSchedule seeded
			// the newer rule and this listing's row is the stale one.
			if ok && before[sc.ID] != t.spec {
				continue
			}
			rule, perr := cron.ParseStandard(sc.Cron)
			if perr != nil {
				slog.Warn("templates: unparseable cron", "schedule", sc.ID, "cron", sc.Cron, "error", perr)
				continue
			}
			var fired time.Time
			if sc.LastFiredAt != nil {
				fired = *sc.LastFiredAt
			}
			s.timers[sc.ID] = &timer{spec: sc.Cron, rule: rule, next: following(rule, fired, now)}
			continue
		}
		// A zero next is a rule with no reachable slot; it is never due,
		// or it would be due on every scan forever.
		if t.next.IsZero() || now.Before(t.next) {
			if t.waits {
				due = append(due, sc)
			}
			continue
		}
		// One fire per due schedule per scan, and the next slot is
		// computed from now: overdue slots are dropped, not queued.
		t.next, t.waits = following(t.rule, t.next, now), false
		due = append(due, sc)
	}
	for id := range before {
		if _, ok := live[id]; !ok {
			delete(s.timers, id)
		}
	}
	s.mu.Unlock()

	if !fire {
		return nil
	}
	for _, sc := range due {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.fire(ctx, sc, now)
	}
	return nil
}

// fire launches one schedule's template. The creating member's capability
// is re-checked against their current row first: a cron fire never reaches
// the RPC boundary, so this is the only place that check can happen.
func (s *Service) fire(ctx context.Context, sc *store.Schedule, at time.Time) {
	// waited says this is another try of a fire that waits; waits, set
	// below, that it waits on.
	waits := false
	s.mu.Lock()
	tm := s.timers[sc.ID]
	waited := tm != nil && tm.waits
	opts := domain.LaunchOptions{Scheduled: true, AskedAt: at}
	if waited {
		opts.ReservedRunID, opts.AskedAt = tm.reserved, tm.asked
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.timers[sc.ID] == tm && tm != nil {
			tm.waits, tm.reserved, tm.asked = waits, opts.ReservedRunID, opts.AskedAt
		}
		s.mu.Unlock()
	}()
	if !waited {
		if err := s.store.MarkScheduleFired(ctx, sc.ID, at); err != nil {
			slog.Warn("templates: record schedule fire", "schedule", sc.ID, "error", err)
		}
		var err error
		if opts.ReservedRunID, err = store.NewRunID(); err != nil {
			slog.Warn("templates: name the session of a schedule fire", "schedule", sc.ID, "error", err)
			return
		}
	}
	t, err := s.store.GetTemplate(ctx, sc.WorkspaceID, sc.Template)
	if err != nil {
		slog.Warn("templates: schedule template unavailable", "schedule", sc.ID, "error", err)
		return
	}
	if err = s.allowed(ctx, sc.MemberID, t.WorkspaceID); err != nil {
		slog.Warn("templates: schedule skipped", "schedule", sc.ID, "template", t.Name, "error", err)
		s.publish(ctx, t.WorkspaceID, "", sc.MemberID,
			fmt.Sprintf("schedule for template %q skipped: %s", t.Name, err))
		return
	}
	launched, err := s.launch(ctx, t, sc.MemberID, nil, "", opts)
	if waits = errors.Is(err, domain.ErrNoAwakeSession); waits {
		if !waited {
			slog.Info("templates: schedule fire waits", "schedule", sc.ID, "template", t.Name, "reason", err)
			s.publish(ctx, t.WorkspaceID, "", sc.MemberID,
				fmt.Sprintf("schedule for template %q waits to start: %s", t.Name, err))
		}
		return
	}
	if err != nil {
		slog.Warn("templates: schedule fire failed", "schedule", sc.ID, "template", t.Name, "error", err)
		s.publish(ctx, t.WorkspaceID, "", sc.MemberID,
			fmt.Sprintf("schedule for template %q failed: %s", t.Name, err))
		return
	}
	source := launched.Run.BaseSource
	if source == "" {
		source = "local"
	}
	s.publish(ctx, t.WorkspaceID, launched.Run.ID, sc.MemberID,
		fmt.Sprintf("scheduled session %s from %s %s at %s (%s)",
			launched.Run.ID, source, launched.Run.BaseBranch,
			launched.Run.BaseCommit, t.Name))

}

// allowed re-reads the schedule's member and checks the launch capability
// against their current role and access in workspace.
func (s *Service) allowed(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID) error {
	m, err := s.store.GetMember(ctx, member)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("member %s is no longer a member", member)
		}
		return err
	}
	if m.Pending {
		return fmt.Errorf("member %s is pending, never admitted", member)
	}
	if err := permissions.Check(permissions.Launch, permissions.ActorOf(m), permissions.Target{Workspace: workspace}); err != nil {
		return fmt.Errorf("member %s may no longer launch sessions: %w", member, err)
	}
	return nil
}

// following is rule's first slot after now whose wall-clock time is later
// than fired's. When clocks fall back, robfig matches the repeated hour a
// second time; this keeps each wall-clock time to one launch, also across
// a restart. A rule without CRON_TZ= carries time.Local and runs in UTC,
// where nothing repeats.
func following(rule cron.Schedule, fired, now time.Time) time.Time {
	next := rule.Next(now)
	spec, ok := rule.(*cron.SpecSchedule)
	if !ok || spec.Location == time.Local {
		return next
	}
	last := fired.In(spec.Location).Format(time.DateTime)
	for !next.IsZero() && next.In(spec.Location).Format(time.DateTime) <= last {
		next = rule.Next(next)
	}
	return next
}

func (s *Service) seed(id, spec string, rule cron.Schedule) time.Time {
	next := rule.Next(s.now())
	s.mu.Lock()
	defer s.mu.Unlock()
	s.timers[id] = &timer{spec: spec, rule: rule, next: next}
	return next
}

func (s *Service) nextFire(id string) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.timers[id]; ok {
		return t.next
	}
	return time.Time{}
}
