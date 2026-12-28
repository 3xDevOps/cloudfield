package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/memberrule"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// RuleGate is what the narrowing gate reads: the member's enforced
// narrowings, the workspaces a launch names, and where it counts a match;
// and the names a rule request's sentence shows.
type RuleGate interface {
	memberrule.NameReader
	EnforcedNarrowings(ctx context.Context, member domain.MemberID, now time.Time) ([]store.MemberRule, error)
	ListMemberRules(ctx context.Context, member domain.MemberID, q store.RuleList) ([]store.MemberRule, error)
	CountRuleApplied(ctx context.Context, member domain.MemberID, id string, at time.Time) error
	GetMemberRule(ctx context.Context, member domain.MemberID, id string) (*store.MemberRule, error)
	GetWorkspace(ctx context.Context, id domain.WorkspaceID) (*domain.Workspace, error)
	GetWatch(ctx context.Context, id string) (*store.Watch, error)
}

// RunSnapshots reads a session's changed paths from every checkout at
// call time. Satisfied by *gitengine.Engine.
type RunSnapshots interface {
	SnapshotRun(ctx context.Context, run *domain.Run) ([]events.RunDiffPayload, error)
}

// narrowed is the rule that turns a call into a card.
type narrowed struct {
	protocol.AssistantAskedBy
}

// narrowing finds the member's enforced narrowing that covers call c, read
// from the store on every call. A rule or fact that cannot be read covers
// the call, with the error.
func (s *Service) narrowing(ctx context.Context, m *member, c *protocol.AssistantConfirmation) *narrowed {
	if s.cfg.Rules == nil || s.cfg.MemoryNeverOn {
		return nil
	}
	now := time.Now().UTC()
	rules, err := s.cfg.Rules.EnforcedNarrowings(ctx, m.id, now)
	if err != nil {
		return &narrowed{protocol.AssistantAskedBy{Error: err.Error()}}
	}
	over, err := s.overflowRules(ctx, m)
	if err != nil {
		return &narrowed{protocol.AssistantAskedBy{Error: err.Error()}}
	}
	if len(rules)+len(over) == 0 {
		return nil
	}
	in, err := s.ruleInput(ctx, c)
	var facts memberrule.Facts
	if err == nil {
		facts, err = memberrule.FactsFor(c.Method, true, c.Params, in)
	}
	if errors.Is(err, memberrule.ErrNotGated) {
		if !slices.Contains(grant.RuleMethods, c.Method) {
			return nil
		}
		// A call an approval rule can pass with no capability of its own
		// (env.save) names no session or workspace: only a rule with no
		// predicate over every workspace covers it.
		facts, err = memberrule.Facts{NoSession: true}, nil
	}
	if err != nil {
		return &narrowed{protocol.AssistantAskedBy{Error: err.Error()}}
	}
	cands := make([]gateRule, 0, len(rules))
	for _, r := range rules {
		p, perr := memberrule.ParsePredicate(r.Predicate)
		if perr != nil {
			return &narrowed{protocol.AssistantAskedBy{RuleID: r.ID, Error: fmt.Sprintf("rule %s: %v", r.ID, perr)}}
		}
		cands = append(cands, gateRule{row: r, rule: memberrule.Rule{Workspace: string(r.Workspace), WorkID: string(r.WorkID), Predicate: p}})
	}
	for _, r := range over {
		cands = append(cands, gateRule{row: r, rule: memberrule.Rule{Workspace: string(r.Workspace), WorkID: string(r.WorkID)}, overflow: true})
	}
	if slices.ContainsFunc(cands, func(g gateRule) bool { return g.coversBarPaths(facts) }) {
		in.Paths = s.freshPaths(ctx, in.Run)
		if facts, err = memberrule.FactsFor(c.Method, true, c.Params, in); err != nil {
			return &narrowed{protocol.AssistantAskedBy{Error: err.Error()}}
		}
	}
	var hit []gateRule
	for _, g := range cands {
		if memberrule.Match(g.rule, facts) {
			hit = append(hit, g)
		}
	}
	if len(hit) == 0 {
		return nil
	}
	slices.SortStableFunc(hit, func(a, b gateRule) int {
		return cmp.Or(cmp.Compare(a.breadth(), b.breadth()), cmp.Compare(b.facts(), a.facts()), b.row.CreatedAt.Compare(a.row.CreatedAt))
	})
	g := hit[0]
	n := &narrowed{protocol.AssistantAskedBy{RuleID: g.row.ID, Overflow: g.overflow}}
	if len(g.rule.Predicate.PathGlob) > 0 && in.Paths.Err != nil {
		n.Error, n.PathRead = in.Paths.Err.Error(), true
	}
	return n
}

