package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/attribution"
	"github.com/cloudfield-ai/cloudfield/internal/disk"
	edgeagent "github.com/cloudfield-ai/cloudfield/internal/edge/agent"
	edgeclient "github.com/cloudfield-ai/cloudfield/internal/edge/client"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/server"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
	"github.com/cloudfield-ai/cloudfield/internal/shellquote"
)

func install(args []string) error {
	fs := flag.NewFlagSet("install", flag.ExitOnError)
	configPath := fs.String("config", serversetup.DefaultConfigPath, "options file to write")
	unitPath := fs.String("unit", serversetup.UnitPath, "systemd unit file to write")
	force := fs.Bool("force", false, "overwrite an existing config file")
	sysbox := fs.Bool("sysbox", true, "install the Sysbox runtime so runs get Docker inside, when this host can and does not have it")
	storage := fs.String("data-storage", "", "VM storage: auto, existing, file or /dev/DISK (without a terminal the named disk or sized file is approved)")
	size := fs.Int64("data-file-size-gib", 0, "GiB to reserve for file or auto")
	start := fs.Bool("start", false, "install missing prerequisites and start the VM server")
	serveFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("install: unexpected argument %q", fs.Arg(0))
	}
	values := installValues(fs)
	if err := keepOlderRuntime(*configPath, values, *force); err != nil {
		return err
	}
	if *storage != "" || *start || *size != 0 {
		vm, _, _, err := installsVMs(*configPath, values, *force)
		if err != nil {
			return err
		}
		if !vm || *unitPath != serversetup.UnitPath || *configPath != serversetup.DefaultConfigPath {
			return errors.New("storage and startup flags need session-runtime vm and the standard unit and config paths")
		}
		if *size < 0 || *size != 0 && *storage != "auto" && *storage != "file" {
			return errors.New("--data-file-size-gib needs a positive size and --data-storage file or auto")
		}
	}
	if err := requireRoot(); err != nil {
		return err
	}
	if !*force {
		if err := refuseKeptChanges(*configPath, values); err != nil {
			return err
		}
	}
	if err := requireSignIn(os.Stdout, values, *configPath, *force, localTailscaled() != nil); err != nil {
		return err
	}
	return writeInstall(os.Stdout, *unitPath, *configPath, values, *force, *sysbox, vmInstall{*storage, *size, *start})
}

// keepOlderRuntime has the config file install writes for an older server
// that has none name the runtime it runs on, and refuses another one, as
// refuseKeptChanges does where there is a file.
func keepOlderRuntime(configPath string, values map[string]string, force bool) error {
	if _, err := os.Stat(configPath); err == nil || force {
		return nil
	}
	older, err := loadConfig(configPath, cmp.Or(values["data-dir"], server.DefaultDataDir))
	if err != nil {
		return err
	}
	runtime, ok := older["session-runtime"]
	switch {
	case !ok:
	case values["session-runtime"] == "":
		values["session-runtime"] = runtime
	case values["session-runtime"] != runtime:
		return fmt.Errorf("this server runs sessions in containers, so nothing was written. Update it with %s%s update, or move it to VMs with %s%s config set session-runtime vm",
			sudoPrefix(), selfupdate.ServerCommand(), sudoPrefix(), selfupdate.ServerCommand())
	}
	return nil
}

// requireSignIn makes the config install leaves sign people in with
// GitHub. One it writes gets the edge, which they sign in through, in
// values unless --edge-url names one, and w says what that discloses; an
// --edge-url "" is refused. One it keeps with the edge off still signs in
// the members with a tailnet login, where tailscaled runs and
// tailnet-sign-in is true, and the next steps turn the edge on; with
// neither, it is refused.
func requireSignIn(w io.Writer, values map[string]string, configPath string, force, tailscaled bool) error {
	options, kept, err := installedOptions(configPath, values, force)
	if err != nil {
		return err
	}
	if _, named := values["edge-url"]; !kept && !named {
		values["edge-url"] = edgeagent.DefaultURL
		_, _ = fmt.Fprintf(w, "People sign in with GitHub through the edge, Cloudfield's relay at %s, so install turns it on.\n", edgeagent.DefaultURL)
		printEdgeDisclosure(w)
		_, _ = fmt.Fprintln(w)
		return nil
	}
	switch {
	case options.Lookup("edge-url").Value.String() != "":
		return nil
	case !kept:
		return fmt.Errorf("install never writes a server nobody can join: --edge-url is empty, and people sign in with GitHub through the edge; nothing was written. "+
			"Leave --edge-url out for Cloudfield's edge at %s, or name your own; to turn it off later, run %s config set edge-url \"\"",
			edgeagent.DefaultURL, selfupdate.ServerCommand())
	case tailscaled && options.Lookup("tailnet-sign-in").Value.String() == "true":
		return nil
	}
	return fmt.Errorf("nobody could sign in to this server: edge-url is empty, and Tailscale is not running here or tailnet-sign-in is false; nothing was written. "+
		"To sign people in with GitHub through Cloudfield's edge, run %s%s config set edge-url %s%s",
		sudoPrefix(), selfupdate.ServerCommand(), edgeagent.DefaultURL, configFlag(configPath))
}

