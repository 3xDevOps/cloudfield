package sshd

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/attribution"
	"github.com/3xDevOps/cloudfield/internal/domain"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// deviceIDExtension carries the edge device a connection authenticated
// with, alongside memberIDExtension.
const deviceIDExtension = "aether-device-id"

// connIdentity is who an authenticated connection is. device is set on
// connections that authenticated with an edge device key, relayed or
// direct. client and legacyClient come from the SSH
// banner; see parseClientBanner. connector and connectorClient are set on
// a ChatGPT or Claude connector's calls, whose device is the one its
// pairing code was minted on.
type connIdentity struct {
	member          domain.MemberID
	device          domain.DeviceID
	client          selfupdate.Release
	legacyClient    bool
	connector       string
	connectorClient string
	// scopes are the connector's granted scopes, which connectorScopeRefusal
	// checks each call against.
	scopes []string
	// edgeSignIn marks a connector authorized by signing in at the edge
	// instead of a pairing code: it has no device, so refuseEdgeSignIn
	// refuses it the steps that would outlive its cut-offs.
	edgeSignIn bool
	// direct marks a direct or tailnet connection, whose device holds only
	// within its lease (deviceLease).
	direct bool
}

// connIdentityKey carries a connection's connIdentity in the context of its
// channels. The tailnet dashboard's in-process client (Local) carries none:
// it acts for a tailnet identity. A connector's (ConnectorLocal) carries
// its grant.
type connIdentityKey struct{}

// ownConnKey carries the transport a request arrived on.
type ownConnKey struct{}

func (s *Server) identityStore() (store.IdentityStore, error) {
	ids, ok := s.cfg.Store.(store.IdentityStore)
	if !ok {
		return nil, errors.New("sshd: the store does not hold edge identities")
	}
	return ids, nil
}

// ServeEdgeConn serves one SSH connection an edge relayed for a grant of
// kind ssh and returns when it ends. The caller has verified grant: its
// signature, issuer, server id, connection id, kind and expiry.
//
// The relayed transport has its own ssh.ServerConfig and its own pre-auth
// handshake budget. It offers public key authentication only: no "none"
// method, no tailnet WhoIs, no claim or host join user names. The key
// offered must be the grant's device key. nc's RemoteAddr is whatever the
// relay put there and is never read.
func (s *Server) ServeEdgeConn(ctx context.Context, nc net.Conn, grant edgeproto.Grant) {
	if grant.Kind != edgeproto.KindSSH {
		slog.Warn("sshd: relayed connection refused: grant is not for an ssh connection", "kind", grant.Kind)
		_ = nc.Close()
		return
	}
	s.serveRelayed(ctx, nc, s.edgeConfig(ctx, grant))
}

// ServeEdgeClaim serves one SSH connection an edge relayed for a grant of
// kind claim. The client presents the claim code as its SSH user name, in
// the form edgeproto.ClaimUser gives, and authenticates with the grant's
// device key. attempt spends one attempt of the server's claim code on
// code; when code is the claim code it runs claim with the admin member
// the code names, empty for none, and with admit, which claim calls right
// before it binds or admits the account; on claim's success it destroys
// the code. Its refusals are the edgeproto claim refusals. On success the
// grant's account is an admin's identity and the device key is admitted,
// because the code came from this machine's console or from
// server.edge.claimcode, which answers only an admin. The connection then
// continues as that member's.
func (s *Server) ServeEdgeClaim(ctx context.Context, nc net.Conn, grant edgeproto.Grant, attempt func(code string, claim func(admin, device string, admit func() error) error) error) {
	if grant.Kind != edgeproto.KindClaim {
		slog.Warn("sshd: relayed claim refused: grant is not for a claim", "kind", grant.Kind)
		_ = nc.Close()
		return
	}
	s.serveRelayed(ctx, nc, s.claimConfig(ctx, grant, attempt))
}

func (s *Server) serveRelayed(ctx context.Context, nc net.Conn, cfg *ssh.ServerConfig) {
	if !s.beginHandler() {
		_ = nc.Close()
		return
	}
	defer s.wg.Done()
	stop := context.AfterFunc(ctx, func() { _ = nc.Close() })
	defer stop()
	s.serveConn(ctx, nc, cfg, s.edgeHandshakes, edgeConnIdentity)
}

// grantKeyCallback accepts only the grant's device key. It runs for
// unsigned probes too, so it only compares keys.
func grantKeyCallback(grant edgeproto.Grant) func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
	return func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if !edgeproto.DeviceKeyMatches(grant.DeviceKey, key) {
			return nil, refusal(errors.New("sshd: offered key is not the grant's device key"),
				&edgeproto.Refused{Kind: edgeproto.RefusedGrantKeyMismatch})
		}
		return &ssh.Permissions{}, nil
	}
}

// edgeConfig authenticates a relayed connection. Its SSH user name is
// <provider>:<subject>, the account the client signed in as, or a join
// user name (edgeproto.JoinUser) for that account, under the client's own
// signature: a grant naming any other account is refused before anything
// is recorded, so an edge cannot register or bind a device key it relays
// to an account of its choosing. A join or claim user name holds a
// secret, so neither callback logs it or puts it in an error.
func (s *Server) edgeConfig(ctx context.Context, grant edgeproto.Grant) *ssh.ServerConfig {
	keyOK := grantKeyCallback(grant)
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			want, user := edgeproto.AccountUser(grant.Account), conn.User()
			if _, _, owner, ok := edgeproto.ParseJoinUser(user); ok {
				user = owner.Provider + ":" + owner.Subject
			} else if strings.HasPrefix(user, "join:") {
				user = "join:…"
			} else if strings.HasPrefix(user, "claim:") {
				user = "claim:…"
			} else if strings.HasPrefix(user, "host-join:") {
				user = "host-join:…"
			}
			if user != want {
				return nil, refusal(fmt.Errorf("sshd: relayed connection as %q with a grant for %s", user, want),
					&edgeproto.Refused{Kind: edgeproto.RefusedAccountMismatch, User: user,
						Account: accountName(grant.Account), Principal: want})
			}
			return keyOK(conn, key)
		},
		// Runs once the client has signed with the key, so store writes
		// here cannot be triggered by a key nobody holds, and a refusal
		// still reaches the client as a banner.
		VerifiedPublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey, _ *ssh.Permissions, _ string) (*ssh.Permissions, error) {
			invitation, secret, _, _ := edgeproto.ParseJoinUser(conn.User())
			authCtx, cancel := context.WithTimeout(ctx, authTimeout)
			defer cancel()
			perms, err := s.admitEdge(authCtx, grant, key, invitation, secret)
			if err != nil {
				return nil, admitRefusal(err, grant.Account)
			}
			return perms, nil
		},
	}
	cfg.AddHostKey(s.hostKey)
	return cfg
}

