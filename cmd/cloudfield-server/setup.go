package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeagent "github.com/cloudfield-ai/cloudfield/internal/edge/agent"
	edgeclient "github.com/cloudfield-ai/cloudfield/internal/edge/client"
	"github.com/cloudfield-ai/cloudfield/internal/reachability"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/server"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
	"golang.org/x/term"
)

func setup(args []string) error {
	fs := flag.NewFlagSet("setup", flag.ExitOnError)
	configPath := fs.String("config", serversetup.DefaultConfigPath, "options file to write")
	unitPath := fs.String("unit", serversetup.UnitPath, "systemd unit file to write")
	force := fs.Bool("force", false, "overwrite an existing config file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("setup asks questions and needs a terminal; use `" + selfupdate.ServerCommand() + " install` with flags instead")
	}
	// Refuse before the questions rather than after them: nobody should
	// answer six prompts only to be told the write needs sudo.
	if err := requireRoot(); err != nil {
		return err
	}
	vm, _, _, err := installsVMs(*configPath, nil, *force)
	if err != nil {
		return err
	}
	if vm {
		if err = checkNewVMServer(); err != nil {
			return err
		}
	}
	docker := checkDocker(os.Stdout)
	values, sysbox, err := askSetup(*configPath, *force, docker)
	if err != nil {
		return err
	}
	if values == nil {
		_, _ = fmt.Fprintln(os.Stdout, "nothing written")
		return nil
	}
	return writeSetup(os.Stdout, *unitPath, *configPath, values, *force, sysbox, docker)
}

// askSetup asks whether to go on without Docker when docker is false, then
// setup's questions, and whether to install Sysbox, which session VMs do
// not use.
// A signal at a prompt ends setup with nothing written; the handler ends
// with the questions so that installSysbox can take Ctrl-C for itself.
func askSetup(configPath string, force, docker bool) (map[string]string, bool, error) {
	// Notify overrides inherited ignored signals while a prompt is blocked.
	signals := make(chan os.Signal, 1)
	done := make(chan struct{})
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		defer close(done)
		if sig, ok := <-signals; ok {
			switch sig {
			case os.Interrupt:
				os.Exit(130)
			case syscall.SIGTERM:
				os.Exit(143)
			}
		}
	}()
	defer func() {
		signal.Stop(signals)
		close(signals)
		<-done
	}()

	p := newPrompter(os.Stdout, os.Stdin)
	if !docker {
		if err := askWithoutDocker(p); err != nil {
			return nil, false, err
		}
	}
	values, err := askServerOptions(p, configPath, localTailscaled())
	if values == nil || err != nil {
		return nil, false, err
	}
	vm, _, _, err := installsVMs(configPath, values, force)
	if err != nil || vm {
		return values, false, err
	}
	return values, askSysbox(p, docker), nil
}

func localTailscaled() *reachability.Tailscale {
	if _, err := os.Stat(reachability.DefaultTailscaledSocket); err != nil {
		return nil
	}
	return reachability.NewTailscale("")
}

func askWithoutDocker(p *prompter) error {
	yes := p.confirm("Continue without Docker", false)
	switch {
	case p.err != nil:
		return p.err
	case !yes:
		return errors.New("nothing written; install or start Docker, then run setup again")
	}
	return nil
}

// writeSetup issues the claim code after the slow Sysbox install, so the
// code's 30 minutes start when the person can use it. Without Docker the
// server cannot start, so it issues none and Next: says how to get one.
func writeSetup(w io.Writer, unitPath, configPath string, values map[string]string, force, sysbox, docker bool) error {
	vm, kernel, dataDir, err := installsVMs(configPath, values, force)
	if err != nil {
		return err
	}
	if err = server.CheckDataDir(hostRoot, dataDir, configPath); err != nil {
		return err
	}
	if vm {
		var ready bool
		if ready, err = prepareVMs(w, kernel, dataDir, vmInstall{storage: "auto"}); err != nil || !ready {
			return err
		}
	}
	if err = writeAndReport(w, unitPath, configPath, values, force); err != nil {
		return err
	}
	if sysbox {
		_, _ = fmt.Fprintln(w)
		installSysbox(w)
	}
	options, err := configuredOptions(configPath)
	if err != nil {
		return err
	}
	return printNextSteps(w, configPath, options, docker, docker)
}

