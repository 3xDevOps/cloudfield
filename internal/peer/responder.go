package peer

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
)

// ResponderRun identifies one authenticated listener. None of these fields
// come from a tool call.
type ResponderRun struct {
	RequestID, Execution string
	Asker, Owner         domain.MemberID
	Workspace            domain.WorkspaceID
}

type ResponderInput struct {
	Record     Record
	Decision   Decision
	Execution  string
	FixedBytes int // instructions and tool definitions in the model input
	Evidence   []ResponderEvidence
}

// ResponderEvidence pairs a committed read with one whole projected fact.
type ResponderEvidence struct {
	Run   ResponderRun
	Read  Read
	Quote *ResponderQuote
	Work  *ResponderWork
}

type ResponderQuote struct {
	Body   string    `json:"body"`
	Date   time.Time `json:"date"`
	Source string    `json:"source"`
	Writer string    `json:"writer"`
}

type ResponderWork struct {
	Run        domain.RunID     `json:"run_id"`
	Status     domain.RunStatus `json:"status,omitempty"`
	SnapshotAt *time.Time       `json:"snapshot_at,omitempty"`
	Repository string           `json:"repository,omitempty"`
	Number     int              `json:"number,omitempty"`
	State      string           `json:"state,omitempty"`
	CheckedAt  *time.Time       `json:"checked_at,omitempty"`
}

// ResponderReply is advice from the recipient's Assistant.
type ResponderReply struct {
	Kind, Text                string
	SuggestHold, SuggestBrief bool
	Cites                     []Citation
}

// ResponderRelease must reauthorize the running execution and all committed
// reads in one transaction, including uncited sources. A non-nil reply must
// close the request and record attribution, dependencies and audit there.
type ResponderRelease func(context.Context, ResponderRun, []Read, *ResponderReply) error

// ResponderCall accepts one tool invocation. A successful reply returns no
// bytes and is the listener's signal to end the execution.
type ResponderCall func(method string, params []byte) (json.RawMessage, error)

type responder struct {
	authorize func(context.Context, *ResponderReply) bool
	results   map[string]*responderResult
	receipts  map[string]Citation
}

type responderResult struct {
	data     json.RawMessage
	receipts map[string]Citation
}

type responderFact struct {
	Receipt string          `json:"receipt"`
	Quote   *ResponderQuote `json:"quote,omitempty"`
	Work    *ResponderWork  `json:"work,omitempty"`
}

// OpenResponder freezes the untrusted question and projections before
// releasing input. ctx spans this execution, including startup.
func OpenResponder(ctx context.Context, enabled bool, in ResponderInput, release ResponderRelease) (json.RawMessage, ResponderCall, error) {
	r := in.Record
	q := r.Request
	now := time.Now()
	if !enabled || !in.Decision.Responder || release == nil || ctx.Err() != nil ||
		in.Execution == "" || r.ID == "" || r.State != "pending" || r.ReuseOf != "" ||
		r.ExpiresAt == nil || !now.Before(*r.ExpiresAt) || r.CreatedAt.IsZero() || r.CreatedAt.After(now) ||
		q.Validate(r.Binding) != nil || q.Kind != r.EffectiveKind || q.Kind != in.Decision.Kind ||
		(q.Kind != "why" && q.Kind != "prefers" && q.Kind != "doing") ||
		len(in.Evidence) == 0 || len(in.Evidence) > 5 || in.FixedBytes <= 0 || in.FixedBytes > 16<<10 {
		return nil, nil, ErrUnavailable
	}
	run := ResponderRun{RequestID: r.ID, Execution: in.Execution, Asker: r.Binding.Member, Owner: q.To, Workspace: q.Workspace}
	deadline := now.Add(2 * time.Minute)
	if r.ExpiresAt.Before(deadline) {
		deadline = *r.ExpiresAt
	}
	prompt, err := json.Marshal(struct {
		Kind    string  `json:"kind"`
		Subject Subject `json:"subject"`
		Topic   string  `json:"topic_tag"`
		Note    string  `json:"note,omitempty"`
	}{q.Kind, q.Subject, q.Topic, q.Note})
	if err != nil {
		return nil, nil, ErrUnavailable
	}
	s := &responder{
		results:  make(map[string]*responderResult),
		receipts: make(map[string]Citation),
	}
	var reads []Read
	groups := make(map[string][]responderFact)
	for _, e := range in.Evidence {
		read := e.Read
		method := e.method(q)
		if e.Run != run || read.AsMember != run.Asker || read.Target == "" || read.Version == "" ||
			read.At.Before(r.CreatedAt) || read.At.After(now) || method == "" {
			return nil, nil, ErrUnavailable
		}
		id := rand.Text()
		reads = append(reads, read)
		if s.results[method] == nil {
			s.results[method] = &responderResult{receipts: make(map[string]Citation)}
		}
		s.results[method].receipts[id] = Citation{Method: read.Method, Target: read.Target, Version: read.Version}
		groups[method] = append(groups[method], responderFact{Receipt: id, Quote: e.Quote, Work: e.Work})
	}
	size := len(prompt) + in.FixedBytes
	for method, facts := range groups {
		raw, err := json.Marshal(facts)
		size += len(raw)
		if err != nil || size > 16<<10 {
			return nil, nil, ErrUnavailable
		}
		s.results[method].data = raw
	}
	s.authorize = func(check context.Context, reply *ResponderReply) bool {
		return check.Err() == nil && release(check, run, slices.Clone(reads), reply) == nil && check.Err() == nil
	}
	check, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	if !s.authorize(check, nil) {
		return nil, nil, ErrUnavailable
	}
	slot := make(chan struct{}, 1)
	return prompt, func(method string, params []byte) (json.RawMessage, error) {
		callCtx, stop := context.WithDeadline(ctx, deadline)
		defer stop()
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
			return s.call(callCtx, method, params)
		case <-callCtx.Done():
			return nil, ErrUnavailable
		}
	}, nil
}

