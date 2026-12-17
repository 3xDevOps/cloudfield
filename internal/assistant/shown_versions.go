package assistant

import (
	"context"
	"sync"
)

// shownVersions is the question versions the Assistant's reads of Needs
// you returned in the member's conversation running; a reset starts an
// empty record.
type shownVersions struct {
	mu   sync.Mutex
	conv context.Context
	seen map[string]map[int]bool
}

// memberShown is m's shownVersions as the tool socket keeps them.
type memberShown struct{ m *member }

// in returns the record of m's conversation running, holding m.shown.mu
// until done is called.
func (s memberShown) in() (seen map[string]map[int]bool, done func()) {
	s.m.mu.Lock()
	conv := s.m.conv
	s.m.mu.Unlock()
	v := &s.m.shown
	v.mu.Lock()
	if v.conv != conv {
		v.conv, v.seen = conv, map[string]map[int]bool{}
	}
	return v.seen, v.mu.Unlock
}

func (s memberShown) Saw(id string, version int) {
	seen, done := s.in()
	defer done()
	if seen[id] == nil {
		seen[id] = map[int]bool{}
	}
	seen[id][version] = true
}

func (s memberShown) Seen(id string, version int) bool {
	seen, done := s.in()
	defer done()
	return seen[id][version]
}
