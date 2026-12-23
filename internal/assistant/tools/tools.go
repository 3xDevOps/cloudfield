// Package tools serves the assistant's member-scoped tool socket: the
// allowlisted subset of the control surface the assistant may call, graded
// into tiers, with approval gating on the destructive ones.
package tools

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/3xDevOps/cloudfield/docs"
	"github.com/3xDevOps/cloudfield/internal/contextlevel"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
	"github.com/3xDevOps/cloudfield/internal/templates"
)

const (
	maxRequestBytes = 64 << 10
	maxConns        = 16
	idleTimeout     = 5 * time.Minute
)

const (
	tierRead       = "read"
	tierReversible = "reversible"
	tierConfirmed  = "confirmed"
)

// tiers are the methods the assistant may call: every method of every op
// internal/ops offers it, which a test checks.
var tiers = map[string]string{
	protocol.MethodServerInfo:           tierRead,
	protocol.MethodRunList:              tierRead,
	protocol.MethodRunGet:               tierRead,
	protocol.MethodRunCloseCheck:        tierRead,
	protocol.MethodRunACPHistory:        tierRead,
	protocol.MethodRunACPItem:           tierRead,
	protocol.MethodRunReportGet:         tierRead,
	protocol.MethodTerminalHistory:      tierRead,
	protocol.MethodWorkspaceList:        tierRead,
	protocol.MethodWorkspaceGet:         tierRead,
	protocol.MethodWorkspaceTimeline:    tierRead,
	protocol.MethodAgentList:            tierRead,
	protocol.MethodAgentModels:          tierRead,
	protocol.MethodAccountList:          tierRead,
	protocol.MethodTemplateList:         tierRead,
	protocol.MethodChangesList:          tierRead,
	protocol.MethodRunChildren:          tierRead,
	protocol.MethodAccountUsage:         tierRead,
	protocol.MethodTerminalStatus:       tierRead,
	protocol.MethodAssistantDocs:        tierRead,
	protocol.MethodAssistantViewContext: tierRead,
	protocol.MethodMemorySearch:         tierRead,
	protocol.MethodAttentionList:        tierRead,
	protocol.MethodInsightsGet:          tierRead,
	protocol.MethodCoordMessagesList:    tierRead,
	protocol.MethodRunRoomList:          tierRead,
	protocol.MethodRunGitLog:            tierRead,
	protocol.MethodRunGitDiff:           tierRead,
	protocol.MethodRunEvidenceList:      tierRead,
	protocol.MethodRunPRStatus:          tierRead,
	protocol.MethodRunPRFeedback:        tierRead,
	protocol.MethodRunOverlaps:          tierRead,
	protocol.MethodRunLaunch:            tierConfirmed,
	protocol.MethodTemplateLaunch:       tierConfirmed,
	protocol.MethodRunInject:            tierConfirmed,
	protocol.MethodRunPause:             tierReversible,
	protocol.MethodRunResume:            tierReversible,
	protocol.MethodRunKill:              tierConfirmed,
	protocol.MethodRunClose:             tierConfirmed,
	protocol.MethodRunDiscard:           tierConfirmed,
	protocol.MethodEnvSave:              tierConfirmed,
	protocol.MethodRunInputRespond:      tierConfirmed,
	protocol.MethodRunRoomPost:          tierConfirmed,

	protocol.MethodMemberList:    tierRead,
	protocol.MethodMemoryShow:    tierRead,
	protocol.MethodMemoryAdd:     tierConfirmed,
	protocol.MethodRunRelaunch:   tierConfirmed,
	protocol.MethodRunModeSwitch: tierConfirmed,
	protocol.MethodRunProtect:    tierConfirmed,
	protocol.MethodRunArchive:    tierConfirmed,
	protocol.MethodRunHandoff:    tierConfirmed,
	protocol.MethodRunPRCreate:   tierConfirmed,
	protocol.MethodRunPRMerge:    tierConfirmed,
	protocol.MethodMemoryPin:     tierConfirmed,
	protocol.MethodMemoryUnpin:   tierConfirmed,

	protocol.MethodAssistantPreferences: tierRead,
	protocol.MethodAssistantRemember:    tierReversible,
	protocol.MethodAssistantForget:      tierConfirmed,
	protocol.MethodLaunchDefaultsGet:    tierRead,
	protocol.MethodLaunchDefaultsSet:    tierConfirmed,
	protocol.MethodWatchList:            tierRead,
	protocol.MethodWatchGet:             tierRead,
	protocol.MethodWatchCreate:          tierReversible,
	protocol.MethodWatchUpdate:          tierReversible,
	protocol.MethodWatchDelete:          tierConfirmed,
	protocol.MethodQuestionAnswer:       tierConfirmed,

	protocol.MethodAssistantMyMemorySearch: tierRead,
	protocol.MethodAssistantMyMemoryRead:   tierRead,
	protocol.MethodAssistantMyMemoryWrite:  tierReversible,
	protocol.MethodAssistantMyMemoryRetire: tierReversible,
	protocol.MethodAssistantPresent:        tierReversible,
}

// Reversible reports whether the assistant may call method without a card
// although it changes state.
func Reversible(method string) bool { return tiers[method] == tierReversible }

type Caller interface {
	Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error)
}

type Confirmer func(ctx context.Context, c protocol.AssistantConfirmation) error

type Server struct {
	Caller  Caller
	Confirm Confirmer
	// Member is the member the socket belongs to; "mine" in a run.list
	// request selects their runs.
	Member string
	Follow func(ctx context.Context, runID string)
	// View is the member's latest view context.
	View func() protocol.AssistantViewContextResult
	// Refused, when set, refuses a call before any other check while it
	// returns an error for its method.
	Refused func(method string) *protocol.Error
	// Delegates reports whether the member uses grants (store.DelegateEngaged);
	// question.answer is refused to anyone else. Nil refuses it.
	Delegates func(ctx context.Context) (bool, error)
	// Access is the server's assistant-access option: with it off, the
	// methods of accessTiers are not served.
	Access bool
	// Actions is the server's assistant-actions option: with it off, the
	// methods of dailyMethods are not served.
	Actions bool
	// Marked reports whether the conversation read outside text: a read of
	// accessTiers passed in it. Then every call that changes state shows
	// its card. Nil marks none.
	Marked func(ctx context.Context) bool
	// AdmitRead admits a call of accessTiers in one step: it refuses one no
	// turn the member started may make now, before any card, or returns
	// passed, which marks the conversation it admitted the call in. A
	// read's passed runs once its reply, a result or an error, was written
	// to the socket. Nil refuses every one.
	AdmitRead func(ctx context.Context, method string) (passed func(), refused *protocol.Error)
	// Pictures reports whether the member's agent passes a tool's picture
	// to its model; without it a reply keeps no picture field. Nil passes
	// none.
	Pictures func() bool
	// Offered, when set, is every method this socket answers.
	Offered []string
	// Wake marks a socket of a turn the Assistant started on its own,
	// whose calls its door decides: question.answer needs no grant here.
	Wake bool
	// Note, when set, counts each call that Confirm or the Caller did not
	// decide (see Decided): refused nil for a read, else the refusal. An
	// error from it is the call's answer.
	Note func(ctx context.Context, method string, refused *protocol.Error) *protocol.Error
	// Levels keeps the context the socket's calls read in, named by Ref:
	// every reply lowers it by what it holds, read by Resolver, before it
	// is returned. Nil keeps none.
	Levels   contextlevel.Store
	Ref      func() contextlevel.Ref
	Resolver Resolver
	// LevelGate makes a call that changes state ask first when the
	// context's level says its words may not go where they would.
	LevelGate bool
	// Shown keeps the question versions aether_needs_attention returned to
	// the Assistant in the conversation running; an answer to a replaced
	// question gets a card only for one of them. Nil keeps none.
	Shown ShownVersions
}

