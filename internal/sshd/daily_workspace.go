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
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/egress"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/mirror"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// adminCardWriter writes the card of call as member reads it now.
type adminCardWriter func(s *Server, ctx context.Context, member domain.MemberID, call protocol.DailyAdminCardParams) (protocol.DailyCard, *protocol.Error)

// adminCards are the writers of the cards daily.admin.card reads beyond
// templates, schedules and notes, by method.
var adminCards = map[string]adminCardWriter{}

func init() {
	ws := func(p protocol.WorkspaceMirrorParams) string { return p.WorkspaceID }
	adminCards[protocol.MethodWorkspaceSettings] = workspaceCard(permissions.WorkspaceAdmin, func(p protocol.WorkspaceSettingsParams) string { return p.WorkspaceID }, (*Server).settingsCard)
	adminCards[protocol.MethodWorkspaceOrigin] = workspaceCard(permissions.Push, func(p protocol.WorkspaceOriginParams) string { return p.WorkspaceID }, (*Server).originCard)
	adminCards[protocol.MethodWorkspaceEnvironmentSet] = workspaceCard(permissions.WorkspaceAdmin, func(p protocol.WorkspaceEnvironmentSetParams) string { return p.WorkspaceID }, (*Server).environmentCard)
	adminCards[protocol.MethodWorkspaceDelete] = workspaceCard(permissions.WorkspaceAdmin, func(p protocol.WorkspaceDeleteParams) string { return p.WorkspaceID }, (*Server).deleteCard)
	adminCards[protocol.MethodWorkspaceAccessRevoke] = workspaceCard(permissions.WorkspaceAdmin, func(p protocol.WorkspaceAccessRevokeParams) string { return p.WorkspaceID }, (*Server).accessRevokeCard)
	adminCards[protocol.MethodWorkspaceMirrorWarm] = workspaceCard(permissions.Launch, ws, mirrorCard("Warm %s's mirror", "Warm"))
	adminCards[protocol.MethodWorkspaceMirrorRefresh] = workspaceCard(permissions.WorkspaceAdmin, ws, mirrorCard("Refresh %s's mirror", "Refresh"))
	adminCards[protocol.MethodWorkspaceMirrorDisable] = workspaceCard(permissions.WorkspaceAdmin, ws, mirrorCard("Turn off %s's mirror", "Turn off"))
	adminCards[protocol.MethodWorkspaceMirrorAdopt] = workspaceCard(permissions.WorkspaceAdmin, func(p protocol.WorkspaceMirrorAdoptParams) string { return p.WorkspaceID }, (*Server).mirrorAdoptCard)
	adminCards[protocol.MethodWorkspaceMirrorConfigure] = workspaceCard(permissions.WorkspaceAdmin, func(p protocol.WorkspaceMirrorConfigureParams) string { return p.WorkspaceID }, (*Server).mirrorConfigureCard)
	adminCards[protocol.MethodWorkspaceAdd] = (*Server).workspaceAddCard
	adminCards[protocol.MethodWorkspaceImport] = (*Server).workspaceImportCard
	adminCards[protocol.MethodChildSettings] = (*Server).childSettingsCard
}

// Wording a workspace card shows.
const (
	steerOthersRefused = "steer_others is changed only by you, in the workspace's settings."
	setupRefused       = "The setup script is changed only by you, in the workspace's environment settings."
	secretRefused      = "Only you set a secret, in the workspace's environment settings."
	secretNameRefused  = "%s holds a secret; only you change or remove it."
	signInRefused      = "The Assistant does not set variables that choose a provider, an endpoint or a key. Set %s yourself in the workspace's environment settings."
	publicOnly         = "auth %s: a GitHub or deploy-key source is set up only by you, by hand; the Assistant sets up public sources."
	pushesHere         = "Sessions push here from their next push."
	deleteOverCard     = "A delete card lists every session it deletes, and the %d sessions of %s do not fit on one. Delete %s from its page in the dashboard."
	deleteHidden       = "%s in a workspace you cannot see, and a delete card lists every session it deletes. Delete %s from its page in the dashboard."
	deleteLost         = "this deletes the workspace, its %d sessions, the work Cloudfield kept for them, its files, history and server repository. Members, their environments and the external repository stay."
	accessLost         = "%s loses access to %s. Their sessions there must be ended first."
	accessKept         = "%s keeps access to %s as a super admin; this removes only their grant."
	secretShown        = "%s: the card would show text shaped like a secret, so the Assistant cannot make this change. Make it yourself."
	credentialRefused  = "%s may hold a credential, which no card shows; only you change it, by hand."
)

// shownAdminCard is card as the member is shown it: its lines and facts
// arrays, and refused when any text it shows or pins is shaped like a
// secret.
func shownAdminCard(method string, card protocol.DailyCard) (protocol.DailyCard, *protocol.Error) {
	if card.Lines == nil {
		card.Lines = []protocol.DailyLine{}
	}
	if card.Facts == nil {
		card.Facts = []protocol.DailyFact{}
	}
	shown := card
	for _, f := range card.Facts {
		shown.Lines = append(slices.Clone(shown.Lines), protocol.DailyLine{Label: f.Label, Value: f.Value})
	}
	if screenedCard(method, &shown) != nil {
		return protocol.DailyCard{}, denied(fmt.Sprintf(secretShown, method))
	}
	return card, nil
}

