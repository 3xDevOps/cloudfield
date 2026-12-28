package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	register(command{
		name:  "server",
		short: "server administration: update",
		usage: "cloudfield server update [--status] [--version <tag>] [--when now|idle] [--allow-downgrade] [--cancel] [--yes] [--auto off|idle|available]",
		example: "cloudfield server update --status\n" +
			"cloudfield server update --when idle --yes\n" +
			"cloudfield server update --auto idle",
		run: runServer,
	})
}

func runServer(args []string) error {
	if len(args) < 1 || args[0] != "update" {
		return errors.New(named("usage: cloudfield server <update>"))
	}
	return serverUpdate(args[1:])
}

type serverUpdateOptions struct {
	status         bool
	version        string
	when           string
	yes            bool
	allowDowngrade bool
	// auto, when set, is the automatic-updates setting to save.
	auto string
}

const serverUpdateUsage = "usage: cloudfield server update [--status] [--version <tag>] [--when now|idle] [--allow-downgrade] [--cancel] [--yes] [--auto off|idle|available]"

// autoUpdateMeaning says what each automatic-updates setting does, in the
// words the dashboard's Settings uses. Nightly publishes about every hour
// (scripts/nightly-plan.sh); with automatic updates on the server looks
// every 5 minutes (internal/serverupdate/check.go).
var autoUpdateMeaning = map[string]string{
	protocol.AutoUpdateOff:  "off: the server never updates itself; it looks for a release every 6 hours and tells its super admins when one is out",
	protocol.AutoUpdateIdle: "when idle: the server looks for a release every 5 minutes and applies one once no session is working, no terminal is attached and no ssh connection into a session is open",
	protocol.AutoUpdateAvailable: "as soon as a release is out: the server looks for a release every 5 minutes and applies it whatever is running, waiting only for sessions that are starting. " +
		"Agents keep working, except one the server cannot reattach to, such as one in a sandbox from before agent keepers: " +
		"an Enhanced turn is interrupted and a Background task can be sent again to a new session; " +
		"attached terminals and ssh connections into sessions are cut, a launch or wake that arrives while the server restarts is refused until it is back, " +
		"and every older app and CLI must update before it connects again. Nightly publishes at most about once an hour, " +
		"so on nightly the server restarts up to about once an hour, more when a nightly is built by hand or a release is rolled back",
}

// parseServerUpdate parses the flags of "cloudfield server update". --status
// and --cancel each stand alone: --status reports state rather than
// changing it, and --cancel is a shorthand for --when cancel, so combining
// either with the flags that shape an actual update is refused rather than
// silently picking a winner.
func parseServerUpdate(args []string) (serverUpdateOptions, error) {
	fs := newFlagSet("server update")
	status := fs.Bool("status", false, "report the server's update state")
	version := fs.String("version", "", "release tag to install (default: latest)")
	when := fs.String("when", protocol.ServerUpdateNow, `"now" or "idle"`)
	cancel := fs.Bool("cancel", false, "cancel a pending update")
	yes := fs.Bool("yes", false, "skip the confirmation")
	allowDowngrade := fs.Bool("allow-downgrade", false, "install a release older than the server's")
	auto := fs.String("auto", "", `when the server updates itself: "off", "idle" or "available"`)
	if err := fs.Parse(args); err != nil {
		return serverUpdateOptions{}, fmt.Errorf("%w\n%s", err, named(serverUpdateUsage))
	}
	if fs.NArg() > 0 {
		return serverUpdateOptions{}, errors.New(named(serverUpdateUsage))
	}
	seen := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { seen[f.Name] = true })

	if seen["auto"] {
		if len(seen) > 2 || len(seen) == 2 && !seen["yes"] {
			return serverUpdateOptions{}, errors.New(named("cloudfield server update: --auto combines with --yes only"))
		}
		if _, ok := autoUpdateMeaning[*auto]; !ok {
			return serverUpdateOptions{}, errors.New(named(`cloudfield server update: --auto must be "off", "idle" or "available"`))
		}
		return serverUpdateOptions{auto: *auto, yes: *yes}, nil
	}
	if *status {
		if seen["version"] || seen["when"] || seen["cancel"] || seen["yes"] || seen["allow-downgrade"] {
			return serverUpdateOptions{}, errors.New(named("cloudfield server update: --status cannot be combined with other flags"))
		}
		return serverUpdateOptions{status: true}, nil
	}
	if *cancel {
		if seen["when"] {
			return serverUpdateOptions{}, errors.New(named("cloudfield server update: --cancel and --when cannot be used together"))
		}
		if seen["version"] {
			return serverUpdateOptions{}, errors.New(named("cloudfield server update: --cancel and --version cannot be used together"))
		}
		if seen["allow-downgrade"] {
			return serverUpdateOptions{}, errors.New(named("cloudfield server update: --cancel and --allow-downgrade cannot be used together"))
		}
		return serverUpdateOptions{when: protocol.ServerUpdateCancel}, nil
	}
	if *when != protocol.ServerUpdateNow && *when != protocol.ServerUpdateIdle {
		return serverUpdateOptions{}, errors.New(named(`cloudfield server update: --when must be "now" or "idle"`))
	}
	if *allowDowngrade && *when == protocol.ServerUpdateIdle {
		return serverUpdateOptions{}, errors.New(named("cloudfield server update: --allow-downgrade applies now only; drop --when idle"))
	}
	return serverUpdateOptions{version: *version, when: *when, yes: *yes, allowDowngrade: *allowDowngrade}, nil
}

