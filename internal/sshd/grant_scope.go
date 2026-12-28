package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerMethod(protocol.MethodAssistantLevelGet, (*Server).assistantLevelGet)
	registerMethod(protocol.MethodAssistantLevelSet, (*Server).assistantLevelSet)
	registerMethod(protocol.MethodDelegateScopePause, (*Server).delegateScopePause)
	registerMethod(protocol.MethodDelegateScopeResume, (*Server).delegateScopeResume)
}

// levelLabels are the level names a person is shown.
var levelLabels = map[store.Level]string{
	store.LevelAskEverything: "Ask me everything",
	store.LevelAnswerRoutine: "Answer the routine",
	store.LevelKeepMoving:    "Keep work moving",
	store.LevelCarry:         "Carry it end to end",
}

func joinLevels() string {
	names := make([]string, len(store.Levels))
	for i, l := range store.Levels {
		names[i] = string(l)
	}
	return strings.Join(names, ", ")
}

func carryOff(method string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": carrying is not switched on on this server (assistant-carry-answers)"}
}

// liftNeedsDevice refuses a call that lifts or raises a limit on
// Assistants unless it comes from the member's own signed-in device.
func liftNeedsDevice(ctx context.Context, method string) *protocol.Error {
	id, ok := ctx.Value(connIdentityKey{}).(connIdentity)
	if !ok || id.device == "" || id.connector != "" || id.edgeSignIn {
		return &protocol.Error{Code: protocol.CodeDenied,
			Message: method + ": lifting a limit on Assistants needs the Cloudfield app or CLI on a signed-in device"}
	}
	return nil
}

func levelWire(l *store.MemberLevel) protocol.AssistantLevel {
	return protocol.AssistantLevel{Level: string(l.Level), Accept: l.Accept, Version: l.Version, UpdatedAt: l.UpdatedAt}
}

func scopePauseWire(p *store.ScopedPause) protocol.DelegateScopePause {
	return protocol.DelegateScopePause{Server: p.Scope == store.ServerScope, WorkspaceID: string(p.Workspace), PausedAt: p.PausedAt,
		PausedBy: string(p.PausedBy), Via: p.Via}
}

