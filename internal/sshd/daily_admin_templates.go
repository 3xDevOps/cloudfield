package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/pmezard/go-difflib/difflib"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/templates"
)

func init() {
	registerMethod(protocol.MethodDailyAdminCard, (*Server).dailyAdminCard)
}

// Wording a template and schedule card shows.
const (
	launchesAlone     = "This schedule starts a session on its own at each time below. You will not be asked again."
	runsAsSaved       = "Each run uses the template as it is saved at that run."
	deletedWithIt     = "deleting the template deletes its schedule and web request triggers with it. Sessions already running go on."
	noteDeletedForAll = "this note is deleted for everyone in %s."
)

// adminCard is what a template, schedule or note card is made from, read
// as the member: the workspace, their role in it and its templates and
// schedules.
type adminCard struct {
	member    domain.MemberID
	actor     permissions.Actor
	params    json.RawMessage
	workspace domain.WorkspaceID
	name      string
	role      string
	templates []*store.Template
	schedules []templates.ScheduleInfo
}

func (s *Server) dailyAdminCard(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if perr := s.assistantCardRead(ctx, protocol.MethodDailyAdminCard); perr != nil {
		return nil, perr
	}
	p, perr := decodeLaunchParams[protocol.DailyAdminCardParams](raw)
	if perr != nil {
		return nil, perr
	}
	card, perr := s.adminCardNow(ctx, member, p)
	if perr != nil {
		return nil, perr
	}
	return card, nil
}

// adminCardNow writes the card of call as member reads it now.
func (s *Server) adminCardNow(ctx context.Context, member domain.MemberID, p protocol.DailyAdminCardParams) (protocol.DailyCard, *protocol.Error) {
	card, perr := s.adminCardWrite(ctx, member, p)
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	return shownAdminCard(p.Method, card)
}

func (s *Server) adminCardWrite(ctx context.Context, member domain.MemberID, p protocol.DailyAdminCardParams) (protocol.DailyCard, *protocol.Error) {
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
	if write, ok := adminCards[p.Method]; ok {
		return write(s, ctx, member, p)
	}
	return protocol.DailyCard{}, invalidParams(fmt.Sprintf("%s: no card for %q", protocol.MethodDailyAdminCard, p.Method))
}

