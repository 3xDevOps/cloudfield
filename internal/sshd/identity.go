package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func init() {
	registerMethod(protocol.MethodMemberDeviceList, (*Server).memberDeviceList)
	registerMethod(protocol.MethodMemberDeviceRevoke, (*Server).memberDeviceRevoke)
	registerMethod(protocol.MethodMemberInvitationCreate, (*Server).memberInvitationCreate)
	registerMethod(protocol.MethodMemberInvitationList, (*Server).memberInvitationList)
	registerMethod(protocol.MethodMemberInvitationRevoke, (*Server).memberInvitationRevoke)
	registerMethod(protocol.MethodMemberIdentityLink, (*Server).memberIdentityLink)
	registerMethod(protocol.MethodMemberIdentityList, (*Server).memberIdentityList)
	registerMethod(protocol.MethodMemberIdentityRemove, (*Server).memberIdentityRemove)
}

func (s *Server) rpcIdentityStore() (store.IdentityStore, *protocol.Error) {
	ids, err := s.identityStore()
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: err.Error()}
	}
	return ids, nil
}

// actingOn allows acting on owner's member: approving the member, revoking
// a device no person approved, or reading what it signs in with. Its own
// member and super admins may, and an admin may for a member below admin.
// A member the caller does not see reads as one that does not exist.
func (s *Server) actingOn(ctx context.Context, caller, owner domain.MemberID, method string) *protocol.Error {
	m, err := s.cfg.Store.GetMember(ctx, caller)
	if err != nil {
		return rpcError(err)
	}
	if caller == owner || m.Role == domain.RoleSuperAdmin {
		return nil
	}
	target, err := s.visibleMember(ctx, caller, owner)
	if err != nil {
		return rpcError(err)
	}
	if m.Role == domain.RoleAdmin && !target.Role.Admin() {
		return nil
	}
	return &protocol.Error{Code: protocol.CodeDenied,
		Message: method + ": only its own member, a super admin, or an admin for a member below admin may do this"}
}

// editing allows a change to owner's member, its devices, sign-ins or
// connectors only to that member and super admins. A member the caller
// does not see reads as one that does not exist.
func (s *Server) editing(ctx context.Context, caller, owner domain.MemberID, method string) *protocol.Error {
	if caller == owner || s.superAdmin(ctx, caller) {
		return nil
	}
	if _, err := s.visibleMember(ctx, caller, owner); err != nil {
		return rpcError(err)
	}
	return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": only the member themself or a super admin may do this"}
}

func deviceToWire(d *domain.Device) protocol.Device {
	out := protocol.Device{
		ID: string(d.ID), MemberID: string(d.Member), Label: d.Label,
		Status: string(d.Status), Fingerprint: fingerprintOf(d.Credential),
		Provider: d.Provider, Account: cmp.Or(d.Login, d.Email, d.Subject),
		ApprovedBy: string(d.ApprovedBy), CreatedAt: d.CreatedAt.UTC().Format(time.RFC3339),
	}
	if d.LastSeenAt != nil {
		out.LastSeenAt = d.LastSeenAt.UTC().Format(time.RFC3339)
	}
	return out
}

func invitationToWire(inv *domain.Invitation) protocol.Invitation {
	out := protocol.Invitation{
		ID: string(inv.ID), Provider: inv.Provider, Login: inv.Login, Email: inv.Email,
		Role: string(inv.Role), MemberID: string(inv.Member), CreatedBy: string(inv.CreatedBy),
		CreatedAt: inv.CreatedAt.UTC().Format(time.RFC3339),
		ExpiresAt: inv.ExpiresAt.UTC().Format(time.RFC3339),
	}
	for _, w := range inv.Workspaces {
		out.WorkspaceIDs = append(out.WorkspaceIDs, string(w))
	}
	return out
}

