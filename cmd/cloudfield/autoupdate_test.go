//go:build unix

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/cli"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate/releasetest"
	"github.com/cloudfield-ai/cloudfield/internal/version"
)

// With cliVersionEnv set this test binary is the CLI at that version, which
// updates from the release host in cliReleasesEnv.
const (
	cliVersionEnv  = "CFD_TEST_VERSION"
	cliReleasesEnv = "CFD_TEST_RELEASES"
	// cliNextEnv is the version of this binary once downloaded.
	cliNextEnv     = "CFD_TEST_NEXT_VERSION"
	cliOtherKeyEnv = "CFD_TEST_OTHER_KEY"
	cliOwnTopEnv   = "CFD_TEST_OWN_TOP"
)

func TestMain(m *testing.M) {
	if os.Getenv(cliVersionEnv) == "" {
		os.Exit(m.Run())
	}
	version.Version, releaseBase = os.Getenv(cliVersionEnv), os.Getenv(cliReleasesEnv)
	self, _ := os.Executable()
	if next := os.Getenv(cliNextEnv); next != "" && (os.Getenv(rerunEnv) != "" || strings.Contains(filepath.Base(self), ".update-")) {
		version.Version = next
	}
	key := releasetest.PublicKey()
	if os.Getenv(cliOtherKeyEnv) != "" {
		key = releasetest.NightlyKey.Public().(ed25519.PublicKey)
	}
	selfupdate.TrustKeysForTest(key)
	selfupdate.SoleOwnerTopForTest(os.Getenv(cliOwnTopEnv))
	main()
	os.Exit(0)
}

const releasedAsset = "#!/bin/sh\nif [ \"$1\" = version ]; then echo 'cloudfield v1.1.0 (test)'; exit; fi\necho \"reran $*\"\n"

var (
	refusal       = protocol.UpgradeRequired("v1.0.0", "v1.1.0", "v1.1.0", "cloudfield update")
	refusalPrompt = "cloudfield: " + refusal.Error() + "\n"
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

func assetFor() string { return "cloudfield-" + runtime.GOOS + "-" + runtime.GOARCH }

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
		protocol.SubsystemEvents:     {err: refusal},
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
	}
	o.rel = releasetest.Serve(t, "v1.1.0", map[string][]byte{assetFor(): []byte(asset)})
	o.rel.SetBuild("v1.1.0", selfupdate.ChannelStable, 20, 0)
	t.Setenv(cliVersionEnv, "v1.0.0")
	t.Setenv(cliReleasesEnv, o.rel.URL)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(os.Getenv("HOME"), "cache"))
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(cliOwnTopEnv, top)
	dir := filepath.Join(top, "bin")
	if err = errors.Join(os.Chmod(top, 0o700), os.Mkdir(dir, 0o700)); err != nil {
		t.Fatal(err)
	}
	o.bin = filepath.Join(dir, "cloudfield")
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
	return o.runWith(t, nil, stdin, args...)
}

func (o *outdated) runWith(t *testing.T, env []string, stdin string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(o.bin, args...)
	var out, errOut bytes.Buffer
	cmd.Env, cmd.Stdout, cmd.Stderr = append(os.Environ(), env...), &out, &errOut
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
	if staged, _ := filepath.Glob(filepath.Join(filepath.Dir(o.bin), ".cloudfield.update-*")); len(staged) != 0 {
		t.Fatalf("staged files left: %v", staged)
	}
}

func TestAutoUpdateRunsTheCommandAgain(t *testing.T) {
	for _, args := range [][]string{{"workspace", "list"}, {"status", "--json"}, {"sync", "--live", t.TempDir(), "run-1"}} {
		o := newOutdated(t, releasedAsset)
		t.Setenv(rerunEnv, "1")
		stdout, stderr, code := o.run(t, "", args...)
		if code != 0 || stdout != "reran "+strings.Join(args, " ")+"\n" || stderr != "cloudfield: updated v1.0.0 to v1.1.0\n" {
			t.Fatalf("%v = %d, stdout %q, stderr %q", args, code, stdout, stderr)
		}
		if got, err := os.ReadFile(o.bin); err != nil || string(got) != releasedAsset {
			t.Fatalf("installed file = %q, %v", got, err)
		}
		// Under a sudo that keeps HOME it would be root's.
		if _, err := os.Stat(os.Getenv("XDG_CACHE_HOME")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the update wrote to the user's cache (%v)", err)
		}
	}
}