// claimConfig authenticates a claim connection. The SSH user name holds
// the claim code, so neither callback logs it or puts it in an error. It
// also names the account the client is signed in as, under the client's
// own signature: a grant naming any other account is refused before an
// attempt is spent, so an edge cannot make the claim for an account of its
// choosing.
func (s *Server) claimConfig(ctx context.Context, grant edgeproto.Grant, attempt func(string, func(string, string, func() error) error) error) *ssh.ServerConfig {
	keyOK := grantKeyCallback(grant)
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			_, owner, ok := edgeproto.ParseClaimUser(conn.User())
			if !ok {
				return nil, refusal(errors.New("sshd: claim connection without a claim user name"),
					&edgeproto.Refused{Kind: edgeproto.RefusedClaimUserMissing})
			}
			if owner != edgeproto.AccountPrincipal(grant.Account) {
				return nil, refusal(fmt.Errorf("sshd: claim for %s %s relayed with a grant for %s", owner.Provider, owner.Subject, accountName(grant.Account)),
					&edgeproto.Refused{Kind: edgeproto.RefusedClaimAccountMismatch,
						User: owner.Provider + " account " + owner.Subject, Account: accountName(grant.Account)})
			}
			return keyOK(conn, key)
		},
		// Runs once the client has signed with the device key: an attempt
		// is spent only by the holder of that key.
		VerifiedPublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey, _ *ssh.Permissions, _ string) (*ssh.Permissions, error) {
			code, _, _ := edgeproto.ParseClaimUser(conn.User())
			authCtx, cancel := context.WithTimeout(ctx, authTimeout)
			defer cancel()
			var perms *ssh.Permissions
			err := attempt(code, func(admin, device string, admit func() error) error {
				var cerr error
				perms, cerr = s.claimServer(authCtx, grant, key, domain.MemberID(admin), domain.DeviceID(device), admit)
				return cerr
			})
			if err != nil {
				return nil, claimRefusal(err)
			}
			return perms, nil
		},
	}
	cfg.AddHostKey(s.hostKey)
	return cfg
}

// refusal refuses authentication with r as the banner; err is for the
// server's log.
func refusal(err error, r *edgeproto.Refused) *ssh.BannerError {
	return &ssh.BannerError{Err: err, Message: r.Banner()}
}

func claimRefusal(err error) error {
	var banner *ssh.BannerError
	if errors.As(err, &banner) {
		return err
	}
	var refused edgeproto.Refusal
	if errors.As(err, &refused) {
		return refusal(fmt.Errorf("sshd: claim refused: %w", err), edgeproto.RefusedBy(refused))
	}
	return refusal(fmt.Errorf("sshd: claim: %w", err), &edgeproto.Refused{Kind: edgeproto.RefusedClaimFailed, Detail: err.Error()})
}

// admitRefusal shows the client an error admitEdge reached no refusal
// for, such as a store error after an invitation was accepted, as
// RefusedAdmitFailed. The banner carries no part of err; the log does.
func admitRefusal(err error, account edgeproto.Account) error {
	var banner *ssh.BannerError
	if errors.As(err, &banner) {
		return err
	}
	slog.Warn("sshd: edge admission failed", "provider", account.Provider, "subject", account.Subject, "error", err)
	return refusal(fmt.Errorf("sshd: edge admission: %w", err), &edgeproto.Refused{Kind: edgeproto.RefusedAdmitFailed, Refusal: edgeproto.RefusalAdmitFailed})
}

func edgeConnIdentity(_ context.Context, sconn *ssh.ServerConn) (connIdentity, error) {
	ext := sconn.Permissions.Extensions
	id := connIdentity{
		member: domain.MemberID(ext[memberIDExtension]),
		device: domain.DeviceID(ext[deviceIDExtension]),
	}
	if id.member == "" || id.device == "" {
		return connIdentity{}, errors.New("sshd: relayed connection authenticated without a member and device")
	}
	return id, nil
}

func devicePermissions(member domain.MemberID, dev *domain.Device) *ssh.Permissions {
	return &ssh.Permissions{Extensions: map[string]string{
		memberIDExtension: string(member),
		deviceIDExtension: string(dev.ID),
	}}
}

// admitEdge maps the grant's account to a member, then admits the device
// unless it was revoked. invitation and secret are the join the
// connection presents, empty without one.
func (s *Server) admitEdge(ctx context.Context, grant edgeproto.Grant, key ssh.PublicKey, invitation, secret string) (*ssh.Permissions, error) {
	ids, err := s.identityStore()
	if err != nil {
		return nil, err
	}
	keyLine, label := edgeproto.DeviceKeyLine(key), deviceLabel(grant, key)
	m, err := ids.GetMemberByIdentity(ctx, grant.Account.Provider, grant.Account.Subject)
	if errors.Is(err, store.ErrNotFound) {
		m, err = s.edgeInvitee(ctx, ids, grant.Account, invitation, secret)
	}
	if err != nil {
		return nil, err
	}
	dev, err := s.edgeDevice(ctx, ids, m.ID, grant.Account, keyLine, label)
	if err != nil {
		return nil, err
	}
	if err := deviceRefusal(dev); err != nil {
		return nil, err
	}
	if err := ids.TouchDevice(ctx, dev.ID, time.Now().UTC()); err != nil {
		return nil, fmt.Errorf("sshd: edge auth: %w", err)
	}
	slog.Debug("sshd: edge auth", "member", m.ID, "device", dev.ID, "status", dev.Status,
		"provider", grant.Account.Provider, "subject", grant.Account.Subject, "pending", m.Pending)
	return devicePermissions(m.ID, dev), nil
}

