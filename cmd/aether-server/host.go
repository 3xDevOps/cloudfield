package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/hostfreeze"
	"github.com/3xDevOps/cloudfield/internal/hostlink"
	"github.com/3xDevOps/cloudfield/internal/hostproto"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/server"
	"github.com/3xDevOps/cloudfield/internal/serversetup"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const hostUsage = `usage: cloudfield-server host join-code [--address <host:port>] [--config <file>]
       cloudfield-server host join <server host:port> [--data-dir <dir>] [--yes] [--no-service] [--bare-vms]
       cloudfield-server host serve [--data-dir <dir>]
       cloudfield-server host status [--data-dir <dir>]
       cloudfield-server host list [--config <file>]
       cloudfield-server host remove <host-id> [--config <file>]
       cloudfield-server host freeze-group [--data-dir <dir>] [--reason stopped|sleep]`

// workerPreviewEnv turns on the commands of hostPreviewUsage. Without it
// set to 1 they, their flags and their usage lines do not exist.
const workerPreviewEnv = "CLOUDFIELD_WORKER_PREVIEW"

const hostPreviewUsage = `
       cloudfield-server host join --fleet <file> [--token-file <file>] [--data-dir <dir>] [--no-service]
       cloudfield-server host join <server host:port> --team-sessions [--data-dir <dir>] [--yes] [--no-service] [--bare-vms]
       cloudfield-server host selftest [--data-dir <dir>] [--profile shared|control|own]
       cloudfield-server host drain [--data-dir <dir>] [--cancel]`

func workerPreview() bool { return os.Getenv(workerPreviewEnv) == "1" }

func hostUsageText() string {
	if workerPreview() {
		return named(hostUsage + hostPreviewUsage)
	}
	return named(hostUsage)
}

// errHostNotLinked makes host status exit 3, as edge status does when not
// connected.
var errHostNotLinked = errors.New("the link to the primary is not connected")

func hostCmd(args []string) error {
	if len(args) == 0 {
		return errors.New(hostUsageText())
	}
	sub, args := args[0], args[1:]
	switch sub {
	case "join-code":
		return hostJoinCodeCmd(args)
	case "list":
		return hostList(args)
	case "remove":
		return hostRemove(args)
	case "freeze-group":
		return hostFreezeGroupCmd(args)
	}
	var primary string
	if sub == "join" && len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		primary, args = args[0], args[1:]
	}
	fset := flag.NewFlagSet("host "+sub, flag.ExitOnError)
	dataDir := fset.String("data-dir", server.DefaultDataDir, "this machine's host data directory: its key, its link and the link's status")
	preview := workerPreview()
	if !preview && (sub == "selftest" || sub == "drain") {
		return unknownHostCommand(sub)
	}
	var yes, noService, cancel, bareVMs *bool
	teamSessions := new(bool)
	fleet, tokenFile, profile := new(string), new(string), new(string)
	switch sub {
	case "join":
		bareVMs = fset.Bool("bare-vms", false, "also run bare VMs for the server: VMs made from an image by its digest, with no home, login or network, each ended at a time this machine enforces")
		yes = fset.Bool("yes", false, "join without asking; the code is still read from stdin")
		noService = fset.Bool("no-service", false, "do not install and start "+serversetup.HostServiceName+".service; run `"+selfupdate.ServerCommand()+" host serve` yourself")
		if preview {
			fset.StringVar(fleet, "fleet", "", "join the fleet service this JSON file names (url, pin, identity) instead of one server")
			fset.StringVar(tokenFile, "token-file", "", "with --fleet: the file that holds the join token; without it the token is read from stdin")
			fset.BoolVar(teamSessions, "team-sessions", false, "keep the session VMs of the server's team in that team's own folder and slice, and answer the server's calls for that team only; this machine keeps the choice through later joins, and --team-sessions=false at a join ends it once the machine holds none of those VMs")
		}
	case "drain":
		cancel = fset.Bool("cancel", false, "end a drain that this command started")
	case "selftest":
		fset.StringVar(profile, "profile", "", "the host profile to hold this machine to: shared, control or own (the default); a machine that joined a fleet uses the fleet's")
	}
	if err := fset.Parse(args); err != nil {
		return err
	}
	if fset.NArg() != 0 {
		return errors.New(hostUsageText())
	}
	dir, err := filepath.Abs(*dataDir)
	if err != nil {
		return err
	}
	switch sub {
	case "join":
		if (primary == "") == (*fleet == "") || (*fleet == "" && *tokenFile != "") || (*fleet != "" && (*bareVMs || *teamSessions)) {
			return errors.New(hostUsageText())
		}
		if *fleet != "" {
			return hostFleetJoin(context.Background(), os.Stdout, os.Stdin, dir, *fleet, *tokenFile, *noService)
		}
		// Left out, the flag keeps what an earlier join chose.
		var apart *bool
		fset.Visit(func(f *flag.Flag) {
			if f.Name == "team-sessions" {
				apart = teamSessions
			}
		})
		return hostJoin(context.Background(), os.Stdout, os.Stdin, dir, primary, *yes, *noService, *bareVMs, apart)
	case "serve":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if _, err := fleetlink.ReadJoined(dir); err == nil {
			return hostFleetServe(ctx, dir)
		} else if !errors.Is(err, fleetlink.ErrNotJoined) {
			return err
		}
		return hostServe(ctx, dir)
	case "status":
		return hostStatus(os.Stdout, dir, time.Now())
	case "selftest":
		return hostSelfTest(context.Background(), os.Stdout, fleetMachine(dir), *profile)
	case "drain":
		if *cancel {
			return hostDrainCancel(os.Stdout, dir)
		}
		return hostDrain(os.Stdout, dir, time.Now())
	}
	return unknownHostCommand(sub)
}

