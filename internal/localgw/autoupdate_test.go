//go:build !windows

package localgw

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/localops"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/testhome"
	"github.com/3xDevOps/cloudfield/internal/version"
)

// local calls a local verb and decodes its answer into v.
func local(t *testing.T, g *Gateway, verb, body string, v any) {
	t.Helper()
	rec := do(g, http.MethodPost, "/local/v1/"+verb, body, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s = %d: %s", verb, rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatal(err)
	}
}

func assertHeld(t *testing.T, g *Gateway) {
	t.Helper()
	g.builds.Wait()
	select {
	case <-g.Exit():
		t.Fatalf("the gateway exited %d while the restart was held", g.ExitCode())
	default:
	}
}

func applied(t *testing.T) {
	t.Helper()
	stubApply(t, func(context.Context, string, string) ([]string, error) {
		return []string{"/usr/local/bin/aether"}, nil
	})
}

func TestUpdateApplyHoldsTheRestartUntilReleased(t *testing.T) {
	const built = `{"phase":"done","path":"/home/u/.local/share/aether/desktop"}` + "\n"
	for name, tc := range map[string]struct {
		build string
		code  int
		app   bool
		phase string
		exit  int
	}{
		"rebuilt app": {built, 0, true, localops.PhaseDone, ExitRelaunch},
		"no app":      {"", 0, false, phaseIdle, 0},
	} {
		t.Run(name, func(t *testing.T) {
			pinVersion(t)
			applied(t)
			g := updateGateway(t, &verbStubBackend{}, true)
			stubRebuild(t, fakeBuild(t, tc.build, "", tc.code), tc.app)
			var got applyAnswer
			local(t, g, "update.apply", `{"hold":"tab-1"}`, &got)
			if !got.Restarting || got.Rebuilding != tc.app {
				t.Fatalf("apply = %+v", got)
			}
			assertHeld(t, g)
			if phase := status(t, g).Phase; phase != tc.phase {
				t.Fatalf("phase = %q, want %q", phase, tc.phase)
			}
			// A page reloaded meanwhile asks again and builds nothing twice.
			local(t, g, "update.apply", `{"hold":"tab-1"}`, &got)
			if !got.Restarting || got.Rebuilding {
				t.Fatalf("second apply = %+v, want only the restart left", got)
			}
			assertHeld(t, g)
			local(t, g, "update.restart", "{}", &struct{}{})
			waitForExit(t, g)
			if g.ExitCode() != tc.exit {
				t.Fatalf("exit code = %d, want %d", g.ExitCode(), tc.exit)
			}
		})
	}
}

// The page keeps the error and its button; that click builds again and ends
// as it always did.
func TestUpdateApplyKeepsAPageWhoseHeldRebuildFailed(t *testing.T) {
	pinVersion(t)
	applied(t)
	g := updateGateway(t, &verbStubBackend{}, true)
	stubRebuild(t, fakeBuild(t, `{"phase":"error","error":"npm install: exit status 1"}`+"\n", "", 1), true)
	local(t, g, "update.apply", `{"hold":"tab-1"}`, &applyAnswer{})
	assertHeld(t, g)
	if got := status(t, g); got.Phase != localops.PhaseError || got.Error != "npm install: exit status 1" {
		t.Fatalf("update.status = %+v, want the build's error", got)
	}
	var again applyAnswer
	local(t, g, "update.apply", "{}", &again)
	if !again.Rebuilding {
		t.Fatalf("second apply = %+v, want another build", again)
	}
	waitForExit(t, g)
	version.Version = releaseTag
	var got autoCheck
	if local(t, updateGateway(t, &verbStubBackend{}, true), "update.check", "{}", &got); got.UpdatedTo != "" {
		t.Fatalf("updated_to = %q beside an app that did not build", got.UpdatedTo)
	}
}

