package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
	"github.com/3xDevOps/cloudfield/internal/testhome"
)

const userSSHConfig = "ServerAliveInterval 60\n\nHost bastion\n  HostName bastion.example.com\n  User ops\n\nHost *\n  ProxyJump bastion\n"

func TestInstallSSHConfigIncludesItsOwnFileAndLeavesTheRestAlone(t *testing.T) {
	home := testhome.Isolate(t)
	config := filepath.Join(home, ".ssh", "config")
	if err := os.MkdirAll(filepath.Dir(config), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(userSSHConfig), 0o640); err != nil {
		t.Fatal(err)
	}

	first, err := InstallSSHConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !first.Included || first.Config != config {
		t.Fatalf("first install = %+v, want an Include added to %s", first, config)
	}
	hosts, err := os.ReadFile(first.Hosts)
	if err != nil {
		t.Fatal(err)
	}
	proxyHost := "'%h'"
	if runtime.GOOS == "windows" {
		proxyHost = `"%h"`
	}
	for _, want := range []string{
		"\nHost *.cloudfield *.cloudfield\n  HostName %h\n  ProxyCommand ",
		" ssh --stdio " + proxyHost + "\n",
		"\n  UserKnownHostsFile \"" + filepath.ToSlash(filepath.Join(home, ".ssh", "cloudfield_known_hosts")) + "\"\n",
		"\n  HostKeyAlias cloudfield\n",
		"\n  StrictHostKeyChecking yes\n",
	} {
		if !strings.Contains(string(hosts), want) {
			t.Errorf("%s lacks %q:\n%s", first.Hosts, want, hosts)
		}
	}
	written, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	include := "Include \"" + filepath.ToSlash(first.Hosts) + "\"\n"
	// The Include precedes the user's own lines, so their Host * cannot
	// set ProxyCommand first, and every one of those lines survives.
	if at := strings.Index(string(written), include); at < 0 || !strings.HasSuffix(string(written), "\n"+userSSHConfig) ||
		at+len(include) > len(written)-len(userSSHConfig) {
		t.Fatalf("config after install:\n%s", written)
	}
	if runtime.GOOS != "windows" {
		info, serr := os.Stat(config)
		if serr != nil || info.Mode().Perm() != 0o640 {
			t.Fatalf("config mode = %v %v, want the 0640 it had", info.Mode().Perm(), serr)
		}
	}

	second, err := InstallSSHConfig()
	if err != nil {
		t.Fatal(err)
	}
	again, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	if second.Included || string(again) != string(written) {
		t.Fatalf("second install = %+v, changed the config:\n%s", second, again)
	}
}

func TestInstallSSHConfigCreatesAMissingConfig(t *testing.T) {
	home := testhome.Isolate(t)
	result, err := InstallSSHConfig()
	if err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(filepath.Join(home, ".ssh", "config"))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Included || !strings.HasSuffix(string(written), "Include \""+filepath.ToSlash(result.Hosts)+"\"\n") {
		t.Fatalf("created config = %+v:\n%s", result, written)
	}
}

func TestInstallSSHConfigRewritesCloudfieldToTheCloudfieldOnPath(t *testing.T) {
	testhome.Isolate(t)
	dir := pathToThisBinary(t, "")
	proxy := func(name string) string {
		return "\n  ProxyCommand " + shellquote.Quote(filepath.Join(dir, name)) + " ssh --stdio '%h'\n"
	}
	for _, name := range []string{"cloudfield", "cloudfield"} {
		if name == "cloudfield" {
			if err := os.Symlink("cloudfield", filepath.Join(dir, "cloudfield")); err != nil {
				t.Fatal(err)
			}
		}
		result, err := InstallSSHConfig()
		if err != nil {
			t.Fatal(err)
		}
		hosts, err := os.ReadFile(result.Hosts)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(hosts), proxy(name)) {
			t.Fatalf("%s lacks %q:\n%s", result.Hosts, proxy(name), hosts)
		}
	}
}

func TestInstallSSHConfigWritesThroughASymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating a symlink needs a privilege Windows test runners lack")
	}
	home := testhome.Isolate(t)
	dotfiles := filepath.Join(home, "dotfiles", "ssh_config")
	if err := os.MkdirAll(filepath.Dir(dotfiles), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dotfiles, []byte(userSSHConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(home, ".ssh", "config")
	if err := os.Symlink(dotfiles, config); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallSSHConfig(); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(config); err != nil || target != dotfiles {
		t.Fatalf("config link = %q %v, want it still pointing at %s", target, err, dotfiles)
	}
	if written, err := os.ReadFile(dotfiles); err != nil || !strings.Contains(string(written), "Include ") {
		t.Fatalf("linked config = %q %v, want the Include written into it", written, err)
	}
}

// A % in a path is a token to ssh, and no escape for it works in both
// UserKnownHostsFile and Include on every OpenSSH.
func TestInstallSSHConfigRefusesAHomeSSHCannotName(t *testing.T) {
	home := filepath.Join(testhome.Isolate(t), "50% off")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if _, err := InstallSSHConfig(); err == nil || !strings.Contains(err.Error(), "an ssh config cannot name") ||
		!strings.Contains(err.Error(), "50% off") {
		t.Fatalf("install under %s = %v, want the path refused by name", home, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".ssh")); !os.IsNotExist(err) {
		t.Fatalf("a refused install wrote into %s: %v", home, err)
	}
}

func TestRunHostIDAcceptsOnlyARunID(t *testing.T) {
	for host, want := range map[string]string{
		"run-gejd5cbk74":                        "run-gejd5cbk74",
		"run-gejd5cbk74.cloudfield":                 "run-gejd5cbk74",
		"run-gejd5cbk74.cloudfield":             "run-gejd5cbk74",
		"01j9z3k8q0000000000000000a.cloudfield":     "01j9z3k8q0000000000000000a",
		"01j9z3k8q0000000000000000a.cloudfield": "01j9z3k8q0000000000000000a",
	} {
		if id, err := RunHostID(host); err != nil || id != want {
			t.Errorf("RunHostID(%q) = %q %v, want %q", host, id, err, want)
		}
	}
	for _, host := range []string{
		"", ".cloudfield", "$(touch pwned).cloudfield", "`id`.cloudfield", "a;b.cloudfield", "a b.cloudfield", "a'b.cloudfield", `a"b.cloudfield`,
		"a|b.cloudfield", "a&b.cloudfield", "a>b.cloudfield", "a\nb.cloudfield", "*.cloudfield", "../etc.cloudfield", "a/b.cloudfield", "a%h.cloudfield",
		"-oProxyCommand=id.cloudfield", "-run.cloudfield", "run-.cloudfield", "Run-ABC.cloudfield", "run_1.cloudfield", "run.other.cloudfield",
		"run-gejd5cbk74.cloudfield.cloudfield", strings.Repeat("a", 64) + ".cloudfield",
		".cloudfield", "*.cloudfield", "$(touch pwned).cloudfield", "run.other.cloudfield", "run-gejd5cbk74.cloudfield.cloudfield",
		"run-gejd5cbk74.cloudfield.cloudfield", "run-gejd5cbk74.cloudfield.cloudfield", "-oProxyCommand=id.cloudfield",
	} {
		if id, err := RunHostID(host); err == nil {
			t.Errorf("RunHostID(%q) = %q, want it refused", host, id)
		}
	}
}

func newHostKey(t *testing.T) ssh.Signer {
	t.Helper()
	signer, err := ssh.NewSignerFromKey(testhome.Ed25519Key(t))
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func pinLine(name string, key ssh.PublicKey) string {
	return knownhosts.Line([]string{name}, key) + "\n"
}

// releasedTrustRunHostKey is v0.10.0's TrustRunHostKey: it looks for its
// exact cloudfield line and appends one when it finds none.
func releasedTrustRunHostKey(path string, key ssh.PublicKey) error {
	line := []byte(knownhosts.Line([]string{"cloudfield"}, key))
	existing, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if slices.ContainsFunc(bytes.Split(existing, []byte("\n")), func(l []byte) bool { return bytes.Equal(l, line) }) {
		return nil
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func readKnownHosts(t *testing.T, home string) (cloudfield, cloudfield string) {
	t.Helper()
	a, err := os.ReadFile(filepath.Join(home, ".ssh", "cloudfield_known_hosts"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := os.ReadFile(filepath.Join(home, ".ssh", "cloudfield_known_hosts"))
	if err != nil {
		t.Fatal(err)
	}
	return string(a), string(c)
}

// sshKeygenFinds is what ssh-keygen -F name prints from file, empty when it
// finds nothing; ok is false where ssh-keygen is not on PATH.
func sshKeygenFinds(t *testing.T, name, file string) (found string, ok bool) {
	t.Helper()
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		return "", false
	}
	out, err := exec.Command("ssh-keygen", "-F", name, "-f", file).Output()
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		t.Fatalf("ssh-keygen -F %s -f %s: %v", name, file, err)
	}
	return string(out), true
}

// A home v0.10.0 left keeps cloudfield_known_hosts as that release wrote it, one
// cloudfield line per key; the key goes as a cloudfield line into
// cloudfield_known_hosts. A pin without a final newline is completed before
// the next line.
func TestTrustRunHostKeyKeepsTheReleasedPinAndAddsACloudfieldLine(t *testing.T) {
	one, two := newHostKey(t).PublicKey(), newHostKey(t).PublicKey()
	for name, released := range map[string]string{
		"v0.10.0":          pinLine("cloudfield", one),
		"no final newline": strings.TrimSuffix(pinLine("cloudfield", one), "\n"),
	} {
		t.Run(name, func(t *testing.T) {
			home := testhome.Isolate(t)
			path := filepath.Join(home, ".ssh", "cloudfield_known_hosts")
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(released), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := TrustRunHostKey(one, io.Discard); err != nil {
				t.Fatal(err)
			}
			if cloudfield, cloudfield := readKnownHosts(t, home); cloudfield != released || cloudfield != pinLine("cloudfield", one) {
				t.Fatalf("cloudfield_known_hosts:\n%s\ncloudfield_known_hosts:\n%s", cloudfield, cloudfield)
			}
			for _, key := range []ssh.PublicKey{two, one, two} {
				if err := TrustRunHostKey(key, io.Discard); err != nil {
					t.Fatal(err)
				}
			}
			cloudfield, cloudfield := readKnownHosts(t, home)
			if want := pinLine("cloudfield", one) + pinLine("cloudfield", two); cloudfield != want {
				t.Fatalf("cloudfield_known_hosts:\n%s\nwant:\n%s", cloudfield, want)
			}
			if want := pinLine("cloudfield", one) + pinLine("cloudfield", two); cloudfield != want {
				t.Fatalf("cloudfield_known_hosts:\n%s\nwant:\n%s", cloudfield, want)
			}
			for file, name := range map[string]string{"cloudfield_known_hosts": "cloudfield", "cloudfield_known_hosts": "cloudfield"} {
				found, ok := sshKeygenFinds(t, name, filepath.Join(home, ".ssh", file))
				if !ok {
					break
				}
				for _, key := range []ssh.PublicKey{one, two} {
					if !strings.Contains(found, string(ssh.MarshalAuthorizedKey(key))) {
						t.Fatalf("ssh-keygen -F %s -f %s lacks %s:\n%s", name, file, ssh.FingerprintSHA256(key), found)
					}
				}
			}
		})
	}
}

// A CLI downgraded to v0.10.0 finds its exact cloudfield line in a file this
// release created, so it needs no write and a read-only file still works.
func TestTrustRunHostKeyLeavesAPinV0100FindsReadOnly(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a file mode the process cannot write through")
	}
	home := testhome.Isolate(t)
	key := newHostKey(t).PublicKey()
	if err := TrustRunHostKey(key, io.Discard); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".ssh", "cloudfield_known_hosts")
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := releasedTrustRunHostKey(path, key); err != nil {
		t.Fatalf("v0.10.0's TrustRunHostKey = %v, want its pin found", err)
	}
	if found, ok := sshKeygenFinds(t, "cloudfield", path); ok && !strings.Contains(found, string(ssh.MarshalAuthorizedKey(key))) {
		t.Fatalf("ssh-keygen -F cloudfield -f %s lacks the key:\n%s", path, found)
	}
}

// Each name trusts only the keys TrustRunHostKey wrote under it, so a
// different key is refused under both, and a key one file already held under
// its name is not copied to the other.
func TestTrustRunHostKeyGivesNeitherNameAKeyTheOtherRefuses(t *testing.T) {
	home := testhome.Isolate(t)
	earlier, key, stranger := newHostKey(t).PublicKey(), newHostKey(t).PublicKey(), newHostKey(t).PublicKey()
	dir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cloudfield_known_hosts"), []byte(pinLine("cloudfield", earlier)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := TrustRunHostKey(key, io.Discard); err != nil {
		t.Fatal(err)
	}
	remote := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 22}
	check := func(file, name string, key ssh.PublicKey) error {
		t.Helper()
		callback, err := knownhosts.New(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		return callback(name+":22", remote, key)
	}
	for file, name := range map[string]string{"cloudfield_known_hosts": "cloudfield", "cloudfield_known_hosts": "cloudfield"} {
		if err := check(file, name, key); err != nil {
			t.Fatalf("%s under %s refuses the recorded key: %v", file, name, err)
		}
		var mismatch *knownhosts.KeyError
		if err := check(file, name, stranger); !errors.As(err, &mismatch) || len(mismatch.Want) == 0 {
			t.Fatalf("%s under %s on a changed key = %v, want a key mismatch", file, name, err)
		}
	}
	if err := check("cloudfield_known_hosts", "cloudfield", earlier); err == nil {
		t.Fatal("cloudfield_known_hosts trusts the key only cloudfield_known_hosts held")
	}
	var unknown *knownhosts.KeyError
	if err := check("cloudfield_known_hosts", "cloudfield", key); !errors.As(err, &unknown) || len(unknown.Want) != 0 {
		t.Fatalf("cloudfield_known_hosts under cloudfield = %v, want no key known", err)
	}
}

// A connection needs only the cloudfield line in cloudfield_known_hosts, which is
// what the block names; a cloudfield_known_hosts that cannot be written is
// warned about, and a pin that cannot be written is still an error.
func TestTrustRunHostKeyFailsOnlyWithoutThePinTheBlockNames(t *testing.T) {
	key, other := newHostKey(t).PublicKey(), newHostKey(t).PublicKey()
	setup := func(t *testing.T, mode os.FileMode, pinned ssh.PublicKey) string {
		t.Helper()
		dir := filepath.Join(testhome.Isolate(t), ".ssh")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "cloudfield_known_hosts")
		if err := os.WriteFile(path, []byte(pinLine("cloudfield", pinned)), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	readOnly := func(t *testing.T) {
		t.Helper()
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("needs a file mode the process cannot write through")
		}
	}

	t.Run("read-only file holding the pin", func(t *testing.T) {
		readOnly(t)
		dir := setup(t, 0o400, key)
		var warn strings.Builder
		if err := TrustRunHostKey(key, &warn); err != nil || warn.Len() != 0 {
			t.Fatalf("TrustRunHostKey = %v, warning %q; want neither", err, warn.String())
		}
		mirror, err := os.ReadFile(filepath.Join(dir, "cloudfield_known_hosts"))
		if err != nil || string(mirror) != pinLine("cloudfield", key) {
			t.Fatalf("cloudfield_known_hosts = %q %v", mirror, err)
		}
	})
	t.Run("read-only file without the pin", func(t *testing.T) {
		readOnly(t)
		dir := setup(t, 0o400, other)
		if err := TrustRunHostKey(key, io.Discard); err == nil {
			t.Fatal("TrustRunHostKey = nil, want the failed write")
		}
		if _, err := os.Stat(filepath.Join(dir, "cloudfield_known_hosts")); !os.IsNotExist(err) {
			t.Fatalf("cloudfield_known_hosts: %v, want no file", err)
		}
	})
	t.Run("cloudfield_known_hosts cannot be written", func(t *testing.T) {
		dir := setup(t, 0o600, key)
		if err := os.Mkdir(filepath.Join(dir, "cloudfield_known_hosts"), 0o700); err != nil {
			t.Fatal(err)
		}
		var warn strings.Builder
		if err := TrustRunHostKey(key, &warn); err != nil {
			t.Fatalf("TrustRunHostKey = %v, want the connection to go on", err)
		}
		if !strings.Contains(warn.String(), "cloudfield_known_hosts") {
			t.Fatalf("warning = %q, want the failed write named", warn.String())
		}
	})
}

// sshG is what OpenSSH resolves host to under the person's ~/.ssh/config:
// the options a run host depends on, read with ssh -G.
func sshG(t *testing.T, home, host string) map[string]string {
	t.Helper()
	out, err := exec.Command("ssh", "-G", "-F", filepath.Join(home, ".ssh", "config"), host).Output()
	if err != nil {
		t.Fatalf("ssh -G %s: %v", host, err)
	}
	got := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		key, value, _ := strings.Cut(line, " ")
		if key == "proxycommand" || key == "hostkeyalias" || key == "userknownhostsfile" {
			got[key] = value
		}
	}
	return got
}