// ShownVersions is the question versions a conversation's reads returned.
type ShownVersions interface {
	Saw(id string, version int)
	Seen(id string, version int) bool
}

type decidedKey struct{}

// Decided marks the call ctx serves as counted where it was decided, so
// dispatch does not count it again.
func Decided(ctx context.Context) {
	if d, ok := ctx.Value(decidedKey{}).(*atomic.Bool); ok {
		d.Store(true)
	}
}

func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() {
		cancel()
		wg.Wait()
	}()
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	slots := make(chan struct{}, maxConns)
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return fmt.Errorf("assistant tools: accept: %w", err)
		}
		select {
		case slots <- struct{}{}:
		default:
			slog.Warn("assistant tools: connection refused at the concurrency cap", "cap", maxConns)
			_ = conn.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer func() {
				<-slots
				wg.Done()
			}()
			s.serve(ctx, conn)
		}()
	}
}

func (s *Server) serve(ctx context.Context, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()
	capped := &capReader{r: conn}
	r := bufio.NewReaderSize(capped, 16<<10)
	for {
		capped.left = maxRequestBytes
		if conn.SetReadDeadline(time.Now().Add(idleTimeout)) != nil {
			return
		}
		line, err := protocol.ReadLine(r)
		if err != nil {
			return
		}
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		req, resp, ok := protocol.ParseRequest(line)
		if ok {
			result, rpcErr := s.dispatchWatched(ctx, conn, r, req)
			if rpcErr != nil {
				resp.Error = rpcErr
			} else {
				resp.Result = result
			}
		}
		out, err := json.Marshal(resp)
		if err != nil || conn.SetWriteDeadline(time.Now().Add(idleTimeout)) != nil {
			return
		}
		if _, err := conn.Write(append(out, '\n')); err != nil {
			return
		}
	}
}

// dispatchWatched runs req with a context that ends when the caller hangs up,
// so a call nobody can read the result of stops waiting for its card. The
// wait for a card outlasts the idle deadline, which is lifted meanwhile.
func (s *Server) dispatchWatched(ctx context.Context, conn net.Conn, r *bufio.Reader, req protocol.Request) (json.RawMessage, *protocol.Error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	_ = conn.SetReadDeadline(time.Time{})
	watching := make(chan struct{})
	go func() {
		defer close(watching)
		if _, err := r.Peek(1); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			cancel()
		}
	}()
	result, rpcErr := s.dispatch(ctx, req)
	_ = conn.SetReadDeadline(time.Now())
	<-watching
	return result, rpcErr
}

// dispatch serves req. A read of accessTiers whose reply holds text the
// read returned marks the conversation it was admitted in before dispatch
// returns, so before any byte of the reply is written. Whatever reply or
// error the call returns, from any stage, lowers the context first.
func (s *Server) dispatch(ctx context.Context, req protocol.Request) (json.RawMessage, *protocol.Error) {
	ctx = context.WithValue(ctx, servedKey{}, new(servedErrors))
	result, rpcErr, ended := s.noted(ctx, req)
	if lowerErr := s.lower(ctx, req, result, rpcErr); lowerErr != nil {
		slog.Info("assistant tool", "method", req.Method, "outcome", "level_not_recorded")
		return nil, lowerErr
	}
	if ended != "" && s.Follow != nil {
		s.Follow(context.WithoutCancel(ctx), ended)
	}
	return result, rpcErr
}

func (s *Server) noted(ctx context.Context, req protocol.Request) (json.RawMessage, *protocol.Error, string) {
	if s.Note == nil {
		return s.serveCall(ctx, req)
	}
	decided := new(atomic.Bool)
	result, rpcErr, ended := s.serveCall(context.WithValue(ctx, decidedKey{}, decided), req)
	if decided.Load() {
		return result, rpcErr, ended
	}
	refused := rpcErr
	if tier, _ := s.tier(req.Method); tier == tierRead && slices.Contains(s.Offered, req.Method) {
		refused = nil
	}
	if noteErr := s.Note(ctx, req.Method, refused); noteErr != nil {
		return nil, noteErr, ended
	}
	return result, rpcErr, ended
}

// serveCall runs req and names the ended session a successful run.resume
// reopened.
func (s *Server) serveCall(ctx context.Context, req protocol.Request) (json.RawMessage, *protocol.Error, string) {
	if s.Refused != nil {
		if rpcErr := s.Refused(req.Method); rpcErr != nil {
			slog.Info("assistant tool", "method", req.Method, "outcome", "refused")
			return nil, rpcErr, ""
		}
	}
	if s.Offered != nil && !slices.Contains(s.Offered, req.Method) {
		slog.Info("assistant tool", "method", req.Method, "tier", "none", "outcome", "not_offered")
		return nil, &protocol.Error{Code: protocol.CodeMethodNotFound,
			Message: fmt.Sprintf("method not offered in this session: %s; offered: %s", req.Method, strings.Join(s.Offered, ", "))}, ""
	}
	tier, allowed := s.tier(req.Method)
	if !allowed {
		slog.Info("assistant tool", "method", req.Method, "tier", "none", "outcome", "method_not_found")
		return nil, s.Reachable(req.Method, req.Params), ""
	}
	if req.Method == protocol.MethodDailyDrive {
		if rpcErr := protocol.DailyDriveRefusal(req.Method, req.Params); rpcErr != nil {
			slog.Info("assistant tool", "method", req.Method, "tier", tier, "outcome", "refused")
			return nil, rpcErr, ""
		}
	}
	if rpcErr := s.dailyAdditionOff(req.Method, req.Params); rpcErr != nil {
		slog.Info("assistant tool", "method", req.Method, "tier", tier, "outcome", "refused")
		return nil, rpcErr, ""
	}
	shape, screened := accessShape(req.Method)
	admit := screened
	if addition, used := s.dailyAdditionUsed(req.Method, req.Params); used {
		var rpcErr *protocol.Error
		if admit, rpcErr = s.admits(ctx, addition); rpcErr != nil {
			return nil, &protocol.Error{Code: rpcErr.Code, Message: req.Method + ": " + rpcErr.Message}, ""
		}
		shape, screened = addition.shape, true
	}
	if shape.Picture != "" && (s.Pictures == nil || !s.Pictures()) {
		shape.Fields = slices.DeleteFunc(slices.Clone(shape.Fields), func(f string) bool { return f == shape.Picture })
	}
	var admitted func()
	if screened {
		if admit {
			passed, rpcErr := s.admitRead(ctx, req.Method)
			if rpcErr != nil {
				slog.Info("assistant tool", "method", req.Method, "tier", tier, "outcome", "refused")
				return nil, rpcErr, ""
			}
			if tier == tierRead {
				admitted = passed
			}
		}
		params, err := secretscreen.Request(shape, req.Params)
		if err != nil {
			return nil, screenError(req.Method, err), ""
		}
		req.Params = params
	}
	if req.Method == protocol.MethodQuestionAnswer && !s.Wake && !s.Actions {
		if rpcErr := s.answersQuestions(ctx, req); rpcErr != nil {
			slog.Info("assistant tool", "method", req.Method, "tier", tier, "outcome", "no_grants")
			return nil, rpcErr, ""
		}
	}
	if rpcErr := refusedAnswerVersion(req); rpcErr != nil && !s.Actions {
		return nil, rpcErr, ""
	}
	if rpcErr := refusedOptionWithWords(req); rpcErr != nil {
		return nil, rpcErr, ""
	}
	if rpcErr := refusedWatch(req); rpcErr != nil {
		return nil, rpcErr, ""
	}
	if rpcErr := refusedLease(req); rpcErr != nil {
		return nil, rpcErr, ""
	}
	if rpcErr := refusedMentions(req); rpcErr != nil {
		return nil, rpcErr, ""
	}
	relay, rpcErr := s.relayed(ctx, req)
	if rpcErr != nil {
		return nil, rpcErr, ""
	}
	asks, ended, rpcErr := s.pausesOrResumes(ctx, req)
	if rpcErr != nil {
		return nil, rpcErr, ""
	}
	note := s.levelNote(ctx, req, tier)
	if len(relay) > 0 || asks || note != "" || tier == tierReversible && s.marked(ctx) && !slices.Contains(OwnWrites, req.Method) {
		tier = tierConfirmed
	}
	result, rpcErr := s.run(ctx, req, tier, note)
	if req.Method == protocol.MethodAttentionList && rpcErr == nil {
		s.sawVersions(req.Params, result)
	}
	if screened {
		var returned bool
		served := fromServedCall(ctx, rpcErr)
		if result, rpcErr, returned = screenReply(req.Method, shape, req.Params, result, rpcErr); returned && admitted != nil {
			admitted()
		}
		if served && returned {
			servedError(ctx, rpcErr)
		}
	}
	outcome := "ok"
	if rpcErr != nil {
		outcome = fmt.Sprintf("error %d", rpcErr.Code)
		ended = ""
	}
	slog.Info("assistant tool", "method", req.Method, "tier", tier, "outcome", outcome)
	return result, rpcErr, ended
}

