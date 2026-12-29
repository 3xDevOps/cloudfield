package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/wake"
)

func init() {
	registerMethod(protocol.MethodGrantGet, (*Server).grantGet)
	registerMethod(protocol.MethodGrantSet, (*Server).grantSet)
	registerMethod(protocol.MethodGrantRevoke, (*Server).grantRevoke)
	registerMethod(protocol.MethodCeilingGet, (*Server).ceilingGet)
	registerMethod(protocol.MethodCeilingSet, (*Server).ceilingSet)
	registerMethod(protocol.MethodDelegatePause, (*Server).delegatePause)
	registerMethod(protocol.MethodDelegateResume, (*Server).delegateResume)
}

// grantWorkspace is the workspace of a grant method's params, once member
// may act on it as needed. An unreachable workspace reads as a missing one.
func (s *Server) grantWorkspace(ctx context.Context, member domain.MemberID, method, id string, need permissions.Capability) (domain.WorkspaceID, *protocol.Error) {
	if id == "" {
		return "", invalidParams("workspace_id is required")
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return "", rpcError(err)
	}
	ws := domain.WorkspaceID(id)
	if cerr := permissions.Check(need, actor, permissions.Target{Workspace: ws}); cerr != nil {
		return "", checkError(method, cerr)
	}
	if _, err := s.cfg.Store.GetWorkspace(ctx, ws); err != nil {
		return "", rpcError(err)
	}
	noteWorkspace(ctx, ws)
	return ws, nil
}

// grantWriter is the caller of the call behind ctx, with the door it came
// through and its device.
func grantWriter(ctx context.Context, member domain.MemberID) store.GrantWriter {
	via, _, _ := auditVia(ctx)
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	return store.GrantWriter{By: member, Via: via, Device: string(id.device)}
}

// grantCapabilities checks names against the store's capabilities.
func grantCapabilities(names []string) ([]store.GrantCapability, *protocol.Error) {
	caps := make([]store.GrantCapability, 0, len(names))
	for _, n := range names {
		c := store.GrantCapability(n)
		if !slices.Contains(store.GrantCapabilities, c) {
			return nil, invalidParams("unknown capability " + n + "; capabilities are " + joinCapabilities(store.GrantCapabilities))
		}
		caps = append(caps, c)
	}
	return caps, nil
}

func joinCapabilities(caps []store.GrantCapability) string {
	return strings.Join(capabilityNames(caps), ", ")
}

func (s *Server) grantGet(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.GrantWorkspaceParams](raw)
	if perr != nil {
		return nil, perr
	}
	ws, perr := s.grantWorkspace(ctx, member, protocol.MethodGrantGet, p.WorkspaceID, permissions.View)
	if perr != nil {
		return nil, perr
	}
	var res protocol.GrantGetResult
	g, err := s.cfg.Store.GetGrant(ctx, member, ws)
	switch {
	case err == nil:
		wire := grantWire(g)
		res.Grant = &wire
	case !errors.Is(err, store.ErrNotFound):
		return nil, rpcError(err)
	}
	c, err := s.cfg.Store.GetCeiling(ctx, ws)
	if err != nil {
		return nil, rpcError(err)
	}
	res.Ceiling = ceilingWire(c)
	pause, err := s.cfg.Store.GetPause(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	if pause != nil {
		wire := pauseWire(pause)
		res.Pause = &wire
	}
	return res, nil
}

