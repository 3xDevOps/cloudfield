package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscan"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// KnowledgeStore is the knowledge store the knowledge methods read and
// write; *store.DB satisfies it.
type KnowledgeStore interface {
	SearchKnowledge(ctx context.Context, q store.KnowledgeQuery) ([]*store.KnowledgeItem, error)
	GetKnowledge(ctx context.Context, workspace domain.WorkspaceID, id string, workspaces []domain.WorkspaceID) (*store.KnowledgeItem, []*store.KnowledgeVersion, error)
	CreateKnowledge(ctx context.Context, item *store.KnowledgeItem) error
	ReviseKnowledge(ctx context.Context, workspace domain.WorkspaceID, id string, from int, v store.KnowledgeVersion, approvedBy domain.MemberID) (*store.KnowledgeItem, error)
	ActivateKnowledge(ctx context.Context, workspace domain.WorkspaceID, id string, version int, by domain.MemberID) (*store.KnowledgeItem, error)
	SupersedeKnowledge(ctx context.Context, workspace domain.WorkspaceID, old string, next *store.KnowledgeItem, by domain.MemberID) (*store.KnowledgeItem, error)
	InvalidateKnowledge(ctx context.Context, workspace domain.WorkspaceID, id string, state store.KnowledgeState, owner, by domain.MemberID, reason string) (*store.KnowledgeItem, error)
	RestoreKnowledge(ctx context.Context, workspace domain.WorkspaceID, id string, by domain.MemberID) (*store.KnowledgeItem, error)
	ListPreferences(ctx context.Context, member domain.MemberID) ([]store.Preference, error)
	ChangedFiles(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, repos []domain.WorkspaceID) ([]string, error)
	MemberNames(ctx context.Context, ids []domain.MemberID) (map[domain.MemberID]string, error)
	LatestKnowledgeDelivery(ctx context.Context, run domain.RunID) (*store.KnowledgeDelivery, error)
	GetKnowledgeDelivery(ctx context.Context, id int64) (*store.KnowledgeDelivery, error)
	HandedOffFrom(ctx context.Context, run domain.RunID, at time.Time) (domain.MemberID, error)
}

// packTag matches every tag a context pack frames text in, so no item can
// open or close one.
var packTag = regexp.MustCompile(`(?i)</?(team-memory|cloudfield-(context|preferences|reference|handoff))`)

// KnowledgeList lists the workspace's items member reads, or their own
// preferences.
func (s *Service) KnowledgeList(ctx context.Context, member domain.MemberID, p protocol.KnowledgeListParams) (protocol.KnowledgeListResult, error) {
	return s.knowledgeList(ctx, member, "", p)
}

func (s *Service) knowledgeList(ctx context.Context, member domain.MemberID, run domain.RunID, p protocol.KnowledgeListParams) (protocol.KnowledgeListResult, error) {
	const method = protocol.MethodKnowledgeList
	if p.Type == protocol.KnowledgeTypePreference {
		return s.ownPreferences(ctx, member, run, p)
	}
	q := store.KnowledgeQuery{Workspace: domain.WorkspaceID(p.WorkspaceID), Type: store.KnowledgeType(p.Type), Run: run, Limit: p.Limit}
	if p.State != "" {
		q.States = []store.KnowledgeState{store.KnowledgeState(p.State)}
	}
	switch p.State {
	case "", string(store.KnowledgeActive), string(store.KnowledgeProposed), string(store.KnowledgeSuperseded),
		string(store.KnowledgeInvalidated), string(store.KnowledgeExpired):
	default:
		return protocol.KnowledgeListResult{}, invalid(method, fmt.Sprintf("state must be active, proposed, superseded, invalidated or expired; got %q", p.State))
	}
	return s.knowledgeQuery(ctx, method, member, q)
}

// KnowledgeSearch lists the active items matching p.Words that member
// reads, best first.
func (s *Service) KnowledgeSearch(ctx context.Context, member domain.MemberID, p protocol.KnowledgeSearchParams) (protocol.KnowledgeListResult, error) {
	return s.knowledgeSearch(ctx, member, "", p)
}

