package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"text/tabwriter"
	"time"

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
	db, err := openHostStore("host list", args, hostListUsage)
	if err != nil {
		return err
	}
	defer db.Close() //nolint:errcheck // read only
	return listHosts(context.Background(), os.Stdout, db)
}

func hostRemove(args []string) error {
	if len(args) < 1 {
		return errors.New(hostRemoveUsage)
	}
	db, err := openHostStore("host remove", args[1:], hostRemoveUsage)
	if err != nil {
		return err
	}
	defer db.Close() //nolint:errcheck // every change is committed before Close
	return removeHost(context.Background(), os.Stdout, db, domain.HostID(args[0]), time.Now())
}

func openHostStore(name string, args []string, usage string) (*store.DB, error) {
	o, _, rest, err := loadOptions(name, args, nil)
	if err != nil {
		return nil, err
	}
	if len(rest) != 0 {
		return nil, errors.New(usage)
	}
	return store.Open(server.StorePath(*o.dataDir))
}

// listHosts prints the hosts not removed. Their links live in the running
// server's memory, which a command on the console cannot read.
func listHosts(ctx context.Context, w io.Writer, db *store.DB) error {
	hosts, err := db.ListHosts(ctx)
	if err != nil {
		return err
	}
	if len(hosts) == 0 {
		_, err = fmt.Fprintln(w, "No host has joined this server.")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tNAME\tMODE\tSESSION CAP\tFINGERPRINT\tRELEASE\tJOINED\tLAST SEEN")
	for _, h := range hosts {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\t%s\t%s\n", h.ID, h.Name, h.Mode, h.SessionCap,
			hostFingerprint(h.PublicKey), orDash(h.Release), h.JoinedAt.UTC().Format(time.RFC3339), lastSeen(h.LastSeenAt))
	}
	if err = tw.Flush(); err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, "\nWhether each host is connected now is unknown from the console; Settings → Machines shows it.")
	return err
}

// removeHost removes a host as the machine administrator. Its key is
// refused from then on; the running server holds any connection open now.
func removeHost(ctx context.Context, w io.Writer, db *store.DB, id domain.HostID, now time.Time) error {
	h, err := db.GetHost(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("no host %s: %w", id, err)
	}
	if err != nil {
		return err
	}
	if h.RemovedAt != nil {
		return fmt.Errorf("host %s (%s) was removed at %s", h.ID, h.Name, h.RemovedAt.UTC().Format(time.RFC3339))
	}
	if err = db.RemoveHost(ctx, id, "", now); err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Removed host %s (%s). Its key is refused from its next connection.\n", h.ID, h.Name)
	return err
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

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
