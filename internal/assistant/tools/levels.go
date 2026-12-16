package tools

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/contextlevel"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// Source is what a call's reply holds, for a Resolver: a fixed level, the
// sessions whose text it carries, and the authors of its items. The level
// is the lowest of them; a Source with none of them holds server text.
type Source struct {
	Fixed   contextlevel.Level
	Runs    []domain.RunID
	Authors []Author
}

// Author is who wrote one item of a reply: a member in the app, the
// session Run, a connector, or the member's Assistant on Run.
type Author struct {
	Member    domain.MemberID
	Run       domain.RunID
	Connector bool
	Assistant bool
}

// Resolver finds the level of what a Source holds, for member.
type Resolver interface {
	Resolve(ctx context.Context, member domain.MemberID, src Source) (contextlevel.Seen, error)
}

// source is a method's row: what a reply of the call with params holds.
// result is nil for a call that returned an error.
type source func(params, result json.RawMessage) Source

func fixed(l contextlevel.Level) source {
	return func(json.RawMessage, json.RawMessage) Source { return Source{Fixed: l} }
}

var (
	serverText  = fixed(contextlevel.Server)
	outsideText = fixed(contextlevel.Outside)
)

// serverErrors are the methods whose every error the server words itself:
// the socket answers them without calling the server. An error of any
// other method counts as outside text.
var serverErrors = map[string]bool{
	protocol.MethodAssistantDocs:        true,
	protocol.MethodAssistantViewContext: true,
}

// outsideFields are, by method, the fields of a reply that hold text from
// a session's agent, git, Docker, a vendor or another machine: a reply
// with any of them set counts as outside text, and so does a reply of one
// of these methods that is not a JSON object.
var outsideFields = map[string][]string{
	protocol.MethodServerInfo:         {"tailnet_dashboard_error"},
	protocol.MethodAgentList:          {"agents[].login_problem"},
	protocol.MethodAgentModels:        {"models", "default_label", "error"},
	protocol.MethodRunInject:          {"message.failure"},
	protocol.MethodRunRoomPost:        {"message.failure"},
	protocol.MethodRunRoomList:        {"messages[].failure"},
	protocol.MethodRunOptionSet:       {"model", "effort"},
	protocol.MethodServerUpdateStatus: {"notes", "check_error", "error"},
	protocol.MethodServerDisk:         {"docker.error", "containers_error", "warnings"},
	protocol.MethodServerCapacity:     {"disk_error", "last_launch_refusal.text", "last_wake_refusal.text"},
	protocol.MethodSystemStats:        {"containers_error"},
	protocol.MethodHostList:           {"hosts[].release", "hosts[].report"},
	protocol.MethodServerSysboxStatus: {"reason"},
	protocol.MethodSlackStatus:        {"error"},
}

// runDiagnostics are the fields of a session in any reply that hold text
// from its agent's adapter, git, the runtime or a forge rather than the
// session's own words; a failed session's reason may quote any of them.
var runDiagnostics = []string{"model_error", "conversation_error", "wake_error", "sandbox.error", "publish_refusals",
	"checkout_refused", "wait.error"}

// holdsOutside reports whether reply v sets one of paths, each a dotted
// path in which "name[]" steps into every element of a list.
func holdsOutside(v any, paths []string) bool {
	return slices.ContainsFunc(paths, func(p string) bool { return set(v, strings.Split(p, ".")) })
}

func set(v any, path []string) bool {
	if len(path) == 0 {
		switch v := v.(type) {
		case nil:
			return false
		case string:
			return v != ""
		case bool:
			return v
		case float64:
			return v != 0
		case []any:
			return len(v) > 0
		case map[string]any:
			return len(v) > 0
		}
		return true
	}
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	name, list := strings.CutSuffix(path[0], "[]")
	if !list {
		return set(m[name], path[1:])
	}
	items, _ := m[name].([]any)
	return slices.ContainsFunc(items, func(e any) bool { return set(e, path[1:]) })
}

