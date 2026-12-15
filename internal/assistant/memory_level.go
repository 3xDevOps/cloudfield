package assistant

import (
	"context"
	"encoding/json"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// memoryContext is what the memory tools read about the context a call
// runs in: its stored level, which a read or search lowers, whether it is
// a wake turn, and the workspaces whose text it read.
type memoryContext interface {
	Of(ctx context.Context) (protocol.ContextLevel, error)
	Lower(ctx context.Context, l protocol.ContextLevel) error
	// Wake is the id of the wake turn the call runs in; ok is false in a
	// conversation.
	Wake(ctx context.Context) (id string, ok bool)
	Workspaces(ctx context.Context) ([]domain.WorkspaceID, error)
}

// unknownContext stores no level, so every context counts as outside and
// every write it makes is kept apart.
type unknownContext struct{}

func (unknownContext) Of(context.Context) (protocol.ContextLevel, error) {
	return protocol.ContextLevelOutside, nil
}

func (unknownContext) Lower(context.Context, protocol.ContextLevel) error { return nil }

func (unknownContext) Wake(context.Context) (string, bool) { return "", false }

func (unknownContext) Workspaces(context.Context) ([]domain.WorkspaceID, error) { return nil, nil }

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

// memoryLevel is the level field a memory read or search result carries;
// a result without one is outside.
func memoryLevel(result json.RawMessage) protocol.ContextLevel {
	var r struct {
		Level protocol.ContextLevel `json:"level"`
	}
	if json.Unmarshal(result, &r) != nil || levelRank(r.Level) == 0 {
		return protocol.ContextLevelOutside
	}
	return r.Level
}
