package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	edgestore "github.com/3xDevOps/cloudfield/internal/edge/store"
	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/provision"
)

// The operator commands work on the data directory's database and are
// safe while the edge runs: each change is one SQLite transaction, and
// the edge reads the rows they change on every enrollment, sign-in and
// connection. docs/edge.md#operator-commands says what a change does to
// connections already open.
//
// They list, remove and block, and lift the edge's own refusals. None
// grants: no command approves a device or admits an account to a server,
// so the edge's operator has no way to let anyone in that the servers did
// not. Both provision and provision-install require a signed owner
// statement. Only the latter also records a receipt. The server takes
// that owner only with its own statement naming the same id and account.
// TestOperatorCommandsOnlyRemoveAndBlock holds the list.

func serversUsage() string {
	return fmt.Sprintf(`usage: %s servers <command> [--data <dir>] [<server id>]

commands:
  list               claimed and blocked servers
  remove <id>        forget a claimed server; its administrator can claim it again
  block <id>         forget the server and refuse its id from now on
  unblock <id>       accept the server id again
  accept-unsigned <id>
                     accept unsigned control messages from the server again
  provision [--anchor <key>] <order file>
                     record the server a signed order names as claimed by the
                     account it names, before that server first connects
`, commandName)
}

func accountsUsage() string {
	return fmt.Sprintf(`usage: %s accounts <command> [--data <dir>] [<provider>:<subject>]

commands:
  list               accounts and blocked accounts
  block <account>    refuse the account's sign-ins and delete its devices and sessions
  unblock <account>  accept the account's sign-ins again
  delete <account>   delete the account as its account page does; a block stays

<account> is github:<user id>, as list prints it. An account a build from
the v0.5.2-alpha.3 tag created with Google, google:<subject>, cannot sign
in; delete and unblock take it.
`, commandName)
}

// errUsage reports a command line that does not name a command; the usage
// has been printed.
var errUsage = errors.New("usage")

var serverCommands = map[string]adminCommand{
	"list":            {run: listServers},
	"remove":          {arg: checkServerID, run: removeServer},
	"block":           {arg: checkServerID, run: blockServer},
	"unblock":         {arg: checkServerID, run: unblockServer},
	"accept-unsigned": {arg: checkServerID, run: acceptUnsigned},
	"provision":       {arg: checkOrderFile, anchored: provisionServer},
}

var accountCommands = map[string]adminCommand{
	"list":    {run: listAccounts},
	"block":   {arg: checkAccount, run: blockAccount},
	"unblock": {arg: checkStoredAccount, run: unblockAccount},
	"delete":  {arg: checkStoredAccount, run: deleteAccount},
}

func servers(args []string, getenv func(string) string, out io.Writer) error {
	usage := serversUsage()
	if getenv(receiptsEnv) == "1" {
		usage += receiptUsage
		if len(args) > 0 {
			if want, ok := receiptCommands[args[0]]; ok {
				return receiptCommand(args, want, getenv, out)
			}
		}
	}
	return admin("servers", usage, args, getenv, out, serverCommands)
}

func accounts(args []string, getenv func(string) string, out io.Writer) error {
	return admin("accounts", accountsUsage(), args, getenv, out, accountCommands)
}

// adminCommand is one operator command. arg, when set, checks the single
// argument the command takes. A command with anchored instead of run also
// takes --anchor, the operator anchor.
type adminCommand struct {
	arg      func(string) error
	run      func(ctx context.Context, s *edgestore.Store, arg string, out io.Writer) error
	anchored func(ctx context.Context, s *edgestore.Store, arg string, anchor ed25519.PublicKey, out io.Writer) error
}

