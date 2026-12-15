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
	protocol.MethodFilesTree:             tierRead,
	protocol.MethodFilesRead:             tierRead,
	protocol.MethodFilesFind:             tierRead,
	protocol.MethodRunGitStatus:          tierRead,
	protocol.MethodRunEvidenceGet:        tierRead,
	protocol.MethodPresenceRoster:        tierRead,
	protocol.MethodQuestionHistory:       tierRead,
	protocol.MethodRunSideList:           tierRead,
	protocol.MethodRunRoomStatus:         tierRead,
	protocol.MethodLaunchWaitingList:     tierRead,
	protocol.MethodScheduleList:          tierRead,
	protocol.MethodServerUpdateStatus:    tierRead,
	protocol.MethodServerDisk:            tierRead,
	protocol.MethodServerCapacity:        tierRead,
	protocol.MethodSystemStats:           tierRead,
	protocol.MethodRunHeld:               tierRead,
	protocol.MethodHostList:              tierRead,
	protocol.MethodServerEdge:            tierRead,
	protocol.MethodServerSysboxStatus:    tierRead,
	protocol.MethodCostReport:            tierRead,
	protocol.MethodBudgetGet:             tierRead,
	protocol.MethodAuditList:             tierRead,
	protocol.MethodWorkspaceAccessList:   tierRead,
	protocol.MethodGrantGet:              tierRead,
	protocol.MethodCeilingGet:            tierRead,
	protocol.MethodNotifyPrefsGet:        tierRead,
	protocol.MethodSlackStatus:           tierRead,
	protocol.MethodConnectorList:         tierRead,
	protocol.MethodAgentLoginList:        tierRead,
	protocol.MethodMemberDeviceList:      tierRead,
	protocol.MethodMemoryBrief:           tierRead,
	protocol.MethodWorkspaceMirrorStatus: tierRead,

	protocol.MethodLinearStatus: tierRead,
	protocol.MethodLinearTeams:  tierRead,
	protocol.MethodLinearIssues: tierRead,
	protocol.MethodLinearIssue:  tierRead,

	protocol.MethodDevTerminalList:   tierRead,
	protocol.MethodDevTerminalOutput: tierRead,
	protocol.MethodDevTerminalScreen: tierRead,
	protocol.MethodDevTerminalWait:   tierRead,
	protocol.MethodDevBrowserStatus:  tierRead,
	protocol.MethodDevBrowserPages:   tierRead,
	protocol.MethodDevBrowserConsole: tierRead,
	protocol.MethodDevBrowserNetwork: tierRead,
	protocol.MethodDevControlStatus:  tierRead,
	protocol.MethodDevPortList:       tierRead,

	protocol.MethodPRDetails: tierRead,

	protocol.MethodAttentionRequest: tierRead,

	protocol.MethodServerLogTail: tierRead,

	protocol.MethodRunReview: tierConfirmed,

	protocol.MethodPRCheckLog: tierRead,
	protocol.MethodPRQueue:    tierRead,

	protocol.MethodDevArtifactList: tierRead,
	protocol.MethodCaptureImage:    tierRead,
}

