package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostfreeze"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostprobe"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
)

// fleetConfig is the file `host join --fleet` reads: the fleet service,
// the key it is known by and, where the machine's supplier signs an
// identity for each instance, which supplier's to present instead of a
// token.
type fleetConfig struct {
	fleetlink.Endpoint
	Identity string `json:"identity,omitempty"`
}

// workerSessionsEnv turns on the session path of a machine that joined a
// fleet: with it and workerPreviewEnv both set to 1, host serve takes each
// team's orders and makes session VMs for its controller. Without either
// the machine tests and reports itself and takes no order.
const workerSessionsEnv = "CLOUDFIELD_WORKER_SESSIONS"

func workerSessions() bool { return workerPreview() && os.Getenv(workerSessionsEnv) == "1" }

// errFleetNotReporting makes host status exit 3 on a fleet worker, as
// errHostNotLinked does on a host.
var errFleetNotReporting = errors.New("the fleet service has not taken a report from this machine in the last minute")

// errNotReady makes host selftest exit 1 with the failures already printed.
var errNotReady = errors.New("this machine is not ready to run session VMs")

func fleetMachine(dataDir string) fleetlink.Machine {
	return fleetlink.Machine{
		DataDir: dataDir,
		KVM:     func() error { return serversetup.CheckKVM(kvmDevice) },
		Clock:   fleetlink.ClockSynchronized,
		Build:   fleetlink.BinarySHA256,
		Dial:    fleetlink.DialTCP,
	}
}

// hostFleetJoin joins the fleet service the file at configPath names, with
// the machine's signed identity when the file asks for it and otherwise
// with a token read from tokenFile, or from stdin with input hidden: never
// an argument, which would leave it in the process list.
func hostFleetJoin(ctx context.Context, w io.Writer, stdin io.Reader, dataDir, configPath, tokenFile string, noService bool) error {
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	var cfg fleetConfig
	if err = json.Unmarshal(raw, &cfg); err != nil {
		return fmt.Errorf("read %s: %w", configPath, err)
	}
	if _, linkErr := hostlink.ReadLink(dataDir); linkErr == nil {
		return fmt.Errorf("this machine is a host of one Cloudfield server (%s/host/link.json) and cannot also join a fleet: use another machine", dataDir)
	} else if !errors.Is(linkErr, hostlink.ErrNotJoined) {
		return fmt.Errorf("cannot tell whether this machine is a host of a Cloudfield server, so it does not join a fleet: %w", linkErr)
	}
	if !noService && os.Geteuid() != 0 {
		return fmt.Errorf("installing %s.service needs root: run it with sudo, or add --no-service and run `%s host serve` yourself", serversetup.HostServiceName, selfupdate.ServerCommand())
	}
	cred, err := cfg.credential(ctx, stdin, configPath, tokenFile, fleetlink.AWSIdentity{})
	if err != nil {
		return err
	}
	joined, err := fleetlink.Join(ctx, dataDir, cfg.Endpoint, cred, time.Now())
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "joined the fleet at %s as worker %s, cell %s\n", joined.URL, joined.WorkerID, joined.CellID)
	if noService {
		_, _ = fmt.Fprintf(w, "test and report this machine with:\n  %s host serve --data-dir %s\n", selfupdate.ServerCommand(), dataDir)
		return nil
	}
	if err := startHostService(w, dataDir); err != nil {
		return fmt.Errorf("joined, but %w", err)
	}
	_, _ = fmt.Fprintf(w, "it tests itself and reports now; see the result with:\n  sudo %s host status --data-dir %s\n", selfupdate.ServerCommand(), dataDir)
	return nil
}

type fleetIdentity interface {
	Name() string
	Read(context.Context) (document, signature []byte, err error)
}

func (cfg fleetConfig) credential(ctx context.Context, stdin io.Reader, configPath, tokenFile string, source fleetIdentity) (fleetlink.Credential, error) {
	var cred fleetlink.Credential
	var err error
	switch {
	case cfg.Identity != "":
		if cfg.Identity != source.Name() || tokenFile != "" {
			return cred, fmt.Errorf("%s: identity %q with --token-file %q: want identity %q and no token file, or no identity", configPath, cfg.Identity, tokenFile, source.Name())
		}
		cred.IdentityDocument, cred.IdentitySignature, err = source.Read(ctx)
		if err != nil {
			return fleetlink.Credential{}, err
		}
	case tokenFile != "":
		var b []byte
		if b, err = os.ReadFile(tokenFile); err != nil {
			return fleetlink.Credential{}, fmt.Errorf("read the join token: %w", err)
		}
		cred.Token = strings.TrimSpace(string(b))
	default:
		if cred.Token, err = readSecretLine(stdin, "join token for "+cfg.URL+", input hidden: "); err != nil {
			return fleetlink.Credential{}, fmt.Errorf("read the join token: %w", err)
		}
	}
	return cred, nil
}