// Install keeps an existing config file, so an option a rerun names and
// the file sets otherwise would be dropped without a word.
func refuseKeptChanges(configPath string, values map[string]string) error {
	if _, err := os.Stat(configPath); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	options, err := configuredOptions(configPath)
	if err != nil {
		return err
	}
	var sets []string
	for _, key := range slices.Sorted(maps.Keys(values)) {
		if options.Lookup(key).Value.String() != values[key] {
			sets = append(sets, fmt.Sprintf("  %s%s config set %s %s%s", sudoPrefix(), selfupdate.ServerCommand(), key, shellquote.Quote(values[key]), configFlag(configPath)))
		}
	}
	if len(sets) == 0 {
		return nil
	}
	return fmt.Errorf("%s exists and sets other values than you named; install keeps an existing config file, so nothing was written. Apply them with:\n%s\nor rewrite the file from these flags alone by adding --force",
		configPath, strings.Join(sets, "\n"))
}

// A command run through sudo prints commands its user can paste.
func sudoPrefix() string {
	if os.Getenv("SUDO_USER") != "" {
		return "sudo "
	}
	return ""
}

func configFlag(configPath string) string {
	if configPath == serversetup.DefaultConfigPath {
		return ""
	}
	return " --config " + shellquote.Quote(configPath)
}

// writeInstall carries on when Docker does not answer, since automation
// may install it next, but leaves Sysbox out: its installer needs Docker.
// When sessions are to run in VMs it prepares the host for them first, so a
// host without KVM gets nothing written, and leaves Sysbox out: sessions
// and environment terminals then run their own Docker daemon in their VM.
func writeInstall(w io.Writer, unitPath, configPath string, values map[string]string, force, sysbox bool, opts vmInstall) error {
	vm, kernel, dataDir, err := installsVMs(configPath, values, force)
	if err != nil {
		return err
	}
	if err = server.CheckDataDir(hostRoot, dataDir, configPath); err != nil {
		return err
	}
	if vm {
		var ready bool
		if ready, err = prepareVMs(w, kernel, dataDir, opts); err != nil || !ready {
			return err
		}
		sysbox = false
	}
	docker := checkDocker(w)
	if err = writeAndReport(w, unitPath, configPath, values, force); err != nil {
		return err
	}
	if sysbox {
		switch {
		case !docker:
			_, _ = fmt.Fprintln(w, "\n"+sysboxNeedsDocker())
		case !sysboxOn():
			_, _ = fmt.Fprintln(w)
			installSysbox(w)
		}
	}
	options, err := configuredOptions(configPath)
	if err != nil {
		return err
	}
	warnHost(w, options.Lookup("data-dir").Value.String(), options.Lookup("session-runtime").Value.String() == server.SessionRuntimeVM)
	if opts.start {
		return startInstalledVMServer(w, options.Lookup("addr").Value.String(), dataDir)
	}
	return printNextSteps(w, configPath, options, docker, false)
}

