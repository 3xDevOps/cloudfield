package sshd

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerMethod(protocol.MethodAuditList, (*Server).auditList)
}

// How a call arrived, as audit entries record it.
const (
	ViaDashboard = "dashboard"
	ViaCLI       = "cli"
	ViaConnector = store.AuditViaConnector
	ViaAssistant = "assistant"
)

// The names audit history gives what happens to a connector with no call
// behind it; none is an RPC. MethodConnectorReused is its revocation for
// presenting a rotated refresh token again, and MethodConnectorRemoved its
// deletion along with its member, or with the edge account that
// authorized it or its device, which the store records.
const (
	MethodConnectorCreate  = "connector.create"
	MethodConnectorReused  = "connector.reused"
	MethodConnectorRemoved = store.AuditConnectorRemoved
	// MethodAgentLoginAdded records a sign-in that added the login it names.
	MethodAgentLoginAdded = "agent.login.added"
	// MethodAgentLoginReplaced records a sign-in to an existing login.
	MethodAgentLoginReplaced = "agent.login.replaced"
)

const (
	auditTimeout   = 5 * time.Second
	auditTargetMax = 128
)

// auditedMethods are audited whoever calls them.
var auditedMethods = map[string]bool{
	protocol.MethodConnectionAdd:            true,
	protocol.MethodConnectionUpdate:         true,
	protocol.MethodConnectionReview:         true,
	protocol.MethodConnectionReviewRequest:  true,
	protocol.MethodConnectionReviewWithdraw: true,
	"connection.signin.start":               true,
	"connection.signin.token":               true,
	"connection.signin.finish":              true,
	"connection.signin.cancel":              true,
	"connection.signout":                    true,

	protocol.MethodTriggerSave:          true,
	protocol.MethodTriggerDelete:        true,
	protocol.MethodConnectorRevoke:      true,
	protocol.MethodMemberRole:           true,
	protocol.MethodMemberRemove:         true,
	protocol.MethodMemberDeviceRevoke:   true,
	protocol.MethodMemberIdentityLink:   true,
	protocol.MethodMemberIdentityRemove: true,
	protocol.MethodMemberMergeAccept:    true,
	protocol.MethodSlackLink:            true,
	protocol.MethodSlackUnlink:          true,

	protocol.MethodWorkspaceAccessGrant:  true,
	protocol.MethodWorkspaceAccessRevoke: true,
	protocol.MethodWorkspaceOwnerSet:     true,
	protocol.MethodRunAutoAllowSet:       true,
	protocol.MethodRunAdopt:              true,
	protocol.MethodPermissionPromptsSet:  true,
	protocol.MethodMemberAllowForNow:     true,
	protocol.MethodServerAllowForNow:     true,
	protocol.MethodMemberExport:          true,
	protocol.MethodMemberImport:          true,
	protocol.MethodMemberSignInsExport:   true,
	protocol.MethodMemberSignInsImport:   true,

	protocol.MethodHostSet:          true,
	protocol.MethodHostRemove:       true,
	protocol.MethodHostWorkspaceSet: true,
	protocol.MethodHostMemberSet:    true,
	protocol.MethodHostJoinCode:     true,

	protocol.MethodAgentLoginAPIKey: true,
	protocol.MethodAgentLoginRename: true,
	protocol.MethodAgentLoginRemove: true,

	protocol.MethodQuestionAnswer:          true,
	protocol.MethodQuestionDismiss:         true,
	protocol.MethodQuestionPicturesRequest: true,

	protocol.MethodServerLogTail: true,
}

// questionAuditMethods are the audited methods whose entry names a
// session's question as its target.
var questionAuditMethods = []string{protocol.MethodQuestionAnswer, protocol.MethodQuestionDismiss, protocol.MethodQuestionPicturesRequest}