// readSecretLine reads one line from stdin: from a terminal with input
// hidden, after prompt.
func readSecretLine(stdin io.Reader, prompt string) (string, error) {
	if file, ok := stdin.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		_, _ = fmt.Fprint(os.Stderr, prompt)
		raw, err := term.ReadPassword(int(file.Fd()))
		_, _ = fmt.Fprintln(os.Stderr)
		return strings.TrimSpace(string(raw)), err
	}
	lines := bufio.NewScanner(stdin)
	for lines.Scan() {
		if line := strings.TrimSpace(lines.Text()); line != "" {
			return line, nil
		}
	}
	if err := lines.Err(); err != nil {
		return "", err
	}
	return "", errors.New("stdin held no token")
}

// residentVMs counts the session VMs that have a directory under
// dataDir/vm, running or not, and those being made that have none yet: a
// drain is over only when none is left.
func residentVMs(dataDir string) (int, error) {
	// Read before the directories: a VM whose start ends between the two
	// reads is in one of them.
	runs, err := fleetlink.Starting(dataDir)
	if err != nil {
		return 0, err
	}
	entries, err := os.ReadDir(filepath.Join(dataDir, "vm"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "run-") && !slices.Contains(runs, e.Name()) {
			runs = append(runs, e.Name())
		}
	}
	return len(runs), nil
}

// vmsHere is residentVMs on a machine whose VMs are its own, and on one
// that runs a server's sessions the number of sessions it holds.
func vmsHere(dataDir string) (int, error) {
	joined, err := fleetlink.ReadJoined(dataDir)
	if err != nil && !errors.Is(err, fleetlink.ErrNotJoined) {
		return 0, err
	}
	if err != nil || !joined.OfServer {
		return residentVMs(dataDir)
	}
	held, err := heldSessions(dataDir)
	return len(held), err
}

// neverHeldVMs is nil on a machine that has taken no VM call: an empty
// machine that has taken one may have held work, and nothing here can yet
// check that its controller received that work before the VM left.
func neverHeldVMs(dataDir string) error {
	journal := filepath.Join(dataDir, "host", "journal.jsonl")
	if _, err := os.Stat(journal); err == nil {
		return fmt.Errorf("this machine has taken VM calls (%s), and this release cannot check that each VM's work was received before the VM left", journal)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// hostFleetServe tests and reports a machine that joined a fleet. Under
// cloudfield-host.service it keeps the session VMs' slice frozen, as a host
// does until its server thaws it.
func hostFleetServe(ctx context.Context, dir string) error {
	var freezer *hostfreeze.Freezer
	if underHostService() {
		f, err := hostfreeze.New(dir)
		if err != nil {
			return err
		}
		if err := f.Start(ctx); err != nil {
			return err
		}
		go f.FeedWhileFrozen(ctx)
		freezer = f
	}
	opts := fleetOptions(dir)
	if workerSessions() {
		return hostSharedWorkerServe(ctx, dir, opts, freezer)
	}
	return fleetlink.Serve(ctx, dir, opts)
}

// fleetOptions is what a machine reports of itself to its fleet service.
func fleetOptions(dir string) fleetlink.Options {
	return fleetlink.Options{
		Machine:  fleetMachine(dir),
		VMs:      func(context.Context) (int, error) { return residentVMs(dir) },
		Released: func() error { return neverHeldVMs(dir) },
		Capacity: func() (int, uint64, uint64) {
			m := scheduler.MeasureMachine(0, fleetlink.VMStore(dir), 0, 0)
			var disk uint64
			if len(m.Filesystems) > 0 {
				disk = m.Filesystems[0].TotalBytes
			}
			return goruntime.NumCPU(), m.MemoryTotalBytes, disk
		},
	}
}

// hostSelfTest prints every check of this machine and what it read. A
// machine that joined a fleet is held to the fleet's settings, the round
// trip included; any other to profile.
func hostSelfTest(ctx context.Context, w io.Writer, m fleetlink.Machine, profile string) error {
	joined, err := fleetlink.ReadJoined(m.DataDir)
	if err != nil && !errors.Is(err, fleetlink.ErrNotJoined) {
		return err
	}
	settings := fleet.Settings{Profile: string(hostprobe.ProfileOwn)}
	switch {
	case joined != nil && profile != "":
		return fmt.Errorf("this machine joined the fleet at %s, which sets its profile (%s): leave --profile out", joined.URL, joined.Settings.Profile)
	case joined != nil:
		settings = joined.Settings
	case profile != "":
		p, err := hostprobe.ParseProfile(profile)
		if err != nil {
			return err
		}
		settings.Profile = string(p)
	}
	failed := false
	line := func(name string, pass, enforced bool, detail string) {
		mark := "ok  "
		switch {
		case !pass && enforced:
			mark, failed = "FAIL", true
		case !pass:
			mark = "warn"
		}
		_, _ = fmt.Fprintln(w, strings.TrimRight(fmt.Sprintf("%s  %-22s %s", mark, name, detail), " "))
	}
	for _, f := range m.Probe(settings) {
		line(string(f.Check), f.Pass, f.Enforced, f.Detail)
	}
	_, failures := m.Local(settings)
	for _, code := range []string{fleet.ReasonKVM, fleet.ReasonClock, fleet.ReasonBuild} {
		if code == fleet.ReasonBuild && joined == nil {
			continue
		}
		detail := ""
		for _, f := range failures {
			if f.Code == code {
				detail = f.Detail
			}
		}
		line(code, detail == "", true, detail)
	}
	if joined != nil {
		rtt, failure := m.RoundTrip(ctx, settings)
		if failure != nil {
			line(failure.Code, false, true, failure.Detail)
		} else {
			line(fleet.ReasonControllerRTT, true, true, fmt.Sprintf("the furthest machine it serves is %.3f ms away", float64(rtt.Microseconds())/1000))
		}
	}
	if failed {
		return errNotReady
	}
	return nil
}

// hostDrain marks this machine as draining.
func hostDrain(w io.Writer, dataDir string, now time.Time) error {
	_, fleetErr := fleetlink.ReadJoined(dataDir)
	_, linkErr := hostlink.ReadLink(dataDir)
	switch {
	case fleetErr == nil || linkErr == nil:
	case !errors.Is(fleetErr, fleetlink.ErrNotJoined):
		return fmt.Errorf("cannot tell what this machine joined, so it is not marked as draining: %w", fleetErr)
	case !errors.Is(linkErr, hostlink.ErrNotJoined):
		return fmt.Errorf("cannot tell what this machine joined, so it is not marked as draining: %w", linkErr)
	default:
		return fmt.Errorf("this machine has joined neither a Cloudfield server nor a fleet under %s: nothing to drain", dataDir)
	}
	mark, err := fleetlink.StartDrain(dataDir, fleetlink.Drain{Since: now.UTC().Truncate(time.Second)})
	if err != nil {
		return err
	}
	vms, err := vmsHere(dataDir)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "draining since %s: this machine takes no new session VM\n", mark.Since.Local().Format("2006-01-02 15:04:05 MST"))
	if vms == 0 {
		_, _ = fmt.Fprintln(w, "no session VM is left on it")
		return nil
	}
	_, _ = fmt.Fprintf(w, "%s still on it: each leaves when its server releases it, and `%s host status` counts them\n", countOf(vms, "session VM"), selfupdate.ServerCommand())
	return nil
}

// hostDrainCancel ends a drain that `host drain` started.
func hostDrainCancel(w io.Writer, dataDir string) error {
	stopped, err := fleetlink.StopDrain(dataDir)
	if err != nil {
		return err
	}
	if !stopped {
		_, _ = fmt.Fprintln(w, "this machine is not draining")
		return nil
	}
	_, _ = fmt.Fprintln(w, "no longer draining: this machine takes new session VMs again")
	return nil
}

// drainStatus prints the drain of a machine that is draining.
func drainStatus(w io.Writer, dataDir string) error {
	mark, err := fleetlink.ReadDrain(dataDir)
	if err != nil || mark == nil {
		return err
	}
	vms, err := vmsHere(dataDir)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "drain: draining since %s, %s left", mark.Since.Local().Format("2006-01-02 15:04:05 MST"), countOf(vms, "session VM"))
	if !mark.Deadline.IsZero() {
		_, _ = fmt.Fprintf(w, ", deadline %s", mark.Deadline.Local().Format("2006-01-02 15:04:05 MST"))
	}
	_, _ = fmt.Fprintln(w)
	return nil
}