func TestUpdateCheckShowsAHeldUpdateToAReloadedPage(t *testing.T) {
	pinVersion(t)
	applied(t)
	g := updateGateway(t, &verbStubBackend{}, true)
	release := filepath.Join(t.TempDir(), "release")
	stubRebuild(t, scriptBuild(t, "while [ ! -e "+shellQuote(release)+" ]; do sleep 0.01; done\n"+
		`printf '{"phase":"done","path":"/home/u/.local/share/aether/desktop"}\n'`+"\n"), true)
	local(t, g, "update.apply", `{"hold":"tab-1"}`, &applyAnswer{})
	for _, rebuilding := range []bool{true, false} {
		if !rebuilding {
			if err := os.WriteFile(release, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			assertHeld(t, g)
		}
		var got struct {
			Held *heldUpdate `json:"held_update"`
		}
		local(t, g, "update.check", "{}", &got)
		if want := (heldUpdate{releaseTag, "tab-1", rebuilding}); got.Held == nil || *got.Held != want {
			t.Fatalf("held_update = %+v, want %+v", got.Held, want)
		}
	}
	local(t, g, "update.restart", "{}", &struct{}{})
	waitForExit(t, g)
}

// A page that held the restart can be gone when the next update is asked for.
func TestUpdateApplyWithoutAHoldRestartsWhatWasHeld(t *testing.T) {
	pinVersion(t)
	applied(t)
	g := updateGateway(t, &verbStubBackend{}, true)
	stubRebuild(t, fakeBuild(t, `{"phase":"done","path":"/home/u/.local/share/aether/desktop"}`+"\n", "", 0), true)
	local(t, g, "update.apply", `{"hold":"tab-1"}`, &applyAnswer{})
	assertHeld(t, g)
	local(t, g, "update.apply", "{}", &applyAnswer{})
	waitForExit(t, g)
	if g.ExitCode() != ExitRelaunch {
		t.Fatalf("exit code = %d, want %d", g.ExitCode(), ExitRelaunch)
	}
}

// The helper waits a minute for the app to quit, so a held restart must not
// have started it.
func TestUpdateApplyOnWindowsHoldsTheHelperToo(t *testing.T) {
	pinVersion(t)
	applied(t)
	g := updateGateway(t, &verbStubBackend{}, true)
	g.cfg.ShellQuitsOnHandoff = true
	stubRebuild(t, fakeBuild(t, `{"phase":"done","path":"staged"}`+"\n", "", 0), true)
	started := false
	stubHandoff(t, func(string, []int) error { started = true; return nil })
	local(t, g, "update.apply", `{"hold":"tab-1"}`, &applyAnswer{})
	assertHeld(t, g)
	if started {
		t.Fatal("the helper started while the restart was held")
	}
	local(t, g, "update.restart", "{}", &struct{}{})
	waitForExit(t, g)
	if !started || g.ExitCode() != ExitUpdaterRestarts {
		t.Fatalf("helper started = %v, exit code = %d, want %d", started, g.ExitCode(), ExitUpdaterRestarts)
	}
}

type autoCheck struct {
	AutoApply   bool   `json:"auto_apply"`
	AutoBlocked string `json:"auto_blocked"`
	UpdatedTo   string `json:"updated_to"`
}

// refusing is a server on releaseTag that takes no older client.
func refusing() Backend {
	return &verbStubBackend{apiStubBackend: apiStubBackend{results: map[string]json.RawMessage{
		protocol.MethodServerInfo: json.RawMessage(`{"server_version":"v1.3.0","min_client_version":"v1.3.0"}`),
	}}}
}

// stubAutomatic stands in for the command line's rule and install, which act
// on the running executable, and fails the test if a click's install runs.
func stubAutomatic(t *testing.T, allowed error, install func(tag string) (string, error)) {
	t.Helper()
	pinVersion(t)
	stubApply(t, func(context.Context, string, string) ([]string, error) {
		t.Error("an automatic update went the way of a click")
		return nil, errors.New("not this way")
	})
	stubProbe(t, func() (selfupdate.Access, error) {
		return selfupdate.Access{Path: "/x/aether", Method: selfupdate.MethodDirect}, nil
	})
	oldAllowed, oldInstall := autoUpdateAllowed, installAutomatic
	t.Cleanup(func() { autoUpdateAllowed, installAutomatic = oldAllowed, oldInstall })
	autoUpdateAllowed = func() (string, error) { return "/x/aether", allowed }
	installAutomatic = func(_ context.Context, _, _, tag string) (selfupdate.Automatic, error) {
		got, err := install(tag)
		return selfupdate.Automatic{Version: got, Unlock: func() {}}, err
	}
}

func TestUpdateApplyInstallsAnAutomaticUpdateOnce(t *testing.T) {
	for name, fails := range map[string]error{"installed": nil, "failed": errors.New("checksum mismatch")} {
		t.Run(name, func(t *testing.T) {
			installs := 0
			stubAutomatic(t, nil, func(tag string) (string, error) { installs++; return tag, fails })
			stubRebuild(t, "/bin/true", false)
			// A torn record must not turn the updates off.
			path, err := updateRecordPath()
			if err != nil {
				t.Fatal(err)
			}
			if err = selfupdate.WriteFileAtomic(path, []byte(`{"tried":"v1`)); err != nil {
				t.Fatal(err)
			}
			g := updateGateway(t, refusing(), true)
			var got autoCheck
			if local(t, g, "update.check", "{}", &got); !got.AutoApply {
				t.Fatal("no automatic update offered")
			}
			rec := do(g, http.MethodPost, "/local/v1/update.apply", `{"auto":true,"hold":"tab-1"}`, true)
			if ok := rec.Code == http.StatusOK; ok != (fails == nil) {
				t.Fatalf("apply = %d: %s", rec.Code, rec.Body)
			}
			// Another gateway on this computer.
			second := updateGateway(t, refusing(), true)
			if local(t, second, "update.check", "{}", &got); got.AutoApply {
				t.Fatal("a release that was tried was offered again")
			}
			rec = do(second, http.MethodPost, "/local/v1/update.apply", `{"auto":true}`, true)
			if rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), "already tried") || installs != 1 {
				t.Fatalf("second gateway = %d: %s; %d installs, want 1", rec.Code, rec.Body, installs)
			}
		})
	}
}