// assistantReads are the read-only methods the assistant calls that no
// connector may; with connectorMethodScopes' reads they are not audited.
var assistantReads = map[string]bool{
	protocol.MethodMemberList:     true,
	protocol.MethodTerminalStatus: true,
	protocol.MethodGrantGet:       true,
	protocol.MethodCeilingGet:     true,

	protocol.MethodFilesTree:             true,
	protocol.MethodFilesRead:             true,
	protocol.MethodFilesFind:             true,
	protocol.MethodRunGitStatus:          true,
	protocol.MethodRunEvidenceGet:        true,
	protocol.MethodPresenceRoster:        true,
	protocol.MethodQuestionHistory:       true,
	protocol.MethodRunSideList:           true,
	protocol.MethodRunRoomStatus:         true,
	protocol.MethodScheduleList:          true,
	protocol.MethodServerUpdateStatus:    true,
	protocol.MethodServerDisk:            true,
	protocol.MethodServerCapacity:        true,
	protocol.MethodSystemStats:           true,
	protocol.MethodRunHeld:               true,
	protocol.MethodHostList:              true,
	protocol.MethodServerEdge:            true,
	protocol.MethodServerSysboxStatus:    true,
	protocol.MethodCostReport:            true,
	protocol.MethodBudgetGet:             true,
	protocol.MethodAuditList:             true,
	protocol.MethodWorkspaceAccessList:   true,
	protocol.MethodNotifyPrefsGet:        true,
	protocol.MethodSlackStatus:           true,
	protocol.MethodConnectorList:         true,
	protocol.MethodAgentLoginList:        true,
	protocol.MethodAgentInstallOutput:    true,
	protocol.MethodMemberDeviceList:      true,
	protocol.MethodMemoryBrief:           true,
	protocol.MethodWorkspaceMirrorStatus: true,

	protocol.MethodLinearStatus: true,
	protocol.MethodLinearTeams:  true,
	protocol.MethodLinearIssues: true,
	protocol.MethodLinearIssue:  true,

	protocol.MethodDevTerminalList:   true,
	protocol.MethodDevTerminalOutput: true,
	protocol.MethodDevTerminalScreen: true,
	protocol.MethodDevTerminalWait:   true,
	protocol.MethodDevBrowserStatus:  true,
	protocol.MethodDevBrowserPages:   true,
	protocol.MethodDevBrowserConsole: true,
	protocol.MethodDevBrowserNetwork: true,
	protocol.MethodDevControlStatus:  true,
	protocol.MethodDevPortList:       true,

	protocol.MethodPRDetails: true,

	protocol.MethodAttentionRequest: true,

	protocol.MethodServerLogTail: true,

	protocol.MethodPRCheckLog: true,
	protocol.MethodPRQueue:    true,

	protocol.MethodDevArtifactList: true,
	protocol.MethodCaptureImage:    true,
}

type auditNoteKey struct{}

// auditNote is what the call behind a dispatch learns for its audit entry:
// whether it changed something and the first workspace the server
// resolved for it.
type auditNote struct {
	changed   bool
	workspace domain.WorkspaceID
	// always marks an answer that also turned auto-allow on, or a launch
	// that chose it, which is audited whoever made it.
	always bool
	// The settled login comes from the sign-in handler. The audit must
	// never read the API key request, even to identify a replacement.
	loginID       domain.LoginID
	loginReplaced bool
	connectionID  string
	// pending is the entry auditIntent wrote before the call ran.
	pending *store.AuditEntry
}

// noteChange keeps a changed connector, trigger, member or Slack link in the
// security audit.
func noteChange(ctx context.Context) {
	if note, ok := ctx.Value(auditNoteKey{}).(*auditNote); ok {
		note.changed = true
	}
}

// noteWorkspace records ws as the workspace the call behind ctx acts in,
// unless one was resolved before it.
func noteWorkspace(ctx context.Context, ws domain.WorkspaceID) {
	if note, ok := ctx.Value(auditNoteKey{}).(*auditNote); ok && note.workspace == "" {
		note.workspace = ws
	}
}

// notesApart gives each of n parts of a call that run side by side a context
// with a note of its own. join, once all have ended, notes in the call's own
// the workspace the first part in order resolved, as it would alone.
func notesApart(ctx context.Context, n int) (parts []context.Context, join func()) {
	parts, notes := make([]context.Context, n), make([]auditNote, n)
	for i := range parts {
		parts[i] = context.WithValue(ctx, auditNoteKey{}, &notes[i])
	}
	return parts, func() {
		for i := range notes {
			noteWorkspace(ctx, notes[i].workspace)
		}
	}
}

