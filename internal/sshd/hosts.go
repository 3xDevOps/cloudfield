package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerMethod(protocol.MethodHostList, (*Server).hostList)
	registerMethod(protocol.MethodHostSet, (*Server).hostSet)
	registerMethod(protocol.MethodHostRemove, (*Server).hostRemove)
	registerMethod(protocol.MethodHostWorkspaceSet, (*Server).hostWorkspaceSet)
	registerMethod(protocol.MethodHostMemberSet, (*Server).hostMemberSet)
	registerMethod(protocol.MethodHostJoinCode, (*Server).hostJoinCode)
}

// HostLinkState is what the server holds in memory of one host's link.
type HostLinkState struct {
	// Link is one of protocol.HostLinkConnected, HostLinkUnreachable and
	// HostLinkNever; Since is zero for never.
	Link               string
	Since              time.Time
	RoundTrip          time.Duration
	NeedsUpdate        bool
	SecondConnectionAt time.Time
	// Report is nil when there is none or it is older than the grace
	// period.
	Report   *protocol.HostReport
	ReportAt time.Time
	// Refusal is why the server last refused a connection made with the
	// host's key, until the next accepted hello.
	Refusal   string
	RefusalAt time.Time
}

// hostLinks is what the host methods need from the hosts' links.
type hostLinks interface {
	State(id domain.HostID) HostLinkState
	// Close closes every connection of the host; a host with none is a
	// no-op.
	Close(id domain.HostID)
}

func (s *Server) links() hostLinks { return s.hosts }