func deviceLabel(grant edgeproto.Grant, key ssh.PublicKey) string {
	if grant.DeviceLabel != "" {
		return grant.DeviceLabel
	}
	return ssh.FingerprintSHA256(key)
}

// deviceRefusal refuses a revoked device. Any other device is admitted
// through the edge, which vouches for it on each connection, and on a
// direct or tailnet connection within its lease.
func deviceRefusal(dev *domain.Device) error {
	if dev.Status != domain.DeviceRevoked {
		return nil
	}
	return refusal(errors.New("sshd: device revoked"), &edgeproto.Refused{Kind: edgeproto.RefusedDeviceRevoked,
		Device: dev.Label, Fingerprint: fingerprintOf(dev.Credential)})
}

// directDevice admits an edge device key on a direct or tailnet
// connection, so a link with both an address and an edge reaches the
// server either way; verifiedKey then refuses it if it is revoked or past
// its lease. It only reads: it also runs for unsigned queries.
func (s *Server) directDevice(ctx context.Context, key ssh.PublicKey) (*ssh.Permissions, bool, error) {
	ids, ok := s.cfg.Store.(store.IdentityStore)
	if !ok || key.Type() != ssh.KeyAlgoED25519 {
		return nil, false, nil
	}
	dev, err := ids.GetDeviceByCredential(ctx, edgeproto.DeviceKeyLine(key))
	if errors.Is(err, store.ErrNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("sshd: resolve device key: %w", err)
	}
	return devicePermissions(dev.Member, dev), true, nil
}

// edgeInvitee handles an account no member holds. One that presents the
// secret of an open invitation it matches accepts it: it becomes the new
// member the invitation adds, or is bound to the member a link names. One
// that presents no secret accepts the invitation signedInInvitation picks,
// which only ever adds a new member.
func (s *Server) edgeInvitee(ctx context.Context, ids store.IdentityStore, account edgeproto.Account, invitation, secret string) (*domain.Member, error) {
	notMember := refusal(fmt.Errorf("sshd: %s: %w", accountName(account), edgeproto.RefusalNotMember),
		&edgeproto.Refused{Kind: edgeproto.RefusedNotMember, Server: s.cfg.Name, Account: accountName(account)})
	var (
		inv *domain.Invitation
		err error
	)
	if invitation == "" {
		inv, err = s.signedInInvitation(ctx, ids, account, notMember)
	} else {
		inv, err = s.joinedInvitation(ctx, ids, account, invitation, secret)
	}
	if err != nil {
		// Another connection of this account may have accepted an
		// invitation since admitEdge found no member.
		if m, lookupErr := ids.GetMemberByIdentity(ctx, account.Provider, account.Subject); lookupErr == nil {
			return m, nil
		}
		return nil, err
	}
	m, err := s.acceptInvitation(ctx, ids, inv, account)
	if errors.Is(err, store.ErrNotFound) {
		// Another account consumed the invitation first.
		return nil, notMember
	}
	return m, err
}

// signedInInvitation returns the invitation an account that presents no
// join secret accepts: of the open invitations it matches now that add a
// new member, the newest, unless the server has recorded that invitation's
// login or email on another GitHub account (heldElsewhere). A link to an
// existing member is never accepted without its secret, nor is any
// invitation for an account the server let go (store.AccountRemoved) or
// for an account an open link to a member also matches.
func (s *Server) signedInInvitation(ctx context.Context, ids store.IdentityStore, account edgeproto.Account, notMember error) (*domain.Invitation, error) {
	invs, err := matchingInvitations(ctx, ids, account)
	if err != nil {
		return nil, err
	}
	if len(invs) == 0 {
		return nil, notMember
	}
	removed, err := ids.AccountRemoved(ctx, account.Provider, account.Subject)
	if err != nil {
		return nil, err
	}
	linked := slices.ContainsFunc(invs, isLink)
	for _, inv := range slices.Backward(invs) {
		if removed || linked {
			break
		}
		if inv.Member != "" {
			continue
		}
		held, err := heldElsewhere(ctx, ids, inv, account)
		if err != nil {
			return nil, err
		}
		if !held {
			return inv, nil
		}
	}
	return nil, refusal(fmt.Errorf("sshd: %s is invited and presented no join secret", accountName(account)),
		&edgeproto.Refused{Kind: edgeproto.RefusedInvitationNeedsLink, Server: s.cfg.Name, Account: accountName(account)})
}

func isLink(inv *domain.Invitation) bool { return inv.Member != "" }

// heldElsewhere reports whether the server has recorded inv's login or
// email on a GitHub account other than account, in a member's identity or
// a device: the login or email has changed hands since, so only the
// invitation's link tells who the admin meant.
func heldElsewhere(ctx context.Context, ids store.IdentityStore, inv *domain.Invitation, account edgeproto.Account) (bool, error) {
	others, err := recordedAccounts(ctx, ids, func(_ domain.MemberID, _, subject string) bool { return subject != account.Subject })
	if err != nil {
		return false, err
	}
	now := time.Now()
	return slices.ContainsFunc(others, func(a edgeproto.Account) bool { return invitationMatches(inv, a, now) }), nil
}

// recordedAccounts returns the GitHub accounts, as their logins and emails
// were when recorded, of the member identities and devices keep picks.
// Each counts as confirmed now, for invitationMatches.
func recordedAccounts(ctx context.Context, ids store.IdentityStore, keep func(member domain.MemberID, provider, subject string) bool) ([]edgeproto.Account, error) {
	identities, err := ids.ListIdentities(ctx)
	if err != nil {
		return nil, fmt.Errorf("sshd: recorded accounts: %w", err)
	}
	devices, err := ids.ListDevices(ctx, "")
	if err != nil {
		return nil, fmt.Errorf("sshd: recorded accounts: %w", err)
	}
	now := time.Now()
	var out []edgeproto.Account
	add := func(member domain.MemberID, provider, subject, login, email string) {
		if keep(member, provider, subject) {
			out = append(out, edgeproto.Account{Provider: provider, Subject: subject, Login: login, Email: email, IdentityAt: now})
		}
	}
	for _, id := range identities {
		add(id.Member, id.Provider, id.Subject, id.Login, id.Email)
	}
	for _, d := range devices {
		add(d.Member, d.Provider, d.Subject, d.Login, d.Email)
	}
	return out, nil
}

