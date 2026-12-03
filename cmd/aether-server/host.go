package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"strconv"
	"time"

	"github.com/3xDevOps/cloudfield/internal/hostproto"
	"github.com/3xDevOps/cloudfield/internal/server"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const hostUsage = "usage: cloudfield-server host join-code [--address <host:port>] [--config <file>]"

func hostCmd(args []string) error {
	if len(args) == 0 || args[0] != "join-code" {
		return errors.New(hostUsage)
	}
	var address *string
	o, _, rest, err := loadOptions("host join-code", args[1:], func(fs *flag.FlagSet) {
		address = fs.String("address", "", "the address a host dials to reach this server, as host:port; the default is this machine's name and the SSH port")
	})
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return errors.New(hostUsage)
	}
	addr := *address
	if addr == "" {
		if addr, err = defaultHostAddress(*o.addr); err != nil {
			return err
		}
	}
	return hostJoinCode(context.Background(), os.Stdout, *o.dataDir, addr, time.Now())
}

// defaultHostAddress is this machine's name with the port of listen, the
// server's addr option.
func defaultHostAddress(listen string) (string, error) {
	_, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("addr %q: %w", listen, err)
	}
	name, err := os.Hostname()
	if err != nil {
		return "", fmt.Errorf("name this machine's address with --address: %w", err)
	}
	return net.JoinHostPort(name, port), nil
}

func validPort(port string) bool {
	n, err := strconv.Atoi(port)
	return err == nil && n > 0 && n < 65536
}

// hostJoinCode writes a new join code beside a running server, which reads
// it at each join. It never migrates the database: a server older than
// this binary must be updated first, or the command would change the
// schema under it.
func hostJoinCode(ctx context.Context, w io.Writer, dataDir, address string, now time.Time) error {
	if host, port, err := net.SplitHostPort(address); err != nil || host == "" || !validPort(port) {
		return fmt.Errorf("--address %q: want the host:port a host dials, such as server.example:2222", address)
	}
	path := server.StorePath(dataDir)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("no Cloudfield server database at %s: run this on the server, with the --config it uses", path)
	}
	have, err := store.ReadSchemaVersion(path)
	if err != nil {
		return err
	}
	if want := store.SchemaVersion(); have < want {
		return fmt.Errorf("the database at %s is at schema version %d and this binary needs %d: update the server first (sudo cloudfield-server update), then run this again", path, have, want)
	}
	id, err := serverID(dataDir)
	if err != nil {
		return err
	}
	code, err := hostproto.NewJoinCode(id)
	if err != nil {
		return err
	}
	normalized, _, err := hostproto.ParseJoinCode(code)
	if err != nil {
		return err
	}
	db, err := store.Open(path)
	if err != nil {
		return err
	}
	defer db.Close() //nolint:errcheck // the code is committed before Close
	expires := now.Add(hostproto.JoinCodeTTL)
	if err := db.SetHostJoinCode(ctx, hostproto.HashJoinCode(normalized), expires, hostproto.JoinCodeAttempts); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "join code: %s\n(%s, %d attempts; it replaces any earlier code)\n", normalized, validFor(expires, now), hostproto.JoinCodeAttempts)
	_, _ = fmt.Fprintf(w, "this server: %s, server id %s\n", address, id)
	return nil
}