func (s *Server) hostList(ctx context.Context, member domain.MemberID, _ json.RawMessage) (any, *protocol.Error) {
	hosts, err := s.cfg.Store.ListHosts(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	result := protocol.HostListResult{Hosts: []protocol.Host{}}
	if len(hosts) == 0 {
		return result, nil
	}
	view, perr := s.hostView(ctx, member)
	if perr != nil {
		return nil, perr
	}
	result.ServerName, result.MachinesOff = "Main machine", s.cfg.HostFleetOff
	for _, h := range hosts {
		result.Hosts = append(result.Hosts, s.hostWire(ctx, view, h))
	}
	return result, nil
}

// hostView is what shapes the hosts for one caller.
type hostView struct {
	superAdmin bool
	home       []domain.HostID
	workspaces map[domain.HostID][]domain.WorkspaceID
	sessions   map[domain.HostID]int
}

func (s *Server) hostView(ctx context.Context, member domain.MemberID) (hostView, *protocol.Error) {
	v := hostView{superAdmin: s.superAdmin(ctx, member)}
	var err error
	if v.home, err = s.cfg.Store.MemberHosts(ctx, member); err != nil {
		return v, rpcError(err)
	}
	if v.sessions, err = s.cfg.Store.HostSessions(ctx); err != nil {
		return v, rpcError(err)
	}
	if v.superAdmin {
		if v.workspaces, err = s.cfg.Store.HostWorkspaces(ctx); err != nil {
			return v, rpcError(err)
		}
	}
	return v, nil
}

// hostWire is h as v's caller sees it now.
func (s *Server) hostWire(ctx context.Context, v hostView, h *domain.Host) protocol.Host {
	out := v.wire(h, s.links().State(h.ID))
	if out.Link == protocol.HostLinkConnected && s.cfg.MachineReached != nil {
		out.SessionLinkDown = !s.cfg.MachineReached(ctx, h.ID)
	}
	if s.cfg.MachineTakesNone != nil {
		out.TakesNone = s.cfg.MachineTakesNone(ctx, h.ID)
	}
	if s.cfg.MachineEnvironments != nil {
		out.EnvironmentsCopied, out.Environments = s.cfg.MachineEnvironments(h.ID)
	}
	return out
}

func (v hostView) wire(h *domain.Host, link HostLinkState) protocol.Host {
	out := protocol.Host{
		ID: string(h.ID), Name: h.Name, Fingerprint: fingerprintOf(h.PublicKey), Mode: string(h.Mode),
		Sessions: v.sessions[h.ID], SessionCap: h.SessionCap, Release: h.Release, Protocol: h.Protocol,
		Link: link.Link, LinkSince: timePtr(link.Since), RoundTripMillis: float64(link.RoundTrip) / float64(time.Millisecond),
		NeedsUpdate: link.NeedsUpdate, SecondConnectionAt: timePtr(link.SecondConnectionAt),
		Refusal: link.Refusal, RefusalAt: timePtr(link.RefusalAt),
		JoinedAt: h.JoinedAt, HomeAllowed: slices.Contains(v.home, h.ID),
	}
	if link.Report != nil {
		report := *link.Report
		// As server.capacity's errors, it can name a path of the host.
		if report.VMHostError != "" && !v.superAdmin {
			report.VMHostError = "this machine cannot run session VMs; a super admin sees why"
		}
		out.Report, out.ReportAt = &report, timePtr(link.ReportAt)
	}
	if v.superAdmin {
		for _, ws := range v.workspaces[h.ID] {
			out.Workspaces = append(out.Workspaces, string(ws))
		}
	}
	return out
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// hostAsIs is host id as host.list shows it to member, the result of each
// change.
func (s *Server) hostAsIs(ctx context.Context, member domain.MemberID, id domain.HostID) (any, *protocol.Error) {
	h, err := s.cfg.Store.GetHost(ctx, id)
	if err != nil {
		return nil, rpcError(err)
	}
	view, perr := s.hostView(ctx, member)
	if perr != nil {
		return nil, perr
	}
	return s.hostWire(ctx, view, h), nil
}

// hostChange refuses method to the assistant and to a connector authorized
// by signing in at the edge, and, when superAdmin, to anyone but a super
// admin.
func (s *Server) hostChange(ctx context.Context, member domain.MemberID, method, hostID string, superAdmin bool) *protocol.Error {
	if perr := s.mayChangeHosts(ctx, member, method, superAdmin); perr != nil {
		return perr
	}
	if hostID == "" {
		return invalidParams(method + ": host_id is required")
	}
	return nil
}

func (s *Server) mayChangeHosts(ctx context.Context, member domain.MemberID, method string, superAdmin bool) *protocol.Error {
	if fromAssistant(ctx) {
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": the assistant cannot change a host; a person does"}
	}
	if superAdmin {
		if perr := s.requireSuperAdmin(ctx, member, method); perr != nil {
			return perr
		}
	}
	return refuseEdgeSignIn(ctx, method)
}

// hostJoinCode makes the one join code. The code is in the answer only:
// the store keeps its hash, and the audit entry names neither.
func (s *Server) hostJoinCode(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.HostJoinCodeParams](raw)
	if perr != nil {
		return nil, perr
	}
	if perr = s.mayChangeHosts(ctx, member, protocol.MethodHostJoinCode, true); perr != nil {
		return nil, perr
	}
	address := p.Address
	if address == "" {
		listen := s.cfg.Addr
		if addr := s.Addr(); addr != nil {
			listen = addr.String()
		}
		var err error
		if address, err = hostproto.DefaultJoinAddress(listen); err != nil {
			return nil, rpcError(err)
		}
	}
	if err := hostproto.CheckJoinAddress(address); err != nil {
		return nil, invalidParams("host.join_code: " + err.Error())
	}
	code, err := hostproto.NewJoinCode(edgeproto.ServerID(s.hostKey.PublicKey()))
	if err != nil {
		return nil, rpcError(err)
	}
	normalized, _, err := hostproto.ParseJoinCode(code)
	if err != nil {
		return nil, rpcError(err)
	}
	expires := time.Now().Add(hostproto.JoinCodeTTL)
	if err := s.cfg.Store.SetHostJoinCode(ctx, hostproto.HashJoinCode(normalized), expires, hostproto.JoinCodeAttempts, member); err != nil {
		return nil, rpcError(err)
	}
	noteChange(ctx)
	return protocol.HostJoinCodeResult{Code: normalized, Address: address, ExpiresAt: expires, MachinesOff: s.cfg.HostFleetOff}, nil
}