func (s *Server) grantSet(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if perr := memberOnly(ctx, protocol.MethodGrantSet); perr != nil {
		return nil, perr
	}
	p, perr := decodeLaunchParams[protocol.GrantSetParams](raw)
	if perr != nil {
		return nil, perr
	}
	ws, perr := s.grantWorkspace(ctx, member, protocol.MethodGrantSet, p.WorkspaceID, permissions.View)
	if perr != nil {
		return nil, perr
	}
	if len(p.Capabilities) == 0 {
		return nil, invalidParams("capabilities is required; " + protocol.MethodGrantRevoke + " removes a grant")
	}
	caps, perr := grantCapabilities(p.Capabilities)
	if perr != nil {
		return nil, perr
	}
	grantable := grants.Grantable()
	for _, c := range caps {
		if !slices.Contains(grantable, c) {
			return nil, invalidParams(string(c) + " is not granted in this release; a grant may hold " + joinCapabilities(grantable))
		}
	}
	if p.ExpiresAt != nil && !p.ExpiresAt.After(time.Now()) {
		return nil, invalidParams("expires_at " + p.ExpiresAt.UTC().Format(time.RFC3339) + " is not in the future")
	}
	ceiling, err := s.cfg.Store.GetCeiling(ctx, ws)
	if err != nil {
		return nil, rpcError(err)
	}
	var above []store.GrantCapability
	for _, c := range caps {
		if !slices.Contains(ceiling.Capabilities, c) && !slices.Contains(above, c) {
			above = append(above, c)
		}
	}
	if len(above) > 0 {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: protocol.MethodGrantSet + ": the workspace's ceiling does not allow " +
			joinCapabilities(above) + "; a workspace admin raises it with " + protocol.MethodCeilingSet}
	}
	g, err := s.cfg.Store.SetGrant(ctx, store.GrantChange{Member: member, Workspace: ws, Capabilities: caps,
		ExpiresAt: p.ExpiresAt, BaseVersion: p.BaseVersion, Writer: grantWriter(ctx, member)})
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.GrantResult{Grant: grantWire(g)}, nil
}

func (s *Server) grantRevoke(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if perr := s.narrowFromAssistant(ctx, member, protocol.MethodGrantRevoke, raw); perr != nil {
		return nil, perr
	}
	p, perr := decodeLaunchParams[protocol.GrantWorkspaceParams](raw)
	if perr != nil {
		return nil, perr
	}
	ws, perr := s.grantWorkspace(ctx, member, protocol.MethodGrantRevoke, p.WorkspaceID, permissions.View)
	if perr != nil {
		return nil, perr
	}
	g, err := s.revokeGrant(ctx, member, ws, raw)
	if errors.Is(err, store.ErrNotFound) {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "you hold no grant in workspace " + string(ws)}
	}
	if err != nil {
		return nil, rpcError(err)
	}
	if w := s.cfg.Services.Wake; w != nil {
		named, wsErr := s.cfg.Store.GetWorkspace(ctx, ws)
		if wsErr != nil {
			return nil, rpcError(wsErr)
		}
		if err = w.Cancel(ctx, member, wake.Revoked(named.Name)); err != nil {
			return nil, rpcError(err)
		}
	}
	return protocol.GrantResult{Grant: grantWire(g)}, nil
}

func (s *Server) ceilingGet(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.GrantWorkspaceParams](raw)
	if perr != nil {
		return nil, perr
	}
	ws, perr := s.grantWorkspace(ctx, member, protocol.MethodCeilingGet, p.WorkspaceID, permissions.View)
	if perr != nil {
		return nil, perr
	}
	c, err := s.cfg.Store.GetCeiling(ctx, ws)
	if err != nil {
		return nil, rpcError(err)
	}
	res := protocol.CeilingResult{Ceiling: ceilingWire(c)}
	pause, err := s.cfg.Store.GetScopePause(ctx, store.WorkspaceScope(ws))
	if err != nil {
		return nil, rpcError(err)
	}
	if pause != nil {
		wire := scopePauseWire(pause)
		res.Pause = &wire
	}
	server, err := s.cfg.Store.GetScopePause(ctx, store.ServerScope)
	if err != nil {
		return nil, rpcError(err)
	}
	if server != nil {
		wire := scopePauseWire(server)
		res.ServerPause = &wire
	}
	return res, nil
}

