package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// ServiceAudited are the Assistant's writes the service answers and audits
// itself, so the server's dispatch never sees them: preferenceWrites
// through auditedPreferences, ownWrites through auditedOwnWrites.
var ServiceAudited = slices.Concat(preferenceWrites, ownWrites)

var (
	preferenceWrites = []string{protocol.MethodAssistantRemember, protocol.MethodAssistantForget}
	ownWrites        = []string{protocol.MethodAssistantMyMemoryWrite, protocol.MethodAssistantMyMemoryRetire, protocol.MethodAssistantPresent}
)

// auditedPreferences audits remember and forget, which preferenceCaller
// answers without reaching the server's dispatch and its audit.
type auditedPreferences struct {
	tools.Caller
	s *Service
	m *member
}

// takenKey carries the approval auditedPreferences took for a call to
// preferenceCaller, which takes none of its own then.
type takenKey struct{}

type takenApproval struct {
	held heldAction
	ok   bool
}

// Call takes the call's approval before its audit, so an audit that
// refuses the call ends that approval, failing its card with the audit's
// error, and a later call cannot run on it.
func (c auditedPreferences) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if c.s.cfg.AuditWrite == nil || !slices.Contains(preferenceWrites, method) {
		return c.Caller.Call(ctx, method, params)
	}
	held, ok := c.m.actions.take(method, params)
	ran := false
	raw, perr := c.s.cfg.AuditWrite(ctx, c.m.id, method, params, func() (json.RawMessage, *protocol.Error) {
		ran = true
		return c.Caller.Call(context.WithValue(ctx, takenKey{}, takenApproval{held, ok}), method, params)
	})
	if ran || !ok || perr == nil {
		return raw, perr
	}
	a := held.action
	a.Outcome, a.Error, a.FinishedAt = protocol.AssistantActionFailed, perr.Message, time.Now().UTC()
	if err := c.s.noteOutcome(held.conv, c.m, a, perr.Message); err != nil {
		return nil, &protocol.Error{Code: perr.Code, Message: perr.Message + "; recording that on its card failed too: " + err.Error()}
	}
	return nil, perr
}

// approval is the approval of the call of method with params: the one its
// audit took, else the oldest held for it.
func (m *member) approval(ctx context.Context, method string, params json.RawMessage) (heldAction, bool) {
	if t, ok := ctx.Value(takenKey{}).(takenApproval); ok {
		return t.held, t.ok
	}
	return m.actions.take(method, params)
}

// auditedOwnWrites audits my_memory.write, my_memory.retire and present,
// which memoryCaller and presentCaller answer without reaching the
// server's dispatch and its audit.
type auditedOwnWrites struct {
	tools.Caller
	s *Service
	m *member
}

func (c auditedOwnWrites) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	switch {
	case c.s.cfg.AuditWrite == nil:
	case slices.Contains(ownWrites, method):
		return c.s.cfg.AuditWrite(ctx, c.m.id, method, params, func() (json.RawMessage, *protocol.Error) { return c.Caller.Call(ctx, method, params) })
	}
	return c.Caller.Call(ctx, method, params)
}