// dropInvitations deletes the open invitations that add a new member and
// that one of accounts matches: left open, one would let an account that is
// no longer a member's join again by signing in, with no one's say. Call it
// before the accounts are unbound, or after under registerMu, which
// acceptInvitation holds.
func dropInvitations(ctx context.Context, ids store.IdentityStore, accounts []edgeproto.Account) error {
	invs, err := ids.ListInvitations(ctx)
	if err != nil {
		return fmt.Errorf("sshd: drop invitations: %w", err)
	}
	now := time.Now()
	for _, inv := range invs {
		if inv.Member != "" || !slices.ContainsFunc(accounts, func(a edgeproto.Account) bool { return invitationMatches(inv, a, now) }) {
			continue
		}
		if err := ids.DeleteInvitation(ctx, inv.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("sshd: drop invitation %s: %w", inv.ID, err)
		}
	}
	return nil
}

// joinedInvitation returns the open invitation id when secret is its join
// secret and account matches it now.
func (s *Server) joinedInvitation(ctx context.Context, ids store.IdentityStore, account edgeproto.Account, id, secret string) (*domain.Invitation, error) {
	wrong := refusal(fmt.Errorf("sshd: %s presented a wrong join secret or a closed invitation %s", accountName(account), id),
		&edgeproto.Refused{Kind: edgeproto.RefusedJoinWrong, Server: s.cfg.Name, Invitation: id})
	inv, err := ids.GetInvitation(ctx, domain.InvitationID(id))
	if errors.Is(err, store.ErrNotFound) {
		return nil, wrong
	}
	if err != nil {
		return nil, fmt.Errorf("sshd: join invitation %s: %w", id, err)
	}
	now := time.Now()
	if inv.SecretHash == "" || inv.ConsumedAt != nil || !now.Before(inv.ExpiresAt) ||
		subtle.ConstantTimeCompare([]byte(edgeproto.HashToken(secret)), []byte(inv.SecretHash)) != 1 {
		return nil, wrong
	}
	if !invitationMatches(inv, account, now) {
		invitee := inv.Login
		if invitee == "" {
			invitee = inv.Email
		}
		return nil, refusal(fmt.Errorf("sshd: %s joined through invitation %s for %s", accountName(account), id, invitee),
			&edgeproto.Refused{Kind: edgeproto.RefusedJoinWrong, Server: s.cfg.Name, Invitation: id,
				User: invitee, Account: accountName(account)})
	}
	return inv, nil
}

var errKeyOfAnotherAccount = refusal(errors.New("sshd: device key registered to another account"),
	&edgeproto.Refused{Kind: edgeproto.RefusedKeyOfAnotherAccount})

// acceptInvitation binds account through inv, creating the member unless
// inv links an existing one. It creates no device: edgeDevice registers
// the device connecting.
func (s *Server) acceptInvitation(ctx context.Context, ids store.IdentityStore, inv *domain.Invitation, account edgeproto.Account) (*domain.Member, error) {
	s.registerMu.Lock()
	defer s.registerMu.Unlock()
	members, err := s.cfg.Store.ListMembers(ctx)
	if err != nil {
		return nil, fmt.Errorf("sshd: accept invitation: %w", err)
	}
	fresh := &domain.Member{DisplayName: displayNameOf(account), Color: attribution.NextColor(memberColorsOf(members))}
	m, err := ids.AcceptInvitation(ctx, inv.ID, identityOf(account), fresh, time.Now())
	if err != nil {
		return nil, fmt.Errorf("sshd: accept invitation %s: %w", inv.ID, err)
	}
	s.accessChanged()
	s.notifyDirectory()
	slog.Info("sshd: edge invitation accepted", "invitation", inv.ID, "member", m.ID, "role", m.Role,
		"provider", account.Provider, "subject", account.Subject)
	return m, nil
}

// matchingInvitations returns the open invitations account matches now,
// oldest first.
func matchingInvitations(ctx context.Context, ids store.IdentityStore, account edgeproto.Account) ([]*domain.Invitation, error) {
	invs, err := ids.ListInvitations(ctx)
	if err != nil {
		return nil, fmt.Errorf("sshd: match invitation: %w", err)
	}
	now := time.Now()
	var matched []*domain.Invitation
	for _, inv := range invs {
		if invitationMatches(inv, account, now) {
			matched = append(matched, inv)
		}
	}
	return matched, nil
}

// invitationMatches reports whether account matches inv at now, exactly as
// the edge matches directory entries.
func invitationMatches(inv *domain.Invitation, account edgeproto.Account, now time.Time) bool {
	entry := edgeproto.DirectoryEntry{Kind: edgeproto.EntryInvitation, Provider: inv.Provider,
		Login: inv.Login, Email: inv.Email, ExpiresAt: inv.ExpiresAt}
	return entry.Matches(account, now)
}

