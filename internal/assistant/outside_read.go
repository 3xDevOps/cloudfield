package assistant

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// ErrConversationRead refuses a connector's prompt in a conversation that
// read outside text: its reply would carry that text to the connector.
var ErrConversationRead = errors.New("assistant.ask: this conversation has read session content")

// refuseConnectorAsk refuses a prompt from origin, a connector's, while
// m's conversation is marked.
func (s *Service) refuseConnectorAsk(ctx context.Context, m *member, origin Origin) error {
	if origin.Door != protocol.AssistantDoorConnector || !s.outsideRead(ctx, m) {
		return nil
	}
	return fmt.Errorf("%w; start a new conversation in Cloudfield to ask from %s", ErrConversationRead, origin.Client)
}

// admitRead is m.admitRead with the conversation's mark stored first, so
// it outlasts a restart that turns assistant-access off.
func (s *Service) admitRead(ctx context.Context, m *member, method string) (func(), *protocol.Error) {
	passed, perr := m.admitRead(method)
	if perr != nil {
		return nil, perr
	}
	if err := s.cfg.Store.MarkAssistantOutsideRead(ctx, m.id); err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: method + ": " + err.Error()}
	}
	return passed, nil
}

// admitRead admits a call of a read behind assistant-access, or refuses
// it unless the turn running is one the member started, and no adapter a
// connector's prompt went to may still run: that adapter, and any shell
// its turn left, can reach the tool socket. passed marks the conversation
// current as the call was admitted, under the same lock as the check, so
// a reset after it leaves the next conversation unmarked.
func (m *member) admitRead(method string) (passed func(), _ *protocol.Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case m.connectorShell, m.sess != nil && m.sess.connector, m.origin.Door == protocol.AssistantDoorConnector:
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + " is not available to connector turns"}
	case m.running == "" || m.origin.Door == "":
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + " needs a turn the member started"}
	}
	conv := m.conv
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.conv == conv {
			m.read = conv
		}
	}, nil
}

// outsideRead reports whether m's conversation read outside text, so no
// call in it passes without a card. It does once a read behind the
// assistant-access option passed in it, and a conversation that had a turn
// before this server process started counts as one that did: the mark is
// kept in memory. With the option off, only a conversation whose stored
// mark says it called such a read is marked.
func (s *Service) outsideRead(ctx context.Context, m *member) bool {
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
	if (s.cfg.Access && row.HarnessSessionID != "") || (!s.cfg.Access && row.OutsideRead) {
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