func unknownHostCommand(sub string) error {
	if workerPreview() {
		return fmt.Errorf("unknown host command %q (want join-code, join, serve, status, selftest, drain or freeze-group)", sub)
	}
	return fmt.Errorf("unknown host command %q (want join-code, join, serve, status or freeze-group)", sub)
}

func hostJoinCodeCmd(args []string) error {
	var address *string
	o, _, rest, err := loadOptions("host join-code", args, func(fs *flag.FlagSet) {
		address = fs.String("address", "", "the address a host dials to reach this server, as host:port; the default is this machine's name and the SSH port")
	})
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return errors.New(named(hostUsage))
	}
	addr := *address
	if addr == "" {
		if addr, err = defaultHostAddress(*o.addr); err != nil {
			return err
		}
	}
	return hostJoinCode(context.Background(), os.Stdout, *o.dataDir, addr, time.Now(), *o.durableCommits)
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

var migrationWait = 30 * time.Second

// currentSchema waits for a server that is still migrating at start to
// reach this binary's schema before it decides the binary is newer than the
// server, since a server migrates its database before it listens.
func currentSchema(path string) error {
	want := store.SchemaVersion()
	have, err := store.ReadSchemaVersion(path)
	if err != nil || have >= want {
		return err
	}
	deadline := time.Now().Add(migrationWait)
	for have < want && time.Now().Before(deadline) {
		time.Sleep(250 * time.Millisecond)
		if have, err = store.ReadSchemaVersion(path); err != nil {
			return err
		}
	}
	if have < want {
		return fmt.Errorf("the server database at %s is at schema version %d and this binary needs %d. If the server was just started or updated, it is still starting - run this again in a moment; otherwise update the server first (sudo %s update), then run this again", path, have, want, selfupdate.ServerCommand())
	}
	return nil
}

// hostJoinCode writes a new join code beside a running server, which reads
// it at each join. It never migrates the database: a server older than
// this binary must be updated first, or the command would change the
// schema under it.
func hostJoinCode(ctx context.Context, w io.Writer, dataDir, address string, now time.Time, durable bool) error {
	if host, port, err := net.SplitHostPort(address); err != nil || host == "" || !validPort(port) {
		return fmt.Errorf("--address %q: want the host:port a host dials, such as server.example:2222", address)
	}
	path := server.StorePath(dataDir)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("no Cloudfield server database at %s: run this on the server, with the --config it uses", path)
	}
	if err := currentSchema(path); err != nil {
		return err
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
	db, err := openCommandStore(path, durable)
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
	_, _ = fmt.Fprintf(w, "on the new machine, as root, run this and paste the code when it asks:\n  sudo cloudfield-server host join %s\n", address)
	return nil
}

