package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	edgeagent "github.com/3xDevOps/cloudfield/internal/edge/agent"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/server"
	"github.com/3xDevOps/cloudfield/internal/sshd"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const memberUsage = `usage: cloudfield-server member role <member-id> <viewer|collaborator|admin|super_admin> [--config <file>]
       cloudfield-server member link <member-id> --github <login> [--config <file>]`

func memberCmd(args []string) error {
	if len(args) < 2 || (args[0] != "role" && args[0] != "link") {
		return errors.New(named(memberUsage))
	}
	sub, id, args := args[0], domain.MemberID(args[1]), args[2:]
	var role domain.Role
	var github *string
	var extra func(*flag.FlagSet)
	if sub == "role" {
		if len(args) == 0 {
			return errors.New(named(memberUsage))
		}
		role, args = domain.Role(args[0]), args[1:]
	} else {
		extra = func(fs *flag.FlagSet) {
			github = fs.String("github", "", "the GitHub login that binds to the member when it signs in through the printed link")
		}
	}
	o, configPath, rest, err := loadOptions("member "+sub, args, extra)
	if err != nil {
		return err
	}
	if len(rest) != 0 || (sub == "link" && *github == "") {
		return errors.New(named(memberUsage))
	}
	var origin, sid string
	if sub == "link" {
		if origin, sid, err = linkEdge(*o.dataDir, string(*o.edgeURL), configPath); err != nil {
			return err
		}
	}
	db, err := store.Open(server.StorePath(*o.dataDir))
	if err != nil {
		return err
	}
	defer db.Close() //nolint:errcheck // every change is committed before Close
	if sub == "link" {
		return memberLink(context.Background(), os.Stdout, db, id, *github, origin, sid)
	}
	return memberRole(context.Background(), os.Stdout, db, id, role)
}

// linkEdge is the edge origin and server id a join link names. It refuses
// while the edge is off or has not recorded this server, when no sign-in
// through it reaches the server.
func linkEdge(dataDir, edgeURL, configPath string) (string, string, error) {
	if edgeURL == "" {
		return "", "", fmt.Errorf("the edge is off: edge-url is empty in %s; turn it on with:\n  %s%s config set edge-url %s%s",
			configPath, sudoPrefix(), selfupdate.ServerCommand(), edgeagent.DefaultURL, configFlag(configPath))
	}
	origin, err := edgeproto.Origin(edgeURL)
	if err != nil {
		return "", "", err
	}
	id, err := serverID(dataDir)
	if err != nil {
		return "", "", err
	}
	state, err := edgeagent.OpenState(dataDir).EdgeState(id)
	if err != nil {
		return "", "", err
	}
	if state == edgeproto.StateUnclaimed {
		return "", "", fmt.Errorf("the edge has not recorded this server yet, so nobody can sign in through it; claim it first: %s%s edge claim-code --admin <member-id>%s",
			sudoPrefix(), selfupdate.ServerCommand(), configFlag(configPath))
	}
	return origin, id, nil
}

// memberLink names a GitHub login to bind to member id, as cfd member link
// --github does for the caller's own member. An identity is bound by the
// account's numeric GitHub id, which a login does not give, and a login can
// be renamed and then taken by someone else; so the account binds only when
// it signs in through the printed join link and its device is then
// approved. A new link replaces the member's open one.
func memberLink(ctx context.Context, w io.Writer, db *store.DB, id domain.MemberID, login, edgeOrigin, serverID string) error {
	m, err := db.GetMember(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("no member %s: %w", id, err)
	}
	if err != nil {
		return err
	}
	if m.Pending {
		return fmt.Errorf("member %s (%s) is pending; approve them first: cloudfield member approve %s", m.DisplayName, m.ID, m.ID)
	}
	inv := &domain.Invitation{Provider: edgeproto.ProviderGitHub, Login: strings.TrimSpace(login), Member: id, CreatedBy: id,
		ExpiresAt: time.Now().UTC().Add(edgeproto.InvitationTTL)}
	entry := edgeproto.DirectoryEntry{Kind: edgeproto.EntryInvitation, Provider: inv.Provider, Login: inv.Login,
		Role: string(m.Role), ExpiresAt: inv.ExpiresAt}
	if err := entry.Validate(); err != nil {
		return fmt.Errorf("--github %q: %w", login, err)
	}
	if err := sshd.DirectoryRoom(ctx, db, db, id); err != nil {
		return err
	}
	secret := edgeproto.NewJoinSecret()
	inv.SecretHash = edgeproto.HashToken(secret)
	if err := db.CreateInvitation(ctx, inv); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "join link: %s\n", edgeproto.JoinLink(edgeOrigin, serverID, string(inv.ID), secret))
	_, _ = fmt.Fprintf(w, "github:%s can link to %s (%s) until %s: the link works once the running server has sent it to the edge, within about a minute; "+
		"open it on a device signed in with that account, then approve that device from the member's other sign-in, a super admin's, or here: sudo %s device review\n",
		inv.Login, m.DisplayName, m.ID, inv.ExpiresAt.Format(time.RFC3339), selfupdate.ServerCommand())
	return nil
}

// memberRole sets a member's role with the store's SetMemberRole, as
// member.role does over RPC. The server reads roles on every call, so it
// applies at once.
func memberRole(ctx context.Context, w io.Writer, db *store.DB, id domain.MemberID, role domain.Role) error {
	if !role.Valid() {
		return fmt.Errorf("unknown role %q; want viewer, collaborator, admin, or super_admin", role)
	}
	m, err := db.GetMember(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("no member %s: %w", id, err)
	}
	if err != nil {
		return err
	}
	was, err := db.SetMemberRole(ctx, id, role, "")
	var owns *store.OwnsWorkspacesError
	switch {
	case errors.Is(err, store.ErrLastSuperAdmin):
		return fmt.Errorf("refusing to demote the last approved super admin %s (%s); make another member super admin first", m.DisplayName, m.ID)
	case errors.As(err, &owns):
		return fmt.Errorf("refusing to demote %s (%s) to %s while they own workspaces %s; give each a new owner first: cloudfield workspace owner <workspace> <member-id>",
			m.DisplayName, m.ID, role, strings.Join(owns.Workspaces, ", "))
	case err != nil:
		return err
	}
	_, _ = fmt.Fprintf(w, "%s (%s) is %s, was %s\n", m.DisplayName, m.ID, role, was)
	// As member.role does, before a role given back could bring back a
	// choice. A running server notes each on its session's timeline at the
	// session's next read or request.
	if err := scheduler.EndLostAutoAllow(ctx, db, nil); err != nil {
		return fmt.Errorf("%s (%s) is %s, but %w", m.DisplayName, m.ID, role, err)
	}
	return nil
}