// fields is, per method of accessTiers, its params type and what
// secretscreen.Reply keeps of its reply: the fields the assistant
// receives, and where it names files. A method without an entry returns
// nothing.
var fields = map[string]secretscreen.Shape{
	protocol.MethodFilesTree: {Params: protocol.FilesTreeParams{}, Fields: []string{"entries[].name", "entries[].kind", "entries[].size"},
		Files: secretscreen.Files{List: "entries", Keys: []string{"name"}, Dir: "path"}},
	protocol.MethodFilesRead: {Params: protocol.FilesReadParams{}, Fields: []string{"content", "truncated", "binary", "size", "revision"},
		Files: secretscreen.Files{Read: "path"}},
	protocol.MethodFilesFind: {Params: protocol.FilesFindParams{}, Fields: []string{"paths", "truncated"},
		Files: secretscreen.Files{List: "paths"}},
	protocol.MethodRunGitStatus: {Params: protocol.RunGitStatusParams{}, Fields: []string{"branch", "head", "detached", "unborn",
		"changes[].path", "changes[].original_path", "changes[].index", "changes[].worktree", "changes[].untracked", "changes[].conflicted",
		"truncated", "upstream.remote", "upstream.branch", "error"},
		Files: secretscreen.Files{List: "changes", Keys: []string{"path", "original_path"}}},
	protocol.MethodRunEvidenceGet: {Params: protocol.RunEvidenceGetParams{}, Fields: []string{"packet.id", "packet.run_id", "packet.trigger",
		"packet.objective", "packet.captured_at", "packet.expires_at", "packet.availability", "packet.expired_at",
		"packet.changed_files[].path", "packet.changed_files[].status", "packet.changed_files[].additions", "packet.changed_files[].deletions",
		"packet.sources[].name", "packet.sources[].available", "packet.sources[].truncated", "packet.sources[].reason",
		"packet.captures[].id", "packet.captures[].source", "packet.captures[].captured_at", "packet.captures[].content_type",
		"packet.captures[].bytes", "packet.captures[].width", "packet.captures[].height", "packet.captures[].truncated",
		"packet.verification_notes", "packet.unresolved_facts", "packet.next_action"},
		Files: secretscreen.Files{List: "packet.changed_files", Keys: []string{"path"}}},
	protocol.MethodPresenceRoster: {Params: protocol.PresenceRosterParams{},
		Fields: []string{"members[].member_id", "members[].state", "members[].watching", "members[].last_seen"}},
	protocol.MethodQuestionHistory: {Params: protocol.QuestionHistoryParams{},
		Fields: []string{"items[].run_id", "items[].workspace_id", "items[].title", "items[].harness", "items[].asked_at", "items[].closed_at", "items[].question",
			"items[].answer_option", "items[].answer_text", "items[].answered_by", "items[].answered_through", "next"}},
	protocol.MethodRunSideList: {Params: protocol.RunIDParams{},
		Fields: []string{"side_questions[].id", "side_questions[].run_id", "side_questions[].asker_member_id", "side_questions[].question", "side_questions[].answer",
			"side_questions[].state", "side_questions[].error", "side_questions[].created_at", "side_questions[].answered_at"}},
	protocol.MethodRunRoomStatus: {Params: protocol.RunRoomStatusParams{},
		Fields: []string{"workspace_id", "run_id", "protected", "controller.member_id", "controller.connected", "controller.acquired_at", "controller.expires_at",
			"watchers", "queued_steers"}},
	// No params: by id the handler answers a super admin with any member's
	// waiting launch.
	protocol.MethodLaunchWaitingList: {
		Fields: []string{"waiting[].id", "waiting[].workspace_id", "waiting[].harness", "waiting[].task", "waiting[].state", "waiting[].refusal",
			"waiting[].attempts", "waiting[].passed", "waiting[].created_at", "waiting[].expires_at", "waiting[].ended_at"}},
	protocol.MethodScheduleList: {Params: protocol.ScheduleListParams{},
		Fields: []string{"schedules[].id", "schedules[].workspace_id", "schedules[].template", "schedules[].cron", "schedules[].member_id",
			"schedules[].created_at", "schedules[].last_fire_at", "schedules[].next_fire_at"}},
	protocol.MethodServerUpdateStatus: {Params: updateStatusRead{}, Fields: []string{"server_version", "server_build", "server_hotfix",
		"channel", "channel_pending", "channel_wait", "auto_update", "prompt", "declined", "schedule_error", "latest_version", "latest_channel",
		"latest_build", "latest_hotfix", "latest_commit", "latest_published_at", "notes_url", "notes", "checked_at", "check_error", "update_available", "phase", "error", "from_version",
		"to_version", "capable", "incapable", "pending", "waiting", "last"}},
	protocol.MethodServerDisk: {Fields: []string{"used_bytes", "total_bytes", "free_bytes", "worktree_bytes", "transcript_bytes",
		"database_bytes", "repo_bytes", "home_bytes", "cache_bytes", "evidence_bytes", "scratch_bytes", "other_bytes", "snapshot_bytes",
		"vm_bytes", "vm_state_bytes", "warnings", "docker", "containers", "containers_measured_at", "containers_error", "sessions"}},
	protocol.MethodServerCapacity: {Fields: []string{"memory_total_bytes", "memory_available_bytes", "memory_floor_bytes",
		"start_memory_bytes", "memory_error", "server_stall", "server_stall_limit", "host_stall", "host_stall_limit", "stall_error", "disks",
		"start_disk_bytes", "disk_error", "disk_unchecked", "vms", "last_launch_refusal", "last_wake_refusal", "day", "fortnight",
		"awake_vm_seconds_day", "awake_vm_seconds_fortnight"}},
	protocol.MethodSystemStats: {Params: protocol.SystemStatsParams{}, Fields: []string{"host", "host_error", "samples",
		"containers_at_ms", "containers_error", "containers", "others"}},
	protocol.MethodRunHeld: {Params: protocol.RunIDParams{}, Fields: []string{"lines", "window_seconds", "periods", "throttled_periods",
		"limit_cpus", "cpu_waited_percent", "frozen_since", "frozen_before_restart", "last_frozen", "memory_saved_at", "last_memory_save"}},
	protocol.MethodHostList: {Fields: []string{"hosts[].id", "hosts[].name", "hosts[].mode", "hosts[].session_cap", "hosts[].release",
		"hosts[].link", "hosts[].link_since", "hosts[].round_trip_ms", "hosts[].needs_update", "hosts[].refusal", "hosts[].refusal_at",
		"hosts[].report", "hosts[].report_at", "hosts[].joined_at", "hosts[].home_allowed", "hosts[].workspaces"}},
	protocol.MethodServerEdge:         {Fields: []string{"edge_url", "server_id", "access_policy", "owner", "connected", "claimed", "notice", "pending"}},
	protocol.MethodServerSysboxStatus: {Fields: []string{"state", "reason"}},
	protocol.MethodCostReport:         {Params: protocol.CostReportParams{}, Fields: []string{"workspace_id", "total", "members", "runs"}},
	protocol.MethodBudgetGet:          {Params: protocol.BudgetGetParams{}, Fields: []string{"workspace_id", "budget", "state", "spend", "advisory"}},
	protocol.MethodAuditList: {Params: protocol.AuditListParams{}, Fields: []string{"entries[].seq", "entries[].at", "entries[].member_id",
		"entries[].via", "entries[].connector_id", "entries[].method", "entries[].workspace_id", "entries[].target", "entries[].outcome",
		"entries[].code", "entries[].security", "next_before"}},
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
	protocol.MethodMemoryBrief: {Params: protocol.MemoryBriefParams{}, Fields: []string{"text", "context"}},
	protocol.MethodWorkspaceMirrorStatus: {Params: protocol.WorkspaceMirrorParams{}, Fields: []string{"enabled", "source_url", "branch", "auth", "status",
		"observed_commit", "accepted_commit", "last_error", "updated_at", "last_attempt_at", "last_success_at", "warning"}},

	protocol.MethodLinearStatus: {Fields: []string{"connected", "name", "organization", "url_key"}},
	protocol.MethodLinearTeams:  {Fields: []string{"teams"}},
	protocol.MethodLinearIssues: {Params: protocol.LinearIssuesParams{}, Fields: []string{"issues"}},
	protocol.MethodLinearIssue: {Params: protocol.LinearIssueParams{}, Fields: []string{"identifier", "title", "url", "state", "team", "assignee",
		"updated_at"}},

	protocol.MethodDevTerminalList: {Params: protocol.DevTerminalListParams{}, Fields: []string{"terminals"}},
	protocol.MethodDevTerminalOutput: {Params: terminalOutputParams{},
		Fields: []string{"terminal", "start", "next", "position", "text", "missing_cursor", "truncated", "more"}},
	protocol.MethodDevTerminalScreen: {Params: protocol.DevTerminalScreenParams{},
		Fields: []string{"terminal", "position", "screen_revision", "geometry_revision", "alternate", "cursor", "text",
			"row_offset", "column_offset", "next_row", "next_column", "truncated", "protocol_error"}},
	protocol.MethodDevTerminalWait: {Params: terminalWaitParams{},
		Fields: []string{"terminal", "position", "screen_revision", "geometry_revision", "matched", "timed_out", "missing_cursor", "truncated", "protocol_error"}},
	protocol.MethodDevBrowserStatus: {Params: protocol.DevBrowserStatusParams{},
		Fields: []string{"available", "reason", "running", "state", "session_id", "selected_page_id"}},
	protocol.MethodDevBrowserPages: {Params: protocol.DevBrowserPagesParams{},
		Fields: []string{"pages[].session_id", "pages[].page_id", "pages[].page_revision", "pages[].url", "pages[].title", "pages[].width", "pages[].height", "selected_page_id"}},
	protocol.MethodDevBrowserConsole: {Params: protocol.DevBrowserConsoleParams{}, Fields: []string{"entries", "next", "missing_cursor", "truncated"}},
	protocol.MethodDevBrowserNetwork: {Params: protocol.DevBrowserNetworkParams{}, Fields: []string{"entries", "next", "missing_cursor", "truncated"}},
	protocol.MethodDevControlStatus: {Params: protocol.DevControlStatusParams{},
		Fields: []string{"surface", "controller.kind", "controller.member_id", "controller.run_id", "controller.connected", "controller.acquired_at", "controller.expires_at"}},
	protocol.MethodDevPortList: {Params: protocol.DevPortListParams{}, Fields: []string{"ports"}},

	protocol.MethodPRDetails: {Params: protocol.PRDetailsParams{},
		Fields: []string{"repository", "number", "state", "title", "head", "additions", "deletions", "changed_files",
			"checks", "checks_total", "files[].path", "files[].status", "files[].additions", "files[].deletions", "next_files_page", "read_as", "account"},
		Files: secretscreen.Files{List: "files", Keys: []string{"path"}}},

	protocol.MethodAttentionRequest: {Params: protocol.AttentionRequestParams{}, Fields: []string{"run_id", "answer_id", "kind", "title", "options"}},

	protocol.MethodServerLogTail: {Params: protocol.ServerLogTailParams{},
		Fields: []string{"lines[].t", "lines[].level", "lines[].msg", "lines[].attrs", "started_at", "dropped_before"}},

	protocol.MethodRunReview: {Params: protocol.RunReviewParams{}, Fields: []string{"run.id", "run.status", "run.review"}},

	protocol.MethodPRCheckLog: {Params: protocol.PRCheckLogParams{},
		Fields: []string{"repository", "number", "check_run_id", "check_name", "status", "conclusion", "app", "details_url", "title", "summary",
			"annotations[].path", "annotations[].start_line", "annotations[].message", "log_tail", "log_cut", "no_log", "read_as", "account"},
		Files: secretscreen.Files{List: "annotations", Keys: []string{"path"}}},
	protocol.MethodPRQueue: {Params: protocol.PRTarget{},
		Fields: []string{"repository", "number", "head", "queued", "can_merge", "computing", "removal.at", "removal.reason",
			"entries[].position", "entries[].number", "entries[].state", "entries[].enqueued_at", "entries[].title", "entries_total", "read_as", "account"}},

	protocol.MethodDevArtifactList: {Params: protocol.DevArtifactListParams{}, Fields: []string{"artifacts[].id", "artifacts[].source",
		"artifacts[].terminal_id", "artifacts[].page_id", "artifacts[].url", "artifacts[].captured_at", "artifacts[].content_type",
		"artifacts[].bytes", "artifacts[].width", "artifacts[].height", "artifacts[].truncated", "next", "truncated"}},
	// The picture is not screened; see the guide's residual.
	protocol.MethodCaptureImage: {Params: protocol.CaptureImageParams{}, Fields: []string{"artifact.id", "artifact.source", "artifact.terminal_id",
		"artifact.page_id", "artifact.url", "artifact.captured_at", "artifact.content_type", "artifact.bytes", "artifact.width",
		"artifact.height", "artifact.truncated", "sha256", "refusal", "data"}, Picture: "data"},
}