func serverUpdate(args []string) error {
	opts, err := parseServerUpdate(args)
	if err != nil {
		return err
	}
	interactive := term.IsTerminal(int(stdin.Fd()))
	switch {
	case opts.auto != "":
		return serverUpdateAuto(opts, interactive)
	case opts.status:
		return serverUpdateStatus()
	case opts.when == protocol.ServerUpdateCancel:
		return serverUpdateCancel()
	case opts.when == protocol.ServerUpdateIdle:
		return serverUpdateIdle(opts.version)
	default:
		return serverUpdateNow(opts, interactive)
	}
}

// requireServerUpdateConfirmation refuses a change that needs confirmation
// when there is no terminal to ask on and --yes was not given.
func requireServerUpdateConfirmation(yes, interactive bool, because string) error {
	if yes || interactive {
		return nil
	}
	return errors.New(named("--yes is required without a terminal because " + because + ": run the same command again with --yes"))
}

// serverUpdateAuto saves the setting. "available" can restart the server
// under working sessions within one poll, so on a terminal it says what
// that interrupts and asks first, as an update applied now does.
func serverUpdateAuto(opts serverUpdateOptions, interactive bool) error {
	if opts.auto == protocol.AutoUpdateAvailable && !opts.yes {
		if err := requireServerUpdateConfirmation(false, interactive, "cloudfield server update --auto available restarts the server as soon as a release is out"); err != nil {
			return err
		}
		ok, err := confirmAutoUpdateAvailable(stdin, os.Stdout)
		if err != nil {
			return err
		}
		if !ok {
			fmt.Println("aborted")
			return nil
		}
	}
	return withControl(func(c *protocol.Client) error {
		var res protocol.ServerAutoUpdateSetResult
		if err := c.Call(protocol.MethodServerAutoUpdateSet, protocol.ServerAutoUpdateSetParams{AutoUpdate: opts.auto}, &res); err != nil {
			return err
		}
		fmt.Printf("automatic updates %s\n", autoUpdateMeaning[res.AutoUpdate])
		if res.Retired != "" {
			fmt.Printf("cancelled the update to %s the server had scheduled itself\n", res.Retired)
		}
		return nil
	})
}

func confirmAutoUpdateAvailable(r io.Reader, w io.Writer) (bool, error) {
	_, _ = fmt.Fprintf(w, "automatic updates %s.\n", autoUpdateMeaning[protocol.AutoUpdateAvailable])
	_, _ = fmt.Fprint(w, "continue? [y/N]: ")
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes", nil
}

func serverUpdateStatus() error {
	return withControl(func(c *protocol.Client) error {
		var res protocol.ServerUpdateStatusResult
		if err := c.Call(protocol.MethodServerUpdateStatus, struct{}{}, &res); err != nil {
			return err
		}
		return printServerUpdateStatus(os.Stdout, res)
	})
}

