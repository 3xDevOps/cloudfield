package sshd

import (
	"context"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/templates"
)

// TemplateService is the seam for task templates and cron schedules.
// Satisfied by *templates.Service.
type TemplateService interface {
	// List returns a workspace's templates by name.
	List(ctx context.Context, workspace domain.WorkspaceID) ([]*store.Template, error)
	// Save creates or replaces a template, validating its prompt,
	// parameters, and mode, and stamping the stored identity into t.
	Save(ctx context.Context, t *store.Template) error
	// Check validates a template as Save does, saving nothing.
	Check(ctx context.Context, t *store.Template) error
	// Delete removes a template and its schedule.
	Delete(ctx context.Context, workspace domain.WorkspaceID, name string) error
	// Launch renders a template and launches it as member through the
	// same scheduler path a hand-launched run takes; params override the
	// template's defaults. created is domain.LaunchOptions.Created.
	Launch(ctx context.Context, workspace domain.WorkspaceID, name string, member domain.MemberID, params map[string]string, version string,
		created func(domain.RunID)) (*templates.Launched, error)
	// Schedules returns a workspace's cron rules with their next fire time.
	Schedules(ctx context.Context, workspace domain.WorkspaceID) ([]templates.ScheduleInfo, error)
	// SaveSchedule creates or replaces a template's cron rule, recording
	// member as the identity every fire is attributed to and re-checked
	// against. Unless replaceAny, it replaces only member's own rule.
	SaveSchedule(ctx context.Context, workspace domain.WorkspaceID, template, spec string, member domain.MemberID, replaceAny bool) (*templates.ScheduleInfo, error)
	// DeleteSchedule removes a template's cron rule; a non-empty owner
	// removes only owner's.
	DeleteSchedule(ctx context.Context, workspace domain.WorkspaceID, template string, owner domain.MemberID) error
	// Rule parses a cron rule as SaveSchedule does and returns its next
	// fire on the scheduler's clock.
	Rule(spec string) (cron.Schedule, time.Time, error)
}