func (s *Service) knowledgeSearch(ctx context.Context, member domain.MemberID, run domain.RunID, p protocol.KnowledgeSearchParams) (protocol.KnowledgeListResult, error) {
	const method = protocol.MethodKnowledgeSearch
	if strings.TrimSpace(p.Words) == "" {
		return protocol.KnowledgeListResult{}, invalid(method, "words are required; knowledge.list lists the newest items")
	}
	if p.Type == protocol.KnowledgeTypePreference {
		return protocol.KnowledgeListResult{}, invalid(method, "preferences are listed with knowledge.list --type preference")
	}
	limit := p.Limit
	if limit == 0 {
		limit = protocol.MemorySearchLimit
	}
	return s.knowledgeQuery(ctx, method, member, store.KnowledgeQuery{Workspace: domain.WorkspaceID(p.WorkspaceID),
		Words: p.Words, Type: store.KnowledgeType(p.Type), Sessions: p.Sessions, Run: run, Limit: limit})
}

func (s *Service) knowledgeQuery(ctx context.Context, method string, member domain.MemberID, q store.KnowledgeQuery) (protocol.KnowledgeListResult, error) {
	const most = protocol.MemorySearchMaxLimit
	switch q.Type {
	case "", store.KnowledgeRule, store.KnowledgeFact, store.KnowledgeLesson, store.KnowledgeDecision:
	default:
		return protocol.KnowledgeListResult{}, invalid(method, fmt.Sprintf("type must be rule, knowledge, lesson, decision or preference; got %q", q.Type))
	}
	if q.Workspace == "" {
		return protocol.KnowledgeListResult{}, invalid(method, "workspace is required")
	}
	if q.Limit == 0 {
		q.Limit = most
	}
	if q.Limit < 0 || q.Limit > most {
		return protocol.KnowledgeListResult{}, invalid(method, fmt.Sprintf("limit must be between 1 and %d; got %d", most, q.Limit))
	}
	reach, err := s.reach(ctx, member)
	if err != nil {
		return protocol.KnowledgeListResult{}, fail(method, err)
	}
	q.Workspaces = reach
	found, err := s.cfg.Store.SearchKnowledge(ctx, q)
	if err != nil {
		return protocol.KnowledgeListResult{}, fail(method, err)
	}
	out := protocol.KnowledgeListResult{Items: make([]protocol.KnowledgeItem, 0, len(found))}
	for _, item := range found {
		out.Items = append(out.Items, protocol.KnowledgeItemFromStore(item))
	}
	return out, nil
}

// ownPreferences is member's preferences in p.State, active when empty,
// that apply in p's workspace, at most p.Limit of them, read on the
// member's own connection; a session never reads them.
func (s *Service) ownPreferences(ctx context.Context, member domain.MemberID, run domain.RunID, p protocol.KnowledgeListParams) (protocol.KnowledgeListResult, error) {
	const method, most = protocol.MethodKnowledgeList, protocol.MemorySearchMaxLimit
	if run != "" {
		return protocol.KnowledgeListResult{}, &protocol.Error{Code: protocol.CodeDenied,
			Message: method + ": a member's preferences are private; a session cannot list them"}
	}
	state, limit := p.State, p.Limit
	switch {
	case state == "":
		state = "active"
	case state != "active" && state != "stopped":
		return protocol.KnowledgeListResult{}, invalid(method, fmt.Sprintf("a preference's state is active or stopped; got %q", p.State))
	}
	if limit == 0 {
		limit = most
	}
	if limit < 0 || limit > most {
		return protocol.KnowledgeListResult{}, invalid(method, fmt.Sprintf("limit must be between 1 and %d; got %d", most, limit))
	}
	prefs, err := s.cfg.Store.ListPreferences(ctx, member)
	if err != nil {
		return protocol.KnowledgeListResult{}, fail(method, err)
	}
	out := protocol.KnowledgeListResult{Items: []protocol.KnowledgeItem{}}
	for _, pref := range prefs {
		item := protocol.KnowledgeItemFromPreference(pref)
		if (pref.WorkspaceID == "" || pref.WorkspaceID == p.WorkspaceID) && item.State == state && len(out.Items) < limit {
			out.Items = append(out.Items, item)
		}
	}
	return out, nil
}