// mayHoldCredential reports whether a git URL may carry a credential: a
// user other than git, a password, a query or a fragment.
func mayHoldCredential(raw string) bool {
	if strings.ContainsAny(raw, "?#") {
		return true
	}
	user, _, found := strings.Cut(raw, "@")
	if !found {
		return false
	}
	if _, after, ok := strings.Cut(user, "://"); ok {
		user = after
	}
	return user != "git"
}

func workspaceCard[P any](capability permissions.Capability, workspaceOf func(P) string, write func(*Server, context.Context, *adminCard, P) (protocol.DailyCard, *protocol.Error)) adminCardWriter {
	return func(s *Server, ctx context.Context, member domain.MemberID, call protocol.DailyAdminCardParams) (protocol.DailyCard, *protocol.Error) {
		return adminCardOf(s, ctx, member, call, capability, workspaceOf, func(ctx context.Context, a *adminCard, p P) (protocol.DailyCard, *protocol.Error) {
			card, perr := write(s, ctx, a, p)
			if perr != nil {
				return protocol.DailyCard{}, perr
			}
			people, perr := s.workspacePeople(ctx, a.workspace)
			if perr != nil {
				return protocol.DailyCard{}, perr
			}
			card.Lines = append(card.Lines, protocol.DailyLine{Label: "Workspace", Value: fmt.Sprintf("%s (%s)", a.name, a.workspace)})
			card.Facts = append(card.Facts, people)
			return card, nil
		})
	}
}

// workspacePeople is the count of the members who reach the workspace, by
// ownership, a grant or their server role, with a digest of each one's id
// and role there: it fits a card at any team size and changes only when
// who reaches the workspace, or as what, does.
func (s *Server) workspacePeople(ctx context.Context, workspace domain.WorkspaceID) (protocol.DailyFact, *protocol.Error) {
	ws, err := s.cfg.Store.GetWorkspace(ctx, workspace)
	if err != nil {
		return protocol.DailyFact{}, rpcError(err)
	}
	grants, err := s.cfg.Store.ListWorkspaceGrants(ctx, workspace)
	if err != nil {
		return protocol.DailyFact{}, rpcError(err)
	}
	members, err := s.cfg.Store.ListMembers(ctx)
	if err != nil {
		return protocol.DailyFact{}, rpcError(err)
	}
	var reach []string
	for _, m := range members {
		access := domain.WorkspaceAccess{
			Owned:   map[domain.WorkspaceID]bool{workspace: ws.OwnerID == m.ID},
			Granted: map[domain.WorkspaceID]bool{workspace: slices.ContainsFunc(grants, func(g *domain.WorkspaceGrant) bool { return g.MemberID == m.ID })},
		}
		if role, ok := (permissions.Actor{ID: m.ID, Role: m.Role, Access: access}).RoleIn(workspace); ok {
			reach = append(reach, fmt.Sprintf("%s %s %t\n", m.ID, role, m.Pending))
		}
	}
	slices.Sort(reach)
	return protocol.DailyFact{Name: "people", Label: "Members who reach the workspace",
		Value: fmt.Sprintf("%d (%s)", len(reach), cardDigest(sha256Hex([]byte(strings.Join(reach, "")))))}, nil
}

func denied(message string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeDenied, Message: message}
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func beforeAfter(before, after string) string {
	if before == after {
		return after + " (unchanged)"
	}
	return before + " → " + after
}

func quoted(s string) string {
	if s == "" {
		return "none"
	}
	return fmt.Sprintf("%q", s)
}

// settingsFromAssistant refuses a workspace.settings call that names
// steer_others, in any key case and with any value, or that sets none of
// questions, knowledge and branch_prefix.
func settingsFromAssistant(params json.RawMessage, p protocol.WorkspaceSettingsParams) *protocol.Error {
	var keys map[string]json.RawMessage
	_ = json.Unmarshal(params, &keys)
	for key := range keys {
		if strings.EqualFold(key, "steer_others") {
			return denied(steerOthersRefused)
		}
	}
	if p.Questions == nil && p.Knowledge == nil && p.BranchPrefix == nil {
		return invalidParams("set questions, knowledge or branch_prefix")
	}
	return nil
}

// dailySettings holds a workspace.settings call of the Assistant to its
// card: what the card refuses, and the values it showed.
func (s *Server) dailySettings(ctx context.Context, member domain.MemberID, params json.RawMessage) *protocol.Error {
	if !fromAssistant(ctx) {
		return nil
	}
	p, perr := decodeParams[protocol.WorkspaceSettingsParams](params)
	if perr != nil {
		return perr
	}
	if perr = settingsFromAssistant(params, p); perr != nil {
		return perr
	}
	return s.factsHold(ctx, member, protocol.MethodWorkspaceSettings, params)
}