type gateRule struct {
	row  store.MemberRule
	rule memberrule.Rule
	// overflow is a judged rule the live context has not loaded: it holds
	// every call in its scope.
	overflow bool
}

// overflowRules are the member's active judged rules, not from a
// preference, that the live session's loaded set does not hold: what its
// MEMORY.md carried and its change blocks showed since. A session with no
// MEMORY.md holds none.
func (s *Service) overflowRules(ctx context.Context, m *member) ([]store.MemberRule, error) {
	live := m.live()
	if live == nil || live.memory == nil {
		return nil, nil
	}
	active, err := s.cfg.Rules.ListMemberRules(ctx, m.id, store.RuleList{View: "active"})
	if err != nil {
		return nil, err
	}
	var out []store.MemberRule
	for _, r := range active {
		if r.State == "active" && r.Enforcement == protocol.MemberRuleJudged && !r.FromPreference && !r.Held && !live.memory.Loaded(r.ID) {
			out = append(out, r)
		}
	}
	return out, nil
}

// coversBarPaths reports whether g is a path rule that covers the call as
// far as every fact but the changed paths goes.
func (g gateRule) coversBarPaths(f memberrule.Facts) bool {
	if len(g.rule.Predicate.PathGlob) == 0 || f.NoSession {
		return false
	}
	r := g.rule
	r.Predicate.PathGlob = nil
	return memberrule.Match(r, f)
}

// breadth orders scopes narrowest first: one session tree, one workspace,
// then every workspace.
func (g gateRule) breadth() int {
	switch {
	case g.rule.WorkID != "":
		return 0
	case g.rule.Workspace != "":
		return 1
	}
	return 2
}

func (g gateRule) facts() int {
	p := g.rule.Predicate
	n := len(p.PathGlob)
	for _, set := range []bool{p.Capability != "", p.Repo != "", p.Branch != ""} {
		if set {
			n++
		}
	}
	return n
}

// ruleInput reads what the server knows of the session or launch c names.
func (s *Service) ruleInput(ctx context.Context, c *protocol.AssistantConfirmation) (memberrule.Input, error) {
	var p struct {
		RunID       string `json:"run_id"`
		QuestionID  string `json:"question_id"`
		WorkspaceID string `json:"workspace_id"`
		WatchID     string `json:"watch_id"`
		Target      struct {
			RunID string `json:"run_id"`
		} `json:"target"`
	}
	if len(c.Params) > 0 {
		if err := json.Unmarshal(c.Params, &p); err != nil {
			return memberrule.Input{}, fmt.Errorf("%s: read params: %w", c.Method, err)
		}
	}
	switch c.Method {
	case protocol.MethodRunLaunch, protocol.MethodTemplateLaunch:
		ws, err := s.cfg.Rules.GetWorkspace(ctx, domain.WorkspaceID(p.WorkspaceID))
		if err != nil {
			return memberrule.Input{}, fmt.Errorf("read workspace %s: %w", p.WorkspaceID, err)
		}
		return memberrule.Input{LaunchBase: ws.BaseBranch}, nil
	case protocol.MethodQuestionAnswer:
		q, err := s.cfg.Store.QuestionByID(ctx, p.QuestionID)
		if err != nil {
			return memberrule.Input{}, fmt.Errorf("read question %s: %w", p.QuestionID, err)
		}
		p.RunID = string(q.RunID)
	case protocol.MethodWatchCreate:
		p.RunID = p.Target.RunID
	case protocol.MethodWatchUpdate:
		w, err := s.cfg.Rules.GetWatch(ctx, p.WatchID)
		if err != nil {
			return memberrule.Input{}, fmt.Errorf("read watch %s: %w", p.WatchID, err)
		}
		p.RunID = string(w.RunID)
	}
	if _, ok := memberrule.GatedCapability(c.Method); !ok {
		return memberrule.Input{}, memberrule.ErrNotGated
	}
	run, err := s.cfg.Store.GetRun(ctx, domain.RunID(p.RunID))
	if err != nil {
		return memberrule.Input{}, fmt.Errorf("read session %s: %w", p.RunID, err)
	}
	return memberrule.Input{Run: run, Paths: memberrule.Paths{Missing: true}}, nil
}