func (s *Server) assistantLevelGet(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if !s.cfg.CarryAnswers {
		return nil, carryOff(protocol.MethodAssistantLevelGet)
	}
	p, perr := decodeParams[protocol.AssistantLevelGetParams](raw)
	if perr != nil {
		return nil, perr
	}
	st := s.cfg.Store
	res := protocol.AssistantLevelGetResult{StepsOn: st.StepsOn(), Workspaces: []protocol.AssistantLevelWorkspace{},
		Changes: []protocol.AssistantLevelChange{}}
	level, err := st.MemberLevel(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	if level != nil {
		wire := levelWire(level)
		res.Level = &wire
	}
	caps, err := st.LevelCaps(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	for _, c := range caps {
		row := protocol.AssistantLevelWorkspace{WorkspaceID: string(c.Workspace), Name: c.Name, Max: string(c.Max), Ceiling: ceilingWire(c.Ceiling)}
		a, aerr := st.DelegateAuthority(ctx, member, c.Workspace)
		if aerr != nil {
			return nil, rpcError(aerr)
		}
		switch {
		case a.Grant == nil:
			row.Pending = level != nil
		case a.Grant.Revoked:
			row.Revoked = true
		default:
			row.Effective = string(grants.EffectiveLevel(level, a, res.StepsOn))
		}
		pause, serr := st.GetScopePause(ctx, store.WorkspaceScope(c.Workspace))
		if serr != nil {
			return nil, rpcError(serr)
		}
		if pause != nil {
			wire := scopePauseWire(pause)
			row.Pause = &wire
		}
		res.Workspaces = append(res.Workspaces, row)
	}
	pause, err := st.GetPause(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	if pause != nil {
		wire := pauseWire(pause)
		res.Pause = &wire
	}
	server, err := st.GetScopePause(ctx, store.ServerScope)
	if err != nil {
		return nil, rpcError(err)
	}
	if server != nil {
		wire := scopePauseWire(server)
		res.ServerPause = &wire
	}
	changes, before, err := st.LevelHistory(ctx, member, p.Before, p.Limit)
	if err != nil {
		return nil, rpcError(err)
	}
	for _, c := range changes {
		res.Changes = append(res.Changes, protocol.AssistantLevelChange{Version: c.Version, From: string(c.From), To: string(c.To),
			Words: c.Words, SourceRef: c.SourceRef, Via: c.Via, At: c.At})
	}
	res.Before = before
	return res, nil
}

// assistantLevelSet saves the caller's level from Settings, keeping the
// steps they accepted; a first level accepts every step switched on. A
// first level above ask_everything counts as a raise.
func (s *Server) assistantLevelSet(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if !s.cfg.CarryAnswers {
		return nil, carryOff(protocol.MethodAssistantLevelSet)
	}
	if perr := memberOnly(ctx, protocol.MethodAssistantLevelSet); perr != nil {
		return nil, perr
	}
	p, perr := decodeLaunchParams[protocol.AssistantLevelSetParams](raw)
	if perr != nil {
		return nil, perr
	}
	level := store.Level(p.Level)
	if level.Rank() < 0 {
		return nil, invalidParams("unknown level " + p.Level + "; levels are " + joinLevels())
	}
	setUp := false
	if trees, ok := s.cfg.Store.(carriedTrees); ok {
		var err error
		if _, setUp, err = trees.SetUpAt(ctx, member); err != nil {
			return nil, rpcError(err)
		}
	}
	if !setUp {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: protocol.MethodAssistantLevelSet + ": set up your Assistant first"}
	}
	st := s.cfg.Store
	cur, err := st.MemberLevel(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	// Raising the level widens what the Assistant does alone, so it needs
	// the member in person on a signed-in device; lowering does not.
	if cur == nil && level != store.LevelAskEverything || cur != nil && level.Rank() > cur.Level.Rank() {
		if perr := s.setupDevice(ctx, protocol.MethodAssistantLevelSet); perr != nil {
			return nil, perr
		}
	}
	on := st.StepsOn()
	accept := on
	if cur != nil {
		accept = cur.Accept
	}
	saved, err := st.SaveLevel(ctx, store.LevelChange{Member: member, Level: level, StepsOn: on, Accept: accept,
		Words: levelLabels[level], SourceRef: "settings", Writer: grantWriter(ctx, member), BaseVersion: p.BaseVersion,
		FirstSave: p.BaseVersion == 0})
	if conflict := (*store.LevelConflictError)(nil); errors.As(err, &conflict) {
		out := &protocol.Error{Code: protocol.CodeConflict, Message: conflict.Error()}
		if conflict.Saved != nil {
			if data, merr := json.Marshal(levelWire(conflict.Saved)); merr == nil {
				out.Data = data
			}
		}
		return nil, out
	}
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.AssistantLevelSetResult{Level: levelWire(saved)}, nil
}

// scopeOf is the scope a scope method's params name, once member may act
// on it: a workspace's admin, or a super admin for the server.
func (s *Server) scopeOf(ctx context.Context, member domain.MemberID, method string, p protocol.DelegateScopeParams) (string, *protocol.Error) {
	if p.Server == (p.WorkspaceID != "") {
		return "", invalidParams("give workspace_id or server, not both")
	}
	if !p.Server {
		ws, perr := s.grantWorkspace(ctx, member, method, p.WorkspaceID, permissions.WorkspaceAdmin)
		if perr != nil {
			return "", perr
		}
		return store.WorkspaceScope(ws), nil
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return "", rpcError(err)
	}
	if cerr := permissions.Check(permissions.ServerAdmin, actor, permissions.Target{}); cerr != nil {
		return "", checkError(method, cerr)
	}
	return store.ServerScope, nil
}

// delegateScopePause is refused with assistant-carry-answers off;
// delegateScopeResume is not, so a Pause set while it was on can be lifted.
func (s *Server) delegateScopePause(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if !s.cfg.CarryAnswers {
		return nil, carryOff(protocol.MethodDelegateScopePause)
	}
	if perr := memberOnly(ctx, protocol.MethodDelegateScopePause); perr != nil {
		return nil, perr
	}
	p, perr := decodeLaunchParams[protocol.DelegateScopeParams](raw)
	if perr != nil {
		return nil, perr
	}
	scope, perr := s.scopeOf(ctx, member, protocol.MethodDelegateScopePause, p)
	if perr != nil {
		return nil, perr
	}
	pause, err := s.cfg.Store.PauseScope(ctx, scope, grantWriter(ctx, member))
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.DelegateScopePauseResult{Pause: scopePauseWire(pause)}, nil
}

func (s *Server) delegateScopeResume(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if perr := memberOnly(ctx, protocol.MethodDelegateScopeResume); perr != nil {
		return nil, perr
	}
	p, perr := decodeLaunchParams[protocol.DelegateScopeParams](raw)
	if perr != nil {
		return nil, perr
	}
	scope, perr := s.scopeOf(ctx, member, protocol.MethodDelegateScopeResume, p)
	if perr != nil {
		return nil, perr
	}
	if perr := liftNeedsDevice(ctx, protocol.MethodDelegateScopeResume); perr != nil {
		return nil, perr
	}
	resumed, err := s.cfg.Store.ResumeScope(ctx, scope, grantWriter(ctx, member))
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.DelegateResumeResult{Resumed: resumed}, nil
}
