package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/server"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const (
	hostListUsage   = "usage: cloudfield-server host list [--config <file>]"
	hostRemoveUsage = "usage: cloudfield-server host remove <host-id> [--config <file>]"
)

func hostList(args []string) error {
	path, _, err := hostStorePath("host list", args, hostListUsage)
	if err != nil {
		return err
	}
	db, err := store.OpenReadOnly(path)
	if err != nil {
		return err
	}
	defer db.Close() //nolint:errcheck // read only
	return listHosts(context.Background(), os.Stdout, db)
}

func hostRemove(args []string) error {
	if len(args) < 1 {
		return errors.New(named(hostRemoveUsage))
	}
	path, durable, err := hostStorePath("host remove", args[1:], hostRemoveUsage)
	if err != nil {
		return err
	}
	db, err := openCommandStore(path, durable)
	if err != nil {
		return err
	}
	defer db.Close() //nolint:errcheck // every change is committed before Close
	return removeHost(context.Background(), os.Stdout, db, domain.HostID(args[0]), time.Now())
}

// Check the schema before opening the writer so a binary newer than the
// running server never migrates that server's database under it.
func hostStorePath(name string, args []string, usage string) (string, bool, error) {
	o, _, rest, err := loadOptions(name, args, nil)
	if err != nil {
		return "", false, err
	}
	if len(rest) != 0 {
		return "", false, errors.New(named(usage))
	}
	path := server.StorePath(*o.dataDir)
	return path, *o.durableCommits, currentSchema(path)
}

// listHosts prints the hosts not removed. Their links live in the running
// server's memory, which a command on the console cannot read.
func listHosts(ctx context.Context, w io.Writer, db *store.DB) error {
	hosts, err := db.ListHosts(ctx)
	if err != nil {
		return err
	}
	if len(hosts) == 0 {
		_, err = fmt.Fprintln(w, "No machine has joined this server.")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tNAME\tNEW SESSIONS\tSESSION CAP\tFINGERPRINT\tRELEASE\tJOINED\tLAST SEEN")
	for _, h := range hosts {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\t%s\t%s\n", h.ID, printable(h.Name), machineMode(h.Mode), h.SessionCap,
			hostFingerprint(h.PublicKey), orDash(printable(h.Release)), h.JoinedAt.UTC().Format(time.RFC3339), lastSeen(h.LastSeenAt))
	}
	if err = tw.Flush(); err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, "\nWhether each machine is connected now is unknown from the console: the running server holds it in memory.")
	return err
}

// removeHost removes a host as the machine administrator. Its key is
// refused from then on; the running server holds any connection open now.
func removeHost(ctx context.Context, w io.Writer, db *store.DB, id domain.HostID, now time.Time) error {
	h, err := db.GetHost(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("no machine %s: %w", id, err)
	}
	if err != nil {
		return err
	}
	if h.RemovedAt != nil {
		return fmt.Errorf("machine %s (%s) was removed at %s", h.ID, printable(h.Name), h.RemovedAt.UTC().Format(time.RFC3339))
	}
	sessions, err := db.HostSessions(ctx)
	if err != nil {
		return err
	}
	if n := sessions[id]; n > 0 {
		return fmt.Errorf("machine %s (%s) still has %d sessions, and their newest work may be on it alone: remove it on the dashboard's Machines page or with `cfd machine remove %s`, which saves them first",
			h.ID, printable(h.Name), n, h.ID)
	}
	if err = db.RemoveHost(ctx, id, "", now); err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Removed machine %s (%s). Its key is refused from now on; a connected machine is disconnected at its next heartbeat.\n", h.ID, printable(h.Name))
	return err
}

// machineMode is mode in the words of the dashboard and the CLI.
func machineMode(mode domain.HostMode) string {
	switch mode {
	case domain.HostJoined:
		return "not turned on yet"
	case domain.HostNamed:
		return "only when picked"
	}
	return string(mode)
}

func hostFingerprint(key string) string {
	pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(key))
	if err != nil {
		return "unreadable key: " + err.Error()
	}
	return ssh.FingerprintSHA256(pk)
}

func lastSeen(at *time.Time) string {
	if at == nil {
		return "never"
	}
	return at.UTC().Format(time.RFC3339)
}

// printable quotes a name or release the host chose when it holds a
// character a terminal would act on.
func printable(s string) string {
	if strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return strconv.Quote(s)
	}
	return s
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
