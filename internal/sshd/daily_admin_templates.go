package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/pmezard/go-difflib/difflib"
	"github.com/robfig/cron/v3"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/templates"
)

func init() {
	registerMethod(protocol.MethodDailyAdminCard, (*Server).dailyAdminCard)
}

// Wording a template and schedule card shows.
const (
	launchesAlone     = "This schedule starts a session on its own at each time below. You will not be asked again."
	runsAsSaved       = "Each run uses the template as it is saved at that run."
	deletedWithIt     = "Deleting the template deletes its schedule with it. Sessions already running go on."
	noteDeletedForAll = "This note is deleted for everyone in %s. This cannot be undone."
)

// adminCard is what a template, schedule or note card is made from, read
// as the member: the workspace, their role in it and its templates and
// schedules.
type adminCard struct {
	member    domain.MemberID
	workspace domain.WorkspaceID
	name      string
	role      string
	templates []*store.Template
	schedules []templates.ScheduleInfo
}

func (s *Server) dailyAdminCard(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeLaunchParams[protocol.DailyAdminCardParams](raw)
	if perr != nil {
		return nil, perr
	}
	switch p.Method {
	case protocol.MethodTemplateSave:
		return adminCardOf(s, ctx, member, p, permissions.WorkspaceAdmin, func(p protocol.TemplateSaveParams) string { return p.WorkspaceID }, s.templateSaveCard)
	case protocol.MethodTemplateDelete:
		return adminCardOf(s, ctx, member, p, permissions.WorkspaceAdmin, func(p protocol.TemplateDeleteParams) string { return p.WorkspaceID }, s.templateDeleteCard)
	case protocol.MethodScheduleSave:
		return adminCardOf(s, ctx, member, p, permissions.Launch, func(p protocol.ScheduleSaveParams) string { return p.WorkspaceID }, s.scheduleSaveCard)
	case protocol.MethodScheduleDelete:
		return adminCardOf(s, ctx, member, p, permissions.Launch, func(p protocol.ScheduleDeleteParams) string { return p.WorkspaceID }, s.scheduleDeleteCard)
	case protocol.MethodMemoryRm:
		return adminCardOf(s, ctx, member, p, permissions.Push, func(p protocol.MemoryRmParams) string { return p.WorkspaceID }, s.noteRemoveCard)
	}
	return nil, invalidParams(fmt.Sprintf("%s: no card for %q", protocol.MethodDailyAdminCard, p.Method))
}

// adminCardOf decodes the call's params as its handler does, refusing an
// unknown field, checks the member holds capability in its workspace and
// writes its card, with the member's role among its facts.
func adminCardOf[P any](s *Server, ctx context.Context, member domain.MemberID, call protocol.DailyAdminCardParams, capability permissions.Capability,
	workspaceOf func(P) string, write func(context.Context, *adminCard, P) (protocol.DailyCard, *protocol.Error)) (any, *protocol.Error) {
	p, perr := decodeLaunchParams[P](call.Params)
	if perr != nil {
		return nil, perr
	}
	workspace, perr := s.templateWorkspace(ctx, workspaceOf(p))
	if perr != nil {
		return nil, perr
	}
	if perr = s.requireIn(ctx, member, capability, workspace, call.Method); perr != nil {
		return nil, perr
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return nil, rpcError(err)
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, workspace)
	if err != nil {
		return nil, rpcError(err)
	}
	role, _ := actor.RoleIn(workspace)
	a := &adminCard{member: member, workspace: workspace, name: ws.Name, role: string(role)}
	if call.Method != protocol.MethodMemoryRm {
		svc, perr := s.templates()
		if perr != nil {
			return nil, perr
		}
		if a.templates, err = svc.List(ctx, workspace); err != nil {
			return nil, rpcError(err)
		}
		if a.schedules, err = svc.Schedules(ctx, workspace); err != nil {
			return nil, rpcError(err)
		}
	}
	card, perr := write(ctx, a, p)
	if perr != nil {
		return nil, perr
	}
	card.Target = protocol.DailyTarget{Kind: protocol.DailyTargetWorkspace, ID: string(workspace), Label: a.name}
	card.Facts = append(card.Facts, protocol.DailyFact{Name: "role", Label: "Your role in the workspace", Value: a.role})
	return card, nil
}

func (a *adminCard) template(name string) *store.Template {
	i := slices.IndexFunc(a.templates, func(t *store.Template) bool { return t.Name == name })
	if i < 0 {
		return nil
	}
	return a.templates[i]
}

func (a *adminCard) schedule(name string) *store.Schedule {
	i := slices.IndexFunc(a.schedules, func(sc templates.ScheduleInfo) bool { return sc.Schedule.Template == name })
	if i < 0 {
		return nil
	}
	return a.schedules[i].Schedule
}

func (s *Server) adminMemberName(ctx context.Context, viewer, id domain.MemberID) string {
	if id == viewer {
		return "you"
	}
	m, err := s.cfg.Store.GetMember(ctx, id)
	if err != nil {
		return string(id)
	}
	return cmp.Or(m.DisplayName, string(id))
}