// hostJoin joins this machine to the primary at addr with a code read
// from the terminal, input hidden, or from stdin: never an argument, which
// would leave it in the shell's history and the process list.
func hostJoin(ctx context.Context, w io.Writer, stdin io.Reader, dataDir, addr string, yes, noService, bareVMs bool, teamSessions *bool) error {
	if _, _, err := hostproto.ParseJoinCode(addr); err == nil {
		return errors.New("that is the join code, not the server's address: give the host:port `cloudfield-server host join-code` printed, and paste the code when asked")
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return fmt.Errorf("%q: want the server's host:port, as `cloudfield-server host join-code` printed it: %w", addr, err)
	}
	if err := hostlink.RefuseServerDataDir(dataDir); err != nil {
		return err
	}
	if joined, err := fleetlink.ReadJoined(dataDir); err == nil {
		return fmt.Errorf("this machine is worker %s of the fleet at %s and cannot also be a host of one Cloudfield server: use another machine", joined.WorkerID, joined.URL)
	} else if !errors.Is(err, fleetlink.ErrNotJoined) {
		return fmt.Errorf("cannot tell whether this machine is a worker of a fleet, so it does not join a server: %w", err)
	}
	if err := teamSessionsMayChange(dataDir, teamSessions); err != nil {
		return err
	}
	if !noService && os.Geteuid() != 0 {
		return fmt.Errorf("installing %s.service needs root: run it with sudo, or add --no-service and run `%s host serve` yourself", serversetup.HostServiceName, selfupdate.ServerCommand())
	}
	file, isFile := stdin.(*os.File)
	tty := isFile && term.IsTerminal(int(file.Fd()))
	var code string
	if tty {
		_, _ = fmt.Fprint(os.Stderr, "join code from `cloudfield-server host join-code` on the server, input hidden: ")
		raw, err := term.ReadPassword(int(file.Fd()))
		_, _ = fmt.Fprintln(os.Stderr)
		if err != nil {
			return fmt.Errorf("read the join code: %w", err)
		}
		code = string(raw)
	} else {
		lines := bufio.NewScanner(stdin)
		for code == "" && lines.Scan() {
			code = strings.TrimSpace(lines.Text())
		}
		if err := lines.Err(); err != nil {
			return fmt.Errorf("read the join code from stdin: %w", err)
		}
	}
	_, serverID, err := hostproto.ParseJoinCode(code)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "this machine joins the Cloudfield server at %s, server id %s, as a host: a machine that runs session VMs for it\n", addr, serverID)
	if !yes {
		if !tty {
			return errors.New("add --yes to join without asking when the code comes from stdin")
		}
		_, _ = fmt.Fprint(os.Stderr, "join? [y/N] ")
		answer, _ := bufio.NewReader(stdin).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			return errors.New("not joined")
		}
	}
	joined, err := hostlink.Join(ctx, dataDir, addr, code, bareVMs)
	if err != nil {
		return err
	}
	switch {
	case bareVMs && joined.Pinned():
		_, _ = fmt.Fprintf(w, "this machine also runs bare VMs for the server, for team %s: each needs a placement grant signed with the key the server showed, which this machine keeps in %s and takes from no later connection\n", joined.Team, hostlink.LinkPath(dataDir))
	case bareVMs:
		_, _ = fmt.Fprintln(w, "--bare-vms: the server showed no placement key, so this machine runs no bare VMs for it")
	}
	if err := hostTeamSessions(w, dataDir, joined, teamSessions); err != nil {
		return err
	}
	if joined.HelloErr != nil {
		_, _ = fmt.Fprintf(w, "joined, but the first hello failed: %v\nthe code is spent and the server holds this machine's key; host serve says hello again\n", joined.HelloErr)
	} else {
		_, _ = fmt.Fprintf(w, "joined as host %s, mode %s; the server runs %s\n", joined.HostID, joined.Mode, joined.PrimaryRelease)
	}
	if noService {
		_, _ = fmt.Fprintf(w, "keep the link with:\n  %s host serve --data-dir %s\n", selfupdate.ServerCommand(), dataDir)
	} else if err := startHostService(w, dataDir); err != nil {
		return fmt.Errorf("joined, but %w", err)
	}
	_, _ = fmt.Fprintf(w, "this machine's key: %s\nkeep it: a super admin compares it with the key the server holds for this host before turning this machine on\n", joined.Fingerprint)
	return nil
}