func needOpenSSH(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the ssh -G check runs on Linux and macOS")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh on PATH")
	}
}

// releasedRunHosts is the block file v0.9.0 and v0.10.0 wrote: their own
// header and Host line, then the same options.
func releasedRunHosts(t *testing.T) string {
	t.Helper()
	options, err := RunSSHOptions()
	if err != nil {
		t.Fatal(err)
	}
	block := "# Written by `cloudfield ssh-config`. Run it again instead of editing this file.\nHost *.cloudfield\n"
	for _, o := range options {
		block += "  " + o.Key + " " + o.Value + "\n"
	}
	return block
}

func TestRunHostsResolveUnderBothSuffixesWithOpenSSH(t *testing.T) {
	needOpenSSH(t)
	resolves := func(t *testing.T, home, host string) {
		t.Helper()
		got := sshG(t, home, host)
		if !strings.Contains(got["proxycommand"], " ssh --stdio '%h'") || got["hostkeyalias"] != "cloudfield" ||
			got["userknownhostsfile"] != filepath.Join(home, ".ssh", "cloudfield_known_hosts") {
			t.Fatalf("ssh -G %s = %v, want this CLI's ProxyCommand, HostKeyAlias cloudfield and cloudfield_known_hosts", host, got)
		}
	}
	unresolved := func(t *testing.T, home, host string) {
		t.Helper()
		if got := sshG(t, home, host); got["proxycommand"] != "" || got["hostkeyalias"] != "" {
			t.Fatalf("ssh -G %s = %v, want no run options", host, got)
		}
	}
	install := func(t *testing.T) (string, string) {
		t.Helper()
		home := testhome.Isolate(t)
		result, err := InstallSSHConfig()
		if err != nil {
			t.Fatal(err)
		}
		return home, result.Hosts
	}

	t.Run("written by ssh-config", func(t *testing.T) {
		home, _ := install(t)
		resolves(t, home, "run-gejd5cbk74.cloudfield")
		resolves(t, home, "run-gejd5cbk74.cloudfield")
	})
	t.Run("written by a release, then a start", func(t *testing.T) {
		home, hosts := install(t)
		if err := os.WriteFile(hosts, []byte(releasedRunHosts(t)), 0o600); err != nil {
			t.Fatal(err)
		}
		resolves(t, home, "run-gejd5cbk74.cloudfield")
		unresolved(t, home, "run-gejd5cbk74.cloudfield")
		if err := AcceptNewRunHosts(); err != nil {
			t.Fatal(err)
		}
		resolves(t, home, "run-gejd5cbk74.cloudfield")
		resolves(t, home, "run-gejd5cbk74.cloudfield")
	})
	t.Run("the person's own block", func(t *testing.T) {
		home, hosts := install(t)
		own := strings.Replace(releasedRunHosts(t), "# Written by `cloudfield ssh-config`.", "# mine", 1)
		if err := os.WriteFile(hosts, []byte(own), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := AcceptNewRunHosts(); err != nil {
			t.Fatal(err)
		}
		resolves(t, home, "run-gejd5cbk74.cloudfield")
		unresolved(t, home, "run-gejd5cbk74.cloudfield")
	})
}

func TestAcceptNewRunHostsRewritesOnlyAnOldBlockSSHConfigWrote(t *testing.T) {
	released := releasedRunHosts(t)
	unreleased := strings.Replace(released, "`cloudfield ssh-config`", "`cloudfield ssh-config`", 1)
	accepted := strings.Replace(unreleased, "Host *.cloudfield\n", "Host *.cloudfield *.cloudfield\n", 1)
	for name, tc := range map[string]struct{ before, after string }{
		"v0.9.0 and v0.10.0":      {released, strings.Replace(released, "Host *.cloudfield\n", "Host *.cloudfield *.cloudfield\n", 1)},
		"v0.10.0 with CRLF":       {strings.ReplaceAll(released, "\n", "\r\n"), strings.ReplaceAll(strings.Replace(released, "Host *.cloudfield\n", "Host *.cloudfield *.cloudfield\n", 1), "\n", "\r\n")},
		"main before this change": {unreleased, accepted},
		"already accepted":        {accepted, accepted},
		"no header":               {released[strings.Index(released, "\n")+1:], released[strings.Index(released, "\n")+1:]},
		"header not first":        {"\n" + released, "\n" + released},
		"another Host line":       {strings.Replace(released, "Host *.cloudfield\n", "Host *.cloudfield *.example\n", 1), strings.Replace(released, "Host *.cloudfield\n", "Host *.cloudfield *.example\n", 1)},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(testhome.Isolate(t), ".ssh", "cloudfield_config")
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.before), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0o640); err != nil {
				t.Fatal(err)
			}
			if err := AcceptNewRunHosts(); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.after {
				t.Fatalf("after a start:\n%s\nwant:\n%s", got, tc.after)
			}
			if runtime.GOOS == "windows" {
				return
			}
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o640 {
				t.Fatalf("mode = %v, want the 0640 it had", info)
			}
		})
	}
}

