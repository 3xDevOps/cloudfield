package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
)

func init() {
	register(command{
		name:  "machine",
		short: "list the machines that run sessions for the main machine, choose which can run your sessions, or add, drain, resume, rename or remove one",
		usage: "cloudfield machine list\n" +
			"cloudfield machine add [--address <host:port>]\n" +
			"cloudfield machine allow <machine>\n" +
			"cloudfield machine disallow <machine>\n" +
			"cloudfield machine drain <machine>\n" +
			"cloudfield machine resume <machine> [--fingerprint <SHA256:...>]\n" +
			"cloudfield machine rename <machine> <name>\n" +
			machineRemoveUsage,
		example: "cloudfield machine list\n" +
			"cloudfield machine add --address server.example:2222\n" +
			"cloudfield machine drain big-1\n" +
			"cloudfield machine resume big-1\n" +
			"cloudfield machine rename big-1 build-box\n" +
			"cloudfield machine remove big-1",
		run: runMachine,
	})
}

const (
	hostModeOn  = "on"
	hostModeOff = "off"

	poweredOffFlag     = "powered-off"
	machineRemoveUsage = "cloudfield machine remove <machine> [--yes] [--force] [--" + poweredOffFlag + "]"

	loginsReadable = "The administrator of a machine can read the logins of the sessions it runs."
)

func runMachine(args []string) error {
	usage := errors.New(named("usage: cloudfield machine <list|add|allow|disallow|drain|resume|rename|remove>"))
	if len(args) == 0 {
		return usage
	}
	sub, args := args[0], args[1:]
	interactive := term.IsTerminal(int(os.Stdin.Fd()))
	switch sub {
	case "list":
		if len(args) != 0 {
			return errors.New(named("usage: cloudfield machine list"))
		}
		return withControl(func(c *protocol.Client) error { return machineList(c, os.Stdout) })
	case "add":
		fs := newFlagSet("machine add")
		address := fs.String("address", "", "the main machine's SSH `host:port` as the new machine reaches it (default: the address this computer uses)")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New(named("usage: cloudfield machine add [--address <host:port>]"))
		}
		if *address == "" {
			cfg, err := cli.Load()
			if err != nil {
				return err
			}
			*address = dialedAddress(cfg)
		}
		return withControl(func(c *protocol.Client) error { return machineAdd(c, os.Stdout, *address, time.Now()) })
	case "allow", "disallow":
		name, err := parseLeadingArg(newFlagSet("machine "+sub), args)
		if err != nil {
			return errors.New(named("usage: cloudfield machine " + sub + " <machine>"))
		}
		return withControl(func(c *protocol.Client) error { return machinePermission(c, os.Stdout, name, sub == "allow") })
	case "drain":
		name, err := parseLeadingArg(newFlagSet("machine drain"), args)
		if err != nil {
			return errors.New(named("usage: cloudfield machine drain <machine>"))
		}
		return withControl(func(c *protocol.Client) error { return machineDrain(c, os.Stdout, name) })
	case "resume":
		fs := newFlagSet("machine resume")
		fingerprint := fs.String("fingerprint", "", "turn on a new machine without asking, if its key has this fingerprint, as `the join` printed it")
		name, err := parseLeadingArg(fs, args)
		if err != nil {
			return flagError(err, "usage: cloudfield machine resume <machine> [--fingerprint <SHA256:...>]")
		}
		return withControl(func(c *protocol.Client) error {
			return machineResume(c, os.Stdout, stdin, name, *fingerprint, interactive)
		})
	case "rename":
		if len(args) != 2 || strings.HasPrefix(args[0], "-") {
			return errors.New(named("usage: cloudfield machine rename <machine> <name>"))
		}
		return withControl(func(c *protocol.Client) error { return machineRename(c, os.Stdout, args[0], args[1]) })
	case "remove":
		fs := newFlagSet("machine remove")
		yes := fs.Bool("yes", false, "remove without asking")
		var params protocol.HostRemoveParams
		fs.BoolVar(&params.Force, "force", false, "also remove when the newest work of its sessions cannot be saved; that work is lost")
		fs.BoolVar(&params.PoweredOff, poweredOffFlag, false, "I’ve powered off this machine and won’t resume its old VMs.")
		name, err := parseLeadingArg(fs, args)
		if err != nil {
			return flagError(err, "usage: "+machineRemoveUsage)
		}
		return withControl(func(c *protocol.Client) error {
			return machineRemove(c, os.Stdout, stdin, name, params, *yes, interactive)
		})
	}
	return fmt.Errorf("unknown machine command %q; %w", sub, usage)
}

