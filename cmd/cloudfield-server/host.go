package main

import (
	"bufio"
	"cmp"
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
	"unicode"
	"unicode/utf8"

	"golang.org/x/term"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostfreeze"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/server"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"

	fleetv1 "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
)

const hostUsage = `usage: cloudfield-server host join-code [--address <host:port>] [--config <file>]
       cloudfield-server host join <server host:port> [--name <name>] [--data-dir <dir>] [--yes] [--no-service] [--bare-vms]
       cloudfield-server host serve [--data-dir <dir>]
       cloudfield-server host status [--data-dir <dir>]
       cloudfield-server host drain [--data-dir <dir>] [--cancel]
       cloudfield-server host discard-sessions [--data-dir <dir>] [--yes]
       cloudfield-server host list [--config <file>]
       cloudfield-server host remove <host-id> [--config <file>]
       cloudfield-server host freeze-group [--data-dir <dir>] [--reason stopped|sleep]`

// workerPreviewEnv turns on the commands of hostPreviewUsage. Without it
// set to 1 they, their flags and their usage lines do not exist.
const workerPreviewEnv = "CLOUDFIELD_WORKER_PREVIEW"

const hostPreviewUsage = `
       cloudfield-server host join --fleet <file> [--token-file <file>] [--data-dir <dir>] [--no-service]
       cloudfield-server host selftest [--data-dir <dir>] [--profile shared|control|own]`

func workerPreview() bool { return os.Getenv(workerPreviewEnv) == "1" }

func hostUsageText() string {
	if workerPreview() {
		return named(hostUsage + hostPreviewUsage)
	}
	return named(hostUsage)
}