func (s *Server) settingsCard(ctx context.Context, a *adminCard, p protocol.WorkspaceSettingsParams) (protocol.DailyCard, *protocol.Error) {
	if perr := settingsFromAssistant(a.params, p); perr != nil {
		return protocol.DailyCard{}, perr
	}
	if p.BranchPrefix != nil {
		if err := s.cfg.Git.CheckBranchPrefix(ctx, a.workspace, *p.BranchPrefix); errors.Is(err, gitengine.ErrBranchPrefix) {
			return protocol.DailyCard{}, invalidParams(strings.TrimPrefix(err.Error(), "gitengine: "))
		} else if err != nil {
			return protocol.DailyCard{}, rpcError(err)
		}
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, a.workspace)
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	card := protocol.DailyCard{Title: "Change " + a.name + " settings", Confirm: "Save"}
	field := func(name, label, before string, after *string) {
		card.Facts = append(card.Facts, protocol.DailyFact{Name: name, Label: label, Value: before})
		if after != nil {
			card.Lines = append(card.Lines, protocol.DailyLine{Label: label, Value: beforeAfter(before, *after)})
		}
	}
	switchTo := func(on *bool) *string {
		if on == nil {
			return nil
		}
		v := onOff(*on)
		return &v
	}
	field("questions", "Questions", onOff(ws.Questions), switchTo(p.Questions))
	field("knowledge", "Knowledge", onOff(ws.Knowledge), switchTo(p.Knowledge))
	var prefix *string
	if p.BranchPrefix != nil {
		v := quoted(*p.BranchPrefix)
		prefix = &v
	}
	field("branch_prefix", "Branch prefix", quoted(ws.BranchPrefix), prefix)
	if len(card.Lines) == 1 {
		switch {
		case p.Questions != nil:
			card.Confirm = "Turn Questions " + onOff(*p.Questions)
		case p.Knowledge != nil:
			card.Confirm = "Turn Knowledge " + onOff(*p.Knowledge)
		default:
			card.Confirm = "Change the branch prefix"
		}
		card.Title = card.Confirm + " in " + a.name
	}
	return card, nil
}

func (s *Server) originCard(ctx context.Context, a *adminCard, p protocol.WorkspaceOriginParams) (protocol.DailyCard, *protocol.Error) {
	if !domain.ValidOrigin(p.Origin) {
		return protocol.DailyCard{}, invalidParams("origin must be empty or a git URL (https://, http://, ssh://, git://, an absolute path, or user@host:path)")
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, a.workspace)
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	if mayHoldCredential(ws.Origin) || mayHoldCredential(p.Origin) {
		return protocol.DailyCard{}, denied(fmt.Sprintf(credentialRefused, a.name+"'s origin"))
	}
	return protocol.DailyCard{Title: "Set " + a.name + "'s origin", Confirm: "Set origin", Warning: pushesHere,
		Lines: []protocol.DailyLine{{Label: "Origin", Value: beforeAfter(cmp.Or(ws.Origin, "none"), cmp.Or(domain.NormalizeOrigin(p.Origin), "none"))}},
		Facts: []protocol.DailyFact{{Name: "origin", Label: "Origin", Value: cmp.Or(ws.Origin, "none")}}}, nil
}

// environmentFromAssistant refuses a change that sets the setup script or
// a secret, or that sets or removes a variable that holds a secret or
// chooses a session's sign-in.
func environmentFromAssistant(p protocol.WorkspaceEnvironmentSetParams, secrets map[string]string) *protocol.Error {
	if p.SetupScript != nil {
		return denied(setupRefused)
	}
	for _, v := range p.Set {
		if v.Secret {
			return denied(secretRefused)
		}
	}
	names := slices.Clone(p.Unset)
	for _, v := range p.Set {
		names = append(names, v.Name)
	}
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			return invalidParams(name + " is named more than once; a change names each variable once.")
		}
		seen[name] = true
	}
	for _, name := range names {
		if _, secret := secrets[name]; secret {
			return denied(fmt.Sprintf(secretNameRefused, name))
		}
	}
	return signInFromAssistant(protocol.MethodWorkspaceEnvironmentSet, names)
}

// signInFromAssistant refuses a variable that chooses or makes the sign-in
// of a session, naming the first in name order unless that name is shaped
// like a secret.
func signInFromAssistant(method string, names []string) *protocol.Error {
	for _, name := range slices.Sorted(slices.Values(names)) {
		if !scheduler.SignInVariable(name) {
			continue
		}
		if secretscreen.Text(name) != name {
			return denied(fmt.Sprintf(secretShown, method))
		}
		return denied(fmt.Sprintf(signInRefused, name))
	}
	return nil
}

// dailyWorkspaceEnvironment holds a workspace.environment.set call of the Assistant,
// under the environment lock, to what its card refuses and showed.
func (s *Server) dailyWorkspaceEnvironment(ctx context.Context, member domain.MemberID, params json.RawMessage, p protocol.WorkspaceEnvironmentSetParams, secrets map[string]string) *protocol.Error {
	if !fromAssistant(ctx) {
		return nil
	}
	if perr := environmentFromAssistant(p, secrets); perr != nil {
		return perr
	}
	return s.factsHold(ctx, member, protocol.MethodWorkspaceEnvironmentSet, params)
}