// fleetStatus prints what a fleet worker last reported, and exits as
// `host status` does for a link: 0 when the fleet service took a report
// within the last minute, 3 when not.
func fleetStatus(w io.Writer, dataDir string, joined *fleetlink.Joined, now time.Time) error {
	_, _ = fmt.Fprintf(w, "fleet: %s, worker %s, cell %s\n", joined.URL, joined.WorkerID, joined.CellID)
	if err := drainStatus(w, dataDir); err != nil {
		return err
	}
	st, err := fleetlink.ReadStatus(dataDir)
	if errors.Is(err, fs.ErrNotExist) {
		_, _ = fmt.Fprintln(w, "state: host serve has not reported yet")
		return errFleetNotReporting
	}
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "state: %s", st.State)
	if st.Reason != "" {
		_, _ = fmt.Fprintf(w, " (%s)", st.Reason)
	}
	_, _ = fmt.Fprintf(w, ", reported %s\n", st.UpdatedAt.Local().Format("2006-01-02 15:04:05 MST"))
	for _, f := range st.Failures {
		_, _ = fmt.Fprintf(w, "  %s: %s\n", f.Code, f.Detail)
	}
	if st.Error != "" {
		_, _ = fmt.Fprintf(w, "the fleet service did not take the last report: %s\n", st.Error)
		if !st.AcceptedAt.IsZero() {
			_, _ = fmt.Fprintf(w, "the fleet service last took a report at %s\n", st.AcceptedAt.Local().Format("2006-01-02 15:04:05 MST"))
		}
	}
	if st.Unapplied != "" {
		_, _ = fmt.Fprintf(w, "the fleet service took the last report, and this machine did not apply its reply: %s\n", st.Unapplied)
	}
	if st.AcceptedAt.IsZero() || now.Sub(st.AcceptedAt) > time.Minute {
		return errFleetNotReporting
	}
	return nil
}