// KnowledgeShow returns one item and its versions as member reads them.
func (s *Service) KnowledgeShow(ctx context.Context, member domain.MemberID, p protocol.KnowledgeShowParams) (protocol.KnowledgeShowResult, error) {
	return s.knowledgeShow(ctx, member, "", p)
}

func (s *Service) knowledgeShow(ctx context.Context, member domain.MemberID, run domain.RunID, p protocol.KnowledgeShowParams) (protocol.KnowledgeShowResult, error) {
	const method = protocol.MethodKnowledgeShow
	item, versions, err := s.readItem(ctx, method, member, run, p.WorkspaceID, p.ID)
	if err != nil {
		return protocol.KnowledgeShowResult{}, err
	}
	out := protocol.KnowledgeShowResult{Item: protocol.KnowledgeItemFromStore(item), Versions: make([]protocol.KnowledgeVersion, 0, len(versions))}
	for _, v := range versions {
		out.Versions = append(out.Versions, protocol.KnowledgeVersionFromStore(v))
	}
	return out, nil
}

// readItem reads an item member reaches. A session reads a rule no person
// approved only when it proposed it; any other reads as missing.
func (s *Service) readItem(ctx context.Context, method string, member domain.MemberID, run domain.RunID, workspace, id string) (*store.KnowledgeItem, []*store.KnowledgeVersion, error) {
	if workspace == "" || id == "" {
		return nil, nil, invalid(method, "workspace and item ID are required")
	}
	reach, err := s.reach(ctx, member)
	if err != nil {
		return nil, nil, fail(method, err)
	}
	item, versions, err := s.cfg.Store.GetKnowledge(ctx, domain.WorkspaceID(workspace), id, reach)
	if err != nil {
		return nil, nil, fail(method, err)
	}
	if run != "" && item.Type == store.KnowledgeRule && versions[0].RunID != run &&
		!slices.ContainsFunc(versions, func(v *store.KnowledgeVersion) bool { return v.ApprovedBy != "" }) {
		return nil, nil, fail(method, fmt.Errorf("%w: knowledge item %s", store.ErrNotFound, id))
	}
	return item, versions, nil
}

// KnowledgeWrite writes a rule or directive for member: active when they
// may make its scope active, a proposal otherwise. With p.ID it is that
// rule's next version.
func (s *Service) KnowledgeWrite(ctx context.Context, member domain.MemberID, p protocol.KnowledgeWriteParams) (protocol.KnowledgeItemResult, error) {
	return s.knowledgeWrite(ctx, protocol.MethodKnowledgeWrite, member, nil, p)
}

// KnowledgePropose writes a rule or directive that waits for a person to
// make it active, whoever writes it.
func (s *Service) KnowledgePropose(ctx context.Context, member domain.MemberID, p protocol.KnowledgeWriteParams) (protocol.KnowledgeItemResult, error) {
	return s.knowledgeWrite(ctx, protocol.MethodKnowledgePropose, member, nil, p)
}