// environmentCard shows each variable and host the change touches, before
// and after. It never reads a secret's value.
func (s *Server) environmentCard(ctx context.Context, a *adminCard, p protocol.WorkspaceEnvironmentSetParams) (protocol.DailyCard, *protocol.Error) {
	allow, deny, perr := s.checkEnvironmentSet(p)
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, a.workspace)
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	secrets, err := s.workspaceSecrets(a.workspace)
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	if perr = environmentFromAssistant(p, secrets); perr != nil {
		return protocol.DailyCard{}, perr
	}
	plain := ws.Environment.Variables
	valueOf := func(name string) string {
		if v, ok := plain[name]; ok {
			return v
		}
		return "not set"
	}
	rows := [][]string{{"Change", "Name", "Before", "After"}}
	var pinned []string
	for _, v := range p.Set {
		if secretscreen.SecretName(v.Name) {
			return protocol.DailyCard{}, denied(fmt.Sprintf(secretShown, protocol.MethodWorkspaceEnvironmentSet))
		}
		rows = append(rows, []string{"set", v.Name, valueOf(v.Name), v.Value})
		pinned = append(pinned, v.Name)
	}
	for _, name := range p.Unset {
		if _, ok := plain[name]; ok {
			before := plain[name]
			if secretscreen.SecretName(name) {
				before = "set, not shown"
			}
			rows = append(rows, []string{"remove", name, before, "not set"})
			pinned = append(pinned, name)
		}
	}
	hosts := egress.Hosts(ws.Environment.Egress)
	for _, host := range allow {
		if !slices.Contains(hosts, host) {
			rows = append(rows, []string{"allow host", host, "not allowed", "allowed"})
		}
	}
	for _, host := range deny {
		if !slices.Contains(hosts, host) {
			return protocol.DailyCard{}, invalidParams(host + " is not on the egress host list")
		}
		rows = append(rows, []string{"deny host", host, "allowed", "not allowed"})
	}
	card := protocol.DailyCard{Title: "Change " + a.name + "'s environment", Confirm: "Save"}
	if p.Egress != nil {
		card.Lines = append(card.Lines, protocol.DailyLine{Label: "Egress control", Value: beforeAfter(onOff(ws.Environment.Egress.On), onOff(*p.Egress))})
	}
	if len(rows) == 1 && len(card.Lines) == 0 {
		return protocol.DailyCard{}, invalidParams("the change sets no variable, host or egress switch")
	}
	if len(rows) > 1 {
		card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyTable, Label: "Changes", Rows: rows}
	}
	slices.Sort(pinned)
	var values strings.Builder
	for _, name := range slices.Compact(pinned) {
		if secretscreen.SecretName(name) {
			fmt.Fprintf(&values, "%s set\n", name)
		} else {
			fmt.Fprintf(&values, "%s=%q\n", name, valueOf(name))
		}
	}
	card.Facts = []protocol.DailyFact{
		{Name: "variables", Label: "The variables it changes (SHA-256)", Value: cardDigest(sha256Hex([]byte(values.String())))},
		{Name: "egress", Label: "Egress control", Value: onOff(ws.Environment.Egress.On)},
		{Name: "egress_hosts", Label: "Egress hosts (SHA-256)", Value: cardDigest(sha256Hex([]byte(strings.Join(slices.Sorted(slices.Values(hosts)), "\n"))))},
	}
	return card, nil
}

type deletionCheck interface {
	CheckWorkspaceDeletion(ctx context.Context, id domain.WorkspaceID) error
}

type workspaceNotes interface {
	WorkspaceNotes(ctx context.Context, workspace domain.WorkspaceID) ([]string, error)
}

// deleteFacts pins the sessions of workspace and their states, and its
// team notes, which a delete card counts.
func (s *Server) deleteFacts(ctx context.Context, workspace domain.WorkspaceID) ([]*domain.Run, int, []protocol.DailyFact, *protocol.Error) {
	runs, err := s.cfg.Store.ListRunsByWorkspace(ctx, workspace)
	if err != nil {
		return nil, 0, nil, rpcError(err)
	}
	slices.SortFunc(runs, func(a, b *domain.Run) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), strings.Compare(string(a.ID), string(b.ID)))
	})
	var states strings.Builder
	for _, r := range runs {
		fmt.Fprintf(&states, "%s %s\n", r.ID, r.Status)
	}
	var notes []string
	if ns, ok := s.cfg.Store.(workspaceNotes); ok {
		if notes, err = ns.WorkspaceNotes(ctx, workspace); err != nil {
			return nil, 0, nil, rpcError(err)
		}
	}
	return runs, len(notes), []protocol.DailyFact{
		{Name: "sessions", Label: "Sessions in the workspace", Value: fmt.Sprintf("%d (%s)", len(runs), cardDigest(sha256Hex([]byte(states.String()))))},
		{Name: "notes", Label: "Team notes in the workspace", Value: fmt.Sprintf("%d (%s)", len(notes), cardDigest(sha256Hex([]byte(strings.Join(notes, "\n")))))},
	}, nil
}

// assistantDeleteLock holds registerMu, which grants of access take,
// through a workspace.delete of the Assistant, so who reaches the
// workspace stays as its card pinned. Any other delete takes no lock here.
func (s *Server) assistantDeleteLock(ctx context.Context) (unlock func()) {
	if !fromAssistant(ctx) {
		return func() {}
	}
	// Lock order: the workspace lock, then registerMu, then authorizationMu.
	s.registerMu.Lock()
	return s.registerMu.Unlock
}

