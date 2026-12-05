//go:build integration && linux

// Package upgradetest holds the client upgrade test apart from cmd/aether,
// so the suite's root integration job runs it and not the CLI's unit tests.
package upgradetest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
)

// clientUpgradeFromEnv names a Linux client binary from after the start-time
// link of the second name and before the cfd link (v0.11.0-nightly.7 to
// v0.11.0-nightly.38, or built from a commit in that range).
const clientUpgradeFromEnv = "AETHER_CLIENT_UPGRADE_FROM"

// clientUpgradeBackToEnv names the published signed release that
// `update --version` takes the client back to.
const clientUpgradeBackToEnv = "AETHER_CLIENT_UPGRADE_BACK_TO"

// TestIntegrationClientUpgradeToCfd takes an installed client from before
// cfd to this build and back, in a scratch directory: the old client makes
// cloudfield and no cfd, this build's first run adds cfd, and a signed
// release comes back through `update --version` with all three names on
// it. A read-only directory gets no cfd and one hint.
func TestIntegrationClientUpgradeToCfd(t *testing.T) {
	oldSrc := os.Getenv(clientUpgradeFromEnv)
	if oldSrc == "" {
		t.Skipf("set %s to the path of a client binary from before cfd; docs/testing.md says how to get one", clientUpgradeFromEnv)
	}
	root := t.TempDir()
	bin, home := filepath.Join(root, "bin"), filepath.Join(root, "home")
	for _, dir := range []string{bin, home} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + home, "XDG_CONFIG_HOME=" + home, "AETHER_NO_UPDATE_CHECK=1"}
	installed := filepath.Join(bin, "aether")

	newBin := filepath.Join(root, "build-aether")
	build := exec.Command("go", "build", "-o", newBin, "-ldflags",
		"-X github.com/3xDevOps/cloudfield/internal/version.Version=v99.0.0-cfd-upgrade-test", "..")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/aether: %v\n%s", err, out)
	}

	putFile(t, oldSrc, installed)
	oldVersion := versionOf(t, env, installed)
	newVersion := versionOf(t, env, newBin)
	if oldVersion == newVersion {
		t.Fatalf("%s is this build's version, %s", oldSrc, newVersion)
	}
	if got, err := os.Readlink(filepath.Join(bin, "cloudfield")); err != nil || got != "aether" {
		t.Fatalf("the old client made cloudfield -> %q, %v; want aether", got, err)
	}
	if _, err := os.Lstat(filepath.Join(bin, "cfd")); err == nil {
		t.Fatalf("the old client %s made cfd; it predates the name", oldVersion)
	}

	putFile(t, newBin, installed)
	runBinary(t, time.Minute, env, installed, "version")
	assertOneFile(t, bin, newVersion, env)

	t.Run("read-only directory", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root writes into a read-only directory")
		}
		ro := filepath.Join(root, "ro")
		roCli := filepath.Join(ro, "aether")
		if err := os.Mkdir(ro, 0o755); err != nil {
			t.Fatal(err)
		}
		putFile(t, oldSrc, roCli)
		if err := os.Chmod(ro, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(ro, 0o755) })
		if shown := onTerminal(t, env, roCli, "version"); strings.Count(shown, "warning:") != 1 {
			t.Fatalf("the old client in a read-only directory showed:\n%s\nwant its one warning for cloudfield", shown)
		}
		if err := os.Chmod(ro, 0o755); err != nil {
			t.Fatal(err)
		}
		putFile(t, newBin, roCli)
		if err := os.Chmod(ro, 0o555); err != nil {
			t.Fatal(err)
		}
		first := onTerminal(t, env, roCli, "version")
		if n := strings.Count(first, "warning:"); n != 1 || !strings.Contains(first, "ln -s aether "+shellquote.Quote(filepath.Join(ro, "cfd"))) {
			t.Fatalf("first run of this build in a read-only directory showed:\n%s\nwant one warning with the ln -s command for cfd", first)
		}
		if second := onTerminal(t, env, roCli, "version"); strings.Contains(second, "warning:") {
			t.Fatalf("second run showed the hint again:\n%s", second)
		}
		if _, err := os.Lstat(filepath.Join(ro, "cfd")); err == nil {
			t.Fatal("cfd exists in a directory this user cannot write")
		}
	})

	t.Run("update back to a release", func(t *testing.T) {
		back := os.Getenv(clientUpgradeBackToEnv)
		if back == "" {
			t.Skipf("set %s to a published signed release from before cfd, such as v0.11.0-nightly.7", clientUpgradeBackToEnv)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, err := selfupdate.FetchManifestFrom(ctx, "https://github.com/"+selfupdate.Repo, back)
		if errors.Is(err, selfupdate.ErrUnsigned) {
			t.Skipf("%s=%s is not a published signed release, as after the nightly prune deletes it: %v", clientUpgradeBackToEnv, back, err)
		}
		if err != nil {
			t.Fatal(err)
		}
		out := runBinary(t, 10*time.Minute, env, installed, "update", "--version", back, "--no-app")
		if !strings.Contains(out.stdout, "updated "+installed) {
			t.Fatalf("update --version %s printed:\n%s%s", back, out.stdout, out.stderr)
		}
		assertOneFile(t, bin, back, env)
	})
}

