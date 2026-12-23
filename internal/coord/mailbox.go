package coord

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/evidence"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// Send rate per run: a token bucket that lets a burst of replies through
// and then throttles to one message per refill interval.
const (
	sendBurst  = 5
	sendRefill = 5 * time.Second
)

// Evidence capture may perform bounded Git and transcript I/O. Keep the
// request finite even when the connection remains open.
var reportCaptureTimeout = 2 * time.Minute

var errReportCaptureTimeout = errors.New("evidence capture time limit")

const (
	inboxBurst  = 10
	inboxRefill = time.Second
)

// requestBurst/refill bound transport work independently of mutation effects.
// Native observations and lifecycle reports have independent bounded budgets
// so background helpers cannot starve foreground coordination.
const (
	requestBurst  = 30
	requestRefill = time.Second
)

var coordinationCapabilities = []string{
	protocol.MethodCoordStatus,
	protocol.MethodCoordSend,
	protocol.MethodCoordInbox,
	protocol.MethodCoordAsk,
	protocol.MethodCoordReply,
	protocol.MethodCoordReport,
}

// ownStatus is Status with what held the run's own VM back, for the
// agent's status command. Hooks read Status and are not told.
func (s *Service) ownStatus(ctx context.Context, run domain.RunID, p protocol.CoordStatusParams) (protocol.CoordStatusResult, *protocol.Error) {
	status, rpcErr := s.status(ctx, run, p)
	if rpcErr == nil {
		s.peerRisks(ctx, run, &status)
	}
	if rpcErr == nil && s.cfg.Held != nil {
		status.VMHeldBack = s.cfg.Held.Held(run).Lines
	}
	if rpcErr == nil && s.cfg.CarryMail != nil {
		carried, err := s.cfg.CarryMail.Confined(ctx, run)
		if err != nil {
			return protocol.CoordStatusResult{}, internalError(protocol.MethodCoordStatus, err)
		}
		status.Carried = carried
	}
	return status, rpcErr
}

// Status answers coord.status for run: who it is, exactly the peers it
// may message, and how many messages are waiting.
func (s *Service) Status(ctx context.Context, run domain.RunID) (protocol.CoordStatusResult, *protocol.Error) {
	return s.status(ctx, run, protocol.CoordStatusParams{Full: true})
}

func (s *Service) status(ctx context.Context, run domain.RunID, p protocol.CoordStatusParams) (protocol.CoordStatusResult, *protocol.Error) {
	const method = protocol.MethodCoordStatus
	if !s.enterRun(run) {
		return protocol.CoordStatusResult{}, runClosing(method)
	}
	defer s.leaveRun(run)
	self, rpcErr := s.resolveRun(ctx, method, run)
	if rpcErr != nil {
		return protocol.CoordStatusResult{}, rpcErr
	}
	capabilities := []string{protocol.MethodCoordStatus}
	if !self.Status.Terminal() && s.cfg.Development != nil {
		available, err := s.cfg.Development.Capabilities(ctx, run)
		if err != nil {
			return protocol.CoordStatusResult{}, rpcError(method, err)
		}
		for _, capability := range available {
			if isDevelopmentMethod(capability) {
				capabilities = appendCapability(capabilities, capability)
			}
		}
	}
	if !self.Status.Terminal() && s.cfg.Copies != nil && s.cfg.Copies.CanCopy(ctx, run) {
		capabilities = appendCapability(capabilities, protocol.CapabilityRunCopy)
	}
	if capabilities, rpcErr = s.memoryCapabilities(ctx, self, capabilities); rpcErr != nil {
		return protocol.CoordStatusResult{}, rpcErr
	}
	startPR := 0
	if self.StartPR != nil {
		startPR = self.StartPR.Number
	}
	if s.cfg.Disabled {
		task, taskBytes, taskTruncated := boundStatusText(self.Task)
		return protocol.CoordStatusResult{
			WireVersion: protocol.CoordWireVersion, RunID: string(self.ID),
			WorkspaceID: string(self.WorkspaceID), MemberID: string(self.MemberID),
			BranchFixed: self.BranchSource != "" || self.WorkingBranch != "", ReviewBase: self.BaseBranch, PullRequest: startPR,
			Task: task, TaskBytes: taskBytes, TaskTruncated: taskTruncated,
			Peers: []protocol.CoordPeer{}, Capabilities: capabilities,
		}, nil
	}

	var lineage []domain.RunID
	parent := ""
	if s.cfg.Children != nil {
		var err error
		if lineage, err = s.cfg.Children.Lineage(ctx, run); err != nil {
			return protocol.CoordStatusResult{}, internalError(method, err)
		}
		parent = string(self.ParentRunID)
		if !self.Status.Terminal() {
			available, err := s.cfg.Children.Capabilities(ctx, run)
			if err != nil {
				return protocol.CoordStatusResult{}, rpcError(method, err)
			}
			for _, capability := range available {
				capabilities = appendCapability(capabilities, capability)
			}
		}
	}
	peers, total, matches, err := s.statusPeers(ctx, self, lineage, p)
	if err != nil {
		return protocol.CoordStatusResult{}, internalError(method, err)
	}
	unread, err := s.cfg.Mail.CountUnackedRunMessages(ctx, run)
	if err != nil {
		return protocol.CoordStatusResult{}, internalError(method, err)
	}
	task, taskBytes, taskTruncated := boundStatusText(self.Task)
	for _, capability := range coordinationCapabilities {
		capabilities = appendCapability(capabilities, capability)
	}
	on, err := s.questionsOn(ctx, self)
	if err != nil {
		return protocol.CoordStatusResult{}, internalError(method, err)
	}
	if on {
		capabilities = appendCapability(capabilities, protocol.CapabilityReportQuestions)
		if s.cfg.PictureQuestions {
			capabilities = appendCapability(capabilities, protocol.CapabilityAskPictures)
		}
		if s.mailWakes(self) {
			capabilities = appendCapability(capabilities, protocol.CapabilityAskOwner)
		}
	}
	return protocol.CoordStatusResult{
		WireVersion: protocol.CoordWireVersion, RunID: string(self.ID),
		WorkspaceID: string(self.WorkspaceID), MemberID: string(self.MemberID),
		BranchFixed: self.BranchSource != "" || self.WorkingBranch != "", ReviewBase: self.BaseBranch, PullRequest: startPR,
		Task: task, TaskBytes: taskBytes, TaskTruncated: taskTruncated,
		ParentRunID: parent, Peers: peers, PeerTotal: total, MatchTotal: matches,
		PeersTruncated: total > len(peers), Unread: unread,
		Capabilities: capabilities, Protected: self.Protected,
	}, nil
}

func appendCapability(capabilities []string, capability string) []string {
	for _, existing := range capabilities {
		if existing == capability {
			return capabilities
		}
	}
	return append(capabilities, capability)
}

// boundStatusFiles caps one peer's overlapping files for coord.status and
// reports the uncapped total and whether the cap dropped any.
func boundStatusFiles(all []string) ([]string, int, bool) {
	files := make([]string, 0, min(len(all), protocol.CoordMaxStatusFiles))
	for _, file := range all {
		if len(files) == protocol.CoordMaxStatusFiles {
			break
		}
		path, _, _ := boundStatusText(file)
		files = append(files, path)
	}
	return files, len(all), len(all) > len(files)
}

func rpcError(method string, err error) *protocol.Error {
	if err == nil {
		return nil
	}
	var rpcErr *protocol.Error
	if errors.As(err, &rpcErr) && rpcErr != nil {
		copyErr := *rpcErr
		if copyErr.Message == "" {
			copyErr.Message = method + ": request failed"
		}
		return &copyErr
	}
	code := protocol.CodeInternal
	switch {
	case errors.Is(err, permissions.ErrDenied):
		code = protocol.CodeDenied
	case errors.Is(err, store.ErrIdempotencyConflict), errors.Is(err, store.ErrConflict):
		code = protocol.CodeConflict
	case errors.Is(err, store.ErrNotFound):
		code = protocol.CodeNotFound
	}
	return &protocol.Error{Code: code, Message: method + ": " + err.Error()}
}

// transportBudget names the per-run allowance a request spends. A report
// that decides the run's state gets its own: a native harness reports every
// tool use against the lifecycle budget, so a busy turn would otherwise
// spend the allowance its own end, its questions or its held background
// tasks need.
func transportBudget(method string, params json.RawMessage) string {
	switch method {
	case protocol.MethodCoordHookStatus:
		return "hook"
	case protocol.MethodRunReport:
		if turnStateReport(params) {
			return "turn state"
		}
		return "lifecycle"
	}
	return "transport"
}

