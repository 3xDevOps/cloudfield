// Package present checks and stores the screens the Assistant asks to show
// its member. Every reference is checked through the member's own caller,
// and audience, priority and state are derived here, never read from the
// request.
package present

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// RuleSaver decides a rule request: it saves the rule (shown), keeps it for
// the person's Save rule (parked) or refuses it. The request is stored under
// requestID before it is called.
type RuleSaver interface {
	SaveRuleRequest(ctx context.Context, member domain.MemberID, prompt acphost.UserMessage, havePrompt bool,
		origin protocol.AssistantOrigin, requestID string, body json.RawMessage) (protocol.PresentRuleResult, error)
}

// Store is where requests are kept, each read taking the member first.
type Store interface {
	PresentRequestByKey(ctx context.Context, member domain.MemberID, key string) (store.PresentRequest, error)
	PresentRequestsSince(ctx context.Context, member domain.MemberID, since time.Time, limit string) (int, error)
	AddPresentRequest(ctx context.Context, r *store.PresentRequest) error
	SettlePresentRequest(ctx context.Context, r store.PresentRequest) error
	DropPresentRequest(ctx context.Context, member domain.MemberID, id string) error
	SetPresentRequestItem(ctx context.Context, member domain.MemberID, id string, seq int64) error
}

// Service serves assistant.present.
type Service struct {
	Store Store
	Rules RuleSaver
	// Memory is -assistant-memory; Screens is -assistant-screens, which
	// adds the kinds recommend, order and open to rule.
	Memory  bool
	Screens bool
	// Record appends a screen item to the member's conversation and returns
	// its sequence number.
	Record func(ctx context.Context, member domain.MemberID, s protocol.Screen) (int64, error)
	Now    func() time.Time
}

// Call is one assistant.present call: the member of the tool socket, the
// member's own caller, the turn it came in and the level of its context.
type Call struct {
	Member     domain.MemberID
	Caller     tools.Caller
	Origin     protocol.AssistantOrigin
	Wake       bool
	Prompt     acphost.UserMessage
	HavePrompt bool
	Level      protocol.ContextLevel
}

const method = protocol.MethodAssistantPresent

func refuse(code int, format string, args ...any) *protocol.Error {
	return &protocol.Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

func internal(err error) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeInternal, Message: method + ": " + err.Error()}
}

// derived are fields the server sets; a request naming one is told so.
var derived = []string{"audience", "priority", "urgency", "in_person", "deadline", "default"}