// The release here is a real client, so its own start is what drops the
// previous build.
func TestAutoUpdateStopsWhenTheNewClientIsRefused(t *testing.T) {
	client, err := os.ReadFile(testBinary(t))
	if err != nil {
		t.Fatal(err)
	}
	o := newOutdated(t, string(client))
	t.Setenv(cliNextEnv, "v1.1.0")
	_, stderr, code := o.run(t, "", "workspace", "list")
	if code != 1 || stderr != "cloudfield: updated v1.0.0 to v1.1.0\n"+refusalPrompt {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(o.bin), ".cloudfield.update-*")); len(left) != 0 {
		t.Fatalf("left beside the new client: %v", left)
	}
}

func TestAutoUpdatePutsTheOldClientBackWhenTheNewOneDoesNotStart(t *testing.T) {
	o := newOutdated(t, "#!/bin/sh\nchmod a-x \"$0\"\necho cloudfield v1.1.0\n")
	_, stderr, code := o.run(t, "", "workspace", "list")
	reason, ok := strings.CutSuffix(stderr, refusalPrompt)
	if code != 1 || !ok || !strings.Contains(reason, "\ncloudfield: automatic update failed: start "+o.bin+": ") || !strings.HasSuffix(reason, "; v1.0.0 was put back\n") {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	o.assertKept(t)
	if stdout, stderr, code := o.run(t, "", "version"); code != 0 || !strings.HasPrefix(stdout, "cloudfield v1.0.0 ") {
		t.Fatalf("version = %d, %q, %q", code, stdout, stderr)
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
		"release of another channel": {releasedAsset, func(_ *testing.T, o *outdated) {
			o.info.answer(protocol.ServerInfoResult{ServerVersion: "v1.1.0-nightly.3"})
			o.rel.SetBuild("v1.1.0-nightly.3", selfupdate.ChannelNightly, 20, 0)
		}, "v1.1.0-nightly.3 is a nightly release, which an install on stable does not take"},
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
		}, "lets its group write"},
		"directory above others can write": {releasedAsset, func(t *testing.T, o *outdated) {
			if err := os.Chmod(filepath.Dir(filepath.Dir(o.bin)), 0o777|os.ModeSticky); err != nil {
				t.Fatal(err)
			}
		}, "lets its group and others write"},
		"does not start": {"#!/bin/sh\nexit 3\n", nil, "does not start: exit status 3"},
		"other version":  {"#!/bin/sh\necho cloudfield v1.0.9\n", nil, "reports version v1.0.9, not v1.1.0"},
	} {
		t.Run(name, func(t *testing.T) {
			o := newOutdated(t, tc.asset)
			if tc.setup != nil {
				tc.setup(t, o)
			}
			_, stderr, code := o.run(t, "", "workspace", "list")
			reason, ok := strings.CutSuffix(stderr, refusalPrompt)
			if code != 1 || !ok || !strings.HasPrefix(reason, "cloudfield: automatic update failed: ") || !strings.Contains(reason, tc.want) {
				t.Fatalf("exit %d, stderr %q, want a reason with %q, then the refusal", code, stderr, tc.want)
			}
			o.assertKept(t)
		})
	}
}