func (s *responder) call(ctx context.Context, method string, params []byte) (json.RawMessage, error) {
	if s.results == nil || len(params) > 4096 || !utf8.Valid(params) {
		return nil, ErrUnavailable
	}
	if method == "peer.reply" {
		reply := s.reply(params)
		if reply == nil {
			return nil, ErrUnavailable
		}
		s.results = nil
		if !s.authorize(ctx, reply) {
			return nil, ErrUnavailable
		}
		return nil, nil
	}
	result := s.results[method]
	if result == nil || !object(params, nil) {
		return nil, ErrUnavailable
	}
	if !s.authorize(ctx, nil) {
		s.results = nil
		return nil, ErrUnavailable
	}
	delete(s.results, method)
	maps.Copy(s.receipts, result.receipts)
	return result.data, nil
}

func (e ResponderEvidence) method(q Request) string {
	if e.Quote != nil && e.Work == nil && e.Read.Method == "assistant.memory.shared" {
		quote := e.Quote
		if strings.TrimSpace(quote.Body) == "" || !utf8.ValidString(quote.Body) || quote.Date.IsZero() || quote.Date.After(e.Read.At) ||
			(quote.Writer != memstore.ByPerson && quote.Writer != memstore.ByServer && quote.Writer != memstore.ByAssistant) {
			return ""
		}
		switch quote.Source {
		case memstore.SourceMessage, memstore.SourceQuestion, memstore.SourceCard, memstore.SourceGrant, memstore.SourceSession,
			memstore.SourceLookup, memstore.SourceSetup, memstore.SourceImport, memstore.SourceSettings, memstore.SourceWake:
			return "peer.shared"
		}
	}
	w, subject := e.Work, q.Subject
	if q.Kind != "doing" || w == nil || e.Quote != nil || subject == (Subject{}) || w.Run == "" || string(w.Run) != e.Read.Target ||
		(subject.Run != "" && subject.Run != w.Run) {
		return ""
	}
	if subject.Number != 0 {
		if e.Read.Method == "run.get" && w.Repository == strings.ToLower(subject.Repository) && w.Number == subject.Number &&
			(w.State == "open" || w.State == "merged" || w.State == "closed") && w.Status == "" && w.SnapshotAt == nil &&
			w.CheckedAt != nil && !w.CheckedAt.IsZero() && !w.CheckedAt.After(e.Read.At) {
			return "peer.work"
		}
		return ""
	}
	if !w.Status.Valid() || w.Status.Terminal() || w.Repository != "" || w.Number != 0 || w.State != "" || w.CheckedAt != nil {
		return ""
	}
	if subject.Path != "" {
		if e.Read.Method == "workspace.timeline" && w.SnapshotAt != nil && !w.SnapshotAt.IsZero() && !w.SnapshotAt.After(e.Read.At) {
			return "peer.work"
		}
	} else if e.Read.Method == "run.list" && w.SnapshotAt == nil {
		return "peer.work"
	}
	return ""
}

func (s *responder) reply(params []byte) *ResponderReply {
	var reply ResponderReply
	var ids []string
	if !object(params, map[string]any{"kind": &reply.Kind, "text": &reply.Text, "receipts": &ids, "hold": &reply.SuggestHold, "brief": &reply.SuggestBrief}) ||
		len(ids) == 0 || len(ids) > len(s.receipts) || strings.ContainsAny(reply.Text, "\x00\ufffd") {
		return nil
	}
	encoded, err := json.Marshal(reply.Text)
	if err != nil || len(encoded) > 4096 {
		return nil
	}
	switch reply.Kind {
	case "answer":
	case "ask_person", "unavailable":
		if reply.Text != "" {
			return nil
		}
	default:
		return nil
	}
	seen := make(map[string]bool)
	for _, id := range ids {
		cite, ok := s.receipts[id]
		if !ok || seen[id] {
			return nil
		}
		seen[id] = true
		reply.Cites = append(reply.Cites, cite)
	}
	return &reply
}