type binaryRun struct{ stdout, stderr string }

func runBinary(t *testing.T, limit time.Duration, env []string, path string, args ...string) binaryRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	var stdout, stderr bytes.Buffer
	cmd.Env, cmd.Stdout, cmd.Stderr = env, &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s %s: %v\n%s%s", path, strings.Join(args, " "), err, stdout.String(), stderr.String())
	}
	return binaryRun{stdout.String(), stderr.String()}
}

// versionOf is the second word of `version`, which every name prints
// after its own name.
func versionOf(t *testing.T, env []string, path string) string {
	t.Helper()
	out := runBinary(t, time.Minute, env, path, "version")
	f := strings.Fields(out.stdout)
	if len(f) < 2 {
		t.Fatalf("%s version printed %q", path, out.stdout)
	}
	return f[1]
}

// putFile makes dst a copy of src by renaming a new file onto it, as the
// updater replaces a binary, so a link to dst follows.
func putFile(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	tmp := dst + ".new"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.Copy(f, in); err == nil {
		err = f.Close()
	}
	if err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// assertOneFile checks that cloudfield and cfd are relative links to the
// one file aether, before any name runs and can make a link, and then that
// each name prints version.
func assertOneFile(t *testing.T, dir, version string, env []string) {
	t.Helper()
	names := []string{"aether", "cloudfield", "cfd"}
	real, err := os.Stat(filepath.Join(dir, "aether"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names[1:] {
		path := filepath.Join(dir, name)
		if to, err := os.Readlink(path); err != nil || to != "aether" {
			t.Fatalf("%s -> %q, %v; want aether", name, to, err)
		}
		if got, err := os.Stat(path); err != nil || !os.SameFile(real, got) {
			t.Fatalf("%s is not the file aether is: %v", name, err)
		}
	}
	for _, name := range names {
		if got := versionOf(t, env, filepath.Join(dir, name)); got != version {
			t.Fatalf("%s prints %s, want %s", name, got, version)
		}
	}
}

// onTerminal runs path with its stderr on a pseudo-terminal, which is
// the only start that may print the read-only directory hint, and returns
// what the terminal showed.
func onTerminal(t *testing.T, env []string, path string, args ...string) string {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal here: %v", err)
	}
	defer func() { _ = master.Close() }()
	if err = unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(path, args...)
	cmd.Env, cmd.Stderr = env, slave
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = slave.Close()
	var shown bytes.Buffer
	read := make(chan struct{})
	go func() {
		defer close(read)
		_, _ = io.Copy(&shown, master)
	}()
	if err = cmd.Wait(); err != nil {
		t.Fatalf("%s %s: %v", path, strings.Join(args, " "), err)
	}
	<-read
	return shown.String()
}