// dailyDelete holds a workspace.delete call of the Assistant, under the
// deletion's locks, to the sessions and team notes its card counted and
// the members who reached the workspace.
func (s *Server) dailyDelete(ctx context.Context, member domain.MemberID, params json.RawMessage, workspace domain.WorkspaceID) *protocol.Error {
	if !fromAssistant(ctx) {
		return nil
	}
	shown, perr := s.approvedCard(ctx, member, protocol.MethodWorkspaceDelete, params)
	if perr != nil {
		return perr
	}
	_, _, now, perr := s.deleteFacts(ctx, workspace)
	if perr != nil {
		return perr
	}
	people, perr := s.workspacePeople(ctx, workspace)
	if perr != nil {
		return perr
	}
	now = append(now, people)
	was := slices.DeleteFunc(slices.Clone(shown.Facts), func(f protocol.DailyFact) bool {
		return f.Name != "sessions" && f.Name != "notes" && f.Name != "people"
	})
	if len(was) != len(now) {
		return denied(protocol.MethodWorkspaceDelete + ": the approved card did not count the sessions, team notes and members who reach the workspace")
	}
	return factsStill(was, now)
}

// deleteCard counts what a workspace deletion removes, and lists every
// session with the work on it no branch the server knows is merged holds.
// It refuses what the deletion refuses, and a session the member does not
// reach, which no card shows.
func (s *Server) deleteCard(ctx context.Context, a *adminCard, _ protocol.WorkspaceDeleteParams) (protocol.DailyCard, *protocol.Error) {
	if dc, ok := s.cfg.Store.(deletionCheck); ok {
		if err := dc.CheckWorkspaceDeletion(ctx, a.workspace); err != nil {
			return protocol.DailyCard{}, rpcError(err)
		}
	}
	runs, notes, facts, perr := s.deleteFacts(ctx, a.workspace)
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	if hidden := len(slices.DeleteFunc(slices.Clone(runs), func(r *domain.Run) bool { return reachesRun(a.actor, r) })); hidden > 0 {
		sessions := fmt.Sprintf("%d sessions of %s are", hidden, a.name)
		if hidden == 1 {
			sessions = fmt.Sprintf("1 session of %s is", a.name)
		}
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(deleteHidden, sessions, a.name)}
	}
	for _, r := range runs {
		if !r.Status.Terminal() {
			return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
				"Session %s is %s; close or stop unfinished sessions before deleting the workspace.", r.ID, r.Status)}
		}
	}
	overCard := &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(deleteOverCard, len(runs), a.name, a.name)}
	if len(runs) >= protocol.DailyTableMaxRows {
		return protocol.DailyCard{}, overCard
	}
	landed := context.WithValue(context.WithValue(ctx, landedByKey{}, time.Now().Add(s.cfg.closeLimits.request)), fetchlessKey{}, true)
	rows := [][]string{{"Session", "Title", "Unmerged work"}}
	reads := s.cfg.Carry.Reads(carryViewer(ctx, a.actor.ID))
	unmerged := 0
	for _, r := range runs {
		warnings, _, err := s.workWarnings(landed, reads, r, "")
		if err != nil {
			return protocol.DailyCard{}, rpcError(err)
		}
		var work []string
		for _, w := range warnings {
			work = append(work, w.Detail)
		}
		if len(work) > 0 {
			unmerged++
		}
		rows = append(rows, []string{string(r.ID), r.Title, cmp.Or(strings.Join(work, "; "), "none")})
	}
	var templateCount, scheduleCount int
	if ts, ok := s.cfg.Store.(store.TemplateStore); ok {
		list, err := ts.ListTemplates(ctx, a.workspace)
		if err != nil {
			return protocol.DailyCard{}, rpcError(err)
		}
		schedules, err := ts.ListSchedules(ctx, a.workspace)
		if err != nil {
			return protocol.DailyCard{}, rpcError(err)
		}
		templateCount, scheduleCount = len(list), len(schedules)
	}
	secrets, err := s.workspaceSecrets(a.workspace)
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	also := fmt.Sprintf("%d templates, %d schedules, %d team notes and knowledge items, the server repository, the mirror, %d secrets", templateCount, scheduleCount, notes, len(secrets))
	if len(secrets) > 0 {
		also += " (" + strings.Join(slices.Sorted(maps.Keys(secrets)), ", ") + ")"
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, a.workspace)
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	grants, err := s.cfg.Store.ListWorkspaceGrants(ctx, a.workspace)
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	people := []string{s.adminMemberName(ctx, a.member, ws.OwnerID)}
	for _, g := range grants {
		if g.MemberID != ws.OwnerID {
			people = append(people, s.adminMemberName(ctx, a.member, g.MemberID))
		}
	}
	card := protocol.DailyCard{Title: "Delete workspace " + a.name, Confirm: "Delete " + a.name, Keep: "Keep it", Lost: fmt.Sprintf(deleteLost, len(runs))}
	if unmerged > 0 {
		card.Lines = append(card.Lines, protocol.DailyLine{Label: "Unmerged work", Value: fmt.Sprintf("%d sessions have work on no branch the server knows is merged.", unmerged)})
	}
	card.Lines = append(card.Lines,
		protocol.DailyLine{Label: "Sessions it deletes", Value: fmt.Sprintf("%d, all ended", len(runs))},
		protocol.DailyLine{Label: "Also deletes", Value: also},
		protocol.DailyLine{Label: "Members who lose it", Value: strings.Join(people, ", ")})
	if len(runs) > 0 {
		card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyTable, Label: "Sessions", Rows: rows}
	}
	card.Facts = facts
	if perr := protocol.ValidateDailyCard(protocol.MethodWorkspaceDelete, &card); perr != nil {
		bare := card
		bare.Body = nil
		if protocol.ValidateDailyCard(protocol.MethodWorkspaceDelete, &bare) == nil {
			return protocol.DailyCard{}, overCard
		}
	}
	return card, nil
}