// pausesOrResumes reports whether a run.pause or run.resume asks the member
// first, and names the ended session a run.resume reopens. A call on
// another member's session is confirmed like every other write on one. A
// resume that reopens an ended session, or starts a new sandbox for an open
// one that has none, starts it on the member's login as a
// launch does, so it is confirmed like run.relaunch.
func (s *Server) pausesOrResumes(ctx context.Context, req protocol.Request) (bool, string, *protocol.Error) {
	if req.Method != protocol.MethodRunPause && req.Method != protocol.MethodRunResume {
		return false, "", nil
	}
	p, err := protocol.DecodeParams[protocol.RunIDParams](req.Params)
	if err != nil || p.RunID == "" {
		return false, "", nil
	}
	params, _ := json.Marshal(p)
	run, rpcErr := s.getRun(ctx, params)
	if rpcErr != nil {
		return false, "", &protocol.Error{Code: rpcErr.Code, Message: req.Method + ": read session " + p.RunID + ": " + rpcErr.Message}
	}
	if req.Method == protocol.MethodRunPause {
		return run.MemberID != s.Member, "", nil
	}
	if domain.RunStatus(run.Status).Terminal() {
		return true, run.ID, nil
	}
	return run.MemberID != s.Member || noSandbox(run), "", nil
}

// noSandbox reports an open session that has no sandbox or whose sandbox is
// being released, so a resume starts a new one. A sandbox record lost to a
// server restart reports none with no released_at.
func noSandbox(run protocol.Run) bool {
	sb := run.Sandbox
	return sb != nil && (sb.State == protocol.SandboxReleasing || sb.State == protocol.SandboxNone)
}

// answersQuestions refuses question.answer to a member who does not use
// grants: until the liaison's release switches it on, the Assistant answers
// a session's question only for one who does.
func (s *Server) answersQuestions(ctx context.Context, req protocol.Request) *protocol.Error {
	const method = protocol.MethodQuestionAnswer
	if s.Delegates == nil {
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": this tool socket cannot read your grants, so the Assistant answers no question"}
	}
	engaged, err := s.Delegates(ctx)
	if err != nil {
		return &protocol.Error{Code: protocol.CodeInternal, Message: method + ": read whether you use grants: " + err.Error()}
	}
	if !engaged {
		if rpcErr := s.personAnswersQuestion(ctx, req); rpcErr != nil {
			return rpcErr
		}
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": the Assistant answers a session's question only for a member who uses grants; " +
			"give it one with `cloudfield grant set --workspace <name> --allow answer.questions`, or answer the question yourself in Needs you or with `cloudfield answer`"}
	}
	return nil
}

// personAnswersQuestion refuses an answer to a question in Needs you that
// only a person answers; it refuses nothing it cannot read.
func (s *Server) personAnswersQuestion(ctx context.Context, req protocol.Request) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.QuestionAnswerParams](req.Params)
	if err != nil {
		return nil
	}
	var res protocol.AttentionListResult
	if s.call(ctx, protocol.MethodAttentionList, protocol.AttentionListParams{}, &res) != nil {
		return nil
	}
	for _, it := range append(res.Items, res.Defaulted...) {
		if q := it.Question; it.Kind == protocol.AttentionKindAsk && q != nil && q.ID == p.QuestionID {
			return personAnswers(req.Method, q, false, false)
		}
	}
	return nil
}

// refusedAnswerVersion refuses, before any card is made, a question.answer
// naming a version, even 0 and in any letter case, as the server decodes
// it: the Assistant answers only a question that needs none, which
// summarizeAnswer and the server check.
func refusedAnswerVersion(req protocol.Request) *protocol.Error {
	if req.Method != protocol.MethodQuestionAnswer {
		return nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(req.Params, &fields) != nil {
		return nil
	}
	named := false
	for k := range fields {
		named = named || strings.EqualFold(k, "version")
	}
	if p, err := protocol.DecodeParams[protocol.QuestionAnswerParams](req.Params); !named && (err != nil || p.Version == 0) {
		return nil
	}
	return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": the Assistant answers no question with pictures or a later version, so it names no version; " +
		"answer that question yourself in Needs you or with `cloudfield answer`"}
}

// refusedOptionWithWords refuses, before any card or door, a
// question.answer or run.input.respond naming both an option and words.
func refusedOptionWithWords(req protocol.Request) *protocol.Error {
	if req.Method != protocol.MethodQuestionAnswer && req.Method != protocol.MethodRunInputRespond {
		return nil
	}
	var p struct {
		OptionID string `json:"option_id"`
		Text     string `json:"text"`
	}
	switch {
	case json.Unmarshal(req.Params, &p) != nil || p.OptionID == "" || p.Text == "":
		return nil
	case req.Method == protocol.MethodRunInputRespond:
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": a request is answered by option_id alone; it takes no text"}
	}
	return &protocol.Error{Code: protocol.CodeInvalidParams, Message: "one of option_id and text is required"}
}

// refusedWatch refuses, before any card is made, a watch.create the server
// would refuse from the Assistant once approved.
func refusedWatch(req protocol.Request) *protocol.Error {
	if req.Method != protocol.MethodWatchCreate {
		return nil
	}
	p, err := protocol.DecodeParams[protocol.WatchCreateParams](req.Params)
	switch {
	case err != nil:
		return nil
	case p.Source != "" && p.Source != protocol.WatchSourceAssistant:
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("%s: source %q is not accepted from the Assistant; its watches are always %q", req.Method, p.Source, protocol.WatchSourceAssistant)}
	case strings.HasPrefix(p.IdempotencyKey, protocol.WatchServerKeyPrefix):
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("%s: idempotency_key %q: keys starting %q are the server's own", req.Method, p.IdempotencyKey, protocol.WatchServerKeyPrefix)}
	}
	return nil
}

