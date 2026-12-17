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
// runs in: its stored level, whether it is a wake turn, and what a write
// takes from it.
type contextLevel interface {
	Of(ctx context.Context) (protocol.ContextLevel, error)
	// Wake is the id of the wake turn the call runs in; ok is false in a
	// conversation.
	Wake(ctx context.Context) (id string, ok bool)
	Write(ctx context.Context) (writeContext, error)
}

// writeContext is what a write takes from one read of its context: the
// level and, at own, the workspaces of the session trees it read. Known is
// false when an own context read text of a tree that cannot be resolved.
type writeContext struct {
	Level      protocol.ContextLevel
	Workspaces []domain.WorkspaceID
	Known      bool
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

// Write reads the context once. Own text of no named tree, and a tree
// whose session is gone, leave it unknown.
func (l *socketLevel) Write(ctx context.Context) (writeContext, error) {
	st, err := l.current(ctx)
	if err != nil {
		return writeContext{}, err
	}
	wc := writeContext{Level: protocolLevel(st), Known: true}
	if st.Level != contextlevel.Own {
		return wc, nil
	}
	wc.Known = !st.Several || len(st.Trees) > 1
	for _, id := range st.Trees {
		run, rerr := levelSource{l.s}.run(ctx, id)
		if rerr != nil {
			return writeContext{}, rerr
		}
		if run == nil {
			wc.Known = false
			continue
		}
		if !slices.Contains(wc.Workspaces, run.WorkspaceID) {
			wc.Workspaces = append(wc.Workspaces, run.WorkspaceID)
		}
	}
	return wc, nil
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