func admin(group, usage string, args []string, getenv func(string) string, out io.Writer, cmds map[string]adminCommand) error {
	if len(args) == 0 {
		_, _ = fmt.Fprint(os.Stderr, usage)
		return errUsage
	}
	cmd, ok := cmds[args[0]]
	if !ok {
		_, _ = fmt.Fprintf(os.Stderr, "%s: unknown command %q\n%s", commandName, group+" "+args[0], usage)
		return errUsage
	}
	fs := flag.NewFlagSet(commandName+" "+group+" "+args[0], flag.ContinueOnError)
	dataDir := fs.String("data", dataDirDefault(getenv), "data directory of the edge")
	var anchor string
	if cmd.anchored != nil {
		fs.StringVar(&anchor, "anchor", getenv(anchorEnv), "the operator anchor: the root public key orders are checked under, unpadded base64url")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	want := 0
	if cmd.arg != nil {
		want = 1
	}
	if fs.NArg() != want {
		return fmt.Errorf("%s %s %s takes %d argument(s) after its flags, got %d", commandName, group, args[0], want, fs.NArg())
	}
	arg := fs.Arg(0)
	if cmd.arg != nil {
		if err := cmd.arg(arg); err != nil {
			return err
		}
	}
	run := cmd.run
	if cmd.anchored != nil {
		if anchor == "" {
			return fmt.Errorf("%s %s %s is off: this edge has no operator anchor; set %s or --anchor to the root public key its orders are signed under",
				commandName, group, args[0], envname.New(anchorEnv))
		}
		key, err := provision.ParseKey(anchor)
		if err != nil {
			return fmt.Errorf("operator anchor: %w", err)
		}
		run = func(ctx context.Context, s *edgestore.Store, arg string, out io.Writer) error {
			return cmd.anchored(ctx, s, arg, key, out)
		}
	}
	s, unlock, err := openStore(*dataDir)
	if err != nil {
		return err
	}
	defer unlock()
	return errors.Join(run(context.Background(), s, arg, out), s.Close())
}

// openStore opens the database of an existing edge, and returns it with
// the release of its locks. Beside a running edge, which holds edge.lock,
// it does not migrate, and refuses a database this binary would migrate or
// cannot run on. It refuses while a restore replaces the database.
func openStore(dataDir string) (*edgestore.Store, func(), error) {
	path, err := edgeDB(dataDir)
	if err != nil {
		return nil, nil, err
	}
	unlock, err := lockPath(filepath.Join(dataDir, lockFile), exclusive)
	beside := errors.Is(err, errLocked)
	switch {
	case beside:
		unlock = func() {}
	case err != nil:
		return nil, nil, err
	}
	unlockDB, err := lockDB(dataDir)
	if err != nil {
		unlock()
		return nil, nil, err
	}
	release := func() { unlockDB(); unlock() }
	open := edgestore.Open
	if beside {
		open = edgestore.OpenCurrent
	}
	s, err := open(path)
	if err != nil {
		release()
		if beside {
			err = fmt.Errorf("%w; an edge is running on %s, so run this command with the same image or binary as the running edge, as in docker exec <container> %s servers list",
				err, dataDir, commandName)
		}
		return nil, nil, err
	}
	return s, release, nil
}

func checkServerID(id string) error {
	if !edgeproto.ValidServerID(id) {
		return fmt.Errorf("%q is not a server id: 26 characters of a-z and 2-7", id)
	}
	return nil
}

// checkAccount checks an account a sign-in can create: github:<user id>.
func checkAccount(key string) error {
	provider, _, err := splitAccount(key)
	if err != nil {
		return err
	}
	if err := edgeproto.CheckProvider(provider); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	return nil
}

// checkStoredAccount checks an account as list prints it, which may be one
// a build from the v0.5.2-alpha.3 tag created with Google.
func checkStoredAccount(key string) error {
	_, _, err := splitAccount(key)
	return err
}

func splitAccount(key string) (provider, subject string, err error) {
	provider, subject, ok := strings.Cut(key, ":")
	if !ok || provider == "" || subject == "" {
		return "", "", fmt.Errorf("%q is not an account: write github:<user id>, as %s accounts list prints it", key, commandName)
	}
	return provider, subject, nil
}

func listServers(ctx context.Context, s *edgestore.Store, _ string, out io.Writer) error {
	rows, err := s.ListServers(ctx)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "SERVER ID\tSTATE\tNAME\tOWNER\tOWNER LOGIN OR EMAIL\tSINCE\tSIGNS") //nolint:errcheck // Flush reports it
	for _, r := range rows {
		state, since, owner, signs := "claimed", r.ClaimedAt, accountKey(r.Owner), "no"
		switch {
		case !r.BlockedAt.IsZero():
			state, since, owner, signs = "blocked", r.BlockedAt, "", "-"
		case owner == "":
			state = "ownerless"
		}
		if !r.SignsSince.IsZero() {
			signs = "since " + r.SignsSince.Format(time.RFC3339)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.ID, state, dash(r.Name), dash(owner), //nolint:errcheck // Flush reports it
			dash(contact(r.Owner)), since.Format(time.RFC3339), signs)
	}
	return w.Flush()
}

func removeServer(ctx context.Context, s *edgestore.Store, id string, out io.Writer) error {
	err := s.DeleteServer(ctx, id)
	if errors.Is(err, edgestore.ErrNotFound) {
		return fmt.Errorf("server %s is not claimed at this edge", id)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "removed server %s\n", id)
	return err
}

func blockServer(ctx context.Context, s *edgestore.Store, id string, out io.Writer) error {
	if err := s.BlockServer(ctx, id, time.Now()); err != nil {
		return err
	}
	_, err := fmt.Fprintf(out, "blocked server %s\n", id)
	return err
}

func unblockServer(ctx context.Context, s *edgestore.Store, id string, out io.Writer) error {
	err := s.UnblockServer(ctx, id)
	if errors.Is(err, edgestore.ErrNotFound) {
		return fmt.Errorf("server %s is not blocked", id)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "unblocked server %s\n", id)
	return err
}

