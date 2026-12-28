package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/hostlink"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/server"
	"github.com/3xDevOps/cloudfield/internal/serversetup"

	fleet "github.com/3xDevOps/cloudfield/wire/fleet/v1"
)

// ownState is what `host serve` leaves for `host status` on a machine that
// runs sessions for the one server it joined.
type ownState struct {
	// Enrol is why the server does not have this machine run sessions yet.
	Enrol string `json:"enrol,omitempty"`
	// Update is why this machine does not run the server's build.
	Update string `json:"update,omitempty"`
	// Joined is the release this machine ran when it first served: no
	// server moves it to an older one.
	Joined selfupdate.Release `json:"joined_release"`
}

func ownStatePath(dataDir string) string { return filepath.Join(dataDir, "host", "machine.json") }

func readOwnState(dataDir string) (ownState, error) {
	var s ownState
	b, err := os.ReadFile(ownStatePath(dataDir))
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err = json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("read %s: %w", ownStatePath(dataDir), err)
	}
	return s, nil
}

// ownNotes keeps ownState on disk for one `host serve`.
type ownNotes struct {
	dataDir string
	mu      sync.Mutex
	state   ownState
}

func openOwnNotes(dataDir string) (*ownNotes, error) {
	state, err := readOwnState(dataDir)
	if err != nil {
		return nil, err
	}
	if state.Joined.Version == "" {
		state.Joined = selfupdate.Running()
	}
	state.Enrol, state.Update = "", ""
	n := &ownNotes{dataDir: dataDir, state: state}
	return n, n.write()
}

func (n *ownNotes) write() error {
	b, err := json.MarshalIndent(n.state, "", "  ")
	if err != nil {
		return err
	}
	return selfupdate.WriteFileAtomic(ownStatePath(n.dataDir), append(b, '\n'))
}

// set changes the state with edit, and writes and logs it when it differs.
func (n *ownNotes) set(edit func(*ownState)) {
	n.mu.Lock()
	defer n.mu.Unlock()
	before := n.state
	edit(&n.state)
	if n.state == before {
		return
	}
	slog.Info("host serve: this machine's part in the server's sessions", "enrol", n.state.Enrol, "update", n.state.Update)
	if err := n.write(); err != nil {
		slog.Warn("host serve: write "+ownStatePath(n.dataDir), "error", err)
	}
}

// How long this machine waits before it asks again to be enrolled, and
// before it asks a server that runs no sessions on joined machines.
const (
	enrolRetry  = 2 * time.Second
	noFleetWait = time.Minute
)

// enrolHost has the server this machine joined enrol it over link, and
// asks until it did. It returns nil once ctx ended.
func enrolHost(ctx context.Context, dir string, link *hostlink.Fleet, notes *ownNotes) *fleetlink.Joined {
	for {
		joined, err := fleetlink.ReadJoined(dir)
		if err == nil && joined.OfServer {
			notes.set(func(s *ownState) { s.Enrol = "" })
			return joined
		}
		wait := enrolRetry
		if key, keyErr := link.PrimaryKey(); keyErr != nil {
			err = keyErr
		} else if held, linkErr := hostlink.ReadLink(dir); linkErr != nil {
			err = linkErr
		} else if _, err = fleetlink.Enrol(ctx, dir, held.Primary, key, link, time.Now()); err == nil {
			continue
		}
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, hostlink.ErrNoFleet) {
			wait, err = noFleetWait, hostlink.ErrNoFleet
		}
		notes.set(func(s *ownState) { s.Enrol = err.Error() })
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}

// ownVMFiles puts the Cloud Hypervisor and the guest kernel of this
// binary's release in place, and says until then that no session VM may
// start, and until the session image is here that the machine is still
// getting ready. The sessions already here are served meanwhile.
type ownVMFiles struct {
	mu         sync.Mutex
	err, image error
}

func (f *ownVMFiles) ready() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.err
}

// preparing is fleetlink.Options.Preparing.
func (f *ownVMFiles) preparing() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.image
}

// fetched is workerParts.Fetched.
func (f *ownVMFiles) fetched(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.image = err
}

