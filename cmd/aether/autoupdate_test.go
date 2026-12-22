//go:build unix

package main

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/selfupdate/releasetest"
	"github.com/3xDevOps/cloudfield/internal/version"
)

// With cliVersionEnv set this test binary is the CLI at that version, which
// updates from the release host in cliReleasesEnv.
const (
	cliVersionEnv  = "CFD_TEST_VERSION"
	cliReleasesEnv = "CFD_TEST_RELEASES"
	cliOtherKeyEnv = "CFD_TEST_OTHER_KEY"
	cliOwnTopEnv   = "CFD_TEST_OWN_TOP"
)

func TestMain(m *testing.M) {
	if os.Getenv(cliVersionEnv) == "" {
		os.Exit(m.Run())
	}
	version.Version, releaseBase = os.Getenv(cliVersionEnv), os.Getenv(cliReleasesEnv)
	key := releasetest.PublicKey()
	if os.Getenv(cliOtherKeyEnv) != "" {
		key = releasetest.NightlyKey.Public().(ed25519.PublicKey)
	}
	selfupdate.TrustKeysForTest(key)
	selfupdate.SoleOwnerTopForTest(os.Getenv(cliOwnTopEnv))
	main()
	os.Exit(0)
}

const releasedAsset = "#!/bin/sh\nif [ \"$1\" = version ]; then echo 'aether v1.1.0 (test)'; exit; fi\necho \"reran $*\"\n"

var (
	refusal       = protocol.UpgradeRequired("v1.0.0", "v1.1.0", "v1.1.0", "cloudfield update")
	refusalPrompt = "aether: " + refusal.Error() + "\n"
)

// outdated is an installed v1.0.0 CLI linked to a server on v1.1.0 that
// refuses it, and the release host both use.
type outdated struct {
	bin   string
	rel   *releasetest.Release
	info  *fakeReply
	list  *fakeReply
	asked func() []string
}

const assetPath = "/releases/download/v1.1.0/"

func assetFor() string { return "aether-" + runtime.GOOS + "-" + runtime.GOARCH }

func newOutdated(t *testing.T, asset string) *outdated {
	t.Helper()
	o := &outdated{
		info: &fakeReply{result: protocol.ServerInfoResult{ServerVersion: "v1.1.0", MinClientVersion: "v1.1.0"}},
		list: &fakeReply{err: refusal},
	}
	o.asked = fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodServerInfo:    o.info,
		protocol.MethodWorkspaceList: o.list,
		protocol.MethodRunLaunch:     {err: refusal},
	})
	// Pin the server's host key, which the first dial prints.
	cfg, err := cli.Load()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := cli.Dial(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	for _, name := range []string{cli.NoAutoUpdateEnv, selfupdate.OptOutEnv, selfupdate.PackagedEnv} {
		t.Setenv(name, "")
		t.Setenv(envname.New(name), "")
	}
	o.rel = releasetest.Serve(t, "v1.1.0", map[string][]byte{assetFor(): []byte(asset)})
	t.Setenv(cliVersionEnv, "v1.0.0")
	t.Setenv(cliReleasesEnv, o.rel.URL)
	t.Setenv("XDG_CACHE_HOME", "")
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(cliOwnTopEnv, top)
	dir := filepath.Join(top, "bin")
	if err = errors.Join(os.Chmod(top, 0o700), os.Mkdir(dir, 0o700)); err != nil {
		t.Fatal(err)
	}
	o.bin = filepath.Join(dir, "aether")
	if err = os.Link(testBinary(t), o.bin); err != nil {
		t.Fatal(err)
	}
	return o
}

func testBinary(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return self
}