// turnStateReport reports whether a run.report starts or ends the agent's
// turn, opens, closes or clears a question, or keeps the run waiting on
// background tasks. A replace is a full snapshot that pi and omp attach to
// every heartbeat, so it counts as a tool report. Whether a stop ended the
// turn or failed it is the scheduler's to judge.
func turnStateReport(params json.RawMessage) bool {
	var p struct {
		State        string `json:"state"`
		Reason       string `json:"reason"`
		Tasks        int    `json:"tasks"`
		TurnStart    bool   `json:"turn_start"`
		InputUpdates []struct {
			Operation string `json:"operation"`
		} `json:"input_updates"`
	}
	if json.Unmarshal(params, &p) != nil {
		return false
	}
	if _, legacyTasks := agentstatus.Legacy(agentstatus.State(p.State), reportReason(p.Reason)); p.State == string(agentstatus.Idle) || p.TurnStart ||
		(p.State == string(agentstatus.Working) && (p.Tasks > 0 || legacyTasks > 0)) {
		return true
	}
	for _, u := range p.InputUpdates {
		if u.Operation != "replace" {
			return true
		}
	}
	return false
}

func (s *Service) transportAllowed(run domain.RunID, budget string) bool {
	buckets := s.requestBuckets
	switch budget {
	case "hook":
		buckets = s.hookBuckets
	case "lifecycle":
		buckets = s.lifecycleBuckets
	case "turn state":
		buckets = s.turnBuckets
	}
	return s.spend(buckets, run, requestBurst, requestRefill)
}

func transportRateError(budget string) *protocol.Error {
	code := protocol.CodeUnavailable
	if budget == "transport" {
		code = protocol.CodeConflict
	}
	return &protocol.Error{
		Code: code,
		Message: fmt.Sprintf("coord: %s request rate limit exceeded (burst %d, 1 request per %ds)",
			budget, requestBurst, int(requestRefill.Seconds())),
	}
}

func boundStatusText(value string) (string, int, bool) {
	return statusText(value, protocol.CoordMaxStatusTaskBytes)
}

func statusText(value string, max int) (string, int, bool) {
	total := len(value)
	if total <= max {
		return cleanCoordText(value, max), total, false
	}
	bounded := value[:max]
	for len(bounded) > 0 && !utf8.ValidString(bounded) {
		bounded = bounded[:len(bounded)-1]
	}
	return cleanCoordText(bounded, max), total, true
}

// Send answers coord.send from run. The sender is the connected socket, not
// a wire parameter. Every mutation requires an idempotency key.
func (s *Service) Send(ctx context.Context, from domain.RunID, p protocol.CoordSendParams) (protocol.CoordSendResult, *protocol.Error) {
	const method = protocol.MethodCoordSend
	if s.cfg.Disabled {
		return protocol.CoordSendResult{}, unavailable(method)
	}
	if !s.enterRun(from) {
		return protocol.CoordSendResult{}, runClosing(method)
	}
	defer s.leaveRun(from)
	to := domain.RunID(p.ToRunID)
	if err := validateMessageParams(method, from, to, p.Body, p.IdempotencyKey); err != nil {
		return protocol.CoordSendResult{}, err
	}
	msg, recipient, rpcErr := s.sendMessage(ctx, method, from, to, p.Body,
		store.RunMessageKindMessage, "", p.IdempotencyKey, false)
	if rpcErr != nil {
		return protocol.CoordSendResult{}, rpcErr
	}
	status, rpcErr := s.receiptStatus(ctx, method, to, recipient)
	if rpcErr != nil {
		return protocol.CoordSendResult{}, rpcErr
	}
	result := protocol.CoordSendResult{MessageID: msg.ID, RecipientStatus: status}
	hint, rpcErr := s.resumeHint(ctx, method, msg, recipient)
	if rpcErr != nil {
		return protocol.CoordSendResult{}, rpcErr
	}
	if hint != "" {
		result.RecipientStatus, result.Hint = string(recipient), hint
	}
	if !recipient.Terminal() && msg.DeliveredAt == nil && s.cfg.SuccessStands != nil && s.cfg.SuccessStands(ctx, to) {
		reopens, err := s.reopens(ctx, to, []string{msg.ID})
		if err != nil {
			return protocol.CoordSendResult{}, internalError(method, err)
		}
		if !reopens {
			result.Hint = fmt.Sprintf("The message is in the session's inbox. The session is done, and this message does not reopen it. To ask it for work: `%s ask --to %s --body '<question>'`",
				s.cli(ctx, from), to)
		}
	}
	return result, nil
}

// Ask answers coord.ask, creating a durable question whose ID is also its
// correlation ID. A retry with the same key returns the original question.
func (s *Service) Ask(ctx context.Context, from domain.RunID, p protocol.CoordAskParams) (protocol.CoordAskResult, *protocol.Error) {
	const method = protocol.MethodCoordAsk
	if s.cfg.Disabled {
		return protocol.CoordAskResult{}, unavailable(method)
	}
	if !s.enterRun(from) {
		return protocol.CoordAskResult{}, runClosing(method)
	}
	defer s.leaveRun(from)
	switch p.To {
	case protocol.CoordAskOwner:
		return s.askOwner(ctx, from, p)
	case "":
	default:
		return protocol.CoordAskResult{}, invalidParams(method, fmt.Sprintf("to must be %q or left out", protocol.CoordAskOwner))
	}
	if !p.Empty() || p.Replaces != "" {
		return protocol.CoordAskResult{}, invalidParams(method, "options, pick, reason, default, deadline_minutes, urgency, in_person, group and replaces are only for to owner")
	}
	to := domain.RunID(p.ToRunID)
	if err := validateMessageParams(method, from, to, p.Body, p.IdempotencyKey); err != nil {
		return protocol.CoordAskResult{}, err
	}
	msg, recipient, rpcErr := s.sendMessage(ctx, method, from, to, p.Body,
		store.RunMessageKindQuestion, "", p.IdempotencyKey, false)
	if rpcErr != nil {
		return protocol.CoordAskResult{}, rpcErr
	}
	status, rpcErr := s.receiptStatus(ctx, method, to, recipient)
	if rpcErr != nil {
		return protocol.CoordAskResult{}, rpcErr
	}
	hint, rpcErr := s.resumeHint(ctx, method, msg, recipient)
	if rpcErr != nil {
		return protocol.CoordAskResult{}, rpcErr
	}
	if hint != "" {
		status = string(recipient)
	}
	return protocol.CoordAskResult{QuestionID: msg.ID, RecipientStatus: status, Hint: hint}, nil
}

// resumeHint says, for the receipt of msg to a session that had ended, that
// the message opens it again, and to one open whose sandbox did not start,
// that it has it tried again; empty for the retry of one sent before the
// end.
func (s *Service) resumeHint(ctx context.Context, method string, msg *store.RunMessage, recipient domain.RunStatus) (string, *protocol.Error) {
	if !recipient.Terminal() {
		if s.cfg.Children == nil || msg.AckedAt != nil {
			return "", nil
		}
		why, err := s.cfg.Children.ReopenFailed(ctx, msg.ToRun, msg.FromRun, msg.CreatedAt)
		if err != nil {
			return "", internalError(method, err)
		}
		if why == "" {
			return "", nil
		}
		s.cfg.Children.Kick()
		return "The subsession's sandbox did not start last time: " + why + ". Cloudfield tries again now, and the subsession then reads this message with the others that wait.", nil
	}
	if msg.RetiredAt != nil {
		return "The subsession ended without reading this message. To have it read, send it again with a new idempotency key.", nil
	}
	to, err := s.cfg.Store.GetRun(ctx, msg.ToRun)
	if err != nil {
		return "", internalError(method, err)
	}
	if to.FinishedAt != nil && msg.CreatedAt.Before(*to.FinishedAt) {
		return "", nil
	}
	return "The subsession had ended. It opens again in the same conversation and then reads this message.", nil
}

