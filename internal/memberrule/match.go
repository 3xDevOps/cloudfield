package memberrule

import (
	"encoding/json"
	"errors"
	"path"
	"slices"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// ErrNotGated is a call the gate never sees, so no rule applies to it.
var ErrNotGated = errors.New("no rule applies to this call")

// Paths are a session's changed files as the server read them.
type Paths struct {
	Files []string
	// Truncated is a snapshot that may leave changed paths out.
	Truncated bool
	// Missing is a session with no snapshot.
	Missing bool
	// Err is a read that failed.
	Err error
}

// unknown reports paths that cannot rule a glob out.
func (p Paths) unknown(committed bool) bool {
	return p.Err != nil || p.Truncated || (p.Missing && committed)
}

// Facts are what the server typed about one call, never text the model
// wrote.
type Facts struct {
	Capability string
	// Workspace is the session's workspace, or the launch's.
	Workspace string
	// Root is the root of the session's tree; empty for a launch.
	Root          string
	Workspaces    []string
	Branches      []string
	BranchUnknown bool
	// NoSession is a call that names no session, so it has no changed paths.
	NoSession    bool
	Paths        []string
	PathsUnknown bool
}

// Input is what the server read for a call.
type Input struct {
	// Run is the session the call names; nil for a launch.
	Run *domain.Run
	// LaunchBase is the base branch of a launch's workspace.
	LaunchBase string
	Paths      Paths
}

// FactsFor types the facts of a call of method; confirmed is whether the
// call asks the member, which a pause, resume or watch only does when the
// tool socket raised it.
func FactsFor(method string, confirmed bool, params json.RawMessage, in Input) (Facts, error) {
	c, ok := capabilityOf(method, confirmed)
	if !ok {
		return Facts{}, ErrNotGated
	}
	f := Facts{Capability: c}
	if method == protocol.MethodRunLaunch || method == protocol.MethodTemplateLaunch {
		var p struct {
			WorkspaceID       string   `json:"workspace_id"`
			ExtraWorkspaceIDs []string `json:"extra_workspace_ids"`
			Branch            string   `json:"branch"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return Facts{}, err
		}
		f.Workspace = p.WorkspaceID
		f.Workspaces = append([]string{p.WorkspaceID}, p.ExtraWorkspaceIDs...)
		f.Branches = nonEmpty(p.Branch, in.LaunchBase)
		f.NoSession = true
		return f, nil
	}
	if in.Run == nil {
		return Facts{}, errors.New(method + ": the call names no session")
	}
	r := in.Run
	f.Workspace = string(r.WorkspaceID)
	f.Root = string(r.RootRunID)
	if f.Root == "" {
		f.Root = string(r.ID)
	}
	f.Workspaces = []string{string(r.WorkspaceID)}
	for _, w := range r.ExtraWorkspaces() {
		f.Workspaces = append(f.Workspaces, string(w))
	}
	f.Branches = nonEmpty(r.Branch, r.BaseBranch)
	switch method {
	case protocol.MethodRunPRCreate:
		var p protocol.RunPRCreateParams
		if len(params) > 0 {
			if err := json.Unmarshal(params, &p); err != nil {
				return Facts{}, err
			}
		}
		if p.Target.BaseBranch != "" {
			f.Branches = nonEmpty(r.Branch, p.Target.BaseBranch)
		}
	case protocol.MethodRunPRMerge:
		var p protocol.RunPRMergeParams
		if len(params) > 0 {
			if err := json.Unmarshal(params, &p); err != nil {
				return Facts{}, err
			}
		}
		f.Branches = nonEmpty(r.Branch, p.ExpectedBase)
		f.BranchUnknown = p.ExpectedBase == ""
	}
	f.Paths = in.Paths.Files
	f.PathsUnknown = in.Paths.unknown(r.LastCommit != "")
	return f, nil
}

func nonEmpty(values ...string) []string {
	return slices.DeleteFunc(values, func(s string) bool { return s == "" })
}

// Rule is what the match reads of a stored enforced narrowing.
type Rule struct {
	// Workspace is the rule's scope; empty is every workspace.
	Workspace string
	// WorkID is a root session; empty is all work.
	WorkID    string
	Predicate protocol.MemberRulePredicate
}

// Match reports whether r covers a call with facts f. A fact the predicate
// names that the call lacks does not match, but one the server could not
// read does.
func Match(r Rule, f Facts) bool {
	p := r.Predicate
	switch {
	case r.Workspace != "" && r.Workspace != f.Workspace:
		return false
	case r.WorkID != "" && r.WorkID != f.Root:
		return false
	case p.Capability != "" && p.Capability != f.Capability:
		return false
	case p.Repo != "" && !slices.Contains(f.Workspaces, p.Repo):
		return false
	case p.Branch != "" && !f.BranchUnknown && !slices.ContainsFunc(f.Branches, func(b string) bool {
		ok, _ := path.Match(p.Branch, b)
		return ok
	}):
		return false
	}
	if len(p.PathGlob) == 0 {
		return true
	}
	if f.NoSession {
		return false
	}
	if f.PathsUnknown {
		return true
	}
	for _, file := range f.Paths {
		for _, g := range p.PathGlob {
			if doublestar.MatchUnvalidated(g, file) {
				return true
			}
		}
	}
	return false
}