func TestAutoUpdateDownloadsOnceForTwoCommands(t *testing.T) {
	o := newOutdated(t, releasedAsset)
	unlock, err := selfupdate.Lock(o.resolved(t), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		stdout, stderr string
		code           int
	}
	results := make(chan result, 2)
	for _, cache := range []string{t.TempDir(), t.TempDir()} {
		go func() {
			stdout, stderr, code := o.runWith(t, []string{"XDG_CACHE_HOME=" + cache}, "", "workspace", "list")
			results <- result{stdout, stderr, code}
		}()
	}
	o.awaitCalls(t, 4)
	unlock()
	for range 2 {
		if got := <-results; got != (result{"reran workspace list\n", "cloudfield: updated v1.0.0 to v1.1.0\n", 0}) {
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

// resolved is the installed path as the CLI sees it.
func (o *outdated) resolved(t *testing.T) string {
	t.Helper()
	self, err := filepath.EvalSymlinks(o.bin)
	if err != nil {
		t.Fatal(err)
	}
	return self
}

// awaitCalls waits for n control connections: each command makes one that is
// refused and one that asks for the server's release.
func (o *outdated) awaitCalls(t *testing.T, n int) {
	t.Helper()
	for start := time.Now(); len(o.asked()) < n; time.Sleep(10 * time.Millisecond) {
		if time.Since(start) > time.Minute {
			t.Fatalf("%d of %d connections reached the server", len(o.asked()), n)
		}
	}
}

func TestAutoUpdateKeepsANewerClientInstalledMeanwhile(t *testing.T) {
	o := newOutdated(t, releasedAsset)
	o.rel.SetBuild("v1.2.0", selfupdate.ChannelStable, 30, 0)
	unlock, err := selfupdate.Lock(o.resolved(t), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() {
		stdout, stderr, _ := o.run(t, "", "workspace", "list")
		done <- stdout + stderr
	}()
	o.awaitCalls(t, 2)
	newer := strings.ReplaceAll(releasedAsset, "v1.1.0", "v1.2.0")
	tmp := o.bin + ".new"
	if err := errors.Join(os.WriteFile(tmp, []byte(newer), 0o755), os.Rename(tmp, o.bin)); err != nil {
		t.Fatal(err)
	}
	unlock()
	if got := <-done; got != "reran workspace list\ncloudfield: updated v1.0.0 to v1.2.0\n" {
		t.Fatalf("command = %q", got)
	}
	if got, err := os.ReadFile(o.bin); err != nil || string(got) != newer {
		t.Fatalf("installed file = %q, %v", got, err)
	}
}

func TestUpdateByHandHoldsTheUpdateLock(t *testing.T) {
	self := filepath.Join(t.TempDir(), "cloudfield")
	stale, old := filepath.Join(filepath.Dir(self), ".cloudfield.update-123"), selfUpdate
	at := time.Now().Add(-2 * time.Hour)
	if err := errors.Join(os.WriteFile(stale, nil, 0o600), os.Chtimes(stale, at, at)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { selfUpdate = old })
	selfUpdate = func(context.Context, string, string) ([]string, error) {
		if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the stale staged file was kept (%v)", err)
		}
		if _, err := selfupdate.Lock(self, 10*time.Millisecond); !errors.Is(err, selfupdate.ErrLocked) {
			t.Errorf("lock during the update = %v, want it held", err)
		}
		return nil, nil
	}
	if _, err := updateLocked(t.Context(), "", "v1.2.0", self); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateByHandGoesOnWithoutALockFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens any file")
	}
	self := filepath.Join(t.TempDir(), "cloudfield")
	if err := os.WriteFile(filepath.Join(filepath.Dir(self), ".cloudfield.update.lock"), nil, 0); err != nil {
		t.Fatal(err)
	}
	old := selfUpdate
	t.Cleanup(func() { selfUpdate = old })
	ran := false
	selfUpdate = func(context.Context, string, string) ([]string, error) {
		ran = true
		return nil, nil
	}
	if _, err := updateLocked(t.Context(), "", "v1.2.0", self); err != nil || !ran {
		t.Fatalf("update = %v, ran %v; want it to go on", err, ran)
	}
}

func TestUpdateAutoRejectsAnEmptyValue(t *testing.T) {
	o := newOutdated(t, releasedAsset)
	stdout, stderr, code := o.run(t, "", "update", "--auto", "")
	if code != 1 || stdout != "" || !strings.Contains(stderr, "--auto must be on or off") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	o.assertKept(t)
}

func TestSyncRefusalKeepsItsWords(t *testing.T) {
	o := newOutdated(t, releasedAsset)
	t.Setenv(cli.NoAutoUpdateEnv, "1")
	_, stderr, code := o.run(t, "", "sync", "--live", t.TempDir(), "run-1")
	if code != 1 || stderr != "cloudfield: cli: subscribe: "+refusal.Message+"\n" {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
}

func TestAConfirmationCountsAsReadInput(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = r
	stdinRead.Store(false)
	t.Cleanup(func() {
		os.Stdin = old
		_ = r.Close()
		stdinRead.Store(false)
	})
	if _, err = w.WriteString("yes\n"); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	if ok, err := confirmAutoUpdateAvailable(stdin, io.Discard); err != nil || !ok || !stdinRead.Load() {
		t.Fatalf("confirmed %v (%v), read %v; want both", ok, err, stdinRead.Load())
	}
}

func TestAutoUpdateLeavesAPipeReadByPathToThePerson(t *testing.T) {
	o := newOutdated(t, releasedAsset)
	stdout, stderr, code := o.run(t, "A=B\n", "workspace", "env", "import", "/dev/stdin")
	if code != 1 || stdout != "" || stderr != "cloudfield: updated to v1.1.0; run the command again\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

// A command that reads os.Stdin itself would be run again with its input
// gone. The files here hand it to a child or read it only once the server
// has answered.
func TestCommandsReadStdinThroughTheSharedReader(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || slices.Contains([]string{"stdin.go", "attach.go", "ssh.go", "edgessh.go", "autoupdate.go"}, name) {
			continue
		}
		body, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.ReplaceAll(string(body), "os.Stdin.Fd()", ""), "os.Stdin") || strings.Contains(string(body), "term.ReadPassword") {
			t.Errorf("%s reads os.Stdin itself; use stdin or readHidden", name)
		}
	}
}

// By version alone beta.2 sorts below nightly.9; their builds decide.
func TestInstalledBehindOrdersByBuild(t *testing.T) {
	rel := releasetest.Serve(t, "v1.1.0", map[string][]byte{assetFor(): []byte(releasedAsset)})
	rel.SetBuild("v1.1.0-nightly.9", selfupdate.ChannelNightly, 420, 0)
	rel.SetBuild("v1.1.0-beta.2", selfupdate.ChannelBeta, 430, 0)
	for _, tc := range []struct {
		installed, target string
		behind            bool
	}{
		{"v1.1.0-beta.2", "v1.1.0-nightly.9", false},
		{"v1.1.0-nightly.9", "v1.1.0-beta.2", true},
		{"v1.1.0-beta.2", "v1.1.0-beta.2", false},
	} {
		self := filepath.Join(t.TempDir(), "cloudfield")
		if err := os.WriteFile(self, []byte("#!/bin/sh\necho cloudfield "+tc.installed+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		installed, behind, err := selfupdate.InstalledBehind(t.Context(), rel.URL, self, tc.target)
		if err != nil || installed != tc.installed || behind != tc.behind {
			t.Errorf("%s against %s = %q, %v, %v; want behind %v", tc.installed, tc.target, installed, behind, err, tc.behind)
		}
	}
}

func TestAutoUpdateRemovesStaleStagedFiles(t *testing.T) {
	o := newOutdated(t, releasedAsset)
	dir, old := filepath.Dir(o.bin), time.Now().Add(-2*time.Hour)
	stale, fresh, other := filepath.Join(dir, ".cloudfield.update-123"), filepath.Join(dir, ".cloudfield.update-456"), filepath.Join(dir, ".cloudfield.update-notes")
	for path, at := range map[string]time.Time{stale: old, fresh: time.Now(), other: old} {
		if err := errors.Join(os.WriteFile(path, nil, 0o600), os.Chtimes(path, at, at)); err != nil {
			t.Fatal(err)
		}
	}
	if _, stderr, code := o.run(t, "", "workspace", "list"); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the stale staged file was kept (%v)", err)
	}
	for _, path := range []string{fresh, other} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s was removed: %v", path, err)
		}
	}
}

func TestAutoUpdateLeavesReadInputToThePerson(t *testing.T) {
	o := newOutdated(t, releasedAsset)
	stdout, stderr, code := o.run(t, "a task\n", "session", "--agent", "claude", "-")
	if code != 1 || stdout != "" || stderr != "cloudfield: updated to v1.1.0; run the command again\n" {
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
		"variable":       func(t *testing.T, _ *outdated) { t.Setenv(cli.NoAutoUpdateEnv, "1") },
		"release checks": func(t *testing.T, _ *outdated) { t.Setenv(selfupdate.OptOutEnv, "1") },
		"packaged":       func(t *testing.T, _ *outdated) { t.Setenv(selfupdate.PackagedEnv, "Android app") },
		"source build":   func(t *testing.T, _ *outdated) { t.Setenv(cliVersionEnv, "v1.0.0-3-gabc1234") },
		"server host": func(t *testing.T, o *outdated) {
			if err := os.WriteFile(filepath.Join(filepath.Dir(o.bin), "cloudfield-server"), nil, 0o755); err != nil {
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

func TestUpgradeRefusalNamesLocalCommand(t *testing.T) {
	o := newOutdated(t, releasedAsset)
	t.Setenv(cli.NoAutoUpdateEnv, "1")
	dir := filepath.Dir(o.bin)
	if err := selfupdate.Link(dir); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	o.bin = filepath.Join(dir, "cfd")
	_, stderr, code := o.run(t, "", "workspace", "list")
	if code != 1 || !strings.Contains(stderr, "run `cfd update`") {
		t.Fatalf("exit %d, stderr %q, want a refusal naming cfd update", code, stderr)
	}
}