// refusedLease refuses, before any card is made, a call naming a control
// lease: the server refuses one from the Assistant once approved.
func refusedLease(req protocol.Request) *protocol.Error {
	if !slices.Contains([]string{protocol.MethodRunModeSwitch, protocol.MethodRunInject, protocol.MethodRunRoomPost}, req.Method) {
		return nil
	}
	lease, err := protocol.DecodeParams[protocol.ACPLease](req.Params)
	if err != nil || lease == (protocol.ACPLease{}) {
		return nil
	}
	return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": control_session_id and control_generation are not accepted from the Assistant; it holds no control lease"}
}

// refusedMentions refuses, before any card is made, a message that mentions
// a teammate: the server accepts mentions only from a person's own client.
func refusedMentions(req protocol.Request) *protocol.Error {
	if req.Method != protocol.MethodRunRoomPost && req.Method != protocol.MethodRunInject {
		return nil
	}
	p, err := protocol.DecodeParams[struct {
		Mentions []protocol.RoomMention `json:"mentions"`
	}](req.Params)
	if err != nil || len(p.Mentions) == 0 {
		return nil
	}
	return &protocol.Error{Code: protocol.CodeDenied, Message: req.Method + ": mentions are accepted only from a person's own client; send the message without them"}
}

// relayed is the sessions a watch.create or watch.update leaves the watch
// writing into. Writing wakes them as a message does, so such a call is
// confirmed like run.inject; an update that keeps a relay, such as a
// resume or new conditions, is too. Only pausing never relays.
func (s *Server) relayed(ctx context.Context, req protocol.Request) ([]string, *protocol.Error) {
	switch req.Method {
	case protocol.MethodWatchCreate:
		p, err := protocol.DecodeParams[protocol.WatchCreateParams](req.Params)
		if err != nil {
			return nil, nil
		}
		return p.RelayTo, nil
	case protocol.MethodWatchUpdate:
		p, err := protocol.DecodeParams[protocol.WatchUpdateParams](req.Params)
		switch {
		case err != nil || p.WatchID == "":
			return nil, nil
		case p.RelayTo != nil:
			return *p.RelayTo, nil
		case p.Paused != nil && *p.Paused:
			return nil, nil
		}
		var got protocol.WatchGetResult
		if rpcErr := s.call(ctx, protocol.MethodWatchGet, protocol.WatchIDParams{WatchID: p.WatchID}, &got); rpcErr != nil {
			return nil, rpcErr
		}
		return got.Watch.RelayTo, nil
	}
	return nil, nil
}

func (s *Server) run(ctx context.Context, req protocol.Request, tier, note string) (json.RawMessage, *protocol.Error) {
	params, reason, err := statedReason(req.Method, req.Params, s.Wake)
	if err == nil {
		params, err = Prepare(s.Member, req.Method, params)
	}
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": " + err.Error()}
	}
	req.Params = params
	switch {
	case req.Method == protocol.MethodAssistantDocs:
		return serveDocs(req.Params)
	case req.Method == protocol.MethodAssistantViewContext:
		return s.serveView()
	case tier == tierConfirmed:
		if result, ok, rpcErr := s.replayDailyAnswer(ctx, req); rpcErr != nil || ok {
			return result, rpcErr
		}
		if result, ok := s.replayTemplateLaunch(ctx, req, note); ok {
			return result, nil
		}
		if req.Method == protocol.MethodAssistantRemember {
			var pinned protocol.AssistantRememberCard
			if rpcErr := s.call(ctx, protocol.MethodAssistantRememberCheck, req.Params, &pinned); rpcErr != nil {
				return nil, rpcErr
			}
			req.Params, _ = json.Marshal(pinned)
		}
		c := protocol.AssistantConfirmation{Method: req.Method, Params: req.Params, CreatedAt: time.Now().UTC(), Reason: reason, LevelNote: note}
		if rpcErr := s.Summarize(ctx, &c); rpcErr != nil {
			return nil, rpcErr
		}
		req.Params = c.Params
		if err := s.Confirm(ctx, c); err != nil {
			var pe *protocol.Error
			if errors.As(err, &pe) {
				return nil, pe
			}
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: req.Method + " was not approved: " + err.Error()}
		}
	}
	return s.Call(ctx, req.Method, req.Params)
}

// Summarize writes the card of c's call from its method, params, the
// member's saved launch defaults and stated reason, as the member is shown
// it. It may pin the params, such as a template launch to the version it
// shows.
func (s *Server) Summarize(ctx context.Context, c *protocol.AssistantConfirmation) *protocol.Error {
	return s.summarizeWith(ctx, c, false)
}

// Resummarize writes again the card of a call approved earlier, keeping
// the saved-defaults rows it showed: the server wrote them then, and a
// launch choice saved since changes nothing the call does.
func (s *Server) Resummarize(ctx context.Context, c *protocol.AssistantConfirmation) *protocol.Error {
	return s.summarizeWith(ctx, c, true)
}

func (s *Server) summarizeWith(ctx context.Context, c *protocol.AssistantConfirmation, shown bool) *protocol.Error {
	defaults := c.Defaults
	if rpcErr := s.summarize(ctx, protocol.Request{Method: c.Method, Params: c.Params}, c); rpcErr != nil {
		return rpcErr
	}
	if shown {
		c.Defaults = defaults
	}
	c.Summary += defaultsNote(c.Defaults)
	if c.Reason != "" {
		c.Summary += fmt.Sprintf(". The assistant's reason: %q", c.Reason)
	}
	if c.Daily != nil && !dailyShowable(c) {
		return cardCannotShow(c.Method)
	}
	return nil
}

// Call makes an allowed call and follows the run it launched or messaged.
func (s *Server) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	result, rpcErr := s.Caller.Call(ctx, method, params)
	if rpcErr == nil && s.Follow != nil {
		if id := s.followed(protocol.Request{Method: method, Params: params}, result); id != "" {
			s.Follow(context.WithoutCancel(ctx), id)
		}
	}
	return result, rpcErr
}