// errHostNotLinked makes host status exit 3, as edge status does when not
// connected.
var errHostNotLinked = errors.New("the link to the main machine is not connected")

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
	if !preview && sub == "selftest" {
		return unknownHostCommand(sub)
	}
	var yes, noService, cancel, bareVMs *bool
	fleet, tokenFile, profile, name := new(string), new(string), new(string), new(string)
	switch sub {
	case "join":
		bareVMs = fset.Bool("bare-vms", false, "also run bare VMs for the main machine: VMs made from an image by its digest, with no home, login or network, each ended at a time this machine enforces")
		yes = fset.Bool("yes", false, "join without asking; the code is still read from stdin")
		fset.StringVar(name, "name", "", "what people see this machine as, such as build-box; asked for without it, and this machine's hostname with --yes")
		noService = fset.Bool("no-service", false, "do not install and start "+serversetup.HostServiceName+".service; run `"+selfupdate.ServerCommand()+" host serve` yourself")
		if preview {
			fset.StringVar(fleet, "fleet", "", "join the fleet service this JSON file names (url, pin, identity) instead of one server")
			fset.StringVar(tokenFile, "token-file", "", "with --fleet: the file that holds the join token; without it the token is read from stdin")
		}
	case "drain":
		cancel = fset.Bool("cancel", false, "end a drain that this command started")
	case "discard-sessions":
		yes = fset.Bool("yes", false, "delete them without asking")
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
		if (primary == "") == (*fleet == "") || (*fleet == "" && *tokenFile != "") || (*fleet != "" && *bareVMs) {
			return errors.New(hostUsageText())
		}
		if *fleet != "" {
			return hostFleetJoin(context.Background(), os.Stdout, os.Stdin, dir, *fleet, *tokenFile, *noService)
		}
		return hostJoin(context.Background(), os.Stdout, os.Stdin, dir, primary, *name, *yes, *noService, *bareVMs)
	case "serve":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if joined, err := fleetlink.ReadJoined(dir); err == nil && !joined.OfServer {
			return hostFleetServe(ctx, dir)
		} else if err != nil && !errors.Is(err, fleetlink.ErrNotJoined) {
			return err
		}
		return hostServe(ctx, dir)
	case "status":
		return hostStatus(os.Stdout, dir, time.Now())
	case "selftest":
		return hostSelfTest(context.Background(), os.Stdout, fleetMachine(dir), *profile)
	case "discard-sessions":
		if os.Geteuid() != 0 {
			return errors.New("deleting this machine's sessions needs root: run it with sudo")
		}
		ask := askYes(os.Stdin)
		if *yes {
			ask = nil
		}
		return discardSessions(context.Background(), os.Stdout, dir, ask)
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
		return fmt.Errorf("unknown host command %q (want join-code, join, serve, status, drain, discard-sessions, list, remove, selftest or freeze-group)", sub)
	}
	return fmt.Errorf("unknown host command %q (want join-code, join, serve, status, drain, discard-sessions, list, remove or freeze-group)", sub)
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
	if err := db.SetHostJoinCode(ctx, hostproto.HashJoinCode(normalized), expires, hostproto.JoinCodeAttempts, ""); err != nil {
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
//
// Without noService the machine is to run the server's sessions: it is
// checked before the code is used up, given what session VMs need, and its
// service is started and waited for until it says what it can do.
func hostJoin(ctx context.Context, w io.Writer, stdin io.Reader, dataDir, addr, name string, yes, noService, bareVMs bool) error {
	if _, _, err := hostproto.ParseJoinCode(addr); err == nil {
		return errors.New("that is the join code, not the main machine's address: give the host:port `cloudfield-server host join-code` printed, and paste the code when asked")
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return fmt.Errorf("%q: want the main machine's host:port, as `cloudfield-server host join-code` printed it: %w", addr, err)
	}
	if err := hostlink.RefuseServerDataDir(dataDir); err != nil {
		return err
	}
	if err := refuseFleetWorker(dataDir); err != nil {
		return err
	}
	if !noService && os.Geteuid() != 0 {
		return fmt.Errorf("installing %s.service needs root: run it with sudo, or add --no-service and run `%s host serve` yourself", serversetup.HostServiceName, selfupdate.ServerCommand())
	}
	if err := checkMachineName(name); err != nil {
		return err
	}
	resume, err := settleEarlierJoin(ctx, w, dataDir, addr, noService)
	if err != nil {
		return err
	}
	sessions := !noService && !bareVMs
	if sessions {
		if err = checkSessionHost(dataDir); err != nil {
			return err
		}
	}
	var code string
	if !resume {
		if code, name, err = askToJoin(w, stdin, addr, name, yes, sessions); err != nil {
			return err
		}
	}
	if sessions {
		if err = prepareVMHost(ctx, w, selfupdate.DefaultChecker().BaseURL(), server.DefaultVMKernel, dataDir); err != nil {
			if resume {
				return fmt.Errorf("the join is not finished; run the same command again: %w", err)
			}
			return fmt.Errorf("nothing was joined and the join code is not used up: %w", err)
		}
	}
	unlock, err := fleetlink.LockJoin(dataDir)
	if err != nil {
		return err
	}
	defer unlock()
	// Looked at again under the lock: a fleet join may have ended while
	// the code was read.
	if err = refuseFleetWorker(dataDir); err != nil {
		return err
	}
	if err = checkJoinRecord(dataDir, addr, resume); err != nil {
		return err
	}
	var joined *hostlink.Joined
	if resume {
		joined, err = hostlink.Resume(ctx, dataDir, name)
	} else {
		joined, err = hostlink.Join(ctx, dataDir, addr, code, name, bareVMs)
	}
	if err != nil {
		return err
	}
	// The service enrols this machine under the same lock.
	unlock()
	switch {
	case bareVMs && joined.Pinned():
		_, _ = fmt.Fprintf(w, "this machine also runs bare VMs for the main machine, for team %s: each needs a placement grant signed with the key the main machine showed, which this machine keeps in %s and takes from no later connection\n", joined.Team, hostlink.LinkPath(dataDir))
	case bareVMs:
		_, _ = fmt.Fprintln(w, "--bare-vms: the main machine showed no placement key, so this machine runs no bare VMs for it")
	}
	switch {
	case joined.HelloErr != nil:
		_, _ = fmt.Fprintf(w, "this machine joined the main machine, but its first report did not arrive: %v\nthe join code is used up and the main machine holds this machine's key; host serve reports again\n", joined.HelloErr)
	case joined.PrimaryRelease == "":
		_, _ = fmt.Fprintln(w, "this machine joined the main machine")
	default:
		_, _ = fmt.Fprintf(w, "this machine joined the main machine, which runs %s\n", joined.PrimaryRelease)
	}
	if noService {
		_, _ = fmt.Fprintf(w, "keep the link with:\n  %s host serve --data-dir %s\n", selfupdate.ServerCommand(), dataDir)
	} else if err := startHostService(w, dataDir); err != nil {
		return fmt.Errorf("joined, but %w", err)
	}
	_, _ = fmt.Fprintf(w, "this machine's key: %s\nkeep it: a super admin compares it with the key the main machine shows for this machine before turning it on\n", joined.Fingerprint)
	if sessions {
		return awaitSessionHost(ctx, w, dataDir)
	}
	return nil
}

// checkMachineName is nil for a name the server lists a machine under.
// None at all is this machine's hostname.
func checkMachineName(name string) error {
	if utf8.RuneCountInString(name) > 64 || strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Errorf("--name %q: a machine's name is at most 64 characters on one line", name)
	}
	return nil
}