// auditCall records every write call by a connector or the assistant, and
// every call of auditedMethods; changed is whether the call noted a
// change. The entry holds the ids the params and result name, never the
// params themselves, and the workspace the server resolved for the call:
// the result's, the guard's or an in-handler check's target, or the named
// run's, kept only when the caller reaches it.
// Recording happens after the call took effect, so a store failure is
// logged rather than turned into the call's error; an Assistant's write
// had its entry written pending before it ran (auditIntent), and this
// records its outcome there.
func (s *Server) auditCall(ctx context.Context, member domain.MemberID, method string, params, result json.RawMessage, perr *protocol.Error, changed bool) {
	e := s.auditEntry(ctx, member, method, params, result, perr, changed)
	note, _ := ctx.Value(auditNoteKey{}).(*auditNote)
	if note == nil || note.pending == nil {
		if e != nil {
			s.recordAudit(ctx, e)
		}
		return
	}
	if e == nil {
		e = note.pending
		if perr != nil {
			e.Code = perr.Code
		}
	}
	s.finishAudit(ctx, note.pending.Seq, e)
}

// auditWrite reports whether method can change state.
func auditWrite(method string) bool {
	scopes, listed := connectorMethodScopes[method]
	return (!listed || !slices.Equal(scopes, scopeRead)) && !assistantReads[method]
}

// auditIntent writes the entry of an Assistant's write before the call
// runs, pending, so that no write of the Assistant takes effect without
// one; auditCall records its outcome after. The pending entry already
// names what params and the grant name, as auditEntry finds them. A
// failed write refuses the call.
func (s *Server) auditIntent(ctx context.Context, member domain.MemberID, method string, params json.RawMessage) *protocol.Error {
	note, _ := ctx.Value(auditNoteKey{}).(*auditNote)
	as, ok := s.cfg.Store.(store.AuditStore)
	if via, _, _ := auditVia(ctx); note == nil || !ok || via != ViaAssistant || !auditWrite(method) && !auditedMethods[method] || answerReplay(method, params) {
		return nil
	}
	e := s.auditEntry(ctx, member, method, params, nil, nil, false)
	if e == nil {
		e = &store.AuditEntry{At: time.Now(), Member: member, Via: ViaAssistant, Method: method}
	}
	e.Pending = true
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditTimeout)
	defer cancel()
	if err := as.AddAudit(ctx, e); err != nil {
		return &protocol.Error{Code: protocol.CodeInternal, Message: "audit: " + method + " did not run: its audit entry could not be written: " + err.Error()}
	}
	note.pending = e
	return nil
}

// finishedCloses reports a run.review_finished that closed what it named:
// each session it named has its own entry (auditFinishedClose).
func finishedCloses(method string, params json.RawMessage, perr *protocol.Error) bool {
	if method != protocol.MethodRunReviewFinished || perr != nil {
		return false
	}
	var p protocol.RunReviewFinishedParams
	return json.Unmarshal(params, &p) == nil && len(p.Close) > 0
}

// answerReplay reports a question.answer that asks only for the result its
// key already had: a replay sends and changes nothing, and the answer it
// returns has its own entry.
func answerReplay(method string, params json.RawMessage) bool {
	if method != protocol.MethodQuestionAnswer {
		return false
	}
	var p struct {
		ReplayOnly bool `json:"replay_only"`
	}
	return json.Unmarshal(params, &p) == nil && p.ReplayOnly
}