// Reply answers coord.reply. It routes only to the original question sender,
// and permits the reply after normal overlap grace has expired. The question
// itself is the authorization relationship; an unrelated message cannot use
// this path to bypass radar authorization.
func (s *Service) Reply(ctx context.Context, from domain.RunID, p protocol.CoordReplyParams) (protocol.CoordReplyResult, *protocol.Error) {
	const method = protocol.MethodCoordReply
	if s.cfg.Disabled {
		return protocol.CoordReplyResult{}, unavailable(method)
	}
	if !s.enterRun(from) {
		return protocol.CoordReplyResult{}, runClosing(method)
	}
	defer s.leaveRun(from)
	if p.QuestionID == "" {
		return protocol.CoordReplyResult{}, invalidParams(method, "question_id is required")
	}
	if p.Body == "" {
		return protocol.CoordReplyResult{}, invalidParams(method, "body is required")
	}
	if len(p.Body) > protocol.CoordMaxBodyBytes {
		return protocol.CoordReplyResult{}, invalidParams(method,
			fmt.Sprintf("body exceeds %d bytes", protocol.CoordMaxBodyBytes))
	}
	if p.IdempotencyKey == "" {
		return protocol.CoordReplyResult{}, invalidParams(method, "idempotency_key is required")
	}
	if len([]byte(p.IdempotencyKey)) > protocol.CoordMaxIdempotencyKeyBytes ||
		strings.ContainsAny(p.IdempotencyKey, "\x00\r\n") {
		return protocol.CoordReplyResult{}, invalidParams(method, "idempotency_key is invalid")
	}
	if strings.HasPrefix(p.IdempotencyKey, questionMailPrefix) {
		return protocol.CoordReplyResult{}, invalidParams(method, questionMailKeyRefusal)
	}
	question, err := s.cfg.Mail.GetQuestion(ctx, p.QuestionID)
	if errors.Is(err, store.ErrNotFound) {
		return protocol.CoordReplyResult{}, &protocol.Error{
			Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: unknown question %s", method, p.QuestionID),
		}
	}
	if err != nil {
		return protocol.CoordReplyResult{}, internalError(method, err)
	}
	self, serr := s.cfg.Store.GetRun(ctx, from)
	if errors.Is(serr, store.ErrNotFound) {
		return protocol.CoordReplyResult{}, &protocol.Error{
			Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: unknown session %s", method, from),
		}
	}
	if serr != nil {
		return protocol.CoordReplyResult{}, internalError(method, serr)
	}
	if rpcErr := s.ownerReaches(ctx, method, self); rpcErr != nil {
		return protocol.CoordReplyResult{}, rpcErr
	}
	if question.ToRun != from {
		return protocol.CoordReplyResult{}, &protocol.Error{
			Code:    protocol.CodeDenied,
			Message: fmt.Sprintf("%s: question %s is not addressed to session %s", method, p.QuestionID, from),
		}
	}
	if question.FromRun == "" || question.FromRun == from {
		return protocol.CoordReplyResult{}, invalidParams(method, "question_id does not identify a reply target")
	}
	msg, _, rpcErr := s.sendMessage(ctx, method, from, question.FromRun, p.Body,
		store.RunMessageKindReply, p.QuestionID, p.IdempotencyKey, true)
	if rpcErr != nil {
		return protocol.CoordReplyResult{}, rpcErr
	}
	return protocol.CoordReplyResult{MessageID: msg.ID}, nil
}

// Inbox answers coord.inbox for run: acknowledge the previous batch, then
// return the next one unless ack_only is set. A body a carried session
// outside run's tree sent, or a notice relayed about one, reads as the
// line (carry.Reads). If no batch is ready, wait_seconds performs one
// bounded server-side wait without polling.
func (s *Service) Inbox(ctx context.Context, run domain.RunID, p protocol.CoordInboxParams) (protocol.CoordInboxResult, *protocol.Error) {
	const method = protocol.MethodCoordInbox
	if s.cfg.Disabled {
		return protocol.CoordInboxResult{}, unavailable(method)
	}
	begun := s.turnBegun(run)
	if !s.enterRun(run) {
		return protocol.CoordInboxResult{}, runClosing(method)
	}
	defer s.leaveRun(run)
	if !p.AckOnly {
		s.mu.Lock()
		if _, refused := s.mailRefusals[run]; refused {
			s.mailRefusals[run] = true
		}
		s.mu.Unlock()
	}
	if p.WaitSeconds < 0 || p.WaitSeconds > protocol.CoordMaxInboxWaitSeconds {
		return protocol.CoordInboxResult{}, invalidParams(method,
			fmt.Sprintf("wait_seconds must be between 0 and %d", protocol.CoordMaxInboxWaitSeconds))
	}
	if !s.allowInbox(run) {
		return protocol.CoordInboxResult{}, &protocol.Error{
			Code: protocol.CodeConflict,
			Message: fmt.Sprintf("%s: rate limit exceeded (burst %d, 1 read per %ds)",
				method, inboxBurst, int(inboxRefill.Seconds())),
		}
	}
	self, rpcErr := s.resolveRun(ctx, method, run)
	if rpcErr != nil {
		return protocol.CoordInboxResult{}, rpcErr
	}
	if rpcErr := s.ownerReaches(ctx, method, self); rpcErr != nil {
		return protocol.CoordInboxResult{}, rpcErr
	}
	if p.AckOnly {
		token, acked, err := s.cfg.Mail.AckRunMessages(ctx, run, p.AckToken)
		if err != nil {
			return protocol.CoordInboxResult{}, internalError(method, err)
		}
		if acked {
			s.kickOutbox()
		}
		more, err := s.cfg.Mail.CountUndeliveredRunMessages(ctx, run)
		if err != nil {
			return protocol.CoordInboxResult{}, internalError(method, err)
		}
		return protocol.CoordInboxResult{AckToken: token, Acked: acked, More: more}, nil
	}
	var waiter chan struct{}
	if p.WaitSeconds > 0 {
		// Register before the first read so Release cannot race with a
		// waiter that has not yet installed its wake channel.
		waiter = s.waiter(run)
		defer s.releaseWaiter(run, waiter)
	}
	msgs, token, acked, err := s.cfg.Mail.DeliverRunMessages(ctx, run, p.AckToken, protocol.CoordMaxUnread)
	if err != nil {
		return protocol.CoordInboxResult{}, internalError(method, err)
	}
	if acked {
		s.kickOutbox()
	}
	if len(msgs) == 0 && waiter != nil {
		// Close the race between the first read and waiter registration by
		// reading once more before sleeping.
		msgs, token, _, err = s.cfg.Mail.DeliverRunMessages(ctx, run, "", protocol.CoordMaxUnread)
		if err != nil {
			return protocol.CoordInboxResult{}, internalError(method, err)
		}
		if len(msgs) == 0 {
			timer := time.NewTimer(time.Duration(p.WaitSeconds) * time.Second)
			select {
			case <-waiter:
			case <-timer.C:
			case <-ctx.Done():
			case <-s.serveCtx.Done():
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			if ctx.Err() == nil && s.serveCtx.Err() == nil {
				msgs, token, _, err = s.cfg.Mail.DeliverRunMessages(ctx, run, "", protocol.CoordMaxUnread)
				if err != nil {
					return protocol.CoordInboxResult{}, internalError(method, err)
				}
			}
		}
	}
	out := make([]protocol.CoordMessage, 0, len(msgs))
	reads := s.cfg.CarriedReads.Reads(carry.Viewer{Member: self.MemberID, Run: self.ID})
	for _, m := range msgs {
		item := protocol.CoordMessage{
			ID:            m.ID,
			Kind:          string(m.Kind),
			CorrelationID: m.CorrelationID,
			FromRunID:     string(m.FromRun),
			Body:          m.Body,
			CreatedAt:     m.CreatedAt.UTC().Format(time.RFC3339),
		}
		if m.Kind == store.RunMessageKindMessage && m.CorrelationID != "" {
			report, rerr := s.cfg.Mail.GetCoordReport(ctx, m.CorrelationID)
			if rerr != nil && !errors.Is(rerr, store.ErrNotFound) {
				return protocol.CoordInboxResult{}, internalError(method, rerr)
			}
			if rerr == nil && report.RunID == m.FromRun {
				item.Kind, item.Outcome = protocol.CoordMessageKindReport, string(report.Outcome)
				// A caller from before report bodies prints body alone.
				switch {
				case report.Body == "":
				case p.ReportBodies:
					item.ReportBody = report.Body
				default:
					item.Body += "\n\n" + report.Body
				}
			}
		}
		if line := reads.Line(ctx, cmp.Or(m.SourceRun, m.FromRun)); line != "" {
			item.Body, item.ReportBody = line, ""
		}
		out = append(out, item)
	}
	more, err := s.cfg.Mail.CountUndeliveredRunMessages(ctx, run)
	if err != nil {
		return protocol.CoordInboxResult{}, internalError(method, err)
	}
	s.noteRead(ctx, run, begun, out)
	if len(msgs) > 0 {
		ids := make([]string, len(msgs))
		for i, m := range msgs {
			ids[i] = m.ID
		}
		reopens, err := s.reopens(ctx, run, ids)
		if err != nil {
			slog.Warn("coord: read whether mail reopens a session", "run", run, "error", err)
		} else if reopens {
			s.reopen(run, s.now())
		}
	}
	return protocol.CoordInboxResult{Messages: out, AckToken: token, Acked: acked, More: more}, nil
}

// resolveRun loads the run that calls, mapping the unknown case to
// CodeNotFound.
func (s *Service) resolveRun(ctx context.Context, method string, run domain.RunID) (*domain.Run, *protocol.Error) {
	return resolveWith(ctx, method, run, s.cfg.Self)
}

// resolvePeer is resolveRun for a run the caller names.
func (s *Service) resolvePeer(ctx context.Context, method string, run domain.RunID) (*domain.Run, *protocol.Error) {
	return resolveWith(ctx, method, run, s.cfg.Store.GetRun)
}

func resolveWith(ctx context.Context, method string, run domain.RunID, get func(context.Context, domain.RunID) (*domain.Run, error)) (*domain.Run, *protocol.Error) {
	r, err := get(ctx, run)
	if errors.Is(err, store.ErrNotFound) {
		return nil, unknownRun(method, run)
	}
	if err != nil {
		return nil, internalError(method, err)
	}
	return r, nil
}

func unknownRun(method string, run domain.RunID) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: unknown session %s", method, run)}
}