// countOf is n things, in words.
func countOf(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return fmt.Sprintf("%d %ss", n, thing)
}

func isYes(answer string) bool {
	a := strings.ToLower(strings.TrimSpace(answer))
	return a == "y" || a == "yes"
}

func askYes(stdin io.Reader) func(string) (bool, error) {
	return func(question string) (bool, error) {
		if file, ok := stdin.(*os.File); !ok || !term.IsTerminal(int(file.Fd())) {
			return false, errors.New("add --yes to go on without a terminal to ask on")
		}
		_, _ = fmt.Fprint(os.Stderr, question)
		answer, _ := bufio.NewReader(stdin).ReadString('\n')
		return isYes(answer), nil
	}
}

// askToJoin reads the join code and, unless yes, has the person name the
// machine and agree to what the join does. joinName is name where one was
// given.
func askToJoin(w io.Writer, stdin io.Reader, addr, name string, yes, sessions bool) (code, joinName string, err error) {
	file, isFile := stdin.(*os.File)
	tty := isFile && term.IsTerminal(int(file.Fd()))
	if tty {
		_, _ = fmt.Fprint(os.Stderr, "join code from `cloudfield-server host join-code` on the main machine, input hidden: ")
		raw, readErr := term.ReadPassword(int(file.Fd()))
		_, _ = fmt.Fprintln(os.Stderr)
		if readErr != nil {
			return "", "", fmt.Errorf("read the join code: %w", readErr)
		}
		code = string(raw)
	} else {
		lines := bufio.NewScanner(stdin)
		for code == "" && lines.Scan() {
			code = strings.TrimSpace(lines.Text())
		}
		if err = lines.Err(); err != nil {
			return "", "", fmt.Errorf("read the join code from stdin: %w", err)
		}
	}
	_, serverID, err := hostproto.ParseJoinCode(code)
	if err != nil {
		return "", "", err
	}
	if !yes && !tty {
		return "", "", errors.New("add --yes to join without asking when the code comes from stdin")
	}
	lines := bufio.NewReader(stdin)
	if !yes && name == "" {
		_, _ = fmt.Fprintf(os.Stderr, "name for this machine [%s]: ", hostlink.MachineName())
		answer, _ := lines.ReadString('\n')
		name = strings.TrimSpace(answer)
		if err = checkMachineName(name); err != nil {
			return "", "", err
		}
	}
	name = cmp.Or(name, hostlink.MachineName())
	_, _ = fmt.Fprintf(w, "this machine joins the main machine at %s, server id %s, as %q: sessions of that server run here\n", addr, serverID, name)
	if sessions {
		_, _ = fmt.Fprintln(w, "it installs the packages session VMs need that are missing, Cloud Hypervisor and the guest kernel, and follows the main machine's updates by itself")
	}
	if !yes {
		_, _ = fmt.Fprint(os.Stderr, "join? [y/N] ")
		answer, _ := lines.ReadString('\n')
		if !isYes(answer) {
			return "", "", errors.New("not joined")
		}
	}
	return code, name, nil
}