// edgeDevice returns the device registered with keyLine, registering it
// for account's identity of member on first contact. A new or rotated key
// is a new device. A key registered through another identity is refused,
// even another identity of the same member.
func (s *Server) edgeDevice(ctx context.Context, ids store.IdentityStore, member domain.MemberID, account edgeproto.Account, keyLine, label string) (*domain.Device, error) {
	dev, err := ids.GetDeviceByCredential(ctx, keyLine)
	if errors.Is(err, store.ErrNotFound) {
		dev = &domain.Device{Member: member, Provider: account.Provider, Subject: account.Subject,
			Email: account.Email, Login: account.Login, Name: account.Name,
			Credential: keyLine, Label: label, Status: domain.DeviceRegistered}
		err = ids.RegisterDevice(ctx, dev)
		switch {
		case errors.Is(err, store.ErrKeyHeld):
			return nil, errKeyOfAnotherAccount
		case errors.Is(err, store.ErrConflict):
			// A concurrent first contact of the same device registered it.
			dev, err = ids.GetDeviceByCredential(ctx, keyLine)
		case err == nil:
			slog.Info("sshd: edge device registered", "member", member, "device", dev.ID,
				"status", dev.Status, "key", fingerprintOf(keyLine))
			s.publishDevice(ctx, "", dev.ID, dev.Status)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("sshd: edge device: %w", err)
	}
	if dev.Member != member || dev.Provider != account.Provider || dev.Subject != account.Subject {
		return nil, errKeyOfAnotherAccount
	}
	return dev, nil
}

func identityOf(a edgeproto.Account) *domain.Identity {
	return &domain.Identity{Provider: a.Provider, Subject: a.Subject, Email: a.Email, Login: a.Login}
}

// accountName names an account the way its owner knows it.
func accountName(a edgeproto.Account) string {
	switch {
	case a.Login != "":
		return a.Provider + " account " + a.Login
	case a.Email != "":
		return a.Provider + " account " + a.Email
	}
	return a.Provider + " account " + a.Subject
}

func displayNameOf(a edgeproto.Account) string {
	switch {
	case a.Name != "":
		return a.Name
	case a.Login != "":
		return a.Login
	case a.Email != "":
		return displayNameFromLogin(a.Email)
	}
	return a.Provider + " " + a.Subject
}

// displayNameFromLogin derives a human-friendly default display name from
// an email-shaped login ("alice@example.com" -> "alice").
func displayNameFromLogin(login string) string {
	if at := strings.IndexByte(login, '@'); at > 0 {
		return login[:at]
	}
	return login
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

// claimServer makes the grant's account this server's admin after the claim
// code matched, and admits key as that member's device. On a server with no
// member it creates that member, a super admin. On a server with members,
// the account must already be an admin's identity (a repeated claim), or
// match an admin's open link from member.identity.link, which it then
// consumes: an admin who joined by tailnet, or by SSH key before GitHub
// sign-in, links the account first, then claims. A code the machine's
// administrator issued for an existing admin binds the account to that
// admin instead (recoverAdmin). Anything else is refused with
// edgeproto.RefusalClaimed. It runs under registerMu, which member.role and
// member.remove also hold, so the admin checked here stays an admin until
// the claim is done. Under registerMu and before anything changes it calls
// admit, and stops with admit's error.
func (s *Server) claimServer(ctx context.Context, grant edgeproto.Grant, key ssh.PublicKey, admin domain.MemberID, device domain.DeviceID, admit func() error) (*ssh.Permissions, error) {
	ids, err := s.identityStore()
	if err != nil {
		return nil, err
	}
	account := grant.Account
	s.registerMu.Lock()
	defer s.registerMu.Unlock()
	var m *domain.Member
	if admin != "" {
		m, err = s.recoverAdmin(ctx, ids, admin, device, account, admit)
	} else if err = admit(); err == nil {
		m, err = s.claimMember(ctx, ids, account)
	}
	if err != nil {
		return nil, err
	}
	if !m.Role.Admin() {
		return nil, edgeproto.RefusalClaimed
	}
	dev, err := s.claimDevice(ctx, ids, m.ID, account, edgeproto.DeviceKeyLine(key), deviceLabel(grant, key))
	if err != nil {
		return nil, err
	}
	if err := ids.TouchDevice(ctx, dev.ID, time.Now().UTC()); err != nil {
		return nil, fmt.Errorf("sshd: claim: %w", err)
	}
	s.notifyDirectory()
	slog.Info("sshd: claimed through the edge", "member", m.ID, "device", dev.ID,
		"provider", account.Provider, "subject", account.Subject, "console_recovery", admin != "")
	return devicePermissions(m.ID, dev), nil
}

// recoverAdmin binds account to admin, the existing admin member a claim
// code from `aether-server edge claim-code --admin` names: the machine's
// administrator restores an admin who can no longer reach the server. It
// creates no member and changes no role. An account bound to another
// member is refused, and so is a code issued from device once that
// device no longer admits. It calls admit once the checks pass and before it
// binds the account.
func (s *Server) recoverAdmin(ctx context.Context, ids store.IdentityStore, admin domain.MemberID, device domain.DeviceID, account edgeproto.Account, admit func() error) (*domain.Member, error) {
	m, err := s.cfg.Store.GetMember(ctx, admin)
	if errors.Is(err, store.ErrNotFound) {
		return nil, refusal(fmt.Errorf("sshd: claim for member %s: %w", admin, err),
			&edgeproto.Refused{Kind: edgeproto.RefusedClaimMemberGone, MemberID: string(admin)})
	}
	if err != nil {
		return nil, fmt.Errorf("sshd: claim: %w", err)
	}
	if !m.Role.Admin() {
		return nil, refusal(fmt.Errorf("sshd: claim for member %s, who is %s", admin, m.Role),
			&edgeproto.Refused{Kind: edgeproto.RefusedClaimMemberNotAdmin, MemberID: string(admin), Role: string(m.Role)})
	}
	if device != "" {
		if derr := s.checkConnIdentity(ctx, connIdentity{member: admin, device: device}); errors.As(derr, new(GrantRefused)) {
			return nil, refusal(fmt.Errorf("sshd: claim code issued from device %s: %w", device, derr),
				&edgeproto.Refused{Kind: edgeproto.RefusedClaimFailed, Detail: fmt.Sprintf(
					"the claim code was issued from device %s, which this server no longer admits; get a new code: sudo %s edge claim-code --admin %s",
					device, selfupdate.ServerCommand(), admin)})
		} else if derr != nil {
			return nil, fmt.Errorf("sshd: claim: %w", derr)
		}
	}
	bound, err := ids.GetMemberByIdentity(ctx, account.Provider, account.Subject)
	switch {
	case err == nil && bound.ID == m.ID:
		if err = admit(); err != nil {
			return nil, err
		}
		return m, nil
	case err == nil:
		return nil, refusal(fmt.Errorf("sshd: claim for member %s by an account of member %s", admin, bound.ID),
			&edgeproto.Refused{Kind: edgeproto.RefusedClaimAccountTaken, Account: accountName(account),
				MemberID: string(admin), BoundMember: string(bound.ID)})
	case !errors.Is(err, store.ErrNotFound):
		return nil, fmt.Errorf("sshd: claim: %w", err)
	}
	if err = admit(); err != nil {
		return nil, err
	}
	identity := identityOf(account)
	identity.Member = m.ID
	if err := ids.BindIdentity(ctx, identity); err != nil {
		return nil, fmt.Errorf("sshd: claim: %w", err)
	}
	slog.Warn("sshd: console recovery bound an edge account to an admin", "member", m.ID,
		"provider", account.Provider, "subject", account.Subject, "login", account.Login, "email", account.Email)
	return m, nil
}

func (s *Server) claimMember(ctx context.Context, ids store.IdentityStore, account edgeproto.Account) (*domain.Member, error) {
	m, err := ids.GetMemberByIdentity(ctx, account.Provider, account.Subject)
	if !errors.Is(err, store.ErrNotFound) {
		return m, err
	}
	owner := &domain.Member{DisplayName: displayNameOf(account), Color: attribution.NextColor(nil), Role: domain.RoleSuperAdmin}
	err = ids.ClaimMember(ctx, owner, identityOf(account))
	if !errors.Is(err, store.ErrConflict) {
		return owner, err
	}
	invs, err := matchingInvitations(ctx, ids, account)
	if err != nil {
		return nil, err
	}
	for _, inv := range invs {
		if inv.Member == "" {
			continue
		}
		linked, err := s.cfg.Store.GetMember(ctx, inv.Member)
		if err != nil {
			return nil, fmt.Errorf("sshd: claim: linked member: %w", err)
		}
		if !linked.Role.Admin() {
			continue
		}
		m, err = ids.AcceptInvitation(ctx, inv.ID, identityOf(account), owner, time.Now())
		if err != nil {
			return nil, fmt.Errorf("sshd: claim: %w", err)
		}
		s.accessChanged()
		return m, nil
	}
	return nil, edgeproto.RefusalClaimed
}

// claimDevice returns the claiming device key of member through
// account's identity, registering it when new. A key registered through
// another identity, or revoked, is refused.
func (s *Server) claimDevice(ctx context.Context, ids store.IdentityStore, member domain.MemberID, account edgeproto.Account, keyLine, label string) (*domain.Device, error) {
	dev, err := ids.GetDeviceByCredential(ctx, keyLine)
	if errors.Is(err, store.ErrNotFound) {
		dev = &domain.Device{Member: member, Provider: account.Provider, Subject: account.Subject,
			Email: account.Email, Login: account.Login, Name: account.Name,
			Credential: keyLine, Label: label, Status: domain.DeviceApproved}
		if err = ids.RegisterDevice(ctx, dev); err != nil {
			return nil, fmt.Errorf("sshd: claim: register device: %w", err)
		}
		return dev, nil
	}
	if err != nil {
		return nil, fmt.Errorf("sshd: claim: %w", err)
	}
	if dev.Member != member || dev.Provider != account.Provider || dev.Subject != account.Subject {
		return nil, errKeyOfAnotherAccount
	}
	if dev.Status == domain.DeviceRevoked {
		return nil, refusal(errors.New("sshd: claim: device revoked"),
			&edgeproto.Refused{Kind: edgeproto.RefusedClaimDeviceRevoked, Device: dev.Label, Fingerprint: fingerprintOf(dev.Credential)})
	}
	return dev, nil
}

// EdgeAccountDeleted handles the edge's notice that the account provider,
// subject was deleted there: it removes that identity, the devices
// registered through it, the connectors its sign-in authorized and the
// invitations it would join through again, and closes the devices'
// connections. The notice is the edge's assertion, so it may only take
// access away: it removes no member, changes no role, deletes no data, and
// leaves the member's tailnet login, other identities and the devices they
// signed in working.
func (s *Server) EdgeAccountDeleted(ctx context.Context, provider, subject string) error {
	ids, err := s.identityStore()
	if err != nil {
		return err
	}
	// The edge cannot show the last message's error and would resend the
	// deletion for it, so the error is the server's log line.
	if owner, gerr := ids.GetMemberByIdentity(ctx, provider, subject); gerr == nil {
		devs, lerr := ids.ListDevices(ctx, owner.ID)
		if lerr != nil {
			return fmt.Errorf("sshd: edge account deleted: %w", lerr)
		}
		signedIn := []domain.DeviceID{}
		for _, d := range devs {
			if d.Provider == provider && d.Subject == subject {
				signedIn = append(signedIn, d.ID)
			}
		}
		if serr := s.endSlackLink(ctx, owner.ID, signedIn, fmt.Sprintf("the %s account it was linked through was deleted at the edge", provider),
			"the edge"); serr != nil {
			slog.Warn("sshd: edge account deleted", "member", owner.ID, "error", serr)
		}
	}
	accounts, err := recordedAccounts(ctx, ids, func(_ domain.MemberID, p, sub string) bool { return p == provider && sub == subject })
	if err != nil {
		return fmt.Errorf("sshd: edge account deleted: %w", err)
	}
	if err = dropInvitations(ctx, ids, accounts); err != nil {
		return fmt.Errorf("sshd: edge account deleted: %w", err)
	}
	member, devices, err := ids.RemoveIdentity(ctx, provider, subject)
	if errors.Is(err, store.ErrNotFound) {
		slog.Info("sshd: edge account deleted; no member has that identity", "provider", provider, "subject", subject)
		return nil
	}
	if err != nil {
		return fmt.Errorf("sshd: edge account deleted: %w", err)
	}
	s.closeConns(func(id connIdentity) bool { return slices.Contains(devices, id.device) })
	s.notifyDirectory()
	for _, id := range devices {
		s.publishDevice(ctx, "", id, domain.DeviceRevoked)
	}
	slog.Info("sshd: edge account deleted; removed its identity and edge devices",
		"member", member, "provider", provider, "subject", subject, "devices", len(devices))
	return nil
}

func (s *Server) EdgeDirectory(ctx context.Context) ([]edgeproto.DirectoryEntry, error) {
	ids, err := s.identityStore()
	if err != nil {
		return nil, err
	}
	return edgeDirectory(ctx, ids, s.cfg.Store)
}

// edgeDirectory is the directory the edge agent pushes: every member bound
// to an edge identity, and every open, unexpired invitation.
func edgeDirectory(ctx context.Context, ids store.IdentityStore, ml MemberLister) ([]edgeproto.DirectoryEntry, error) {
	members, err := ml.ListMembers(ctx)
	if err != nil {
		return nil, fmt.Errorf("sshd: edge directory: %w", err)
	}
	roles := make(map[domain.MemberID]string, len(members))
	for _, m := range members {
		roles[m.ID] = string(m.Role)
	}
	identities, err := ids.ListIdentities(ctx)
	if err != nil {
		return nil, fmt.Errorf("sshd: edge directory: %w", err)
	}
	invs, err := ids.ListInvitations(ctx)
	if err != nil {
		return nil, fmt.Errorf("sshd: edge directory: %w", err)
	}
	// An identity or invitation a build from the v0.5.2-alpha.3 tag stored
	// for Google matches no account and is left out; the listings show it
	// until it is removed.
	var entries []edgeproto.DirectoryEntry
	for _, id := range identities {
		if id.Provider != edgeproto.ProviderGitHub {
			continue
		}
		// A member removed between the two reads has no role and is left out.
		if role, ok := roles[id.Member]; ok {
			entries = append(entries, edgeproto.DirectoryEntry{Kind: edgeproto.EntryMember,
				Provider: id.Provider, Subject: id.Subject, Role: role})
		}
	}
	// signedInInvitation refuses an invitation heldElsewhere catches for every
	// account but the one recorded, so such an invitation is not marked.
	recorded, err := recordedAccounts(ctx, ids, func(domain.MemberID, string, string) bool { return true })
	if err != nil {
		return nil, fmt.Errorf("sshd: edge directory: %w", err)
	}
	now := time.Now()
	// Nor is one whose login or email an open link also matches.
	linked := func(inv *domain.Invitation) bool {
		named := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Login: inv.Login, Email: inv.Email, IdentityAt: now}
		return slices.ContainsFunc(invs, func(l *domain.Invitation) bool { return isLink(l) && invitationMatches(l, named, now) })
	}
	for _, inv := range invs {
		if inv.Provider != "" && inv.Provider != edgeproto.ProviderGitHub {
			continue
		}
		role, ok := string(inv.Role), true
		if inv.Member != "" {
			role, ok = roles[inv.Member]
		}
		if ok && now.Before(inv.ExpiresAt) {
			entries = append(entries, edgeproto.DirectoryEntry{Kind: edgeproto.EntryInvitation,
				Provider: inv.Provider, Login: inv.Login, Email: inv.Email, Role: role, ExpiresAt: inv.ExpiresAt.UTC(),
				JoinBySignIn: inv.Member == "" && !linked(inv) && !slices.ContainsFunc(recorded, func(a edgeproto.Account) bool { return invitationMatches(inv, a, now) })})
		}
	}
	if len(entries) > edgeproto.MaxDirectoryEntries {
		return nil, fmt.Errorf("sshd: edge directory has %d entries, more than the %d an edge accepts",
			len(entries), edgeproto.MaxDirectoryEntries)
	}
	for _, e := range entries {
		if err := e.Validate(); err != nil {
			return nil, fmt.Errorf("sshd: edge directory: %w", err)
		}
	}
	return entries, nil
}

var errDirectoryFull = errors.New("the most an edge accepts; revoke an open invitation first")

// DirectoryRoom refuses one more invitation once the edge directory is
// full: past the edge's limit it stops being pushed at all. A link to
// member replaces member's open link, so that one does not count.
func DirectoryRoom(ctx context.Context, ids store.IdentityStore, ml MemberLister, link domain.MemberID) error {
	entries, err := edgeDirectory(ctx, ids, ml)
	if err != nil {
		return err
	}
	room := edgeproto.MaxDirectoryEntries
	if link != "" {
		open, err := ids.ListInvitations(ctx)
		if err != nil {
			return err
		}
		for _, o := range open {
			if o.Member == link && time.Now().Before(o.ExpiresAt) {
				room++
			}
		}
	}
	if len(entries) >= room {
		return fmt.Errorf("the edge directory already holds %d members and open invitations, %w", len(entries), errDirectoryFull)
	}
	return nil
}

// SignInGaps are the members who have no GitHub account, each of whom a
// link gives one.
type SignInGaps struct {
	// Locked are approved members who can no longer sign in: no tailnet
	// login, or tailnet sign-in is off. A member that signed in with an
	// SSH key alone is one of them.
	Locked []*domain.Member
	// TailnetOnly are approved members who sign in by a tailnet login
	// alone, which a later release stops accepting.
	TailnetOnly []*domain.Member
	// Pending are members a tailnet login left pending, kept because they
	// own something: nobody admitted them, and a link does.
	Pending []*domain.Member
}

// MemberSignInGaps sorts the members without a GitHub account. tailnet is
// whether the server signs members in by tailnet login.
func MemberSignInGaps(ctx context.Context, ids store.IdentityStore, ml MemberLister, tailnet bool) (SignInGaps, error) {
	members, err := ml.ListMembers(ctx)
	if err != nil {
		return SignInGaps{}, err
	}
	bound, err := ids.ListIdentities(ctx)
	if err != nil {
		return SignInGaps{}, err
	}
	signsIn := make(map[domain.MemberID]bool, len(bound))
	for _, id := range bound {
		signsIn[id.Member] = true
	}
	var gaps SignInGaps
	for _, m := range members {
		switch {
		case signsIn[m.ID]:
		case m.Pending:
			gaps.Pending = append(gaps.Pending, m)
		case tailnet && m.TailnetLogin != "":
			gaps.TailnetOnly = append(gaps.TailnetOnly, m)
		default:
			gaps.Locked = append(gaps.Locked, m)
		}
	}
	return gaps, nil
}

// EdgeDirectoryChanged signals after any change that can alter
// EdgeDirectory: members, their roles and identities, and invitations.
// Signals coalesce; the channel has one receiver, the edge agent, which
// re-reads the whole directory on each.
func (s *Server) EdgeDirectoryChanged() <-chan struct{} {
	return s.directoryChanged
}

func (s *Server) notifyDirectory() {
	select {
	case s.directoryChanged <- struct{}{}:
	default:
	}
}

func (s *Server) bindConn(c net.Conn, id connIdentity) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, tracked := s.conns[c]; tracked {
		s.connIdentities[c] = id
	}
}

