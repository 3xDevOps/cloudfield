package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/serverunit"
	"github.com/cloudfield-ai/cloudfield/internal/shellquote"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/version"
)

func init() {
	register(command{
		name:  "update",
		short: "update this binary (and cloudfield-server beside it) to a release",
		usage: "cloudfield update [--check [--json]] [--version <tag>] [--no-app] [--force]\n" +
			"cloudfield update --auto on|off\n" +
			"cloudfield update --apk <tag>",
		example: "cloudfield update --check --json\n" +
			"cloudfield update\n" +
			"cloudfield update --auto off",
		flags: true,
		run:   runUpdate,
	})
}

func runUpdate(args []string) error {
	fs := newFlagSet("update")
	tag := fs.String("version", "", "release tag to install (default: latest)")
	check := fs.Bool("check", false, "only report whether an update is available")
	jsonOut := fs.Bool("json", false, "with --check, print the check as one JSON line")
	noApp := fs.Bool("no-app", false, "skip rebuilding the installed desktop app")
	force := fs.Bool("force", false, "install even when the linked server has not been updated to the release first")
	auto := fs.String("auto", "", "`on or off`: whether a command the server refuses because this client is too old updates the client and runs again (default on)")
	apk := fs.String("apk", "", "print the signed SHA-256 and size of `tag`'s Android APK, which the Android app checks before it installs one")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	autoGiven := false
	fs.Visit(func(f *flag.Flag) { autoGiven = autoGiven || f.Name == "auto" })
	if autoGiven {
		if fs.NFlag() > 1 {
			return errors.New("--auto saves a setting and installs nothing; give it alone")
		}
		return setAutoUpdate(*auto)
	}
	if *apk != "" && fs.NFlag() > 1 {
		return errors.New("--apk installs nothing; give it alone")
	}
	if *jsonOut && !*check {
		return errors.New(named("--json only reports a check; re-run as: cloudfield update --check --json"))
	}
	if *check && *tag != "" {
		return errors.New("--version installs a tag and --check installs nothing; pick one")
	}
	if *check && *noApp {
		return errors.New("--no-app skips part of an install and --check installs nothing; pick one")
	}
	if *check && *force {
		return errors.New("--force skips a check before an install and --check installs nothing; pick one")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if *apk != "" {
		return printAPK(ctx, os.Stdout, "https://github.com/"+selfupdate.Repo, *apk)
	}
	if *check {
		return reportCheck(ctx, *jsonOut)
	}
	if app := os.Getenv(selfupdate.PackagedEnv); app != "" {
		return fmt.Errorf("this cloudfield is part of the %s, which installs its updates; update the %s instead", app, app)
	}

	if handed, err := handOffToServerUpdate(ctx, *tag, os.Stdout); handed || err != nil {
		return err
	}
	base := "https://github.com/" + selfupdate.Repo
	var (
		server linkedServer
		latest selfupdate.Check
	)
	if !*force {
		server = probeLinkedServer(ctx)
	}
	if match := matchServer(server); *tag == "" && match != "" {
		if err := selfupdate.RefuseDowngrade(ctx, base, match); err != nil {
			return err
		}
		*tag = match
		fmt.Printf("installing %s to match the server\n", *tag)
	} else if *tag == "" {
		channel := func(context.Context) string { return server.channel }
		if *force {
			channel = cli.DefaultLinkChannel
		}
		checker, err := cli.NewFollowedChecker(base, time.Hour, channel)
		if err != nil {
			return err
		}
		got, err := checker.CheckFresh(ctx)
		if err != nil {
			return err
		}
		latest = got
		if !got.UpdateAvailable {
			printCheck(got)
			return reportBinary()
		}
		*tag = got.Latest
	} else if version.Version == *tag {
		fmt.Printf("already on %s\n", *tag)
		return reportBinary()
	}

	if err := serverFirst(os.Stdout, targetRelease(*tag, latest, server), server); err != nil {
		return err
	}

	self, err := executablePath()
	if err != nil {
		return err
	}
	if err = checkServerSchema(ctx, base, *tag, self); err != nil {
		return err
	}

	if err = selfupdate.CheckWritable(filepath.Dir(self)); err != nil {
		return err
	}
	fmt.Printf("updating cloudfield %s -> %s\n", version.String(), *tag)
	replaced, err := updateLocked(ctx, base, *tag, self)
	for _, path := range replaced {
		fmt.Printf("updated %s\n", path)
	}
	if err != nil {
		return err
	}
	if err = linkBinaries(replaced); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "warning:", err)
	}
	if len(replaced) > 1 {
		fmt.Printf("cloudfield-server on disk is now %s; the running server keeps its old version until you restart it: sudo systemctl restart %s\n", *tag, serverunit.Name)
		if offerSysbox(ctx, "/etc/os-release", dockerRuntimes) {
			fmt.Println("Let agents use Docker inside sessions: sudo cloudfield-server sysbox install (or Settings → Server in the dashboard)")
		}
	}
	warnShadowed(os.Stderr, replaced[0])
	if *noApp {
		return nil
	}
	// replaced[0] is this CLI's own path with its symlinks resolved, which
	// is where the new binary now sits.
	return rebuildDesktopApp(replaced[0])
}