// accessRevokeCard names the member who loses the workspace and refuses
// what the revocation's handler refuses: their sessions and schedules
// there.
func (s *Server) accessRevokeCard(ctx context.Context, a *adminCard, p protocol.WorkspaceAccessRevokeParams) (protocol.DailyCard, *protocol.Error) {
	const method = protocol.MethodWorkspaceAccessRevoke
	if p.MemberID == "" {
		return protocol.DailyCard{}, invalidParams("workspace_id and member_id are required")
	}
	id := domain.MemberID(p.MemberID)
	if _, err := s.visibleMember(ctx, a.member, id); err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	m, perr := s.grantee(ctx, a.member, id, method)
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	person := s.adminMemberName(ctx, a.member, id)
	grants, err := s.cfg.Store.ListWorkspaceGrants(ctx, a.workspace)
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	i := slices.IndexFunc(grants, func(g *domain.WorkspaceGrant) bool { return g.MemberID == id })
	if i < 0 {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s has no access to %s to remove.", person, a.name)}
	}
	granted := grants[i].CreatedAt.UTC().Format(time.RFC3339Nano)
	active, err := s.cfg.Store.ListActiveRuns(ctx)
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	var uses []string
	hidden := 0
	for _, r := range active {
		if _, extra := r.ExtraRepo(a.workspace); (r.WorkspaceID == a.workspace || extra) && (r.MemberID == id || r.HomeMember() == id || r.AccountMember() == id) {
			if !reachesRun(a.actor, r) {
				hidden++
				continue
			}
			uses = append(uses, "session "+string(r.ID))
		}
	}
	switch {
	case hidden == 1:
		uses = append(uses, "1 session in a workspace you cannot see")
	case hidden > 1:
		uses = append(uses, fmt.Sprintf("%d sessions in workspaces you cannot see", hidden))
	}
	if ts, ok := s.cfg.Store.(store.TemplateStore); ok {
		var schedules []*store.Schedule
		if schedules, err = ts.ListSchedules(ctx, a.workspace); err != nil {
			return protocol.DailyCard{}, rpcError(err)
		}
		for _, sc := range schedules {
			if sc.MemberID == id {
				uses = append(uses, "the schedule of template "+sc.Template)
			}
		}
	}
	triggers, err := s.cfg.Store.ListTriggers(ctx, a.workspace)
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	for _, g := range triggers {
		if g.MemberID == id {
			uses = append(uses, fmt.Sprintf("the %s web request trigger of template %s", g.Provider, g.Template))
		}
	}
	if len(uses) > 0 {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("%s still has %s in %s; they must be ended first.", person, strings.Join(uses, ", "), a.name)}
	}
	warning := fmt.Sprintf(accessLost, person, a.name)
	if m.Role == domain.RoleSuperAdmin {
		warning = fmt.Sprintf(accessKept, person, a.name)
	}
	return protocol.DailyCard{Title: fmt.Sprintf("Remove %s from %s", person, a.name), Confirm: "Remove " + person, Keep: "Keep it", Warning: warning,
		Lines: []protocol.DailyLine{{Label: "Member", Value: fmt.Sprintf("%s (%s), %s", person, id, m.Role)}},
		Facts: []protocol.DailyFact{{Name: "access", Label: "Their access", Value: "granted " + granted}, {Name: "member_role", Label: "Their role", Value: string(m.Role)}}}, nil
}

// dailyAccessRevoke holds a workspace.access.revoke call of the Assistant,
// under the locks a grant of access takes, to the access its card showed:
// access granted again since is kept.
func (s *Server) dailyAccessRevoke(ctx context.Context, member domain.MemberID, params json.RawMessage) *protocol.Error {
	if !fromAssistant(ctx) {
		return nil
	}
	return s.factsHold(ctx, member, protocol.MethodWorkspaceAccessRevoke, params)
}

// mirrorNow is workspace's mirror as one line, "none" when it has none.
func (s *Server) mirrorNow(ctx context.Context, workspace domain.WorkspaceID) (string, domain.WorkspaceMirror, *protocol.Error) {
	svc, perr := s.mirrors()
	if perr != nil {
		return "", domain.WorkspaceMirror{}, perr
	}
	result, err := svc.Status(ctx, workspace)
	var mirrorErr *gitengine.MirrorError
	if errors.As(err, &mirrorErr) && mirrorErr != nil && mirrorErr.Kind == gitengine.MirrorErrorNotConfigured {
		return "none", domain.WorkspaceMirror{}, nil
	}
	if err != nil {
		return "", domain.WorkspaceMirror{}, rpcError(err)
	}
	m := result.Mirror
	return fmt.Sprintf("%s branch %s, %s auth, generation %d, %s; base %s; candidate %s", m.SourceURL, m.Branch, m.Auth, m.Generation, m.Status,
		cmp.Or(cardCommit(m.AcceptedCommit), "none"), cmp.Or(cardCommit(m.ObservedCommit), "none")), m, nil
}