// closeConns closes every connection whose identity matches. Closing the
// transport ends its channels and cancels their contexts.
func (s *Server) closeConns(match func(connIdentity) bool) {
	var doomed []net.Conn
	s.mu.Lock()
	for c, id := range s.connIdentities {
		if match(id) {
			doomed = append(doomed, c)
		}
	}
	s.mu.Unlock()
	for _, c := range doomed {
		_ = c.Close()
	}
}

// closeConnsAfterReply closes the connections match picks, except the
// caller's own, which closes once the caller has the reply. watchDevice
// closes it anyway defaultOwnCloseLimit after markOwnClose even if that
// reply's write never returns.
func (s *Server) closeConnsAfterReply(ctx context.Context, match func(connIdentity) bool) {
	own, _ := ctx.Value(ownConnKey{}).(net.Conn)
	var doomed []net.Conn
	closeOwn := false
	s.mu.Lock()
	for c, id := range s.connIdentities {
		switch {
		case !match(id):
		case c == own:
			closeOwn = true
		default:
			doomed = append(doomed, c)
		}
	}
	s.mu.Unlock()
	for _, c := range doomed {
		_ = c.Close()
	}
	if closeOwn && !deferUntilResponded(ctx, func() { _ = own.Close() }) {
		_ = own.Close()
	}
}

