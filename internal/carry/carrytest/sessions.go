package carrytest

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Sent is one message a fake sent to a session.
type Sent struct {
	Run  domain.RunID
	Text string
	Key  string
}

// Push is one Needs you item shown, pushed to To.
type Push struct {
	ID string
	To domain.MemberID
}

// Noted is one timeline note.
type Noted struct {
	Run        domain.RunID
	By         domain.MemberID
	Text       string
	AgentNamed bool
}

// Sessions is an in-memory carry.Sessions. Runs are read from Read; names
// from Names, falling back to the member's id.
type Sessions struct {
	Read  func(ctx context.Context, run domain.RunID) (*domain.Run, error)
	Names map[domain.MemberID]string
	// HideErr, when set, is what HideRequest returns after it hid the item,
	// as the scheduler fails to publish what it already removed.
	HideErr error

	mu       sync.Mutex
	shown    map[string]string
	since    map[string]time.Time
	pushes   []Push
	hidden   []string
	messages []Sent
	notes    []Noted
}

var _ carry.Sessions = (*Sessions)(nil)

func (s *Sessions) Run(ctx context.Context, run domain.RunID) (*domain.Run, error) {
	if s.Read == nil {
		return nil, fmt.Errorf("carrytest: no session %s", run)
	}
	return s.Read(ctx, run)
}

func (s *Sessions) Name(_ context.Context, member domain.MemberID) (string, error) {
	if name, ok := s.Names[member]; ok {
		return name, nil
	}
	return string(member), nil
}

func (s *Sessions) ShowRequest(_ context.Context, _ domain.RunID, id, title string, to domain.MemberID, since time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.shown[id]; ok {
		return nil
	}
	if s.shown == nil {
		s.shown, s.since = map[string]string{}, map[string]time.Time{}
	}
	s.shown[id], s.since[id] = title, since
	s.pushes = append(s.pushes, Push{ID: id, To: to})
	return nil
}

func (s *Sessions) HideRequest(_ context.Context, _ domain.RunID, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.shown, id)
	s.hidden = append(s.hidden, id)
	return s.HideErr
}

func (s *Sessions) Message(_ context.Context, run domain.RunID, text, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, Sent{Run: run, Text: text, Key: key})
	return nil
}

func (s *Sessions) Note(_ context.Context, run domain.RunID, by domain.MemberID, text string, agentNamed bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notes = append(s.notes, Noted{Run: run, By: by, Text: text, AgentNamed: agentNamed})
	return nil
}

// Shown returns the open items by request id, with their titles.
func (s *Sessions) Shown() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]string, len(s.shown))
	for id, title := range s.shown {
		out[id] = title
	}
	return out
}

// Pushes returns the items shown, one per push, in order.
func (s *Sessions) Pushes() []Push {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Push(nil), s.pushes...)
}

// Since returns the waiting-since time item id was shown with.
func (s *Sessions) Since(id string) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.since[id]
}

// Messages returns the messages sent so far.
func (s *Sessions) Messages() []Sent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Sent(nil), s.messages...)
}

// Notes returns the timeline notes written so far.
func (s *Sessions) Notes() []Noted {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Noted(nil), s.notes...)
}

// Merger is a carry.Merger that returns Result or Err and records each pull
// request it was asked to merge.
type Merger struct {
	Result string
	Err    error

	mu     sync.Mutex
	merged []int
}

var _ carry.Merger = (*Merger)(nil)

func (m *Merger) MergePR(_ context.Context, r carry.Request) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.merged = append(m.merged, r.PRNumber)
	return m.Result, m.Err
}

// Merged returns the pull requests merged so far.
func (m *Merger) Merged() []int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]int(nil), m.merged...)
}