// sessionDiagnostics reports whether a session object anywhere in reply v
// holds one of runDiagnostics, or is a failed session with a reason.
func sessionDiagnostics(v any) bool {
	switch v := v.(type) {
	case []any:
		return slices.ContainsFunc(v, sessionDiagnostics)
	case map[string]any:
		for k, e := range v {
			if slices.Contains(runLists, k) && slices.ContainsFunc(runMaps(e), diagnosed) {
				return true
			}
			if sessionDiagnostics(e) {
				return true
			}
		}
	}
	return false
}

func runMaps(v any) []map[string]any {
	switch v := v.(type) {
	case map[string]any:
		return []map[string]any{v}
	case []any:
		var out []map[string]any
		for _, e := range v {
			out = append(out, runMaps(e)...)
		}
		return out
	}
	return nil
}

func diagnosed(run map[string]any) bool {
	return holdsOutside(run, runDiagnostics) || run["status"] == string(domain.RunFailed) && set(run["reason"], nil)
}

// launchCancel is a cancelled waiting launch; one that had already ended
// otherwise returns the refusal it ended with, which can quote Docker.
func launchCancel(params, result json.RawMessage) Source {
	var r protocol.LaunchWaiting
	if json.Unmarshal(result, &r) != nil || r.State != string(domain.IntentCancelled) && r.Refusal != "" {
		return Source{Fixed: contextlevel.Outside}
	}
	return Source{}
}