func askSysbox(p *prompter, docker bool) bool {
	switch {
	case p.err != nil:
		return false
	case !docker:
		_, _ = fmt.Fprintln(p.w, "\n"+sysboxNeedsDocker())
		return false
	case sysboxOn():
		return false
	}
	_, _ = fmt.Fprintln(p.w)
	return p.confirm("Let agents use Docker inside their sessions? This installs the Sysbox runtime (Ubuntu/Debian)", true) && p.err == nil
}

// askServerOptions walks the operator through the handful of options a
// server install actually chooses, seeding each default from the existing
// config file so re-running setup is not destructive. tailscaled is the
// LocalAPI client when tailscaled is on this host, and nil otherwise. Only
// a server with members who sign in by a tailnet login, or whose older
// database cannot list them, is asked about tailnet sign-in, where
// tailscaled runs; every other one gets it off. It returns a nil map when
// the operator declines the summary.
func askServerOptions(p *prompter, configPath string, tailscaled *reachability.Tailscale) (map[string]string, error) {
	w := p.w
	current, err := loadConfig(configPath, server.DefaultDataDir)
	if err != nil {
		return nil, err
	}
	// An existing config answers first, then the packaged service posture,
	// then the flag's own default, so re-running setup is not destructive
	// and a first run offers what a service install would have used.
	service := serversetup.ServiceDefaults()
	def := func(key string) string {
		if v, ok := current[key]; ok {
			return v
		}
		if v, ok := service[key]; ok {
			return v
		}
		return p.options.Lookup(key).DefValue
	}

	values := map[string]string{}
	values["addr"] = p.ask("addr", "SSH listen address for Cloudfield, not the system sshd", def("addr"))
	values["data-dir"] = p.ask("data-dir", "Data directory", def("data-dir"))
	values["session-runtime"] = def("session-runtime")

	members, err := serverMembers(values["data-dir"])
	unknown := errors.Is(err, errOlderDatabase)
	if err != nil && !unknown {
		return nil, err
	}
	switch {
	case !unknown && !slices.ContainsFunc(members, func(m *domain.Member) bool { return m.TailnetLogin != "" }):
		values["tailnet-sign-in"] = "false"
	case tailscaled != nil:
		askTailnet(p, tailscaled, current, def, values)
	default:
		if v, ok := current["tailnet-sign-in"]; ok {
			values["tailnet-sign-in"] = v
		}
	}
	turnOnEdge(w, current, values)

	if p.err != nil {
		return nil, p.err
	}
	_, _ = fmt.Fprintf(w, "\n%s will hold:\n\n%s\n", configPath, serversetup.Render(values))
	if !p.confirm("Write it", true) || p.err != nil {
		return nil, p.err
	}
	return values, nil
}