func (s *Server) closeMemberConns(member domain.MemberID) {
	s.closeConns(func(id connIdentity) bool { return id.member == member })
}

// checkConnIdentity re-reads that the member exists and, on a connection
// that authenticated with an edge device, that the device is not revoked
// and, on a direct or tailnet connection, that its lease has not run out.
func (s *Server) checkConnIdentity(ctx context.Context, id connIdentity) error {
	if _, err := s.memberFor(ctx, id.member); errors.Is(err, errMemberRemoved) {
		return GrantRefused{Err: err}
	} else if err != nil {
		return err
	}
	if id.device == "" {
		return nil
	}
	ids, err := s.identityStore()
	if err != nil {
		return err
	}
	dev, err := ids.GetDevice(ctx, id.device)
	if errors.Is(err, store.ErrNotFound) {
		return GrantRefused{Err: fmt.Errorf("sshd: device %s: %w", id.device, err)}
	}
	if err != nil {
		return fmt.Errorf("sshd: device %s: %w", id.device, err)
	}
	if deviceRefusal(dev) != nil {
		return GrantRefused{Err: fmt.Errorf("sshd: device %s is %s", id.device, dev.Status)}
	}
	if id.direct && leaseRunOut(dev) {
		return GrantRefused{Err: fmt.Errorf("sshd: device %s: the edge last vouched for it at %s", id.device, vouchedAt(dev))}
	}
	return nil
}

