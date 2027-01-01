package templates

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const (
	defaultHourlyLimit = 5
	maxHourlyLimit     = 60
	// maxSecretBytes bounds a tool's signing secret.
	maxSecretBytes = 256
	// maxStarting is how long a request waits for a session a stopped
	// server left starting, as long as any start waits.
	maxStarting = 24 * time.Hour
)

var errNeverStarted = errors.New("the server stopped while its session was starting, and the session never did")

// TriggerSave is what a member sets of a trigger.
type TriggerSave struct {
	Workspace domain.WorkspaceID
	Template  string
	Provider  string
	// HourlyLimit bounds the sessions started in an hour; 0 keeps the
	// trigger's, or defaultHourlyLimit for a new one.
	HourlyLimit int
	// Secret is the signing secret of a tool that signs; empty keeps the
	// one saved.
	Secret string
	// NewKey replaces the key of a tool that does not sign.
	NewKey bool
	Member domain.MemberID
	// ReplaceAny lets the save take over another member's trigger, whose
	// key or secret stops working.
	ReplaceAny bool
}

// TriggerInfo is a stored trigger, what its tool is called and whether the
// tool signs with a secret of its own.
type TriggerInfo struct {
	*store.Trigger
	Label string
	Signs bool
	// HasKey is false until a tool that signs had its secret saved, and
	// the trigger refuses every request until then.
	HasKey bool
}

// SaveTrigger creates or changes the trigger of a template and tool. The
// key it returns is the one the server made, set only when it made one.
func (s *Service) SaveTrigger(ctx context.Context, p TriggerSave) (*TriggerInfo, string, error) {
	tool, ok := providers[p.Provider]
	switch {
	case !ok:
		return nil, "", fmt.Errorf("%w: tool %q is not one of %s", ErrInvalidDefinition, p.Provider, strings.Join(slices.Sorted(maps.Keys(providers)), ", "))
	case p.HourlyLimit < 0 || p.HourlyLimit > maxHourlyLimit:
		return nil, "", fmt.Errorf("%w: the hourly limit must be 1 to %d", ErrInvalidDefinition, maxHourlyLimit)
	case tool.signature == nil && p.Secret != "":
		return nil, "", fmt.Errorf("%w: %s sends the key Cloudfield makes, not a secret of its own", ErrInvalidDefinition, tool.label)
	case tool.signature != nil && p.NewKey:
		return nil, "", fmt.Errorf("%w: %s makes its own signing secret; save that one", ErrInvalidDefinition, tool.label)
	case len(p.Secret) > maxSecretBytes:
		return nil, "", fmt.Errorf("%w: the secret is longer than %d bytes", ErrInvalidDefinition, maxSecretBytes)
	}
	t, err := s.store.GetTemplate(ctx, p.Workspace, p.Template)
	if err != nil {
		return nil, "", fmt.Errorf("templates: trigger %s: %w", p.Template, err)
	}
	if _, err = Unattended(t); err != nil {
		return nil, "", err
	}
	s.triggerMu.Lock()
	defer s.triggerMu.Unlock()
	saved, err := s.store.ListTriggers(ctx, p.Workspace)
	if err != nil {
		return nil, "", err
	}
	keys, err := s.keys.Get(p.Workspace)
	if err != nil {
		return nil, "", err
	}
	limit := cmp.Or(p.HourlyLimit, defaultHourlyLimit)
	if i := slices.IndexFunc(saved, func(g *store.Trigger) bool { return g.TemplateID == t.ID && g.Provider == p.Provider }); i >= 0 {
		old := saved[i]
		limit = cmp.Or(p.HourlyLimit, old.HourlyLimit)
		if old.MemberID != p.Member && p.ReplaceAny {
			// The member before knows the key, and its sessions are p.Member's
			// from here on. It goes first: a save that then fails leaves the
			// address refusing requests.
			delete(keys, old.ID)
			if err = s.keys.Put(p.Workspace, keys); err != nil {
				return nil, "", err
			}
		}
	}
	g := &store.Trigger{TemplateID: t.ID, Provider: p.Provider, MemberID: p.Member, HourlyLimit: limit}
	if err = s.store.SaveTrigger(ctx, g, p.ReplaceAny); err != nil {
		return nil, "", fmt.Errorf("templates: trigger %s: %w", p.Template, err)
	}
	g.WorkspaceID, g.Template = t.WorkspaceID, t.Name
	made := ""
	switch {
	case tool.signature != nil && p.Secret != "":
		keys[g.ID] = strings.TrimSpace(p.Secret)
	case tool.signature == nil && (p.NewKey || keys[g.ID] == ""):
		made = rand.Text()
		keys[g.ID] = made
	default:
		return s.triggerInfo(g, keys), "", nil
	}
	// Nobody knows yet that the tool has the new one.
	if err = s.store.MarkTriggerRequest(ctx, g.ID, nil); err != nil {
		return nil, "", err
	}
	g.LastRequestAt = nil
	if err = s.keys.Put(p.Workspace, keys); err != nil {
		return nil, "", err
	}
	return s.triggerInfo(g, keys), made, nil
}

