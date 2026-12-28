package sshd

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"net/netip"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/connection"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type dashboardKey struct{}
type connectionDashboard struct {
	member         domain.MemberID
	remote, origin string
}

type connectionTab struct {
	person  connection.Person
	expires time.Time
}

func WithConnectionDashboard(ctx context.Context, member domain.MemberID, remote, origin string) context.Context {
	return context.WithValue(ctx, dashboardKey{}, connectionDashboard{member, remote, origin})
}

func (s *Server) connectionDashboardOrigin() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.TrimSuffix(s.tailnetDashboardURL, "/")
}

func (s *Server) dashboardPerson(ctx context.Context, member domain.MemberID) (connection.Person, bool) {
	web, ok := ctx.Value(dashboardKey{}).(connectionDashboard)
	addr, err := netip.ParseAddrPort(web.remote)
	if !ok ||
		web.member != member ||
		err != nil ||
		!strings.HasPrefix(web.origin, "https://") ||
		web.origin != s.connectionDashboardOrigin() ||
		s.WebIdentity() != nil {
		return connection.Person{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, authTimeout)
	defer cancel()
	id, err := s.tailnetIdentity(ctx, web.remote)
	if err != nil {
		return connection.Person{}, false
	}
	m, err := s.tailnetMember(ctx, id)
	if err != nil || m.ID != member || m.Pending {
		return connection.Person{}, false
	}
	return connection.Person{Member: member, Peer: addr.Addr().Unmap().String(), Node: id.NodeID, Login: id.Login, Origin: web.origin}, true
}

func (s *Server) connectionPerson(ctx context.Context, member domain.MemberID, tab string, catalog bool) (connection.Person, *protocol.Error) {
	denied := &protocol.Error{Code: protocol.CodeDenied, Message: "Open Settings on your signed-in device."}
	if !signInsInPerson(ctx) || s.cfg.ConnectionSignIn == nil || s.checkMember(ctx, member) != nil {
		return connection.Person{}, denied
	}
	if id, ok := ctx.Value(connIdentityKey{}).(connIdentity); ok {
		if id.member != member || id.device == "" || id.connectorClient != "" || id.edgeSignIn || tab != "" {
			return connection.Person{}, denied
		}
		ids, err := s.identityStore()
		if err != nil {
			return connection.Person{}, denied
		}
		dev, err := ids.GetDevice(ctx, id.device)
		if err != nil ||
			dev.Member != member ||
			dev.Status != domain.DeviceApproved && dev.Status != domain.DeviceRegistered ||
			id.direct && leaseRunOut(dev) {
			return connection.Person{}, denied
		}
		return connection.Person{Member: member, Device: id.device}, nil
	}
	p, ok := s.dashboardPerson(ctx, member)
	if !ok {
		return connection.Person{}, denied
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if catalog && tab == "" {
		maps.DeleteFunc(s.connectionTabs, func(_ string, t connectionTab) bool { return !now.Before(t.expires) })
		const maxMemberTabs = 32
		count, oldest := 0, ""
		for key, lease := range s.connectionTabs {
			if lease.person.Member != member {
				continue
			}
			count++
			if oldest == "" || lease.expires.Before(s.connectionTabs[oldest].expires) {
				oldest = key
			}
		}
		if count >= maxMemberTabs {
			delete(s.connectionTabs, oldest)
		}
		if s.connectionTabs == nil {
			s.connectionTabs = map[string]connectionTab{}
		}
		var key [32]byte
		_, _ = rand.Read(key[:])
		tab = base64.RawURLEncoding.EncodeToString(key[:])
		s.connectionTabs[tab] = connectionTab{person: p, expires: now.Add(time.Hour)}
	}
	lease, ok := s.connectionTabs[tab]
	if !ok || lease.person != p || !now.Before(lease.expires) {
		return connection.Person{}, denied
	}
	p.Tab = tab
	return p, nil
}

func (s *Server) ConnectionSignInEnabled() bool {
	return s.cfg.ConnectionSignIn != nil && s.cfg.ConnectionAccess != nil
}

func (s *Server) ConnectionReturn(ctx context.Context, member domain.MemberID, result protocol.ConnectionReturn) bool {
	if !s.ConnectionSignInEnabled() || !s.cfg.ConnectionAccess(ctx, member) {
		return false
	}
	person, ok := s.dashboardPerson(ctx, member)
	return ok && s.cfg.ConnectionSignIn.Return(person, result)
}

func (s *Server) removeConnectionSignIns(ctx context.Context, member domain.MemberID) error {
	s.mu.Lock()
	maps.DeleteFunc(s.connectionTabs, func(_ string, t connectionTab) bool { return t.person.Member == member })
	s.mu.Unlock()
	if service := s.cfg.ConnectionSignIn; service != nil {
		return service.RemoveMember(context.WithoutCancel(ctx), member)
	}
	return nil
}

func init() {
	for _, method := range []string{
		protocol.MethodConnectionSignInStart, protocol.MethodConnectionSignInFinish, protocol.MethodConnectionSignInToken,
		protocol.MethodConnectionSignInCancel, protocol.MethodConnectionSignOut,
	} {
		registerMethod(method, func(s *Server, ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
			var p protocol.ConnectionSignInParams
			if protocol.DecodeConnectionParams(raw, &p) != nil {
				return nil, invalidParams("Invalid sign-in parameters.")
			}
			person, perr := s.connectionPerson(ctx, member, p.Tab, false)
			if perr != nil {
				return nil, perr
			}
			check := func(ctx context.Context) error {
				current, perr := s.connectionPerson(ctx, member, p.Tab, false)
				if perr != nil || person != current || s.upgradeRequired(ctx) != nil || s.cfg.ConnectionAccess == nil || !s.cfg.ConnectionAccess(ctx, member) {
					return &connection.AuthError{Operation: "sign-in", Code: "access_denied"}
				}
				return nil
			}
			if method != protocol.MethodConnectionSignOut && method != protocol.MethodConnectionSignInCancel {
				if err := check(ctx); err != nil {
					return nil, &protocol.Error{Code: protocol.CodeDenied, Message: err.Error()}
				}
			}
			result, err := s.cfg.ConnectionSignIn.Handle(ctx, person, method, p, check)
			if note, ok := ctx.Value(auditNoteKey{}).(*auditNote); ok {
				note.connectionID = result.AuditTarget
			}
			if err != nil {
				var local *connection.StdioError
				if errors.As(err, &local) {
					return nil, settingsFailure(local)
				}
				msg, action := "Connection sign-in failed.", "View details"
				var auth *connection.AuthError
				if errors.As(err, &auth) {
					msg = auth.Error()
					if auth.NeedsSignIn || auth.Code == "expired" {
						action = "Sign in again"
					}
				}
				data, _ := json.Marshal(map[string]string{"detail": msg, "action": action})
				return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: msg, Data: data}
			}
			return result, nil
		})
	}
}