// printServerUpdateStatus renders every field server.update_status
// returns. Nothing is summarized away: a manual-install server prints its
// exact commands, and a failed attempt prints its detail in full.
func printServerUpdateStatus(w io.Writer, res protocol.ServerUpdateStatusResult) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintf(tw, "server version\t%s\n", res.ServerVersion)
	latest := res.Latest
	if latest == "" {
		latest = "unknown"
	}
	_, _ = fmt.Fprintf(tw, "latest release\t%s\n", latest)
	available := "no"
	if res.UpdateAvailable {
		available = "yes"
	}
	_, _ = fmt.Fprintf(tw, "update available\t%s\n", available)
	if res.AutoUpdate != "" {
		_, _ = fmt.Fprintf(tw, "automatic updates\t%s\n", res.AutoUpdate)
	}
	if res.CheckedAt != "" {
		_, _ = fmt.Fprintf(tw, "checked\t%s\n", shortTime(res.CheckedAt))
	}
	if res.CheckError != "" {
		_, _ = fmt.Fprintf(tw, "check failed\t%s\n", printable(res.CheckError))
	}
	if res.Phase != "" && res.Phase != protocol.ServerUpdatePhaseIdle {
		_, _ = fmt.Fprintf(tw, "update\t%s %s -> %s\n", res.Phase, res.FromVersion, res.ToVersion)
	}
	if res.Error != "" {
		_, _ = fmt.Fprintf(tw, "error\t%s\n", printable(res.Error))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if !res.Capable {
		reason := res.Incapable
		if reason == "" {
			reason = "reason not reported"
		}
		if _, err := fmt.Fprintf(w, "\nthis server cannot update itself: %s\nrun on the server host:\n",
			printable(reason)); err != nil {
			return err
		}
		for _, cmd := range res.ManualCommands {
			if _, err := fmt.Fprintf(w, "  %s\n", cmd); err != nil {
				return err
			}
		}
	}
	if res.AutoUpdateNote != "" {
		note := "\nautomatic updates are now a choice and are off: a server that updated itself when idle no longer does.\n"
		if res.AutoUpdateNote == protocol.AutoUpdateNoteDropped {
			note += "the update this server had scheduled itself was cancelled.\n"
		}
		if _, err := fmt.Fprint(w, note+"a super admin chooses with `cloudfield server update --auto idle`; the other values are `off` and `available`.\n"); err != nil {
			return err
		}
	}
	if res.Prompt != "" {
		if _, err := fmt.Fprintf(w, "\n%[1]s is out and automatic updates are off. a super admin applies it with:\n  cloudfield server update --version %[1]s\n  cloudfield server update --version %[1]s --when idle\n",
			res.Prompt); err != nil {
			return err
		}
	}
	if res.Pending != nil {
		rule := ""
		if res.Pending.Rule != "" {
			rule = " (automatic updates: " + res.Pending.Rule + ")"
		}
		if _, err := fmt.Fprintf(w, "\npending update: %s, requested by %s at %s%s\n",
			res.Pending.Version, res.Pending.RequestedBy, shortTime(res.Pending.RequestedAt), rule); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "  %s\n", waitingLine(res.Waiting, res.Pending.Rule)); err != nil {
			return err
		}
	}
	if res.Last != nil {
		rule := ""
		if res.Last.Rule != "" {
			rule = " (automatic updates: " + res.Last.Rule + ")"
		}
		if _, err := fmt.Fprintf(w, "\nlast attempt: %s %s at %s%s\n",
			res.Last.Version, res.Last.Outcome, shortTime(res.Last.At), rule); err != nil {
			return err
		}
		if res.Last.Detail != "" {
			if _, err := fmt.Fprintf(w, "  %s\n", printable(res.Last.Detail)); err != nil {
				return err
			}
		}
	}
	return nil
}

// waitingLine says what a pending update has not applied for. Paused runs
// are named because they look active in `cloudfield sessions` but are not holding
// anything back; leaving them out would make the count look wrong.
//
// An update under the "available" rule waits only for sessions that are
// starting.
func waitingLine(w *protocol.ServerUpdateWaiting, rule string) string {
	if w == nil {
		return "nothing is holding it back; it applies on the next poll"
	}
	available := rule == protocol.AutoUpdateAvailable
	parts := make([]string, 0, 5)
	if w.Starting > 0 {
		parts = append(parts, plural(w.Starting, "session")+" still starting")
	}
	if !available {
		// A session that is starting is one of the runs too.
		if working := w.Runs - w.Starting; working > 0 {
			parts = append(parts, plural(working, "session")+" still working")
		}
		if w.Shells > 0 {
			parts = append(parts, plural(w.Shells, "attached terminal")+" open")
		}
		if w.Paused > 0 {
			// Named because a paused run shows as running in `cloudfield sessions`;
			// leaving it out would make the count look wrong.
			parts = append(parts, plural(w.Paused, "paused session")+" not holding it back")
		}
	}
	if w.RetryAt != "" {
		parts = append(parts, "the server took the last attempt back and tries again no earlier than "+shortTime(w.RetryAt))
	}
	if len(parts) == 0 {
		if available {
			return "waiting: the server could not tell whether a session is starting"
		}
		// The server reported busy without naming anything this client
		// understands, which means it is running a newer protocol.
		return "waiting: the server did not say what for"
	}
	return "waiting: " + strings.Join(parts, ", ")
}