func (s *Service) triggerInfo(g *store.Trigger, keys map[string]string) *TriggerInfo {
	tool := providers[g.Provider]
	return &TriggerInfo{Trigger: g, Label: tool.label, Signs: tool.signature != nil, HasKey: keys[g.ID] != ""}
}

// Triggers returns a workspace's triggers by template.
func (s *Service) Triggers(ctx context.Context, workspace domain.WorkspaceID) ([]*TriggerInfo, error) {
	list, err := s.store.ListTriggers(ctx, workspace)
	if err != nil {
		return nil, err
	}
	keys, err := s.keys.Get(workspace)
	if err != nil {
		return nil, err
	}
	out := make([]*TriggerInfo, 0, len(list))
	for _, g := range list {
		out = append(out, s.triggerInfo(g, keys))
	}
	return out, nil
}

// DeleteTrigger removes a trigger and its key; its address answers 404
// from then on. A non-empty owner removes only one owner created.
func (s *Service) DeleteTrigger(ctx context.Context, workspace domain.WorkspaceID, id string, owner domain.MemberID) error {
	s.triggerMu.Lock()
	defer s.triggerMu.Unlock()
	if err := s.store.DeleteTrigger(ctx, workspace, id, owner); err != nil {
		return fmt.Errorf("templates: delete trigger %s: %w", id, err)
	}
	return s.dropKeysLocked(ctx, workspace)
}

// dropKeysLocked removes the keys of triggers the workspace no longer has.
func (s *Service) dropKeysLocked(ctx context.Context, workspace domain.WorkspaceID) error {
	list, err := s.store.ListTriggers(ctx, workspace)
	if err != nil {
		return err
	}
	keys, err := s.keys.Get(workspace)
	if err != nil {
		return err
	}
	before := len(keys)
	maps.DeleteFunc(keys, func(id, _ string) bool {
		return !slices.ContainsFunc(list, func(g *store.Trigger) bool { return g.ID == id })
	})
	if len(keys) == before {
		return nil
	}
	return s.keys.Put(workspace, keys)
}

// TriggerRequests returns the newest requests a template's triggers took.
func (s *Service) TriggerRequests(ctx context.Context, workspace domain.WorkspaceID, template string, limit int) ([]*store.TriggerRequest, error) {
	return s.store.ListTriggerRequests(ctx, workspace, template, limit)
}

// triggerLoop starts the sessions queued requests ask for, one at a time:
// at once when one arrives, and every interval for those that wait.
func (s *Service) triggerLoop(ctx context.Context) {
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.queued:
		}
		if err := s.startQueued(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("templates: start requested sessions", "error", err)
		}
	}
}

