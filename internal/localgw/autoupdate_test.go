//go:build !windows

package localgw

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/localops"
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
		"rebuilt app":    {built, 0, true, localops.PhaseDone, ExitRelaunch},
		"failed rebuild": {`{"phase":"error","error":"npm install: exit status 1"}` + "\n", 1, true, localops.PhaseError, 0},
		"no app":         {"", 0, false, phaseIdle, 0},
	} {
		t.Run(name, func(t *testing.T) {
			pinVersion(t)
			applied(t)
			g := updateGateway(t, &verbStubBackend{}, true)
			stubRebuild(t, fakeBuild(t, tc.build, "", tc.code), tc.app)
			var got applyAnswer
			local(t, g, "update.apply", `{"hold":true}`, &got)
			if !got.Restarting || got.Rebuilding != tc.app {
				t.Fatalf("apply = %+v", got)
			}
			assertHeld(t, g)
			if phase := status(t, g).Phase; phase != tc.phase {
				t.Fatalf("phase = %q, want %q", phase, tc.phase)
			}
			// A page reloaded meanwhile asks again and builds nothing twice.
			local(t, g, "update.apply", `{"hold":true}`, &got)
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
	local(t, g, "update.apply", `{"hold":true}`, &applyAnswer{})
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
	AutoApply bool   `json:"auto_apply"`
	UpdatedTo string `json:"updated_to"`
}

// ownBinary points the probe at a binary only this user can replace.
func ownBinary(t *testing.T, method selfupdate.Method) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// The real check reads every directory above, /tmp included.
	selfupdate.SoleOwnerTopForTest(dir)
	t.Cleanup(func() { selfupdate.SoleOwnerTopForTest("/") })
	path := filepath.Join(dir, "aether")
	if err := os.WriteFile(path, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	stubProbe(t, func() (selfupdate.Access, error) { return selfupdate.Access{Path: path, Method: method}, nil })
	return path
}

func TestUpdateCheckOffersAnAutomaticUpdateOnce(t *testing.T) {
	pinVersion(t)
	ownBinary(t, selfupdate.MethodDirect)
	stubApply(t, func(context.Context, string, string) ([]string, error) { return nil, errors.New("checksum mismatch") })
	g := updateGateway(t, &verbStubBackend{}, true)
	var got autoCheck
	if local(t, g, "update.check", "{}", &got); !got.AutoApply {
		t.Fatal("no automatic update offered")
	}
	if rec := do(g, http.MethodPost, "/local/v1/update.apply", `{"auto":true}`, true); rec.Code == http.StatusOK {
		t.Fatal("the install did not fail")
	}
	if local(t, updateGateway(t, &verbStubBackend{}, true), "update.check", "{}", &got); got.AutoApply {
		t.Fatal("a release that failed automatically was offered again")
	}
}

func TestUpdateCheckLeavesOtherInstallsToAClick(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T){
		"password": func(t *testing.T) { ownBinary(t, selfupdate.MethodAdminPrompt) },
		"variable": func(t *testing.T) {
			ownBinary(t, selfupdate.MethodDirect)
			t.Setenv(envname.New(cli.NoAutoUpdateEnv), "1")
		},
		"setting": func(t *testing.T) {
			ownBinary(t, selfupdate.MethodDirect)
			if err := cli.Save(cli.Config{Addr: "example.com:2222", AutoUpdate: "off"}); err != nil {
				t.Fatal(err)
			}
		},
		"server beside it": func(t *testing.T) {
			path := ownBinary(t, selfupdate.MethodDirect)
			if err := os.WriteFile(filepath.Join(filepath.Dir(path), "aether-server"), nil, 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"shared directory": func(t *testing.T) {
			path := ownBinary(t, selfupdate.MethodDirect)
			if err := os.Chmod(filepath.Dir(path), 0o777); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			testhome.Isolate(t)
			pinVersion(t)
			setup(t)
			var got autoCheck
			if local(t, updateGateway(t, &verbStubBackend{}, true), "update.check", "{}", &got); got.AutoApply {
				t.Fatal("an automatic update was offered")
			}
		})
	}
}

func TestUpdateCheckNamesAnInstalledReleaseOnce(t *testing.T) {
	pinVersion(t)
	applied(t)
	stubRebuild(t, "/bin/true", false)
	g := updateGateway(t, &verbStubBackend{}, true)
	local(t, g, "update.apply", "{}", &applyAnswer{})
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
