package assistant

import (
	"context"
	"fmt"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/contextlevel"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// contextLevel is what the memory tools read about the context a call
// runs in: its stored level, whether it is a wake turn, and the workspaces
// whose text it read.
type contextLevel interface {
	Of(ctx context.Context) (protocol.ContextLevel, error)
	// Wake is the id of the wake turn the call runs in; ok is false in a
	// conversation.
	Wake(ctx context.Context) (id string, ok bool)
	Workspaces(ctx context.Context) ([]domain.WorkspaceID, error)
}

// socketLevel is the context the tool socket srv keeps, read when a call
// runs. A socket that keeps none, and a context with no stored state, count
// as outside.
type socketLevel struct {
	s   *Service
	srv *tools.Server
}

func (l *socketLevel) current(ctx context.Context) (contextlevel.State, error) {
	if l.srv.Levels == nil {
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
	if err != nil || !st.Level.Valid() {
		return protocol.ContextLevelOutside, err
	}
	return protocol.ContextLevel(st.Level.String()), nil
}

func (l *socketLevel) Wake(context.Context) (string, bool) {
	if l.srv.Levels == nil {
		return "", false
	}
	ref := l.srv.Ref()
	return ref.Wake, ref.Kind == contextlevel.KindWake
}

// Workspaces is the workspaces of the session trees an own context read;
// a context at any other level holds none by tree.
func (l *socketLevel) Workspaces(ctx context.Context) ([]domain.WorkspaceID, error) {
	st, err := l.current(ctx)
	if err != nil || st.Level != contextlevel.Own {
		return nil, err
	}
	var out []domain.WorkspaceID
	for _, id := range st.Trees {
		run, rerr := levelSource{l.s}.run(ctx, id)
		if rerr != nil {
			return nil, rerr
		}
		if run != nil && !slices.Contains(out, run.WorkspaceID) {
			out = append(out, run.WorkspaceID)
		}
	}
	return out, nil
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
