package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/attribution"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeagent "github.com/cloudfield-ai/cloudfield/internal/edge/agent"
	edgeclient "github.com/cloudfield-ai/cloudfield/internal/edge/client"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/reachability"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/server"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
	"github.com/cloudfield-ai/cloudfield/internal/serverunit"
	"github.com/cloudfield-ai/cloudfield/internal/shellquote"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"golang.org/x/crypto/ssh"
)

const edgeUsage = "usage: cloudfield-server edge <status|claim-code [--admin <member id>]|trust|move <address>|leave> [--config <file>]"

const showServerPublicKeyFlag = "show-server-public-key"

func serviceLogNext() string {
	return "next\tsudo systemctl status " + serverunit.RestartName() + "; sudo journalctl -u cloudfield-server -n 50 --no-pager"
}

// edgeURLValue is the edge-url option: an edge URL, or empty for no edge.
// Validating it as a flag makes `config set` and the config file refuse a
// URL the agent would refuse at startup.
type edgeURLValue string

func (v *edgeURLValue) String() string { return string(*v) }

func (v *edgeURLValue) Set(s string) error {
	if s != "" {
		if _, err := edgeproto.Origin(s); err != nil {
			return err
		}
	}
	*v = edgeURLValue(s)
	return nil
}

// loadOptions parses args as serve options over the config file, so the
// edge and device commands act on the data directory and edge the service
// uses, whatever retired options the unit still passes. extra, when set,
// declares the command's own flags.
func loadOptions(name string, args []string, extra func(*flag.FlagSet)) (*serveOptions, string, []string, error) {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	configPath := fs.String("config", serversetup.DefaultConfigPath, "options file to read")
	o := serveFlags(fs)
	serversetup.IgnoreRetired(fs)
	if extra != nil {
		extra(fs)
	}
	if err := fs.Parse(args); err != nil {
		return nil, "", nil, err
	}
	config, _, err := applyConfigFile(fs, *configPath, *configPath == serversetup.DefaultConfigPath)
	if err != nil {
		return nil, "", nil, err
	}
	if err := server.CheckDataDir(hostRoot, *o.dataDir, *configPath); err != nil {
		return nil, "", nil, err
	}
	o.config = config
	return o, *configPath, fs.Args(), nil
}

func edgeCmd(args []string) error {
	if len(args) == 0 {
		return errors.New(named(edgeUsage))
	}
	sub, args := args[0], args[1:]
	var target string
	if sub == "move" {
		if len(args) == 0 || strings.HasPrefix(args[0], "-") {
			return errors.New(named(edgeUsage))
		}
		target, args = args[0], args[1:]
	}
	var admin *string
	var showKey *bool
	var extra func(*flag.FlagSet)
	switch sub {
	case "status":
		extra = func(fs *flag.FlagSet) {
			showKey = fs.Bool(showServerPublicKeyFlag, false, "also print the server's Ed25519 public key, as unpadded base64url")
		}
	case "claim-code":
		extra = func(fs *flag.FlagSet) {
			admin = fs.String("admin", "", "the id of an existing admin member the claim binds the claiming account to, to restore an admin who can no longer reach the server")
		}
	}
	o, configPath, rest, err := loadOptions("edge "+sub, args, extra)
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return errors.New(named(edgeUsage))
	}
	edgeURL := string(*o.edgeURL)
	if edgeURL == "" && sub == "move" {
		// A flag that empties edge-url is an override, not an edge turned off.
		if err := configGives(configPath, o.config, edgeURL, *o.dataDir); err != nil {
			return err
		}
	}
	if edgeURL == "" {
		return fmt.Errorf("the edge is off: edge-url is empty in %s; turn it on with:\n  %s%s config set edge-url %s%s",
			configPath, sudoPrefix(), selfupdate.ServerCommand(), edgeagent.DefaultURL, configFlag(configPath))
	}
	switch sub {
	case "status":
		err := edgeStatus(os.Stdout, *o.dataDir, edgeURL, configPath, *o.provisioningFile != "", *showKey, time.Now())
		_, statErr := os.Stat(reachability.DefaultTailscaledSocket)
		return errors.Join(err, printWithoutSignIn(os.Stdout, *o.dataDir, *o.tailnetSignIn && statErr == nil))
	case "claim-code":
		if *o.provisioningFile != "" {
			return fmt.Errorf("this server takes its owner from the owner statement in %s (provisioning-file in %s), so it has no claim codes; see why it has no owner with:\n  %s%s edge status%s",
				*o.provisioningFile, configPath, sudoPrefix(), selfupdate.ServerCommand(), configFlag(configPath))
		}
		return edgeClaimCode(os.Stdout, *o.dataDir, edgeURL, domain.MemberID(*admin))
	case "trust":
		return edgeTrust(os.Stdout, os.Stdin, *o.dataDir, edgeURL)
	case "move":
		return edgeMove(os.Stdout, *o.dataDir, edgeURL, target, configPath, o.config)
	case "leave":
		return edgeLeave(os.Stdout, *o.dataDir, edgeURL, configPath, leaveWait)
	default:
		return fmt.Errorf("unknown edge command %q (want status, claim-code, trust, move, or leave)", sub)
	}
}