func (s *Server) memberDeviceList(ctx context.Context, member domain.MemberID, _ json.RawMessage) (any, *protocol.Error) {
	ids, perr := s.rpcIdentityStore()
	if perr != nil {
		return nil, perr
	}
	caller, err := s.cfg.Store.GetMember(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	sees, err := s.visibleMembers(ctx, permissions.ActorOf(caller))
	if err != nil {
		return nil, rpcError(err)
	}
	devs, err := ids.ListDevices(ctx, "")
	if err != nil {
		return nil, rpcError(err)
	}
	out := make([]protocol.Device, 0, len(devs))
	for _, d := range devs {
		if caller.Role != domain.RoleSuperAdmin && d.Member != member {
			if caller.Role != domain.RoleAdmin || !sees(d.Member) {
				continue
			}
			m, err := s.cfg.Store.GetMember(ctx, d.Member)
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, rpcError(err)
			}
			if m.Role.Admin() {
				continue
			}
		}
		out = append(out, deviceToWire(d))
	}
	return protocol.MemberDeviceListResult{Devices: out}, nil
}

// MemberLister lists members; store.Store is one.
type MemberLister interface {
	ListMembers(ctx context.Context) ([]*domain.Member, error)
}

func (s *Server) memberDeviceRevoke(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	ids, perr := s.rpcIdentityStore()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.MemberDeviceRevokeParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.DeviceID == "" {
		return nil, invalidParams("device_id is required")
	}
	dev, err := ids.GetDevice(ctx, domain.DeviceID(p.DeviceID))
	if err != nil {
		return nil, rpcError(err)
	}
	allowed := s.editing(ctx, member, dev.Member, protocol.MethodMemberDeviceRevoke)
	if dev.Status.AwaitsApproval() {
		allowed = s.actingOn(ctx, member, dev.Member, protocol.MethodMemberDeviceRevoke)
	}
	if allowed != nil {
		return nil, allowed
	}
	if dev.Status == domain.DeviceRevoked {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("device %s is already revoked", dev.ID)}
	}
	slackErr := s.endSlackLink(ctx, dev.Member, []domain.DeviceID{dev.ID},
		fmt.Sprintf("the device it was linked from, %s, was revoked", dev.ID), s.callerText(ctx))
	// Only while its status is the one the check above was made on.
	if err = ids.RevokeDevice(ctx, dev.ID, dev.Status); errors.Is(err, store.ErrNotFound) {
		return nil, rpcError(fmt.Errorf("device %s is no longer %s as it was read; nothing was revoked: %w", dev.ID, dev.Status, err))
	}
	if err != nil {
		return nil, rpcError(err)
	}
	noteChange(ctx)
	s.closeConnsAfterReply(ctx, func(id connIdentity) bool { return id.device == dev.ID })
	// The device's computer is a node of the login it bound: unbound, it
	// signs in by that login no more until another device binds it again.
	accounts, err := s.accountsOf(ctx, dev.Member)
	if err != nil {
		return nil, rpcError(err)
	}
	if err = s.unbindAccountLogin(ctx, dev.Member, accounts); err != nil {
		return nil, rpcError(err)
	}
	if dev, err = ids.GetDevice(ctx, dev.ID); err != nil {
		return nil, rpcError(err)
	}
	s.publishDevice(ctx, member, dev.ID, dev.Status)
	slog.Info("sshd: device revoked", "actor", member, "member", dev.Member, "device", dev.ID)
	out := protocol.MemberDeviceResult{Device: deviceToWire(dev)}
	if slackErr != nil {
		out.SlackMessageError = slackErr.Error()
	}
	return out, nil
}

// newInvitation checks the account an invitation names exactly as the edge
// will read it in the directory, with role standing in for a link's
// member's role.
func newInvitation(login, email string, role domain.Role, creator domain.MemberID) (*domain.Invitation, *protocol.Error) {
	inv := &domain.Invitation{
		Provider: edgeproto.ProviderGitHub, Login: strings.TrimSpace(login), Email: strings.TrimSpace(email),
		Role: role, CreatedBy: creator, ExpiresAt: time.Now().UTC().Add(edgeproto.InvitationTTL),
	}
	entry := edgeproto.DirectoryEntry{Kind: edgeproto.EntryInvitation, Provider: inv.Provider,
		Login: inv.Login, Email: inv.Email, Role: string(role), ExpiresAt: inv.ExpiresAt}
	if err := entry.Validate(); err != nil {
		return nil, invalidParams(err.Error() + "; give a GitHub login or the verified primary email of a GitHub account")
	}
	return inv, nil
}