// scheduleLine names a template's schedule and the member it runs as.
func (s *Server) scheduleLine(ctx context.Context, a *adminCard, sc *store.Schedule) protocol.DailyLine {
	if sc == nil {
		return protocol.DailyLine{Label: "Schedules", Value: "none"}
	}
	return protocol.DailyLine{Label: "Schedules", Value: fmt.Sprintf("%s, runs as %s", sc.Cron, s.adminMemberName(ctx, a.member, sc.MemberID))}
}

// changers names the members who may change workspace's templates: its
// admins.
func (s *Server) changers(ctx context.Context, a *adminCard) (string, *protocol.Error) {
	members, err := s.cfg.Store.ListMembers(ctx)
	if err != nil {
		return "", rpcError(err)
	}
	var names []string
	for _, m := range members {
		actor, err := resolveActor(ctx, s.cfg.Store, m.ID)
		if err != nil || permissions.Check(permissions.WorkspaceAdmin, actor, permissions.Target{Workspace: a.workspace}) != nil {
			continue
		}
		names = append(names, s.adminMemberName(ctx, a.member, m.ID))
	}
	return strings.Join(names, ", "), nil
}

func agentOf(harness, mode, model, effort string) string {
	return fmt.Sprintf("%s · %s · model %s · effort %s", harness, cmp.Or(mode, "headless"), cmp.Or(model, "default"), cmp.Or(effort, "default"))
}

func templateFacts(t *store.Template, sc *store.Schedule) []protocol.DailyFact {
	version, schedule := "none", "none"
	if t != nil {
		version = templates.Version(t)
	}
	if sc != nil {
		schedule = fmt.Sprintf("%s as %s", sc.Cron, sc.MemberID)
	}
	return []protocol.DailyFact{{Name: "template_version", Label: "Template version", Value: version}, {Name: "schedule", Label: "Schedule", Value: schedule}}
}

func (s *Server) templateSaveCard(ctx context.Context, a *adminCard, p protocol.TemplateSaveParams) (protocol.DailyCard, *protocol.Error) {
	if p.Name == "" || p.Task == "" || p.Harness == "" {
		return protocol.DailyCard{}, invalidParams("name, task and harness are required")
	}
	t, sc := a.template(p.Name), a.schedule(p.Name)
	card := protocol.DailyCard{Title: "Save template " + p.Name, Confirm: "Save template"}
	old := ""
	if t == nil {
		card.Lines = append(card.Lines, protocol.DailyLine{Label: "Template", Value: "new"})
	} else {
		old = t.Task
		card.Lines = append(card.Lines, protocol.DailyLine{Label: "Template", Value: "replaces version " + templates.Version(t)})
		if before := agentOf(t.Harness, string(t.Mode), t.Model, t.Effort); before != agentOf(p.Harness, p.Mode, p.Model, p.Effort) {
			card.Lines = append(card.Lines, protocol.DailyLine{Label: "Agent before", Value: before})
		}
	}
	card.Lines = append(card.Lines, protocol.DailyLine{Label: "Agent", Value: agentOf(p.Harness, p.Mode, p.Model, p.Effort)})
	if len(p.Params) > 0 {
		params, _ := json.Marshal(p.Params)
		card.Lines = append(card.Lines, protocol.DailyLine{Label: "Parameter defaults", Value: string(params)})
	}
	if p.BudgetUSD > 0 {
		card.Lines = append(card.Lines, protocol.DailyLine{Label: "Budget hint", Value: fmt.Sprintf("$%.2f a run", p.BudgetUSD)})
	}
	card.Lines = append(card.Lines, s.scheduleLine(ctx, a, sc))
	if sc != nil {
		card.Lines = append(card.Lines, protocol.DailyLine{Label: "Next runs", Value: runsAsSaved + " The schedule above runs the task as saved here."})
	}
	diff, err := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{A: diffLines(old), B: diffLines(p.Task), FromFile: "task", ToFile: "task", Context: 3})
	if err != nil {
		return card, &protocol.Error{Code: protocol.CodeInternal, Message: "diff the task: " + err.Error()}
	}
	card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyDiff, Label: "Task", Text: diff}
	if diff == "" {
		card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Task, unchanged", Text: p.Task}
	}
	card.Facts = templateFacts(t, sc)
	return card, nil
}

func (s *Server) templateDeleteCard(ctx context.Context, a *adminCard, p protocol.TemplateDeleteParams) (protocol.DailyCard, *protocol.Error) {
	t, sc := a.template(p.Name), a.schedule(p.Name)
	if t == nil {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("Template %s no longer exists.", p.Name)}
	}
	card := protocol.DailyCard{Title: "Delete template " + p.Name, Lines: []protocol.DailyLine{
		{Label: "Agent", Value: agentOf(t.Harness, string(t.Mode), t.Model, t.Effort)},
		s.scheduleLine(ctx, a, sc),
	}, Confirm: "Delete template", Lost: deletedWithIt, Body: &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Task", Text: t.Task}}
	card.Facts = templateFacts(t, sc)
	return card, nil
}