// prepareVMs prepares the host for session VMs. It is not ready when the
// person declined the storage.
func prepareVMs(w io.Writer, kernel, dataDir string, opts vmInstall) (ready bool, err error) {
	if err = checkNewVMServer(); err != nil {
		return false, err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err = prepareVMInstall(ctx, w, selfupdate.DefaultChecker().BaseURL(), kernel, dataDir, opts)
	if errors.Is(err, serversetup.ErrInstallDeclined) {
		_, err = fmt.Fprintln(w, "Run the installer again when you are ready to set up storage.")
		return false, err
	}
	if err != nil {
		return false, err
	}
	_, _ = fmt.Fprintln(w)
	return true, nil
}

// installsVMs reports whether the config file install leaves behind runs
// sessions in VMs, and which guest kernel and data directory it names.
func installsVMs(configPath string, values map[string]string, force bool) (vm bool, kernel, dataDir string, err error) {
	options, _, err := installedOptions(configPath, values, force)
	if err != nil {
		return false, "", "", err
	}
	value := func(name string) string { return options.Lookup(name).Value.String() }
	return value("session-runtime") == server.SessionRuntimeVM, value("vm-kernel"), value("data-dir"), nil
}

// installedOptions are the options of the config file install leaves
// behind: the kept one, as kept says, or the one written from values.
func installedOptions(configPath string, values map[string]string, force bool) (*flag.FlagSet, bool, error) {
	if _, statErr := os.Stat(configPath); statErr == nil && !force {
		options, err := configuredOptions(configPath)
		return options, true, err
	}
	options := serveFlagSet()
	if _, err := serversetup.Apply(options, values); err != nil {
		return nil, false, err
	}
	if _, named := values["session-runtime"]; !named {
		older, err := loadConfig(configPath, options.Lookup("data-dir").Value.String())
		if err != nil {
			return nil, false, err
		}
		if runtime, ok := older["session-runtime"]; ok && !force {
			return options, false, options.Set("session-runtime", runtime)
		}
	}
	return options, false, nil
}

// The least a run needs to start, from internal/scheduler/capacity.go: 2
// GiB of memory kept free plus 512 MiB for the starting run, and the
// smallest disk reserve, 5 GiB, plus 1 GiB. A host of session VMs also
// keeps at least 4 GiB free for saving their memory (disk.SaveBand).
// docs/install.md states them.
const (
	minAvailableMemory = 5 << 29
	minFreeDisk        = 6 << 30
	minFreeDiskVM      = 10 << 30
)

// warnHost warns rather than fails: automation may install what is missing
// next. vm says the host is to run sessions in VMs.
func warnHost(w io.Writer, dataDir string, vm bool) {
	var lacks []string
	for _, tool := range []string{"git", "ssh-keygen"} {
		if _, err := exec.LookPath(tool); err != nil {
			lacks = append(lacks, tool+" is not installed")
		}
	}
	// sd_booted(3): systemd is the init system when this directory exists.
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		lacks = append(lacks, "systemd is not running, so the unit cannot start")
	}
	if available, ok := memAvailable(); ok && available < minAvailableMemory {
		lacks = append(lacks, fmt.Sprintf("%s of memory available, below the %s minimum", gib(available), gib(minAvailableMemory)))
	}
	dir := dataDir
	for {
		if _, err := os.Stat(dir); err == nil || filepath.Dir(dir) == dir {
			break
		}
		dir = filepath.Dir(dir)
	}
	need := uint64(minFreeDisk)
	if vm {
		need = minFreeDiskVM
	}
	if free, err := disk.Free(dir); err == nil && free < need {
		lacks = append(lacks, fmt.Sprintf("%s free disk for %s, below the %s minimum", gib(free), dataDir, gib(need)))
	}
	if len(lacks) > 0 {
		_, _ = fmt.Fprintf(w, "\nwarning: %s (docs/install.md#server-prerequisites)\n", strings.Join(lacks, "; "))
	}
}

func memAvailable() (uint64, bool) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, false
	}
	for line := range strings.Lines(string(data)) {
		if rest, ok := strings.CutPrefix(line, "MemAvailable:"); ok {
			kb, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(rest), " kB"), 10, 64)
			return kb << 10, err == nil
		}
	}
	return 0, false
}

func gib(bytes uint64) string {
	return strconv.FormatFloat(float64(bytes)/(1<<30), 'f', 1, 64) + " GiB"
}

// installValues collects the serve options the operator actually named.
// Options left alone stay out of the file so they keep tracking the
// binary's defaults across upgrades rather than being frozen at today's
// values. The flags that select where to write are not options themselves.
func installValues(fs *flag.FlagSet) map[string]string {
	values := map[string]string{}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "config", "unit", "force", "sysbox", "data-storage", "data-file-size-gib", "start":
		default:
			values[f.Name] = f.Value.String()
		}
	})
	return values
}

// writeAndReport writes the unit, slice and config and says what it wrote.
func writeAndReport(w io.Writer, unitPath, configPath string, values map[string]string, force bool) error {
	res, err := serversetup.Install(unitPath, configPath, values, force)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "wrote %s\nwrote %s\n", res.UnitPath, res.SlicePath)
	if res.ConfigSkipped {
		_, _ = fmt.Fprintf(w, "kept %s (already exists; pass --force to overwrite)\n", res.ConfigPath)
	} else {
		_, _ = fmt.Fprintf(w, "wrote %s\n", res.ConfigPath)
	}
	return nil
}

// configuredOptions reads the config file back into the serve options, so
// what setup and install report matches the file on disk even when an
// existing one was kept.
func configuredOptions(configPath string) (*flag.FlagSet, error) {
	values, err := loadConfig(configPath, server.DefaultDataDir)
	if err != nil {
		return nil, err
	}
	fs := serveFlagSet()
	if _, err := serversetup.Apply(fs, values); err != nil {
		return nil, err
	}
	return fs, nil
}