// replayTemplateLaunch returns the run a keyed template.launch already
// started, without a card: a retry after a lost reply must get it even when
// the template has since changed or gone, which the card would refuse. It
// launches nothing, so a key with no run falls through to the card, as
// every call does in a marked conversation: the replay reserves the key
// and follows the run before anyone approves.
func (s *Server) replayTemplateLaunch(ctx context.Context, req protocol.Request, note string) (json.RawMessage, bool) {
	if req.Method != protocol.MethodTemplateLaunch || note != "" || s.marked(ctx) {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(req.Params, &fields) != nil || len(fields["idempotency_key"]) == 0 || string(fields["idempotency_key"]) == `""` {
		return nil, false
	}
	fields["replay_only"] = json.RawMessage("true")
	params, err := json.Marshal(fields)
	if err != nil {
		return nil, false
	}
	result, rpcErr := s.Caller.Call(ctx, req.Method, params)
	if rpcErr != nil {
		return nil, false
	}
	if s.Follow != nil {
		if id := s.followed(req, result); id != "" {
			s.Follow(context.WithoutCancel(ctx), id)
		}
	}
	return result, true
}

func (s *Server) followed(req protocol.Request, result json.RawMessage) string {
	switch req.Method {
	case protocol.MethodRunLaunch, protocol.MethodTemplateLaunch, protocol.MethodRunRelaunch:
		launched, err := protocol.DecodeParams[protocol.RunResult](result)
		if err != nil {
			slog.Warn("assistant tools: read the launched session", "error", err)
			return ""
		}
		return launched.Run.ID
	case protocol.MethodRunInject:
		p, err := protocol.DecodeParams[protocol.RunInjectParams](req.Params)
		if err != nil {
			return ""
		}
		return p.RunID
	}
	return ""
}

func (s *Server) summarize(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	switch req.Method {
	case protocol.MethodEnvSave:
		c.Summary = "Save your environment as a new image; new sessions and terminals start from it"
		return nil
	case protocol.MethodRunLaunch:
		if s.Actions {
			return s.summarizeDailyLaunch(ctx, req, c)
		}
		return s.summarizeLaunch(ctx, req, c)
	case protocol.MethodTemplateLaunch:
		return s.summarizeTemplate(ctx, req, c)
	case protocol.MethodRunInject:
		return s.summarizeInject(ctx, req, c)
	case protocol.MethodWatchCreate, protocol.MethodWatchUpdate:
		return s.summarizeRelay(ctx, req, c)
	case protocol.MethodRunKill:
		p, err := protocol.DecodeParams[protocol.RunIDParams](req.Params)
		if err != nil || p.RunID == "" {
			return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": run_id is required"}
		}
		run, rpcErr := s.ownedRun(ctx, p.RunID, c)
		if rpcErr != nil {
			return rpcErr
		}
		c.Summary = fmt.Sprintf("Stop session %s (%q)%s", p.RunID, runLabel(run), ownedBy(c))
		return nil
	case protocol.MethodRunInputRespond:
		return s.summarizeRespond(ctx, req, c)
	case protocol.MethodQuestionAnswer:
		if s.Actions {
			return s.summarizeDailyAnswer(ctx, req, c)
		}
		return s.summarizeAnswer(ctx, req, c)
	case protocol.MethodRunRoomPost:
		p, err := protocol.DecodeParams[protocol.RunRoomPostParams](req.Params)
		if err != nil || p.RunID == "" {
			return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": run_id is required"}
		}
		run, rpcErr := s.ownedRun(ctx, p.RunID, c)
		if rpcErr != nil {
			return rpcErr
		}
		verb := "Reply on"
		if p.Kind != protocol.RoomMessageReply {
			verb = fmt.Sprintf("Post a %q message on", truncate(string(p.Kind)))
		}
		c.Summary = fmt.Sprintf("%s session %s (%q)%s: %q%s", verb, p.RunID, runLabel(run), ownedBy(c), truncate(p.Body), attached(p.Attachments, p.Anchor))
		return nil
	}
	if summary, ok := actSummaries[req.Method]; ok {
		return summary(s, ctx, req, c)
	}
	return &protocol.Error{Code: protocol.CodeInternal, Message: req.Method + ": no confirmation summary for this method"}
}

// summarizeRespond names the run, its request and the option chosen, from
// the request as the Needs you list shows it.
func (s *Server) summarizeRespond(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.RunInputRespondParams](req.Params)
	if err != nil || p.RunID == "" || p.RequestID == "" {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": run_id and request_id are required"}
	}
	run, rpcErr := s.ownedRun(ctx, p.RunID, c)
	if rpcErr != nil {
		return rpcErr
	}
	items, rpcErr := s.attention(ctx, run.WorkspaceID)
	if rpcErr != nil {
		return rpcErr
	}
	for _, it := range items {
		if it.RunID != p.RunID || it.Request == nil || it.Request.ID != p.RequestID {
			continue
		}
		// The option's label is the agent's own; its kind is what the
		// answer grants, so the card names it, "always" included.
		verb, option := "Answer", p.OptionID
		for _, o := range it.Request.Options {
			if o.ID == p.OptionID {
				option = truncate(cmp.Or(o.Label, o.ID))
				switch o.Kind {
				case "allow_once":
					verb = "Allow once"
				case "allow_always":
					verb = "Allow always"
				case "reject_once":
					verb = "Deny once"
				case "reject_always":
					verb = "Deny always"
				}
			}
		}
		c.Summary = fmt.Sprintf("%s session %s's request (%q)%s: %q, choosing %q", verb, p.RunID, runLabel(run), ownedBy(c), truncate(it.Request.Title), option)
		if len(p.Values) > 0 {
			values, _ := json.Marshal(p.Values)
			c.Summary += fmt.Sprintf(" with %q", truncate(string(values)))
		}
		return nil
	}
	return &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: session %s has no pending request %s", req.Method, p.RunID, p.RequestID)}
}

// summarizeAnswer names the session, its question and the answer, from the
// question as the Needs you list shows it, open or past its default.
func (s *Server) summarizeAnswer(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.QuestionAnswerParams](req.Params)
	if err != nil || p.QuestionID == "" {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": question_id is required"}
	}
	var res protocol.AttentionListResult
	if rpcErr := s.call(ctx, protocol.MethodAttentionList, protocol.AttentionListParams{}, &res); rpcErr != nil {
		return rpcErr
	}
	for _, it := range append(res.Items, res.Defaulted...) {
		q := it.Question
		if it.Kind != protocol.AttentionKindAsk || q == nil || q.ID != p.QuestionID {
			continue
		}
		if rpcErr := personAnswers(req.Method, q, s.Wake, s.Actions); rpcErr != nil {
			return rpcErr
		}
		run, rpcErr := s.ownedRun(ctx, it.RunID, c)
		if rpcErr != nil {
			return rpcErr
		}
		answer := fmt.Sprintf("answering %q", truncate(p.Text))
		if p.OptionID != "" {
			option := p.OptionID
			for _, o := range q.Options {
				if o.ID == p.OptionID {
					option = cmp.Or(o.Label, o.ID)
				}
			}
			answer = fmt.Sprintf("choosing %q", truncate(option))
		}
		c.Summary = fmt.Sprintf("Answer session %s's question %s (%q)%s: %q, %s", it.RunID, q.ID, runLabel(run), ownedBy(c), truncate(q.Text), answer)
		return nil
	}
	return &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: question %s is not open in Needs you", req.Method, p.QuestionID)}
}

// personAnswers refuses q, a question only a person answers, before any
// card or grant suggestion: a replaced one too unless later, which a card
// pinned to the version read answers while assistant-actions is on. In a
// turn the Assistant started on its own the in-person mark refuses
// nothing: its door only records a pick.
func personAnswers(method string, q *protocol.AttentionQuestion, wake, later bool) *protocol.Error {
	if q.Version > 1 && !later || q.Group != nil || q.InPerson && !wake || (protocol.CoordQuestionChoice{Options: q.Options}).HasPictures() {
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf("%s: question %s has pictures, a group, a later version or the in-person mark, "+
			"so the Assistant cannot answer it; answer it yourself under Needs you or with `cloudfield answer`", method, q.ID)}
	}
	return nil
}

func (s *Server) attention(ctx context.Context, workspaceID string) ([]protocol.AttentionItem, *protocol.Error) {
	var res protocol.AttentionListResult
	rpcErr := s.call(ctx, protocol.MethodAttentionList, protocol.AttentionListParams{WorkspaceID: workspaceID}, &res)
	return res.Items, rpcErr
}

// ownedRun is the run id names, with c marked as acting on another
// member's run when it is one.
func (s *Server) ownedRun(ctx context.Context, id string, c *protocol.AssistantConfirmation) (protocol.Run, *protocol.Error) {
	params, _ := json.Marshal(protocol.RunIDParams{RunID: id})
	run, rpcErr := s.getRun(ctx, params)
	if rpcErr != nil {
		return protocol.Run{}, rpcErr
	}
	return run, s.owner(ctx, run.MemberID, c)
}