// knowledgeWrite stores p for member, or for run's agent when run is set,
// whose write is always a proposal. The checks run in a fixed order, so a
// refusal names the first rule the write breaks: push permission, type,
// text, secrets, pack tags, scope, then the per-session limit.
func (s *Service) knowledgeWrite(ctx context.Context, method string, member domain.MemberID, run *domain.Run, p protocol.KnowledgeWriteParams) (protocol.KnowledgeItemResult, error) {
	workspace := domain.WorkspaceID(p.WorkspaceID)
	if workspace == "" {
		return protocol.KnowledgeItemResult{}, invalid(method, "workspace is required")
	}
	actor, err := s.authorize(ctx, member, workspace)
	if err != nil {
		return protocol.KnowledgeItemResult{}, fail(method, err)
	}
	if p.Type != string(store.KnowledgeRule) {
		return protocol.KnowledgeItemResult{}, invalid(method, fmt.Sprintf("type must be rule; got %q; notes are written with memory add", p.Type))
	}
	text, err := vetText(method, p.Text)
	if err != nil {
		return protocol.KnowledgeItemResult{}, err
	}
	v := store.KnowledgeVersion{Body: text, Source: store.MemoryFromMember, AuthorID: member}
	if p.ID != "" {
		return s.reviseRule(ctx, method, actor, run, workspace, p, v)
	}
	item := &store.KnowledgeItem{Type: store.KnowledgeRule, Directive: p.Directive, WorkspaceID: workspace,
		ScopeKind: store.KnowledgeScope(p.Scope), ScopeRef: p.ScopeRef, ExpiresAt: p.ExpiresAt}
	if item.ScopeKind == "" {
		item.ScopeKind = store.KnowledgeScopeWorkspace
	}
	if err = checkExpiry(method, p.Directive, p.ExpiresAt); err != nil {
		return protocol.KnowledgeItemResult{}, err
	}
	if err = s.checkScope(ctx, method, actor, run, item); err != nil {
		return protocol.KnowledgeItemResult{}, err
	}
	if run != nil {
		s.agentWrites.Lock()
		defer s.agentWrites.Unlock()
		written, countErr := s.cfg.Store.CountAgentNotesByRun(ctx, run.ID)
		if countErr != nil {
			return protocol.KnowledgeItemResult{}, fail(method, countErr)
		}
		if written >= protocol.MemoryMaxAgentNotesPerRun {
			return protocol.KnowledgeItemResult{}, &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
				"%s: session %s already wrote %d notes and items, the most one session may write; ask a member to write more (knowledge.write, docs/knowledge.md)",
				method, run.ID, written)}
		}
		v.Source, v.RunID, v.Harness, v.Model = store.MemoryFromAgent, run.ID, run.Harness, run.Model
	}
	item.Current = v
	if err = s.cfg.Store.CreateKnowledge(ctx, item); err != nil {
		return protocol.KnowledgeItemResult{}, fail(method, err)
	}
	if run == nil && method == protocol.MethodKnowledgeWrite && s.mayActivate(ctx, method, actor, item) == nil {
		active, err := s.cfg.Store.ActivateKnowledge(ctx, workspace, item.ID, item.Version, member)
		if err != nil {
			return protocol.KnowledgeItemResult{}, fail(method, fmt.Errorf("%s is stored as a proposal but not made active: %w", item.ID, err))
		}
		item = active
	}
	return protocol.KnowledgeItemResult{Item: protocol.KnowledgeItemFromStore(item)}, nil
}

// vetText trims a rule's text and refuses it when empty, too long, or
// holding a NUL byte, a secret or a pack tag.
func vetText(method, text string) (string, error) {
	text = strings.TrimSpace(text)
	switch {
	case text == "":
		return "", invalid(method, "text is required")
	case len(text) > store.KnowledgeMaxRuleBodyBytes:
		return "", invalid(method, fmt.Sprintf("text is %d bytes; a rule holds at most %d", len(text), store.KnowledgeMaxRuleBodyBytes))
	}
	return text, vetStored(method, "text", text)
}

// vetStored refuses free text an item keeps, its field named field, when
// it holds a NUL byte, a secret or a pack tag.
func vetStored(method, field, text string) error {
	if strings.ContainsRune(text, 0) {
		return invalid(method, field+" contains a NUL byte; an item cannot hold one")
	}
	if hits := secretscan.Scan("", []byte(text)); len(hits) > 0 {
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
			"%s: rejected, gitleaks rule %s at %s of %s; remove the secret and retry", method, hits[0].Kind, hits[0].Location, field)}
	}
	if tag := packTag.FindString(text); tag != "" {
		return &protocol.Error{Code: protocol.CodeDenied,
			Message: fmt.Sprintf("%s: rejected, %s cannot contain %s; remove it and retry", method, field, tag)}
	}
	return nil
}