// updateLocked is selfUpdate under the lock automatic updates take. A
// directory that takes no lock file does not stop an update asked for.
func updateLocked(ctx context.Context, base, tag, self string) ([]string, error) {
	unlock, err := selfupdate.Lock(self, selfupdate.LockWait)
	if errors.Is(err, selfupdate.ErrLocked) {
		return nil, err
	}
	if err == nil {
		defer unlock()
		selfupdate.RemoveStaleStaged(self)
	}
	return selfUpdate(ctx, base, tag)
}

// The update and the links after it, behind variables so a test can
// install nothing and make the links fail.
var (
	selfUpdate   = selfupdate.Update
	linkBinaries = selfupdate.LinkAll
)

// The calls the hand-off makes, behind variables so a test can stand in
// for systemd and for replacing the process.
var (
	systemctlShowServer = func(ctx context.Context) ([]byte, error) {
		return exec.CommandContext(ctx, "systemctl", "show", "cloudfield-server", "-p", "LoadState", "-p", "User").Output()
	}
	execProcess = syscall.Exec
)

// handOffToServerUpdate replaces this process with `cloudfield-server update`
// on a host that runs cloudfield-server as a root systemd unit (a unit with a
// non-root User= is refused by cloudfield-server update): that command
// preflights, swaps, restarts the unit and rolls back a failed start,
// which this one does not. A Linux box with cloudfield-server beside the CLI
// but no unit, a developer's foreground server, is left to the caller.
// The desktop app is only named, never rebuilt. handed is false when
// nothing was done.
func handOffToServerUpdate(ctx context.Context, tag string, out io.Writer) (handed bool, err error) {
	if runtime.GOOS != "linux" {
		return false, nil
	}
	self, err := executablePath()
	if err != nil {
		return false, err
	}
	server := filepath.Join(filepath.Dir(self), "cloudfield-server")
	if _, err := os.Stat(server); err != nil || !rootUnitLoaded(ctx) {
		return false, nil
	}
	argv := []string{server, "update"}
	if tag != "" {
		argv = append(argv, "--version", tag)
	}
	if who, err := lookupRealUser(); err == nil {
		if app, ok := installedDesktopApp(runtime.GOOS, who); ok {
			_, _ = fmt.Fprintf(out, "the desktop app at %s is not rebuilt on a server host; rebuild it with: %s\n",
				app, strings.Join(rebuildAppArgv(self, who, false), " "))
		}
	}
	_, _ = fmt.Fprintf(out, "this is a server host; handing off to: sudo %s\n", strings.Join(argv, " "))
	if err := execProcess(server, argv, os.Environ()); err != nil {
		return false, fmt.Errorf("session %s: %w", strings.Join(argv, " "), err)
	}
	return true, nil
}

// rootUnitLoaded is true when the cloudfield-server unit exists and runs as
// root, which is User= empty or "root".
func rootUnitLoaded(ctx context.Context) bool {
	out, err := systemctlShowServer(ctx)
	if err != nil {
		return false
	}
	loaded, user := false, "root"
	for _, line := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(line, "LoadState="); ok {
			loaded = v == "loaded"
		} else if v, ok := strings.CutPrefix(line, "User="); ok && v != "" {
			user = v
		}
	}
	return loaded && user == "root"
}

func executablePath() (string, error) {
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		return "", fmt.Errorf("locate this binary: %w", err)
	}
	return self, nil
}

