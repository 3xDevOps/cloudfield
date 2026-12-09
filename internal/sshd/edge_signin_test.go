package sshd

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// signInAs dials as account with no join secret, as `cloudfield link
// <server id>` does, from a new device.
func (e *testEnv) signInAs(t *testing.T, account edgeproto.Account) (protocol.Member, string, error) {
	t.Helper()
	signer := newSigner(t)
	c, banner, err := e.dialEdge(t, grantFor(account, signer, "laptop"), signer, edgeproto.AccountUser(account))
	if err != nil {
		return protocol.Member{}, banner, err
	}
	return serverInfoMember(t, controlClientOn(t, c)), banner, nil
}

// joinedAs is the member account is bound to on e, if any.
func joinedAs(t *testing.T, e *testEnv, account edgeproto.Account) (*domain.Member, bool) {
	t.Helper()
	m, err := identities(t, e).GetMemberByIdentity(context.Background(), account.Provider, account.Subject)
	if errors.Is(err, store.ErrNotFound) {
		return nil, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return m, true
}

// An account an open invitation names joins by signing in, with no
// secret: the server creates the member with the invited role and
// workspaces, uses that one invitation up, and later devices of the
// account are simply the member's.
func TestJoinBySigningIn(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	inv := inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "OCTO", Role: domain.RoleCollaborator,
		Workspaces: []domain.WorkspaceID{e.ws.ID}})
	first, banner, err := e.signInAs(t, octo)
	if err != nil {
		t.Fatalf("invited octo signing in: %v (banner %q)", err, banner)
	}
	m, ok := joinedAs(t, e, octo)
	if !ok || m.Role != domain.RoleCollaborator || first.ID != string(m.ID) || first.Role != string(domain.RoleCollaborator) {
		t.Fatalf("octo joined as %+v, bound to %+v", first, m)
	}
	if got, gerr := e.db.GetMember(context.Background(), m.ID); gerr != nil || !got.Access.Granted[e.ws.ID] {
		t.Fatalf("octo's access = %+v, %v; want the invited workspace granted", got, gerr)
	}
	if open, _ := identities(t, e).ListInvitations(context.Background()); len(open) != 0 {
		t.Fatalf("invitation %s still open after the join: %+v", inv.ID, open)
	}
	second, banner, err := e.signInAs(t, octo)
	if err != nil || second.ID != first.ID {
		t.Fatalf("octo's second device = %+v, %v (banner %q); want member %s", second, err, banner, first.ID)
	}
	if devs, _ := identities(t, e).ListDevices(context.Background(), m.ID); len(devs) != 2 {
		t.Fatalf("octo's devices = %d, want 2", len(devs))
	}
}

// By verified email too, and with an email the server has seen only on
// this account.
func TestJoinBySigningInWithEmail(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	inviteAccount(t, e, domain.Invitation{Email: "Octo@Example.com", Role: domain.RoleViewer})
	account := octo
	account.Email = "octo@example.com"
	if _, banner, err := e.signInAs(t, account); err != nil {
		t.Fatalf("octo by email: %v (banner %q)", err, banner)
	}
	if m, ok := joinedAs(t, e, account); !ok || m.Role != domain.RoleViewer {
		t.Fatalf("octo by email joined as %+v", m)
	}
}

// Of two open invitations an account matches, signing in accepts the
// newest and uses up only that one.
func TestJoinBySigningInTakesTheNewestInvitation(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	account := octo
	account.Email = "octo@example.com"
	older := inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleViewer,
		CreatedAt: time.Now().Add(-time.Hour)})
	inviteAccount(t, e, domain.Invitation{Email: "octo@example.com", Role: domain.RoleCollaborator})
	if _, banner, err := e.signInAs(t, account); err != nil {
		t.Fatalf("octo: %v (banner %q)", err, banner)
	}
	if m, ok := joinedAs(t, e, account); !ok || m.Role != domain.RoleCollaborator {
		t.Fatalf("octo joined as %+v, want the newest invitation's collaborator", m)
	}
	if open, _ := identities(t, e).ListInvitations(context.Background()); len(open) != 1 || open[0].ID != older.ID {
		t.Fatalf("open invitations = %+v, want only the older %s", open, older.ID)
	}
}

