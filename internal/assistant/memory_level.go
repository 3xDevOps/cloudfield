package assistant

import (
	"context"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// contextLevel is what the memory tools read about the context a call
// runs in: its stored level and whether it is a wake turn.
type contextLevel interface {
	Of(ctx context.Context) (protocol.ContextLevel, error)
	// Wake is the id of the wake turn the call runs in; ok is false in a
	// conversation.
	Wake(ctx context.Context) (id string, ok bool)
}

// socketLevel is the context the tool socket srv keeps, read when a call
// runs. A socket that keeps none or does not gate on it, a conversation
// marked as one that read outside text, and a context with no stored state
// count as outside.
type socketLevel struct {
	s   *Service
	srv *tools.Server
}

func (l *socketLevel) current(ctx context.Context) (contextlevel.State, error) {
	if l.srv.Levels == nil || !l.srv.LevelGate || l.srv.Marked != nil && l.srv.Marked(ctx) {
		return contextlevel.Unknown, nil
	}
	st, err := l.srv.Levels.Current(ctx, l.srv.Ref())
	if err != nil {
		return contextlevel.Unknown, fmt.Errorf("read this conversation's context level: %w", err)
	}
	return st, nil
}

func (l *socketLevel) Of(ctx context.Context) (protocol.ContextLevel, error) {
	st, err := l.current(ctx)
	return protocolLevel(st), err
}

func protocolLevel(st contextlevel.State) protocol.ContextLevel {
	if !st.Level.Valid() {
		return protocol.ContextLevelOutside
	}
	return protocol.ContextLevel(st.Level.String())
}

func (l *socketLevel) Wake(context.Context) (string, bool) {
	if l.srv.Levels == nil {
		return "", false
	}
	ref := l.srv.Ref()
	return ref.Wake, ref.Kind == contextlevel.KindWake
}

// levelRank orders the levels, outside lowest; an unknown level ranks as
// outside.
func levelRank(l protocol.ContextLevel) int {
	switch l {
	case protocol.ContextLevelPerson:
		return 4
	case protocol.ContextLevelServer:
		return 3
	case protocol.ContextLevelOwn:
		return 2
	case protocol.ContextLevelTeam:
		return 1
	}
	return 0
}