// checkServerSchema refuses tag on a server host - a Linux box with
// cloudfield-server beside self, which selfupdate.Update replaces too - when
// the release's server does not know the schema this build's server
// migrates the database to: it could not open the database.
func checkServerSchema(ctx context.Context, base, tag, self string) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(self), "cloudfield-server")); err != nil {
		return nil
	}
	m, err := selfupdate.FetchManifestFrom(ctx, base, tag)
	if err != nil {
		return err
	}
	if m.StoreSchema < store.SchemaVersion() {
		return fmt.Errorf("refusing to install cloudfield-server %s: it knows store schema %d and this build's server migrates the database to schema %d",
			tag, m.StoreSchema, store.SchemaVersion())
	}
	return nil
}

// linkedServer is what the server-first check needs from the linked
// server; reachable is false when there is no link or no answer.
type linkedServer struct {
	reachable bool
	version   string
	channel   string
	build     int
	hotfix    int
	admin     bool
	capable   bool
	manual    []string
}

// probeLinkedServer asks the linked server for its version, this member's
// role, and whether it can update itself. Anything that stops the answer
// - no link, an unreachable server - reports it unreachable: the client
// update never depends on the server.
func probeLinkedServer(ctx context.Context) linkedServer {
	cfg, err := cli.Load()
	if err != nil {
		return linkedServer{}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := cli.DialContext(ctx, cfg)
	if err != nil {
		return linkedServer{}
	}
	defer func() { _ = conn.Close() }()
	// Calls take no context; closing the connection is what ends one
	// stalled past the timeout.
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	c, err := conn.Control()
	if err != nil {
		return linkedServer{}
	}
	defer func() { _ = c.Close() }()
	var info protocol.ServerInfoResult
	if err := c.Call(protocol.MethodServerInfo, struct{}{}, &info); err != nil {
		return linkedServer{}
	}
	out := linkedServer{reachable: true, version: info.ServerVersion, build: info.Build, hotfix: info.Hotfix, admin: cli.ServerAdmin(info)}
	var status protocol.ServerUpdateStatusResult
	if err := c.Call(protocol.MethodServerUpdateStatus, struct{}{}, &status); err == nil {
		out.capable, out.manual, out.channel = status.Capable, status.ManualCommands, status.Channel
	}
	return out
}

// matchServer is the release to install with no --version when the linked
// server runs a newer release than this client: exactly the server's, so
// the client catches up without moving ahead of it. Empty means the latest
// release.
func matchServer(server linkedServer) string {
	if !server.reachable {
		return ""
	}
	return cli.MatchServer(selfupdate.Running(), server.release())
}

func (s linkedServer) release() selfupdate.Release {
	return selfupdate.Release{Version: s.version, Build: s.build, Hotfix: s.hotfix}
}

// targetRelease is tag with the build this client knows for it: the
// linked server's when it is the server's release, the release check's
// when it is the latest.
func targetRelease(tag string, latest selfupdate.Check, server linkedServer) selfupdate.Release {
	switch {
	case server.reachable && tag == version.ReleaseCore(server.version):
		r := server.release()
		r.Version = tag
		return r
	case tag == latest.Latest:
		return latest.LatestRelease()
	}
	return selfupdate.Release{Version: tag}
}

// serverFirst refuses to move this client past a linked server that its
// admin can update: the server goes first, and only to a release every
// client can install. A member who cannot update the server is told who
// can and the install goes ahead, as it does when the server is
// unreachable or already current.
func serverFirst(w io.Writer, target selfupdate.Release, server linkedServer) error {
	if !server.reachable || !selfupdate.Ahead(target, server.release()) {
		return nil
	}
	running := printable(server.version)
	switch {
	case cli.ServerFirst(server.release(), target, server.admin, server.capable):
		return fmt.Errorf(named("update the server first: cloudfield server update (the server runs %s and this installs %s; --force skips this check)"),
			running, target.Version)
	case server.admin:
		_, _ = fmt.Fprintf(w, "the server runs %s; update it first on the server host: %s\n", running, printable(strings.Join(server.manual, ", then ")))
	default:
		_, _ = fmt.Fprintf(w, "the server runs %s; ask a super admin to run: cloudfield server update\n", running)
	}
	return nil
}

func dockerRuntimes(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{json .Runtimes}}").Output()
	return string(out), err
}

