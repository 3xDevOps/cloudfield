// Package memberrule holds the typed part of a member's rule: the closed
// predicate schema, the facts of a call it is matched against, and the
// sentence the server writes for it.
package memberrule

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// ErrWidening refuses every widening request until rules may widen.
var ErrWidening = errors.New("I can't stop asking about this yet. For now, rules can only make me ask more. Nothing changed.") //nolint:staticcheck // ST1005: the sentence the person reads

// FieldError names the field of a rule request that failed and why, so the
// model can correct it.
type FieldError struct {
	Field  string
	Reason string
}

func (e *FieldError) Error() string { return e.Field + ": " + e.Reason }

func fieldErr(field, format string, args ...any) error {
	return &FieldError{Field: field, Reason: fmt.Sprintf(format, args...)}
}

// Capabilities are the capabilities a predicate may name.
var Capabilities = []string{
	"answer.questions", "answer.permissions", "act.message", "act.launch",
	"act.steer", "act.close", "act.pr_create", "merge.when",
}

// gated are the methods of each capability whose calls ask the member first,
// so the gate sees them. run.pause and run.resume are seen only when the
// socket raised them to confirmed; a relaying watch is act.message.
var gated = map[string][]string{
	"answer.questions":   {protocol.MethodQuestionAnswer},
	"answer.permissions": {protocol.MethodRunInputRespond},
	"act.message":        {protocol.MethodRunInject, protocol.MethodRunRoomPost, protocol.MethodWatchCreate, protocol.MethodWatchUpdate},
	"act.launch":         {protocol.MethodRunLaunch, protocol.MethodTemplateLaunch, protocol.MethodRunRelaunch},
	"act.steer":          {protocol.MethodRunModeSwitch, protocol.MethodRunPause, protocol.MethodRunResume},
	"act.close":          {protocol.MethodRunKill, protocol.MethodRunClose, protocol.MethodRunArchive},
	"act.pr_create":      {protocol.MethodRunPRCreate},
	"merge.when":         {protocol.MethodRunPRMerge},
}

// GatedMethods lists the methods of capability that the gate sees.
func GatedMethods(capability string) []string { return gated[capability] }

// raisedOnly are methods the gate sees only when the call asks the member.
var raisedOnly = []string{protocol.MethodRunPause, protocol.MethodRunResume, protocol.MethodWatchCreate, protocol.MethodWatchUpdate}

// GatedCapability is the capability of a confirmed call of method, and
// false for a method the gate never sees.
func GatedCapability(method string) (string, bool) { return capabilityOf(method, true) }

// capabilityOf is the capability of a call the gate sees; ok is false for a
// call it never sees.
func capabilityOf(method string, confirmed bool) (string, bool) {
	if !confirmed && slices.Contains(raisedOnly, method) {
		return "", false
	}
	for c, methods := range gated {
		if slices.Contains(methods, method) {
			return c, true
		}
	}
	return "", false
}

const (
	maxGlobs      = 8
	maxGlobBytes  = 200
	maxBranchByte = 200
)

// ParsePredicate decodes and validates a predicate, refusing any field the
// schema does not name.
func ParsePredicate(raw json.RawMessage) (protocol.MemberRulePredicate, error) {
	var p protocol.MemberRulePredicate
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return p, fieldErr("predicate", "must be an object of capability, repo, branch and path_glob")
	}
	for name := range fields {
		switch name {
		case "capability", "repo", "branch", "path_glob":
		case "class":
			return p, fieldErr("class", "method classes are not available yet")
		default:
			return p, fieldErr(name, "is not a predicate field: use capability, repo, branch or path_glob")
		}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return p, fieldErr("predicate", "%v", err)
	}
	for name, v := range fields {
		if string(v) == `""` || string(v) == "[]" || string(v) == "null" {
			return p, fieldErr(name, "is empty: leave it out instead")
		}
	}
	return p, Validate(p)
}

// ParseRuleBody decodes a rule request's body, refusing any field the
// schema does not name, with predicate and nearest decoded as
// ParsePredicate does and the field named under them.
func ParseRuleBody(raw json.RawMessage) (protocol.PresentRuleBody, error) {
	var body protocol.PresentRuleBody
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return body, fieldErr("body", "must be a JSON object")
	}
	for _, name := range []string{"predicate", "nearest"} {
		v, ok := fields[name]
		if !ok || string(v) == "null" {
			continue
		}
		if _, err := ParsePredicate(v); err != nil {
			var fe *FieldError
			if errors.As(err, &fe) && fe.Field != "predicate" {
				return body, &FieldError{Field: name + "." + fe.Field, Reason: fe.Reason}
			}
			return body, &FieldError{Field: name, Reason: strings.TrimPrefix(err.Error(), "predicate: ")}
		}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		return body, fieldErr("body", "%v", err)
	}
	return body, nil
}