// An account that stops being a member's, removed with its member,
// unlinked from it or deleted at the edge, does not join again by signing
// in through an invitation left open from before: here the older of two
// octo matched. A link of octo to another member stays open, since it
// takes its secret.
func TestNoJoinBySigningInAfterRemoval(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		remove func(t *testing.T, e *testEnv, m domain.MemberID) error
	}{
		{name: "member removed", remove: func(t *testing.T, e *testEnv, m domain.MemberID) error {
			return controlClient(t, e).Call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: string(m)}, nil)
		}},
		{name: "account unlinked", remove: func(t *testing.T, e *testEnv, m domain.MemberID) error {
			return controlClient(t, e).Call(protocol.MethodMemberIdentityRemove,
				protocol.MemberIdentityRemoveParams{MemberID: string(m), Provider: octo.Provider, Subject: octo.Subject}, nil)
		}},
		{name: "account deleted at the edge", remove: func(_ *testing.T, e *testEnv, _ domain.MemberID) error {
			return e.srv.EdgeAccountDeleted(context.Background(), octo.Provider, octo.Subject)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			asSuperAdmin(t, e)
			ctx := context.Background()
			inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleViewer,
				CreatedAt: time.Now().Add(-time.Hour)})
			inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
			if _, banner, err := e.signInAs(t, octo); err != nil {
				t.Fatalf("invited octo: %v (banner %q)", err, banner)
			}
			m, ok := joinedAs(t, e, octo)
			if !ok {
				t.Fatal("octo did not join")
			}
			link := inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Member: e.member.ID})
			if err := tc.remove(t, e, m.ID); err != nil {
				t.Fatal(err)
			}
			if open, _ := identities(t, e).ListInvitations(ctx); len(open) != 1 || open[0].ID != link.ID {
				t.Fatalf("open invitations = %+v, want only the account link %s", open, link.ID)
			}
			_, banner, err := e.signInAs(t, octo)
			if r, ok := edgeproto.ParseRefusedBanner(banner); err == nil || !ok || r.Kind != edgeproto.RefusedInvitationNeedsLink {
				t.Fatalf("octo signing in again = %v, banner %q; want %s", err, banner, edgeproto.RefusedInvitationNeedsLink)
			}
		})
	}
}

// An account the server let go joins again only by an invitation's link,
// whatever login or email the invitation names; the link still joins it.
func TestLetGoAccountJoinsOnlyByLink(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		remove func(t *testing.T, e *testEnv, m domain.MemberID) error
	}{
		{name: "member removed", remove: func(t *testing.T, e *testEnv, m domain.MemberID) error {
			return controlClient(t, e).Call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: string(m)}, nil)
		}},
		{name: "account unlinked", remove: func(t *testing.T, e *testEnv, m domain.MemberID) error {
			return controlClient(t, e).Call(protocol.MethodMemberIdentityRemove,
				protocol.MemberIdentityRemoveParams{MemberID: string(m), Provider: octo.Provider, Subject: octo.Subject}, nil)
		}},
		{name: "account deleted at the edge", remove: func(_ *testing.T, e *testEnv, _ domain.MemberID) error {
			return e.srv.EdgeAccountDeleted(context.Background(), octo.Provider, octo.Subject)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			asSuperAdmin(t, e)
			inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleViewer})
			if _, banner, err := e.signInAs(t, octo); err != nil {
				t.Fatalf("invited octo: %v (banner %q)", err, banner)
			}
			m, ok := joinedAs(t, e, octo)
			if !ok {
				t.Fatal("octo did not join")
			}
			if err := tc.remove(t, e, m.ID); err != nil {
				t.Fatal(err)
			}
			renamed := octo
			renamed.Login, renamed.Email = "octo-new", "octo-new@example.com"
			inviteAccount(t, e, domain.Invitation{Provider: "github", Email: renamed.Email, Role: domain.RoleCollaborator})
			_, banner, err := e.signInAs(t, renamed)
			if r, ok := edgeproto.ParseRefusedBanner(banner); err == nil || !ok || r.Kind != edgeproto.RefusedInvitationNeedsLink {
				t.Fatalf("octo signing in again as %s = %v, banner %q; want %s", renamed.Email, err, banner, edgeproto.RefusedInvitationNeedsLink)
			}
			signer := newSigner(t)
			c, banner, err := e.dialEdge(t, grantFor(renamed, signer, "laptop"), signer, e.edgeUser(t, renamed))
			if err != nil {
				t.Fatalf("octo joining by the link: %v (banner %q)", err, banner)
			}
			if got := serverInfoMember(t, controlClientOn(t, c)); got.Role != string(domain.RoleCollaborator) {
				t.Fatalf("octo joined by the link as %+v", got)
			}
			if removed, err := identities(t, e).AccountRemoved(context.Background(), octo.Provider, octo.Subject); err != nil || removed {
				t.Fatalf("account still let go after joining by the link = %v, %v", removed, err)
			}
		})
	}
}