func startHostService(w io.Writer, dataDir string) error {
	ctx := context.Background()
	if _, err := serversetup.InstallHostUnits(dataDir, func() error {
		_, err := runSystemctl(ctx, "stop", serversetup.RetiredHostFreezeTimer)
		return err
	}); err != nil {
		return err
	}
	// restart, not enable --now: a running host serve read the old link.json.
	for _, args := range [][]string{{"daemon-reload"}, {"enable", serversetup.HostServiceName}, {"restart", serversetup.HostServiceName}} {
		if out, err := exec.Command("systemctl", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
	}
	_, _ = fmt.Fprintf(w, "started %s.service, which keeps the link (%s)\n", serversetup.HostServiceName, serversetup.HostUnitPath)
	return nil
}

// hostStatus prints the link as `host serve` last wrote it.
func hostStatus(w io.Writer, dataDir string, now time.Time) error {
	if joined, err := fleetlink.ReadJoined(dataDir); err == nil {
		return fleetStatus(w, dataDir, joined, now)
	} else if !errors.Is(err, fleetlink.ErrNotJoined) {
		return err
	}
	link, err := hostlink.ReadLink(dataDir)
	if err != nil {
		return fmt.Errorf("%w: %w", errHostNotLinked, err)
	}
	if err = drainStatus(w, dataDir); err != nil {
		return err
	}
	st, err := hostlink.ReadStatus(dataDir)
	if errors.Is(err, fs.ErrNotExist) {
		start := "sudo systemctl start " + serversetup.HostServiceName
		if _, err = os.Stat(serversetup.HostUnitPath); err != nil {
			start = "sudo " + selfupdate.ServerCommand() + " host serve --data-dir " + dataDir
		}
		_, _ = fmt.Fprintf(w, "link: host serve has not run yet (start it with: %s)\n", start)
		return errHostNotLinked
	}
	if err != nil {
		return err
	}
	when := func(t time.Time) string { return t.Local().Format("2006-01-02 15:04:05 MST") }
	switch {
	case now.Sub(st.UpdatedAt) > 3*hostproto.ReportInterval:
		_, _ = fmt.Fprintf(w, "link: host serve is not running; it last wrote at %s that the link was %s\n", when(st.UpdatedAt), st.State)
	case st.State == hostlink.StateConnected:
		_, _ = fmt.Fprintf(w, "link: connected since %s, round trip %.1f ms\n", when(st.Since), st.RoundTripMillis)
	case st.Error != "":
		_, _ = fmt.Fprintf(w, "link: %s since %s: %s\n", st.State, when(st.Since), st.Error)
	default:
		_, _ = fmt.Fprintf(w, "link: %s since %s\n", st.State, when(st.Since))
	}
	_, _ = fmt.Fprintf(w, "server: %s, server id %s", link.Primary, link.ServerID)
	if st.PrimaryRelease != "" {
		_, _ = fmt.Fprintf(w, ", release %s", st.PrimaryRelease)
	}
	hostID := st.HostID
	if hostID == "" {
		hostID = link.HostID
	}
	_, _ = fmt.Fprintf(w, "\nthis machine: host %s", hostID)
	if st.Mode != "" {
		_, _ = fmt.Fprintf(w, ", mode %s", st.Mode)
	}
	_, _ = fmt.Fprintln(w)
	if u := hostfreeze.Unconfirmed(dataDir); u != "" {
		_, _ = fmt.Fprintf(w, "session VMs: freeze not confirmed, %s\n", u)
	}
	if st.State != hostlink.StateConnected || now.Sub(st.UpdatedAt) > 3*hostproto.ReportInterval {
		return errHostNotLinked
	}
	return nil
}