func TestAutomaticUpdateNeedsTheRuleAndALiveRefusal(t *testing.T) {
	for name, tc := range map[string]struct {
		allowed error
		backend Backend
		blocked string
	}{
		"off":              {fmt.Errorf("%w: it is off", cli.ErrAutoUpdateOff), refusing(), ""},
		"shared directory": {errors.New("/x is not yours alone to write"), refusing(), "/x is not yours alone to write"},
		"silent server":    {nil, &verbStubBackend{}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			stubAutomatic(t, tc.allowed, func(tag string) (string, error) {
				t.Error("an update was installed")
				return tag, nil
			})
			g := updateGateway(t, tc.backend, true)
			var got autoCheck
			if local(t, g, "update.check", "{}", &got); got != (autoCheck{AutoBlocked: tc.blocked}) {
				t.Fatalf("update.check = %+v, want no offer and reason %q", got, tc.blocked)
			}
			if rec := do(g, http.MethodPost, "/local/v1/update.apply", `{"auto":true}`, true); rec.Code == http.StatusOK {
				t.Fatalf("apply = %s", rec.Body)
			}
		})
	}
}

// `cfd update` in a terminal can have replaced this gateway's file with a
// newer build than its server runs.
func TestUpdateApplyKeepsANewerBuildOnDisk(t *testing.T) {
	pinVersion(t)
	stubApply(t, func(context.Context, string, string) ([]string, error) {
		t.Error("the newer build was replaced")
		return nil, errors.New("replaced")
	})
	installedBehind = func(context.Context, string, string, string) (string, bool, error) { return "v1.4.0", false, nil }
	stubRebuild(t, "/bin/true", false)
	g := updateGateway(t, refusing(), true)
	var got applyAnswer
	if local(t, g, "update.apply", "{}", &got); got.Version != "v1.4.0" || !got.Restarting {
		t.Fatalf("apply = %+v, want a restart into v1.4.0", got)
	}
	waitForExit(t, g)
}

func TestUpdateCheckNamesAnInstalledReleaseOnce(t *testing.T) {
	pinVersion(t)
	applied(t)
	stubRebuild(t, "/bin/true", false)
	g := updateGateway(t, &verbStubBackend{}, true)
	local(t, g, "update.apply", `{"hold":"tab-1"}`, &applyAnswer{})
	var got autoCheck
	if local(t, g, "update.check", "{}", &got); got.UpdatedTo != "" {
		t.Fatalf("the gateway being replaced said updated to %q", got.UpdatedTo)
	}
	version.Version = releaseTag
	next := updateGateway(t, &verbStubBackend{}, true)
	for _, want := range []string{releaseTag, ""} {
		got = autoCheck{}
		if local(t, next, "update.check", "{}", &got); got.UpdatedTo != want {
			t.Fatalf("updated_to = %q, want %q", got.UpdatedTo, want)
		}
	}
}

func TestUpdateAutoSavesTheSetting(t *testing.T) {
	testhome.Isolate(t)
	if err := cli.Save(cli.Config{Addr: "example.com:2222"}); err != nil {
		t.Fatal(err)
	}
	g := updateGateway(t, &verbStubBackend{}, true)
	type answer struct {
		Enabled     bool   `json:"enabled"`
		ForcedOffBy string `json:"forced_off_by"`
	}
	for _, step := range []struct {
		body string
		want bool
	}{{"{}", true}, {`{"enabled":false}`, false}, {"{}", false}, {`{"enabled":true}`, true}} {
		var got answer
		if local(t, g, "update.auto", step.body, &got); got != (answer{Enabled: step.want}) {
			t.Fatalf("%s = %+v, want enabled %v", step.body, got, step.want)
		}
	}
	name := envname.New(cli.NoAutoUpdateEnv)
	t.Setenv(name, "1")
	var got answer
	if local(t, g, "update.auto", "{}", &got); got != (answer{ForcedOffBy: name}) {
		t.Fatalf("with %s set = %+v", name, got)
	}
}