// checkExpiry refuses a directive without an expiry within 24 hours, and an
// expiry on a rule that is not a directive.
func checkExpiry(method string, directive bool, expires *time.Time) error {
	now := time.Now()
	switch {
	case !directive && expires != nil:
		return invalid(method, "only a directive expires")
	case directive && (expires == nil || !expires.After(now) || expires.After(now.Add(store.KnowledgeDirectiveMaxLife))):
		return invalid(method, fmt.Sprintf("a directive expires within %s from now", store.KnowledgeDirectiveMaxLife))
	}
	return nil
}

// checkScope fills and checks a new rule's scope. A session's rule is for
// the workspace, a repository, paths, itself or its owner; a member names
// any session of the workspace they reach, or any member.
func (s *Service) checkScope(ctx context.Context, method string, actor *domain.Member, run *domain.Run, item *store.KnowledgeItem) error {
	if err := vetStored(method, "scope_ref", item.ScopeRef); err != nil {
		return err
	}
	switch item.ScopeKind {
	case store.KnowledgeScopeMember:
		switch {
		case run != nil && item.ScopeRef != "" && item.ScopeRef != string(run.MemberID):
			return invalid(method, "a session's member-scope rule is for its owner")
		case run != nil:
			item.ScopeRef = string(run.MemberID)
		case item.ScopeRef == "":
			item.ScopeRef = string(actor.ID)
		}
	case store.KnowledgeScopeRun:
		switch {
		case run != nil && item.ScopeRef != "" && item.ScopeRef != string(run.ID):
			return invalid(method, "a session's run-scope rule is for that session")
		case run != nil:
			item.ScopeRef = string(run.ID)
		case item.ScopeRef == "":
			return invalid(method, "a run-scope rule names its session")
		default:
			r, err := s.cfg.Store.GetRun(ctx, domain.RunID(item.ScopeRef))
			if err == nil && (r.WorkspaceID != item.WorkspaceID || !reachesRun(actor, r)) {
				err = store.ErrNotFound
			}
			if err != nil {
				return fail(method, fmt.Errorf("session %s: %w", item.ScopeRef, err))
			}
		}
	case store.KnowledgeScopePath:
		for _, glob := range strings.Split(item.ScopeRef, "\n") {
			if strings.TrimSpace(glob) == "" {
				return invalid(method, "a path-scope rule names one glob per line, none empty")
			}
			if err := checkGlob(glob); err != nil {
				return invalid(method, err.Error())
			}
		}
	case store.KnowledgeScopeRepository:
		if strings.TrimSpace(item.ScopeRef) == "" {
			return invalid(method, "a repository-scope rule names its repository")
		}
	case store.KnowledgeScopeWorkspace:
		if item.ScopeRef != "" {
			return invalid(method, "a workspace-scope rule names nothing; drop scope_ref")
		}
	default:
		return invalid(method, fmt.Sprintf("scope must be workspace, repository, path, member or run; got %q", item.ScopeKind))
	}
	return nil
}

// reachesRun is whether actor reaches every workspace run mounts, as acting
// on the run requires.
func reachesRun(actor *domain.Member, run *domain.Run) bool {
	reach := permissions.ActorOf(actor)
	if !reach.Reaches(run.WorkspaceID) {
		return false
	}
	for _, repo := range run.Extras {
		if !reach.Reaches(repo.WorkspaceID) {
			return false
		}
	}
	return true
}