func (s *Server) auditEntry(ctx context.Context, member domain.MemberID, method string, params, result json.RawMessage, perr *protocol.Error, changed bool) *store.AuditEntry {
	// A try of a waiting launch that found no room changed nothing, and
	// the request that asked for it was recorded.
	if a := attemptOf(ctx); a != nil && perr != nil && scheduler.IsCapacityRefusal(a.refused) {
		select {
		case <-a.created:
		default:
			return nil
		}
	}
	if answerReplay(method, params) || finishedCloses(method, params, perr) {
		return nil
	}
	via, connector, client := auditVia(ctx)
	write := auditWrite(method)
	note, _ := ctx.Value(auditNoteKey{}).(*auditNote)
	connectionMethod := strings.HasPrefix(method, "connection.")
	if connectionMethod {
		if perr == nil {
			switch method {
			case protocol.MethodConnectionAdd, protocol.MethodConnectionUpdate, protocol.MethodConnectionReview, protocol.MethodConnectionReviewRequest, protocol.MethodConnectionReviewWithdraw:
				// The store records the authority change in its transaction.
				return nil
			case "connection.signin.start", "connection.signin.finish", "connection.signin.token", "connection.signout":
				var outcome struct {
					Status  string `json:"status"`
					Changed bool   `json:"changed"`
				}
				if json.Unmarshal(result, &outcome) == nil && (outcome.Status == "active" || outcome.Changed) {
					return nil
				}
			}
		}
		params, result = nil, nil
	}
	if !auditedMethods[method] && (note == nil || !note.always) && (!write || via == ViaDashboard || via == ViaCLI) {
		return nil
	}
	var ids struct {
		RunID       string `json:"run_id"`
		ID          string `json:"id"`
		ConnectorID string `json:"connector_id"`
		Dismiss     bool   `json:"dismiss"`
		MemberID    string `json:"member_id"`
		DeviceID    string `json:"device_id"`
		ProposalID  string `json:"proposal_id"`
		State       string `json:"state"`
		HostID      string `json:"host_id"`
		LoginID     string `json:"login_id"`
		QuestionID  string `json:"question_id"`
	}
	if method != protocol.MethodAgentLoginAPIKey {
		_ = json.Unmarshal(params, &ids)
	}
	type made struct {
		ID          string `json:"id"`
		WorkspaceID string `json:"workspace_id"`
	}
	var res struct {
		SHA256  string `json:"sha256"`
		Run     made   `json:"run"`
		Item    made   `json:"item"`
		Trigger made   `json:"trigger"`
		Merge   struct {
			AbsorbedID string `json:"absorbed_id"`
		} `json:"merge"`
		Link struct {
			UserID string `json:"user_id"`
		} `json:"link"`
	}
	_ = json.Unmarshal(result, &res)
	// A sign-ins file that was returned had its entry written first.
	if method == protocol.MethodMemberSignInsExport && res.SHA256 != "" {
		return nil
	}
	target := cmp.Or(res.Run.ID, res.Item.ID, res.Trigger.ID, ids.RunID, ids.ID, ids.LoginID)
	if connectionMethod && note != nil {
		target = note.connectionID
	}
	workspace := cmp.Or(res.Run.WorkspaceID, res.Item.WorkspaceID)
	if note != nil && workspace == "" {
		workspace = string(note.workspace)
	}
	switch method {
	case protocol.MethodAgentLoginAPIKey:
		if perr == nil && note != nil && note.loginID.Added() {
			target = string(note.loginID)
			method = MethodAgentLoginAdded
			if note.loginReplaced {
				method = MethodAgentLoginReplaced
			}
		}
	case protocol.MethodConnectorRevoke:
		if ids.Dismiss {
			// Removing a sign-out from Settings revoked no grant.
			if signInsInPerson(ctx) {
				return nil
			}
			break
		}
		target = ids.ConnectorID
	case protocol.MethodMemberRole,
		protocol.MethodMemberRemove, protocol.MethodMemberIdentityLink, protocol.MethodMemberIdentityRemove, protocol.MethodWorkspaceAccessRevoke,
		protocol.MethodWorkspaceOwnerSet:
		target = ids.MemberID
	case protocol.MethodMemberDeviceRevoke:
		target = ids.DeviceID
		// A refused call may carry a live pairing or Slack link code, which
		// has this shape, as its device id.
		if store.IsApprovalCode(target) {
			target = ""
		}
	case protocol.MethodMemberMergeAccept:
		target = cmp.Or(res.Merge.AbsorbedID, ids.ProposalID)
	case protocol.MethodSlackUnlink:
		target = res.Link.UserID
	case protocol.MethodPermissionPromptsSet:
		target = ids.State
	case protocol.MethodMemberAllowForNow:
		var p protocol.MemberAllowForNowParams
		_ = json.Unmarshal(params, &p)
		switch p.State {
		case protocol.AutoAllowOn:
			if p.Hours == nil {
				p.Hours = new(8)
			}
			target = fmt.Sprintf("on %dh", *p.Hours)
		case protocol.AutoAllowOff:
			target = "off"
		case "":
			if perr == nil {
				return nil
			}
		}
	case protocol.MethodServerAllowForNow:
		var p protocol.ServerAllowForNowParams
		if json.Unmarshal(params, &p) == nil && p.Denied != nil {
			target = "permit"
			if *p.Denied {
				target = "deny"
			}
		}
	case protocol.MethodMemberExport, protocol.MethodMemberSignInsExport:
		target = res.SHA256
	case protocol.MethodMemberImport, protocol.MethodMemberSignInsImport:
		// The file arrived even when the import refused it.
		var in struct {
			Content []byte `json:"content_base64"`
			DryRun  bool   `json:"dry_run"`
		}
		if json.Unmarshal(params, &in) == nil {
			// A sign-ins import that went ahead had its entry written first.
			if method == protocol.MethodMemberSignInsImport && !in.DryRun && perr == nil {
				return nil
			}
			sum := sha256.Sum256(in.Content)
			target = hex.EncodeToString(sum[:])
		}
	case protocol.MethodHostSet, protocol.MethodHostRemove, protocol.MethodHostWorkspaceSet, protocol.MethodHostMemberSet:
		target = ids.HostID
	case protocol.MethodQuestionAnswer, protocol.MethodQuestionDismiss, protocol.MethodQuestionPicturesRequest:
		// The question names its session; no other id in the params does.
		target, ids.RunID = ids.QuestionID, ""
		// A question the caller may not see is as unknown as a missing one.
		if perr != nil && perr.Code == protocol.CodeNotFound {
			workspace = ""
		}
	}
	if workspace == "" && ids.RunID != "" {
		if r, err := s.cfg.Store.GetRun(ctx, domain.RunID(ids.RunID)); err == nil {
			workspace = string(r.WorkspaceID)
		}
	}
	if workspace != "" {
		if actor, err := resolveActor(ctx, s.cfg.Store, member); err != nil || !actor.Reaches(domain.WorkspaceID(workspace)) {
			workspace = ""
		}
	}
	e := &store.AuditEntry{At: time.Now(), Member: member, Via: via, ConnectorID: connector, Client: client, Method: method,
		WorkspaceID: clipID(workspace), Target: clipID(target), Security: changed}
	if perr != nil {
		e.Code = perr.Code
	}
	if p, ok := grants.PassOf(ctx); ok && via == ViaAssistant {
		e.Origin, e.NeedKey, e.Approval, e.GrantID, e.GrantVersion = p.Origin, p.NeedKey, store.ApprovalGrant, p.GrantID, p.GrantVersion
	}
	// A call whose caller went away is still recorded as run from its card.
	cardCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditTimeout)
	defer cancel()
	if card := s.dailyCardOf(cardCtx, member, method, params); card != "" {
		e.Approval, e.CardID = store.ApprovalCard, card
		if perr == nil && protocol.DailyFailure(result) != "" {
			e.Code = protocol.CodeInternal
		}
	}
	return e
}