func (s *Server) memberInvitationCreate(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	if perr := s.requireAdmin(ctx, member, protocol.MethodMemberInvitationCreate); perr != nil {
		return nil, perr
	}
	if perr := s.requireEdgeClaimed(protocol.MethodMemberInvitationCreate); perr != nil {
		return nil, perr
	}
	ids, perr := s.rpcIdentityStore()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.MemberInvitationCreateParams](params)
	if perr != nil {
		return nil, perr
	}
	role := domain.Role(p.Role)
	if !role.Valid() {
		return nil, invalidParams(fmt.Sprintf("unknown role %q; want viewer, collaborator, admin, or super_admin", p.Role))
	}
	inv, perr := newInvitation(p.Login, p.Email, role, member)
	if perr != nil {
		return nil, perr
	}
	for _, w := range p.WorkspaceIDs {
		inv.Workspaces = append(inv.Workspaces, domain.WorkspaceID(w))
	}
	return s.createInvitation(ctx, ids, inv, protocol.MethodMemberInvitationCreate)
}

// checkInvitation refuses inv, which adds a member, unless its creator
// may invite with its role into its workspaces: a super admin any role
// into any workspaces, an admin a collaborator or viewer into at least
// one workspace they own and no other.
func (s *Server) checkInvitation(ctx context.Context, inv *domain.Invitation, method string) *protocol.Error {
	creator, err := s.cfg.Store.GetMember(ctx, inv.CreatedBy)
	if err != nil {
		return rpcError(err)
	}
	switch {
	case creator.Role == domain.RoleSuperAdmin:
	case creator.Role != domain.RoleAdmin:
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + " requires the admin role"}
	case inv.Role.Admin():
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
			"%s: an admin invites collaborators and viewers, not %s; a super admin invites admins", method, inv.Role)}
	}
	return s.inviteWorkspaces(ctx, inv.CreatedBy, inv.Workspaces, method)
}

// memberIdentityLink names an edge account to bind to the caller's own
// member, or for a super admin to another member, so a member that signed
// in by SSH key keeps its sessions once it signs in with GitHub. Naming it
// proves nothing: the account is bound only when the join link, which only
// the caller gets, is opened while signed in with that account. A new link
// replaces the member's open one, so no member fills the edge directory.
func (s *Server) memberIdentityLink(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	if perr := refuseEdgeSignIn(ctx, protocol.MethodMemberIdentityLink); perr != nil {
		return nil, perr
	}
	if perr := s.requireEdgeClaimed(protocol.MethodMemberIdentityLink); perr != nil {
		return nil, perr
	}
	ids, perr := s.rpcIdentityStore()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.MemberIdentityLinkParams](params)
	if perr != nil {
		return nil, perr
	}
	inv, perr := newInvitation(p.Login, p.Email, domain.RoleAdmin, member)
	if perr != nil {
		return nil, perr
	}
	inv.Role, inv.Member = "", member
	if p.MemberID != "" {
		inv.Member = domain.MemberID(p.MemberID)
	}
	out, perr := s.createInvitation(ctx, ids, inv, protocol.MethodMemberIdentityLink)
	if perr == nil {
		noteChange(ctx)
	}
	return out, perr
}

func (s *Server) memberIdentityList(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	ids, perr := s.rpcIdentityStore()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.MemberIdentityListParams](params)
	if perr != nil {
		return nil, perr
	}
	target := domain.MemberID(p.MemberID)
	if target == "" {
		return nil, invalidParams("member_id is required")
	}
	m, err := s.visibleMember(ctx, member, target)
	if err != nil {
		return nil, rpcError(err)
	}
	if perr := s.actingOn(ctx, member, target, protocol.MethodMemberIdentityList); perr != nil {
		return nil, perr
	}
	all, err := ids.ListIdentities(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	out := protocol.MemberIdentityListResult{TailnetLogin: m.TailnetLogin, Identities: []protocol.Identity{}, Devices: []protocol.Device{}}
	for _, id := range all {
		if id.Member == target {
			out.Identities = append(out.Identities, protocol.Identity{Provider: id.Provider, Subject: id.Subject,
				Login: id.Login, Email: id.Email, CreatedAt: id.CreatedAt.UTC().Format(time.RFC3339)})
		}
	}
	devs, err := ids.ListDevices(ctx, target)
	if err != nil {
		return nil, rpcError(err)
	}
	for _, d := range devs {
		out.Devices = append(out.Devices, deviceToWire(d))
	}
	return out, nil
}

