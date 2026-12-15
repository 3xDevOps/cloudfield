package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

// accessTiers are the methods the assistant reaches only while the
// server's assistant-access option is on, by the bridge, the raw socket or
// an approved card.
var accessTiers = map[string]string{
	protocol.MethodWorkspaceAccessList:   tierRead,
	protocol.MethodGrantGet:              tierRead,
	protocol.MethodCeilingGet:            tierRead,
	protocol.MethodNotifyPrefsGet:        tierRead,
	protocol.MethodSlackStatus:           tierRead,
	protocol.MethodConnectorList:         tierRead,
	protocol.MethodAgentLoginList:        tierRead,
	protocol.MethodMemberDeviceList:      tierRead,
	protocol.MethodConfigRoots:           tierRead,
	protocol.MethodConfigTree:            tierRead,
	protocol.MethodMemoryBrief:           tierRead,
	protocol.MethodWorkspaceMirrorStatus: tierRead,

	protocol.MethodLinearStatus: tierRead,
	protocol.MethodLinearTeams:  tierRead,
	protocol.MethodLinearIssues: tierRead,
	protocol.MethodLinearIssue:  tierRead,
}

// fields is, per method of accessTiers, its params type and what
// secretscreen.Reply keeps of its reply: the fields the assistant
// receives, and where it names files. A method without an entry returns
// nothing.
var fields = map[string]secretscreen.Shape{
	protocol.MethodWorkspaceAccessList: {Params: protocol.WorkspaceAccessParams{}, Fields: []string{"workspace_id", "owner_member_id", "grants"}},
	protocol.MethodGrantGet:            {Params: protocol.GrantWorkspaceParams{}, Fields: []string{"grant", "ceiling", "pause"}},
	protocol.MethodCeilingGet:          {Params: protocol.GrantWorkspaceParams{}, Fields: []string{"ceiling"}},
	protocol.MethodNotifyPrefsGet:      {Fields: []string{"push", "level", "digest", "quiet_hours", "destinations"}},
	protocol.MethodSlackStatus:         {Fields: []string{"configured", "connected", "bot", "team", "error", "link"}},
	protocol.MethodConnectorList: {Fields: []string{"connectors[].id", "connectors[].client_name", "connectors[].redirect_host", "connectors[].resource",
		"connectors[].scopes", "connectors[].created_at", "connectors[].last_used_at", "connectors[].notice", "url", "sign_in"}},
	protocol.MethodAgentLoginList: {Params: protocol.AgentLoginParams{}, Fields: []string{"agent", "logins", "sign_in", "share_new", "added_refused"}},
	protocol.MethodMemberDeviceList: {Fields: []string{"devices[].id", "devices[].member_id", "devices[].provider", "devices[].account", "devices[].label",
		"devices[].status", "devices[].created_at", "devices[].last_seen_at", "devices[].approved_by"}},
	protocol.MethodConfigRoots: {Fields: []string{"roots[].harness", "roots[].display_name", "roots[].path"},
		Files: secretscreen.Files{List: "roots", Keys: []string{"path"}}},
	protocol.MethodConfigTree: {Params: protocol.ConfigTreeParams{}, Fields: []string{"entries"},
		Files: secretscreen.Files{List: "entries", Keys: []string{"name"}, Dir: "path"}},
	protocol.MethodMemoryBrief: {Params: protocol.MemoryBriefParams{}, Fields: []string{"text", "context"}},
	protocol.MethodWorkspaceMirrorStatus: {Params: protocol.WorkspaceMirrorParams{}, Fields: []string{"enabled", "source_url", "branch", "auth", "status",
		"observed_commit", "accepted_commit", "last_error", "updated_at", "last_attempt_at", "last_success_at", "warning"}},

	protocol.MethodLinearStatus: {Fields: []string{"connected", "name", "organization", "url_key"}},
	protocol.MethodLinearTeams:  {Fields: []string{"teams"}},
	protocol.MethodLinearIssues: {Params: protocol.LinearIssuesParams{}, Fields: []string{"issues"}},
	protocol.MethodLinearIssue: {Params: protocol.LinearIssueParams{}, Fields: []string{"identifier", "title", "url", "state", "team", "assignee",
		"updated_at"}},
}

// tier is method's tier and whether the socket serves it: tiers always,
// accessTiers only with Access.
func (s *Server) tier(method string) (string, bool) {
	if tier, ok := tiers[method]; ok {
		return tier, true
	}
	tier, ok := accessTiers[method]
	return tier, ok && s.Access
}

// Reachable refuses a method the socket does not serve, as dispatch does,
// for a call that runs outside dispatch, such as an approved card's.
func (s *Server) Reachable(method string) *protocol.Error {
	if _, ok := s.tier(method); ok {
		return nil
	}
	return &protocol.Error{Code: protocol.CodeMethodNotFound, Message: fmt.Sprintf(
		"method not found: %s; allowed methods: %s", method, strings.Join(s.allowedMethods(), ", "))}
}

func (s *Server) allowedMethods() []string {
	names := slices.Collect(maps.Keys(tiers))
	if s.Access {
		names = slices.AppendSeq(names, maps.Keys(accessTiers))
	}
	slices.Sort(names)
	return names
}

func (s *Server) marked(ctx context.Context) bool {
	return s.Marked != nil && s.Marked(ctx)
}

func (s *Server) refuseAccess(method string) *protocol.Error {
	if s.RefuseAccess == nil {
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + " needs a turn the member started"}
	}
	return s.RefuseAccess(method)
}

// accessShape is what the screen keeps of method's reply, for a method of
// accessTiers, which is screened whatever its tier.
func accessShape(method string) (secretscreen.Shape, bool) {
	if _, ok := accessTiers[method]; !ok {
		return secretscreen.Shape{}, false
	}
	return fields[method], true
}

func screenError(method string, err error) *protocol.Error {
	code := protocol.CodeInternal
	switch {
	case errors.Is(err, secretscreen.ErrCredentialFile):
		code = protocol.CodeDenied
	case errors.Is(err, secretscreen.ErrParams):
		code = protocol.CodeInvalidParams
	}
	return &protocol.Error{Code: code, Message: method + ": " + err.Error()}
}

// screenReply is what leaves the socket of a call of accessTiers: its
// result through the screen, or its error through the text rule, without
// the error's data. received reports whether that holds text the call
// returned, which a reply the screen refused does not.
func screenReply(method string, shape secretscreen.Shape, params, result json.RawMessage, rpcErr *protocol.Error) (_ json.RawMessage, _ *protocol.Error, received bool) {
	if rpcErr != nil {
		return nil, &protocol.Error{Code: rpcErr.Code, Message: secretscreen.Text(rpcErr.Message)}, true
	}
	result, err := secretscreen.Reply(shape, params, result)
	if err != nil {
		return nil, screenError(method, err), false
	}
	return result, nil, true
}

// AccessMethodForTest adds method to accessTiers, confirmed or a read, and
// its shape to fields, until restore: no method is behind the option yet.
func AccessMethodForTest(method string, confirmed bool, shape secretscreen.Shape) (restore func()) {
	tier := tierRead
	if confirmed {
		tier = tierConfirmed
	}
	accessTiers[method], fields[method] = tier, shape
	return func() {
		delete(accessTiers, method)
		delete(fields, method)
	}
}