// Signing in joins only through an open invitation that names the
// account now: an expired, revoked or used one, a login not confirmed
// within a day, or no invitation at all is refused as before, and records
// nothing.
func TestJoinBySigningInRefusals(t *testing.T) {
	t.Parallel()
	someone := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "7007", Login: "someone",
		Email: "octo@example.com", IdentityAt: time.Now()}
	stale := octo
	stale.IdentityAt = time.Now().Add(-edgeproto.IdentityMaxAge - time.Minute)
	for _, tc := range []struct {
		name    string
		account edgeproto.Account
		setup   func(t *testing.T, e *testEnv)
	}{
		{name: "expired", setup: func(t *testing.T, e *testEnv) {
			inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleViewer, ExpiresAt: time.Now().Add(-time.Minute)})
		}},
		{name: "revoked", setup: func(t *testing.T, e *testEnv) {
			inv := inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleViewer})
			if err := identities(t, e).DeleteInvitation(context.Background(), inv.ID); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "used by another account", setup: func(t *testing.T, e *testEnv) {
			inviteAccount(t, e, domain.Invitation{Email: "octo@example.com", Role: domain.RoleViewer})
			if _, banner, err := e.signInAs(t, someone); err != nil {
				t.Fatalf("someone, who held the email first: %v (banner %q)", err, banner)
			}
		}},
		{name: "identity not confirmed within a day", account: stale, setup: func(t *testing.T, e *testEnv) {
			inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleViewer})
		}},
		{name: "not invited", setup: func(t *testing.T, e *testEnv) {
			inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "someone-else", Role: domain.RoleViewer})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			tc.setup(t, e)
			account := octo
			account.Email = "octo@example.com"
			if tc.account.Subject != "" {
				account = tc.account
			}
			ctx := context.Background()
			open, _ := identities(t, e).ListInvitations(ctx)
			devices, _ := identities(t, e).ListDevices(ctx, "")
			_, banner, err := e.signInAs(t, account)
			if r, ok := edgeproto.ParseRefusedBanner(banner); err == nil || !ok || r.Kind != edgeproto.RefusedNotMember {
				t.Fatalf("signing in = %v, banner %q; want %s", err, banner, edgeproto.RefusedNotMember)
			}
			if m, ok := joinedAs(t, e, account); ok {
				t.Fatalf("refused account bound to %+v", m)
			}
			if left, _ := identities(t, e).ListInvitations(ctx); len(left) != len(open) {
				t.Fatalf("invitations after the refusal = %+v; want %+v", left, open)
			}
			if after, _ := identities(t, e).ListDevices(ctx, ""); len(after) != len(devices) {
				t.Fatalf("devices after the refusal = %d; want %d", len(after), len(devices))
			}
		})
	}
}

// The directory the server pushes marks the invitations an account joins
// by signing in, those that add a member, and not a link to an existing
// member, nor one whose login the server has recorded on a GitHub account,
// so the edge offers Join only where it works.
func TestDirectoryMarksInvitationsJoinedBySigningIn(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	if err := identities(t, e).BindIdentity(ctx, &domain.Identity{Member: e.member.ID, Provider: "github", Subject: "4242", Login: "rook"}); err != nil {
		t.Fatal(err)
	}
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "dana", Role: domain.RoleViewer})
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Member: e.member.ID})
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "rook", Role: domain.RoleViewer})
	entries, err := e.srv.EdgeDirectory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, en := range entries {
		if en.Kind == edgeproto.EntryInvitation {
			got[en.Login] = en.JoinBySignIn
		}
	}
	if want := map[string]bool{"dana": true, "octo": false, "rook": false}; !maps.Equal(got, want) {
		t.Fatalf("invitations joined by signing in = %v, want %v", got, want)
	}
}

// An invitation that binds an account to an existing member, from
// `cloudfield member link --github`, takes its link's secret: signing in
// alone binds nothing.
func TestAccountLinkNeedsItsSecret(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Member: e.member.ID})
	_, banner, err := e.signInAs(t, octo)
	if r, ok := edgeproto.ParseRefusedBanner(banner); err == nil || !ok || r.Kind != edgeproto.RefusedInvitationNeedsLink {
		t.Fatalf("signing in for an account link = %v, banner %q; want %s", err, banner, edgeproto.RefusedInvitationNeedsLink)
	}
	if m, ok := joinedAs(t, e, octo); ok {
		t.Fatalf("an account link bound octo to %+v without its secret", m)
	}
	e.mustDialEdge(t, octo, newSigner(t), "laptop")
	if m, ok := joinedAs(t, e, octo); !ok || m.ID != e.member.ID {
		t.Fatalf("with its secret the link bound octo to %+v, want %s", m, e.member.ID)
	}
}