// auditVia is how the call behind ctx arrived, and the connector and its
// client when one made it.
func auditVia(ctx context.Context) (via, connector, client string) {
	switch id, ok := ctx.Value(connIdentityKey{}).(connIdentity); {
	case ok && id.connector != "":
		return ViaConnector, id.connector, id.connectorClient
	case ok:
		return ViaCLI, "", ""
	case fromAssistant(ctx):
		return ViaAssistant, "", ""
	}
	return ViaDashboard, "", ""
}

// RecordConnectorEvent records method, such as MethodConnectorCreate,
// happening to member's connector id of client.
func (s *Server) RecordConnectorEvent(ctx context.Context, method string, member domain.MemberID, id, client string) {
	s.recordAudit(ctx, &store.AuditEntry{At: time.Now(), Member: member, Via: ViaConnector, ConnectorID: id, Client: client,
		Method: method, Target: id, Security: true})
}

// finishAudit records e as the outcome of the pending entry seq. A failure
// leaves the entry pending, which audit.list shows as not recorded.
func (s *Server) finishAudit(ctx context.Context, seq int64, e *store.AuditEntry) {
	as, ok := s.cfg.Store.(store.AuditStore)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditTimeout)
	defer cancel()
	if err := as.FinishAudit(ctx, seq, e); err != nil {
		slog.Error("sshd: audit outcome not recorded", "seq", seq, "member", e.Member, "method", e.Method, "code", e.Code, "error", err)
	}
}

func (s *Server) recordAudit(ctx context.Context, e *store.AuditEntry) {
	as, ok := s.cfg.Store.(store.AuditStore)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditTimeout)
	defer cancel()
	if err := as.AddAudit(ctx, e); err != nil {
		slog.Error("sshd: audit entry not recorded", "member", e.Member, "via", e.Via, "connector", e.ConnectorID,
			"method", e.Method, "target", e.Target, "code", e.Code, "error", err)
	}
}

func clipID(id string) string {
	if len(id) > auditTargetMax {
		return id[:auditTargetMax]
	}
	return id
}