// settleEarlierJoin deals with a join this machine made before. A machine
// its server removed is made ready to join again: it forgets the join and
// the key, which the server refuses for good, unless it still holds
// sessions. A join to addr that was cut short is to be finished with the
// key it has: resume. Any other join stays, and so does one whose server
// cannot be asked, which may still list this machine.
func settleEarlierJoin(ctx context.Context, w io.Writer, dataDir, addr string, noService bool) (resume bool, err error) {
	link, err := hostlink.ReadLink(dataDir)
	if errors.Is(err, hostlink.ErrNotJoined) || err == nil && link.Pinned() {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	joined, err := fleetlink.ReadJoined(dataDir)
	if err != nil && !errors.Is(err, fleetlink.ErrNotJoined) {
		return false, err
	}
	if err == nil && !joined.OfServer {
		return false, nil
	}
	enrolled := err == nil
	// forgetJoin deletes the key last but for the link: a link with neither
	// key nor enrolment is a forget that was cut short.
	_, err = os.Stat(hostlink.KeyPath(dataDir))
	removed := !enrolled && errors.Is(err, fs.ErrNotExist)
	if !removed {
		if removed, err = hostlink.Removed(ctx, dataDir); err != nil {
			return false, fmt.Errorf("this machine already joined the main machine at %s, which cannot be asked whether it still lists it, so nothing was changed: %w", link.Primary, err)
		}
	}
	if !removed {
		_, unitErr := os.Stat(serversetup.HostUnitPath)
		unfinished := !enrolled || !noService && errors.Is(unitErr, fs.ErrNotExist)
		if unfinished && link.Primary == addr {
			_, _ = fmt.Fprintf(w, "an earlier join to the main machine at %s was not finished: this goes on with it, and needs no join code\n", addr)
			return true, nil
		}
		if unfinished {
			return false, fmt.Errorf("an earlier join of this machine, to the main machine at %s, was not finished. To finish it: sudo %s host join %s. To join elsewhere, first remove this machine on that server",
				link.Primary, selfupdate.ServerCommand(), link.Primary)
		}
		return false, fmt.Errorf("this machine already joined the main machine at %s; see `%s host status`. To join again or elsewhere, first remove it on that server: sudo %s host remove %s",
			link.Primary, selfupdate.ServerCommand(), selfupdate.ServerCommand(), link.HostID)
	}
	held, err := heldSessions(dataDir)
	if err != nil {
		return false, err
	}
	if len(held) > 0 {
		return false, fmt.Errorf("the main machine at %s removed this machine, and it still holds %s of that server. First delete what is left, with any work that was not saved: sudo %s host discard-sessions", link.Primary, countOf(len(held), "session"), selfupdate.ServerCommand())
	}
	if !noService {
		if err = stopHostService(ctx); err != nil {
			return false, err
		}
	}
	unlock, err := fleetlink.LockJoin(dataDir)
	if err != nil {
		return false, err
	}
	defer unlock()
	if now, readErr := hostlink.ReadLink(dataDir); readErr != nil || now.Primary != link.Primary || now.ServerID != link.ServerID || now.HostID != link.HostID {
		return false, errJoinChanged
	}
	if err = forgetJoin(dataDir); err != nil {
		return false, fmt.Errorf("forget the join the main machine at %s ended: %w", link.Primary, err)
	}
	_, _ = fmt.Fprintf(w, "the main machine at %s had removed this machine: it joins as a new one, with a new key\n", link.Primary)
	return false, nil
}

var errJoinChanged = errors.New("another command changed what this machine joined meanwhile, so nothing was changed: run host join again")

// checkJoinRecord is nil while the machine's join is still as
// settleEarlierJoin left it for addr. The caller holds the join lock.
func checkJoinRecord(dataDir, addr string, resume bool) error {
	link, err := hostlink.ReadLink(dataDir)
	_, enrolErr := fleetlink.ReadJoined(dataDir)
	switch {
	case err != nil && !errors.Is(err, hostlink.ErrNotJoined):
		return err
	case err == nil && link.Pinned():
		return nil
	case resume && (err != nil || link.Primary != addr):
		return errJoinChanged
	case !resume && (err == nil || !errors.Is(enrolErr, fleetlink.ErrNotJoined)):
		return errJoinChanged
	}
	return nil
}

// forgetJoin deletes this machine's key and everything `host join` and
// `host serve` keep of a server, but the lock of a join and the log of
// freezes.
func forgetJoin(dataDir string) error {
	host := filepath.Join(dataDir, "host")
	entries, err := os.ReadDir(host)
	if err != nil {
		return err
	}
	// link.json goes last: with it there, the next join begins a forget that
	// was cut short again.
	for _, e := range entries {
		if n := e.Name(); n == "join.lock" || n == "freeze.jsonl" || n == filepath.Base(hostlink.LinkPath(dataDir)) {
			continue
		}
		if err = os.RemoveAll(filepath.Join(host, e.Name())); err != nil {
			return err
		}
	}
	if err = os.Remove(hostlink.KeyPath(dataDir)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Remove(hostlink.LinkPath(dataDir))
}

// stopHostService stops host serve, where its unit is installed.
func stopHostService(ctx context.Context) error {
	if _, err := os.Stat(serversetup.HostUnitPath); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	_, err := runSystemctl(ctx, "stop", serversetup.HostServiceName)
	return err
}

// joinWait is how long host join waits for the service it started to
// finish this machine's checks.
var joinWait = 90 * time.Second

// awaitSessionHost waits until host serve said what this machine can do,
// and prints it. What it says goes on being true or not after that: the
// service keeps trying whatever is missing.
func awaitSessionHost(ctx context.Context, w io.Writer, dataDir string) error {
	_, _ = fmt.Fprintln(w, "checking this machine with the main machine ...")
	began := time.Now()
	for time.Since(began) < joinWait {
		st, err := fleetlink.ReadStatus(dataDir)
		if err == nil && st.Accepted && st.State != fleetv1.StateTesting {
			if st.State == fleetv1.StateReady {
				_, _ = fmt.Fprintln(w, "done: this machine can run sessions. It takes none until a super admin turns it on in the dashboard, under Machines")
				return nil
			}
			break
		}
		if state, stateErr := readOwnState(dataDir); stateErr == nil && state.Enrol == hostlink.ErrNoFleet.Error() {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	_, _ = fmt.Fprintf(w, "joined, but this machine cannot run sessions yet. It keeps trying; see how it goes with: sudo %s host status\n", selfupdate.ServerCommand())
	return ownStatus(w, dataDir, true)
}

// removedStatus says what is left on a machine its server removed, and
// what to do with it.
func removedStatus(w io.Writer, dataDir string) error {
	held, err := heldSessions(dataDir)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(w, "the main machine removed this machine")
	if len(held) > 0 {
		_, _ = fmt.Fprintf(w, "it still holds %s, kept stopped. To delete what is left, with any work that was not saved: sudo %s host discard-sessions\n", countOf(len(held), "session"), selfupdate.ServerCommand())
	}
	copies, err := vmimage.SavedBases(filepath.Join(dataDir, "vm", "images"))
	if err != nil {
		return err
	}
	if copies > 0 {
		_, _ = fmt.Fprintf(w, "it still holds %s, which hold no unsaved work; host serve deletes each once no session here uses it, and host discard-sessions deletes them with the sessions\n", countOfCopies(copies))
	}
	_, _ = fmt.Fprintf(w, "to join again, make a new code on the main machine and run: sudo %s host join <address>\n", selfupdate.ServerCommand())
	return nil
}

func countOfCopies(n int) string {
	if n == 1 {
		return "1 copy of a saved environment"
	}
	return fmt.Sprintf("%d copies of saved environments", n)
}

// refuseFleetWorker is nil on a machine that joined no fleet but the server
// it is a host of.
func refuseFleetWorker(dataDir string) error {
	joined, err := fleetlink.ReadJoined(dataDir)
	if err == nil && joined.OfServer {
		return nil
	}
	if err == nil {
		return fmt.Errorf("this machine is worker %s of the fleet at %s and cannot also join one Cloudfield server: use another machine", joined.WorkerID, joined.URL)
	}
	if !errors.Is(err, fleetlink.ErrNotJoined) {
		return fmt.Errorf("cannot tell whether this machine is a worker of a fleet, so it does not join a server: %w", err)
	}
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
	if joined, err := fleetlink.ReadJoined(dataDir); err == nil && !joined.OfServer {
		return fleetStatus(w, dataDir, joined, now)
	} else if err != nil && !errors.Is(err, fleetlink.ErrNotJoined) {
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
	removed := st.State == hostlink.StateRefused && st.Error == sshd.BannerNotAHost
	when := func(t time.Time) string { return t.Local().Format("2006-01-02 15:04:05 MST") }
	switch {
	case now.Sub(st.UpdatedAt) > 3*hostproto.ReportInterval:
		_, _ = fmt.Fprintf(w, "link: host serve is not running; it last wrote at %s that the link was %s\n", when(st.UpdatedAt), st.State)
	case st.State == hostlink.StateConnected:
		_, _ = fmt.Fprintf(w, "link: connected since %s, round trip %.1f ms\n", when(st.Since), st.RoundTripMillis)
	case st.Error != "" && !removed:
		_, _ = fmt.Fprintf(w, "link: %s since %s: %s\n", st.State, when(st.Since), st.Error)
	default:
		_, _ = fmt.Fprintf(w, "link: %s since %s\n", st.State, when(st.Since))
	}
	_, _ = fmt.Fprintf(w, "main machine: %s, server id %s", link.Primary, link.ServerID)
	if st.PrimaryRelease != "" {
		_, _ = fmt.Fprintf(w, ", release %s", st.PrimaryRelease)
	}
	hostID := st.HostID
	if hostID == "" {
		hostID = link.HostID
	}
	_, _ = fmt.Fprintf(w, "\nthis machine: %s", hostID)
	if st.Mode != "" {
		_, _ = fmt.Fprintf(w, ", %s", machineMode(domain.HostMode(st.Mode)))
	}
	if st.Mode == string(domain.HostOff) {
		_, _ = fmt.Fprint(w, ": no new session starts here")
	}
	_, _ = fmt.Fprintln(w)
	linked := st.State == hostlink.StateConnected && now.Sub(st.UpdatedAt) <= 3*hostproto.ReportInterval
	report := func(w io.Writer, dataDir string) error { return ownStatus(w, dataDir, linked) }
	if removed {
		report = removedStatus
	}
	if err = report(w, dataDir); err != nil {
		return err
	}
	if u := hostfreeze.Unconfirmed(dataDir); u != "" {
		_, _ = fmt.Fprintf(w, "session VMs: freeze not confirmed, %s\n", u)
	}
	if !linked {
		return errHostNotLinked
	}
	return nil
}