// sources is the source row of every method the socket serves. Names and
// labels count as server. A method with no row counts as outside.
var sources = map[string]source{
	protocol.MethodServerInfo:           serverText,
	protocol.MethodRunList:              sessions,
	protocol.MethodRunGet:               sessions,
	protocol.MethodRunCloseCheck:        sessions,
	protocol.MethodRunACPHistory:        sessions,
	protocol.MethodRunACPItem:           sessions,
	protocol.MethodRunReportGet:         sessions,
	protocol.MethodTerminalHistory:      outsideText,
	protocol.MethodWorkspaceList:        serverText,
	protocol.MethodWorkspaceGet:         serverText,
	protocol.MethodWorkspaceTimeline:    timeline,
	protocol.MethodAgentList:            serverText,
	protocol.MethodAgentModels:          serverText,
	protocol.MethodAccountList:          serverText,
	protocol.MethodTemplateList:         fixed(contextlevel.Team),
	protocol.MethodChangesList:          sessions,
	protocol.MethodRunChildren:          sessions,
	protocol.MethodAccountUsage:         serverText,
	protocol.MethodTerminalStatus:       serverText,
	protocol.MethodAssistantDocs:        serverText,
	protocol.MethodAssistantViewContext: viewContext,
	protocol.MethodMemorySearch:         memoryNotes,
	protocol.MethodAttentionList:        attention,
	protocol.MethodInsightsGet:          sessions,
	protocol.MethodCoordMessagesList:    sessions,
	protocol.MethodRunRoomList:          room,
	protocol.MethodRunGitLog:            outsideText,
	protocol.MethodRunGitDiff:           outsideText,
	protocol.MethodRunEvidenceList:      sessions,
	protocol.MethodRunPRStatus:          outsideText,
	protocol.MethodRunPRFeedback:        outsideText,
	protocol.MethodRunOverlaps:          sessions,
	protocol.MethodMemberList:           serverText,
	protocol.MethodMemoryShow:           memoryNotes,
	protocol.MethodAssistantPreferences: fixed(contextlevel.Person),
	protocol.MethodLaunchDefaultsGet:    serverText,
	protocol.MethodWatchList:            watches,
	protocol.MethodWatchGet:             watches,

	protocol.MethodRunLaunch:      sessions,
	protocol.MethodTemplateLaunch: sessions,
	protocol.MethodRunRelaunch:    sessions,
	protocol.MethodRunResume:      sessions,
	protocol.MethodRunInject:      serverText,
	protocol.MethodRunRoomPost:    serverText,
	protocol.MethodRunPRCreate:    outsideText,
	protocol.MethodRunPRMerge:     outsideText,
	protocol.MethodMemoryAdd:      memoryNotes,
	protocol.MethodWatchCreate:    watches,
	protocol.MethodWatchUpdate:    watches,

	protocol.MethodRunPause:          serverText,
	protocol.MethodRunKill:           serverText,
	protocol.MethodRunClose:          sessions,
	protocol.MethodRunDiscard:        serverText,
	protocol.MethodEnvSave:           serverText,
	protocol.MethodRunInputRespond:   serverText,
	protocol.MethodRunModeSwitch:     sessions,
	protocol.MethodRunProtect:        sessions,
	protocol.MethodRunArchive:        sessions,
	protocol.MethodRunHandoff:        serverText,
	protocol.MethodMemoryPin:         memoryNotes,
	protocol.MethodMemoryUnpin:       memoryNotes,
	protocol.MethodAssistantRemember: serverText,
	protocol.MethodAssistantForget:   serverText,
	protocol.MethodLaunchDefaultsSet: serverText,
	protocol.MethodWatchDelete:       serverText,
	protocol.MethodQuestionAnswer:    serverText,

	protocol.MethodFilesTree:           files,
	protocol.MethodFilesRead:           files,
	protocol.MethodFilesFind:           files,
	protocol.MethodRunGitStatus:        sessions,
	protocol.MethodRunEvidenceGet:      sessions,
	protocol.MethodAttentionRequest:    sessions,
	protocol.MethodPresenceRoster:      serverText,
	protocol.MethodRunRoomStatus:       serverText,
	protocol.MethodWorkspaceAccessList: serverText,
	protocol.MethodDevControlStatus:    serverText,
	protocol.MethodServerUpdateStatus:  serverText,
	protocol.MethodServerDisk:          serverText,
	protocol.MethodServerCapacity:      serverText,
	protocol.MethodSystemStats:         serverText,
	protocol.MethodRunHeld:             serverText,
	protocol.MethodHostList:            serverText,
	protocol.MethodServerEdge:          serverText,
	protocol.MethodServerSysboxStatus:  serverText,
	protocol.MethodCostReport:          serverText,
	protocol.MethodBudgetGet:           serverText,
	protocol.MethodAuditList:           serverText,
	protocol.MethodGrantGet:            serverText,
	protocol.MethodCeilingGet:          serverText,
	protocol.MethodNotifyPrefsGet:      serverText,
	protocol.MethodSlackStatus:         serverText,
	protocol.MethodConnectorList:       serverText,
	protocol.MethodAgentLoginList:      serverText,
	protocol.MethodMemberDeviceList:    serverText,
	protocol.MethodLinearStatus:        outsideText,
	protocol.MethodLinearTeams:         outsideText,
	protocol.MethodLinearIssues:        outsideText,
	protocol.MethodLinearIssue:         outsideText,
	protocol.MethodDevTerminalList:     outsideText,
	protocol.MethodDevTerminalOutput:   outsideText,
	protocol.MethodDevTerminalScreen:   outsideText,
	protocol.MethodDevTerminalWait:     outsideText,
	protocol.MethodDevBrowserStatus:    outsideText,
	protocol.MethodDevBrowserPages:     outsideText,
	protocol.MethodDevBrowserConsole:   outsideText,
	protocol.MethodDevBrowserNetwork:   outsideText,
	protocol.MethodDevArtifactList:     outsideText,
	protocol.MethodCaptureImage:        outsideText,
	protocol.MethodPRDetails:           outsideText,
	protocol.MethodPRCheckLog:          outsideText,
	protocol.MethodPRQueue:             outsideText,
	protocol.MethodServerLogTail:       outsideText,

	protocol.MethodQuestionHistory:       outsideText,
	protocol.MethodRunSideList:           outsideText,
	protocol.MethodLaunchWaitingList:     outsideText,
	protocol.MethodScheduleList:          outsideText,
	protocol.MethodMemoryBrief:           outsideText,
	protocol.MethodWorkspaceMirrorStatus: outsideText,
	protocol.MethodDevPortList:           outsideText,
	protocol.MethodRunReview:             outsideText,

	protocol.MethodAssistantMyMemorySearch: myMemory,
	protocol.MethodAssistantMyMemoryRead:   myMemory,
	protocol.MethodAssistantMyMemoryWrite:  serverText,
	protocol.MethodAssistantMyMemoryRetire: serverText,
	protocol.MethodAssistantPresent:        serverText,

	protocol.MethodAssistantRules:           serverText,
	protocol.MethodDailyKnowledgeRead:       outsideText,
	protocol.MethodDailyKnowledgePropose:    serverText,
	protocol.MethodDailyCheckoutChange:      outsideText,
	protocol.MethodDailyDrive:               outsideText,
	protocol.MethodDailyEnvironment:         serverText,
	protocol.MethodTemplateSave:             serverText,
	protocol.MethodTemplateDelete:           serverText,
	protocol.MethodScheduleSave:             serverText,
	protocol.MethodScheduleDelete:           serverText,
	protocol.MethodMemoryRm:                 serverText,
	protocol.MethodWorkspaceAdd:             serverText,
	protocol.MethodWorkspaceImport:          outsideText,
	protocol.MethodWorkspaceDelete:          serverText,
	protocol.MethodWorkspaceSettings:        serverText,
	protocol.MethodWorkspaceOrigin:          serverText,
	protocol.MethodWorkspaceEnvironmentSet:  serverText,
	protocol.MethodWorkspaceMirrorWarm:      serverText,
	protocol.MethodWorkspaceMirrorRefresh:   serverText,
	protocol.MethodWorkspaceMirrorAdopt:     serverText,
	protocol.MethodWorkspaceMirrorDisable:   serverText,
	protocol.MethodWorkspaceMirrorConfigure: serverText,
	protocol.MethodWorkspaceAccessRevoke:    serverText,
	protocol.MethodChildSettings:            serverText,
	protocol.MethodNotifyPrefsSet:           serverText,
	protocol.MethodMemberRename:             serverText,
	protocol.MethodMemberColor:              serverText,
	protocol.MethodMemberGit:                serverText,
	protocol.MethodAgentLoginRename:         serverText,
	protocol.MethodLinearDisconnect:         outsideText,
	protocol.MethodSlackUnlink:              serverText,
	protocol.MethodConnectorRevoke:          serverText,
	protocol.MethodMemberInvitationRevoke:   serverText,
	protocol.MethodGrantRevoke:              serverText,
	protocol.MethodAssistantRuleRevoke:      serverText,
	protocol.MethodQuestionDismiss:          serverText,
	protocol.MethodRunSideAsk:               serverText,
	protocol.MethodRunRoomResolve:           serverText,
	protocol.MethodRunRoomTakeBack:          serverText,
	protocol.MethodRunInterrupt:             serverText,
	protocol.MethodRunOptionSet:             serverText,
	protocol.MethodRunWake:                  serverText,
	protocol.MethodRunRelease:               serverText,
	protocol.MethodRunWaitCancel:            serverText,
	protocol.MethodLaunchWaitingCancel:      launchCancel,
	protocol.MethodRunConversation:          serverText,
	protocol.MethodRunChildrenAllow:         serverText,
	protocol.MethodRunRepublish:             serverText,
}

