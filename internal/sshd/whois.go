package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/hostproto"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// WhoIsIdentity is the tailnet identity behind a connection's remote
// address, as reported by tailscaled.
type WhoIsIdentity struct {
	// Login is the owner's tailnet login name (e.g. "alice@example.com");
	// empty when the node is tagged.
	Login string
	// NodeID is the stable Tailscale node ID, recorded in audit logs.
	NodeID string
	// Tagged marks a tagged node (CI machines, shared boxes): no person
	// stands behind it, so it never maps to a member through WhoIs.
	Tagged bool
	// Shared marks a node another tailnet shared into this one, whose
	// login is not one of this tailnet's people.
	Shared bool
}

// WhoIsResolver resolves a connection's remote address to a tailnet
// identity. Any failure (no tailscaled, daemon down, address not on the
// tailnet) must surface as an error; sshd then falls back to key auth.
type WhoIsResolver interface {
	WhoIs(ctx context.Context, remoteAddr string) (WhoIsIdentity, error)
}

// DefaultTailscaledSocket is where tailscaled's LocalAPI listens on Linux.
const DefaultTailscaledSocket = "/var/run/tailscale/tailscaled.sock"

// LocalWhoIs resolves identities via the local tailscaled's LocalAPI
// WhoIs endpoint over its unix socket - the same mechanism Tailscale SSH
// uses. It is a minimal internal client (one GET, four response fields)
// instead of the tailscale.com/client/local module, whose dependency
// graph is disproportionate to this single call (wave 1 contract §9.8).
type LocalWhoIs struct {
	client *http.Client
}

// NewLocalWhoIs builds a resolver talking to the tailscaled unix socket
// at socketPath (empty = DefaultTailscaledSocket).
func NewLocalWhoIs(socketPath string) *LocalWhoIs {
	if socketPath == "" {
		socketPath = DefaultTailscaledSocket
	}
	return &LocalWhoIs{client: &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", socketPath)
			},
		},
	}}
}