func (f *ownVMFiles) set(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func newOwnVMFiles() *ownVMFiles {
	return &ownVMFiles{
		err:   errors.New("the files session VMs need are being checked"),
		image: errors.New("the session image is being fetched"),
	}
}

func (f *ownVMFiles) keep(ctx context.Context) {
	for {
		err := ensureVMFiles(ctx, server.DefaultVMKernel)
		if err == nil {
			f.set(nil)
			return
		}
		f.set(err)
		slog.Warn("host serve: no new session VM starts until the files they need are in place", "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}

// followEvery is how often a machine compares its build with the server's.
// An update that failed is tried again after followRetry, twice as long
// after each failure up to followMost.
const (
	followEvery = 5 * time.Second
	followRetry = 30 * time.Second
	followMost  = 10 * time.Minute
)

// browserImageOf is the image of the browser beside each session here: the
// server's, or this build's where the server names none.
func browserImageOf(s fleet.Settings) string {
	return cmp.Or(s.BrowserImage, server.DefaultBrowserImage)
}

// followServer installs the release the server runs whenever this machine
// runs another build, and then calls restart and returns. It says in notes
// why it cannot. It also restarts for other images than those of started,
// the settings this service began with: the VMs run on through it.
func followServer(ctx context.Context, dir string, notes *ownNotes, started fleet.Settings, install func(context.Context, fleet.Settings) error, restart func()) {
	running, err := fleetlink.BinarySHA256()
	if err != nil {
		notes.set(func(s *ownState) { s.Update = fmt.Sprintf("this machine cannot read its own binary: %v", err) })
		return
	}
	var (
		tried string
		next  time.Time
		wait  time.Duration
	)
	tick := time.NewTicker(followEvery)
	defer tick.Stop()
	for {
		joined, readErr := fleetlink.ReadJoined(dir)
		switch {
		case readErr != nil:
		case strings.EqualFold(joined.Settings.BuildSHA256, running):
			notes.set(func(s *ownState) { s.Update = "" })
			if joined.Settings.SessionImage != started.SessionImage || browserImageOf(joined.Settings) != browserImageOf(started) {
				restart()
				return
			}
		case joined.Settings.BuildSHA256 != tried || !time.Now().Before(next):
			if joined.Settings.BuildSHA256 != tried {
				tried, wait = joined.Settings.BuildSHA256, 0
			}
			if err = install(ctx, joined.Settings); err == nil {
				restart()
				return
			}
			if ctx.Err() != nil {
				return
			}
			notes.set(func(s *ownState) { s.Update = err.Error() })
			wait = min(max(2*wait, followRetry), followMost)
			next = time.Now().Add(wait)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// byHand is what a person does about a machine that cannot follow its
// server by itself.
const byHand = "update this machine by hand to the build the main machine runs"

// installServerRelease puts the release the server names over this
// machine's binaries: only the one whose signed manifest lists the very
// binary the server runs, and never one older than this machine joined
// with. baseURL is where releases are.
func installServerRelease(baseURL string, joined selfupdate.Release) func(context.Context, fleet.Settings) error {
	return func(ctx context.Context, want fleet.Settings) error {
		self, err := os.Executable()
		if err == nil {
			self, err = filepath.EvalSymlinks(self)
		}
		if err != nil {
			return fmt.Errorf("locate this binary: %w", err)
		}
		return installRelease(ctx, baseURL, self, want, joined)
	}
}

func installRelease(ctx context.Context, baseURL, self string, want fleet.Settings, joined selfupdate.Release) error {
	switch {
	case want.Release == "":
		return errors.New("the main machine runs a build that is no release: " + byHand)
	case envname.Getenv(selfupdate.OptOutEnv) != "":
		return fmt.Errorf("%s is set on this machine, so it does not update itself to %s: %s", selfupdate.OptOutEnv, want.Release, byHand)
	}
	m, err := selfupdate.FetchManifestFrom(ctx, baseURL, want.Release)
	if err != nil {
		return fmt.Errorf("update to %s, which the main machine runs: %w", want.Release, err)
	}
	asset := "cloudfield-server-" + goruntime.GOOS + "-" + goruntime.GOARCH
	switch published, ok := m.Assets[asset]; {
	case !ok || !strings.EqualFold(published.SHA256, want.BuildSHA256):
		return fmt.Errorf("the main machine runs a binary that is not the one of %s: %s", want.Release, byHand)
	case selfupdate.Newer(joined, m.Release()):
		return fmt.Errorf("the main machine runs %s, older than %s, which this machine joined with: update the main machine, or %s", want.Release, joined.Version, byHand)
	}
	unlock, err := selfupdate.Lock(self, selfupdate.LockWait)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err = selfupdate.UpdateBinaries(ctx, baseURL, want.Release, self, "cloudfield-server", "cloudfield"); err != nil {
		return fmt.Errorf("update to %s, which the main machine runs: %w", want.Release, err)
	}
	_ = selfupdate.Link(filepath.Dir(self))
	slog.Info("host serve: installed the server's release", "release", want.Release)
	return nil
}

// ownStatus prints, on a machine that joined a server, whether it can run
// that server's sessions and what holds it back. linked says the link to
// the server is up: without it the machine is not ready, whatever it last
// reported.
func ownStatus(w io.Writer, dataDir string, linked bool) error {
	state, err := readOwnState(dataDir)
	if err != nil {
		return err
	}
	if state.Enrol != "" {
		_, _ = fmt.Fprintf(w, "sessions: none run here yet: %s\n", state.Enrol)
	}
	joined, err := fleetlink.ReadJoined(dataDir)
	if errors.Is(err, fleetlink.ErrNotJoined) {
		return nil
	}
	if err != nil {
		return err
	}
	if !joined.OfServer {
		return nil
	}
	st, err := fleetlink.ReadStatus(dataDir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		_, _ = fmt.Fprintln(w, "sessions: this machine has not finished its checks")
	case err != nil:
		return err
	case !linked:
		stopped, stopErr := stoppedVMs(sessionCgroup)
		if stopErr != nil {
			return stopErr
		}
		if stopped == 0 {
			_, _ = fmt.Fprintf(w, "sessions: %d here\n", st.VMs)
			break
		}
		_, _ = fmt.Fprintf(w, "sessions: %d here, %d of them stopped where they are until the main machine is reached again; they go on by themselves then\n", st.VMs, stopped)
	default:
		_, _ = fmt.Fprintln(w, "sessions: "+readiness(st))
		for _, f := range st.Failures {
			_, _ = fmt.Fprintf(w, "  %s: %s\n", f.Code, f.Detail)
		}
		if st.Error != "" {
			_, _ = fmt.Fprintf(w, "the main machine did not take this machine's last report: %s\n", st.Error)
		}
		if st.Unapplied != "" {
			_, _ = fmt.Fprintf(w, "this machine did not apply the main machine's last answer: %s\n", st.Unapplied)
		}
	}
	if state.Update != "" {
		_, _ = fmt.Fprintf(w, "update: %s\n", state.Update)
	}
	return nil
}

// readiness is whether a machine that reported st takes sessions.
func readiness(st fleetlink.Status) string {
	here := fmt.Sprintf("%d here", st.VMs)
	switch st.State {
	case fleet.StateReady:
		return "ready, " + here
	case fleet.StateTesting:
		if st.Reason == fleet.ReasonSessionImage {
			return "getting the session image, " + here
		}
		return "checking this machine, " + here
	case fleet.StateDraining, fleet.StateDrained:
		return "takes no new one, " + here
	}
	return "takes no new one until this is fixed, " + here
}

// checkSessionHost is nil on a machine that can run session VMs from
// dataDir, and otherwise says what to do about it. It changes nothing.
func checkSessionHost(dataDir string) error {
	if err := vmHostSupported(); err != nil {
		return err
	}
	if err := serversetup.CheckKVM(kvmDevice); err != nil {
		return fmt.Errorf(`this machine cannot run sessions yet: %w
Do this, then run host join again:
  - on a machine of your own, turn on Intel VT-x or AMD-V in its firmware, then load KVM: sudo modprobe kvm_intel (or kvm_amd)
  - on a cloud machine, use a bare-metal type or one with nested virtualization
Nothing was joined and the join code is not used up`, err)
	}
	if err := serversetup.CheckReflink(dataDir); err != nil {
		return fmt.Errorf(`this machine cannot run sessions yet: %w
Give %[2]s an XFS filesystem, then run host join again. On an empty disk, here called /dev/DISK (this erases it):
  sudo mkfs.xfs -m reflink=1 /dev/DISK
  sudo mkdir -p %[2]s
  echo '/dev/DISK %[2]s xfs defaults 0 2' | sudo tee -a /etc/fstab
  sudo mount %[2]s
Nothing was joined and the join code is not used up`, err, dataDir)
	}
	return nil
}