// A super admin's open link of an account to a member takes its secret even
// beside an invitation that adds a member for the same login: signing in
// alone joins neither, the directory marks neither, and the link's secret
// binds the account to the member the link names. A member's link of a
// login to their own member does not hold up that invitation.
func TestAccountLinkNeedsItsSecretBesideAnInvitationThatAddsAMember(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	marked := func(t *testing.T, e *testEnv) bool {
		t.Helper()
		entries, err := e.srv.EdgeDirectory(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(entries, func(en edgeproto.DirectoryEntry) bool {
			return en.Kind == edgeproto.EntryInvitation && en.JoinBySignIn
		})
	}
	t.Run("a super admin's link to another member", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, nil)
		asSuperAdmin(t, e)
		_, xavier := addMember(t, e, "Xavier", domain.RoleCollaborator, false)
		inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Member: xavier.ID})
		inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "OCTO", Role: domain.RoleViewer})
		if marked(t, e) {
			t.Fatal("the directory marks an invitation joined by signing in beside an open link")
		}
		_, banner, err := e.signInAs(t, octo)
		if r, ok := edgeproto.ParseRefusedBanner(banner); err == nil || !ok || r.Kind != edgeproto.RefusedInvitationNeedsLink {
			t.Fatalf("signing in beside an account link = %v, banner %q; want %s", err, banner, edgeproto.RefusedInvitationNeedsLink)
		}
		if m, ok := joinedAs(t, e, octo); ok {
			t.Fatalf("signing in alone joined octo as %+v", m)
		}
		e.mustDialEdge(t, octo, newSigner(t), "laptop")
		if m, ok := joinedAs(t, e, octo); !ok || m.ID != xavier.ID {
			t.Fatalf("with its secret the link bound octo to %+v, want %s", m, xavier.ID)
		}
	})
	t.Run("a member's link to their own member", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, nil)
		_, vic := addMember(t, e, "Vic", domain.RoleViewer, false)
		inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Member: vic.ID, CreatedBy: vic.ID})
		inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleViewer})
		if !marked(t, e) {
			t.Fatal("a member's own link unmarked the invitation that adds octo")
		}
		if _, banner, err := e.signInAs(t, octo); err != nil {
			t.Fatalf("invited octo: %v (banner %q)", err, banner)
		}
		if m, ok := joinedAs(t, e, octo); !ok || m.ID == vic.ID {
			t.Fatalf("signing in joined octo as %+v, want a new member", m)
		}
	})
}

// A login the server has recorded on a GitHub account pins an invitation
// for that login to the account: here GitHub user 1001 signed in as octo
// before its account was unlinked from a member. Another account that
// holds the login octo now needs the link, and so does 1001, an account
// the server let go; the link joins 1001.
func TestJoinBySigningInKeepsALoginToTheAccountTheServerKnows(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	ids := identities(t, e)
	xavier := &domain.Member{DisplayName: "Xavier", Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := storetest.GitHubMember(ctx, e.db, xavier, newSigner(t).PublicKey()); err != nil {
		t.Fatal(err)
	}
	if err := ids.BindIdentity(ctx, &domain.Identity{Member: xavier.ID, Provider: octo.Provider, Subject: octo.Subject, Login: octo.Login}); err != nil {
		t.Fatal(err)
	}
	if err := ids.RegisterDevice(ctx, &domain.Device{Member: xavier.ID, Provider: octo.Provider, Subject: octo.Subject, Login: octo.Login,
		Label: "old-laptop", Credential: edgeproto.DeviceKeyLine(newSigner(t).PublicKey()), Status: domain.DeviceRegistered}); err != nil {
		t.Fatal(err)
	}
	if _, err := ids.UnlinkIdentity(ctx, xavier.ID, octo.Provider, octo.Subject); err != nil {
		t.Fatal(err)
	}
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleViewer})

	renamed := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "7007", Login: "octo", IdentityAt: time.Now()}
	_, banner, err := e.signInAs(t, renamed)
	if r, ok := edgeproto.ParseRefusedBanner(banner); err == nil || !ok || r.Kind != edgeproto.RefusedInvitationNeedsLink {
		t.Fatalf("another account named octo = %v, banner %q; want %s", err, banner, edgeproto.RefusedInvitationNeedsLink)
	}
	if m, ok := joinedAs(t, e, renamed); ok {
		t.Fatalf("another account named octo bound to %+v", m)
	}
	if _, banner, err = e.signInAs(t, octo); err == nil {
		t.Fatalf("octo, unlinked, joined by signing in (banner %q)", banner)
	}
	signer := newSigner(t)
	if _, banner, err = e.dialEdge(t, grantFor(octo, signer, "laptop"), signer, e.edgeUser(t, octo)); err != nil {
		t.Fatalf("octo, the account the server knows, by the link: %v (banner %q)", err, banner)
	}
	if m, ok := joinedAs(t, e, octo); !ok || m.Role != domain.RoleViewer || m.ID == xavier.ID {
		t.Fatalf("octo joined as %+v, want a new viewer", m)
	}
}