// Validate checks a decoded predicate against the schema.
func Validate(p protocol.MemberRulePredicate) error {
	if p.Capability != "" && !slices.Contains(Capabilities, p.Capability) {
		if p.Capability == "observe" {
			return fieldErr("capability", "observe gates no call")
		}
		return fieldErr("capability", "is not one of %s", strings.Join(Capabilities, ", "))
	}
	if p.Branch != "" {
		if len(p.Branch) > maxBranchByte {
			return fieldErr("branch", "is longer than %d bytes", maxBranchByte)
		}
		if strings.ContainsAny(p.Branch, "?[]\\") {
			return fieldErr("branch", "a branch is a name, or a pattern whose only wildcard is *")
		}
		if _, err := path.Match(p.Branch, ""); err != nil {
			return fieldErr("branch", "%v", err)
		}
	}
	if p.PathGlob != nil && (len(p.PathGlob) == 0 || len(p.PathGlob) > maxGlobs) {
		return fieldErr("path_glob", "holds 1 to %d globs, not %d", maxGlobs, len(p.PathGlob))
	}
	for i, g := range p.PathGlob {
		switch {
		case g == "":
			return fieldErr("path_glob", "a glob is empty")
		case len(g) > maxGlobBytes:
			return fieldErr("path_glob", "glob %d is longer than %d bytes", i+1, maxGlobBytes)
		case strings.HasPrefix(g, "/"):
			return fieldErr("path_glob", "glob %d is absolute: globs are relative to the repository", i+1)
		case slices.Contains(strings.Split(g, "/"), ".."):
			return fieldErr("path_glob", "glob %d holds ..", i+1)
		case !doublestar.ValidatePattern(g):
			return fieldErr("path_glob", "glob %d: %v", i+1, doublestar.ErrBadPattern)
		}
	}
	return nil
}

// CheckDirection accepts a narrowing, given or by default, and refuses a
// widening with the sentence the person reads.
func CheckDirection(direction string) error {
	switch direction {
	case "", protocol.MemberRuleNarrow:
		return nil
	case protocol.MemberRuleWiden:
		return ErrWidening
	}
	return fieldErr("direction", "is not narrow or widen")
}

// Enforcement is enforced for a predicate that names calls the gate sees,
// and judged otherwise.
func Enforcement(p *protocol.MemberRulePredicate) string {
	if p == nil || (p.Capability != "" && len(gated[p.Capability]) == 0) {
		return protocol.MemberRuleJudged
	}
	return protocol.MemberRuleEnforced
}

const maxUntil = 366 * 24 * time.Hour

// ParseUntil validates a rule's end: a date (the rule lasts through that
// day, UTC) or a time at most a year ahead, or a session event, stored as
// "<kind>:<session>".
func ParseUntil(u *protocol.MemberRuleUntil, now time.Time) (*time.Time, string, error) {
	at, event, err := parseUntil(u)
	if err != nil || at == nil {
		return at, event, err
	}
	if !at.After(now) {
		return nil, "", fieldErr("until.at", "has passed")
	}
	if at.Sub(now) > maxUntil {
		return nil, "", fieldErr("until.at", "is more than a year ahead")
	}
	return at, "", nil
}

// parseUntil reads a rule's end as ParseUntil does, whatever the time.
func parseUntil(u *protocol.MemberRuleUntil) (*time.Time, string, error) {
	if u == nil {
		return nil, "", nil
	}
	switch {
	case u.At != "" && u.Event != nil:
		return nil, "", fieldErr("until", "set at or event, not both")
	case u.Event != nil:
		if u.Event.Kind != protocol.MemberRuleUntilSessionEnded && u.Event.Kind != protocol.MemberRuleUntilSessionMerged {
			return nil, "", fieldErr("until.event.kind", "is not session_ended or session_merged")
		}
		if u.Event.Session == "" {
			return nil, "", fieldErr("until.event.session", "names no session")
		}
		return nil, u.Event.Kind + ":" + u.Event.Session, nil
	case u.At == "":
		return nil, "", fieldErr("until", "set at or event")
	}
	at, err := time.Parse(time.RFC3339, u.At)
	if err != nil {
		day, derr := time.Parse(time.DateOnly, u.At)
		if derr != nil {
			return nil, "", fieldErr("until.at", "is not a date (2006-01-02) or a time (RFC 3339)")
		}
		at = day.AddDate(0, 0, 1)
	}
	at = at.UTC()
	return &at, "", nil
}