// runKeys name a session in any reply; runLists hold session objects whose
// id names one.
var (
	runKeys  = []string{"run_id", "from_run_id", "to_run_id", "root_run_id", "parent_run_id"}
	runLists = []string{"run", "runs", "children"}
)

// sessions is the sessions the params and the reply name, each counted by
// its tree.
func sessions(params, result json.RawMessage) Source {
	var src Source
	for _, raw := range []json.RawMessage{params, result} {
		var v any
		if len(raw) > 0 && json.Unmarshal(raw, &v) == nil {
			src.Runs = collectRuns(v, src.Runs)
		}
	}
	return src
}

func collectRuns(v any, out []domain.RunID) []domain.RunID {
	switch v := v.(type) {
	case []any:
		for _, e := range v {
			out = collectRuns(e, out)
		}
	case map[string]any:
		for k, e := range v {
			if s, ok := e.(string); ok && s != "" && slices.Contains(runKeys, k) {
				out = append(out, domain.RunID(s))
			}
			if slices.Contains(runLists, k) {
				out = append(out, runObjects(e)...)
			}
			out = collectRuns(e, out)
		}
	}
	return out
}

func runObjects(v any) []domain.RunID {
	var out []domain.RunID
	switch v := v.(type) {
	case map[string]any:
		if id, ok := v["id"].(string); ok && id != "" {
			out = append(out, domain.RunID(id))
		}
	case []any:
		for _, e := range v {
			out = append(out, runObjects(e)...)
		}
	}
	return out
}