// dialedAddress is where this computer reaches the server, when another
// machine could too; empty leaves the choice to the server.
func dialedAddress(cfg cli.Config) string {
	host, _, err := net.SplitHostPort(cfg.Addr)
	if ip := net.ParseIP(host); err != nil || host == "localhost" || ip.IsLoopback() {
		return ""
	}
	return cfg.Addr
}

// flagError is usage for a wrong number of arguments, and a flag's own
// error, a help flag's included, as it is.
func flagError(err error, usage string) error {
	if strings.HasPrefix(err.Error(), "expected exactly one") {
		return errors.New(named(usage))
	}
	return err
}

func listMachines(c *protocol.Client) (protocol.HostListResult, error) {
	var res protocol.HostListResult
	err := c.Call(protocol.MethodHostList, struct{}{}, &res)
	return res, err
}

// findMachine takes a machine's name or its id.
func findMachine(c *protocol.Client, name string) (protocol.Host, error) {
	list, err := listMachines(c)
	if err != nil {
		return protocol.Host{}, err
	}
	var match protocol.Host
	var ids []string
	for _, h := range list.Hosts {
		if h.ID == name {
			return h, nil
		}
		if h.Name == name {
			match = h
			ids = append(ids, h.ID)
		}
	}
	if len(ids) == 0 {
		return protocol.Host{}, fmt.Errorf(named("no machine is called %q; cloudfield machine list lists them"), name)
	}
	if len(ids) > 1 {
		return protocol.Host{}, fmt.Errorf("several machines are called %q (%s). Choose one by ID", name, strings.Join(ids, ", "))
	}
	if domain.ReservedMachineName(name) {
		return protocol.Host{}, fmt.Errorf("%q is reserved. Use the machine's ID %s instead", name, match.ID)
	}
	return match, nil
}

func sessionCount(n int) string { return counted(n, "session") }

func machineMode(h protocol.Host) string {
	switch h.Mode {
	case "joined":
		return "not turned on yet"
	case "named":
		return "only when picked"
	case hostModeOff:
		if h.Sessions > 0 {
			return "off, " + sessionCount(h.Sessions) + " left"
		}
	}
	return h.Mode
}

func machineLink(h protocol.Host) string {
	switch {
	case h.Link == protocol.HostLinkUnreachable && h.LinkSince != nil:
		return "unreachable since " + h.LinkSince.Local().Format("2006-01-02 15:04")
	case h.Link == protocol.HostLinkNever:
		return "not connected"
	}
	return h.Link
}

