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
	"time"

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
		return []string{"/usr/local/bin/cloudfield"}, nil
	})
}

func TestEndUpdate(t *testing.T) {
	for _, tc := range []struct {
		name, tab            string
		built                bool
		restarts, ran, keeps bool
	}{
		{"no tab holds", "", true, true, true, false},
		{"no tab holds, build failed", "", false, true, true, false},
		{"held", "tab-1", true, true, false, true},
		{"held, build failed", "tab-1", false, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := updateGateway(t, &verbStubBackend{}, true)
			g.setHold(tc.tab, releaseTag)
			ran := false
			restarts := g.endUpdate(tc.built, func() { ran = true })
			if restarts != tc.restarts || ran != tc.ran || (g.heldUpdate() != nil) != tc.keeps {
				t.Fatalf("restarts %v, ran %v, hold %+v", restarts, ran, g.heldUpdate())
			}
		})
	}
}

func TestMayRestart(t *testing.T) {
	soon, past := unsentReport{until: time.Now().Add(time.Minute)}, unsentReport{until: time.Now().Add(-time.Second)}
	for _, tc := range []struct {
		name   string
		held   string
		age    time.Duration
		unsent map[string]unsentReport
		asked  bool
		want   bool
	}{
		{"nobody holds", "", 0, map[string]unsentReport{"b": soon}, false, true},
		{"its own tab", "a", time.Minute, nil, false, true},
		{"its own tab, just installed", "a", 0, nil, false, false},
		{"another tab holds", "b", time.Minute, nil, false, false},
		{"another tab has unsent work", "a", time.Minute, map[string]unsentReport{"b": soon}, false, false},
		{"a closed tab had unsent work", "a", time.Minute, map[string]unsentReport{"b": past}, false, true},
		{"a person asks over unsent work", "a", 0, map[string]unsentReport{"b": soon}, true, true},
	} {
		h := &restartHold{tab: tc.held, since: time.Now().Add(-tc.age), unsent: tc.unsent}
		if got := h.mayRestart(tc.asked, "a"); got != tc.want {
			t.Errorf("%s: mayRestart = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A report that is lost must be repeated before a restart can come.
func TestTheSettleTimeOutlastsARepeatedReport(t *testing.T) {
	if unsentSettle < 2*unsentRenew {
		t.Fatalf("settle %v leaves no time to repeat a report sent every %v", unsentSettle, unsentRenew)
	}
}

func TestALateReportDoesNotForgetUnsentWork(t *testing.T) {
	g := updateGateway(t, &verbStubBackend{}, true)
	g.setHold("a", releaseTag)
	g.hold.since = time.Now().Add(-time.Minute)
	for _, step := range []struct {
		report string
		want   bool
	}{
		{`{"tab":"b","unsent":true,"seq":2}`, false},
		{`{"tab":"b","unsent":false,"seq":1}`, false},
		{`{"tab":"b","unsent":false,"seq":3}`, true},
	} {
		var got struct {
			RenewMS int64 `json:"renew_ms"`
		}
		if local(t, g, "update.unsent", step.report, &got); got.RenewMS != unsentRenew.Milliseconds() {
			t.Fatalf("renew_ms = %d", got.RenewMS)
		}
		if may := g.hold.mayRestart(false, "a"); may != step.want {
			t.Fatalf("after %s mayRestart = %v, want %v", step.report, may, step.want)
		}
	}
}

// The tab whose update.apply was refused must see the other's at once,
// before that one has claimed the release.
func TestUpdateCheckShowsAnApplyFromItsStart(t *testing.T) {
	stubAutomatic(t, nil, func(tag string) (string, error) { return tag, nil })
	g := updateGateway(t, refusing(), true)
	g.updating.Store(true)
	var got struct {
		AutoApply  bool `json:"auto_apply"`
		Installing bool `json:"installing"`
	}
	if local(t, g, "update.check", "{}", &got); got.AutoApply || !got.Installing {
		t.Fatalf("update.check = %+v, want an install under way", got)
	}
}

func TestAnAutomaticRestartWaitsForAnotherTabsWork(t *testing.T) {
	stubAutomatic(t, nil, func(tag string) (string, error) { return tag, nil })
	stubRebuild(t, "/bin/true", false)
	g := updateGateway(t, refusing(), true)
	local(t, g, "update.apply", `{"auto":true,"hold":"a"}`, &applyResult{})
	g.hold.since = time.Now().Add(-time.Minute)
	for _, step := range []struct {
		unsent string
		want   bool
	}{{"true", false}, {"false", true}} {
		local(t, g, "update.unsent", `{"tab":"b","unsent":`+step.unsent+`}`, &struct{}{})
		var got struct {
			Restarting bool `json:"restarting"`
		}
		if local(t, g, "update.restart", `{"auto":true,"tab":"a"}`, &got); got.Restarting != step.want {
			t.Fatalf("with unsent %s in another tab, restarting = %v", step.unsent, got.Restarting)
		}
		if !step.want {
			assertHeld(t, g)
		}
	}
	waitForExit(t, g)
}

func TestUpdateApplyHoldsTheRestartUntilReleased(t *testing.T) {
	const built = `{"phase":"done","path":"/home/u/.local/share/cloudfield/desktop"}` + "\n"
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
		`printf '{"phase":"done","path":"/home/u/.local/share/cloudfield/desktop"}\n'`+"\n"), true)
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
	stubRebuild(t, fakeBuild(t, `{"phase":"done","path":"/home/u/.local/share/cloudfield/desktop"}`+"\n", "", 0), true)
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
		return selfupdate.Access{Path: "/x/cloudfield", Method: selfupdate.MethodDirect}, nil
	})
	oldAllowed, oldInstall := autoUpdateAllowed, installAutomatic
	t.Cleanup(func() { autoUpdateAllowed, installAutomatic = oldAllowed, oldInstall })
	autoUpdateAllowed = func() (string, error) { return "/x/cloudfield", allowed }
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
		"shared directory": {errors.New("the mode of /x lets its group write"), refusing(), "the mode of /x lets its group write"},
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

// Another gateway can have tried the release, or the person turned the
// updates off, while this one waited for the binary's lock.
func TestAutomaticUpdateReadsTheRuleAgainUnderTheLock(t *testing.T) {
	for name, meanwhile := range map[string]func(){
		"tried": func() {
			path, _ := updateRecordPath()
			_ = selfupdate.WriteFileAtomic(path, []byte(`{"tried":"v1.3.0"}`))
		},
		"turned off": func() {
			autoUpdateAllowed = func() (string, error) { return "", cli.ErrAutoUpdateOff }
		},
	} {
		t.Run(name, func(t *testing.T) {
			stubAutomatic(t, nil, func(tag string) (string, error) {
				t.Error("an update was installed")
				return tag, nil
			})
			lockBinary = func(string, time.Duration) (func(), error) {
				meanwhile()
				return func() {}, nil
			}
			g := updateGateway(t, refusing(), true)
			if rec := do(g, http.MethodPost, "/local/v1/update.apply", `{"auto":true}`, true); rec.Code == http.StatusOK {
				t.Fatalf("apply = %s", rec.Body)
			}
		})
	}
}

// Two tabs can both be offered the update before either installs it.
func TestASecondAutomaticApplyFollowsTheFirstTabsHold(t *testing.T) {
	stubAutomatic(t, nil, func(tag string) (string, error) { return tag, nil })
	stubRebuild(t, "/bin/true", false)
	g := updateGateway(t, refusing(), true)
	local(t, g, "update.apply", `{"auto":true,"hold":"tab-1"}`, &struct{}{})
	var got applyResult
	local(t, g, "update.apply", `{"auto":true,"hold":"tab-2"}`, &got)
	if got.HeldBy != "tab-1" || !got.Restarting || got.Rebuilding {
		t.Fatalf("second apply = %+v, want tab-1's hold", got)
	}
	if held := g.heldUpdate(); held == nil || held.Tab != "tab-1" {
		t.Fatalf("hold = %+v, want tab-1's", held)
	}
	assertHeld(t, g)
}

// Both of this computer's gateways must tell an install under way or done
// from one that failed.
func TestUpdateCheckTellsHowAnAutomaticUpdateStands(t *testing.T) {
	type answer struct {
		AutoApply   bool   `json:"auto_apply"`
		AutoBlocked string `json:"auto_blocked"`
		Installing  bool   `json:"installing"`
		Installed   string `json:"installed"`
	}
	for name, tc := range map[string]struct {
		fails  error
		onDisk string
		after  answer
	}{
		"installed": {nil, releaseTag, answer{Installed: releaseTag}},
		// Another copy of the CLI that shares this config.
		"installed elsewhere": {nil, runningTag, answer{AutoBlocked: alreadyTried(releaseTag)}},
		"failed":              {errors.New("checksum mismatch"), runningTag, answer{AutoBlocked: alreadyTried(releaseTag)}},
	} {
		t.Run(name, func(t *testing.T) {
			var g, second *Gateway
			var during, duringSecond, after answer
			stubAutomatic(t, nil, func(tag string) (string, error) {
				local(t, g, "update.check", "{}", &during)
				local(t, second, "update.check", "{}", &duringSecond)
				return tag, tc.fails
			})
			reportedVersion = func(string) (string, error) { return tc.onDisk, nil }
			stubRebuild(t, "/bin/true", false)
			g, second = updateGateway(t, refusing(), true), updateGateway(t, refusing(), true)
			do(g, http.MethodPost, "/local/v1/update.apply", `{"auto":true,"hold":"tab-1"}`, true)
			if want := (answer{Installing: true}); during != want || duringSecond != want {
				t.Fatalf("during the install = %+v and %+v, want %+v", during, duringSecond, want)
			}
			if local(t, second, "update.check", "{}", &after); after != tc.after {
				t.Fatalf("after the install = %+v, want %+v", after, tc.after)
			}
		})
	}
}

// A gateway that was closed mid-install leaves a try with no end.
func TestAnAutomaticUpdateWithNoEndIsUnderWayOnlyWhileLocked(t *testing.T) {
	for name, tc := range map[string]struct {
		ago        time.Duration
		locked     error
		installing bool
	}{
		"just claimed":     {time.Second, nil, true},
		"locked":           {time.Hour, selfupdate.ErrLocked, true},
		"free":             {time.Hour, nil, false},
		"clock set back":   {-time.Hour, nil, false},
		"set back, locked": {-time.Hour, selfupdate.ErrLocked, true},
	} {
		t.Run(name, func(t *testing.T) {
			stubAutomatic(t, nil, func(tag string) (string, error) { return tag, nil })
			tryLockBinary = func(string) (func(), error) { return func() {}, tc.locked }
			g := updateGateway(t, refusing(), true)
			if err := g.changeUpdateRecord(func(rec *updateRecord) {
				rec.Tried, rec.TriedAt = releaseTag, time.Now().Add(-tc.ago)
			}); err != nil {
				t.Fatal(err)
			}
			lockBinary = func(string, time.Duration) (func(), error) {
				t.Error("a read waited for the lock")
				return func() {}, nil
			}
			got := g.automaticUpdate(releaseTag, selfupdate.Access{Path: "/x/cloudfield", Method: selfupdate.MethodDirect})
			if got.Installing != tc.installing || (got.Blocked != "") == tc.installing {
				t.Fatalf("automaticUpdate = %+v, want installing %v", got, tc.installing)
			}
		})
	}
}

func TestAHeldInstallShowsARebuildThatCannotStart(t *testing.T) {
	stubAutomatic(t, nil, func(tag string) (string, error) { return tag, nil })
	stubRebuild(t, "/bin/true", true)
	lookupRealUser = func() (localops.RealUser, error) { return localops.RealUser{}, errors.New("no such account") }
	g := updateGateway(t, refusing(), true)
	var got applyResult
	local(t, g, "update.apply", `{"auto":true,"hold":"tab-1"}`, &got)
	if !got.Rebuilding {
		t.Fatalf("apply = %+v, want the page to read update.status", got)
	}
	if final := status(t, g); final.Phase != localops.PhaseError || !strings.Contains(final.Error, "no such account") {
		t.Fatalf("update.status = %+v", final)
	}
	assertHeld(t, g)
}

func TestAPlainClickKeepsNoRecord(t *testing.T) {
	pinVersion(t)
	applied(t)
	if err := cli.Save(cli.Config{Addr: "example.com:2222", AutoUpdate: "off"}); err != nil {
		t.Fatal(err)
	}
	stubRebuild(t, "/bin/true", false)
	local(t, updateGateway(t, refusing(), true), "update.apply", "{}", &applyResult{})
	path, err := updateRecordPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat %s = %v, want no file", path, err)
	}
	version.Version = releaseTag
	var got autoCheck
	if local(t, updateGateway(t, refusing(), true), "update.check", "{}", &got); got.UpdatedTo != "" {
		t.Fatalf("updated_to = %q after a plain click", got.UpdatedTo)
	}
}