// reviseRule stores v as rule p.ID's next version: from a person who may
// make it active, approved by them; for a proposal also from its author.
func (s *Service) reviseRule(ctx context.Context, method string, actor *domain.Member, run *domain.Run, workspace domain.WorkspaceID, p protocol.KnowledgeWriteParams, v store.KnowledgeVersion) (protocol.KnowledgeItemResult, error) {
	switch {
	case run != nil:
		return protocol.KnowledgeItemResult{}, &protocol.Error{Code: protocol.CodeDenied,
			Message: method + ": a session cannot edit a rule; write a new proposal"}
	case p.Scope != "" || p.ScopeRef != "" || p.Directive || p.ExpiresAt != nil:
		return protocol.KnowledgeItemResult{}, invalid(method, "an edit changes only the text; supersede an active directive to change its expiry; for a proposal, withdraw it and propose again with the new expiry; to change the scope, write a new rule and withdraw this one")
	case p.ExpectedVersion <= 0:
		return protocol.KnowledgeItemResult{}, invalid(method, "an edit names the version it replaces (expected_version)")
	}
	item, _, err := s.readItem(ctx, method, actor.ID, "", string(workspace), p.ID)
	if err != nil {
		return protocol.KnowledgeItemResult{}, err
	}
	if item.Type != store.KnowledgeRule {
		return protocol.KnowledgeItemResult{}, invalid(method, fmt.Sprintf("%s is a %s, not a rule", item.ID, item.Type))
	}
	var approver domain.MemberID
	may := s.mayActivate(ctx, method, actor, item)
	switch {
	case item.State == store.KnowledgeActive && method == protocol.MethodKnowledgePropose:
		return protocol.KnowledgeItemResult{}, &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
			"%s: %s is active, and a proposal never changes an active rule; propose a new rule, or edit it with knowledge.write", method, item.ID)}
	case item.State == store.KnowledgeActive && may != nil:
		return protocol.KnowledgeItemResult{}, may
	case item.State == store.KnowledgeActive:
		approver = actor.ID
	case may != nil && item.OwnerID != actor.ID:
		return protocol.KnowledgeItemResult{}, may
	}
	revised, err := s.cfg.Store.ReviseKnowledge(ctx, workspace, item.ID, p.ExpectedVersion, v, approver)
	if err != nil {
		return protocol.KnowledgeItemResult{}, fail(method, err)
	}
	return protocol.KnowledgeItemResult{Item: protocol.KnowledgeItemFromStore(revised)}, nil
}

// mayActivate is nil when actor may make rule item active (decision 1 of
// the knowledge layer plan): an admin of its workspace for any scope, its
// member for a member scope, its session's owner for a run scope. Its
// refusal names what method does to item and the call that does it.
func (s *Service) mayActivate(ctx context.Context, method string, actor *domain.Member, item *store.KnowledgeItem) error {
	if adminIn(actor, item.WorkspaceID) {
		return nil
	}
	does, done, cmd := "makes it active", "made active", "knowledge.activate "+item.ID+" at the version reviewed"
	switch {
	case method == protocol.MethodKnowledgeWrite || method == protocol.MethodKnowledgePropose:
		does, done, cmd = "edits it", "edited", "knowledge.write "+item.ID+" with expected_version"
	case method == protocol.MethodKnowledgeSupersede:
		does, done, cmd = "supersedes it", "superseded", "knowledge.supersede "+item.ID
	case method == protocol.MethodKnowledgeInvalidate && item.State == store.KnowledgeProposed:
		does, done, cmd = "rejects it", "rejected", "knowledge.invalidate "+item.ID
	case method == protocol.MethodKnowledgeInvalidate:
		does, done, cmd = "withdraws it", "withdrawn", "knowledge.invalidate "+item.ID
	case method == protocol.MethodKnowledgeRestore:
		does, done, cmd = "restores it", "restored", "knowledge.restore "+item.ID
	}
	cmd += ", docs/knowledge.md"
	switch item.ScopeKind {
	case store.KnowledgeScopeMember:
		if item.ScopeRef == string(actor.ID) {
			return nil
		}
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
			"%s: permission denied: a member-scope rule for %s is %s by them or a workspace admin (%s)", method, item.ScopeRef, done, cmd)}
	case store.KnowledgeScopeRun:
		r, err := s.cfg.Store.GetRun(ctx, domain.RunID(item.ScopeRef))
		if err == nil && r.MemberID == actor.ID {
			return nil
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return fail(method, err)
		}
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
			"%s: permission denied: a rule for session %s is %s by its owner or a workspace admin (%s)", method, item.ScopeRef, done, cmd)}
	}
	role, _ := permissions.ActorOf(actor).RoleIn(item.WorkspaceID)
	return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
		"%s: permission denied: a %s may propose a %s rule; a workspace admin %s (%s)", method, role, item.ScopeKind, does, cmd)}
}

