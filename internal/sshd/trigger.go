package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeclient "github.com/cloudfield-ai/cloudfield/internal/edge/client"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/serverunit"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/templates"
)

// A trigger, like a schedule, launches sessions as its creator, who is
// checked again at every launch.
func init() {
	registerGuarded(protocol.MethodTriggerList, permissions.View, workspaceTarget, (*Server).triggerList)
	registerGuarded(protocol.MethodTriggerSave, permissions.Launch, workspaceTarget, (*Server).triggerSave)
	registerGuarded(protocol.MethodTriggerDelete, permissions.Launch, workspaceTarget, (*Server).triggerDelete)
	registerGuarded(protocol.MethodTriggerRequests, permissions.View, workspaceTarget, (*Server).triggerRequests)
}

// triggerPath is where, below the server's connector path, triggers take
// requests: every edge forwards that path and all below it.
const triggerPath = "/triggers/"

// shownRequests is how many requests trigger.requests returns.
const shownRequests = 20

// EdgeHTTP serves the requests the edge forwards: a tool's web request to
// its trigger, and every other to connector.
func (s *Server) EdgeHTTP(connector http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", connector)
	mux.HandleFunc("POST "+edgeproto.MCPPath(edgeproto.ServerID(s.hostKey.PublicKey()))+triggerPath+"{trigger}", func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.Services.Templates == nil {
			http.Error(w, "template service not configured", http.StatusServiceUnavailable)
			return
		}
		s.cfg.Services.Templates.TakeRequest(w, r)
	})
	return mux
}

// noTriggers says why this server can take no web requests, empty when it
// can.
func (s *Server) noTriggers() string {
	if s.currentEdgeOwner() != nil {
		return ""
	}
	return fmt.Sprintf("this server has no edge (edge-url is empty), so no tool can reach it; "+
		"an admin turns it on with: sudo %s config set edge-url %s, then sudo systemctl restart %s",
		selfupdate.ServerCommand(), edgeclient.DefaultURL, serverunit.RestartName())
}

func (s *Server) triggerList(ctx context.Context, _ domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	svc, perr := s.templates()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.TriggerListParams](params)
	if perr != nil {
		return nil, perr
	}
	workspace, perr := s.templateWorkspace(ctx, p.WorkspaceID)
	if perr != nil {
		return nil, perr
	}
	list, err := svc.Triggers(ctx, workspace)
	if err != nil {
		return nil, rpcError(err)
	}
	out := protocol.TriggerListResult{Triggers: make([]protocol.Trigger, 0, len(list)), Unavailable: s.noTriggers()}
	for _, g := range list {
		out.Triggers = append(out.Triggers, s.triggerWire(g))
	}
	return out, nil
}

func (s *Server) triggerSave(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	svc, perr := s.templates()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.TriggerSaveParams](params)
	if perr != nil {
		return nil, perr
	}
	workspace, perr := s.templateWorkspace(ctx, p.WorkspaceID)
	if perr != nil {
		return nil, perr
	}
	if p.Template == "" || p.Provider == "" {
		return nil, invalidParams("template and provider are required")
	}
	if why := s.noTriggers(); why != "" {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: protocol.MethodTriggerSave + ": " + why}
	}
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	if perr = s.requireIn(ctx, member, permissions.Launch, workspace, protocol.MethodTriggerSave); perr != nil {
		return nil, perr
	}
	admin, perr := s.scheduleAdmin(ctx, member, workspace)
	if perr != nil {
		return nil, perr
	}
	info, key, err := svc.SaveTrigger(ctx, templates.TriggerSave{
		Workspace: workspace, Template: p.Template, Provider: p.Provider, HourlyLimit: p.HourlyLimit,
		Secret: p.Secret, NewKey: p.NewKey, Member: member, ReplaceAny: admin && p.TakeOver,
	})
	if admin && errors.Is(err, store.ErrTriggerOwner) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: protocol.MethodTriggerSave + ": another member connected this tool to this template; take it over to change it, which stops the key or secret they saved"}
	}
	if err != nil {
		return nil, triggerError(err, protocol.MethodTriggerSave)
	}
	noteChange(ctx)
	return protocol.TriggerSaveResult{Trigger: s.triggerWire(info), Key: key}, nil
}