// memberIdentityRemove unbinds one edge identity from a member: the remedy
// when an account was linked while someone else held it. The devices that
// signed in with it are revoked, not deleted, so their keys stay refused
// if the account is linked again, and their connections close. The
// connectors its sign-in authorized are deleted, and a tailnet login the
// account bound is unbound. The member, its role and its other
// credentials stay.
func (s *Server) memberIdentityRemove(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodMemberIdentityRemove
	ids, perr := s.rpcIdentityStore()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.MemberIdentityRemoveParams](params)
	if perr != nil {
		return nil, perr
	}
	target := domain.MemberID(p.MemberID)
	if target == "" || p.Provider == "" || p.Subject == "" {
		return nil, invalidParams("member_id, provider and subject are required")
	}
	if _, err := s.visibleMember(ctx, member, target); err != nil {
		return nil, rpcError(err)
	}
	if perr := s.editing(ctx, member, target, method); perr != nil {
		return nil, perr
	}
	if p.Provider == protocol.ProviderTailnet {
		return s.removeTailnetLogin(ctx, ids, member, target, p.Subject)
	}
	devs, err := ids.ListDevices(ctx, target)
	if err != nil {
		return nil, rpcError(err)
	}
	signedIn := []domain.DeviceID{}
	for _, d := range devs {
		if d.Provider == p.Provider && d.Subject == p.Subject {
			signedIn = append(signedIn, d.ID)
		}
	}
	accounts, err := s.accountsOf(ctx, target)
	if err != nil {
		return nil, rpcError(err)
	}
	unlinked := slices.DeleteFunc(accounts, func(a *domain.Identity) bool { return a.Provider != p.Provider || a.Subject != p.Subject })
	slackErr := s.endSlackLink(ctx, target, signedIn,
		fmt.Sprintf("the %s account it was linked through was removed from your member", p.Provider), s.callerText(ctx))
	revoked, err := ids.UnlinkIdentity(ctx, target, p.Provider, p.Subject)
	if err != nil {
		return nil, rpcError(err)
	}
	noteChange(ctx)
	s.closeConnsAfterReply(ctx, func(id connIdentity) bool { return slices.Contains(revoked, id.device) })
	if err = s.unbindAccountLogin(ctx, target, unlinked); err != nil {
		return nil, rpcError(err)
	}
	s.notifyDirectory()
	out := protocol.MemberIdentityRemoveResult{Revoked: []protocol.Device{}}
	if slackErr != nil {
		out.SlackMessageError = slackErr.Error()
	}
	for _, id := range revoked {
		dev, err := ids.GetDevice(ctx, id)
		if err != nil {
			return nil, rpcError(err)
		}
		s.publishDevice(ctx, member, dev.ID, dev.Status)
		out.Revoked = append(out.Revoked, deviceToWire(dev))
	}
	slog.Info("sshd: edge identity removed", "actor", member, "member", target,
		"provider", p.Provider, "subject", p.Subject, "revoked_devices", len(revoked))
	return out, nil
}

// removeTailnetLogin unbinds target's tailnet login and closes the
// connections it signed in. A member's own call refuses while that login
// is their only sign-in, which would lock them out; a super admin's does
// not.
func (s *Server) removeTailnetLogin(ctx context.Context, ids store.IdentityStore, actor, target domain.MemberID, login string) (any, *protocol.Error) {
	const method = protocol.MethodMemberIdentityRemove
	all, err := ids.ListIdentities(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	if actor == target && !slices.ContainsFunc(all, func(id *domain.Identity) bool { return id.Member == target }) {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
			"%s: the tailnet login %s is member %s's only sign-in; link a GitHub account first: cloudfield member link --github <login>", method, login, target)}
	}
	if err = s.cfg.Store.SetMemberTailnetLogin(ctx, target, login, ""); err != nil {
		return nil, rpcError(err)
	}
	noteChange(ctx)
	s.closeConnsAfterReply(ctx, signedInByLogin(target))
	slog.Info("sshd: tailnet login removed", "actor", actor, "member", target, "login", login)
	return protocol.MemberIdentityRemoveResult{Revoked: []protocol.Device{}}, nil
}