func machineList(c *protocol.Client, w io.Writer) error {
	list, err := listMachines(c)
	if err != nil {
		return err
	}
	machines := list.Hosts
	if len(machines) == 0 {
		_, err = fmt.Fprintln(w, named("only the main machine runs sessions; add a machine with: cloudfield machine add"))
		return err
	}
	const gib = 1 << 30
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tNEW SESSIONS\tCONNECTION\tSESSIONS\tCPUS\tMEMORY FREE\tDISK FREE\tID")
	for _, h := range machines {
		cpus, memory, disk := "-", "-", "-"
		if r := h.Report; r != nil {
			cpus = fmt.Sprint(r.CPUCount)
			memory = fmt.Sprintf("%.1f of %.1f GiB", float64(r.MemAvailableBytes)/gib, float64(r.MemTotalBytes)/gib)
			disk = fmt.Sprintf("%.1f of %.1f GiB", float64(r.DiskFreeBytes)/gib, float64(r.DiskTotalBytes)/gib)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\t%s\t%s\n", printable(h.Name), machineMode(h), machineLink(h), h.Sessions, cpus, memory, disk, h.ID)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if list.MachinesOff != "" {
		_, _ = fmt.Fprintln(w, printable(list.MachinesOff))
	}
	for _, h := range machines {
		if h.TakesNone != "" {
			_, _ = fmt.Fprintf(w, "%s: %s\n", printable(h.Name), printable(h.TakesNone))
		}
		if h.Refusal != "" {
			_, _ = fmt.Fprintf(w, "%s: the main machine refused its last connection: %s\n", printable(h.Name), printable(h.Refusal))
		}
		if h.Report != nil && h.Report.VMHostError != "" {
			_, _ = fmt.Fprintf(w, "%s cannot run sessions: %s\n", printable(h.Name), printable(h.Report.VMHostError))
		}
		if h.Mode == "joined" {
			_, _ = fmt.Fprintf(w, named("%s: compare %s with the fingerprint its join printed, then: cloudfield machine resume %s\n"), printable(h.Name), h.Fingerprint, h.ID)
		}
	}
	return nil
}

var releaseTag = regexp.MustCompile(`^v?(\d+\.\d+\.\d+(?:-(?:beta|nightly)\.\d+)?)(?: |$)`)

// joinCommand is what the new machine runs: the installer, pinned to the
// server's release where it runs one, then the join. The dashboard shows
// the same line (web/src/routes/settings/add-machine.tsx).
func joinCommand(address, serverVersion string) string {
	pin := ""
	if m := releaseTag.FindStringSubmatch(serverVersion); m != nil {
		pin = " --version v" + m[1]
	}
	return "curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --server --role none" +
		pin + " && sudo cloudfield-server host join " + shellquote.Quote(address)
}

func machineAdd(c *protocol.Client, w io.Writer, address string, now time.Time) error {
	var info protocol.ServerInfoResult
	if err := c.Call(protocol.MethodServerInfo, struct{}{}, &info); err != nil {
		return err
	}
	var res protocol.HostJoinCodeResult
	if err := c.Call(protocol.MethodHostJoinCode, protocol.HostJoinCodeParams{Address: address}, &res); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, named("On the new machine (Linux with KVM), run:\n\n  %s\n\n"+
		"Paste this code when it asks. It works once, for %d minutes:\n\n  %s\n\n"+
		"Then compare the fingerprint it prints and turn it on: cloudfield machine list\n"+
		"Add only machines you control. %s\n"),
		joinCommand(res.Address, info.ServerVersion), int(res.ExpiresAt.Sub(now).Round(time.Minute).Minutes()), res.Code, loginsReadable)
	if err == nil && res.MachinesOff != "" {
		_, err = fmt.Fprintln(w, printable(res.MachinesOff))
	}
	return err
}

func setMachine(c *protocol.Client, params protocol.HostSetParams) (protocol.Host, error) {
	var h protocol.Host
	err := c.Call(protocol.MethodHostSet, params, &h)
	return h, err
}

func machinePermission(c *protocol.Client, w io.Writer, name string, allowed bool) error {
	h, err := findMachine(c, name)
	if err != nil {
		return err
	}
	params := protocol.HostMemberSetParams{HostID: h.ID, Allowed: allowed}
	if err = c.Call(protocol.MethodHostMemberSet, params, &h); err != nil {
		return err
	}
	if allowed {
		_, err = fmt.Fprintf(w, "Your sessions can run on %s.\n%s\n", printable(h.Name), loginsReadable)
	} else {
		_, err = fmt.Fprintf(w, "New sessions won’t run on %s for you.\n", printable(h.Name))
	}
	return err
}

func machineDrain(c *protocol.Client, w io.Writer, name string) error {
	h, err := findMachine(c, name)
	if err != nil {
		return err
	}
	if h.Mode == "joined" {
		_, err = fmt.Fprintf(w, "%s has never been turned on and already takes no new sessions\n", printable(h.Name))
		return err
	}
	mode := hostModeOff
	if h, err = setMachine(c, protocol.HostSetParams{HostID: h.ID, Mode: &mode}); err != nil {
		return err
	}
	if h.Sessions == 0 {
		_, err = fmt.Fprintf(w, "%s takes no new session, and none is on it\n", printable(h.Name))
		return err
	}
	_, err = fmt.Fprintf(w, "%s takes no new session; the %s on it stay until they end\n", printable(h.Name), sessionCount(h.Sessions))
	return err
}

func machineResume(c *protocol.Client, w io.Writer, in io.Reader, name, fingerprint string, interactive bool) error {
	h, err := findMachine(c, name)
	if err != nil {
		return err
	}
	switch {
	case fingerprint != "" && fingerprint != h.Fingerprint:
		return fmt.Errorf("%s has the fingerprint %s, not %s; it was not turned on", h.Name, h.Fingerprint, fingerprint)
	case fingerprint != "" || h.Mode != "joined":
	case !interactive:
		return fmt.Errorf(named("%s was never turned on: compare its fingerprint with the one its join printed, then: cloudfield machine resume %s --fingerprint %s"), h.Name, h.ID, h.Fingerprint)
	default:
		_, _ = fmt.Fprintf(w, "%s has the fingerprint %s\n%s\nDoes the join on that machine print the same fingerprint? [y/N]: ", printable(h.Name), h.Fingerprint, loginsReadable)
		if !yesAnswer(bufio.NewReader(in)) {
			return fmt.Errorf("%s was not turned on", h.Name)
		}
	}
	mode := hostModeOn
	if h, err = setMachine(c, protocol.HostSetParams{HostID: h.ID, Mode: &mode}); err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s is on: new sessions start there when it has the most room\n", printable(h.Name))
	return err
}