// plainFields are the only fields of fields the name rule leaves alone,
// each with why its name holds a secret word but its value is no secret.
// The text rule still runs on them.
var plainFields = []struct{ method, path, reason string }{
	{protocol.MethodFilesTree, "entries[].kind", "file or dir, beside an entry whose name may hold a secret word"},
	{protocol.MethodFilesTree, "entries[].size", "a byte count, beside an entry whose name may hold a secret word"},
	{protocol.MethodServerDisk, "sessions", "each session's run id, bytes, limit and kept flag"},
	{protocol.MethodWorkspaceMirrorStatus, "auth", "the mirror's mode: public, deploy-key or github"},
	{protocol.MethodLinearStatus, "url_key", "the Linear workspace's URL slug"},
	{protocol.MethodLinearTeams, "teams[].key", "a team's short key, such as CLO"},
	{protocol.MethodLinearIssues, "issues[].team.key", "a team's short key, such as CLO"},
	{protocol.MethodLinearIssue, "team.key", "a team's short key, such as CLO"},
}

// digestFields are the only fields of fields that keep a value of exactly
// 40 or 64 hex digits, which the text rule would otherwise blank, each with
// what digest it holds.
var digestFields = []struct{ method, path, reason string }{
	{protocol.MethodFilesRead, "revision", "the file's SHA-256, which files.write takes back"},
	{protocol.MethodRunGitStatus, "head", "the checkout's commit, 64 digits in a SHA-256 repository"},
	{protocol.MethodPRDetails, "head", "the pull request's head commit"},
	{protocol.MethodPRQueue, "head", "the pull request's head commit"},
	{protocol.MethodServerUpdateStatus, "latest_commit", "the commit the newest release was built from"},
	{protocol.MethodWorkspaceMirrorStatus, "observed_commit", "the source branch's commit the mirror last saw"},
	{protocol.MethodWorkspaceMirrorStatus, "accepted_commit", "the commit the mirror's base was last moved to"},
}

