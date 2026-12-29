// Package carrytest holds fakes of the carry interfaces for tests.
package carrytest

import (
	"context"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Marks is an in-memory carry.Marks. Err, when set, is returned by every read.
type Marks struct {
	mu     sync.Mutex
	marked map[domain.RunID]bool
	Err    error
}

var _ carry.Marks = (*Marks)(nil)

// Mark sets whether run's tree is carried.
func (m *Marks) Mark(run domain.RunID, carried bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.marked == nil {
		m.marked = map[domain.RunID]bool{}
	}
	m.marked[run] = carried
}

func (m *Marks) Marked(_ context.Context, run domain.RunID) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return false, m.Err
	}
	return m.marked[run], nil
}

// Sink is an in-memory carry.RefusalSink. Err, when set, is returned by Refused
// after the refusal is recorded.
type Sink struct {
	mu       sync.Mutex
	refusals []carry.Refusal
	Err      error
}

var _ carry.RefusalSink = (*Sink)(nil)

func (s *Sink) Refused(_ context.Context, r carry.Refusal) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refusals = append(s.refusals, r)
	return s.Err
}

// Refusals returns the refusals received so far.
func (s *Sink) Refusals() []carry.Refusal {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]carry.Refusal(nil), s.refusals...)
}