func (s *Server) call(ctx context.Context, method string, params, out any) *protocol.Error {
	raw, err := json.Marshal(params)
	if err != nil {
		return &protocol.Error{Code: protocol.CodeInternal, Message: method + ": " + err.Error()}
	}
	result, rpcErr := s.Caller.Call(ctx, method, raw)
	if rpcErr != nil {
		return rpcErr
	}
	if err := json.Unmarshal(result, out); err != nil {
		return &protocol.Error{Code: protocol.CodeInternal, Message: "decode " + method + " result: " + err.Error()}
	}
	return nil
}

// launchNames names the accounts and repositories a launch's card
// mentions; shared are the teammates' accounts shared with the member, and
// saved the member's saved launch defaults.
type launchNames struct {
	member               string
	accounts, workspaces map[string]string
	shared               []string
	saved                protocol.LaunchDefaults
}

func (s *Server) launchNames(ctx context.Context) (launchNames, *protocol.Error) {
	var accounts protocol.AccountListResult
	if rpcErr := s.call(ctx, protocol.MethodAccountList, nil, &accounts); rpcErr != nil {
		return launchNames{}, rpcErr
	}
	var workspaces protocol.WorkspaceListResult
	if rpcErr := s.call(ctx, protocol.MethodWorkspaceList, nil, &workspaces); rpcErr != nil {
		return launchNames{}, rpcErr
	}
	var saved protocol.LaunchDefaultsResult
	if rpcErr := s.call(ctx, protocol.MethodLaunchDefaultsGet, nil, &saved); rpcErr != nil {
		return launchNames{}, rpcErr
	}
	n := launchNames{member: s.Member, accounts: map[string]string{}, workspaces: map[string]string{}, saved: saved.Defaults}
	for _, m := range accounts.Accounts {
		n.accounts[m.ID] = cmp.Or(m.DisplayName, m.ID)
		if m.ID != s.Member {
			n.shared = append(n.shared, m.ID)
		}
	}
	for _, w := range workspaces.Workspaces {
		n.workspaces[w.ID] = w.Name
	}
	return n, nil
}

func (n launchNames) owner(id string) string {
	return truncate(cmp.Or(n.accounts[id], id))
}

// account is whose account id is. A shared account the launch names does
// not mark the card: the member chose it, in this launch or in their saved
// defaults, and the server refuses one not shared with them.
func (n launchNames) account(id string) string {
	if id == "" || id == n.member {
		return "your account"
	}
	if id == n.saved.AccountMemberID {
		return AccountOf(n.owner(id)) + " (your saved default)"
	}
	return AccountOf(n.owner(id))
}

// plainName matches a member name that cannot read as more of a card.
var plainName = regexp.MustCompile(`^[\p{L}\p{N} .'-]+$`)

// AccountOf names name's account on a card. Members set their own names,
// so one that is not plain is quoted: "Grace, no fallback" must not read
// as the card's own words.
func AccountOf(name string) string {
	if plainName.MatchString(name) {
		return name + "'s account"
	}
	return fmt.Sprintf("%q's account", name)
}

// maxNamed bounds how many accounts, repositories or agents a card names.
const maxNamed = 6

func named(items []string) string {
	shown := items[:min(len(items), maxNamed)]
	if more := len(items) - len(shown); more > 0 {
		shown = append(slices.Clone(shown), fmt.Sprintf("%d more", more))
	}
	return strings.Join(shown, ", ")
}

// options names a launch's fallback order and extra repositories. Automatic
// fallback while any account is shared with the member marks c as their
// owners', since the launch may spend usage nobody chose, even when the
// member saved automatic fallback: it also covers accounts shared after the
// save. An explicit order does not.
func (n launchNames) options(order []string, off bool, extras []string, c *protocol.AssistantConfirmation) string {
	var out string
	switch {
	case off:
		out = ", no fallback"
	case len(order) == 0 && len(n.shared) > 0:
		out = ", may fall back to accounts shared with you"
		if !c.OtherMember {
			owners := make([]string, len(n.shared))
			for i, id := range n.shared {
				owners[i] = n.owner(id)
			}
			c.OtherMember, c.OtherOwner = true, named(owners)
		}
	case len(order) > 0:
		accounts := make([]string, len(order))
		for i, id := range order {
			accounts[i] = "your account"
			if id != n.member {
				accounts[i] = AccountOf(n.owner(id))
			}
		}
		out = ", falling back to " + named(accounts) + " in order"
	}
	if len(extras) > 0 {
		out += reposPrefix + named(n.repos(extras))
	}
	return out
}

const reposPrefix = ", with repositories "

// repos names each extra repository a launch's card shows.
func (n launchNames) repos(extras []string) []string {
	repos := make([]string, len(extras))
	for i, id := range extras {
		repos[i] = fmt.Sprintf("%q", truncate(cmp.Or(n.workspaces[id], id)))
	}
	return repos
}

func (s *Server) summarizeLaunch(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.RunLaunchParams](req.Params)
	if err != nil || p.WorkspaceID == "" || p.Harness == "" {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": workspace_id and harness are required"}
	}
	ws, rpcErr := s.workspaceName(ctx, p.WorkspaceID)
	if rpcErr != nil {
		return rpcErr
	}
	n, rpcErr := s.launchNames(ctx)
	if rpcErr != nil {
		return rpcErr
	}
	c.Defaults = savedUse(p, n.saved)
	mode := p.Mode
	if mode == "" {
		mode = "default mode"
	}
	if p.Model != "" {
		mode += ", model " + truncate(p.Model)
	}
	if p.Effort != "" {
		mode += ", effort " + truncate(p.Effort)
	}
	summary := fmt.Sprintf("Launch %s (%s) in %s", p.Harness, mode, ws)
	if p.AccountMemberID != "" && p.AccountMemberID != s.Member {
		summary += " on " + n.account(p.AccountMemberID)
	}
	summary += n.options(p.FallbackAccountMemberIDs, p.NoFallback, p.ExtraWorkspaceIDs, c)
	if p.Children != "" {
		summary += ", subsessions " + p.Children
	}
	if p.Permission != "" {
		summary += ", permission " + p.Permission
	}
	c.Summary = fmt.Sprintf("%s: \"%s\"", summary, firstLine(p.Task))
	return nil
}

// summarizeTemplate names the template's agent, mode, model and task as the
// params fill it in, and pins the launch to that version of the template,
// which any workspace admin may change while the card waits.
func (s *Server) summarizeTemplate(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.TemplateLaunchParams](req.Params)
	if err != nil || p.WorkspaceID == "" || p.Name == "" {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": workspace_id and name are required"}
	}
	ws, rpcErr := s.workspaceName(ctx, p.WorkspaceID)
	if rpcErr != nil {
		return rpcErr
	}
	var list protocol.TemplateListResult
	if rpcErr := s.call(ctx, protocol.MethodTemplateList, protocol.TemplateListParams{WorkspaceID: p.WorkspaceID}, &list); rpcErr != nil {
		return rpcErr
	}
	i := slices.IndexFunc(list.Templates, func(t protocol.Template) bool { return t.Name == p.Name })
	if i < 0 {
		return &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: workspace %s has no template %q", req.Method, ws, truncate(p.Name))}
	}
	t := list.Templates[i]
	if p.ExpectedVersion != "" && p.ExpectedVersion != t.Version {
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("%s: template %q was saved again and is now version %s, not %s",
			req.Method, truncate(p.Name), t.Version, truncate(p.ExpectedVersion))}
	}
	task, err := templates.Render(t.Task, t.Params, p.Params)
	if err != nil {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": " + err.Error()}
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(req.Params, &fields); err != nil {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": params must be an object"}
	}
	fields["expected_version"], _ = json.Marshal(t.Version)
	if c.Params, err = json.Marshal(fields); err != nil {
		return &protocol.Error{Code: protocol.CodeInternal, Message: req.Method + ": " + err.Error()}
	}
	agent := fmt.Sprintf("%s (%s)", truncate(t.Harness), cmp.Or(t.Mode, "headless"))
	if t.Model != "" {
		agent = fmt.Sprintf("%s (%s, %s)", truncate(t.Harness), cmp.Or(t.Mode, "headless"), truncate(t.Model))
	}
	c.Task = task
	c.Summary = fmt.Sprintf("Launch template %q in %s: %s on your account: \"%s\"", truncate(p.Name), ws, agent, firstLine(task))
	return nil
}

