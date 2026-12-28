package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
		"\nHost *.cloudfield\n  HostName %h\n  ProxyCommand ",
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

func TestInstallSSHConfigUsesTheCloudfieldOnPath(t *testing.T) {
	testhome.Isolate(t)
	dir := pathToThisBinary(t)
	proxy := "\n  ProxyCommand " + shellquote.Quote(filepath.Join(dir, "cloudfield")) + " ssh --stdio '%h'\n"
	result, err := InstallSSHConfig()
	if err != nil {
		t.Fatal(err)
	}
	hosts, err := os.ReadFile(result.Hosts)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(hosts), proxy) {
		t.Fatalf("%s lacks %q:\n%s", result.Hosts, proxy, hosts)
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
		"run-gejd5cbk74.cloudfield":             "run-gejd5cbk74",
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
		"run.example",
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

func TestTrustRunHostKeyRecordsOnlyVerifiedKeys(t *testing.T) {
	home := testhome.Isolate(t)
	path := filepath.Join(home, ".ssh", "cloudfield_known_hosts")
	one, two := newHostKey(t).PublicKey(), newHostKey(t).PublicKey()
	if err := TrustRunHostKey(one); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.TrimSuffix(pinLine("cloudfield", one), "\n")), 0600); err != nil {
		t.Fatal(err)
	}
	for _, key := range []ssh.PublicKey{one, two, two} {
		if err := TrustRunHostKey(key); err != nil {
			t.Fatal(err)
		}
	}
	want := pinLine("cloudfield", one) + pinLine("cloudfield", two)
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Fatalf("pins = %q, %v, want %q", got, err, want)
	}
	if got, ok := sshKeygenFinds(t, "cloudfield", path); ok && (!strings.Contains(got, pinLine("cloudfield", one)) || !strings.Contains(got, pinLine("cloudfield", two))) {
		t.Fatalf("ssh-keygen found %q", got)
	}
	check, err := knownhosts.New(path)
	if err != nil {
		t.Fatal(err)
	}
	remote := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 22}
	for _, key := range []ssh.PublicKey{one, two} {
		if err := check("cloudfield:22", remote, key); err != nil {
			t.Fatal(err)
		}
	}
	var mismatch *knownhosts.KeyError
	if err := check("cloudfield:22", remote, newHostKey(t).PublicKey()); !errors.As(err, &mismatch) || len(mismatch.Want) == 0 {
		t.Fatalf("unexpected key = %v, want mismatch", err)
	}
}

func TestTrustRunHostKeyReportsPinFailure(t *testing.T) {
	home := testhome.Isolate(t)
	path := filepath.Join(home, ".ssh", "cloudfield_known_hosts")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := TrustRunHostKey(newHostKey(t).PublicKey()); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("pin failure = %v", err)
	}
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

func TestRunHostsResolveOnlyUnderCloudfieldWithOpenSSH(t *testing.T) {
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
	home := testhome.Isolate(t)
	if _, err := InstallSSHConfig(); err != nil {
		t.Fatal(err)
	}
	resolves(t, home, "run-gejd5cbk74.cloudfield")
	unresolved(t, home, "run-gejd5cbk74.example")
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