func init() {
	for _, p := range plainFields {
		shape := fields[p.method]
		shape.Plain = append(shape.Plain, p.path)
		fields[p.method] = shape
	}
	for _, d := range digestFields {
		shape := fields[d.method]
		shape.Digests = append(shape.Digests, d.path)
		fields[d.method] = shape
	}
}

// updateStatusRead is server.update_status's params without refresh,
// which runs a release check and moves its schedule: the screen refuses it
// as a field this type lacks.
type updateStatusRead struct {
	Notes bool `json:"notes,omitempty"`
}

// terminalOutputParams are protocol.DevTerminalOutputParams without
// format, so raw bytes, which the screen cannot read, are refused.
type terminalOutputParams struct {
	protocol.DevTerminalTarget
	After    *protocol.DevOutputCursor `json:"after,omitempty"`
	MaxBytes int                       `json:"max_bytes,omitempty"`
}

// terminalWaitParams are protocol.DevTerminalWaitParams without contains,
// which the server matches against the unscreened screen.
type terminalWaitParams struct {
	protocol.DevTerminalTarget
	AfterOutput         *protocol.DevOutputCursor `json:"after_output,omitempty"`
	AfterScreenRevision uint64                    `json:"after_screen_revision,omitempty"`
	Exit                bool                      `json:"exit,omitempty"`
	TimeoutMS           int                       `json:"timeout_ms"`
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

func (s *Server) admitRead(ctx context.Context, method string) (func(), *protocol.Error) {
	if s.AdmitRead == nil {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + " needs a turn the member started"}
	}
	return s.AdmitRead(ctx, method)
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
// result or its error through the screen, without the error's data.
// returned reports whether that holds text the call returned, which a
// reply the screen refused does not.
func screenReply(method string, shape secretscreen.Shape, params, result json.RawMessage, rpcErr *protocol.Error) (_ json.RawMessage, _ *protocol.Error, returned bool) {
	if rpcErr != nil {
		msg, err := secretscreen.ErrorText(rpcErr.Message, rpcErr.Data)
		if err != nil {
			return nil, screenError(method, err), false
		}
		return nil, &protocol.Error{Code: rpcErr.Code, Message: msg}, true
	}
	result, err := secretscreen.Reply(shape, params, result)
	if err != nil {
		return nil, screenError(method, err), false
	}
	return result, nil, true
}

// ScreenedReply is what a call of method with params returned, through the
// screen when method is one of accessTiers, before anything stores or
// shows it.
func ScreenedReply(method string, params, result json.RawMessage, rpcErr *protocol.Error) (json.RawMessage, *protocol.Error) {
	if shape, ok := accessShape(method); ok {
		result, rpcErr, _ = screenReply(method, shape, params, result, rpcErr)
	}
	return result, rpcErr
}

// AccessMethodForTest adds method to accessTiers, confirmed or a read, and
// its shape to fields, until restore.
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