func serverUpdateCancel() error {
	return withControl(func(c *protocol.Client) error {
		var res protocol.ServerUpdateResult
		if err := c.Call(protocol.MethodServerUpdate, protocol.ServerUpdateParams{When: protocol.ServerUpdateCancel}, &res); err != nil {
			return err
		}
		if res.Version == "" {
			fmt.Println("no pending server update")
			return nil
		}
		fmt.Printf("cancelled the pending update %s\n", res.Version)
		return nil
	})
}

func serverUpdateIdle(version string) error {
	return withControl(func(c *protocol.Client) error {
		var res protocol.ServerUpdateResult
		if err := c.Call(protocol.MethodServerUpdate, protocol.ServerUpdateParams{Version: version, When: protocol.ServerUpdateIdle}, &res); err != nil {
			return err
		}
		fmt.Printf("scheduled %s; it applies when no session is working and no terminal is attached\n", res.Version)
		return nil
	})
}

// serverUpdateNow counts active runs, confirms unless --yes was passed,
// then opens the event subscription before making the call (like
// envRebuild) so no event between the two can be missed. The restart
// drops the connection, so success is only reported once a fresh
// connection finds the server on the target version.
func serverUpdateNow(opts serverUpdateOptions, interactive bool) error {
	if err := requireServerUpdateConfirmation(opts.yes, interactive, "cloudfield server update restarts the server"); err != nil {
		return err
	}
	cfg, err := cli.Load()
	if err != nil {
		return err
	}
	conn, err := cli.Dial(cfg)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	c, err := conn.Control()
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	var rl protocol.RunListResult
	if err = c.Call(protocol.MethodRunList, protocol.RunListParams{ActiveOnly: true}, &rl); err != nil {
		return err
	}

	if !opts.yes {
		ok, cerr := confirmServerUpdateNow(stdin, os.Stdout, opts.version, len(rl.Runs))
		if cerr != nil {
			return cerr
		}
		if !ok {
			fmt.Println("aborted")
			return nil
		}
	}

	stream, err := conn.Events(protocol.SubscribeRequest{Types: []string{string(events.TypeServerUpdate)}})
	if err != nil {
		return err
	}
	defer func() { _ = stream.Close() }()

	var res protocol.ServerUpdateResult
	if err = c.Call(protocol.MethodServerUpdate, protocol.ServerUpdateParams{
		Version: opts.version, When: protocol.ServerUpdateNow, AllowDowngrade: opts.allowDowngrade,
	}, &res); err != nil {
		return err
	}
	// The result already reports the applying phase; pass it as reported
	// so it prints once.
	fmt.Printf("%s %s\n", res.Status, res.Version)
	if err := followServerUpdate(stream, os.Stdout, res.Version, events.ServerUpdateApplying); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), serverReturnTimeout)
	defer cancel()
	return awaitServerVersion(ctx, os.Stdout, res.Version, dialProbe(cfg), 2*time.Second)
}

// serverReturnTimeout covers a new binary's whole trial: up to three
// starts and the rollback after them.
const serverReturnTimeout = 8 * time.Minute

// serverProbe reads the server's version and update state over a fresh
// connection.
type serverProbe func(ctx context.Context) (string, protocol.ServerUpdateStatusResult, error)

func dialProbe(cfg cli.Config) serverProbe {
	return func(ctx context.Context) (string, protocol.ServerUpdateStatusResult, error) {
		var status protocol.ServerUpdateStatusResult
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		conn, err := cli.DialContext(ctx, cfg)
		if err != nil {
			return "", status, err
		}
		defer func() { _ = conn.Close() }()
		// Calls take no context; closing the connection is what ends one
		// stalled past the timeout.
		defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
		c, err := conn.Control()
		if err != nil {
			return "", status, err
		}
		defer func() { _ = c.Close() }()
		var info protocol.ServerInfoResult
		if err := c.Call(protocol.MethodServerInfo, struct{}{}, &info); err != nil {
			return "", status, err
		}
		if err := c.Call(protocol.MethodServerUpdateStatus, struct{}{}, &status); err != nil {
			return info.ServerVersion, status, err
		}
		return info.ServerVersion, status, nil
	}
}