// `cfd update` in a terminal can have replaced this gateway's file since it
// started.
func TestUpdateApplyReadsTheFileOnDisk(t *testing.T) {
	for name, tc := range map[string]struct {
		reported    string
		reportedErr error
		orderErr    error
		want        string
		installs    int
	}{
		"newer build":     {reported: "v1.4.0", want: "v1.4.0"},
		"unknown release": {reported: "v1.4.0", orderErr: errors.New("order the installed v1.4.0: 404")},
		"does not start":  {reportedErr: errors.New("exit status 3"), want: releaseTag, installs: 1},
	} {
		t.Run(name, func(t *testing.T) {
			pinVersion(t)
			installs := 0
			stubApply(t, func(context.Context, string, string) ([]string, error) {
				installs++
				return []string{"/x/cloudfield"}, nil
			})
			reportedVersion = func(string) (string, error) { return tc.reported, tc.reportedErr }
			old := installedBehind
			t.Cleanup(func() { installedBehind = old })
			installedBehind = func(context.Context, string, string, string) (string, bool, error) {
				return tc.reported, false, tc.orderErr
			}
			stubRebuild(t, "/bin/true", false)
			g := updateGateway(t, refusing(), true)
			rec := do(g, http.MethodPost, "/local/v1/update.apply", "{}", true)
			if installs != tc.installs {
				t.Fatalf("%d installs, want %d", installs, tc.installs)
			}
			if tc.orderErr != nil {
				if rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), tc.orderErr.Error()) {
					t.Fatalf("apply = %d: %s, want %v", rec.Code, rec.Body, tc.orderErr)
				}
				return
			}
			var got applyResult
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Version != tc.want || !got.Restarting {
				t.Fatalf("apply = %s (%v), want a restart into %s", rec.Body, err, tc.want)
			}
			waitForExit(t, g)
		})
	}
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