// anchorEnv names the operator anchor as envname reads it, under its
// CLOUDFIELD_ name. Without it servers provision is refused.
const anchorEnv = "CLOUDFIELD_EDGE_OPERATOR_ANCHOR"

func checkOrderFile(path string) error {
	if path == "" {
		return errors.New("the order file's path is empty")
	}
	return nil
}

// provisionServer records the server the order at path names as claimed
// by the account it names. The order is a provisioning file: only its key
// certificates and owner statement are read, and they are checked under
// anchor, never under the anchor the file itself carries. The record
// keeps the statement's server id and account only.
func provisionServer(ctx context.Context, s *edgestore.Store, path string, anchor ed25519.PublicKey, out io.Writer) error {
	order, err := provision.Read(path)
	if err != nil {
		return err
	}
	st, err := order.Verify(anchor, time.Now())
	if err != nil {
		return err
	}
	id, owner := st.ServerID, st.Owner.Provider+":"+st.Owner.Subject
	err = s.ProvisionServer(ctx, id, st.Owner, time.Now())
	switch {
	case errors.Is(err, edgestore.ErrNoAccount):
		return fmt.Errorf("account %s has never signed in at this edge, so it can own no server here; it signs in first", owner)
	case errors.Is(err, edgestore.ErrAccountBlocked):
		return fmt.Errorf("account %s is blocked at this edge; lift it with: %s accounts unblock %s", owner, commandName, owner)
	case errors.Is(err, edgestore.ErrServerBlocked):
		return fmt.Errorf("server %s is blocked at this edge; lift it with: %s servers unblock %s", id, commandName, id)
	case errors.Is(err, edgestore.ErrHasOwner):
		return fmt.Errorf("server %s already has a record at this edge that is not a provisioned server of %s; see it with: %s servers list", id, owner, commandName)
	case err != nil:
		return err
	}
	_, err = fmt.Fprintf(out, "server %s is recorded as claimed by %s (owner statement %s); it takes that owner when it connects with an owner statement that names the same account\n", id, owner, st.StatementID)
	return err
}

func acceptUnsigned(ctx context.Context, s *edgestore.Store, id string, out io.Writer) error {
	err := s.AcceptUnsigned(ctx, id)
	if errors.Is(err, edgestore.ErrNotFound) {
		return fmt.Errorf("server %s is not recorded as signing its control messages at this edge", id)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "server %s: unsigned control messages are accepted from its next connection; "+
		"it is recorded again once it signs them\n", id)
	return err
}

func listAccounts(ctx context.Context, s *edgestore.Store, _ string, out io.Writer) error {
	rows, err := s.ListAccounts(ctx)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ACCOUNT\tSTATE\tLOGIN\tEMAIL\tDEVICES\tSERVERS OWNED\tCREATED") //nolint:errcheck // Flush reports it
	for _, r := range rows {
		state, created := "active", "-"
		if r.Blocked {
			state = "blocked"
		}
		if !r.CreatedAt.IsZero() {
			created = r.CreatedAt.Format(time.RFC3339)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%d\t%s\n", accountKey(r.Account), state, //nolint:errcheck // Flush reports it
			dash(r.Account.Login), dash(r.Account.Email), r.Devices, r.Servers, created)
	}
	return w.Flush()
}

func blockAccount(ctx context.Context, s *edgestore.Store, key string, out io.Writer) error {
	provider, subject, _ := splitAccount(key) // checkAccount checked it
	if err := s.BlockAccount(ctx, provider, subject, time.Now()); err != nil {
		return err
	}
	_, err := fmt.Fprintf(out, "blocked account %s\n", key)
	return err
}

func unblockAccount(ctx context.Context, s *edgestore.Store, key string, out io.Writer) error {
	provider, subject, _ := splitAccount(key)
	err := s.UnblockAccount(ctx, provider, subject)
	if errors.Is(err, edgestore.ErrNotFound) {
		return fmt.Errorf("account %s is not blocked", key)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "unblocked account %s\n", key)
	return err
}

func deleteAccount(ctx context.Context, s *edgestore.Store, key string, out io.Writer) error {
	provider, subject, _ := splitAccount(key)
	d, err := s.DeleteAccount(ctx, provider, subject, time.Now)
	if errors.Is(err, edgestore.ErrNotFound) {
		return fmt.Errorf("account %s does not exist at this edge", key)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "deleted account %s (%s): %d devices; ownerless now: %v; membership entries removed on: %v; "+
		"sent the deletion when each next enrolls: %v\n",
		key, dash(contact(d.Account.Account)), d.Devices, d.Owned, d.Member, d.Notify)
	return err
}

func accountKey(a edgeproto.Account) string {
	if a.Provider == "" {
		return ""
	}
	return a.Provider + ":" + a.Subject
}

// contact is what identifies an account to a person: its login, or its
// email for an account without one.
func contact(a edgeproto.Account) string {
	if a.Login != "" {
		return a.Login
	}
	return a.Email
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
