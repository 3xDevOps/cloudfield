package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/hostlink"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/selfupdate/releasetest"
	"github.com/3xDevOps/cloudfield/internal/sshd"

	fleet "github.com/3xDevOps/cloudfield/wire/fleet/v1"
)

// A machine installs exactly the signed release its server runs, and
// leaves its binary alone, with the reason a person needs, for any other.
func TestAMachineInstallsOnlyTheReleaseItsServerRuns(t *testing.T) {
	t.Setenv(selfupdate.OptOutEnv, "")
	asset := "aether-server-" + goruntime.GOOS + "-" + goruntime.GOARCH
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
		{"no release", fleet.Settings{BuildSHA256: digest}, nil, "the server runs a build that is no release: update this machine by hand"},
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
			self := filepath.Join(t.TempDir(), "aether-server")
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

// Sessions on a machine that does not reach its server are frozen, and it
// never says that it is ready.
func TestAMachineWithNoLinkDoesNotSayReady(t *testing.T) {
	t.Parallel()
	dir, now := hostOf(t), time.Now()
	writeHostFile(t, dir, "fleet-status.json", fleetlink.Status{State: fleet.StateReady, VMs: 2, Accepted: true, AcceptedAt: now, UpdatedAt: now})
	for state, want := range map[string]string{hostlink.StateConnected: "sessions: ready, 2 here", hostlink.StateUnreachable: "sessions: 2 here, stopped where they are"} {
		writeHostFile(t, dir, "status.json", hostlink.Status{State: state, Since: now, UpdatedAt: now})
		var out bytes.Buffer
		if _ = hostStatus(&out, dir, now); !strings.Contains(out.String(), want) {
			t.Errorf("status of a link that is %s does not say %q:\n%s", state, want, out.String())
		}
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
	if err := clearRemovedJoin(t.Context(), &bytes.Buffer{}, dir, true); err == nil || !strings.Contains(err.Error(), "already joined the Cloudfield server at "+noServer) {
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
	if err := os.WriteFile(filepath.Join(dir, "aether.db"), nil, 0o600); err != nil {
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