// startQueued tries each queued request once.
func (s *Service) startQueued(ctx context.Context) error {
	tried := map[string]bool{}
	for ctx.Err() == nil {
		s.triggerMu.Lock()
		list, err := s.store.QueuedTriggerRequests(ctx)
		i := slices.IndexFunc(list, func(r *store.TriggerRequest) bool { return !tried[r.ID] })
		if err != nil || i < 0 {
			s.triggerMu.Unlock()
			return err
		}
		r := list[i]
		tried[r.ID], s.starting = true, r.ID
		s.triggerMu.Unlock()

		if err = s.startOne(ctx, r); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// startOne launches r's session and records how that ended. An error of
// its own, such as a database that does not answer, leaves r queued: its
// tool was told that Cloudfield has it.
func (s *Service) startOne(ctx context.Context, r *store.TriggerRequest) error {
	g, t, launched, err := s.startable(ctx, r)
	if errors.Is(err, errNeverStarted) {
		return s.settle(ctx, g, r, err)
	}
	if err != nil || g == nil {
		s.triggerMu.Lock()
		s.starting = ""
		s.triggerMu.Unlock()
		return err
	}
	var startErr error
	if !launched {
		startErr = s.start(ctx, g, t, r)
	}
	return s.settle(ctx, g, r, startErr)
}

// startable reads what r's start needs: its trigger, nil when there is
// nothing to start now, the template, and whether r's session started
// already. A server that stopped during the launch leaves that session: one
// that is still starting is left to do so, and one that ended before its
// agent started is replaced, since nobody works on the problem.
func (s *Service) startable(ctx context.Context, r *store.TriggerRequest) (*store.Trigger, *store.Template, bool, error) {
	g, err := s.store.GetTrigger(ctx, r.TriggerID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	t, err := s.store.GetTemplate(ctx, g.WorkspaceID, g.Template)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	run, err := s.store.GetRun(ctx, r.RunID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return g, t, false, nil
	case err != nil:
		return nil, nil, false, err
	case run.StartedAt != nil:
		return g, t, true, nil
	case !run.Status.Terminal() && s.now().Sub(r.CreatedAt) > maxStarting:
		return g, nil, false, errNeverStarted
	case !run.Status.Terminal():
		return nil, nil, false, nil
	}
	if r.RunID, err = store.NewRunID(); err != nil {
		return nil, nil, false, err
	}
	return g, t, false, s.store.ReserveTriggerRun(ctx, r.ID, r.RunID)
}

// start launches t for r. The trigger's member is checked against their
// current role first, as for a schedule's fire.
func (s *Service) start(ctx context.Context, g *store.Trigger, t *store.Template, r *store.TriggerRequest) error {
	if err := s.allowed(ctx, g.MemberID, g.WorkspaceID); err != nil {
		return err
	}
	_, err := s.launch(ctx, t, g.MemberID, nil, requestNote(providers[g.Provider].label, r.Details),
		domain.LaunchOptions{Scheduled: true, AskedAt: r.CreatedAt, ReservedRunID: r.RunID, Retry: r.Error != ""})
	return err
}

// settle records how r's start ended.
func (s *Service) settle(ctx context.Context, g *store.Trigger, r *store.TriggerRequest, startErr error) error {
	s.triggerMu.Lock()
	defer s.triggerMu.Unlock()
	s.starting = ""
	if ctx.Err() != nil {
		return ctx.Err()
	}
	state, text := store.TriggerLaunched, ""
	switch {
	case errors.Is(startErr, domain.ErrNoAwakeSession), startErr != nil && s.refused != nil && s.refused(startErr):
		state, text = store.TriggerQueued, startErr.Error()
	case startErr != nil:
		state, text = store.TriggerFailed, startErr.Error()
	}
	now, err := s.store.SettleTriggerRequest(ctx, r.ID, state, text, s.now())
	if errors.Is(err, store.ErrNotFound) {
		return nil // The trigger was deleted meanwhile, and its requests with it.
	}
	if err != nil {
		return err
	}
	label := providers[g.Provider].label
	switch state = now.State; {
	case state == store.TriggerLaunched:
		s.publish(ctx, g.WorkspaceID, r.RunID, g.MemberID, fmt.Sprintf("%s request launched template %q: %s", label, g.Template, r.Title))
		if now.Resolved {
			s.tell(ctx, r, label+" reports this problem as resolved.", false)
		}
	case state == store.TriggerQueued && r.Error == "":
		s.publish(ctx, g.WorkspaceID, "", g.MemberID, fmt.Sprintf("%s request for template %q waits to start: %s", label, g.Template, text))
	case state == store.TriggerFailed:
		slog.Warn("templates: requested session failed to start", "trigger", g.ID, "template", g.Template, "error", startErr)
		s.publish(ctx, g.WorkspaceID, "", g.MemberID, fmt.Sprintf("%s request could not launch template %q: %s", label, g.Template, text))
	}
	return nil
}

// tell leaves r's session a note, news of the problem it works on, which
// starts a turn with wake.
func (s *Service) tell(ctx context.Context, r *store.TriggerRequest, body string, wake bool) {
	if s.notify == nil {
		return
	}
	key := fmt.Sprintf("trigger:%s:%d", r.ID, s.now().UnixNano())
	if err := s.notify(ctx, r.RunID, body, key, wake); err != nil {
		slog.Warn("templates: tell a session of its request", "session", r.RunID, "error", err)
	}
}