func serverID(dataDir string) (string, error) {
	hostKey, err := sshd.LoadOrCreateHostKey(server.HostKeyPath(dataDir))
	if err != nil {
		return "", err
	}
	return edgeproto.ServerID(hostKey.PublicKey()), nil
}

func describeAccount(a edgeproto.Account) string {
	name := a.Login
	if name == "" {
		name = a.Email
	}
	return fmt.Sprintf("%s %s (subject %s)", a.Provider, name, a.Subject)
}

// errNotConnected makes edge status exit 3, as systemctl status does for a
// unit that is not active, so a script can wait for the connection and
// still tell it from an error.
var errNotConnected = errors.New("the server is not connected to the edge")

func edgeStatus(w io.Writer, dataDir, edgeURL, configPath string, provisioned, showKey bool, now time.Time) error {
	hostKey, err := sshd.LoadOrCreateHostKey(server.HostKeyPath(dataDir))
	if err != nil {
		return err
	}
	id := edgeproto.ServerID(hostKey.PublicKey())
	var publicKey ed25519.PublicKey
	if showKey {
		if key, ok := hostKey.PublicKey().(ssh.CryptoPublicKey); ok {
			publicKey, _ = key.CryptoPublicKey().(ed25519.PublicKey)
		}
		if publicKey == nil {
			return fmt.Errorf("--show-server-public-key needs an Ed25519 host key; this server's host key is %s", hostKey.PublicKey().Type())
		}
	}
	origin, err := edgeproto.Origin(edgeURL)
	if err != nil {
		return err
	}
	state := edgeagent.OpenState(dataDir)
	pinned, err := state.PinnedKey()
	if err != nil {
		return err
	}
	owner, err := state.Owner()
	if err != nil {
		return err
	}
	claim, hasClaim, err := state.ClaimCode()
	if err != nil {
		return err
	}
	status, ran, err := state.Status()
	if err != nil {
		return err
	}
	firstOwner, _, err := state.FirstOwnerUse()
	if err != nil {
		return err
	}
	notices, noticesErr := state.Notices(id)

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintf(tw, "edge\t%s\n", edgeURL)
	_, _ = fmt.Fprintf(tw, "server id\t%s\n", id)
	if showKey {
		_, _ = fmt.Fprintf(tw, "server public key\t%s\n", base64.RawURLEncoding.EncodeToString(publicKey))
	}
	if edgeagent.IsDSA(hostKey.PublicKey()) {
		_, _ = fmt.Fprintf(tw, "signing\tthis server's host key is DSA, so its messages to the edge are not signed; signing them needs an Ed25519, ECDSA or RSA host key, and Cloudfield does not change %s\n",
			server.HostKeyPath(dataDir))
	}
	stale := status.Stale(now)
	notice, noticed := notices.For(origin)
	_, noticedThere := notices.For(status.Edge)
	elsewhere := status.Edge != "" && !sameOrigin(status.Edge, origin)
	cmds := serverCommands(configPath)
	switch {
	case elsewhere && noticed:
		// Restarting would take the server to an address that is leaving
		// too, whatever the notices say of the address it is at.
		at := "the running server is at"
		if !status.Connected || stale != nil {
			at = "the server last dialed"
		}
		line := edgeagent.NoticeLine(notice, cmds.Server("edge move "+shellquote.Quote(notice.Replacement))+", then "+cmds.Restart)
		if notices.FirstUse {
			line += firstUse
		}
		_, _ = fmt.Fprintf(tw, "running\t%s %s; edge-url names %s, but %s\n", at, status.Edge, origin, line)
	case status.Connected && stale == nil && elsewhere:
		_, _ = fmt.Fprintf(tw, "running\tthe running server is at %s; restart to apply edge-url: %s\n", status.Edge, cmds.Restart)
	case elsewhere && (noticed || noticedThere):
		_, _ = fmt.Fprintf(tw, "running\tthe server last dialed %s; restart to apply edge-url: %s\n", status.Edge, cmds.Restart)
	case noticesErr != nil:
		_, _ = fmt.Fprintf(tw, "notices\tunreadable, so none is shown: %s\n", noticesErr)
	case noticed:
		line := edgeagent.NoticeLine(notice, cmds.Server("edge move "+shellquote.Quote(notice.Replacement)))
		if notices.FirstUse {
			line += firstUse
		}
		_, _ = fmt.Fprintf(tw, "retiring\t%s\n", line)
	}
	_, _ = fmt.Fprintf(tw, "connector\t%s  (add it to a supported MCP client; get a code: cloudfield mcp)\n", origin+edgeproto.MCPPath(id))
	if status.Connected && stale == nil && status.Protocol >= edgeproto.VersionUniversalMCP {
		_, _ = fmt.Fprintf(tw, "universal\t%s  (the connector URL for members with a GitHub account linked; cloudfield mcp prints each member's)\n",
			origin+edgeproto.PathUniversalMCP)
	}
	if r := status.Regional; status.Connected && stale == nil && r != nil {
		chosen := "none: the edge answered fastest"
		if r.Relay != "" {
			chosen = r.Relay + " answered fastest"
		}
		times := make([]string, 0, len(r.Times))
		for _, t := range r.Times {
			name := t.Origin
			if name == status.Edge {
				name = "edge"
			}
			if t.Error != "" {
				times = append(times, name+": "+t.Error)
			} else {
				times = append(times, name+" "+t.Took.Round(100*time.Microsecond).String())
			}
		}
		_, _ = fmt.Fprintf(tw, "regional\t%s (%s), measured %s ago\n", chosen, strings.Join(times, ", "), now.Sub(r.At).Round(time.Second))
	}
	if pinned != nil {
		_, _ = fmt.Fprintf(tw, "edge key\t%s\n", edgeproto.EdgeKeyFingerprint(pinned))
		since, frames, serr := state.Signs(pinned)
		switch {
		case serr != nil:
			_, _ = fmt.Fprintf(tw, "key proof\tunreadable: %s; the server refuses every connection until edge trust removes it\n", serr)
		case since.IsZero():
			_, _ = fmt.Fprintln(tw, "key proof\tnone recorded; a connection without it is accepted")
		case !frames.IsZero():
			_, _ = fmt.Fprintf(tw, "key proof\tfirst on %s; control messages signed since %s; a connection with unsigned ones is refused\n",
				since.Format(time.DateOnly), frames.Format(time.DateOnly))
		default:
			_, _ = fmt.Fprintf(tw, "key proof\tfirst on %s; a connection without it is refused\n", since.Format(time.DateOnly))
		}
	} else {
		_, _ = fmt.Fprintln(tw, "edge key\tnot pinned yet; the server pins it when it first connects")
	}
	switch {
	case owner != nil:
		_, _ = fmt.Fprintf(tw, "owner\t%s\n", describeAccount(*owner))
	case provisioned && firstOwner.Taken:
		_, _ = fmt.Fprintf(tw, "owner\tnone; the server took its first owner from owner statement %s, and a statement is good once\n", firstOwner.StatementID)
	case provisioned && status.FirstOwnerRefusal != "":
		_, _ = fmt.Fprintf(tw, "owner\tnone; the owner statement in provisioning-file was not taken: %s\n", status.FirstOwnerRefusal)
	case provisioned:
		_, _ = fmt.Fprintln(tw, "owner\tnone; the server takes it from the owner statement in provisioning-file when it connects to the edge")
	case hasClaim && claim.Usable(now):
		_, _ = fmt.Fprintf(tw, "owner\tnone; claim code %s, %d attempts left\n", validFor(claim.ExpiresAt, now), claim.AttemptsLeft)
	default:
		_, _ = fmt.Fprintln(tw, "owner\tnone; get a claim code with `"+selfupdate.ServerCommand()+" edge claim-code`")
	}
	switch {
	case !ran:
		_, _ = fmt.Fprintf(tw, "connection\tnever connected: no server using %s has recorded an attempt to reach the edge\n", dataDir)
		_, _ = fmt.Fprintln(tw, "why\tthe service is not running, is still starting, exits during startup, or started before edge-url was set and needs a restart")
		_, _ = fmt.Fprintln(tw, serviceLogNext())
	case stale != nil:
		_, _ = fmt.Fprintf(tw, "connection\tstale: reported connected since %s, but %v\n", status.Since.Local().Format(time.DateTime), stale)
		_, _ = fmt.Fprintln(tw, serviceLogNext())
	case status.Connected && status.Heartbeat.IsZero():
		_, _ = fmt.Fprintf(tw, "connection\tconnected since %s, unchecked: the running server records no heartbeat, so it predates this version\n",
			status.Since.Local().Format(time.DateTime))
		_, _ = fmt.Fprintln(tw, "next\tsudo systemctl restart "+serverunit.RestartName())
	case status.Connected:
		_, _ = fmt.Fprintf(tw, "connection\tconnected since %s; the edge last answered %s ago\n",
			status.Since.Local().Format(time.DateTime), now.Sub(status.Heartbeat).Round(time.Second))
	default:
		_, _ = fmt.Fprintf(tw, "connection\tdisconnected since %s: %s\n", status.Since.Local().Format(time.DateTime), status.Error)
	}
	if ran {
		_, _ = fmt.Fprintln(tw, "measures\tthe server->edge control connection; it does not prove clients can reach the server")
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if !status.Connected || stale != nil {
		return errNotConnected
	}
	return nil
}

// printWithoutSignIn lists the members without a GitHub account, as the
// server logs them at start, each with the command that links it one:
// those who cannot sign in, those who sign in by a tailnet login alone, and
// those a tailnet login left pending. tailnet is whether the server signs
// members in by tailnet login.
func printWithoutSignIn(w io.Writer, dataDir string, tailnet bool) error {
	db, err := store.OpenReadOnly(server.StorePath(dataDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer db.Close() //nolint:errcheck // opened for reading
	gaps, err := sshd.MemberSignInGaps(context.Background(), db, memberRoles{db}, tailnet)
	if err != nil {
		return err
	}
	for _, list := range []struct {
		title   string
		members []*domain.Member
	}{
		{"cannot sign in, with no GitHub account linked; link each one, which keeps their sessions:", gaps.Locked},
		{"sign in by a tailnet login alone, which a later release stops accepting; link each a GitHub account, " +
			"or they run cloudfield member link --github <login> themselves:", gaps.TailnetOnly},
		{"never admitted, kept because they own something: a GitHub account linked to each admits it, or remove it with cloudfield member remove <member-id>:", gaps.Pending},
	} {
		if len(list.members) == 0 {
			continue
		}
		_, _ = fmt.Fprintln(w, "\n"+list.title)
		for _, m := range list.members {
			_, _ = fmt.Fprintf(w, "  %s (%s): %s%s member link %s --github <login>\n", m.DisplayName, m.ID, sudoPrefix(), selfupdate.ServerCommand(), m.ID)
		}
	}
	return nil
}

// memberRoles lists members with ListMemberRoles, which a database the
// server has yet to migrate answers too.
type memberRoles struct{ db *store.DB }

func (r memberRoles) ListMembers(ctx context.Context) ([]*domain.Member, error) {
	return r.db.ListMemberRoles(ctx)
}

// edgeClaimCode issues a claim code. With admin it is console recovery:
// the claim binds the claiming account to that existing admin member and
// approves the claiming device, for an admin who can no longer reach the
// server, such as after deleting their account. It never creates a member
// or changes a role, so a member who is not an admin is refused here and
// again when the claim is made.
func edgeClaimCode(w io.Writer, dataDir, edgeURL string, admin domain.MemberID) error {
	state := edgeagent.OpenState(dataDir)
	owner, err := state.Owner()
	if err != nil {
		return err
	}
	if owner != nil {
		return fmt.Errorf("this server is already claimed by %s", describeAccount(*owner))
	}
	var m *domain.Member
	if admin != "" {
		if m, err = recoveryAdmin(dataDir, admin); err != nil {
			return err
		}
	} else if err = refuseClaimWithMembers(dataDir); err != nil {
		return err
	}
	id, err := serverID(dataDir)
	if err != nil {
		return err
	}
	now := time.Now()
	code, link, expires, err := issueClaimCode(w, state, edgeURL, id, admin, now)
	if err != nil {
		return err
	}
	c := attribution.ColorsFor(w)
	edge := edgeFlag(edgeURL)
	_, _ = fmt.Fprintf(w, "On your computer, sign in with GitHub and claim the server:\n  %s\n  %s\nor paste the claim link into the app: %s\n%s\n",
		c.Cmd("cloudfield login"+edge), c.Cmd("cloudfield link --claim "+code+edge), link, c.Warn(claimDeadline(expires, now)))
	if m != nil {
		_, _ = fmt.Fprintf(w, "The claim binds the claiming account to admin %s (%s) and approves the claiming device; it creates no member and changes no role.\n",
			m.DisplayName, m.ID)
	} else {
		_, _ = fmt.Fprintln(w, "The first GitHub account to claim it owns it.")
	}
	return nil
}

// recoveryAdmin is the member claim-code --admin names, which must exist
// and be an admin or a super admin. It only reads, so it never migrates
// the database under a running server, which may be an older release.
func recoveryAdmin(dataDir string, id domain.MemberID) (*domain.Member, error) {
	db, err := store.OpenReadOnly(server.StorePath(dataDir))
	if err != nil {
		return nil, err
	}
	defer db.Close() //nolint:errcheck // opened for reading
	members, err := db.ListMemberRoles(context.Background())
	if err != nil {
		return nil, err
	}
	at := slices.IndexFunc(members, func(m *domain.Member) bool { return m.ID == id })
	if at < 0 {
		return nil, fmt.Errorf("--admin: no member %s; the admins are: %s", id, adminsOf(members))
	}
	m := members[at]
	if !m.Role.Admin() {
		return nil, fmt.Errorf("--admin: member %s (%s) is %s; console recovery restores an admin and never raises a role", m.DisplayName, id, m.Role)
	}
	if m.Pending {
		return nil, fmt.Errorf("--admin: member %s is pending. Claim the server with an already admitted admin first. Then run sudo %s member link %s --github <login> and have the pending member sign in through the link", id, selfupdate.ServerCommand(), id)
	}
	return m, nil
}

// refuseClaimWithMembers refuses a claim code without --admin on a server
// that has members, so no code is issued that the server would refuse.
func refuseClaimWithMembers(dataDir string) error {
	members, err := serverMembers(dataDir)
	if err != nil || len(members) == 0 {
		return err
	}
	return fmt.Errorf("the server has members, so a claim without --admin would be refused; "+
		"name the admin to connect: %s edge claim-code --admin <member id>; the admins are: %s; "+
		"an admin reaches the same result from the dashboard: Settings › Remote access › Connect my GitHub account, or cloudfield edge connect",
		selfupdate.ServerCommand(), adminsOf(members))
}

// errOlderDatabase is a member list the database cannot give until the
// server migrates it, on its next start on this release.
var errOlderDatabase = errors.New("the member list could not be read from this older database")

// serverMembers lists the members of the server at dataDir, none before
// its database exists. It only reads, so the server may be running.
func serverMembers(dataDir string) ([]*domain.Member, error) {
	db, err := store.OpenReadOnly(server.StorePath(dataDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer db.Close() //nolint:errcheck // opened for reading
	ctx := context.Background()
	members, err := db.ListMemberRoles(ctx)
	if err != nil {
		if v, verr := db.SchemaVersion(ctx); verr == nil && v < store.SchemaVersion() {
			return nil, fmt.Errorf("%w (schema version %d, this release's is %d): %w", errOlderDatabase, v, store.SchemaVersion(), err)
		}
		return nil, err
	}
	return members, nil
}

// adminsOf names the admins a claim code can be issued for. A pending
// member is left out: a claim binds it an account without admitting it.
func adminsOf(members []*domain.Member) string {
	var admins []string
	for _, a := range members {
		if a.Role.Admin() && !a.Pending {
			admins = append(admins, fmt.Sprintf("%s (%s)", a.ID, a.DisplayName))
		}
	}
	return strings.Join(admins, ", ")
}

// issueClaimCode returns the code, its claim link and when it expires, and
// says so on w when it replaces a code that still worked.
func issueClaimCode(w io.Writer, state *edgeagent.State, edgeURL, serverID string, admin domain.MemberID, now time.Time) (code, link string, expires time.Time, err error) {
	earlier, hadEarlier, err := state.ClaimCode()
	if err != nil {
		return "", "", time.Time{}, err
	}
	code, expires, err = state.IssueClaimCode(serverID, string(admin), "", now)
	if err != nil {
		return "", "", time.Time{}, err
	}
	if link, err = edgeproto.ClaimLink(edgeURL, code); err != nil {
		return "", "", time.Time{}, err
	}
	if hadEarlier && earlier.Usable(now) {
		_, _ = fmt.Fprintf(w, "It replaces the code issued earlier, which was %s and no longer works.\n", validFor(earlier.ExpiresAt, now))
	}
	return code, link, expires, nil
}

func claimDeadline(expires, now time.Time) string {
	return fmt.Sprintf("The code is %s, %d attempts.", validFor(expires, now), edgeproto.ClaimCodeAttempts)
}

func validFor(expires, now time.Time) string {
	return fmt.Sprintf("valid for %d min, until %s", int(expires.Sub(now).Round(time.Minute).Minutes()), expires.Local().Format("2006-01-02 15:04 MST"))
}

func edgeTrust(w io.Writer, in io.Reader, dataDir, edgeURL string) error {
	state := edgeagent.OpenState(dataDir)
	pinned, err := state.PinnedKey()
	if err != nil {
		return err
	}
	info, err := edgeagent.FetchEdgeInfo(context.Background(), edgeURL)
	if err != nil {
		return err
	}
	key := info.Key
	offered := edgeproto.EdgeKeyFingerprint(key)
	since, frames, serr := state.Signs(key)
	signedFrames := ""
	if !frames.IsZero() {
		signedFrames = fmt.Sprintf(" It has signed its control messages since %s, and since then the server refuses a connection with unsigned ones.", frames.Format(time.DateOnly))
	}
	if pinned.Equal(key) {
		_, _ = fmt.Fprintf(w, "the pinned edge key already is %s\n", offered)
		switch {
		case serr != nil:
			_, _ = fmt.Fprintf(w, "The record of the edge's key proof cannot be read (%v), so the server refuses every connection.\n", serr)
			_, _ = fmt.Fprint(w, "Type yes to remove it and accept connections without the proof until the next one with it: ")
		case since.IsZero():
			return nil
		default:
			_, _ = fmt.Fprintf(w, "The edge first proved it holds this key on %s, and since then the server refuses a connection without the proof.%s\n", since.Format(time.DateOnly), signedFrames)
			_, _ = fmt.Fprint(w, "Type yes to accept connections without it until the next one with it: ")
		}
		answer, rerr := bufio.NewReader(in).ReadString('\n')
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return rerr
		}
		if strings.TrimSpace(answer) != "yes" {
			return errors.New("unchanged; the server still refuses connections from this edge without the proof")
		}
		if err = state.Trust(key, pinned, since, frames, serr); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(w, "accepted; the server takes connections from this edge without the proof until the next one with it")
		return nil
	}
	old := "none"
	if pinned != nil {
		old = edgeproto.EdgeKeyFingerprint(pinned)
	}
	_, _ = fmt.Fprintf(w, "pinned edge key:  %s\n%s presents: %s\n", old, edgeURL, offered)
	_, _ = fmt.Fprintln(w, "Compare it with the fingerprint the edge's operator publishes. A key you did not expect means another party may be answering for the edge.")
	switch {
	case serr != nil:
		_, _ = fmt.Fprintf(w, "The record of this key's proof cannot be read (%v); pinning the key removes it.\n", serr)
	case !since.IsZero():
		_, _ = fmt.Fprintf(w, "The edge holding this key first proved it holds it on %s.%s Pinning the key removes that record, so the server accepts connections without the proof until the next one with it.\n", since.Format(time.DateOnly), signedFrames)
	}
	_, _ = fmt.Fprint(w, "Type yes to pin the new key: ")
	answer, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if strings.TrimSpace(answer) != "yes" {
		return errors.New("not pinned; the edge key is unchanged")
	}
	if err = state.Trust(key, pinned, since, frames, serr); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "pinned %s; the server uses it when it next reconnects\n", offered)
	owner, err := state.Owner()
	if err != nil {
		return err
	}
	if owner == nil {
		_, _ = fmt.Fprintln(w, "The server keeps its owner per edge key and has none for this one. If the edge records an owner, the server reports itself ownerless when it reconnects; `"+selfupdate.ServerCommand()+" edge claim-code` gives a code to claim it.")
	} else {
		_, _ = fmt.Fprintf(w, "owner with this key: %s\n", describeAccount(*owner))
	}
	return nil
}

// edgeMove moves the server to target, another relay address of the edge
// it is enrolled with, once edgeagent.Agent.Move found the move safe.
// config is the config file as read once at the start: what the probes'
// edge-url and data-dir must come from, and what the write checks against.
func edgeMove(w io.Writer, dataDir, edgeURL, target, configPath string, config map[string]string) error {
	if err := configGives(configPath, config, edgeURL, dataDir); err != nil {
		return err
	}
	hostKey, err := sshd.LoadOrCreateHostKey(server.HostKeyPath(dataDir))
	if err != nil {
		return err
	}
	agent, err := edgeagent.New(edgeagent.Config{EdgeURL: edgeURL, DataDir: dataDir, HostKey: hostKey})
	if err != nil {
		return err
	}
	held, err := edgeagent.OpenState(dataDir).HoldPin()
	if err != nil {
		return err
	}
	defer held.Close()
	moved, err := agent.Move(context.Background(), target, held, serverCommands(configPath))
	if err != nil {
		return err
	}
	return applyMove(w, dataDir, edgeURL, configPath, config, held, moved)
}

// firstUse ends a line whose notice came with the connection that pinned
// the edge key.
const firstUse = " (the edge sent this with the connection that pinned its key, so it is trusted on first use and shown only)"

// sameOrigin reports whether a and b name the same edge origin, as
// https://host and https://host:443 do.
func sameOrigin(a, b string) bool {
	ca, aerr := edgeclient.Canonical(a)
	cb, berr := edgeclient.Canonical(b)
	return aerr == nil && berr == nil && ca == cb || a == b
}

// configGives refuses unless values, read from configPath, give the
// edge-url and data-dir edge move runs with: with a flag overriding them,
// the move would write one edge-url while the service reads another.
func configGives(configPath string, values map[string]string, edgeURL, dataDir string) error {
	fs := flag.NewFlagSet("config", flag.ContinueOnError)
	o := serveFlags(fs)
	if _, err := serversetup.Apply(fs, values); err != nil {
		return err
	}
	if string(*o.edgeURL) != edgeURL || *o.dataDir != dataDir {
		return fmt.Errorf("%s gives edge-url %q and data-dir %q, but edge move runs with %q and %q from its flags; "+
			"nothing changed, run it again without --edge-url or --data-dir", configPath, string(*o.edgeURL), *o.dataDir, edgeURL, dataDir)
	}
	return nil
}

// serverCommands spell the server command and the restart as an admin
// types them on this host, with the config file in use.
func serverCommands(configPath string) edgeagent.Commands {
	return edgeagent.Commands{
		Server: func(args string) string {
			return sudoPrefix() + selfupdate.ServerCommand() + " " + args + configFlag(configPath)
		},
		Restart: sudoPrefix() + serversetup.RestartCommand(),
	}
}

// applyMove writes m.To, the address edgeagent.Agent.Move checked, as
// edge-url while held is still the pin in place and the config file still
// holds the edge-url and data-dir of snapshot, the values the move ran
// with. It then says what it did, how to apply it and, unless edgeURL is
// retired or retiring, how to undo it.
func applyMove(w io.Writer, dataDir, edgeURL, configPath string, snapshot map[string]string, held *edgeagent.HeldPin, m edgeagent.Moved) error {
	var written bytes.Buffer
	err := edgeagent.OpenState(dataDir).WhilePinned(held, func() error {
		now, err := serversetup.Load(configPath)
		if err != nil {
			return err
		}
		for _, key := range []string{"edge-url", "data-dir"} {
			if now[key] != snapshot[key] {
				return fmt.Errorf("%s changed while edge move ran: %s is now %q, was %q; edge-url was not changed, run it again", configPath, key, now[key], snapshot[key])
			}
		}
		now["edge-url"] = m.To
		if err := serversetup.WriteConfig(configPath, now); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(&written, "%s: edge-url = %s (was %s)\napply it with:\n  %s%s\n", configPath, m.To, snapshot["edge-url"], sudoPrefix(), serversetup.RestartCommand())
		return nil
	})
	if err != nil {
		return err
	}
	enrolled := fmt.Sprintf("enrolled at %s, an address of the same edge (edge key %s, still pinned); ", m.To, edgeproto.EdgeKeyFingerprint(held.Key()))
	switch {
	case m.Retired:
		enrolled += "the edge says " + edgeURL + " is retired"
	case m.Retiring:
		enrolled += "the edge announces " + edgeURL + " too, so links and connectors made there keep working until it is retired; it is retiring, so there is no moving back"
	default:
		enrolled += "the edge announces " + edgeURL + " too, so links and connectors made there keep working"
	}
	_, _ = fmt.Fprintln(w, enrolled)
	_, _ = written.WriteTo(w)
	if !m.Retired && !m.Retiring {
		_, _ = fmt.Fprintf(w, "to move back:\n  %s%s edge move %s%s\n", sudoPrefix(), selfupdate.ServerCommand(), shellquote.Quote(edgeURL), configFlag(configPath))
	}
	return nil
}

// leaveWait bounds edge leave's wait for the edge's answer; the edge
// takes up to 10 seconds to apply a leave.
const leaveWait = 15 * time.Second

// edgeOffWarning says, before the edge at edgeURL goes, what ends without
// it and how to come back; claim adds the claim a server that left the
// edge needs.
func edgeOffWarning(w io.Writer, edgeURL, configPath string, claim bool) {
	cmd := sudoPrefix() + selfupdate.ServerCommand()
	_, _ = fmt.Fprintf(w, "without an edge nothing vouches for this server's devices, so their direct and tailnet access ends within 24 hours "+
		"of each one's last connection through the edge; tailnet logins and the server's console keep working\n"+
		"to come back, run:\n  %s config set%s edge-url %s\n  %s%s\n",
		cmd, configFlag(configPath), shellquote.Quote(edgeURL), sudoPrefix(), serversetup.RestartCommand())
	if claim {
		_, _ = fmt.Fprintf(w, "  %s edge claim-code%s --admin <member id>\n", cmd, configFlag(configPath))
	}
}

// edgeLeave tells the edge at edgeURL that this server leaves and waits
// up to wait for its answer.
func edgeLeave(w io.Writer, dataDir, edgeURL, configPath string, wait time.Duration) error {
	hostKey, err := sshd.LoadOrCreateHostKey(server.HostKeyPath(dataDir))
	if err != nil {
		return err
	}
	agent, err := edgeagent.New(edgeagent.Config{EdgeURL: edgeURL, DataDir: dataDir, HostKey: hostKey})
	if err != nil {
		return err
	}
	edgeOffWarning(w, edgeURL, configPath, true)
	answer, err := agent.Leave(context.Background(), wait)
	switch {
	case errors.Is(err, edgeagent.ErrLeaveUnsigned):
		err = fmt.Errorf("%w\nedge-url is unchanged: the edge removes a server at its request only over a connection whose control messages are signed (sign_frames). "+
			"To remove it, its owner presses Remove on the edge's Servers page, or the edge's operator runs `cloudfield-edge servers remove %s`", err, edgeproto.ServerID(hostKey.PublicKey()))
	case errors.Is(err, edgeagent.ErrLeaveRefused):
		err = fmt.Errorf("%w\nedge-url is unchanged", err)
	}
	if err != nil {
		return fmt.Errorf("%w\nto stop using the edge without telling it, run:\n  %s config set%s edge-url \"\"", err, selfupdate.ServerCommand(), configFlag(configPath))
	}
	_, _ = fmt.Fprintf(w, "left %s\n", edgeURL)
	switch answer {
	case edgeagent.LeaveUnanswered:
		_, _ = fmt.Fprintf(w, "the edge did not answer within %s, so it may still list this server; its owner can remove it with Remove on the edge's Servers page\n", wait)
	case edgeagent.LeaveNotListed:
		_, _ = fmt.Fprintln(w, "the edge no longer lists this server")
	}
	return configSet(w, configPath, "edge-url", "")
}

// deviceStore is the part of the store the device commands use.
type deviceStore interface {
	store.IdentityStore
	ListMembers(ctx context.Context) ([]*domain.Member, error)
}

const deviceUsage = "usage: cloudfield-server device review [--config <file>]"

func deviceCmd(args []string) error {
	if len(args) == 0 {
		return errors.New(named(deviceUsage))
	}
	sub, args := args[0], args[1:]
	if sub != "review" {
		return fmt.Errorf("unknown device command %q (want review)", sub)
	}
	o, _, rest, err := loadOptions("device "+sub, args, nil)
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return errors.New(named(deviceUsage))
	}
	db, err := openCommandStore(server.StorePath(*o.dataDir), *o.durableCommits)
	if err != nil {
		return err
	}
	defer db.Close() //nolint:errcheck // every change is committed before Close
	return deviceReview(context.Background(), os.Stdout, os.Stdin, db)
}

func membersByID(members []*domain.Member) map[domain.MemberID]*domain.Member {
	byID := make(map[domain.MemberID]*domain.Member, len(members))
	for _, m := range members {
		byID[m.ID] = m
	}
	return byID
}

// deviceOwner names dev's member with that member's role.
func deviceOwner(byID map[domain.MemberID]*domain.Member, dev *domain.Device) string {
	if m := byID[dev.Member]; m != nil {
		return fmt.Sprintf("of %s (%s), %s", m.DisplayName, m.ID, m.Role)
	}
	return "of " + string(dev.Member)
}

// deviceAccount names the edge account dev signed in as.
func deviceAccount(dev *domain.Device) string {
	return dev.Provider + " " + cmp.Or(dev.Login, dev.Email, dev.Subject)
}

// deviceReview walks the operator through every edge device that is not
// revoked, to revoke or skip, then lists the tailnet identities that reach
// the server without signing in at the edge. A
// revocation here reaches a running server's live connections at its next
// revalidation, within seconds.
func deviceReview(ctx context.Context, w io.Writer, in io.Reader, db deviceStore) error {
	members, err := db.ListMembers(ctx)
	if err != nil {
		return err
	}
	byID := membersByID(members)
	devices, err := db.ListDevices(ctx, "")
	if err != nil {
		return err
	}
	devices = slices.DeleteFunc(devices, func(dev *domain.Device) bool { return dev.Status == domain.DeviceRevoked })
	if len(devices) == 0 {
		_, _ = fmt.Fprintln(w, "No device has signed in through the edge.")
	}
	lines := bufio.NewReader(in)
	for i, dev := range devices {
		lastSeen := "never"
		if dev.LastSeenAt != nil {
			lastSeen = dev.LastSeenAt.Local().Format(time.DateTime)
		}
		_, _ = fmt.Fprintf(w, "\n%d. %q %s, signed in as %s\n   %s, key %s\n   first seen %s, last seen %s\n",
			i+1, dev.Label, deviceOwner(byID, dev), deviceAccount(dev), dev.Status, keyFingerprint(dev.Credential),
			dev.CreatedAt.Local().Format(time.DateTime), lastSeen)
		revoke, err := askRevoke(w, lines)
		if err != nil {
			return err
		}
		if !revoke {
			_, _ = fmt.Fprintln(w, "   skipped")
			continue
		}
		if err := db.RevokeDevice(ctx, dev.ID, ""); err != nil {
			return fmt.Errorf("revoke device %q: %w", dev.Label, err)
		}
		_, _ = fmt.Fprintln(w, "   revoked")
	}

	_, _ = fmt.Fprintln(w, "\nThese reach the server without signing in at the edge; an admin removes them with `cloudfield member remove <id>`:")
	listed := false
	for _, m := range members {
		if m.TailnetLogin != "" {
			_, _ = fmt.Fprintf(w, "  tailnet login %s of %s (%s), %s\n", m.TailnetLogin, m.DisplayName, m.ID, m.Role)
			listed = true
		}
	}
	if !listed {
		_, _ = fmt.Fprintln(w, "  none")
	}
	return nil
}

// askRevoke reports whether the operator typed revoke. Enter and the end
// of input skip, so nothing is revoked without a typed answer.
func askRevoke(w io.Writer, lines *bufio.Reader) (bool, error) {
	for {
		_, _ = fmt.Fprint(w, "   revoke or skip? [r/S]: ")
		line, err := lines.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return false, err
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "r", "revoke":
			return true, nil
		case "", "s", "skip":
			if errors.Is(err, io.EOF) {
				_, _ = fmt.Fprintln(w)
			}
			return false, nil
		}
		if errors.Is(err, io.EOF) {
			return false, nil
		}
	}
}

// keyFingerprint is the SHA256 fingerprint of an authorized_keys line, or
// the line itself when it does not parse.
func keyFingerprint(line string) string {
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		return line
	}
	return ssh.FingerprintSHA256(key)
}