// personalAudit reports whether method's audit entries are about a
// member's own rules, memory, rule requests or setup answers, which only
// that member lists, whatever the reader's role.
func personalAudit(method string) bool {
	return strings.HasPrefix(method, "assistant.memory.") || strings.HasPrefix(method, "assistant.my_memory.") ||
		method == protocol.MethodAssistantPresent || method == protocol.MethodAssistantSetupSave
}

func (s *Server) auditList(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.AuditListParams](raw)
	if perr != nil {
		return nil, perr
	}
	switch {
	case p.Limit < 0 || p.Limit > protocol.AuditListMaxLimit:
		return nil, invalidParams("limit must be between 0 and 200; 0 means 50")
	case p.Before < 0:
		return nil, invalidParams("before must be a next_before from audit.list")
	}
	as, ok := s.cfg.Store.(store.AuditStore)
	if !ok {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "the store does not keep audit history"}
	}
	m, err := s.memberFor(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	limit := cmp.Or(p.Limit, protocol.AuditListDefaultLimit)
	q := store.AuditQuery{ConnectorID: p.ConnectorID, Method: p.Method, Security: p.Security, Before: p.Before, Limit: limit}
	actor := permissions.ActorOf(m)
	shows := func(*store.AuditEntry) bool { return true }
	if permissions.Check(permissions.ServerAdmin, actor, permissions.Target{}) != nil {
		q.Member = member
		for ws := range m.Access.Owned {
			if workspaceAdmin(actor, ws) {
				q.Workspaces = append(q.Workspaces, ws)
			}
		}
		reach, err := s.reachableIDs(ctx, actor)
		if err != nil {
			return nil, rpcError(err)
		}
		q.QuestionMethods, q.Reach = questionAuditMethods, reach
		runs := newRunScopes(s.cfg.Store)
		notes, _ := s.cfg.Store.(interface {
			GetMemory(ctx context.Context, workspace domain.WorkspaceID, id string, workspaces []domain.WorkspaceID) (*store.Memory, []*store.Memory, error)
		})
		// Another member's entry about a session, about a note from one or
		// about a session's question (in the query), is shown only to a
		// reader who reaches every workspace of that session; one about a
		// deleted session or note, whose scope can no longer be checked,
		// only to super admins.
		shows = func(e *store.AuditEntry) bool {
			switch {
			case e.Member == member:
				return true
			case strings.HasPrefix(e.Target, "run-"):
				return runs.reaches(ctx, actor, domain.RunID(e.Target))
			case strings.HasPrefix(e.Method, "memory.") && e.Target != "":
				if notes == nil {
					return false
				}
				note, _, err := notes.GetMemory(ctx, domain.WorkspaceID(e.WorkspaceID), e.Target, nil)
				return err == nil && (note.RunID == "" || runs.reaches(ctx, actor, note.RunID))
			}
			return true
		}
	}
	if p.Mine {
		q.Member, q.Workspaces = member, nil
	}
	var entries []*store.AuditEntry
	for len(entries) < limit {
		page, err := as.ListAudit(ctx, q)
		if err != nil {
			return nil, rpcError(err)
		}
		for _, e := range page {
			if len(entries) < limit && (e.Member == member || !personalAudit(e.Method)) && shows(e) {
				entries = append(entries, e)
			}
		}
		if len(page) < q.Limit {
			break
		}
		q.Before = page[len(page)-1].Seq
	}
	out := protocol.AuditListResult{Entries: make([]protocol.AuditEntry, 0, len(entries))}
	for _, e := range entries {
		w := protocol.AuditEntry{Seq: e.Seq, At: e.At.UTC().Format(time.RFC3339), MemberID: string(e.Member), Via: e.Via,
			ConnectorID: e.ConnectorID, Client: e.Client, Method: e.Method, WorkspaceID: e.WorkspaceID, Target: e.Target,
			Outcome: "ok", Code: e.Code, Security: e.Security}
		switch {
		case e.Pending:
			w.Outcome = protocol.AuditOutcomeNotRecorded
		case e.Code != 0:
			w.Outcome = "error"
		}
		// Entries recorded before an unknown question's entry named no
		// workspace may still name one.
		if e.Code == protocol.CodeNotFound && slices.Contains(questionAuditMethods, e.Method) {
			w.WorkspaceID = ""
		}
		out.Entries = append(out.Entries, w)
	}
	if len(entries) == limit {
		out.NextBefore = entries[len(entries)-1].Seq
	}
	return out, nil
}