func (o *outdated) run(t *testing.T, stdin string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(o.bin, args...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var exit *exec.ExitError
	if err := cmd.Run(); err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return out.String(), errOut.String(), cmd.ProcessState.ExitCode()
}

// assertKept fails unless the installed file is still the old one, with
// nothing staged beside it.
func (o *outdated) assertKept(t *testing.T) {
	t.Helper()
	before, err := os.Stat(testBinary(t))
	if err != nil {
		t.Fatal(err)
	}
	now, err := os.Stat(o.bin)
	if err != nil || !os.SameFile(before, now) {
		t.Fatalf("the binary was replaced (%v)", err)
	}
	if staged, _ := filepath.Glob(filepath.Join(filepath.Dir(o.bin), ".aether*")); len(staged) != 0 {
		t.Fatalf("staged files left: %v", staged)
	}
}

func TestAutoUpdateRunsTheCommandAgain(t *testing.T) {
	for _, args := range [][]string{{"workspace", "list"}, {"status", "--json"}} {
		o := newOutdated(t, releasedAsset)
		t.Setenv(rerunEnv, "1")
		stdout, stderr, code := o.run(t, "", args...)
		if code != 0 || stdout != "reran "+strings.Join(args, " ")+"\n" || stderr != "aether: updated v1.0.0 to v1.1.0\n" {
			t.Fatalf("%v = %d, stdout %q, stderr %q", args, code, stdout, stderr)
		}
		if got, err := os.ReadFile(o.bin); err != nil || string(got) != releasedAsset {
			t.Fatalf("installed file = %q, %v", got, err)
		}
	}
}

func TestAutoUpdateStopsWhenTheNewClientIsRefused(t *testing.T) {
	o := newOutdated(t, "#!/bin/sh\n"+cliVersionEnv+"=v1.1.0 exec '"+testBinary(t)+"' \"$@\"\n")
	_, stderr, code := o.run(t, "", "workspace", "list")
	if code != 1 || stderr != "aether: updated v1.0.0 to v1.1.0\n"+refusalPrompt {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
}

func TestAutoUpdateSaysToRunAgainWhenTheNewClientDoesNotStart(t *testing.T) {
	asset := "#!/bin/sh\nchmod a-x \"$0\"\necho aether v1.1.0\n"
	o := newOutdated(t, asset)
	_, stderr, code := o.run(t, "", "workspace", "list")
	if code != 1 || !strings.HasPrefix(stderr, "aether: updated v1.0.0 to v1.1.0\naether: updated to v1.1.0; run the command again\naether: start "+o.bin+": ") {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
}

func TestAutoUpdateFailureKeepsTheBinary(t *testing.T) {
	for name, tc := range map[string]struct {
		asset string
		setup func(*testing.T, *outdated)
		want  string
	}{
		"other signing key": {releasedAsset, func(t *testing.T, _ *outdated) { t.Setenv(cliOtherKeyEnv, "1") }, "is not signed by a trusted release key"},
		"other digest": {releasedAsset, func(_ *testing.T, o *outdated) {
			o.rel.Tamper(assetFor(), bytes.Repeat([]byte("x"), len(releasedAsset)))
		}, "checksum mismatch"},
		"unsigned release": {releasedAsset, func(_ *testing.T, o *outdated) { o.rel.Unsign() }, selfupdate.ErrUnsigned.Error()},
		"older server": {releasedAsset, func(_ *testing.T, o *outdated) {
			o.info.answer(protocol.ServerInfoResult{ServerVersion: "v0.9.0"})
		}, "the linked server runs v0.9.0, which is not a release newer than v1.0.0"},
		"unwritable directory": {releasedAsset, func(t *testing.T, o *outdated) {
			if os.Geteuid() == 0 {
				t.Skip("root writes into a read-only directory")
			}
			dir := filepath.Dir(o.bin)
			if err := os.Chmod(dir, 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		}, "is not writable by this user"},
		"directory others can write": {releasedAsset, func(t *testing.T, o *outdated) {
			if err := os.Chmod(filepath.Dir(o.bin), 0o770); err != nil {
				t.Fatal(err)
			}
		}, "is not yours alone to write"},
		"directory above others can write": {releasedAsset, func(t *testing.T, o *outdated) {
			if err := os.Chmod(filepath.Dir(filepath.Dir(o.bin)), 0o777|os.ModeSticky); err != nil {
				t.Fatal(err)
			}
		}, "users other than you and root may write"},
		"does not start": {"#!/bin/sh\nexit 3\n", nil, "does not start: exit status 3"},
		"other version":  {"#!/bin/sh\necho aether v1.0.9\n", nil, "reports version v1.0.9, not v1.1.0"},
	} {
		t.Run(name, func(t *testing.T) {
			o := newOutdated(t, tc.asset)
			if tc.setup != nil {
				tc.setup(t, o)
			}
			_, stderr, code := o.run(t, "", "workspace", "list")
			reason, ok := strings.CutSuffix(stderr, refusalPrompt)
			if code != 1 || !ok || !strings.HasPrefix(reason, "aether: automatic update failed: ") || !strings.Contains(reason, tc.want) {
				t.Fatalf("exit %d, stderr %q, want a reason with %q, then the refusal", code, stderr, tc.want)
			}
			o.assertKept(t)
		})
	}
}

func TestAutoUpdateDownloadsOnceForTwoCommands(t *testing.T) {
	o := newOutdated(t, releasedAsset)
	unlock, err := selfupdate.Lock(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		stdout, stderr string
		code           int
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			stdout, stderr, code := o.run(t, "", "workspace", "list")
			results <- result{stdout, stderr, code}
		}()
	}
	for start := time.Now(); len(o.asked()) < 2; time.Sleep(10 * time.Millisecond) {
		if time.Since(start) > time.Minute {
			t.Fatal("both commands did not reach the server")
		}
	}
	unlock()
	for range 2 {
		if got := <-results; got != (result{"reran workspace list\n", "aether: updated v1.0.0 to v1.1.0\n", 0}) {
			t.Fatalf("command = %+v", got)
		}
	}
	if n := o.rel.Requests(assetPath + assetFor()); n != 1 {
		t.Fatalf("%d downloads, want 1", n)
	}
	if got, err := os.ReadFile(o.bin); err != nil || string(got) != releasedAsset {
		t.Fatalf("installed file = %q, %v", got, err)
	}
}

func TestAutoUpdateLeavesReadInputToThePerson(t *testing.T) {
	o := newOutdated(t, releasedAsset)
	stdout, stderr, code := o.run(t, "a task\n", "session", "--agent", "claude", "-")
	if code != 1 || stdout != "" || stderr != "aether: updated to v1.1.0; run the command again\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

// A server that updates while a command is under way refuses its next call;
// the calls it answered must not run twice.
func TestAutoUpdateNeverRepeatsAnsweredWork(t *testing.T) {
	o := newOutdated(t, releasedAsset)
	o.list.mu.Lock()
	o.list.err, o.list.result = nil, protocol.WorkspaceListResult{Workspaces: []protocol.Workspace{{ID: "ws-1", Name: "one"}}}
	o.list.mu.Unlock()
	stdout, stderr, code := o.run(t, "", "session", "--agent", "claude", "a task")
	if code != 1 || stdout != "" || !strings.Contains(stderr, refusal.Message) || strings.Contains(stderr, "automatic update") || strings.Contains(stderr, "updated") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	o.assertKept(t)
}

func TestAutoUpdateOffPrintsOnlyTheRefusal(t *testing.T) {
	for name, off := range map[string]func(*testing.T, *outdated){
		"setting": func(t *testing.T, o *outdated) {
			if stdout, stderr, _ := o.run(t, "", "update", "--auto", "off"); stdout != "automatic updates are off\n" || stderr != "" {
				t.Fatalf("update --auto off = %q, %q", stdout, stderr)
			}
		},
		"variable":       func(t *testing.T, _ *outdated) { t.Setenv(envname.New(cli.NoAutoUpdateEnv), "1") },
		"release checks": func(t *testing.T, _ *outdated) { t.Setenv(selfupdate.OptOutEnv, "1") },
		"packaged":       func(t *testing.T, _ *outdated) { t.Setenv(selfupdate.PackagedEnv, "Android app") },
		"source build":   func(t *testing.T, _ *outdated) { t.Setenv(cliVersionEnv, "v1.0.0-3-gabc1234") },
		"server host": func(t *testing.T, o *outdated) {
			if err := os.WriteFile(filepath.Join(filepath.Dir(o.bin), "aether-server"), nil, 0o755); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			o := newOutdated(t, releasedAsset)
			off(t, o)
			stdout, stderr, code := o.run(t, "", "workspace", "list")
			if code != 1 || stdout != "" || stderr != refusalPrompt {
				t.Fatalf("exit %d, stdout %q, stderr %q, want only %q", code, stdout, stderr, refusalPrompt)
			}
			if n := len(o.asked()); n != 1 {
				t.Fatalf("%d connections to the server, want 1", n)
			}
			o.assertKept(t)
		})
	}
}