// watchDevice closes a connection that authenticated with an edge device
// once the device stops admitting it: revoked or removed by another
// process, such as `aether-server device review`, which cannot reach this
// server's connections, or its lease ran out on a direct or tailnet
// connection. A revocation through this server closes them at once instead.
// A connection whose own request ends its sign-in (markOwnClose) is closed
// once that reply is written, or when the limit from its first mark ends.
func (s *Server) watchDevice(ctx context.Context, id connIdentity, marks *ownClose, abort func()) {
	ticker := time.NewTicker(s.cfg.revalidateInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.checkConnIdentity(ctx, id); err != nil && ctx.Err() == nil {
				slog.Info("sshd: device no longer admitted; closing connection", "member", id.member, "device", id.device, "error", err)
				if cleared, at := marks.pending(); cleared != nil {
					limit := time.NewTimer(time.Until(at.Add(s.cfg.ownCloseLimit)))
					select {
					case <-cleared:
					case <-limit.C:
					case <-ctx.Done():
					}
					limit.Stop()
				}
				abort()
				return
			}
		}
	}
}

// defaultOwnCloseLimit bounds how long a connection whose own request ends
// its sign-in stays open for that request's reply.
const defaultOwnCloseLimit = 5 * time.Second

// ownClose counts a connection's requests that end its own sign-in and
// have not written their reply yet. at is the first mark's time; it is
// never reset.
type ownClose struct {
	mu      sync.Mutex
	at      time.Time
	n       int
	cleared chan struct{}
}

type ownCloseKey struct{}

// markOwnClose marks the caller's connection, when match picks it, until
// this request's reply is written. Call it right before the commit that
// ends the connection's sign-in.
func markOwnClose(ctx context.Context, match func(connIdentity) bool) {
	m, marks := ctx.Value(ownCloseKey{}).(*ownClose)
	slot, inLoop := ctx.Value(afterResponseKey{}).(*afterResponse)
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	if !marks || !inLoop || slot.unmark != nil || !match(id) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.at.IsZero() {
		m.at = time.Now()
	}
	if m.n == 0 {
		m.cleared = make(chan struct{})
	}
	m.n++
	slot.unmark = m.unmark
}

func (m *ownClose) unmark() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.n--
	if m.n == 0 {
		close(m.cleared)
	}
}

// pending returns, while a request is marked, a channel closed once none
// is, and the first mark's time.
func (m *ownClose) pending() (<-chan struct{}, time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.n == 0 {
		return nil, time.Time{}
	}
	return m.cleared, m.at
}