func (s *Server) ceilingSet(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if perr := memberOnly(ctx, protocol.MethodCeilingSet); perr != nil {
		return nil, perr
	}
	p, perr := decodeLaunchParams[protocol.CeilingSetParams](raw)
	if perr != nil {
		return nil, perr
	}
	ws, perr := s.grantWorkspace(ctx, member, protocol.MethodCeilingSet, p.WorkspaceID, permissions.WorkspaceAdmin)
	if perr != nil {
		return nil, perr
	}
	if (p.Level != "") == (p.Capabilities != nil) {
		return nil, invalidParams("give level or capabilities, not both")
	}
	if p.Level != "" && !s.cfg.CarryAnswers {
		return nil, carryOff(protocol.MethodCeilingSet)
	}
	level := store.Level(p.Level)
	if p.Level != "" && level.Rank() < 0 {
		return nil, invalidParams("unknown level " + p.Level + "; levels are " + joinLevels())
	}
	caps, perr := grantCapabilities(p.Capabilities)
	if perr != nil {
		return nil, perr
	}
	cur, err := s.cfg.Store.GetCeiling(ctx, ws)
	if err != nil {
		return nil, rpcError(err)
	}
	if cur.Version != p.BaseVersion {
		return nil, rpcError(fmt.Errorf("%w: the ceiling is at version %d, not %d", store.ErrConflict, cur.Version, p.BaseVersion))
	}
	steps := s.cfg.Store.StepsOn()
	if p.Level != "" {
		caps = store.Preset(level, steps)
	}
	raises := store.CapLevel(&store.Ceiling{Level: level, Capabilities: caps}, steps).Rank() > store.CapLevel(cur, steps).Rank() ||
		slices.ContainsFunc(caps, func(c store.GrantCapability) bool { return !slices.Contains(cur.Capabilities, c) })
	if raises {
		if perr := liftNeedsDevice(ctx, protocol.MethodCeilingSet); perr != nil {
			return nil, perr
		}
	}
	w := grantWriter(ctx, member)
	var c *store.Ceiling
	if p.Level != "" {
		c, err = s.cfg.Store.SetCeilingLevel(ctx, ws, level, p.BaseVersion, w)
	} else {
		c, err = s.cfg.Store.SetCeiling(ctx, ws, caps, p.BaseVersion, w)
	}
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.CeilingResult{Ceiling: ceilingWire(c)}, nil
}

// delegatePause is open to the Assistant, which may stop itself.
func (s *Server) delegatePause(ctx context.Context, member domain.MemberID, _ json.RawMessage) (any, *protocol.Error) {
	pause, err := s.cfg.Store.PauseDelegates(ctx, member, grantWriter(ctx, member))
	if err != nil {
		return nil, rpcError(err)
	}
	s.drives.endAll(member, errDrivePause)
	if w := s.cfg.Services.Wake; w != nil {
		if err = w.Cancel(ctx, member, wake.ErrPaused); err != nil {
			return nil, rpcError(err)
		}
	}
	return protocol.DelegatePauseResult{Pause: pauseWire(pause)}, nil
}

func (s *Server) delegateResume(ctx context.Context, member domain.MemberID, _ json.RawMessage) (any, *protocol.Error) {
	if perr := memberOnly(ctx, protocol.MethodDelegateResume); perr != nil {
		return nil, perr
	}
	resumed, err := s.cfg.Store.ResumeDelegates(ctx, member, grantWriter(ctx, member))
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.DelegateResumeResult{Resumed: resumed}, nil
}

func capabilityNames(caps []store.GrantCapability) []string {
	names := make([]string, len(caps))
	for i, c := range caps {
		names[i] = string(c)
	}
	return names
}

func grantWire(g *store.Grant) protocol.Grant {
	return protocol.Grant{ID: g.ID, WorkspaceID: string(g.Workspace), Version: g.Version, Capabilities: capabilityNames(g.Capabilities),
		ExpiresAt: g.ExpiresAt, Revoked: g.Revoked, Level: string(g.Level), LevelVersion: g.LevelVersion, RuleID: g.RuleID,
		WrittenVia: g.WrittenVia, UpdatedAt: g.UpdatedAt}
}

func ceilingWire(c *store.Ceiling) protocol.GrantCeiling {
	return protocol.GrantCeiling{WorkspaceID: string(c.Workspace), Version: c.Version, Capabilities: capabilityNames(c.Capabilities),
		Level: string(c.Level), WrittenBy: string(c.WrittenBy), UpdatedAt: c.UpdatedAt}
}

func pauseWire(p *store.Pause) protocol.DelegatePause {
	return protocol.DelegatePause{PausedAt: p.PausedAt, Via: p.Via}
}

// WakeCanceller stops the turn a member's Assistant started on its own,
// for cause (wake.Consumer).
type WakeCanceller interface {
	Cancel(ctx context.Context, member domain.MemberID, cause error) error
}