func TestAcceptNewRunHostsWithoutABlockFileWritesNothing(t *testing.T) {
	home := testhome.Isolate(t)
	if err := AcceptNewRunHosts(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".ssh")); !os.IsNotExist(err) {
		t.Fatalf("a start with no block file wrote into %s: %v", home, err)
	}
}

// serveRunSSHAck is a server that admits anyone and answers the run-ssh
// subsystem with a host key line of its choosing.
func serveRunSSHAck(t *testing.T, host ssh.Signer, ackKey string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(host)
	go func() {
		raw, aerr := listener.Accept()
		if aerr != nil {
			return
		}
		conn, chans, reqs, serr := ssh.NewServerConn(raw, config)
		if serr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		go ssh.DiscardRequests(reqs)
		for nc := range chans {
			ch, requests, cerr := nc.Accept()
			if cerr != nil {
				return
			}
			for req := range requests {
				if req.Type != "subsystem" {
					_ = req.Reply(false, nil)
					continue
				}
				_ = req.Reply(true, nil)
				if _, rerr := protocol.ReadLine(bufio.NewReader(ch)); rerr != nil {
					return
				}
				ack, _ := json.Marshal(protocol.RunSSHResponse{OK: true, HostKey: ackKey})
				_, _ = ch.Write(append(ack, '\n'))
			}
		}
	}()
	return listener.Addr().String()
}

func TestRunSSHAcceptsOnlyTheHostKeyTheLinkVerified(t *testing.T) {
	host, other := newHostKey(t), newHostKey(t)
	line := func(s ssh.Signer) string { return string(ssh.MarshalAuthorizedKey(s.PublicKey())) }
	for name, tc := range map[string]struct {
		ack  string
		want string
	}{
		"the server's own key": {line(host), ""},
		"another key":          {line(other), "not the key this link verified"},
		"no key":               {"not a key", "unreadable host key"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			conn, err := Dial(Config{
				Addr: serveRunSSHAck(t, host, tc.ack), KnownHosts: filepath.Join(dir, "known_hosts"),
			})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			stderr := captureStderr(t)
			stream, key, err := conn.RunSSH("run-gejd5cbk74")
			said := stderr()
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) || said != "" {
					t.Fatalf("RunSSH = %v, stderr %q, want an error naming %q and nothing printed", err, said, tc.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = stream.Close() }()
			if string(key.Marshal()) != string(host.PublicKey().Marshal()) {
				t.Fatalf("RunSSH returned %s, want the server's key", ssh.FingerprintSHA256(key))
			}
			if said != "" {
				t.Fatalf("stderr = %q, want nothing printed", said)
			}
		})
	}
}