// printNextSteps ends setup and install on what they did and the steps
// left for the person, last so the Sysbox installer's output cannot bury
// them. It never runs systemctl itself: installing must not restart a live
// server as a side effect (this is the `cloudfield daemon install` convention
// - render and tell). docker is whether the Docker daemon answered; with
// claim set, a server with the edge on, no owner and no member gets its
// claim code here, so the code's minutes start when the person can use
// it; one with members, which refuses a plain claim, is told to claim it
// for an admin; one whose older database cannot list its members gets no
// code, and is told to claim it for an admin once the restart has migrated
// the database. A kept config with the edge off turns it on first: the claim
// goes through it.
func printNextSteps(w io.Writer, configPath string, options *flag.FlagSet, docker, claim bool) error {
	c := attribution.ColorsFor(w)
	cmd := func(s string) string { return "\n       " + c.Cmd(s) }
	server := sudoPrefix() + selfupdate.ServerCommand()
	edgeURL := options.Lookup("edge-url").Value.String()
	edge := edgeFlag(cmp.Or(edgeURL, edgeagent.DefaultURL))
	newCode := server + " edge claim-code" + configFlag(configPath)
	turnOn := edgeURL == ""

	start := "Start the server here"
	activate := serversetup.ActivateCommand
	if turnOn {
		start = "Turn on sign in with GitHub and restart the server here"
		// Only a kept config has the edge off, and its server usually runs,
		// which enable --now would leave on the old config and binary.
		activate = "systemctl daemon-reload && systemctl enable " + serversetup.ServiceName + " && " + serversetup.RestartCommand()
	}
	if docker {
		start += ":"
	} else {
		start += ", once Docker runs (" + dockerInstall + "):"
	}
	if turnOn {
		start += cmd(server + " config set edge-url " + edgeagent.DefaultURL + configFlag(configPath))
	}
	start += cmd(strings.ReplaceAll(activate, "systemctl", sudoPrefix()+"systemctl"))

	done := c.Done("Done:") + " the server is set up."
	dataDir := options.Lookup("data-dir").Value.String()
	members, err := serverMembers(dataDir)
	unknown := errors.Is(err, errOlderDatabase)
	if unknown {
		_, _ = fmt.Fprintln(w, err)
	} else if err != nil {
		return err
	}
	last := "Print a claim code here, then use it on your computer.\n" +
		"     The first GitHub account to claim the server owns it:" + cmd(newCode) + cmd("cloudfield link --claim <code>"+edge)
	claimFor := "\n     That admin signs in with GitHub and runs the " + c.Cmd("cloudfield link --claim <code>"+edge) + " it prints."
	provisioned := options.Lookup("provisioning-file").Value.String() != ""
	switch {
	case provisioned:
		last = "The server takes its first owner from its provisioning file when it connects to the edge. Check it:" +
			cmd(server+" edge status"+configFlag(configPath))
	case unknown:
		last = "Once the server has restarted, claim it for one of its admins; " + c.Cmd("cloudfield member list") + " gives their ids:" +
			cmd(newCode+" --admin <member-id>") + claimFor
	case len(members) > 0:
		last = "The server has members, so claim it for one of its admins, " + adminsOf(members) + ":" + cmd(newCode+" --admin <member-id>") + claimFor
	}
	if edgeURL != "" {
		id, err := serverID(dataDir)
		if err != nil {
			return err
		}
		done += " " + c.Dim("Server id "+id+".")
		state := edgeagent.OpenState(dataDir)
		owner, err := state.Owner()
		switch {
		case err != nil:
			return err
		case owner != nil:
			last = "Link it on your computer, signed in as " + describeAccount(*owner) + ":" + cmd("cloudfield link "+id+edge)
		case claim && len(members) == 0 && !unknown && !provisioned:
			now := time.Now()
			code, link, expires, err := issueClaimCode(w, state, edgeURL, id, "", now)
			if err != nil {
				return err
			}
			last = "Claim the server. The first GitHub account to claim it owns it:" + cmd("cloudfield link --claim "+code+edge) +
				"\n     or paste the claim link into the app: " + link +
				"\n     " + c.Warn(claimDeadline(expires, now)) + " New code: " + c.Cmd(newCode)
		}
	}
	install := "On your computer, install Cloudfield (Windows: docs/install.md) and sign in with GitHub:" + cmd(clientInstall) + cmd("cloudfield login"+edge)
	steps := []string{start, install, last}
	_, _ = fmt.Fprintf(w, "\n%s\nNext:\n", done)
	for i, step := range steps {
		_, _ = fmt.Fprintf(w, "  %d. %s\n", i+1, step)
	}
	return nil
}

const clientInstall = "curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh | sh -s -- --client"

// A claim code names no edge, and the client falls back to the project's,
// so a server on another edge needs --edge on every client command.
func edgeFlag(edgeURL string) string {
	if edgeclient.Hosted(edgeURL) {
		return ""
	}
	return " --edge " + edgeURL
}

// requireRoot refuses before anything is written rather than leaving a
// half-installed /etc: both the unit and the config live in root-owned
// directories.
func requireRoot() error {
	if os.Geteuid() != 0 {
		return errors.New("writing the unit and the config file needs root; re-run with sudo")
	}
	return nil
}