// createInvitation stores inv while its creator may invite with its role
// into its workspaces (checkInvitation), or for a link, while its creator
// is approved and is the member it links to or a super admin; a link
// replaces that member's open one. member.role revokes a demoted admin's
// invitations under registerMu, so checking under it too keeps any
// invitation from outliving its creator's role.
// An invitation the edge directory has no room for is refused here: once
// the directory is over the edge's limit, it stops being pushed at all.
// The join secret is returned once, in the link, and only its hash is
// kept.
func (s *Server) createInvitation(ctx context.Context, ids store.IdentityStore, inv *domain.Invitation, method string) (any, *protocol.Error) {
	edge := s.currentEdgeOwner()
	if edge == nil {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: method + ": this server is not enrolled with an edge (edge-url is empty)"}
	}
	secret := edgeproto.NewJoinSecret()
	inv.SecretHash = edgeproto.HashToken(secret)
	s.registerMu.Lock()
	defer s.registerMu.Unlock()
	if inv.Member == "" {
		if perr := s.checkInvitation(ctx, inv, method); perr != nil {
			return nil, perr
		}
	} else if perr := s.checkLink(ctx, inv, method); perr != nil {
		return nil, perr
	}
	if err := DirectoryRoom(ctx, ids, s.cfg.Store, inv.Member); err != nil {
		if errors.Is(err, errDirectoryFull) {
			return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: method + ": " + err.Error()}
		}
		return nil, rpcError(err)
	}
	if err := ids.CreateInvitation(ctx, inv); err != nil {
		return nil, rpcError(err)
	}
	s.notifyDirectory()
	slog.Info("sshd: invitation created", "actor", inv.CreatedBy, "invitation", inv.ID,
		"provider", inv.Provider, "login", inv.Login, "email", inv.Email, "role", inv.Role, "link", inv.Member)
	serverID := edgeproto.ServerID(s.hostKey.PublicKey())
	return protocol.MemberInvitationResult{Invitation: invitationToWire(inv), ServerID: serverID,
		Link: edgeproto.JoinLink(edge.Origin(), serverID, string(inv.ID), secret)}, nil
}

// checkLink refuses a link unless its creator is approved and links its
// own member, or is a super admin linking another member: one a tailnet
// login left pending is admitted when its account signs in through it.
func (s *Server) checkLink(ctx context.Context, inv *domain.Invitation, method string) *protocol.Error {
	creator, err := s.memberFor(ctx, inv.CreatedBy)
	if err != nil || creator.Pending {
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": a link's creator must be an approved member"}
	}
	if inv.Member == inv.CreatedBy {
		return nil
	}
	if creator.Role != domain.RoleSuperAdmin {
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": only a super admin links an account to another member"}
	}
	if _, err := s.cfg.Store.GetMember(ctx, inv.Member); err != nil {
		return rpcError(err)
	}
	return nil
}

func (s *Server) memberInvitationList(ctx context.Context, member domain.MemberID, _ json.RawMessage) (any, *protocol.Error) {
	ids, perr := s.rpcIdentityStore()
	if perr != nil {
		return nil, perr
	}
	caller, err := s.cfg.Store.GetMember(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	invs, err := ids.ListInvitations(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	out := make([]protocol.Invitation, 0, len(invs))
	for _, inv := range invs {
		if caller.Role == domain.RoleSuperAdmin || inv.CreatedBy == member {
			out = append(out, invitationToWire(inv))
		}
	}
	return protocol.MemberInvitationListResult{Invitations: out}, nil
}

func (s *Server) memberInvitationRevoke(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	ids, perr := s.rpcIdentityStore()
	if perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.MemberInvitationRevokeParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.InvitationID == "" {
		return nil, invalidParams("invitation_id is required")
	}
	inv, err := ids.GetInvitation(ctx, domain.InvitationID(p.InvitationID))
	if err != nil {
		return nil, rpcError(err)
	}
	if inv.CreatedBy != member && !s.superAdmin(ctx, member) {
		return nil, rpcError(store.ErrNotFound)
	}
	if err := ids.DeleteInvitation(ctx, inv.ID); err != nil {
		return nil, rpcError(err)
	}
	s.notifyDirectory()
	slog.Info("sshd: invitation revoked", "actor", member, "invitation", inv.ID)
	return struct{}{}, nil
}