func mirrorCard(title, confirm string) func(*Server, context.Context, *adminCard, protocol.WorkspaceMirrorParams) (protocol.DailyCard, *protocol.Error) {
	return func(s *Server, ctx context.Context, a *adminCard, _ protocol.WorkspaceMirrorParams) (protocol.DailyCard, *protocol.Error) {
		line, _, perr := s.mirrorNow(ctx, a.workspace)
		if perr != nil {
			return protocol.DailyCard{}, perr
		}
		return protocol.DailyCard{Title: fmt.Sprintf(title, a.name), Confirm: confirm, Lines: []protocol.DailyLine{{Label: "Mirror", Value: line}},
			Facts: []protocol.DailyFact{{Name: "mirror", Label: "Mirror", Value: line}}}, nil
	}
}

func (s *Server) mirrorAdoptCard(ctx context.Context, a *adminCard, p protocol.WorkspaceMirrorAdoptParams) (protocol.DailyCard, *protocol.Error) {
	line, m, perr := s.mirrorNow(ctx, a.workspace)
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	if p.Generation != m.Generation || p.ExpectedCommit == "" || p.ExpectedCommit != m.ObservedCommit {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
			"Commit %s of generation %d is not %s's candidate now; its mirror reads: %s.", cmp.Or(p.ExpectedCommit, "none"), p.Generation, a.name, line)}
	}
	return protocol.DailyCard{Title: fmt.Sprintf("Use commit %s as %s's base", p.ExpectedCommit[:min(12, len(p.ExpectedCommit))], a.name), Confirm: "Use this commit",
		Lines: []protocol.DailyLine{{Label: "Commit", Value: cardCommit(p.ExpectedCommit)}, {Label: "Generation", Value: fmt.Sprint(p.Generation)},
			{Label: "Replaces", Value: cmp.Or(cardCommit(m.AcceptedCommit), "no base yet")}, {Label: "Source", Value: m.SourceURL + " branch " + m.Branch}},
		Facts: []protocol.DailyFact{{Name: "mirror", Label: "Mirror", Value: line}}}, nil
}

// publicFromAssistant refuses a mirror source of the Assistant's that
// needs a credential.
func publicFromAssistant(ctx context.Context, auth domain.MirrorAuth) *protocol.Error {
	if fromAssistant(ctx) && auth != domain.MirrorAuthPublic {
		return denied(fmt.Sprintf(publicOnly, auth))
	}
	return nil
}

// setupFromAssistant refuses a setup script, or a variable that chooses a
// session's sign-in, in a workspace the Assistant adds.
func setupFromAssistant(ctx context.Context, method string, env protocol.WorkspaceEnvironment) *protocol.Error {
	if !fromAssistant(ctx) {
		return nil
	}
	return newEnvironmentFromAssistant(method, env)
}

func newEnvironmentFromAssistant(method string, env protocol.WorkspaceEnvironment) *protocol.Error {
	if env.SetupPolicy.Script != "" {
		return denied(setupRefused)
	}
	return signInFromAssistant(method, slices.Collect(maps.Keys(env.Variables)))
}

// publicSource refuses a source that is not a public HTTPS repository,
// which needs no credential.
func publicSource(raw string) *protocol.Error {
	if mayHoldCredential(raw) {
		return denied(fmt.Sprintf(credentialRefused, "The source"))
	}
	if _, err := mirror.CanonicalizeSource(raw, domain.MirrorAuthPublic, ""); err != nil {
		return invalidParams(err.Error())
	}
	return nil
}

func (s *Server) mirrorConfigureCard(ctx context.Context, a *adminCard, p protocol.WorkspaceMirrorConfigureParams) (protocol.DailyCard, *protocol.Error) {
	if p.SourceURL == "" || p.Branch == "" {
		return protocol.DailyCard{}, invalidParams("source_url and branch are required")
	}
	if auth := domain.MirrorAuth(p.Auth); auth != domain.MirrorAuthPublic {
		return protocol.DailyCard{}, denied(fmt.Sprintf(publicOnly, cmp.Or(p.Auth, `""`)))
	}
	if perr := publicSource(p.SourceURL); perr != nil {
		return protocol.DailyCard{}, perr
	}
	line, _, perr := s.mirrorNow(ctx, a.workspace)
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	return protocol.DailyCard{Title: fmt.Sprintf("Set up %s's mirror", a.name), Confirm: "Save",
		Lines: []protocol.DailyLine{{Label: "Mirror now", Value: line}, {Label: "Source", Value: p.SourceURL}, {Label: "Branch", Value: p.Branch}, {Label: "Auth", Value: "public, no credential"}},
		Facts: []protocol.DailyFact{{Name: "mirror", Label: "Mirror", Value: line}}}, nil
}

// newWorkspaceCard writes the card of a workspace the member adds, which
// needs CreateWorkspace on the server.
func (s *Server) newWorkspaceCard(ctx context.Context, member domain.MemberID, method, title string, env protocol.WorkspaceEnvironment, lines ...protocol.DailyLine) (protocol.DailyCard, *protocol.Error) {
	if perr := s.requireIn(ctx, member, permissions.CreateWorkspace, "", method); perr != nil {
		return protocol.DailyCard{}, perr
	}
	if perr := newEnvironmentFromAssistant(method, env); perr != nil {
		return protocol.DailyCard{}, perr
	}
	if !env.Valid() {
		return protocol.DailyCard{}, invalidParams("name and valid environment are required")
	}
	m, err := s.cfg.Store.GetMember(ctx, member)
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	card := protocol.DailyCard{Title: title, Confirm: "Add", Lines: lines, Target: protocol.DailyTarget{Kind: protocol.DailyTargetServer},
		Facts: []protocol.DailyFact{{Name: "server_role", Label: "Your role on the server", Value: string(m.Role)}}}
	if len(env.Variables) > 0 {
		rows := [][]string{{"Variable", "Value"}}
		for _, name := range slices.Sorted(maps.Keys(env.Variables)) {
			if secretscreen.SecretName(name) {
				return protocol.DailyCard{}, denied(fmt.Sprintf(secretShown, method))
			}
			rows = append(rows, []string{name, env.Variables[name]})
		}
		card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyTable, Label: "Variables", Rows: rows}
	}
	return card, nil
}