// Present checks, stores and shows one request.
func (s *Service) Present(ctx context.Context, c Call, raw json.RawMessage) (protocol.PresentResult, *protocol.Error) {
	if !s.Memory {
		return protocol.PresentResult{}, refuse(protocol.CodeUnavailable, "`%s`: screen requests are not switched on on this server", method)
	}
	p, perr := decode(raw)
	if perr != nil {
		return protocol.PresentResult{}, perr
	}
	if p.Kind != protocol.PresentRule && (!s.Screens || p.Kind == protocol.PresentDecide) {
		return protocol.PresentResult{}, refuse(protocol.CodeUnavailable, "`%s`: kind %s is not switched on on this server", method, p.Kind)
	}
	hash, err := payloadHash(p)
	if err != nil {
		return protocol.PresentResult{}, refuse(protocol.CodeInvalidParams, "invalid params: body: %v", err)
	}
	if prev, lookErr := s.Store.PresentRequestByKey(ctx, c.Member, p.Key); lookErr == nil {
		if !sameRequest(prev, hash) {
			return protocol.PresentResult{}, reused()
		}
		return stored(prev), nil
	} else if !errors.Is(lookErr, store.ErrNotFound) {
		return protocol.PresentResult{}, internal(lookErr)
	}
	if perr := reach(ctx, c.Caller, p.Subject); perr != nil {
		return protocol.PresentResult{}, perr
	}
	subject, err := json.Marshal(p.Subject)
	if err != nil {
		return protocol.PresentResult{}, internal(err)
	}
	now := s.now()
	// The body and reason are stored only once the request is accepted: a
	// refused one, such as one that looks like a secret, keeps its refusal
	// and hash.
	r := store.PresentRequest{MemberID: c.Member, WorkspaceID: p.Subject.Workspace, Kind: p.Kind, Key: p.Key, PayloadHash: hash,
		Subject: string(subject), State: protocol.PresentParked,
		Origin: "conversation", ContextLevel: string(c.Level), CreatedAt: now}
	if c.Wake {
		r.Origin = "wake"
	}
	sent, err := s.Store.PresentRequestsSince(ctx, c.Member, now.Add(-time.Hour), protocol.PresentLimitPerHour)
	if err != nil {
		return protocol.PresentResult{}, internal(err)
	}
	if sent >= protocol.PresentMaxPerHour {
		r.State, r.RefusalLimit = protocol.PresentRefused, protocol.PresentLimitPerHour
		r.Refusal = fmt.Sprintf("present: at most %d requests an hour; %d were sent since %s; put questions in one order instead",
			protocol.PresentMaxPerHour, sent, now.Add(-time.Hour).Format("15:04"))
		res, _, perr := s.add(ctx, &r)
		return res, perr
	}
	if p.Kind != protocol.PresentRule {
		if name, refusal := limit(p.Kind, p.Body); name != "" {
			r.State, r.RefusalLimit, r.Refusal = protocol.PresentRefused, name, refusal
			res, _, perr := s.add(ctx, &r)
			return res, perr
		}
		ck, perr := check(ctx, c.Caller, p)
		if perr != nil {
			return protocol.PresentResult{}, perr
		}
		return s.shown(ctx, c, r, p.Reason, p.Body, ck)
	}
	// The key is held before the rule is decided, so a repeat sent meanwhile
	// gets this request rather than deciding it twice.
	if res, fresh, perr := s.add(ctx, &r); perr != nil || !fresh {
		return res, perr
	}
	return s.rule(ctx, c, r, p.Reason, p.Body)
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// add stores r; fresh is false when another request took its key first,
// and the result is then that request's.
func (s *Service) add(ctx context.Context, r *store.PresentRequest) (res protocol.PresentResult, fresh bool, perr *protocol.Error) {
	err := s.Store.AddPresentRequest(ctx, r)
	if errors.Is(err, store.ErrConflict) {
		prev, readErr := s.Store.PresentRequestByKey(ctx, r.MemberID, r.Key)
		if readErr != nil {
			return protocol.PresentResult{}, false, internal(readErr)
		}
		if !sameRequest(prev, r.PayloadHash) {
			return protocol.PresentResult{}, false, reused()
		}
		return stored(prev), false, nil
	}
	if err != nil {
		return protocol.PresentResult{}, false, internal(err)
	}
	return stored(*r), true, nil
}

// sameRequest reports whether prev, stored under a call's key, answers a
// call whose payload hashes to hash. A cleared request keeps no hash and
// answers every call with its key.
func sameRequest(prev store.PresentRequest, hash string) bool {
	return prev.PayloadHash == "" || prev.PayloadHash == hash
}

func reused() *protocol.Error {
	return refuse(protocol.CodeConflict, "present: the key was used for another request; use a new key for a new request")
}

// stored is the result a stored request answers with, whatever its state.
func stored(r store.PresentRequest) protocol.PresentResult {
	out := protocol.PresentResult{RequestID: r.ID, State: r.State, Reason: r.Refusal, Limit: r.RefusalLimit}
	if r.Kind == protocol.PresentRule && r.RefusalLimit == "" {
		rule := &protocol.PresentRuleResult{State: r.State, Reason: r.Refusal}
		var saved struct {
			RuleID string `json:"rule_id"`
		}
		if r.State == protocol.PresentShown && json.Unmarshal([]byte(r.Body), &saved) == nil {
			rule.RuleID = saved.RuleID
		}
		out.Rule = rule
	}
	return out
}

func decode(raw json.RawMessage) (protocol.PresentParams, *protocol.Error) {
	var p protocol.PresentParams
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			name := strings.Trim(field, `"`)
			for _, d := range derived {
				if name == d {
					return p, refuse(protocol.CodeInvalidParams, "present: %s is set by the server; leave it out", name)
				}
			}
			return p, refuse(protocol.CodeInvalidParams, "invalid params: unknown field %s", name)
		}
		return p, refuse(protocol.CodeInvalidParams, "invalid params: %v", err)
	}
	switch {
	case p.V != protocol.PresentVersion:
		return p, refuse(protocol.CodeInvalidParams, "present: v must be %d", protocol.PresentVersion)
	case !known(p.Kind):
		return p, refuse(protocol.CodeInvalidParams, "present: unknown kind %q", p.Kind)
	case p.Key == "" || len(p.Key) > protocol.PresentMaxKeyBytes || strings.ContainsAny(p.Key, "\x00\r\n"):
		return p, refuse(protocol.CodeInvalidParams, "present: key must be 1 to %d bytes on one line", protocol.PresentMaxKeyBytes)
	case !utf8.ValidString(p.Reason) || len(p.Reason) > protocol.PresentMaxReasonBytes:
		return p, refuse(protocol.CodeInvalidParams, "present: reason must be valid UTF-8 of at most %d bytes", protocol.PresentMaxReasonBytes)
	case len(p.Body) > protocol.PresentMaxBodyBytes:
		return p, refuse(protocol.CodeInvalidParams, "present: body must be at most %d bytes", protocol.PresentMaxBodyBytes)
	case len(p.Body) == 0 || p.Body[0] != '{':
		return p, refuse(protocol.CodeInvalidParams, "present: body must be an object")
	case p.Subject.Workspace == "":
		return p, refuse(protocol.CodeInvalidParams, "present: subject.workspace is required")
	}
	return p, nil
}