// CoordReport reserves an outcome before evidence capture. Live interactive
// runs may supersede earlier terminal reports; background runs keep one
// terminal slot. Failed capture leaves the reservation retryable.
func (s *Service) CoordReport(ctx context.Context, run domain.RunID, p protocol.CoordReportParams) (protocol.CoordReportResult, *protocol.Error) {
	const method = protocol.MethodCoordReport
	if s.cfg.Disabled {
		return protocol.CoordReportResult{}, unavailable(method)
	}
	if !s.enterRun(run) {
		return protocol.CoordReportResult{}, runClosing(method)
	}
	runHeld := true
	defer func() {
		if runHeld {
			s.leaveRun(run)
		}
	}()
	if p.Outcome != protocol.CoordOutcomeSuccess && p.Outcome != protocol.CoordOutcomeFailure &&
		p.Outcome != protocol.CoordOutcomeBlocked && p.Outcome != protocol.CoordOutcomeNeedsInput &&
		p.Outcome != protocol.CoordOutcomeWaiting && p.Outcome != protocol.CoordOutcomeAnswered {
		return protocol.CoordReportResult{}, invalidParams(method, "outcome must be \"success\", \"failure\", \"blocked\", \"needs-input\", \"waiting\", or \"answered\"")
	}
	switch {
	case p.WaitingFor != "" && p.Outcome != protocol.CoordOutcomeWaiting:
		return protocol.CoordReportResult{}, invalidParams(method, "waiting_for is only valid with the \"waiting\" outcome")
	case p.WaitingFor != "" && p.WaitingFor != protocol.CoordWaitingForAgents &&
		p.WaitingFor != protocol.CoordWaitingForCI && p.WaitingFor != protocol.CoordWaitingForProcess:
		return protocol.CoordReportResult{}, invalidParams(method, "waiting_for must be \"agents\", \"ci\", or \"process\"")
	}
	if p.IdempotencyKey == "" {
		return protocol.CoordReportResult{}, invalidParams(method, "idempotency_key is required")
	}
	if len([]byte(p.IdempotencyKey)) > protocol.CoordMaxIdempotencyKeyBytes ||
		strings.ContainsAny(p.IdempotencyKey, "\x00\r\n") {
		return protocol.CoordReportResult{}, invalidParams(method, "idempotency_key is invalid")
	}
	if len([]byte(p.Summary)) > protocol.CoordMaxSummaryBytes {
		return protocol.CoordReportResult{}, invalidParams(method,
			fmt.Sprintf("summary exceeds %d bytes", protocol.CoordMaxSummaryBytes))
	}
	summary := cleanCoordText(p.Summary, protocol.CoordMaxSummaryBytes)
	if summary == "" {
		return protocol.CoordReportResult{}, invalidParams(method, "summary is required")
	}
	final := p.Outcome == protocol.CoordOutcomeSuccess || p.Outcome == protocol.CoordOutcomeFailure || p.Outcome == protocol.CoordOutcomeBlocked
	if p.Body != "" && !final {
		return protocol.CoordReportResult{}, invalidParams(method, "body is only valid with the \"success\", \"failure\" or \"blocked\" outcome")
	}
	if err := protocol.ValidateReportBody(summary, p.Body); err != nil {
		return protocol.CoordReportResult{}, invalidParams(method, err.Error())
	}
	body := strings.ReplaceAll(p.Body, "\r\n", "\n")
	specs, problem := parseUntil(p.Outcome, p.Until)
	if problem != "" {
		return protocol.CoordReportResult{}, invalidParams(method, problem)
	}
	if len(p.Questions) > 0 {
		self, rpcErr := s.resolveRun(ctx, method, run)
		if rpcErr != nil {
			return protocol.CoordReportResult{}, rpcErr
		}
		on, err := s.questionsOn(ctx, self)
		if err != nil {
			return protocol.CoordReportResult{}, internalError(method, err)
		}
		if !on {
			p.Questions = nil
		} else if problem := validateReportQuestions(p.Questions, s.cfg.PictureQuestions); problem != "" {
			return protocol.CoordReportResult{}, invalidParams(method, problem)
		}
		p.Questions = slices.Clone(p.Questions)
		for i := range p.Questions {
			var problem string
			if p.Questions[i].CoordQuestionChoice, problem, err = s.resolvePictures(ctx, self, p.Questions[i].CoordQuestionChoice); err != nil {
				return protocol.CoordReportResult{}, internalError(method, err)
			} else if problem != "" {
				return protocol.CoordReportResult{}, invalidParams(method, fmt.Sprintf("question %d: %s", i+1, problem))
			}
		}
	}
	if p.Outcome == protocol.CoordOutcomeNeedsInput || p.Outcome == protocol.CoordOutcomeWaiting || p.Outcome == protocol.CoordOutcomeAnswered {
		s.forgetMailRefusal(run)
		return s.reportState(ctx, run, p, summary, specs)
	}
	if len(p.EvidenceRefs) >= protocol.CoordMaxEvidenceRefs {
		return protocol.CoordReportResult{}, invalidParams(method,
			fmt.Sprintf("evidence_refs exceeds %d user entries", protocol.CoordMaxEvidenceRefs-1))
	}
	refs := make([]string, len(p.EvidenceRefs))
	for i, ref := range p.EvidenceRefs {
		if ref == "" || len([]byte(ref)) > protocol.CoordMaxEvidenceRefBytes ||
			strings.ContainsAny(ref, "\x00\r\n\t") ||
			strings.HasPrefix(ref, "/") || strings.HasPrefix(ref, `\`) {
			return protocol.CoordReportResult{}, invalidParams(method, "evidence_refs contains an invalid reference")
		}
		refs[i] = ref
	}
	self, rpcErr := s.resolveRun(ctx, method, run)
	if rpcErr != nil {
		return protocol.CoordReportResult{}, rpcErr
	}
	if s.cfg.Evidence == nil {
		return protocol.CoordReportResult{}, internalError(method, ErrNoEvidenceCapture)
	}
	lock := s.reportLock(run)
	lock.Lock()
	lockHeld := true
	defer func() {
		if lockHeld {
			lock.Unlock()
		}
	}()
	existingFinalized := false
	if prior, err := s.cfg.Mail.GetCoordReportByIdempotency(ctx, run, p.IdempotencyKey); err == nil {
		existingFinalized = prior != nil && prior.State == store.CoordReportFinalized
	} else if !errors.Is(err, store.ErrNotFound) {
		return protocol.CoordReportResult{}, internalError(method, err)
	}
	// Before the subsession check, so the one pass an inbox read buys is
	// spent on the next report and never on a later one.
	if p.Outcome == protocol.CoordOutcomeBlocked {
		s.forgetMailRefusal(run)
	} else if !existingFinalized {
		if rpcErr := s.refuseUnreadMail(ctx, run); rpcErr != nil {
			return protocol.CoordReportResult{}, rpcErr
		}
	}
	// child.start takes the same lock, so no child is reserved between this
	// check and the report's finalization.
	if s.cfg.Children != nil && !existingFinalized {
		if err := s.cfg.Children.ValidateReport(ctx, run, store.CoordOutcome(p.Outcome)); err != nil {
			return protocol.CoordReportResult{}, rpcError(method, err)
		}
	}
	nextAction := "review retained evidence"
	switch p.Outcome {
	case protocol.CoordOutcomeFailure:
		nextAction = "review failure evidence and retry if authorized"
	case protocol.CoordOutcomeBlocked:
		nextAction = "resolve the blocker using the retained evidence"
	}
	report := &store.CoordReport{
		WorkspaceID: self.WorkspaceID, RunID: run, Outcome: store.CoordOutcome(p.Outcome),
		Summary: summary, NextAction: nextAction, EvidenceRefs: refs, IdempotencyKey: p.IdempotencyKey, Body: body,
	}
	supersededMessage := fmt.Sprintf("%s: the report under idempotency_key %q was superseded; report again with a new idempotency key", method, p.IdempotencyKey)
	if _, err := s.cfg.Mail.GetCoordStateReport(ctx, run, p.IdempotencyKey); err == nil {
		return protocol.CoordReportResult{}, reusedKey(p.IdempotencyKey)
	} else if !errors.Is(err, store.ErrNotFound) {
		return protocol.CoordReportResult{}, internalError(method, err)
	}
	_, err := s.cfg.Mail.ReserveCoordReport(ctx, report)
	if errors.Is(err, store.ErrCoordReportConflict) ||
		errors.Is(err, store.ErrCoordReportIdempotencyConflict) ||
		errors.Is(err, store.ErrCoordReportSuperseded) {
		message := fmt.Sprintf("%s: session %s already reported success or failure under another idempotency key", method, run)
		switch {
		case errors.Is(err, store.ErrCoordReportIdempotencyConflict):
			message = fmt.Sprintf("%s: idempotency_key %q was used with different report inputs", method, p.IdempotencyKey)
		case errors.Is(err, store.ErrCoordReportSuperseded):
			message = supersededMessage
		}
		return protocol.CoordReportResult{}, &protocol.Error{Code: protocol.CodeConflict, Message: message}
	}
	if err != nil {
		return protocol.CoordReportResult{}, internalError(method, err)
	}
	if report.State == store.CoordReportFinalized && report.PublishedAt != nil {
		if err = s.endWaits(context.WithoutCancel(ctx), run, p.Outcome, report.CreatedAt); err != nil {
			return protocol.CoordReportResult{}, internalError(method, err)
		}
		result := coordReportResult(report)
		if rpcErr := s.reportQuestionsDone(context.WithoutCancel(ctx), run, p, summary, &result); rpcErr != nil {
			return protocol.CoordReportResult{}, rpcErr
		}
		return result, nil
	}

	var packet protocol.EvidencePacket
	if report.State == store.CoordReportFinalized {
		var loadErr error
		packet, loadErr = s.loadReportPacket(ctx, report)
		if loadErr != nil {
			return protocol.CoordReportResult{}, internalError(method, loadErr)
		}
	} else {
		captureCtx, cancel := context.WithTimeoutCause(ctx, reportCaptureTimeout, errReportCaptureTimeout)
		packet, err = s.cfg.Evidence.Capture(captureCtx, evidence.Request{
			RunID: run, Origin: store.EvidenceOrigin{Kind: store.EvidenceOriginRun, ID: string(run)},
			PublicationOwner: store.EvidencePublicationOwnerCoordReport,
			Trigger:          store.EvidenceReport, Objective: self.Task, IdempotencyKey: report.IdempotencyKey,
			NextAction: report.NextAction, Provenance: "coord.report",
		})
		timedOut := errors.Is(context.Cause(captureCtx), errReportCaptureTimeout)
		cancel()
		if err != nil && timedOut {
			return protocol.CoordReportResult{}, internalError(method, fmt.Errorf(
				"capture evidence: ran out of time (the limit is %s); the work is not lost, report again: %w", reportCaptureTimeout, err))
		}
		if err != nil {
			return protocol.CoordReportResult{}, internalError(method, fmt.Errorf("capture evidence: %w", err))
		}
		if packet.ID == "" {
			return protocol.CoordReportResult{}, internalError(method, errors.New("capture evidence returned an empty packet id"))
		}
		s.rememberReportPacket(report.ID, packet)
		if len(report.EvidenceRefs) >= protocol.CoordMaxEvidenceRefs {
			return protocol.CoordReportResult{}, invalidParams(method,
				fmt.Sprintf("automatic evidence reference exceeds %d entries", protocol.CoordMaxEvidenceRefs))
		}
		report.EvidenceRefs = append(report.EvidenceRefs, packet.ID)
	}
	if report.State == store.CoordReportPending {
		_, err = s.cfg.Mail.FinalizeCoordReport(ctx, report)
		if errors.Is(err, store.ErrCoordReportSuperseded) {
			return protocol.CoordReportResult{}, &protocol.Error{Code: protocol.CodeConflict, Message: supersededMessage}
		}
		if err != nil {
			return protocol.CoordReportResult{}, internalError(method, err)
		}
		if err = s.publishOutcomeNote(ctx, self, report.OutcomeNote); err != nil {
			return protocol.CoordReportResult{}, internalError(method, err)
		}
	}
	if report.State != store.CoordReportFinalized {
		return protocol.CoordReportResult{}, internalError(method, errors.New("coord report did not finalize"))
	}
	if err = s.endWaits(context.WithoutCancel(ctx), run, p.Outcome, report.CreatedAt); err != nil {
		return protocol.CoordReportResult{}, internalError(method, err)
	}
	if report.PublishedAt != nil {
		if err := s.enqueueChildReport(ctx, report); err != nil {
			return protocol.CoordReportResult{}, internalError(method, err)
		}
	}
	if report.PublishedAt == nil {
		if rpcErr := s.publishReportEvidence(ctx, report, packet); rpcErr != nil {
			slog.Warn("coord: report publication deferred", "report_id", report.ID, "error", rpcErr)
		}
	}
	result := coordReportResult(report)
	if rpcErr := s.reportQuestionsDone(context.WithoutCancel(ctx), run, p, summary, &result); rpcErr != nil {
		return protocol.CoordReportResult{}, rpcErr
	}
	return result, nil
}

// publishOutcomeNote records the outcome note a finalized report wrote or
// rewrote, and the pin a rewrite cleared, as changes by the run's owner.
func (s *Service) publishOutcomeNote(ctx context.Context, self *domain.Run, note store.OutcomeNote) error {
	if note.ID == "" {
		return nil
	}
	changes := []events.MemoryAction{events.MemoryActionAdd}
	if note.Rewritten {
		changes[0] = events.MemoryActionRewrite
	}
	if note.Unpinned {
		changes = append(changes, events.MemoryActionUnpin)
	}
	for _, action := range changes {
		if _, err := s.cfg.Bus.Publish(ctx, events.Event{WorkspaceID: self.WorkspaceID, RunID: self.ID, ActorID: self.MemberID,
			Payload: events.MemoryChangePayload{Action: action, NoteID: note.ID, ActorID: self.MemberID}}); err != nil {
			return fmt.Errorf("outcome note %s is written, but its memory.change %s event was not published: %w", note.ID, action, err)
		}
	}
	return nil
}

func coordReportResult(report *store.CoordReport) protocol.CoordReportResult {
	if report == nil {
		return protocol.CoordReportResult{}
	}
	return protocol.CoordReportResult{
		ReportID: report.ID, Outcome: string(report.Outcome), Summary: report.Summary,
		NextAction: report.NextAction, EvidenceRef: lastEvidenceRef(report.EvidenceRefs),
		EvidenceRefs: append([]string(nil), report.EvidenceRefs...), BodyBytes: len(report.Body),
	}
}
func lastEvidenceRef(refs []string) string {
	if len(refs) == 0 {
		return ""
	}
	return refs[len(refs)-1]
}

func (s *Service) loadReportPacket(ctx context.Context, report *store.CoordReport) (protocol.EvidencePacket, error) {
	s.mu.Lock()
	cached, ok := s.reportPackets[report.ID]
	s.mu.Unlock()
	if ok {
		return cached, nil
	}
	if s.cfg.EvidencePackets == nil {
		return protocol.EvidencePacket{}, errors.New("coord: evidence packet lookup is not attached")
	}
	id := lastEvidenceRef(report.EvidenceRefs)
	if id == "" {
		return protocol.EvidencePacket{}, errors.New("coord: finalized report has no evidence packet reference")
	}
	packet, err := s.cfg.EvidencePackets.GetEvidencePacket(ctx, id)
	if err != nil {
		return protocol.EvidencePacket{}, fmt.Errorf("load evidence packet %s: %w", id, err)
	}
	if packet == nil {
		return protocol.EvidencePacket{}, fmt.Errorf("load evidence packet %s: empty packet", id)
	}
	out := protocol.EvidencePacketFromStore(packet)
	s.rememberReportPacket(report.ID, out)
	return out, nil
}

func (s *Service) rememberReportPacket(id string, packet protocol.EvidencePacket) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reportPackets == nil {
		s.reportPackets = make(map[string]protocol.EvidencePacket)
	}
	s.reportPackets[id] = packet
}

// enqueueChildReport preserves a child run's report summary in its parent's
// ordinary inbox, so the parent learns of every outcome through the mail it
// already watches. It retains the actual author and
// requires explicit acknowledgement. The report outbox retries
// inbox-cap/storage failures without spending a peer or rate slot.
func (s *Service) enqueueChildReport(ctx context.Context, report *store.CoordReport) error {
	if s.cfg.Children == nil {
		return nil
	}
	recipient, err := s.cfg.Children.ReportRecipient(ctx, report.RunID)
	if err != nil {
		return fmt.Errorf("subsession report recipient: %w", err)
	}
	if recipient == "" {
		return nil
	}
	target, err := s.cfg.Store.GetRun(ctx, recipient)
	if err != nil {
		return fmt.Errorf("subsession report parent: %w", err)
	}
	if target == nil || target.WorkspaceID != report.WorkspaceID || target.ID == report.RunID {
		return errors.New("subsession report parent is outside the reporting subsession's workspace")
	}
	msg := &store.RunMessage{
		WorkspaceID: report.WorkspaceID, FromRun: report.RunID, ToRun: target.ID,
		Kind: store.RunMessageKindMessage, Body: report.Summary, CorrelationID: report.ID,
		IdempotencyKey: "coord-report-" + string(report.Outcome) + ":" + report.ID + ":" + string(target.ID),
		Quiet:          true,
	}
	if err = s.cfg.Mail.RetireProvisionalReports(ctx, report.RunID, target.ID, report.CreatedAt); err != nil {
		return fmt.Errorf("enqueue subsession report: %w", err)
	}
	created, err := appendRunMessage(ctx, s.cfg.Mail, msg)
	if err != nil {
		return fmt.Errorf("enqueue subsession report: %w", err)
	}
	if created {
		s.wakeInbox(target.ID)
	}
	return nil
}

// publishReportEvidence persists any child-report inbox message, then
// appends deterministic projection events before marking the existing outbox
// row published. A failed step is retried without duplicating prior commits.
func (s *Service) publishReportEvidence(ctx context.Context, report *store.CoordReport, packet protocol.EvidencePacket) error {
	if err := s.enqueueChildReport(ctx, report); err != nil {
		return err
	}
	workspaceID := domain.WorkspaceID(packet.WorkspaceID)
	if workspaceID == "" {
		workspaceID = report.WorkspaceID
	}
	runID := domain.RunID(packet.RunID)
	if runID == "" {
		runID = report.RunID
	}
	eventTime := s.now()
	if report.FinalizedAt != nil {
		eventTime = *report.FinalizedAt
	}
	// The report projection is the existing timeline surface. Keep all
	// fields bounded by the store validation and never put a run/server
	// origin in the human ActorID slot.
	_, err := s.cfg.Bus.Publish(ctx, events.Event{
		ID: store.CoordReportEventID(report.ID), Time: eventTime,
		WorkspaceID: workspaceID, RunID: runID,
		Payload: events.TimelinePayload{
			Kind: events.TimelineReport, ReportID: report.ID,
			Outcome: string(report.Outcome), Summary: report.Summary,
			NextAction: report.NextAction, EvidenceRefs: append([]string(nil), report.EvidenceRefs...),
		},
	})
	if err != nil && !errors.Is(err, events.ErrEventAlreadyExists) {
		return fmt.Errorf("publish report timeline: %w", err)
	}
	// Preserve the evidence packet projection consumed by existing activity
	// subscribers. It has its own deterministic identity and is published
	// before the shared report outbox row is marked complete.
	actor := domain.MemberID("")
	if packet.Origin.Kind == protocol.EvidenceOriginHuman {
		actor = domain.MemberID(packet.Origin.ID)
	}
	unavailable, truncated := 0, 0
	for _, source := range packet.Sources {
		if !source.Available {
			unavailable++
		}
		if source.Truncated {
			truncated++
		}
	}
	_, err = s.cfg.Bus.Publish(ctx, events.Event{
		ID: "coord-report-evidence:" + report.ID, Time: eventTime,
		WorkspaceID: workspaceID, RunID: runID, ActorID: actor,
		Payload: events.EvidencePacketPayload{
			PacketID: packet.ID, WorkspaceID: workspaceID, RunID: runID,
			Origin:    events.EvidenceOriginPayload{Kind: string(packet.Origin.Kind), ID: packet.Origin.ID},
			CreatorID: domain.MemberID(packet.CreatorID), Trigger: string(packet.Trigger),
			EventBoundary: packet.EventBoundary, ExpiresAt: packet.ExpiresAt,
			ExpiredAt: packet.ExpiredAt, Availability: string(packet.Availability),
			ChangedFileCount: len(packet.ChangedFiles), SourceCount: len(packet.Sources),
			UnavailableSourceCount: unavailable, TruncatedSourceCount: truncated,
			UnresolvedFactCount: len(packet.UnresolvedFacts),
		},
	})
	if err != nil && !errors.Is(err, events.ErrEventAlreadyExists) {
		return fmt.Errorf("publish evidence packet: %w", err)
	}
	if err := s.applyRunOutcome(ctx, report); err != nil {
		return err
	}
	eventID := store.CoordReportEventID(report.ID)
	if err := s.cfg.Mail.MarkCoordReportPublished(ctx, report.ID, eventID); err != nil {
		return fmt.Errorf("mark report published: %w", err)
	}
	now := s.now()
	report.PublishedAt = &now
	s.mu.Lock()
	delete(s.reportPackets, report.ID)
	s.mu.Unlock()
	return nil
}

const coordOutboxPageSize = 32

// retryOutbox is service-lifetime work rather than startup recovery. Event
// log outages must not prevent the coordination socket from starting, and a
// poison row must not prevent later rows in a bounded page from publishing.
func (s *Service) retryOutbox() {
	backoff := time.Second
	for {
		pending, progressed, err := s.drainOutboxPage(s.serveCtx)
		if err != nil {
			slog.Warn("coord outbox drain failed", "error", err)
			if !s.waitOutbox(backoff) {
				return
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
		if pending {
			// Yield between bounded pages so a backlog cannot starve the
			// overlap consumer or a fresh audit row.
			if progressed {
				if !s.waitOutbox(10 * time.Millisecond) {
					return
				}
			} else if !s.waitOutbox(time.Second) {
				return
			}
			continue
		}
		if !s.waitOutbox(time.Second) {
			return
		}
	}
}

func (s *Service) waitOutbox(delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-s.outboxKick:
		return true
	case <-s.serveCtx.Done():
		return false
	}
}

func (s *Service) kickOutbox() {
	select {
	case s.outboxKick <- struct{}{}:
	default:
	}
}

func (s *Service) drainOutboxPage(ctx context.Context) (pending, progressed bool, err error) {
	reports, err := s.listPendingReports(ctx)
	if err != nil {
		return false, false, err
	}
	pending = len(reports) > 0
	for _, pub := range reports {
		if pub == nil {
			continue
		}
		report, rerr := s.cfg.Mail.GetCoordReport(ctx, pub.ReportID)
		if rerr != nil {
			s.recordReportFailure(ctx, pub, rerr, false)
			pending = true
			continue
		}
		packet, perr := s.loadReportPacket(ctx, report)
		if perr != nil {
			s.recordReportFailure(ctx, pub, perr, false)
			pending = true
			continue
		}
		if perr := s.publishReportEvidence(ctx, report, packet); perr != nil {
			permanent := errors.Is(perr, store.ErrCoordReportPublicationConflict) ||
				errors.Is(perr, events.ErrEventIDConflict)
			s.recordReportFailure(ctx, pub, perr, permanent)
			pending = true
			continue
		}
		progressed = true
	}
	if audit, ok := s.cfg.Mail.(store.CoordAuditStore); ok {
		rows, aerr := s.listPendingAudits(ctx, audit)
		if aerr != nil {
			return true, progressed, aerr
		}
		pending = pending || len(rows) > 0
		for _, pub := range rows {
			if pub == nil {
				continue
			}
			if aerr := s.publishCoordAudit(ctx, audit, pub); aerr != nil {
				permanent := errors.Is(aerr, store.ErrCoordAuditPublicationConflict) ||
					errors.Is(aerr, events.ErrEventIDConflict)
				s.recordAuditFailure(ctx, audit, pub, aerr, permanent)
				pending = true
				continue
			}
			progressed = true
		}
	}
	return pending, progressed, nil
}

func (s *Service) listPendingReports(ctx context.Context) ([]*store.CoordReportPublication, error) {
	if cursors, ok := s.cfg.Mail.(store.CoordOutboxCursorStore); ok {
		rows, err := cursors.ListPendingCoordReportPublicationsAfter(ctx, s.reportCursor, coordOutboxPageSize)
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 && !s.reportCursor.CreatedAt.IsZero() {
			s.reportCursor = store.CoordOutboxCursor{}
			rows, err = cursors.ListPendingCoordReportPublicationsAfter(ctx, s.reportCursor, coordOutboxPageSize)
			if err != nil {
				return nil, err
			}
		}
		if len(rows) > 0 {
			last := rows[len(rows)-1]
			s.reportCursor = store.CoordOutboxCursor{CreatedAt: last.CreatedAt, ID: last.ReportID}
		}
		return rows, nil
	}
	return s.cfg.Mail.ListPendingCoordReportPublications(ctx, coordOutboxPageSize)
}

func (s *Service) listPendingAudits(ctx context.Context, audit store.CoordAuditStore) ([]*store.CoordAuditPublication, error) {
	if cursors, ok := audit.(store.CoordOutboxCursorStore); ok {
		rows, err := cursors.ListPendingCoordAuditPublicationsAfter(ctx, s.auditCursor, coordOutboxPageSize)
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 && !s.auditCursor.CreatedAt.IsZero() {
			s.auditCursor = store.CoordOutboxCursor{}
			rows, err = cursors.ListPendingCoordAuditPublicationsAfter(ctx, s.auditCursor, coordOutboxPageSize)
			if err != nil {
				return nil, err
			}
		}
		if len(rows) > 0 {
			last := rows[len(rows)-1]
			s.auditCursor = store.CoordOutboxCursor{CreatedAt: last.CreatedAt, ID: last.EventID}
		}
		return rows, nil
	}
	return audit.ListPendingCoordAuditPublications(ctx, coordOutboxPageSize)
}

func retryDelay(attempts int) time.Duration {
	if attempts < 0 {
		attempts = 0
	}
	if attempts > 5 {
		attempts = 5
	}
	return time.Second << attempts
}

func (s *Service) recordReportFailure(ctx context.Context, pub *store.CoordReportPublication, err error, permanent bool) {
	retry, ok := s.cfg.Mail.(store.CoordOutboxRetryStore)
	if !ok {
		return
	}
	next := time.Now().UTC().Add(retryDelay(pub.Attempts))
	if permanent {
		next = time.Time{}
	}
	if rerr := retry.RecordCoordReportPublicationFailure(ctx, pub.ReportID, err.Error(), next, permanent); rerr != nil {
		slog.Warn("coord report outbox failure state unavailable", "report_id", pub.ReportID, "error", rerr)
	}
}

func (s *Service) recordAuditFailure(ctx context.Context, audit store.CoordAuditStore, pub *store.CoordAuditPublication, err error, permanent bool) {
	retry, ok := audit.(store.CoordOutboxRetryStore)
	if !ok {
		return
	}
	next := time.Now().UTC().Add(retryDelay(pub.Attempts))
	if permanent {
		next = time.Time{}
	}
	if rerr := retry.RecordCoordAuditPublicationFailure(ctx, pub.EventID, err.Error(), next, permanent); rerr != nil {
		slog.Warn("coord audit outbox failure state unavailable", "event_id", pub.EventID, "error", rerr)
	}
}

func (s *Service) publishCoordAudit(ctx context.Context, outbox store.CoordAuditStore, pub *store.CoordAuditPublication) error {
	if pub == nil || pub.MessageID == "" {
		return store.ErrCoordAuditPublicationConflict
	}
	// Coordination is a run-originated protocol event, not a human action:
	// the actor stays empty rather than naming the run's mutable owner.
	ev := events.Event{ID: pub.EventID, Time: pub.CreatedAt, WorkspaceID: pub.WorkspaceID}
	// The message and its ack are filed under the sender's workspace, which
	// follows the sender's view of the conversation. A recipient in another
	// workspace is left out of both, so neither names a run to members who
	// cannot reach it.
	var toWorkspace domain.WorkspaceID
	switch to, err := s.cfg.Store.GetRun(ctx, pub.ToRun); {
	case err == nil:
		toWorkspace = to.WorkspaceID
	case !errors.Is(err, store.ErrNotFound):
		return fmt.Errorf("coord: read session %s for its message event: %w", pub.ToRun, err)
	}
	switch {
	case pub.EventType == store.CoordAuditMessage && pub.EventID == store.CoordAuditEventID(pub.MessageID):
		to := pub.ToRun
		if toWorkspace != pub.WorkspaceID {
			to = ""
		}
		ev.RunID = pub.FromRun
		ev.Payload = events.CoordMessagePayload{
			MessageID: pub.MessageID, WorkspaceID: pub.WorkspaceID,
			FromRunID: pub.FromRun, ToRunID: to, Kind: pub.Kind, CorrelationID: pub.CorrelationID,
		}
	case pub.EventType == store.CoordAuditAcked && pub.EventID == store.CoordAuditAckedEventID(pub.MessageID) &&
		pub.AckedAt != nil:
		acked := events.CoordMessageAckedPayload{MessageID: pub.MessageID, AckedAt: pub.AckedAt.UTC().Format(time.RFC3339Nano)}
		if toWorkspace == pub.WorkspaceID {
			ev.RunID, acked.ToRunID = pub.ToRun, pub.ToRun
		}
		ev.Payload = acked
	default:
		return store.ErrCoordAuditPublicationConflict
	}
	if _, err := s.cfg.Bus.Publish(ctx, ev); err != nil && !errors.Is(err, events.ErrEventAlreadyExists) {
		return err
	}
	return outbox.MarkCoordAuditPublished(ctx, pub.EventID)
}

// heldChild reports whether run is an attached child run a member controls,
// so mail to it waits for them to let go.
func (s *Service) heldChild(ctx context.Context, run domain.RunID) (bool, error) {
	if s.cfg.Controlled == nil || s.cfg.Children == nil || !s.cfg.Controlled(run) {
		return false, nil
	}
	parent, err := s.cfg.Children.ReportRecipient(ctx, run)
	return parent != "", err
}

func (s *Service) receiptStatus(ctx context.Context, method string, to domain.RunID, recipient domain.RunStatus) (string, *protocol.Error) {
	if recipient.Terminal() {
		return string(recipient), nil
	}
	held, err := s.heldChild(ctx, to)
	if err != nil {
		return "", internalError(method, err)
	}
	if held {
		return protocol.CoordSentStateHeld, nil
	}
	if s.cfg.Waker == nil {
		return string(recipient), nil
	}
	// The mail is stored and starts nothing: the session is paused, its last
	// start failed, or its terminal's agent would not come back.
	sandbox := s.cfg.Waker.Sandbox(to)
	if sandbox.State == protocol.SandboxNone {
		if s.cfg.Waker.Wakeable(to) {
			return string(recipient), nil
		}
		// The wake can start a turn between the two reads. A busy agent
		// is unwakeable too, but its sandbox is already back.
		sandbox = s.cfg.Waker.Sandbox(to)
	}
	if sandbox.State == protocol.SandboxNone {
		target, err := s.cfg.Store.GetRun(ctx, to)
		if err != nil {
			return "", internalError(method, err)
		}
		why := "with no sandbox"
		if sandbox.Error != "" {
			why = "whose sandbox did not start"
		}
		return fmt.Sprintf("%s, %s, and this message starts none: it is read once its owner %s, or another member who may steer it, resumes the session with Resume or `cloudfield resume %s`",
			recipient, why, target.MemberID, to), nil
	}
	return string(recipient), nil
}

// sendMessage is shared by send, ask, and reply. For replies, correlated is
// true and route authorization is intentionally skipped only after the
// question ownership check in Reply.
type createdMessageStore interface {
	AppendRunMessageCreated(context.Context, *store.RunMessage, int) (bool, error)
}

func appendRunMessage(ctx context.Context, mail store.MessageStore, msg *store.RunMessage) (bool, error) {
	if atomic, ok := mail.(createdMessageStore); ok {
		return atomic.AppendRunMessageCreated(ctx, msg, protocol.CoordMaxUnread)
	}
	wasEmpty := msg.ID == ""
	if err := mail.AppendRunMessage(ctx, msg, protocol.CoordMaxUnread); err != nil {
		return false, err
	}
	return wasEmpty && msg.ID != "", nil
}

func (s *Service) sendMessage(ctx context.Context, method string, from, to domain.RunID, body string,
	kind store.RunMessageKind, correlation, idempotency string, correlated bool) (*store.RunMessage, domain.RunStatus, *protocol.Error) {
	// The transport budget is charged at the authenticated socket boundary.
	// Retries still avoid radar refresh and mutation work here.
	if prior, err := s.cfg.Mail.GetRunMessageByIdempotency(ctx, from, idempotency); err == nil {
		if !coordMessageMatches(prior, to, body, kind, correlation) {
			return nil, "", &protocol.Error{
				Code:    protocol.CodeConflict,
				Message: fmt.Sprintf("%s: idempotency_key %q was used with different message inputs", method, idempotency),
			}
		}
		sender, rpcErr := s.resolveRun(ctx, method, from)
		if rpcErr != nil {
			return nil, "", rpcErr
		}
		target, rpcErr := s.resolvePeer(ctx, method, to)
		if rpcErr != nil {
			return nil, "", rpcErr
		}
		if !correlated {
			if rpcErr := s.reachable(ctx, method, sender, target); rpcErr != nil {
				return nil, "", rpcErr
			}
		}
		return prior, target.Status, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, "", internalError(method, err)
	}
	if !s.allow(from) {
		return nil, "", &protocol.Error{
			Code: protocol.CodeConflict,
			Message: fmt.Sprintf("%s: rate limit exceeded (burst %d, 1 message per %ds)",
				method, sendBurst, int(sendRefill.Seconds())),
		}
	}
	sender, rpcErr := s.resolveRun(ctx, method, from)
	if rpcErr != nil {
		return nil, "", rpcErr
	}
	target, rpcErr := s.resolvePeer(ctx, method, to)
	if rpcErr != nil {
		return nil, "", rpcErr
	}
	if !correlated {
		if rpcErr := s.reachable(ctx, method, sender, target); rpcErr != nil {
			return nil, "", rpcErr
		}
	}
	resumes := false
	if target.Status.Terminal() && !correlated && s.cfg.Children != nil {
		var refusal error
		if resumes, refusal = s.cfg.Children.ResumeRefusal(ctx, target, from); refusal != nil && !resumes {
			return nil, "", internalError(method, refusal)
		} else if refusal != nil {
			return nil, "", &protocol.Error{Code: protocol.CodeUnavailable, Message: fmt.Sprintf(
				"%s: subsession %s ended after its success and cannot be opened again, so this message was not stored: %s. To go on from its saved work: `%s subsession fetch --run-id %[2]s`, then start a new subsession",
				method, to, refusal, s.cli(ctx, from))}
		}
	}
	if target.Status.Terminal() && !resumes {
		shown := *target
		s.cfg.CarriedReads.Reads(carry.Viewer{Member: sender.MemberID, Run: sender.ID}).DomainRun(ctx, &shown)
		ended := string(shown.Status)
		if shown.Reason != "" {
			ended += ": " + shown.Reason
		}
		msg := fmt.Sprintf("%s: session %s has finished (%s) and reads no mail", method, to, ended)
		if shown.Branch != "" {
			msg += fmt.Sprintf(". Its work is on branch %s: its owner %s, or another member who may steer it, can resume it with Resume or `cloudfield resume %s`, or launch a session on that branch", shown.Branch, target.MemberID, to)
			if target.OutcomeHeld() {
				msg += fmt.Sprintf("; its parent session fetches that work with `%s subsession fetch --run-id %s`, merges it and starts a new subsession", s.cli(ctx, target.ParentRunID), to)
			}
		}
		return nil, "", &protocol.Error{Code: protocol.CodeUnavailable, Message: msg}
	}
	if !correlated {
		if rpcErr := s.authorize(ctx, method, sender, target); rpcErr != nil {
			return nil, "", rpcErr
		}
	}
	msg := &store.RunMessage{
		WorkspaceID: sender.WorkspaceID, FromRun: from, ToRun: to, Body: body,
		Kind: kind, CorrelationID: correlation, IdempotencyKey: idempotency,
	}
	appendMessage := func() (bool, error) { return appendRunMessage(ctx, s.cfg.Mail, msg) }
	if resumes {
		appendMessage = func() (bool, error) {
			returned, ok := s.cfg.Mail.(store.ChildReturnStore)
			if !ok {
				return false, errors.New("coord: the message store resumes no subsession")
			}
			return returned.AppendResumeMessage(ctx, msg, protocol.CoordMaxUnread)
		}
	}
	created, err := appendMessage()
	if errors.Is(err, store.ErrRunReturned) || resumes && errors.Is(err, store.ErrConflict) {
		return nil, "", &protocol.Error{
			Code:    protocol.CodeConflict,
			Message: fmt.Sprintf("%s: subsession %s ended or was opened again while this message was sent, and it was not stored; send it again", method, to),
		}
	}
	if errors.Is(err, store.ErrIdempotencyConflict) {
		return nil, "", &protocol.Error{
			Code:    protocol.CodeConflict,
			Message: fmt.Sprintf("%s: idempotency_key %q was used for another message kind", method, idempotency),
		}
	}
	if errors.Is(err, store.ErrInboxFull) {
		return nil, "", &protocol.Error{
			Code: protocol.CodeConflict,
			Message: fmt.Sprintf("%s: session %s inbox is full (%d unacknowledged messages)",
				method, to, protocol.CoordMaxUnread),
		}
	}
	if err != nil {
		return nil, "", internalError(method, err)
	}
	if created {
		if audit, ok := s.cfg.Mail.(store.CoordAuditStore); ok {
			if pub, aerr := audit.GetCoordAuditPublication(ctx, store.CoordAuditEventID(msg.ID)); aerr == nil {
				if pubErr := s.publishCoordAudit(ctx, audit, pub); pubErr != nil {
					slog.Warn("coord: audit publication deferred", "message_id", msg.ID, "error", pubErr)
				}
			} else if !errors.Is(aerr, store.ErrNotFound) {
				slog.Warn("coord: audit outbox lookup failed", "message_id", msg.ID, "error", aerr)
			}
		}
		// Wake readers only after the durable mailbox append has committed.
		s.wakeInbox(msg.ToRun)
		if resumes {
			s.cfg.Children.Kick()
		}
	}
	return msg, target.Status, nil
}
func coordMessageMatches(prior *store.RunMessage, to domain.RunID, body string,
	kind store.RunMessageKind, correlation string) bool {
	if prior == nil || prior.ToRun != to || prior.Body != body || prior.Kind != kind {
		return false
	}
	return correlation == "" || prior.CorrelationID == correlation
}

func validateMessageParams(method string, from, to domain.RunID, body, key string) *protocol.Error {
	switch {
	case to == "":
		return invalidParams(method, "to_run_id is required")
	case to == from:
		return invalidParams(method, "a session cannot message itself")
	case body == "":
		return invalidParams(method, "body is required")
	case len(body) > protocol.CoordMaxBodyBytes:
		return invalidParams(method, fmt.Sprintf("body exceeds %d bytes", protocol.CoordMaxBodyBytes))
	case key == "":
		return invalidParams(method, "idempotency_key is required")
	case len([]byte(key)) > protocol.CoordMaxIdempotencyKeyBytes:
		return invalidParams(method, fmt.Sprintf("idempotency_key exceeds %d bytes", protocol.CoordMaxIdempotencyKeyBytes))
	case strings.ContainsAny(key, "\x00\r\n"):
		return invalidParams(method, "idempotency_key contains control characters")
	case strings.HasPrefix(key, questionMailPrefix):
		return invalidParams(method, questionMailKeyRefusal)
	default:
		return nil
	}
}

type inboxWaiter struct {
	ch   chan struct{}
	refs int
}

func (s *Service) waiter(run domain.RunID) chan struct{} {
	admission := s.inboxAdmissionLock(run)
	admission.Lock()
	defer admission.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inboxConsumers[run]++
	for waiter := range s.hookWaiters[run] {
		waiter.consumer = true
	}
	if state := s.runs[run]; s.closed || (state != nil && state.closing) {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	if waiter := s.inboxWaiters[run]; waiter != nil {
		waiter.refs++
		return waiter.ch
	}
	waiter := &inboxWaiter{ch: make(chan struct{}), refs: 1}
	s.inboxWaiters[run] = waiter
	return waiter.ch
}

func (s *Service) releaseWaiter(run domain.RunID, ch chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inboxConsumers[run]--
	if s.inboxConsumers[run] <= 0 {
		delete(s.inboxConsumers, run)
	}
	waiter := s.inboxWaiters[run]
	if waiter == nil || waiter.ch != ch {
		return
	}
	waiter.refs--
	if waiter.refs <= 0 {
		delete(s.inboxWaiters, run)
	}
}

func (s *Service) wakeInbox(run domain.RunID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if waiter := s.inboxWaiters[run]; waiter != nil {
		close(waiter.ch)
		delete(s.inboxWaiters, run)
	}
	s.offerWakeLocked(run)
}

type bucket struct {
	tokens float64
	last   time.Time
}

func (s *Service) allow(run domain.RunID) bool {
	return s.spend(s.buckets, run, sendBurst, sendRefill)
}

func (s *Service) allowInbox(run domain.RunID) bool {
	return s.spend(s.inboxBuckets, run, inboxBurst, inboxRefill)
}

func (s *Service) spend(m map[domain.RunID]*bucket, run domain.RunID, burst float64, refill time.Duration) bool {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	b := m[run]
	if b == nil {
		b = &bucket{tokens: burst, last: now}
		m[run] = b
	}
	b.tokens = min(burst, b.tokens+now.Sub(b.last).Seconds()/refill.Seconds())
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func invalidParams(method, msg string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeInvalidParams, Message: method + ": " + msg}
}

func internalError(method string, err error) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeInternal, Message: method + ": " + err.Error()}
}

func cleanCoordText(text string, maxBytes int) string {
	text = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' || !unicode.IsControl(r) {
			return r
		}
		return ' '
	}, text)
	return cutText(strings.Join(strings.Fields(text), " "), maxBytes)
}
