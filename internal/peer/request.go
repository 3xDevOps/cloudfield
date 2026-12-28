// Package peer defines questions between two members' Assistants.
package peer

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

var (
	ErrUnavailable = errors.New("peer: unavailable")
	ErrConflict    = errors.New("peer: idempotency key used with different inputs")
	ErrInvalid     = errors.New("peer: invalid request")

	topicTag       = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)
	repositoryName = regexp.MustCompile(`^[a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+$`)
)

// Binding comes from the authenticated listener and the server's approval record.
type Binding struct {
	Member                 domain.MemberID
	Turn, Approval, CardID string
}

type Request struct {
	Workspace domain.WorkspaceID `json:"workspace_id"`
	To        domain.MemberID    `json:"to_member"`
	Kind      string             `json:"kind"`
	Subject   Subject            `json:"subject"`
	Topic     string             `json:"topic_tag"`
	Note      string             `json:"note,omitempty"`
	Key       string             `json:"idempotency_key"`
}

type Subject struct {
	Run        domain.RunID `json:"run_id,omitempty"`
	Repository string       `json:"repository,omitempty"`
	Number     int          `json:"number,omitempty"`
	Path       string       `json:"path,omitempty"`
	Branch     string       `json:"branch,omitempty"`
	Until      int64        `json:"until,omitempty"`
}

type Read struct {
	Method, Target, Version string
	AsMember                domain.MemberID
	At                      time.Time
}

type Citation struct {
	Method  string `json:"method"`
	Target  string `json:"target"`
	Version string `json:"version"`
}

type Answer struct {
	Kind       string
	Facts      json.RawMessage
	Cites      []Citation
	ObservedAt time.Time
}

type Record struct {
	ID                                        string
	Binding                                   Binding
	Request                                   Request
	State, AnsweredBy, EffectiveKind, ReuseOf string
	RecipientVisible                          bool
	CreatedAt                                 time.Time
	ClosedAt, ExpiresAt                       *time.Time
}

// Decode admits each field exactly once and only under its wire spelling.
func Decode(data []byte) (Request, error) {
	var r Request
	var subject json.RawMessage
	if len(data) > 8192 || !utf8.Valid(data) || !object(data, map[string]any{
		"workspace_id": &r.Workspace, "to_member": &r.To, "kind": &r.Kind,
		"subject": &subject, "topic_tag": &r.Topic, "note": &r.Note, "idempotency_key": &r.Key,
	}) {
		return Request{}, ErrInvalid
	}
	s := &r.Subject
	if len(subject) > 1024 || !object(subject, map[string]any{
		"run_id": &s.Run, "repository": &s.Repository, "number": &s.Number,
		"path": &s.Path, "branch": &s.Branch, "until": &s.Until,
	}) || !r.valid() {
		return Request{}, ErrInvalid
	}
	return r, nil
}

func object(raw []byte, fields map[string]any) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return false
	}
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] == nil {
			return false
		}
		var value json.RawMessage
		if d.Decode(&value) != nil || bytes.Equal(value, []byte("null")) || json.Unmarshal(value, fields[key]) != nil {
			return false
		}
		if key != "note" && (bytes.Equal(value, []byte(`""`)) || bytes.Equal(value, []byte("0")) || bytes.Equal(value, []byte("-0"))) {
			return false
		}
		delete(fields, key)
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') {
		return false
	}
	_, err = d.Token()
	return err == io.EOF
}

func (r Request) Validate(b Binding) error {
	if b.Member == "" || b.Member == r.To || b.Turn == "" || !r.valid() {
		return ErrInvalid
	}
	return nil
}

func (r Request) valid() bool {
	if !topicTag.MatchString(r.Topic) || len(r.Key) > 256 || len(r.Note) > 280 ||
		!utf8.ValidString(r.Note) || strings.ContainsAny(r.Note, "\x00\ufffd") {
		return false
	}
	for _, v := range []string{string(r.Workspace), string(r.To), r.Key} {
		if v == "" || strings.TrimSpace(v) != v || len(v) > 256 || !utf8.ValidString(v) || strings.ContainsAny(v, "\x00\r\n\ufffd") {
			return false
		}
	}
	if r.Note != "" {
		switch r.Kind {
		case "ask_person", "fyi", "why", "prefers", "doing":
		default:
			return false
		}
	}
	s := r.Subject
	for _, v := range []string{string(s.Run), s.Path, s.Branch, s.Repository} {
		if len(v) > 1024 || !utf8.ValidString(v) || strings.ContainsAny(v, "\x00\r\n\ufffd") {
			return false
		}
	}
	if strings.TrimSpace(string(s.Run)) != string(s.Run) {
		return false
	}
	raw, err := json.Marshal(s)
	if err != nil || len(raw) > 1024 {
		return false
	}
	if r.Kind == "hold" {
		if s.Until <= 0 {
			return false
		}
		s.Until = 0
	}
	run := s.Run != "" && s == (Subject{Run: s.Run})
	pr := s.Run != "" && s.Number > 0 && repositoryName.MatchString(s.Repository) && s == (Subject{Run: s.Run, Repository: s.Repository, Number: s.Number})
	branch := s == (Subject{Branch: s.Branch}) && domain.ValidMirrorBranch(s.Branch)
	path := s.Path != "" && s == (Subject{Path: s.Path})
	switch r.Kind {
	case "working_on":
		return run || branch || path
	case "owner_of":
		return run
	case "status":
		return pr
	case "may_i":
		return run || pr || branch
	case "hold":
		return run || pr
	case "decision", "preference", "why", "prefers", "doing", "ask_person", "fyi":
		return run || pr || branch || path || s == (Subject{})
	}
	return false
}

// Hash identifies the same typed question across retries and fresh keys.
func (r Request) Hash() [32]byte {
	r.Key = ""
	raw, _ := json.Marshal(r) // only strings and integers
	return sha256.Sum256(raw)
}