// offerSysbox is true on a Debian or Ubuntu host whose Docker answers and
// lacks the sysbox-runc runtime.
func offerSysbox(ctx context.Context, osRelease string, runtimes func(context.Context) (string, error)) bool {
	data, err := os.ReadFile(osRelease)
	if err != nil {
		return false
	}
	var debian bool
	for _, line := range strings.Split(string(data), "\n") {
		key, value, _ := strings.Cut(line, "=")
		if key == "ID" || key == "ID_LIKE" {
			debian = debian || slices.ContainsFunc(strings.Fields(strings.Trim(value, `"`)), func(id string) bool {
				return id == "debian" || id == "ubuntu"
			})
		}
	}
	if !debian {
		return false
	}
	out, err := runtimes(ctx)
	return err == nil && !strings.Contains(out, "sysbox-runc")
}

// reportBinary names the binary a no-op update looked at. Without it,
// "already on the latest release" reads as an answer about the cloudfield the
// shell runs, which sudo and PATH order can make a different file.
func reportBinary() error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate this binary: %w", err)
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return fmt.Errorf("resolve this binary: %w", err)
	}
	fmt.Printf("this binary is %s\n", self)
	warnShadowed(os.Stderr, self)
	// Restore cfd quietly. Startup already warns about unwritable directories.
	_ = selfupdate.Link(filepath.Dir(self))
	return nil
}

func warnShadowed(w io.Writer, self string) {
	onPath, err := exec.LookPath("cloudfield")
	if err != nil {
		return
	}
	a, errA := os.Stat(onPath)
	b, errB := os.Stat(self)
	if errA != nil || errB != nil || os.SameFile(a, b) {
		return
	}
	_, _ = fmt.Fprintf(w, "warning: cloudfield in PATH is %s, a different binary; update it with: %s update\n", onPath, shellquote.Quote(onPath))
}

// reportCheck prints the release check and exits 0 whatever it says: a
// caller polling for an update wants an answer, not an exit status.
func reportCheck(ctx context.Context, asJSON bool) error {
	checker, err := cli.NewFollowedChecker("https://github.com/"+selfupdate.Repo, time.Hour, cli.DefaultLinkChannel)
	if err != nil {
		return err
	}
	got, err := checker.Check(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		line, err := json.Marshal(got)
		if err != nil {
			return err
		}
		fmt.Println(string(line))
		return nil
	}
	printCheck(got)
	printAutoUpdate()
	return nil
}

// printAPK prints what tag's signed manifest says its Android APK is.
func printAPK(ctx context.Context, w io.Writer, base, tag string) error {
	const name = "cloudfield-android.apk"
	m, err := selfupdate.FetchManifestFrom(ctx, base, tag)
	if err != nil {
		return err
	}
	apk, ok := m.Assets[name]
	if !ok {
		return fmt.Errorf("release %s does not publish %s", tag, name)
	}
	_, err = fmt.Fprintln(w, apk.SHA256, apk.Size)
	return err
}

// updateCommand is the command that updates this binary: root-owned
// installs, the default from scripts/install.sh, need sudo.
func updateCommand() string {
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		return "cloudfield update"
	}
	return updateCommandFor(self)
}

func updateCommandFor(self string) string {
	command := selfupdate.CommandName(self) + " update"
	if errors.Is(selfupdate.CheckWritable(filepath.Dir(self)), os.ErrPermission) {
		return "sudo " + command
	}
	return command
}

func printCheck(got selfupdate.Check) {
	switch {
	case got.Disabled:
		fmt.Printf("release checks are off: %s is set (running %s)\n", selfupdate.OptOutEnv, version.String())
	case got.Dev:
		fmt.Printf("dev build (%s); releases are not checked\n", version.String())
	case got.UpdateAvailable && got.Packaged != "":
		fmt.Printf("update available: %s (running %s); update the %s\n", got.Latest, version.String(), got.Packaged)
	case got.UpdateAvailable:
		fmt.Printf("update available: %s (running %s); run: %s\n", got.Latest, version.String(), updateCommand())
	case got.Latest == "":
		fmt.Printf("no signed release is published yet (running %s)\n", version.String())
	case got.Latest == version.Version:
		fmt.Printf("already on the latest release %s\n", got.Latest)
	default:
		// Ahead of the newest release, or a version neither side can
		// order. Claiming "already on the latest" would be a lie in both
		// cases, so both tags are printed and the reader decides.
		fmt.Printf("running %s; the latest release is %s\n", version.String(), got.Latest)
	}
}
