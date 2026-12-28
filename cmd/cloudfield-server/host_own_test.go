package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostbare/testprimary"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate/releasetest"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
)

// A machine installs exactly the signed release its server runs, and
// leaves its binary alone, with the reason a person needs, for any other.
func TestAMachineInstallsOnlyTheReleaseItsServerRuns(t *testing.T) {
	t.Setenv(selfupdate.OptOutEnv, "")
	asset := "cloudfield-server-" + goruntime.GOOS + "-" + goruntime.GOARCH
	next := []byte("the server's next build")
	sum := sha256.Sum256(next)
	digest := hex.EncodeToString(sum[:])
	joined := selfupdate.Release{Version: "v1.2.0", Channel: "stable", Build: 20}
	for _, c := range []struct {
		name  string
		want  fleet.Settings
		edit  func(*releasetest.Release)
		error string
	}{
		{"the server's release", fleet.Settings{Release: "v1.3.0", BuildSHA256: digest}, nil, ""},
		{"no release", fleet.Settings{BuildSHA256: digest}, nil, "the main machine runs a build that is no release: update this machine by hand"},
		{"another binary than the release's", fleet.Settings{Release: "v1.3.0", BuildSHA256: strings.Repeat("1", 64)}, nil, "is not the one of v1.3.0"},
		{"older than it joined with", fleet.Settings{Release: "v1.3.0", BuildSHA256: digest},
			func(r *releasetest.Release) { r.SetBuild("v1.3.0", "stable", 19, 0) }, "older than v1.2.0, which this machine joined with"},
		{"unsigned", fleet.Settings{Release: "v1.3.0", BuildSHA256: digest}, (*releasetest.Release).Unsign, "update to v1.3.0"},
		{"changed on the way", fleet.Settings{Release: "v1.3.0", BuildSHA256: digest},
			func(r *releasetest.Release) { r.Tamper(asset, []byte("another build of that size")) }, "update to v1.3.0"},
	} {
		t.Run(c.name, func(t *testing.T) {
			releases := releasetest.Serve(t, "v1.3.0", map[string][]byte{asset: next})
			releases.SetBuild("v1.3.0", "stable", 21, 0)
			if c.edit != nil {
				c.edit(releases)
			}
			self := filepath.Join(t.TempDir(), "cloudfield-server")
			if err := os.WriteFile(self, []byte("the build it joined with"), 0o755); err != nil {
				t.Fatal(err)
			}
			err := installRelease(t.Context(), releases.URL, self, c.want, joined)
			have, readErr := os.ReadFile(self)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if c.error == "" {
				if err != nil || !bytes.Equal(have, next) {
					t.Fatalf("install = %v, and the binary is %q", err, have)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.error) || string(have) != "the build it joined with" {
				t.Fatalf("install = %v, and the binary is %q; want %q and the binary left alone", err, have, c.error)
			}
		})
	}
}

// hostOf is the data directory of a machine that joined and enrolled with
// a server, with one session on it.
func hostOf(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeHostFile(t, dir, "link.json", hostlink.Link{Primary: noServer, ServerID: "sid", HostID: "host-1"})
	writeHostFile(t, dir, "fleet.json", map[string]any{
		"url": "https://" + noServer, "pin": "sha256:test", "worker_id": "host-1", "cell_id": "cell-1", "of_server": true,
		"settings": map[string]any{"profile": "own"},
	})
	if err := os.MkdirAll(filepath.Join(dir, "teams", "tabcdefghijkl", "vm", "run-1"), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Drain and its cancel need no switch on a machine that joined a server,
// and count the sessions it holds.
func TestAJoinedMachineDrainsWithoutASwitch(t *testing.T) {
	t.Setenv(workerPreviewEnv, "")
	dir := hostOf(t)
	if err := hostCmd([]string{"drain", "--data-dir", dir}); err != nil {
		t.Fatal(err)
	}
	if err := admits(dir); err == nil {
		t.Error("a draining machine admits a new session VM")
	}
	var out bytes.Buffer
	if err := hostStatus(&out, dir, time.Now()); !errors.Is(err, errHostNotLinked) || !strings.Contains(out.String(), "1 session VM left") {
		t.Errorf("status of a draining machine = %v\n%s", err, out.String())
	}
	if err := hostCmd([]string{"drain", "--cancel", "--data-dir", dir}); err != nil {
		t.Fatal(err)
	}
	if err := admits(dir); err != nil {
		t.Errorf("after the drain was cancelled the machine admits no session VM: %v", err)
	}
}

// A machine its server removed says so, with what is left on it, and never
// that it is ready.
func TestARemovedMachineSaysWhatIsLeft(t *testing.T) {
	t.Parallel()
	dir, now := hostOf(t), time.Now()
	writeHostFile(t, dir, "status.json", hostlink.Status{State: hostlink.StateRefused, Error: sshd.BannerNotAHost, Since: now, UpdatedAt: now})
	writeHostFile(t, dir, "fleet-status.json", fleetlink.Status{State: fleet.StateReady, VMs: 1, Accepted: true, AcceptedAt: now, UpdatedAt: now})
	var out bytes.Buffer
	err := hostStatus(&out, dir, now)
	if !errors.Is(err, errHostNotLinked) || strings.Contains(out.String(), "ready") ||
		!strings.Contains(out.String(), "it still holds 1 session, kept stopped") || !strings.Contains(out.String(), "host discard-sessions") {
		t.Errorf("status of a removed machine = %v\n%s", err, out.String())
	}
}

// A machine that does not reach its server never says that it is ready, and
// says that sessions are stopped only when they are.
func TestAMachineWithNoLinkDoesNotSayReady(t *testing.T) {
	held := sessionCgroup
	t.Cleanup(func() { sessionCgroup = held })
	sessionCgroup = t.TempDir()
	vmEvents := func(run, events string) {
		unit := filepath.Join(sessionCgroup, "cloudfield-t.slice", "cloudfield-t-tabcdefghijkl.slice", "cloudfield-vm-tabcdefghijkl-"+run+".service")
		if err := os.MkdirAll(unit, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(unit, "cgroup.events"), []byte(events), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	vmEvents("run-1", "populated 1\nfrozen 0\n")
	dir, now := hostOf(t), time.Now()
	writeHostFile(t, dir, "fleet-status.json", fleetlink.Status{State: fleet.StateReady, VMs: 2, Accepted: true, AcceptedAt: now, UpdatedAt: now})
	check := func(state, want string) {
		t.Helper()
		writeHostFile(t, dir, "status.json", hostlink.Status{State: state, Since: now, UpdatedAt: now})
		var out bytes.Buffer
		if _ = hostStatus(&out, dir, now); !strings.Contains(out.String(), want) {
			t.Errorf("status of a link that is %s does not say %q:\n%s", state, want, out.String())
		}
	}
	check(hostlink.StateConnected, "sessions: ready, 2 here")
	check(hostlink.StateUnreachable, "sessions: 2 here\n")
	vmEvents("run-2", "populated 1\nfrozen 1\n")
	var out bytes.Buffer
	if _ = hostStatus(&out, dir, now); !strings.Contains(out.String(), "sessions: 2 here, 1 of them stopped where they are") {
		t.Errorf("status with one session stopped:\n%s", out.String())
	}
}

// A join that was cut short is finished by the same command, with the key
// the server holds and no other code.
func TestAnUnfinishedJoinGoesOnWithoutACode(t *testing.T) {
	t.Parallel()
	p := testprimary.Start(t, "127.0.0.1:0").Unkeyed(t)
	dir := t.TempDir()
	if _, err := hostlink.Join(t.Context(), dir, p.Addr(), p.Code, "", false); err != nil {
		t.Fatal(err)
	}
	link, err := hostlink.ReadLink(dir)
	if err != nil {
		t.Fatal(err)
	}
	link.HostID = ""
	writeHostFile(t, dir, "link.json", link)
	var out bytes.Buffer
	if err = hostJoin(t.Context(), &out, strings.NewReader(""), dir, p.Addr(), "", true, true, false); err != nil {
		t.Fatalf("the same join again = %v\n%s", err, out.String())
	}
	if link, err = hostlink.ReadLink(dir); err != nil || link.HostID != testprimary.HostID {
		t.Errorf("link after it = %+v, %v", link, err)
	}
	if err = hostJoin(t.Context(), &out, strings.NewReader(testJoinCode(t)), dir, noServer, "", true, true, false); err == nil || !strings.Contains(err.Error(), "was not finished. To finish it") {
		t.Errorf("a join to another server over it = %v", err)
	}
}

// A join never replaces another whose server may still list this machine:
// not one whose server cannot be asked, and not one made while the code was
// read.
func TestAJoinReplacesNoOtherJoin(t *testing.T) {
	t.Parallel()
	other := hostlink.Link{Primary: noServer, ServerID: "sid"}
	p := testprimary.Start(t, "127.0.0.1:0").Unkeyed(t)
	for _, c := range []struct {
		name  string
		stdin func(dir string) io.Reader
		want  string
	}{
		{"its server cannot be asked", func(dir string) io.Reader {
			writeHostFile(t, dir, "link.json", other)
			if _, err := sshd.LoadOrCreateHostKey(hostlink.KeyPath(dir)); err != nil {
				t.Fatal(err)
			}
			return strings.NewReader(p.Code)
		}, "cannot be asked"},
		{"made meanwhile", func(dir string) io.Reader {
			return &onRead{r: strings.NewReader(p.Code), do: func() { writeHostFile(t, dir, "link.json", other) }}
		}, "meanwhile"},
	} {
		dir := t.TempDir()
		err := hostJoin(t.Context(), &bytes.Buffer{}, c.stdin(dir), dir, p.Addr(), "", true, true, false)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: join = %v; want %q", c.name, err, c.want)
		}
		if link, readErr := hostlink.ReadLink(dir); readErr != nil || link.Primary != noServer {
			t.Errorf("%s: link after it = %+v, %v", c.name, link, readErr)
		}
		if p.Joined() {
			t.Fatalf("%s: the other server took this machine", c.name)
		}
	}
}

// A forget that was cut short after the key was deleted is done again, and
// the machine joins with a new key.
func TestAForgetThatWasCutShortIsDoneAgain(t *testing.T) {
	t.Parallel()
	p := testprimary.Start(t, "127.0.0.1:0").Unkeyed(t)
	dir := t.TempDir()
	writeHostFile(t, dir, "link.json", hostlink.Link{Primary: noServer, ServerID: "sid", HostID: "host-1"})
	if err := hostJoin(t.Context(), &bytes.Buffer{}, strings.NewReader(p.Code), dir, p.Addr(), "", true, true, false); err != nil {
		t.Fatal(err)
	}
	if link, err := hostlink.ReadLink(dir); err != nil || link.ServerID != p.ServerID || !p.Joined() {
		t.Errorf("link after it = %+v, %v", link, err)
	}
}

// What cannot be shown to be removed is never deleted or joined over.
func TestAMachineWhoseServerCannotBeAskedIsLeftAsItIs(t *testing.T) {
	t.Parallel()
	dir := hostOf(t)
	yes := func(string) (bool, error) { t.Error("the person was asked"); return true, nil }
	if err := discardSessions(t.Context(), &bytes.Buffer{}, dir, yes); err == nil || !strings.Contains(err.Error(), "nothing was deleted") {
		t.Errorf("discard-sessions with no server to ask = %v", err)
	}
	if _, err := settleEarlierJoin(t.Context(), &bytes.Buffer{}, dir, noServer, true); err == nil || !strings.Contains(err.Error(), "already joined the main machine at "+noServer) {
		t.Errorf("a join over a join whose server cannot be asked = %v", err)
	}
	held, err := heldSessions(dir)
	if err != nil || len(held) != 1 || held[0] != "run-1" {
		t.Errorf("the machine holds %v, %v; want run-1 still", held, err)
	}
	if _, err = fleetlink.ReadJoined(dir); err != nil {
		t.Errorf("the enrolment is gone: %v", err)
	}
}

// On a machine that holds a server's data nothing is asked, ended or
// deleted, whatever it joined before.
func TestSessionsAreNotDiscardedOnAServer(t *testing.T) {
	t.Parallel()
	dir := hostOf(t)
	if err := os.WriteFile(filepath.Join(dir, "cloudfield.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := discardSessions(t.Context(), &bytes.Buffer{}, dir, nil)
	if err == nil || !strings.Contains(err.Error(), "a Cloudfield server's data directory") {
		t.Errorf("discard-sessions on a server = %v", err)
	}
	if held, heldErr := heldSessions(dir); heldErr != nil || len(held) != 1 {
		t.Errorf("the machine holds %v, %v; want its session still", held, heldErr)
	}
}

// A machine whose server names another browser or session image than its
// service began with starts again for it, and otherwise goes on.
func TestAMachineStartsAgainForItsServersImages(t *testing.T) {
	t.Parallel()
	running, err := fleetlink.BinarySHA256()
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		session, browser string
		restarts         bool
	}{
		"the same images":       {"session:1", "browser:1", false},
		"another session image": {"session:2", "browser:1", true},
		"another browser":       {"session:1", "browser:2", true},
	} {
		dir := hostOf(t)
		writeHostFile(t, dir, "fleet.json", map[string]any{
			"url": "https://" + noServer, "pin": "sha256:test", "worker_id": "host-1", "cell_id": "cell-1", "of_server": true,
			"settings": map[string]any{"profile": "own", "build_sha256": running, "session_image": c.session, "browser_image": c.browser},
		})
		notes, err := openOwnNotes(dir)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		restarted := false
		followServer(ctx, dir, notes, fleet.Settings{SessionImage: "session:1", BrowserImage: "browser:1"},
			func(context.Context, fleet.Settings) error { return errors.New("no install is due") }, func() { restarted = true })
		cancel()
		if restarted != c.restarts {
			t.Errorf("%s: started again %v, want %v", name, restarted, c.restarts)
		}
	}
}