// awaitServerVersion polls probe until server.info names target. A
// rollback or failure recorded for target ends the wait with the
// server's own error; running out of time is a failure that says what
// the server last answered.
func awaitServerVersion(ctx context.Context, w io.Writer, target string, probe serverProbe, interval time.Duration) error {
	var last string
	for {
		running, status, err := probe(ctx)
		switch {
		case running == target:
			_, perr := fmt.Fprintf(w, "the server is running %s\n", target)
			return perr
		case status.ToVersion == target && status.Phase == protocol.ServerUpdatePhaseRolledBack:
			return fmt.Errorf("server update to %s was rolled back; the server runs %s: %s", target, running, status.Error)
		case status.ToVersion == target && status.Phase == protocol.ServerUpdatePhaseFailed:
			return fmt.Errorf("server update to %s failed: %s", target, status.Error)
		case err != nil:
			last = err.Error()
		default:
			last = fmt.Sprintf("the server runs %s (update phase %s)", running, status.Phase)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf(named("the server did not come back on %s: %s; check with: cloudfield server update --status"), target, last)
		case <-time.After(interval):
		}
	}
}

// confirmServerUpdateNow prints what applying now costs and reads one line
// from r; only "y" or "yes" (either case) continues. The version may be
// unresolved when --version was not given, since the server picks the
// latest release itself - the prompt says so rather than guessing a tag.
func confirmServerUpdateNow(r io.Reader, w io.Writer, version string, activeRuns int) (bool, error) {
	target := version
	if target == "" {
		target = "the latest release"
	}
	_, _ = fmt.Fprintf(w, "updating the server to %s restarts it now.\n", target)
	if activeRuns > 0 {
		_, _ = fmt.Fprintf(w, "%s active; they keep running and the server reattaches to them.\n", plural(activeRuns, "session"))
	} else {
		_, _ = fmt.Fprintln(w, "no sessions are active.")
	}
	_, _ = fmt.Fprintln(w, named("attached terminals, ssh connections into sessions and `cloudfield sync` are cut; the dashboard reconnects its own."))
	_, _ = fmt.Fprintln(w, "a launch or wake that arrives while the server restarts is refused until it is back; one already starting gets up to 2 minutes to finish first.")
	_, _ = fmt.Fprint(w, "continue? [y/N]: ")
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	line = strings.ToLower(strings.TrimSpace(line))
	return line == "y" || line == "yes", nil
}

// followServerUpdate reads server.update events until the stream ends,
// which is the server restarting - the caller then confirms the version
// on a fresh connection. The event is published once per workspace with
// no workspace filter on the subscription, so the same phase can arrive
// more than once; each is printed only the first time.
func followServerUpdate(stream io.Reader, w io.Writer, version string, reported ...events.ServerUpdatePhase) error {
	r := bufio.NewReaderSize(stream, 64<<10)
	seen := map[events.ServerUpdatePhase]bool{}
	for _, phase := range reported {
		seen[phase] = true
	}
	for {
		line, err := protocol.ReadLine(r)
		if err != nil {
			_, printErr := fmt.Fprintf(w, "connection closed; waiting for the server to come back on %s\n", version)
			return printErr
		}
		var ev protocol.Event
		if json.Unmarshal(line, &ev) != nil || ev.Type != string(events.TypeServerUpdate) {
			continue
		}
		var payload events.ServerUpdatePayload
		if json.Unmarshal(ev.Payload, &payload) != nil {
			continue
		}
		if seen[payload.Phase] {
			continue
		}
		seen[payload.Phase] = true
		switch payload.Phase {
		case events.ServerUpdatePreflight:
			if _, err := fmt.Fprintf(w, "checking release %s\n", payload.Version); err != nil {
				return err
			}
		case events.ServerUpdateApplying:
			if _, err := fmt.Fprintf(w, "applying %s\n", payload.Version); err != nil {
				return err
			}
		case events.ServerUpdateRestarting:
			if _, err := fmt.Fprintf(w, "restarting on %s\n", payload.Version); err != nil {
				return err
			}
		case events.ServerUpdateFailed:
			return fmt.Errorf("server update failed: %s", payload.Detail)
		case events.ServerUpdateRolledBack:
			return fmt.Errorf("server update to %s was rolled back: %s", payload.Version, payload.Detail)
		}
	}
}