// changeRule reads rule id for member with push permission and lets may
// decide whether they may change it.
func (s *Service) changeRule(ctx context.Context, method string, member domain.MemberID, workspace, id string, may func(*domain.Member, *store.KnowledgeItem) error) (*store.KnowledgeItem, error) {
	actor, err := s.authorize(ctx, member, domain.WorkspaceID(workspace))
	if err != nil {
		return nil, fail(method, err)
	}
	item, _, err := s.readItem(ctx, method, member, "", workspace, id)
	if err != nil {
		return nil, err
	}
	if item.Type != store.KnowledgeRule {
		return nil, invalid(method, fmt.Sprintf("%s is a %s, not a rule", item.ID, item.Type))
	}
	return item, may(actor, item)
}

// KnowledgeActivate makes a proposed rule active at the version member
// reviewed.
func (s *Service) KnowledgeActivate(ctx context.Context, member domain.MemberID, p protocol.KnowledgeActivateParams) (protocol.KnowledgeItemResult, error) {
	const method = protocol.MethodKnowledgeActivate
	item, err := s.changeRule(ctx, method, member, p.WorkspaceID, p.ID, func(actor *domain.Member, item *store.KnowledgeItem) error {
		return s.mayActivate(ctx, method, actor, item)
	})
	if err != nil {
		return protocol.KnowledgeItemResult{}, err
	}
	if p.Version <= 0 {
		return protocol.KnowledgeItemResult{}, invalid(method, fmt.Sprintf("version is the one you reviewed; %s is at v%d", item.ID, item.Version))
	}
	if item, err = s.cfg.Store.ActivateKnowledge(ctx, item.WorkspaceID, item.ID, p.Version, member); err != nil {
		return protocol.KnowledgeItemResult{}, fail(method, err)
	}
	return protocol.KnowledgeItemResult{Item: protocol.KnowledgeItemFromStore(item)}, nil
}

// KnowledgeSupersede replaces an active rule with a new one in its scope,
// active at once, for a member who may make that scope active.
func (s *Service) KnowledgeSupersede(ctx context.Context, member domain.MemberID, p protocol.KnowledgeSupersedeParams) (protocol.KnowledgeSupersedeResult, error) {
	const method = protocol.MethodKnowledgeSupersede
	old, err := s.changeRule(ctx, method, member, p.WorkspaceID, p.ID, func(actor *domain.Member, item *store.KnowledgeItem) error {
		return s.mayActivate(ctx, method, actor, item)
	})
	if err != nil {
		return protocol.KnowledgeSupersedeResult{}, err
	}
	text, err := vetText(method, p.Text)
	if err != nil {
		return protocol.KnowledgeSupersedeResult{}, err
	}
	if err = checkExpiry(method, p.Directive, p.ExpiresAt); err != nil {
		return protocol.KnowledgeSupersedeResult{}, err
	}
	next := &store.KnowledgeItem{Type: old.Type, Directive: p.Directive, WorkspaceID: old.WorkspaceID, ScopeKind: old.ScopeKind,
		ScopeRef: old.ScopeRef, ExpiresAt: p.ExpiresAt, Current: store.KnowledgeVersion{Body: text, Source: store.MemoryFromMember, AuthorID: member}}
	if old, err = s.cfg.Store.SupersedeKnowledge(ctx, old.WorkspaceID, old.ID, next, member); err != nil {
		return protocol.KnowledgeSupersedeResult{}, fail(method, err)
	}
	return protocol.KnowledgeSupersedeResult{Item: protocol.KnowledgeItemFromStore(next), Superseded: protocol.KnowledgeItemFromStore(old)}, nil
}

