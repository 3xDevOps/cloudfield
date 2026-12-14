package assistant

import (
	"context"
	"log/slog"
)

// outsideRead reports whether m's conversation read outside text, so no
// call in it passes without a card. It does once a read behind the
// assistant-access option passed in it, and a conversation that had a turn
// before this server process started counts as one that did: the mark is
// kept in memory. With the option off, no conversation is marked.
func (s *Service) outsideRead(ctx context.Context, m *member) bool {
	if !s.cfg.Access {
		return false
	}
	m.mu.Lock()
	conv, fresh, read := m.conv, m.fresh, m.read
	m.mu.Unlock()
	switch conv {
	case read:
		return true
	case fresh:
		return false
	}
	row, err := s.stored(ctx, m.id)
	if err != nil {
		slog.Warn("assistant: no conversation record, so it counts as having read outside text", "member", m.id, "error", err)
		return true
	}
	if row.HarnessSessionID != "" {
		return true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conv != conv || m.read == conv {
		return true
	}
	m.fresh = conv
	return false
}