// freshPaths reads run's changed paths from every checkout now; a read
// that fails leaves the paths unknown.
func (s *Service) freshPaths(ctx context.Context, run *domain.Run) memberrule.Paths {
	if s.cfg.Snapshots == nil {
		return memberrule.Paths{Err: errors.New("the session's checkouts cannot be read on this server")}
	}
	snaps, err := s.cfg.Snapshots.SnapshotRun(ctx, run)
	if err != nil {
		return memberrule.Paths{Err: err}
	}
	var out memberrule.Paths
	for _, snap := range snaps {
		out.Truncated = out.Truncated || snap.Truncated
		for _, f := range snap.Files {
			out.Files = append(out.Files, f.Path)
		}
	}
	return out
}

// countNarrowed records that n's rule held a call; a count that fails is
// logged by the caller and decides nothing.
func (s *Service) countNarrowed(ctx context.Context, m *member, n *narrowed) error {
	if n == nil || n.RuleID == "" || n.Overflow || n.Error != "" && !n.PathRead {
		return nil
	}
	return s.cfg.Rules.CountRuleApplied(ctx, m.id, n.RuleID, time.Now().UTC())
}

// fillAskedBy reads the words of the rule that made c a card as it is
// served, so the card itself never holds them and a Forget leaves no copy,
// and writes the card's line from them.
func (s *Service) fillAskedBy(ctx context.Context, member domain.MemberID, c *protocol.AssistantConfirmation) {
	a := c.AskedBy
	if a == nil {
		return
	}
	var readErr error
	if a.RuleID != "" && s.cfg.Rules != nil {
		r, err := s.cfg.Rules.GetMemberRule(ctx, member, a.RuleID)
		switch {
		case err == nil:
			a.Words, a.Held = r.Words, r.Held
		case !errors.Is(err, store.ErrNotFound):
			readErr = err
		}
	}
	a.Line = askedByLine(*a, readErr)
}

// askedByLine is the card's line naming what made the call wait; a rule
// whose words are gone and that holds nothing has none.
func askedByLine(a protocol.AssistantAskedBy, readErr error) string {
	switch {
	case a.Error != "" && !a.PathRead:
		return "Asked because your rules could not be read: " + a.Error
	case readErr != nil:
		return "Asked because your rules could not be read: " + readErr.Error()
	case a.Held:
		return "Asked because of a restriction you kept"
	case a.Words == "":
		return ""
	case a.PathRead:
		return `Asked because your rule "` + a.Words + `" needs the session's changed files, and they could not be read: ` + a.Error
	case a.Overflow:
		return `Asked because your rule "` + a.Words + `" did not fit in what I load. Review your rules on the Rules page in Settings.`
	}
	return `Asked because of your rule: "` + a.Words + `"`
}