func (s *Server) triggerDelete(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	svc, perr := s.templates()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.TriggerDeleteParams](params)
	if perr != nil {
		return nil, perr
	}
	workspace, perr := s.templateWorkspace(ctx, p.WorkspaceID)
	if perr != nil {
		return nil, perr
	}
	if p.ID == "" {
		return nil, invalidParams("id is required")
	}
	// As in scheduleDelete: an owner change cannot land between this check
	// and the delete that trusts it.
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	admin, perr := s.scheduleAdmin(ctx, member, workspace)
	if perr != nil {
		return nil, perr
	}
	owner := member
	if admin {
		owner = ""
	}
	if err := svc.DeleteTrigger(ctx, workspace, p.ID, owner); err != nil {
		return nil, triggerError(err, protocol.MethodTriggerDelete)
	}
	noteChange(ctx)
	return struct{}{}, nil
}

func (s *Server) triggerRequests(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	svc, perr := s.templates()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.TriggerRequestsParams](params)
	if perr != nil {
		return nil, perr
	}
	workspace, perr := s.templateWorkspace(ctx, p.WorkspaceID)
	if perr != nil {
		return nil, perr
	}
	if p.Template == "" {
		return nil, invalidParams("template is required")
	}
	triggers, err := svc.Triggers(ctx, workspace)
	if err != nil {
		return nil, rpcError(err)
	}
	provider := make(map[string]string, len(triggers))
	for _, g := range triggers {
		provider[g.ID] = g.Provider
	}
	list, err := svc.TriggerRequests(ctx, workspace, p.Template, shownRequests)
	if err != nil {
		return nil, rpcError(err)
	}
	out := protocol.TriggerRequestsResult{Requests: make([]protocol.TriggerRequest, 0, len(list))}
	for _, r := range list {
		wire := protocol.TriggerRequest{
			ID: r.ID, Provider: provider[r.TriggerID], Title: r.Title, Link: r.Link, State: string(r.State), Error: r.Error,
			Seen: r.Seen, Resolved: r.Resolved,
			FirstAt: r.CreatedAt.UTC().Format(time.RFC3339), LastAt: r.LastAt.UTC().Format(time.RFC3339),
		}
		if r.State == store.TriggerLaunched {
			run, err := s.cfg.Store.GetRun(ctx, r.RunID)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return nil, rpcError(err)
			}
			if err == nil {
				snap := s.runSnapshot(ctx, member, run)
				wire.Run = &snap
			}
		}
		out.Requests = append(out.Requests, wire)
	}
	return out, nil
}

func triggerError(err error, method string) *protocol.Error {
	if errors.Is(err, store.ErrTriggerOwner) {
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": only the trigger's creator or the workspace's admin may change or delete it"}
	}
	return templateError(err)
}

func (s *Server) triggerWire(g *templates.TriggerInfo) protocol.Trigger {
	out := protocol.Trigger{
		ID: g.ID, WorkspaceID: string(g.WorkspaceID), Template: g.Template, Provider: g.Provider, MemberID: string(g.MemberID),
		HourlyLimit: g.HourlyLimit, Signs: g.Signs, NeedsSecret: g.Signs && !g.HasKey, CreatedAt: g.CreatedAt.UTC().Format(time.RFC3339),
	}
	if base := s.ConnectorURL(); base != "" {
		out.URL = base + triggerPath + g.ID
	}
	if g.LastRequestAt != nil {
		out.LastRequestAt = g.LastRequestAt.UTC().Format(time.RFC3339)
	}
	return out
}