// A link dials for up to 90 seconds from the config it read first.
func TestLinkingKeepsASettingChangedMeanwhile(t *testing.T) {
	testhome.Isolate(t)
	linked := cli.Config{Addr: "example.com:2222", ServerID: "ab"}
	if err := cli.Save(cli.Config{Addr: "example.com:2222", AutoUpdate: "off"}); err != nil {
		t.Fatal(err)
	}
	g := updateGateway(t, &verbStubBackend{}, true)
	if perr := g.adoptLink(cli.LinkResult{Config: linked}, ""); perr != nil {
		t.Fatalf("adoptLink: %v", perr)
	}
	if saved, err := cli.Saved(); err != nil || saved.AutoUpdates() || saved.ServerID != "ab" {
		t.Fatalf("saved = %+v, %v, want the link with automatic updates off", saved, err)
	}
}

func TestSwitchingServersKeepsASettingChangedMeanwhile(t *testing.T) {
	testhome.Isolate(t)
	saved := cli.Config{Addr: "example.com:2222", Links: []cli.NamedLink{{Name: "lab", Addr: "lab.example.com:2222"}}}
	if err := cli.Save(saved); err != nil {
		t.Fatal(err)
	}
	g := updateGateway(t, &verbStubBackend{}, true)
	old := dialLink
	t.Cleanup(func() { dialLink = old })
	dialLink = func(context.Context, cli.Config) (*cli.Conn, error) {
		changed := saved
		changed.AutoUpdate = "off"
		return nil, cli.Save(changed)
	}
	local(t, g, "link.switch", `{"name":"lab"}`, &struct{}{})
	if got, err := cli.Saved(); err != nil || got.AutoUpdates() || got.GUIServer != "lab" {
		t.Fatalf("saved = %+v, %v, want lab with automatic updates off", got, err)
	}
}