// KnowledgeInvalidate withdraws an active rule, or rejects a proposal,
// keeping its versions: for a member who may make it active now, or a
// proposal's author.
func (s *Service) KnowledgeInvalidate(ctx context.Context, member domain.MemberID, p protocol.KnowledgeInvalidateParams) (protocol.KnowledgeItemResult, error) {
	const method = protocol.MethodKnowledgeInvalidate
	item, err := s.changeRule(ctx, method, member, p.WorkspaceID, p.ID, func(actor *domain.Member, item *store.KnowledgeItem) error {
		if item.State == store.KnowledgeProposed && item.OwnerID == actor.ID {
			return nil
		}
		return s.mayActivate(ctx, method, actor, item)
	})
	if err != nil {
		return protocol.KnowledgeItemResult{}, err
	}
	reason := strings.TrimSpace(p.Reason)
	if err = vetStored(method, "reason", reason); err != nil {
		return protocol.KnowledgeItemResult{}, err
	}
	if item, err = s.cfg.Store.InvalidateKnowledge(ctx, item.WorkspaceID, item.ID, item.State, item.OwnerID, member, reason); err != nil {
		return protocol.KnowledgeItemResult{}, fail(method, err)
	}
	return protocol.KnowledgeItemResult{Item: protocol.KnowledgeItemFromStore(item)}, nil
}

// KnowledgeRestore brings back a withdrawn or expired rule for a member
// who may make it active.
func (s *Service) KnowledgeRestore(ctx context.Context, member domain.MemberID, p protocol.KnowledgeRestoreParams) (protocol.KnowledgeItemResult, error) {
	const method = protocol.MethodKnowledgeRestore
	item, err := s.changeRule(ctx, method, member, p.WorkspaceID, p.ID, func(actor *domain.Member, item *store.KnowledgeItem) error {
		return s.mayActivate(ctx, method, actor, item)
	})
	if err != nil {
		return protocol.KnowledgeItemResult{}, err
	}
	if item, err = s.cfg.Store.RestoreKnowledge(ctx, item.WorkspaceID, item.ID, member); err != nil {
		return protocol.KnowledgeItemResult{}, fail(method, err)
	}
	return protocol.KnowledgeItemResult{Item: protocol.KnowledgeItemFromStore(item)}, nil
}

// handleKnowledge answers run's agent: it reads as its owner, sees only
// its own proposals, and every rule it writes is a proposal.
func (s *Service) handleKnowledge(ctx context.Context, run *domain.Run, method string, params json.RawMessage) (any, error) {
	workspace := string(run.WorkspaceID)
	switch method {
	case protocol.MethodKnowledgeList:
		p, err := decode[protocol.KnowledgeListParams](method, params)
		if err != nil {
			return nil, err
		}
		p.WorkspaceID = workspace
		return s.knowledgeList(ctx, run.MemberID, run.ID, p)
	case protocol.MethodKnowledgeSearch:
		p, err := decode[protocol.KnowledgeSearchParams](method, params)
		if err != nil {
			return nil, err
		}
		p.WorkspaceID = workspace
		return s.knowledgeSearch(ctx, run.MemberID, run.ID, p)
	case protocol.MethodKnowledgeShow:
		p, err := decode[protocol.KnowledgeShowParams](method, params)
		if err != nil {
			return nil, err
		}
		p.WorkspaceID = workspace
		return s.knowledgeShow(ctx, run.MemberID, run.ID, p)
	case protocol.MethodKnowledgeWrite, protocol.MethodKnowledgePropose:
		p, err := decode[protocol.KnowledgeWriteParams](method, params)
		if err != nil {
			return nil, err
		}
		p.WorkspaceID = workspace
		return s.knowledgeWrite(ctx, method, run.MemberID, run, p)
	}
	return nil, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "method not found: " + method}
}