func known(kind string) bool {
	switch kind {
	case protocol.PresentRecommend, protocol.PresentDecide, protocol.PresentOrder, protocol.PresentRule, protocol.PresentOpen:
		return true
	}
	return false
}

// payloadHash is the sha256 of the canonical JSON of the request less its
// key: the same request under the same key always hashes the same.
func payloadHash(p protocol.PresentParams) (string, error) {
	var body any
	if err := json.Unmarshal(p.Body, &body); err != nil {
		return "", err
	}
	canon, err := json.Marshal(struct {
		V       int                     `json:"v"`
		Kind    string                  `json:"kind"`
		Subject protocol.PresentSubject `json:"subject"`
		Reason  string                  `json:"reason"`
		Body    any                     `json:"body"`
	}{p.V, p.Kind, p.Subject, p.Reason, body})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:]), nil
}

// reach checks the subject through the member's own caller. A reference the
// member cannot reach reads exactly as a missing one.
func reach(ctx context.Context, c tools.Caller, subject protocol.PresentSubject) *protocol.Error {
	ws, _ := json.Marshal(protocol.WorkspaceGetParams{WorkspaceID: subject.Workspace})
	if _, perr := c.Call(ctx, protocol.MethodWorkspaceGet, ws); perr != nil {
		return notFound(perr, "subject.workspace", subject.Workspace)
	}
	if subject.Run == "" {
		return nil
	}
	params, _ := json.Marshal(protocol.RunIDParams{RunID: subject.Run})
	raw, perr := c.Call(ctx, protocol.MethodRunGet, params)
	if perr != nil {
		return notFound(perr, "subject.run", subject.Run)
	}
	var got protocol.RunResult
	if err := json.Unmarshal(raw, &got); err != nil {
		return internal(err)
	}
	if got.Run.WorkspaceID != subject.Workspace {
		return refuse(protocol.CodeNotFound, "present: subject.run %s not found", subject.Run)
	}
	return nil
}

func notFound(perr *protocol.Error, field, id string) *protocol.Error {
	if perr.Code == protocol.CodeNotFound || perr.Code == protocol.CodeDenied {
		return refuse(protocol.CodeNotFound, "present: %s %s not found", field, id)
	}
	return perr
}