// maxReason bounds the assistant's stated reason on a card.
const maxReason = 200

// statedReason takes the assistant's one-line reason for a launch off its
// params: it is for the member's card, and the server refuses params it
// does not know. In a turn the Assistant started on its own, wake, an
// answer's reason is taken off the same way, as its pick's reason. Its
// reasons are cut to fit a card. A saved_defaults field is taken off
// unread: the card reads the saved defaults itself.
func statedReason(method string, params json.RawMessage, wake bool) (json.RawMessage, string, error) {
	methods := []string{protocol.MethodRunLaunch, protocol.MethodTemplateLaunch}
	if wake {
		methods = append(methods, protocol.MethodQuestionAnswer, protocol.MethodRunInputRespond)
	}
	if !slices.Contains(methods, method) || len(params) == 0 || string(params) == "null" {
		return params, "", nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(params, &fields); err != nil {
		return nil, "", errors.New("params must be an object")
	}
	rawReason, stated := fields["reason"]
	_, noted := fields["saved_defaults"]
	if !stated && !noted {
		return params, "", nil
	}
	var reason string
	if stated {
		if err := json.Unmarshal(rawReason, &reason); err != nil {
			return nil, "", errors.New("reason must be a string")
		}
	}
	delete(fields, "reason")
	delete(fields, "saved_defaults")
	out, err := json.Marshal(fields)
	if r := []rune(reason); len(r) > maxReason {
		reason = string(r[:maxReason]) + "…"
	}
	return out, reason, err
}

// savedUse compares launch p with the member's saved defaults d: the fields
// it sets as saved, and each saved agent, mode or model it replaces, with
// what it asks for instead.
func savedUse(p protocol.RunLaunchParams, d protocol.LaunchDefaults) *protocol.AssistantDefaultsUse {
	var u protocol.AssistantDefaultsUse
	compare := func(field, saved, launched string) {
		switch {
		case saved == "":
		case launched == saved:
			u.Applied = append(u.Applied, field)
		case launched == "":
			u.Skipped = append(u.Skipped, protocol.AssistantDefaultSkip{Field: field, Reason: "this launch leaves it to Cloudfield's default"})
		default:
			u.Skipped = append(u.Skipped, protocol.AssistantDefaultSkip{Field: field, Reason: "this launch asks for " + truncate(launched)})
		}
	}
	compare("harness", d.Agent, p.Harness)
	choice := d.Agents[p.Harness]
	compare("mode", choice.Mode, p.Mode)
	compare("model", choice.Model, p.Model)
	if d.AccountMemberID != "" && p.AccountMemberID == d.AccountMemberID {
		u.Applied = append(u.Applied, "account_member_id")
	}
	if savedFallback(d.Fallback, p.FallbackAccountMemberIDs, p.NoFallback) {
		u.Applied = append(u.Applied, "fallback")
	}
	if d.Permission != "" && p.Permission == d.Permission {
		u.Applied = append(u.Applied, "permission")
	}
	if len(u.Applied) == 0 && len(u.Skipped) == 0 {
		return nil
	}
	return &u
}

// savedFallback reports whether a launch's fallback order and no_fallback
// are the saved fallback f.
func savedFallback(f *protocol.LaunchFallbackDefault, order []string, off bool) bool {
	switch {
	case f == nil:
		return false
	case f.Policy == protocol.FallbackOff:
		return off && len(order) == 0
	case f.Policy == protocol.FallbackOrdered:
		return !off && len(order) > 0 && slices.Equal(order, f.Order)
	case f.Policy == protocol.FallbackAutomatic:
		return !off && len(order) == 0
	}
	return false
}

// defaultsNote says on a launch card which fields match the member's saved
// defaults, and which saved choices the launch replaces.
func defaultsNote(d *protocol.AssistantDefaultsUse) string {
	if d == nil {
		return ""
	}
	var parts []string
	if len(d.Applied) > 0 {
		parts = append(parts, "Matches your saved defaults: "+strings.Join(d.Applied, ", "))
	}
	for _, skip := range d.Skipped {
		parts = append(parts, fmt.Sprintf("Saved %s not used: %s", skip.Field, skip.Reason))
	}
	return ". " + strings.Join(parts, ". ")
}

func (s *Server) workspaceName(ctx context.Context, id string) (string, *protocol.Error) {
	var ws protocol.WorkspaceGetResult
	if rpcErr := s.call(ctx, protocol.MethodWorkspaceGet, protocol.WorkspaceGetParams{WorkspaceID: id}, &ws); rpcErr != nil {
		return "", rpcErr
	}
	return ws.Workspace.Name, nil
}

func (s *Server) summarizeInject(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.RunInjectParams](req.Params)
	if err != nil || p.RunID == "" {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": run_id is required"}
	}
	run, rpcErr := s.ownedRun(ctx, p.RunID, c)
	if rpcErr != nil {
		return rpcErr
	}
	c.Summary = fmt.Sprintf("Send to session %s (%q)%s: %q%s", p.RunID, runLabel(run), ownedBy(c), truncate(p.Message), attached(p.Attachments, nil))
	return nil
}

func (s *Server) summarizeRelay(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	relay, rpcErr := s.relayed(ctx, req)
	if rpcErr != nil {
		return rpcErr
	}
	if len(relay) == 0 {
		c.Summary = ReversibleSummary(req.Method, req.Params, "", "")
		return nil
	}
	var watched string
	if req.Method == protocol.MethodWatchCreate {
		p, _ := protocol.DecodeParams[protocol.WatchCreateParams](req.Params)
		watched = "session " + p.Target.RunID
		if p.Target.Kind == protocol.WatchTargetPR {
			watched = fmt.Sprintf("pull request %s#%d", p.Target.Repo, p.Target.Number)
		}
	} else {
		p, _ := protocol.DecodeParams[protocol.WatchUpdateParams](req.Params)
		watched = "watch " + p.WatchID
		// The approved call applies the sessions the card names, whatever
		// another client sets while it waits.
		p.RelayTo = &relay
		params, err := json.Marshal(p)
		if err != nil {
			return &protocol.Error{Code: protocol.CodeInternal, Message: req.Method + ": " + err.Error()}
		}
		c.Params = params
	}
	parts := make([]string, 0, len(relay))
	for _, id := range relay {
		var probe protocol.AssistantConfirmation
		run, rpcErr := s.ownedRun(ctx, id, &probe)
		if rpcErr != nil && rpcErr.Code == protocol.CodeNotFound {
			// The server drops a deleted session at the watch's next notice.
			parts = append(parts, id+" (deleted)")
			continue
		}
		if rpcErr != nil {
			return rpcErr
		}
		if probe.OtherMember {
			c.OtherMember, c.OtherOwner = true, probe.OtherOwner
		}
		parts = append(parts, fmt.Sprintf("%s (%q)%s", id, runLabel(run), ownedBy(&probe)))
	}
	c.Summary = fmt.Sprintf("Write each notice of %s into the inbox of session %s", watched, strings.Join(parts, ", "))
	return nil
}