func machineRename(c *protocol.Client, w io.Writer, name, to string) error {
	h, err := findMachine(c, name)
	if err != nil {
		return err
	}
	renamed, err := setMachine(c, protocol.HostSetParams{HostID: h.ID, Name: &to})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s is now called %s\n", printable(h.Name), printable(renamed.Name))
	return err
}

func machineRemove(c *protocol.Client, w io.Writer, in io.Reader, name string, params protocol.HostRemoveParams, yes, interactive bool) error {
	h, err := findMachine(c, name)
	if err != nil {
		return err
	}
	answers := bufio.NewReader(in)
	if !yes {
		what := "No session is on it."
		switch {
		case h.Sessions > 0 && h.Link == protocol.HostLinkConnected:
			what = fmt.Sprintf(named("The %s on it stop. The main machine saves each one first, and running processes are lost.\nTo lose nothing: cloudfield machine drain %s, then remove it once they have ended."), sessionCount(h.Sessions), h.ID)
		case h.Sessions > 0:
			what = fmt.Sprintf("It is not connected, so the %s on it cannot be saved now. Work after each one's last save is lost.", sessionCount(h.Sessions))
		}
		if !interactive {
			return fmt.Errorf(named("--yes is required to remove %s. %s\nThen: cloudfield machine remove %s --yes"), h.Name, what, h.ID)
		}
		_, _ = fmt.Fprintf(w, "%s\nThe main machine refuses %s from now on; to use it again, join it with a new code.\nRemove %s? [y/N]: ", what, printable(h.Name), printable(h.Name))
		if !yesAnswer(answers) {
			return fmt.Errorf("%s was not removed", h.Name)
		}
	}
	params.HostID = h.ID
	err = c.Call(protocol.MethodHostRemove, params, nil)
	var refused *protocol.Error
	if !params.Force && errors.As(err, &refused) && refused.Reason() == protocol.ErrorReasonUnsavedSessions {
		if !interactive || yes {
			extra := ""
			if params.PoweredOff {
				extra = " --" + poweredOffFlag
			}
			return fmt.Errorf(named("%w\nto remove it anyway and lose that work: cloudfield machine remove %s --yes --force%s"), err, h.ID, extra)
		}
		_, _ = fmt.Fprintf(w, "%s\nRemove %s anyway? What could not be saved is lost for good. [y/N]: ", printableLines(err.Error()), printable(h.Name))
		if !yesAnswer(answers) {
			return fmt.Errorf("%s was not removed", h.Name)
		}
		params.Force = true
		err = c.Call(protocol.MethodHostRemove, params, nil)
	}
	if errors.As(err, &refused) && refused.Reason() == protocol.ErrorReasonMachineRunning {
		flags := "--yes"
		if params.Force {
			flags += " --force"
		}
		return fmt.Errorf(named("%w\nPower off %s (%s) before confirming with cloudfield machine remove %s %s --%s"), err, printable(h.Name), h.ID, h.ID, flags, poweredOffFlag)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "removed %s\n", printable(h.Name))
	if err == nil && h.Sessions > 0 {
		_, err = fmt.Fprintln(w, "each of its sessions is in its owner's Needs you in the dashboard: Start again there goes on from its last save, on the main machine")
	}
	return err
}

// launchMachine is the machine_id for --machine: a machine's name or id, or
// server for the main server.
func launchMachine(c *protocol.Client, info protocol.ServerInfoResult, name string) (string, error) {
	if !slices.Contains(info.Features, protocol.FeatureMachines) {
		return "", fmt.Errorf("--machine: server %s runs every session itself; update the server with %s", info.ServerVersion, serverUpdateCommand(info))
	}
	if name == protocol.RunMachineServer {
		return name, nil
	}
	h, err := findMachine(c, name)
	if err != nil {
		return "", fmt.Errorf("--machine: %w", err)
	}
	return h.ID, nil
}