// files is a session's files by its tree; files of no session are the
// repository's, which anyone outside the team may have written.
func files(params, result json.RawMessage) Source {
	var p struct {
		RunID string `json:"run_id"`
	}
	if json.Unmarshal(params, &p) != nil || p.RunID == "" {
		return Source{Fixed: contextlevel.Outside}
	}
	return Source{Runs: []domain.RunID{domain.RunID(p.RunID)}}
}

// timeline is each event's session and the member who acted.
func timeline(params, result json.RawMessage) Source {
	src := sessions(params, result)
	var r protocol.WorkspaceTimelineResult
	if json.Unmarshal(result, &r) != nil {
		return Source{Fixed: contextlevel.Outside}
	}
	for _, e := range r.Events {
		if e.ActorID != "" {
			src.Authors = append(src.Authors, Author{Member: domain.MemberID(e.ActorID)})
		}
	}
	return src
}

// memoryNotes is each note by who wrote it: a member, or the session that
// wrote it or reported it.
func memoryNotes(params, result json.RawMessage) Source {
	var r struct {
		Item    *protocol.MemoryItem  `json:"item"`
		Items   []protocol.MemoryItem `json:"items"`
		Chain   []protocol.MemoryItem `json:"chain"`
		Similar []protocol.MemoryItem `json:"similar"`
	}
	if json.Unmarshal(result, &r) != nil {
		return Source{Fixed: contextlevel.Outside}
	}
	notes := slices.Concat(r.Items, r.Chain, r.Similar)
	if r.Item != nil {
		notes = append(notes, *r.Item)
	}
	var src Source
	for _, n := range notes {
		a := Author{Run: domain.RunID(n.RunID)}
		if n.Source == "member" {
			a.Member = domain.MemberID(n.AuthorID)
		}
		src.Authors = append(src.Authors, a)
	}
	return src
}

// room is each room message by its sender and the way it came.
func room(params, result json.RawMessage) Source {
	src := sessions(params, nil)
	var r struct {
		Messages []protocol.RoomMessage `json:"messages"`
	}
	if json.Unmarshal(result, &r) != nil {
		return Source{Fixed: contextlevel.Outside}
	}
	for _, m := range r.Messages {
		src.Authors = append(src.Authors, viaAuthor(m.ActorID, m.RunID, m.Via))
	}
	return src
}

// viaAuthor is a message by member on run through via.
func viaAuthor(member, run, via string) Author {
	a := Author{Member: domain.MemberID(member), Run: domain.RunID(run)}
	switch via {
	case "":
	case "the Assistant":
		a.Member, a.Assistant = "", true
	case "agent mail":
		a.Member = ""
	default:
		a.Connector = true
	}
	return a
}

// attention is each item's session, and a room question by its sender.
func attention(params, result json.RawMessage) Source {
	src := sessions(params, result)
	var r protocol.AttentionListResult
	if json.Unmarshal(result, &r) != nil {
		return Source{Fixed: contextlevel.Outside}
	}
	for _, it := range append(r.Items, r.Defaulted...) {
		if m := it.Message; m != nil {
			src.Authors = append(src.Authors, viaAuthor(m.From, it.RunID, m.Via))
		}
	}
	return src
}

// watches is each watch's target session by its tree; a pull request's
// title is the forge's.
func watches(params, result json.RawMessage) Source {
	src := sessions(nil, result)
	var r struct {
		Watch   *protocol.Watch  `json:"watch"`
		Watches []protocol.Watch `json:"watches"`
	}
	if json.Unmarshal(result, &r) != nil {
		return Source{Fixed: contextlevel.Outside}
	}
	all := r.Watches
	if r.Watch != nil {
		all = append(all, *r.Watch)
	}
	for _, w := range all {
		if w.Target.Kind == protocol.WatchTargetPR {
			src.Fixed = contextlevel.Outside
		}
	}
	return src
}

// viewContext is the member's view, as ViewSource holds it.
func viewContext(params, result json.RawMessage) Source {
	var r protocol.AssistantViewContextResult
	if json.Unmarshal(result, &r) != nil {
		return Source{Fixed: contextlevel.Outside}
	}
	if r.ViewContext == nil {
		return Source{}
	}
	return ViewSource(r.ViewContext)
}