func (s *Server) hostSet(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.HostSetParams](raw)
	if perr != nil {
		return nil, perr
	}
	if perr := s.hostChange(ctx, member, protocol.MethodHostSet, p.HostID, true); perr != nil {
		return nil, perr
	}
	var change domain.HostChange
	switch {
	case p.Name != nil && *p.Name == "":
		return nil, invalidParams("host.set: name cannot be empty")
	case p.Mode != nil && *p.Mode != string(domain.HostNamed) && *p.Mode != string(domain.HostOn) && *p.Mode != string(domain.HostOff):
		return nil, invalidParams("host.set: mode must be named, on or off, not " + *p.Mode)
	case p.SessionCap != nil && *p.SessionCap < 0:
		return nil, invalidParams("host.set: session_cap cannot be below 0")
	}
	change.Name, change.SessionCap = p.Name, p.SessionCap
	if p.Mode != nil {
		mode := domain.HostMode(*p.Mode)
		change.Mode = &mode
	}
	if _, err := s.cfg.Store.UpdateHost(ctx, domain.HostID(p.HostID), change, member, time.Now()); err != nil {
		if errors.Is(err, store.ErrHostName) || errors.Is(err, store.ErrHostNameTaken) || errors.Is(err, store.ErrHostNameReserved) {
			return nil, invalidParams("host.set: " + err.Error())
		}
		return nil, rpcError(err)
	}
	noteChange(ctx)
	return s.hostAsIs(ctx, member, domain.HostID(p.HostID))
}

func (s *Server) hostRemove(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.HostRemoveParams](raw)
	if perr != nil {
		return nil, perr
	}
	if perr := s.hostChange(ctx, member, protocol.MethodHostRemove, p.HostID, true); perr != nil {
		return nil, perr
	}
	var err error
	if s.cfg.MachineGone != nil {
		err = s.cfg.MachineGone(ctx, member, p)
	} else {
		err = s.cfg.Store.RemoveIdleHost(ctx, domain.HostID(p.HostID), member, time.Now())
		if errors.As(err, new(*store.HostBusyError)) {
			return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: "This machine still has sessions. Turn joined machines back on before removing it."}
		}
	}
	if err != nil {
		return nil, rpcError(err)
	}
	noteChange(ctx)
	s.links().Close(domain.HostID(p.HostID))
	return struct{}{}, nil
}

func (s *Server) hostWorkspaceSet(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.HostWorkspaceSetParams](raw)
	if perr != nil {
		return nil, perr
	}
	if perr := s.hostChange(ctx, member, protocol.MethodHostWorkspaceSet, p.HostID, true); perr != nil {
		return nil, perr
	}
	if p.WorkspaceID == "" {
		return nil, invalidParams("host.workspace.set: workspace_id is required")
	}
	if perr := requireAllowed(protocol.MethodHostWorkspaceSet, raw); perr != nil {
		return nil, perr
	}
	ws := domain.WorkspaceID(p.WorkspaceID)
	if err := s.cfg.Store.SetHostWorkspace(ctx, domain.HostID(p.HostID), ws, p.Allowed, member, time.Now()); err != nil {
		return nil, rpcError(err)
	}
	noteChange(ctx)
	noteWorkspace(ctx, ws)
	return s.hostAsIs(ctx, member, domain.HostID(p.HostID))
}

// hostMemberSet acts on the caller's own home only: the params name no
// member, so nobody, a super admin included, sets another member's.
func (s *Server) hostMemberSet(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.HostMemberSetParams](raw)
	if perr != nil {
		return nil, perr
	}
	if perr := s.hostChange(ctx, member, protocol.MethodHostMemberSet, p.HostID, false); perr != nil {
		return nil, perr
	}
	if perr := requireAllowed(protocol.MethodHostMemberSet, raw); perr != nil {
		return nil, perr
	}
	if err := s.cfg.Store.SetHostMember(ctx, domain.HostID(p.HostID), member, p.Allowed, time.Now()); err != nil {
		return nil, rpcError(err)
	}
	noteChange(ctx)
	return s.hostAsIs(ctx, member, domain.HostID(p.HostID))
}

// requireAllowed refuses params with no allowed, which would otherwise
// read as a withdrawal.
func requireAllowed(method string, raw json.RawMessage) *protocol.Error {
	var p struct {
		Allowed *bool `json:"allowed"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.Allowed == nil {
		return invalidParams(method + ": allowed is required, true or false")
	}
	return nil
}