// adminCardOf decodes the call's params as its handler does, refusing an
// unknown field, checks the member holds capability in its workspace and
// writes its card, with the member's role among its facts.
func adminCardOf[P any](s *Server, ctx context.Context, member domain.MemberID, call protocol.DailyAdminCardParams, capability permissions.Capability,
	workspaceOf func(P) string, write func(context.Context, *adminCard, P) (protocol.DailyCard, *protocol.Error)) (protocol.DailyCard, *protocol.Error) {
	p, perr := decodeLaunchParams[P](call.Params)
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	workspace, perr := s.templateWorkspace(ctx, workspaceOf(p))
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	if perr = s.requireIn(ctx, member, capability, workspace, call.Method); perr != nil {
		return protocol.DailyCard{}, perr
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, workspace)
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	role, _ := actor.RoleIn(workspace)
	a := &adminCard{member: member, actor: actor, workspace: workspace, name: ws.Name, role: string(role), params: call.Params}
	if _, other := adminCards[call.Method]; call.Method != protocol.MethodMemoryRm && !other {
		svc, terr := s.templates()
		if terr != nil {
			return protocol.DailyCard{}, terr
		}
		if a.templates, err = svc.List(ctx, workspace); err != nil {
			return protocol.DailyCard{}, rpcError(err)
		}
		if a.schedules, err = svc.Schedules(ctx, workspace); err != nil {
			return protocol.DailyCard{}, rpcError(err)
		}
	}
	card, perr := write(ctx, a, p)
	if perr != nil {
		return protocol.DailyCard{}, perr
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
	version, budget, schedule := "none", "none", "none"
	if t != nil {
		version, budget = cardDigest(templates.Digest(t)), budgetOf(t.BudgetUSD)
	}
	if sc != nil {
		schedule = fmt.Sprintf("%s as %s", sc.Cron, sc.MemberID)
	}
	return []protocol.DailyFact{{Name: "template_version", Label: "Template version", Value: version}, {Name: "template_budget", Label: "Template budget hint", Value: budget},
		{Name: "schedule", Label: "Schedule", Value: schedule}}
}

func permissionOf(t *store.Template) string {
	return string(cmp.Or(t.Permission, domain.PermissionDefault))
}

func budgetOf(usd float64) string {
	if usd <= 0 {
		return "none"
	}
	return fmt.Sprintf("$%.2f a run", usd)
}

func paramsOf(params map[string]string) string {
	if len(params) == 0 {
		return "none"
	}
	pairs := make([]string, 0, len(params))
	for _, k := range slices.Sorted(maps.Keys(params)) {
		pairs = append(pairs, k+"="+params[k])
	}
	return strings.Join(pairs, ", ")
}

func (s *Server) templateSaveCard(ctx context.Context, a *adminCard, p protocol.TemplateSaveParams) (protocol.DailyCard, *protocol.Error) {
	svc, perr := s.templates()
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	draft := &store.Template{WorkspaceID: a.workspace, Name: p.Name, Task: p.Task, Harness: p.Harness, Mode: domain.LaunchMode(p.Mode), Model: p.Model, Effort: p.Effort,
		Permission: domain.Permission(p.Permission), Params: p.Params, BudgetUSD: p.BudgetUSD}
	if p.Model != "" || p.Effort != "" {
		if err := s.cfg.Runs.ValidateLaunch(ctx, a.member, a.member, draft.Harness, cmp.Or(draft.Mode, domain.LaunchHeadless), draft.Model, draft.Effort); err != nil {
			return protocol.DailyCard{}, invalidParams(err.Error())
		}
	}
	if err := svc.Check(ctx, draft); err != nil {
		return protocol.DailyCard{}, templateError(err)
	}
	t, sc := a.template(p.Name), a.schedule(p.Name)
	card := protocol.DailyCard{Title: "Save template " + p.Name, Confirm: "Save template"}
	field := func(label, before, after string) {
		switch {
		case t != nil && before != after:
			card.Lines = append(card.Lines, protocol.DailyLine{Label: label, Value: before + " → " + after})
		case after != "none":
			card.Lines = append(card.Lines, protocol.DailyLine{Label: label, Value: after})
		}
	}
	old := &store.Template{}
	if t == nil {
		card.Lines = append(card.Lines, protocol.DailyLine{Label: "Template", Value: "new"})
	} else {
		old = t
		card.Lines = append(card.Lines, protocol.DailyLine{Label: "Template", Value: "replaces version " + cardDigest(templates.Digest(t))})
	}
	field("Agent", agentOf(old.Harness, string(old.Mode), old.Model, old.Effort), agentOf(draft.Harness, string(draft.Mode), draft.Model, draft.Effort))
	field("Permission", permissionOf(old), permissionOf(draft))
	field("Parameter defaults", paramsOf(old.Params), paramsOf(draft.Params))
	field("Budget hint", budgetOf(old.BudgetUSD), budgetOf(draft.BudgetUSD))
	card.Lines = append(card.Lines, s.scheduleLine(ctx, a, sc))
	if sc != nil {
		card.Lines = append(card.Lines, protocol.DailyLine{Label: "Next runs", Value: runsAsSaved + " The schedule above runs the task as saved here."})
	}
	triggers, perr := s.triggerLine(ctx, svc, a.workspace, p.Name)
	if perr != nil {
		return card, perr
	}
	card.Lines = append(card.Lines, triggers...)
	diff, err := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{A: diffLines(old.Task), B: diffLines(p.Task), FromFile: "task", ToFile: "task", Context: 3})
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

// triggerLine names the tools whose web requests launch a template, no
// line when there are none.
func (s *Server) triggerLine(ctx context.Context, svc TemplateService, workspace domain.WorkspaceID, template string) ([]protocol.DailyLine, *protocol.Error) {
	list, err := svc.Triggers(ctx, workspace)
	if err != nil {
		return nil, rpcError(err)
	}
	var tools []string
	for _, g := range list {
		if g.Template == template {
			tools = append(tools, g.Label)
		}
	}
	if len(tools) == 0 {
		return nil, nil
	}
	return []protocol.DailyLine{{Label: "Web requests", Value: strings.Join(tools, ", ") + " launch it"}}, nil
}

func (s *Server) templateDeleteCard(ctx context.Context, a *adminCard, p protocol.TemplateDeleteParams) (protocol.DailyCard, *protocol.Error) {
	svc, perr := s.templates()
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	t, sc := a.template(p.Name), a.schedule(p.Name)
	if t == nil {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("Template %s no longer exists.", p.Name)}
	}
	card := protocol.DailyCard{Title: "Delete template " + p.Name, Lines: []protocol.DailyLine{
		{Label: "Agent", Value: agentOf(t.Harness, string(t.Mode), t.Model, t.Effort)},
		s.scheduleLine(ctx, a, sc),
	}, Confirm: "Delete template", Lost: deletedWithIt, Body: &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Task", Text: t.Task}}
	triggers, perr := s.triggerLine(ctx, svc, a.workspace, p.Name)
	if perr != nil {
		return card, perr
	}
	card.Lines = append(card.Lines, triggers...)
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
	svc, perr := s.templates()
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	_, next, err := svc.Rule(p.Cron)
	if err != nil {
		return protocol.DailyCard{}, templateError(err)
	}
	task, err := templates.Unattended(t)
	if err != nil {
		return protocol.DailyCard{}, templateError(err)
	}
	when := fmt.Sprintf("%s; next %s", p.Cron, next.UTC().Format("2006-01-02 15:04 UTC"))
	if interval, ok := strings.CutPrefix(p.Cron, "@every "); ok {
		when = fmt.Sprintf("%s; first run %s after it is saved", p.Cron, interval)
	}
	changers, perr := s.changers(ctx, a)
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	card := protocol.DailyCard{Title: "Run a template on a schedule", Confirm: "Save schedule", Warning: launchesAlone, Lines: []protocol.DailyLine{
		{Label: "When", Value: when},
		{Label: "Template", Value: p.Template},
		{Label: "Runs as", Value: fmt.Sprintf("you, on your %s login the server picks at each run", t.Harness)},
		{Label: "Agent", Value: agentOf(t.Harness, string(t.Mode), t.Model, t.Effort)},
		{Label: "Permission", Value: permissionOf(t)},
		{Label: "Each run", Value: fmt.Sprintf("%s Who may change it: %s.", runsAsSaved, changers)},
		{Label: "Template version now", Value: cardDigest(templates.Digest(t))},
	}, Body: &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Task", Text: task}}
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
	if err = svc.MayRemove(ctx, a.member, a.workspace, p.ID); err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	n := shown.Item
	text := n.Title + "\n\n" + n.Body
	return protocol.DailyCard{Title: "Remove 1 team note", Confirm: "Remove note", Lost: fmt.Sprintf(noteDeletedForAll, a.name), Lines: []protocol.DailyLine{
		{Label: "Note", Value: fmt.Sprintf("%s, %s, by %s", n.ID, n.Kind, cmp.Or(n.AuthorName, n.AuthorID))},
	}, Body: &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Note", Text: text},
		Facts: []protocol.DailyFact{{Name: "note", Label: "Note text (SHA-256)", Value: cardDigest(sha256Hex([]byte(text)))}}}, nil
}

// asShown runs write under the authorization lock schedule.save holds. For
// member's Assistant it first reads the card again and runs write only
// while every fact the approved card showed still holds.
func (s *Server) asShown(ctx context.Context, member domain.MemberID, method string, params json.RawMessage, write func() *protocol.Error) *protocol.Error {
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	if fromAssistant(ctx) {
		if perr := s.factsHold(ctx, member, method, params); perr != nil {
			return perr
		}
	}
	return write()
}

func (s *Server) factsHold(ctx context.Context, member domain.MemberID, method string, params json.RawMessage) *protocol.Error {
	shown, perr := s.approvedCard(ctx, member, method, params)
	if perr != nil {
		return perr
	}
	now, perr := s.adminCardNow(ctx, member, protocol.DailyAdminCardParams{Method: method, Params: params})
	if perr != nil {
		return perr
	}
	return factsStill(shown.Facts, now.Facts)
}

// approvedCard is the card of member's running card behind ctx, made for
// exactly method and params, which it refuses otherwise.
func (s *Server) approvedCard(ctx context.Context, member domain.MemberID, method string, params json.RawMessage) (*protocol.DailyCard, *protocol.Error) {
	refuse := &protocol.Error{Code: protocol.CodeDenied, Message: method + ": the Assistant runs this only from a card you approve in the Cloudfield app"}
	v := grants.VoucherOf(ctx)
	if v.Card == "" {
		return nil, refuse
	}
	row, err := s.cfg.Store.AssistantCard(ctx, member, v.Card)
	if errors.Is(err, store.ErrNotFound) {
		return nil, refuse
	}
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: method + ": read the approved card " + v.Card + ": " + err.Error()}
	}
	var shown protocol.AssistantConfirmation
	if err = json.Unmarshal([]byte(row.Card), &shown); err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: method + ": decode the approved card " + v.Card + ": " + err.Error()}
	}
	if row.State != protocol.AssistantCardRunning || row.Method != method || row.Params != string(params) || shown.Daily == nil {
		return nil, refuse
	}
	return shown.Daily, nil
}

// factsStill refuses when a fact of was reads otherwise in now.
func factsStill(was, now []protocol.DailyFact) *protocol.Error {
	for _, f := range was {
		i := slices.IndexFunc(now, func(n protocol.DailyFact) bool { return n.Name == f.Name })
		if i < 0 || now[i].Value != f.Value {
			is := "gone"
			if i >= 0 {
				is = now[i].Value
			}
			return &protocol.Error{Code: protocol.CodeConflict, Message: tools.FactChangedMessage(f.Label, f.Value, is)}
		}
	}
	return nil
}