// owner marks c as acting on another member's run when member is
// not the socket's member, and names that member: their display name, else
// their id.
func (s *Server) owner(ctx context.Context, member string, c *protocol.AssistantConfirmation) *protocol.Error {
	if member == s.Member {
		return nil
	}
	c.OtherMember, c.OtherOwner = true, member
	raw, rpcErr := s.Caller.Call(ctx, protocol.MethodMemberList, nil)
	if rpcErr != nil {
		return rpcErr
	}
	var members protocol.MemberListResult
	if err := json.Unmarshal(raw, &members); err != nil {
		return &protocol.Error{Code: protocol.CodeInternal, Message: "decode member.list result: " + err.Error()}
	}
	for _, m := range members.Members {
		if m.ID == member && m.DisplayName != "" {
			c.OtherOwner = m.DisplayName
		}
	}
	return nil
}

// attached names a message's attachments and the place it is anchored to.
func attached(files []string, anchor *protocol.RoomMessageAnchor) string {
	var out string
	if len(files) > 0 {
		quoted := make([]string, len(files))
		for i, f := range files {
			quoted[i] = fmt.Sprintf("%q", truncate(f))
		}
		out = ", attaching " + strings.Join(quoted, ", ")
	}
	if anchor == nil {
		return out
	}
	switch {
	case anchor.Path != "":
		at := anchor.Path
		if anchor.StartLine > 0 {
			at += fmt.Sprintf(":%d", anchor.StartLine)
		}
		if anchor.EndLine > anchor.StartLine {
			at += fmt.Sprintf("-%d", anchor.EndLine)
		}
		out += fmt.Sprintf(", anchored at %q", truncate(at))
	case anchor.Kind != "":
		out += fmt.Sprintf(", anchored at %s offset %d", truncate(anchor.Kind), anchor.TranscriptOffset)
	}
	return out
}

func ownedBy(c *protocol.AssistantConfirmation) string {
	if !c.OtherMember {
		return ""
	}
	return ", owned by " + c.OtherOwner
}

func (s *Server) getRun(ctx context.Context, params json.RawMessage) (protocol.Run, *protocol.Error) {
	raw, rpcErr := s.Caller.Call(ctx, protocol.MethodRunGet, params)
	if rpcErr != nil {
		return protocol.Run{}, rpcErr
	}
	var got protocol.RunResult
	if err := json.Unmarshal(raw, &got); err != nil {
		return protocol.Run{}, &protocol.Error{Code: protocol.CodeInternal, Message: "decode run.get result: " + err.Error()}
	}
	return got.Run, nil
}

func runLabel(run protocol.Run) string {
	if run.Title != "" {
		return run.Title
	}
	return run.Task
}

const maxSummaryText = 120

// firstLine is text's first line, cut to maxSummaryText, ending in "…" when
// anything was left out, so a card quotes a task without escapes.
func firstLine(text string) string {
	line, rest, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = strings.TrimSpace(line)
	if r := []rune(line); len(r) > maxSummaryText {
		return string(r[:maxSummaryText]) + "…"
	}
	if rest != "" {
		return line + "…"
	}
	return line
}

func truncate(text string) string {
	if r := []rune(text); len(r) > maxSummaryText {
		return string(r[:maxSummaryText]) + "…"
	}
	return text
}

// Prepare checks the params of a call made for member, by the assistant's
// socket or a connector. Either is bound to one member, so the wire never
// names one as the actor. It may name the agent accounts a call runs on or
// reads, the accountFields, which the server checks member may use;
// run.list takes member_id as a read filter, where "mine" selects member;
// run.handoff names the teammate it hands the run to; and a method of
// namedMembers names the member its card names.
func Prepare(member, method string, params json.RawMessage) (json.RawMessage, error) {
	if len(params) == 0 || string(params) == "null" {
		return params, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(params, &fields); err != nil {
		return nil, errors.New("params must be an object")
	}
	for name := range fields {
		if strings.Contains(strings.ToLower(name), "member_id") && !slices.Contains(accountFields[method], name) &&
			(method != protocol.MethodRunList || name != "member_id") && (method != protocol.MethodRunHandoff || name != "to_member_id") && namedMembers[method] != name {
			return nil, fmt.Errorf("%s is not accepted: calls act as the member this socket belongs to", name)
		}
	}
	if method != protocol.MethodRunList {
		return params, nil
	}
	var mine bool
	if raw, ok := fields["mine"]; ok {
		if err := json.Unmarshal(raw, &mine); err != nil {
			return nil, errors.New("mine must be a boolean")
		}
		delete(fields, "mine")
	}
	if mine {
		id, _ := json.Marshal(member)
		fields["member_id"] = id
	}
	return json.Marshal(fields)
}

// namedMembers is the param, by method behind assistant-actions, naming the
// member a call acts on, whom its card names.
var namedMembers = map[string]string{}

// accountFields are the params, by method, that name an agent account to
// launch on or read; the server refuses one not shared with the caller.
var accountFields = map[string][]string{
	protocol.MethodRunLaunch:    {"account_member_id", "fallback_account_member_ids"},
	protocol.MethodAgentList:    {"account_member_id"},
	protocol.MethodAgentModels:  {"account_member_id"},
	protocol.MethodAccountUsage: {"account_member_id"},
}

func serveDocs(raw json.RawMessage) (json.RawMessage, *protocol.Error) {
	p, err := protocol.DecodeParams[protocol.AssistantDocsParams](raw)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: "assistant.docs: " + err.Error()}
	}
	topics, err := docTopics()
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: "assistant.docs: " + err.Error()}
	}
	var out protocol.AssistantDocsResult
	switch {
	case p.Topic == "":
		out.Topics = topics
	case slices.Contains(topics, p.Topic):
		body, rerr := fs.ReadFile(docs.FS, p.Topic+".md")
		if rerr != nil {
			return nil, &protocol.Error{Code: protocol.CodeInternal, Message: "assistant.docs: " + rerr.Error()}
		}
		out.Text = string(body)
	default:
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf(
			"assistant.docs: unknown topic %q; topics: %s", p.Topic, strings.Join(topics, ", "))}
	}
	result, err := json.Marshal(out)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: "assistant.docs: " + err.Error()}
	}
	return result, nil
}

func (s *Server) serveView() (json.RawMessage, *protocol.Error) {
	var out protocol.AssistantViewContextResult
	if s.View != nil {
		out = s.View()
	}
	result, err := json.Marshal(out)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: "assistant.view_context: " + err.Error()}
	}
	return result, nil
}

func docTopics() ([]string, error) {
	entries, err := fs.ReadDir(docs.FS, ".")
	if err != nil {
		return nil, err
	}
	topics := make([]string, 0, len(entries))
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".md"); ok {
			topics = append(topics, name)
		}
	}
	return topics, nil
}

// capReader fails the read past left bytes so one oversized line cannot
// make the server buffer it.
type capReader struct {
	r    io.Reader
	left int
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, fmt.Errorf("assistant tools: request exceeds %d bytes", maxRequestBytes)
	}
	if len(p) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= n
	return n, err
}

// OwnerName names the member who owns run when it is not member: their
// display name, else their id. It is empty for member's own run.
func OwnerName(ctx context.Context, c Caller, member, run string) (string, *protocol.Error) {
	var conf protocol.AssistantConfirmation
	if _, rpcErr := (&Server{Caller: c, Member: member}).ownedRun(ctx, run, &conf); rpcErr != nil {
		return "", rpcErr
	}
	return conf.OtherOwner, nil
}