func (s *Server) scheduleSaveCard(ctx context.Context, a *adminCard, p protocol.ScheduleSaveParams) (protocol.DailyCard, *protocol.Error) {
	if p.Template == "" || p.Cron == "" {
		return protocol.DailyCard{}, invalidParams("template and cron are required")
	}
	t, sc := a.template(p.Template), a.schedule(p.Template)
	if t == nil {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("Template %s no longer exists.", p.Template)}
	}
	if perr := s.mayChangeSchedule(ctx, a, sc); perr != nil {
		return protocol.DailyCard{}, perr
	}
	rule, err := cron.ParseStandard(p.Cron)
	if err != nil {
		return protocol.DailyCard{}, invalidParams(fmt.Sprintf("cron %q: %s", p.Cron, err))
	}
	next := rule.Next(time.Now())
	if next.IsZero() {
		return protocol.DailyCard{}, invalidParams(fmt.Sprintf("cron %q never occurs", p.Cron))
	}
	changers, perr := s.changers(ctx, a)
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	card := protocol.DailyCard{Title: "Run a template on a schedule", Confirm: "Save schedule", Warning: launchesAlone, Lines: []protocol.DailyLine{
		{Label: "When", Value: fmt.Sprintf("%s; next %s", p.Cron, next.UTC().Format("2006-01-02 15:04 UTC"))},
		{Label: "Template", Value: p.Template},
		{Label: "Runs as", Value: fmt.Sprintf("you, on your %s login the server picks at each run", t.Harness)},
		{Label: "Agent", Value: agentOf(t.Harness, string(t.Mode), t.Model, t.Effort)},
		{Label: "Each run", Value: fmt.Sprintf("%s Who may change it: %s.", runsAsSaved, changers)},
		{Label: "Template version now", Value: templates.Version(t)},
	}, Body: &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Task", Text: t.Task}}
	if sc != nil {
		card.Lines = append(card.Lines, protocol.DailyLine{Label: "Replaces", Value: fmt.Sprintf("%s (set by %s)", sc.Cron, s.adminMemberName(ctx, a.member, sc.MemberID))})
	}
	card.Facts = templateFacts(t, sc)
	return card, nil
}

func (s *Server) scheduleDeleteCard(ctx context.Context, a *adminCard, p protocol.ScheduleDeleteParams) (protocol.DailyCard, *protocol.Error) {
	sc := a.schedule(p.Template)
	if sc == nil {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("Template %s has no schedule.", p.Template)}
	}
	if perr := s.mayChangeSchedule(ctx, a, sc); perr != nil {
		return protocol.DailyCard{}, perr
	}
	card := protocol.DailyCard{Title: "Stop schedule for " + p.Template, Confirm: "Stop schedule", Lines: []protocol.DailyLine{
		{Label: "When", Value: sc.Cron},
		{Label: "Runs as", Value: s.adminMemberName(ctx, a.member, sc.MemberID)},
		{Label: "Template", Value: p.Template + " stays"},
	}}
	card.Facts = templateFacts(a.template(p.Template), sc)
	return card, nil
}

// mayChangeSchedule refuses a member who neither made sc nor administers
// its workspace, as the handler does.
func (s *Server) mayChangeSchedule(ctx context.Context, a *adminCard, sc *store.Schedule) *protocol.Error {
	if sc == nil || sc.MemberID == a.member {
		return nil
	}
	admin, perr := s.scheduleAdmin(ctx, a.member, a.workspace)
	if perr != nil {
		return perr
	}
	if !admin {
		return &protocol.Error{Code: protocol.CodeDenied, Message: "Only the schedule's creator or a workspace admin may change it."}
	}
	return nil
}

// noteRemoveCard shows the one note a memory.rm removes, whole.
func (s *Server) noteRemoveCard(ctx context.Context, a *adminCard, p protocol.MemoryRmParams) (protocol.DailyCard, *protocol.Error) {
	if p.ID == "" || p.RunID != "" {
		return protocol.DailyCard{}, invalidParams("the Assistant removes one team note by id; remove a session's notes in Memory")
	}
	svc, perr := s.memory(protocol.MethodMemoryRm)
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	shown, err := svc.Show(ctx, a.member, protocol.MemoryShowParams{WorkspaceID: string(a.workspace), ID: p.ID})
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	n := shown.Item
	text := n.Title + "\n\n" + n.Body
	return protocol.DailyCard{Title: "Remove 1 team note", Confirm: "Remove note", Lost: fmt.Sprintf(noteDeletedForAll, a.name), Lines: []protocol.DailyLine{
		{Label: "Note", Value: fmt.Sprintf("%s, %s, by %s", n.ID, n.Kind, cmp.Or(n.AuthorName, n.AuthorID))},
	}, Body: &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Note", Text: text},
		Facts: []protocol.DailyFact{{Name: "note", Label: "Note text (SHA-256)", Value: sha256Hex([]byte(text))}}}, nil
}
