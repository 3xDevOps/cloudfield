//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/selfupdate/releasetest"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/version"
)

// Root can write to a mode 0555 directory. Run the read-only update
// without its privileges even when the test runs as root.
func init() {
	if os.Geteuid() == 0 {
		readOnlyUpdateUser = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}}
	}
}

func TestWarnShadowedNamesADifferentCloudfieldInPath(t *testing.T) {
	dir := t.TempDir()
	self := filepath.Join(dir, "self", "cloudfield")
	onPath := filepath.Join(dir, "my tools", "cloudfield")
	for _, path := range []string{self, onPath} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", filepath.Dir(onPath))

	var out bytes.Buffer
	warnShadowed(&out, self)
	want := "warning: cloudfield in PATH is " + onPath + ", a different binary; update it with: '" + onPath + "' update\n"
	if out.String() != want {
		t.Errorf("warning = %q, want %q", out.String(), want)
	}

	if err := os.Remove(onPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, onPath); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	warnShadowed(&out, self)
	if out.Len() != 0 {
		t.Errorf("a PATH link to this binary warned: %q", out.String())
	}
}

func TestOfferSysbox(t *testing.T) {
	ctx := t.Context()
	osRelease := func(body string) string {
		path := filepath.Join(t.TempDir(), "os-release")
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	runtimes := func(out string, err error) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return out, err }
	}
	plain := `{"runc":{}}`
	for name, tc := range map[string]struct {
		release  string
		runtimes func(context.Context) (string, error)
		want     bool
	}{
		"ubuntu without sysbox":     {"ID=ubuntu\nID_LIKE=debian\n", runtimes(plain, nil), true},
		"debian derivative":         {"ID=pop\nID_LIKE=\"ubuntu debian\"\n", runtimes(plain, nil), true},
		"sysbox already registered": {"ID=ubuntu\n", runtimes(`{"runc":{},"sysbox-runc":{}}`, nil), false},
		"not debian":                {"ID=fedora\n", runtimes(plain, nil), false},
		"docker unavailable":        {"ID=ubuntu\n", runtimes("", errors.New("no docker")), false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := offerSysbox(ctx, osRelease(tc.release), tc.runtimes); got != tc.want {
				t.Errorf("offerSysbox = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestUpdatePackagedChecksButNeverApplies covers the Android app, which runs
// `update --check --json` for its notice and installs updates itself.
func TestUpdatePackagedChecksButNeverApplies(t *testing.T) {
	t.Setenv(selfupdate.PackagedEnv, "Android app")
	out, err := captureStdout(t, func() error { return runUpdate([]string{"--check", "--json"}) })
	if err != nil {
		t.Fatalf("packaged check: %v", err)
	}
	var got selfupdate.Check
	if err = json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("check output %q: %v", out, err)
	}
	if got.Packaged != "Android app" || got.CanSelfUpdate {
		t.Fatalf("check = %+v, want packaged with no self-update", got)
	}

	err = runUpdate(nil)
	if err == nil || !strings.Contains(err.Error(), "update the Android app instead") {
		t.Fatalf("packaged apply = %v, want the refusal", err)
	}
}

func TestServerFirstRefusesWhenAnAdminCanUpdateTheServer(t *testing.T) {
	var out bytes.Buffer
	err := serverFirst(&out, selfupdate.Release{Version: "v0.9.0"}, linkedServer{reachable: true, version: "v0.8.0", admin: true, capable: true})
	if err == nil || !strings.HasPrefix(err.Error(), named("update the server first: cloudfield server update")) {
		t.Fatalf("err = %v, want the server-first refusal", err)
	}
}

// The super admin may be at a machine with no cfd.
func TestServerFirstHandsTheServerUpdateToASuperAdmin(t *testing.T) {
	if cli.SelfCommand() == "cloudfield" {
		t.Fatal("this binary is named cloudfield, so a command handed to a super admin cannot be told from one the caller runs")
	}
	var out bytes.Buffer
	if err := serverFirst(&out, selfupdate.Release{Version: "v0.9.0"}, linkedServer{reachable: true, version: "v0.8.0"}); err != nil ||
		out.String() != "the server runs v0.8.0; ask a super admin to run: cloudfield server update\n" {
		t.Fatalf("serverFirst for a member = %q, %v; want the super admin's command naming cloudfield", out.String(), err)
	}
}

// With builds on both sides a client never moves ahead of its server,
// whatever the tags say: v0.9.0-beta.3 at build 430 is ahead of a server
// on v0.9.0-nightly.10 at build 400, though beta sorts below nightly.
func TestServerFirstOrdersByBuild(t *testing.T) {
	server := linkedServer{reachable: true, version: "v0.9.0-nightly.10", build: 400, admin: true, capable: true}
	var out bytes.Buffer
	err := serverFirst(&out, selfupdate.Release{Version: "v0.9.0-beta.3", Build: 430}, server)
	if err == nil || !strings.HasPrefix(err.Error(), "update the server first") {
		t.Fatalf("err = %v, want the server-first refusal", err)
	}
	if err := serverFirst(&out, selfupdate.Release{Version: "v0.9.0-beta.3", Build: 390}, server); err != nil {
		t.Fatalf("a lower build: %v, want the install to proceed", err)
	}
	latest := selfupdate.Check{Latest: "v0.9.0-beta.3", LatestBuild: 430}
	if got := targetRelease("v0.9.0-beta.3", latest, server); got.Build != 430 {
		t.Fatalf("target = %+v, want the release check's build", got)
	}
}

func TestServerFirstProceeds(t *testing.T) {
	for name, server := range map[string]linkedServer{
		"unreachable":   {},
		"current":       {reachable: true, version: "v0.9.0", admin: true, capable: true},
		"ahead":         {reachable: true, version: "v0.9.1", admin: true, capable: true},
		"dev server":    {reachable: true, version: "dev", admin: true, capable: true},
		"member":        {reachable: true, version: "v0.8.0"},
		"manual server": {reachable: true, version: "v0.8.0", admin: true, manual: []string{"sudo cloudfield update"}},
	} {
		var out bytes.Buffer
		if err := serverFirst(&out, selfupdate.Release{Version: "v0.9.0"}, server); err != nil {
			t.Errorf("%s: err = %v, want the install to proceed", name, err)
		}
	}
}

func TestServerFirstNeutralizesTheServersVersion(t *testing.T) {
	var out bytes.Buffer
	if err := serverFirst(&out, selfupdate.Release{Version: "v0.9.0"}, linkedServer{reachable: true, version: "v0.8.0-rc\x1b[2J"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "the server runs v0.8.0-rc [2J") {
		t.Fatalf("output = %q, want control characters neutralized", out.String())
	}
}

func TestMatchServerInstallsTheServersRelease(t *testing.T) {
	old := version.Version
	version.Version = "v0.8.0"
	t.Cleanup(func() { version.Version = old })
	for _, tc := range []struct {
		name   string
		server linkedServer
		want   string
	}{
		{"ahead", linkedServer{reachable: true, version: "v0.9.0"}, "v0.9.0"},
		{"ahead from source", linkedServer{reachable: true, version: "v0.9.0-3-gabc1234"}, "v0.9.0"},
		{"same", linkedServer{reachable: true, version: "v0.8.0"}, ""},
		{"behind", linkedServer{reachable: true, version: "v0.7.0"}, ""},
		{"dev server", linkedServer{reachable: true, version: "dev"}, ""},
		{"not a tag", linkedServer{reachable: true, version: "0.9.0"}, ""},
		{"unreachable", linkedServer{}, ""},
	} {
		if got := matchServer(tc.server); got != tc.want {
			t.Errorf("%s: matchServer = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// The client matches its server by the server's gate order: by build when
// both report one, else by version, so a client the gate refuses always
// has the server's release to move to. Installing it still goes through
// selfupdate.RefuseDowngrade, which reads the signed build.
func TestMatchServerFollowsTheServersGate(t *testing.T) {
	oldVersion, oldBuild := version.Version, version.Build
	version.Version, version.Build = "v0.9.0-beta.2", "412"
	t.Cleanup(func() { version.Version, version.Build = oldVersion, oldBuild })
	for name, tc := range map[string]struct {
		server linkedServer
		want   string
	}{
		"server without a build, newer by version": {linkedServer{reachable: true, version: "v0.9.0-nightly.10"}, "v0.9.0-nightly.10"},
		"lower build, newer by version":            {linkedServer{reachable: true, version: "v0.9.0-nightly.10", build: 400}, ""},
		"higher build":                             {linkedServer{reachable: true, version: "v0.9.0-nightly.14", build: 420}, "v0.9.0-nightly.14"},
		"same code on another channel":             {linkedServer{reachable: true, version: "v0.9.0-nightly.12", build: 412}, ""},
	} {
		if got := matchServer(tc.server); got != tc.want {
			t.Errorf("%s: matchServer = %q, want %q", name, got, tc.want)
		}
	}
}

// On a server host the release's cloudfield-server must know this build's
// store schema, or it could not open the database.
func TestUpdateRefusesAServerThatCannotOpenTheDatabase(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("cloudfield-server is installed beside the CLI on Linux only")
	}
	rel := releasetest.Serve(t, "v0.9.0", map[string][]byte{"cloudfield-linux-amd64": []byte("cli")})
	dir := t.TempDir()
	self := filepath.Join(dir, "cloudfield")
	if err := checkServerSchema(t.Context(), rel.URL, "v0.9.0", self); err != nil {
		t.Fatalf("a client-only install: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cloudfield-server"), []byte("server"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkServerSchema(t.Context(), rel.URL, "v0.9.0", self); err != nil {
		t.Fatalf("a release at this schema: %v", err)
	}
	rel.SetStoreSchema(store.SchemaVersion() - 1)
	err := checkServerSchema(t.Context(), rel.URL, "v0.9.0", self)
	want := fmt.Sprintf("it knows store schema %d and this build's server migrates the database to schema %d", store.SchemaVersion()-1, store.SchemaVersion())
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want both schemas named", err)
	}
}

func TestUpdateCommandNamesOnlyACloudfieldThatIsOurs(t *testing.T) {
	dir := t.TempDir()
	self := filepath.Join(dir, "cloudfield")
	if err := os.WriteFile(self, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if got := updateCommandFor(self); got != "cloudfield update" {
		t.Fatalf("no cloudfield link: %q", got)
	}
	if err := os.Symlink("cloudfield", filepath.Join(dir, "cloudfield")); err != nil {
		t.Fatal(err)
	}
	if got := updateCommandFor(self); got != "cloudfield update" {
		t.Fatalf("with the link: %q", got)
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "cloudfield"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", other+string(os.PathListSeparator)+dir)
	if got := updateCommandFor(self); got != "cloudfield update" {
		t.Fatalf("another cloudfield earlier on PATH: %q", got)
	}
	if err := selfupdate.Link(dir); err != nil {
		t.Fatal(err)
	}
	if got := updateCommandFor(self); got != "cfd update" {
		t.Fatalf("with the cfd link: %q", got)
	}
}

func TestUpdateCommandNamesSudoForAnUnwritableDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	dir := t.TempDir()
	self := filepath.Join(dir, "cloudfield")
	if err := os.WriteFile(self, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if err := selfupdate.Link(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if got := updateCommandFor(self); got != "sudo cfd update" {
		t.Fatalf("read-only dir: %q", got)
	}
}

func TestPrintCheckNamesTheOptOutVariableThatIsSet(t *testing.T) {
	for _, tc := range []struct {
		name, old, new, want string
	}{
		{"new name", "", "1", "CLOUDFIELD_NO_UPDATE_CHECK is set"},
		{"old name keeps working", "1", "", "CLOUDFIELD_NO_UPDATE_CHECK is set"},
		{"both names", "1", "1", "CLOUDFIELD_NO_UPDATE_CHECK is set"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CLOUDFIELD_NO_UPDATE_CHECK", tc.old)
			t.Setenv("CLOUDFIELD_NO_UPDATE_CHECK", tc.new)
			out, err := captureStdout(t, func() error {
				printCheck(selfupdate.Check{Disabled: true})
				return nil
			})
			if err != nil || !strings.Contains(out, tc.want) {
				t.Fatalf("printCheck = %q, %v; want it to contain %q", out, err, tc.want)
			}
		})
	}
}