func (s *Server) workspaceAddCard(ctx context.Context, member domain.MemberID, call protocol.DailyAdminCardParams) (protocol.DailyCard, *protocol.Error) {
	p, perr := decodeLaunchParams[protocol.WorkspaceAddParams](call.Params)
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	if p.Name == "" {
		return protocol.DailyCard{}, invalidParams("name and valid environment are required")
	}
	return s.newWorkspaceCard(ctx, member, call.Method, "Add workspace "+p.Name, p.Environment,
		protocol.DailyLine{Label: "Name", Value: p.Name}, protocol.DailyLine{Label: "Base branch", Value: cmp.Or(p.BaseBranch, domain.DefaultBaseBranch)})
}

func (s *Server) workspaceImportCard(ctx context.Context, member domain.MemberID, call protocol.DailyAdminCardParams) (protocol.DailyCard, *protocol.Error) {
	p, perr := decodeLaunchParams[protocol.WorkspaceImportParams](call.Params)
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	if domain.MirrorAuth(p.Auth) != domain.MirrorAuthPublic {
		return protocol.DailyCard{}, denied(fmt.Sprintf(publicOnly, cmp.Or(p.Auth, `""`)))
	}
	if p.Name == "" || p.SourceURL == "" || p.BaseBranch == "" {
		return protocol.DailyCard{}, invalidParams("name, source_url and base_branch are required")
	}
	if !domain.ValidOrigin(p.Origin) {
		return protocol.DailyCard{}, invalidParams("origin must be empty or a git URL")
	}
	if perr = publicSource(p.SourceURL); perr != nil {
		return protocol.DailyCard{}, perr
	}
	if mayHoldCredential(p.Origin) {
		return protocol.DailyCard{}, denied(fmt.Sprintf(credentialRefused, "The origin"))
	}
	return s.newWorkspaceCard(ctx, member, call.Method, fmt.Sprintf("Import %s as a workspace", p.SourceURL), p.Environment,
		protocol.DailyLine{Label: "Name", Value: p.Name}, protocol.DailyLine{Label: "Source", Value: p.SourceURL + " branch " + p.BaseBranch + ", public, no credential"},
		protocol.DailyLine{Label: "Origin", Value: cmp.Or(domain.NormalizeOrigin(p.Origin), "none")})
}

func childChoices(c protocol.ChildSettings) string {
	off := make([]string, 0, len(c.Off))
	for _, o := range c.Off {
		off = append(off, o.Harness)
	}
	return fmt.Sprintf("%s; off: %s", onOff(c.Enabled), cmp.Or(strings.Join(off, ", "), "none"))
}

func (s *Server) checkChildSettings(ctx context.Context, member domain.MemberID, p protocol.ChildSettingsParams) *protocol.Error {
	if p.Choice != nil {
		if _, perr := s.launchAccount(ctx, member, p.Choice.AccountMemberID); perr != nil {
			return perr
		}
	}
	if fromAssistant(ctx) && (p.Enabled != nil && *p.Enabled || p.Choice != nil && p.Choice.On) {
		return denied(protocol.MethodChildSettings + ": only you turn subsessions on, in Settings → Subsessions; the Assistant turns them off")
	}
	return nil
}

// childSettingsCard shows the member's own subsession default before and
// after.
func (s *Server) childSettingsCard(ctx context.Context, member domain.MemberID, call protocol.DailyAdminCardParams) (protocol.DailyCard, *protocol.Error) {
	p, perr := decodeLaunchParams[protocol.ChildSettingsParams](call.Params)
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	if perr = s.checkChildSettings(ctx, member, p); perr != nil {
		return protocol.DailyCard{}, perr
	}
	if p.Enabled == nil && p.Choice == nil {
		return protocol.DailyCard{}, invalidParams("set enabled or choice")
	}
	svc, perr := s.children()
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	now, err := svc.Settings(ctx, member)
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	card := protocol.DailyCard{Title: "Change your subsession default", Confirm: "Save", Target: protocol.DailyTarget{Kind: protocol.DailyTargetMember, ID: string(member), Label: "you"},
		Facts: []protocol.DailyFact{{Name: "subsessions", Label: "Your subsession settings", Value: childChoices(now)}}}
	if p.Enabled != nil {
		card.Lines = append(card.Lines, protocol.DailyLine{Label: "Subsessions", Value: beforeAfter(onOff(now.Enabled), onOff(*p.Enabled))})
	}
	if c := p.Choice; c != nil {
		before := !slices.ContainsFunc(now.Off, func(o protocol.ChildChoiceSetting) bool {
			return o.Harness == c.Harness
		})
		card.Lines = append(card.Lines, protocol.DailyLine{Label: c.Harness, Value: beforeAfter(onOff(before), onOff(c.On))})
	}
	return card, nil
}