// WhoIs asks tailscaled who owns remoteAddr ("ip:port"). proto=tcp pins
// the lookup to the TCP proxy mapper so a UDP mapping for the same
// address can never collide with an SSH connection.
func (l *LocalWhoIs) WhoIs(ctx context.Context, remoteAddr string) (WhoIsIdentity, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://local-tailscaled.sock/localapi/v0/whois?proto=tcp&addr="+url.QueryEscape(remoteAddr), nil)
	if err != nil {
		return WhoIsIdentity{}, fmt.Errorf("sshd: whois request: %w", err)
	}
	resp, err := l.client.Do(req)
	if err != nil {
		return WhoIsIdentity{}, fmt.Errorf("sshd: whois %s: %w", remoteAddr, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return WhoIsIdentity{}, fmt.Errorf("sshd: whois %s: status %d: %s",
			remoteAddr, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var wr struct {
		Node struct {
			StableID string
			Tags     []string
			Sharer   int64
		}
		UserProfile struct {
			LoginName string
		}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&wr); err != nil {
		return WhoIsIdentity{}, fmt.Errorf("sshd: whois %s: decode: %w", remoteAddr, err)
	}
	id := WhoIsIdentity{NodeID: wr.Node.StableID, Shared: wr.Node.Sharer != 0}
	if len(wr.Node.Tags) > 0 || wr.UserProfile.LoginName == "tagged-devices" {
		id.Tagged = true
	} else {
		id.Login = wr.UserProfile.LoginName
	}
	return id, nil
}

// memberColorsOf collects the attribution colors already assigned, so
// attribution.NextColor can pick the least-used one.
func memberColorsOf(members []*domain.Member) []string {
	colors := make([]string, 0, len(members))
	for _, m := range members {
		colors = append(colors, m.Color)
	}
	return colors
}

// authenticateTailnet is the "none" auth callback used when a WhoIs
// resolver is configured: resolve the remote address to a tailnet login
// and map it to the member it is bound to. WhoIs runs at most once per
// connection ("none" is the first auth attempt every client sends). Every
// failure falls back to the publickey path, a signed-in device's key; the
// banner names GitHub sign-in, and a client shows it only when no key
// signs in either.
func (s *Server) authenticateTailnet(cm ssh.ConnMetadata) (*ssh.Permissions, error) {
	if kind, _ := hostproto.ParseUser(cm.User()); kind != hostproto.UserMember {
		return nil, errors.New("sshd: a host signs in with its key, never by tailnet identity")
	}
	if cm.User() == protocol.DeviceUser {
		return nil, errors.New("sshd: a signed-in device signs in with its key, never by tailnet identity")
	}
	ctx, cancel := context.WithTimeout(s.authCtx(), authTimeout)
	defer cancel()
	id, err := s.tailnetIdentity(ctx, cm.RemoteAddr().String())
	if errors.Is(err, ErrTaggedNode) {
		return nil, &ssh.BannerError{
			Err:     err,
			Message: "tagged tailnet node; sign in with GitHub instead: run `cloudfield login`\n",
		}
	}
	if err != nil {
		slog.Warn("sshd: tailnet whois failed; falling back to key auth", "error", errors.Unwrap(err))
		return nil, &ssh.BannerError{
			Err:     err,
			Message: "tailnet identity unavailable; sign in with GitHub instead: run `cloudfield login`\n",
		}
	}
	m, err := s.tailnetMember(ctx, id)
	var notMember *NotMemberError
	if errors.As(err, &notMember) {
		return nil, &ssh.BannerError{Err: err, Message: notMember.Message(clientCommand(cm)) + "\n"}
	}
	if err != nil {
		return nil, err
	}
	slog.Debug("sshd: tailnet auth",
		"member", m.ID, "login", id.Login, "node", id.NodeID,
		"user", cm.User(), "method", "tailnet", "pending", m.Pending)
	return &ssh.Permissions{Extensions: map[string]string{memberIDExtension: string(m.ID)}}, nil
}

// ErrTaggedNode is a tailnet connection from a tagged node: no person
// stands behind it, so it never maps to a member through WhoIs.
var ErrTaggedNode = errors.New("sshd: tagged tailnet node")

// NotMemberError is a tailnet login no member holds. A tailnet login
// alone admits nobody: people join by a GitHub invitation.
type NotMemberError struct{ Login string }

func (e *NotMemberError) Error() string { return e.Message("cloudfield") }

// Message names the way in with cli, the command the person runs.
func (e *NotMemberError) Message(cli string) string {
	return "the tailnet login " + e.Login + " is not a member of this server, and a tailnet login alone admits nobody: sign in with GitHub, " +
		joinSteps(cli)
}

// tailnetIdentity resolves remoteAddr through WhoIs and refuses tagged
// nodes. A resolver failure comes back wrapped, so callers can tell it
// from the tagged-node refusal.
func (s *Server) tailnetIdentity(ctx context.Context, remoteAddr string) (WhoIsIdentity, error) {
	id, err := s.cfg.WhoIs.WhoIs(ctx, remoteAddr)
	if err != nil {
		return WhoIsIdentity{}, fmt.Errorf("sshd: tailnet whois: %w", err)
	}
	if id.Tagged || id.Login == "" {
		return WhoIsIdentity{}, ErrTaggedNode
	}
	host, err := s.hostAtAddress(ctx, remoteAddr)
	if err != nil {
		return WhoIsIdentity{}, err
	}
	if host {
		return WhoIsIdentity{}, fmt.Errorf("%w: %s is a host's address", ErrTaggedNode, remoteAddr)
	}
	return id, nil
}

// tailnetMember maps a resolved tailnet login to the member it is bound
// to, a *NotMemberError when none is.
func (s *Server) tailnetMember(ctx context.Context, id WhoIsIdentity) (*domain.Member, error) {
	m, err := s.cfg.Store.GetMemberByTailnetLogin(ctx, id.Login)
	if errors.Is(err, store.ErrNotFound) {
		return nil, &NotMemberError{Login: id.Login}
	}
	if err != nil {
		return nil, fmt.Errorf("sshd: resolve tailnet login %s: %w", id.Login, err)
	}
	return m, nil
}

// TailnetMember identifies the tailnet node behind remoteAddr ("ip:port")
// as a member, exactly as the SSH "none" auth does: WhoIs on the address,
// tagged nodes refused with ErrTaggedNode, a login no member holds with a
// *NotMemberError. It is the identity of every request on the
// server-hosted dashboard, which cannot present a key; WebIdentity says
// whether this server allows that.
func (s *Server) TailnetMember(ctx context.Context, remoteAddr string) (*domain.Member, error) {
	id, err := s.tailnetIdentity(ctx, remoteAddr)
	if err != nil {
		return nil, err
	}
	return s.tailnetMember(ctx, id)
}

// WebIdentity reports whether this server can identify a dashboard
// request by its tailnet address alone; the error names why not, and
// what an operator changes.
func (s *Server) WebIdentity() error {
	if s.cfg.WhoIs == nil {
		return errors.New("the dashboard identifies members by tailnet WhoIs and tailscaled was not running when the server started (no " + DefaultTailscaledSocket + "); start Tailscale before the server, or set web-port to 0")
	}
	if s.cfg.NoTailnetSignIn {
		return errors.New("tailnet-sign-in is false and the dashboard identifies members by their tailnet login; set tailnet-sign-in to true, or web-port to 0")
	}
	return nil
}

// MethodTailnetLoginBound is the audit name of bindTailnetLogin, which no
// call makes.
const MethodTailnetLoginBound = "member.tailnet.bound"

// bindTailnetLogin records on member, whose signed-in device has just
// connected from remoteAddr, the tailnet login of that node when it is
// one of the member's GitHub accounts (accountLogin), so the server-hosted
// dashboard, which knows a browser only by its tailnet login, knows them
// too. Only while tailnet sign-in is on, and never for a tagged or
// shared-in node or a host's address, a login another member holds, or
// over the member's own login. A failure leaves the connection as it is.
func (s *Server) bindTailnetLogin(ctx context.Context, member domain.MemberID, remoteAddr string) {
	if s.cfg.WhoIs == nil || s.cfg.NoTailnetSignIn {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, authTimeout)
	defer cancel()
	m, err := s.cfg.Store.GetMember(ctx, member)
	if err != nil || m.TailnetLogin != "" || m.Pending {
		return
	}
	id, err := s.tailnetIdentity(ctx, remoteAddr)
	if err != nil || id.Shared {
		return
	}
	accounts, err := s.accountsOf(ctx, member)
	if err != nil || !slices.ContainsFunc(accounts, func(a *domain.Identity) bool { return accountLogin(a, id.Login) }) {
		return
	}
	if err = s.cfg.Store.SetMemberTailnetLogin(ctx, member, "", id.Login); err != nil {
		if !errors.Is(err, store.ErrConflict) {
			slog.Warn("sshd: record a signed-in member's tailnet login", "member", member, "login", id.Login, "error", err)
		}
		return
	}
	s.recordAudit(ctx, &store.AuditEntry{At: time.Now(), Member: member, Via: ViaCLI, Method: MethodTailnetLoginBound,
		Target: clipID(id.Login), Security: true})
	slog.Info("sshd: tailnet login bound to the signed-in member connecting from it",
		"member", member, "login", id.Login, "node", id.NodeID)
}

// accountLogin reports whether login, a tailnet login, is account's own:
// its GitHub login as Tailscale names a GitHub user, <login>@github, or its
// verified email.
func accountLogin(account *domain.Identity, login string) bool {
	return account.Login != "" && strings.EqualFold(login, account.Login+"@github") ||
		account.Email != "" && strings.EqualFold(login, account.Email)
}

// accountsOf returns the GitHub accounts bound to member.
func (s *Server) accountsOf(ctx context.Context, member domain.MemberID) ([]*domain.Identity, error) {
	ids, err := s.identityStore()
	if err != nil {
		return nil, err
	}
	all, err := ids.ListIdentities(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(a *domain.Identity) bool { return a.Member != member }), nil
}

// signedInByLogin matches the connections member's tailnet login signed
// in, the ones with neither a device key nor a connector grant.
func signedInByLogin(member domain.MemberID) func(connIdentity) bool {
	return func(id connIdentity) bool { return id.member == member && id.device == "" && id.connector == "" }
}

// unbindAccountLogin unbinds member's tailnet login when it is the login
// of one of accounts, which is how a device's connection bound it, and
// closes the connections it signed in. A login no account names, from a
// release that let tailnet logins join, stays.
func (s *Server) unbindAccountLogin(ctx context.Context, member domain.MemberID, accounts []*domain.Identity) error {
	m, err := s.cfg.Store.GetMember(ctx, member)
	if err != nil {
		return err
	}
	if m.TailnetLogin == "" || !slices.ContainsFunc(accounts, func(a *domain.Identity) bool { return accountLogin(a, m.TailnetLogin) }) {
		return nil
	}
	if err = s.cfg.Store.SetMemberTailnetLogin(ctx, member, m.TailnetLogin, ""); err != nil {
		return err
	}
	s.closeConnsAfterReply(ctx, signedInByLogin(member))
	slog.Info("sshd: tailnet login unbound with the account it was bound by", "member", member, "login", m.TailnetLogin)
	return nil
}

// displayNameFromLogin derives a human-friendly default display name from
// an email-shaped login ("alice@example.com" -> "alice").
func displayNameFromLogin(login string) string {
	if at := strings.IndexByte(login, '@'); at > 0 {
		return login[:at]
	}
	return login
}