// askTailnet asks whether the members who sign in by a tailnet login keep
// doing so (tailnet-sign-in), and on a yes, the port of the server-hosted
// dashboard, which knows them by it. def is the config's answer, else the
// default.
func askTailnet(p *prompter, tailscaled *reachability.Tailscale, current map[string]string, def func(string) string, values map[string]string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	host := "<this host's MagicDNS name>"
	if node, err := tailscaled.Self(ctx); err != nil {
		_, _ = fmt.Fprintf(p.w, "\ntailscaled is installed, but setup cannot read which tailnet it is on: %v\n", err)
	} else {
		_, _ = fmt.Fprintf(p.w, "\nThis host is on the tailnet %s.\n", node.Tailnet)
		host = node.DNSName
	}
	_, _ = fmt.Fprintln(p.w, "Members signed in with GitHub whose computer is on this tailnet connect to this")
	_, _ = fmt.Fprintln(p.w, "server directly, by their device key, whatever you answer here.")
	_, _ = fmt.Fprintln(p.w, "Some members joined by Tailscale login, before people signed in with GitHub.")
	_, _ = fmt.Fprintln(p.w, "Yes: they keep signing in by it. No: Tailscale logins sign nobody in.")
	on, _ := strconv.ParseBool(def("tailnet-sign-in"))
	on = p.confirm("Keep signing in members by their Tailscale login", on)
	values["tailnet-sign-in"] = strconv.FormatBool(on)
	if !on {
		return
	}
	_, _ = fmt.Fprintf(p.w, "\nThe server can serve the dashboard at https://%s/ to the phones and\nbrowsers of those members, which needs MagicDNS and HTTPS certificates on.\n", host)
	// Only a first run probes for the default: on a live server the
	// dashboard itself holds the port.
	webDefault := def("web-port")
	if _, ok := current["web-port"]; !ok {
		webDefault = strconv.Itoa(dashboardPort)
		if err := dashboardBlocked(tailscaled, dashboardPort); err != nil {
			webDefault = "0"
			_, _ = fmt.Fprintf(p.w, "Defaulting to 0: %v, then run: sudo %s config set web-port %d\n", err, selfupdate.ServerCommand(), dashboardPort)
		}
	}
	values["web-port"] = p.ask("web-port", "Dashboard HTTPS port (0 = off)", webDefault)
}

// dashboardPort is the port that makes the dashboard https://<MagicDNS name>/.
const dashboardPort = 443

// dashboardBlocked says why the tailnet dashboard could not start on port,
// or nil when it could. Like servergw.Start it needs one tailnet address
// that binds, but a port in use on any address blocks, because clients on
// that address family would reach the other service. EACCES counts as
// bindable: setup runs as root, so only a non-root caller such as a test
// sees it.
func dashboardBlocked(tailscaled *reachability.Tailscale, port int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	node, err := tailscaled.Self(ctx)
	if err != nil {
		return fmt.Errorf("tailscaled did not report this node: %w; connect this host to the tailnet", err)
	}
	if len(node.CertDomains) == 0 {
		return errors.New("HTTPS certificates are off for this tailnet; enable MagicDNS and HTTPS certificates on the DNS page of the Tailscale admin console")
	}
	if len(node.Addrs) == 0 {
		return fmt.Errorf("tailscaled reports no tailnet address for %s; connect this host to the tailnet", node.DNSName)
	}
	var unbound []error
	for _, addr := range node.Addrs {
		ln, err := net.Listen("tcp", netip.AddrPortFrom(addr, uint16(port)).String())
		switch {
		case err == nil:
			_ = ln.Close()
		case errors.Is(err, syscall.EADDRINUSE):
			return fmt.Errorf("%w; answer another port such as 8443 below, or free port %d there", err, port)
		case !errors.Is(err, syscall.EACCES):
			unbound = append(unbound, err)
		}
	}
	if len(unbound) == len(node.Addrs) {
		return fmt.Errorf("%w; tailscaled must put the tailnet addresses on this host's TUN interface, which --tun=userspace-networking does not", unbound[0])
	}
	return nil
}