// ViewSource is what view holds: an open file by its session, a home file
// or a check by the outside, and ids as the server's.
func ViewSource(v *protocol.AssistantViewContext) Source {
	var src Source
	if f := v.OpenFile; f != nil {
		if f.Kind == "workspace" && f.RunID != "" {
			src.Runs = append(src.Runs, domain.RunID(f.RunID))
		} else {
			src.Fixed = contextlevel.Outside
		}
	}
	for _, a := range v.Attachments {
		if a.Check != "" || a.Failure != "" {
			src.Fixed = contextlevel.Outside
		}
	}
	return src
}

// myMemory is the level the memory read or search reply states for the
// entries it holds; a reply that states none is outside.
func myMemory(params, result json.RawMessage) Source {
	var r struct {
		Level protocol.ContextLevel `json:"level"`
	}
	if json.Unmarshal(result, &r) != nil {
		return Source{Fixed: contextlevel.Outside}
	}
	switch r.Level {
	case protocol.ContextLevelPerson:
		return Source{Fixed: contextlevel.Person}
	case protocol.ContextLevelServer:
		return Source{Fixed: contextlevel.Server}
	case protocol.ContextLevelOwn:
		return Source{Fixed: contextlevel.Own}
	case protocol.ContextLevelTeam:
		return Source{Fixed: contextlevel.Team}
	}
	return Source{Fixed: contextlevel.Outside}
}

// seen is what the reply of req holds. An error, unless the server words
// every error of the method, and a reply that is not JSON, hold outside
// text.
func (s *Server) seen(ctx context.Context, req protocol.Request, result json.RawMessage, rpcErr *protocol.Error) (contextlevel.Seen, error) {
	row, ok := sources[req.Method]
	if !ok {
		return contextlevel.Seen{Level: contextlevel.Outside, Method: req.Method}, nil
	}
	var src Source
	switch {
	case rpcErr != nil && serverErrors[req.Method]:
	case rpcErr != nil, !json.Valid(result):
		src = Source{Fixed: contextlevel.Outside}
	default:
		src = row(req.Params, result)
		var v any
		_ = json.Unmarshal(result, &v)
		_, object := v.(map[string]any)
		paths, listed := outsideFields[req.Method]
		if listed && (!object || holdsOutside(v, paths)) || sessionDiagnostics(v) {
			src.Fixed = contextlevel.Outside
		}
	}
	seen, err := s.Resolver.Resolve(ctx, domain.MemberID(s.Member), src)
	if err != nil {
		return contextlevel.Seen{}, err
	}
	seen.Method = req.Method
	return seen, nil
}

// lower lowers the context of the socket by what req's reply holds before
// the reply is returned: with the level gate on, a reply whose level cannot
// be stored is not.
func (s *Server) lower(ctx context.Context, req protocol.Request, result json.RawMessage, rpcErr *protocol.Error) *protocol.Error {
	if s.Levels == nil {
		return nil
	}
	seen, err := s.seen(ctx, req, result, rpcErr)
	if err == nil {
		_, err = s.Levels.Lower(context.WithoutCancel(ctx), s.Ref(), seen)
	}
	if err != nil && !s.LevelGate {
		slog.Warn("assistant tools: record what this conversation has read", "method", req.Method, "error", err)
		return nil
	}
	if err != nil {
		return &protocol.Error{Code: protocol.CodeInternal, Message: req.Method + ": the result was not returned: recording what this conversation has read failed: " + err.Error()}
	}
	return nil
}

// levelNote is why the context's level makes req, a call that changes
// state, ask first, or "" when it does not.
func (s *Server) levelNote(ctx context.Context, req protocol.Request, tier string) string {
	if !s.LevelGate || s.Levels == nil || tier == tierRead {
		return ""
	}
	st, err := s.Levels.Current(ctx, s.Ref())
	if err != nil {
		slog.Warn("assistant tools: no context level, so the call counts as from outside", "method", req.Method, "error", err)
		st = contextlevel.Unknown
	}
	_, note := contextlevel.Decide(st, "", false, s.audiences(ctx, req), nil)
	return note
}