// turnOnEdge sets edge-url, since people sign in with GitHub through the
// edge, and says what that discloses. An edge-url the config already names
// is kept. Nobody new joins a server whose config has the edge off, so
// setup says what turning it on changes, and that a kept file gets it
// from the last steps.
func turnOnEdge(w io.Writer, current map[string]string, values map[string]string) {
	edgeURL := cmp.Or(current["edge-url"], edgeagent.DefaultURL)
	operator := ""
	if edgeclient.Hosted(edgeURL) {
		operator = ", run by the Cloudfield project"
	}
	if len(current) > 0 && current["edge-url"] == "" {
		_, _ = fmt.Fprintf(w, "\nThis server has the edge off, so nobody new can join. Setup turns on the edge,\n"+
			"Cloudfield's relay at %s%s, so people sign in and join with GitHub:\n"+
			"with --force it writes edge-url here, and without it keeps this file and ends on the\n"+
			"command that sets it. Tailnet logins and devices that sign in today keep working.\n", edgeURL, operator)
	} else {
		_, _ = fmt.Fprintf(w, "\nPeople sign in with GitHub through the edge, Cloudfield's relay at\n%s%s. Setup turns it on.\n", edgeURL, operator)
	}
	printEdgeDisclosure(w)
	values["edge-url"] = edgeURL
}

func printEdgeDisclosure(w io.Writer) {
	_, _ = fmt.Fprintln(w, "This server and your computer both dial out to the edge, so neither needs an")
	_, _ = fmt.Fprintln(w, "open port. SSH runs end to end through it, so the edge cannot read it. It sees")
	_, _ = fmt.Fprintln(w, "this server's host name, host key and IP address, who signs in, device names,")
	_, _ = fmt.Fprintln(w, "client IP addresses, and when and how much traffic flows.")
	_, _ = fmt.Fprintln(w, "It signs people in, so whoever controls the edge can sign in as any member.")
	_, _ = fmt.Fprintln(w, "Turn it off with: "+selfupdate.ServerCommand()+` config set edge-url ""`+"; then nobody new can join.")
}

func newPrompter(w io.Writer, in io.Reader) *prompter {
	return &prompter{w: w, lines: bufio.NewReader(in), options: serveFlagSet()}
}

// prompter reads answers off one line-oriented stream, latching the first
// read error so a caller checks it once at the end instead of after every
// question.
type prompter struct {
	w       io.Writer
	lines   *bufio.Reader
	options *flag.FlagSet
	err     error
	// eof stops ask from re-asking once the input is exhausted, which
	// would otherwise spin forever on a default the options reject.
	eof bool
}

// ask shows def, returns it when the operator just presses enter, and
// re-asks when the answer is not a value the named option accepts.
func (p *prompter) ask(option, label, def string) string {
	for p.err == nil && !p.eof {
		answer := p.readLine(label, def)
		if answer == "" || p.err != nil || p.eof {
			return answer
		}
		if err := p.options.Set(option, answer); err != nil {
			_, _ = fmt.Fprintf(p.w, "  %v; try again\n", err)
			continue
		}
		return answer
	}
	return def
}

// confirm asks a yes/no question, showing def as the word an empty answer
// takes, and asks again until the answer is yes, no or a boolean.
func (p *prompter) confirm(label string, def bool) bool {
	word := "no"
	if def {
		word = "yes"
	}
	for {
		answer := strings.ToLower(p.readLine(label+" (yes/no)", word))
		switch answer {
		case "y", "yes":
			return true
		case "n", "no":
			return false
		}
		if b, err := strconv.ParseBool(answer); err == nil {
			return b
		}
		if p.err != nil || p.eof {
			return def
		}
		_, _ = fmt.Fprintln(p.w, "  answer yes or no; try again")
	}
}

// errInputEnded stops setup when input ends at a prompt, so Ctrl-D never
// writes files or installs Sysbox on defaults nobody accepted.
var errInputEnded = errors.New("setup: input ended before every question was answered; nothing written")

func (p *prompter) readLine(label, def string) string {
	if p.eof && p.err == nil {
		p.err = errInputEnded
	}
	if p.err != nil {
		return def
	}
	_, _ = fmt.Fprintf(p.w, "%s [%s]: ", label, def)
	line, err := p.lines.ReadString('\n')
	switch {
	case err == io.EOF:
		p.eof = true
		if strings.TrimSpace(line) == "" {
			p.err = errInputEnded
		}
	case err != nil:
		p.err = err
		return def
	}
	if line = strings.TrimSpace(line); line != "" {
		return line
	}
	return def
}
