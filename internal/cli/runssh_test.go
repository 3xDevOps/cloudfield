package cli

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/protocol"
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
		"\nHost *.aether *.cloudfield\n  HostName %h\n  ProxyCommand ",
		" ssh --stdio " + proxyHost + "\n",
		"\n  UserKnownHostsFile \"" + filepath.ToSlash(filepath.Join(home, ".ssh", "aether_known_hosts")) + "\"\n",
		"\n  HostKeyAlias aether\n",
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
		"run-gejd5cbk74.aether":                 "run-gejd5cbk74",
		"run-gejd5cbk74.cloudfield":             "run-gejd5cbk74",
		"01j9z3k8q0000000000000000a.aether":     "01j9z3k8q0000000000000000a",
		"01j9z3k8q0000000000000000a.cloudfield": "01j9z3k8q0000000000000000a",
	} {
		if id, err := RunHostID(host); err != nil || id != want {
			t.Errorf("RunHostID(%q) = %q %v, want %q", host, id, err, want)
		}
	}
	for _, host := range []string{
		"", ".aether", "$(touch pwned).aether", "`id`.aether", "a;b.aether", "a b.aether", "a'b.aether", `a"b.aether`,
		"a|b.aether", "a&b.aether", "a>b.aether", "a\nb.aether", "*.aether", "../etc.aether", "a/b.aether", "a%h.aether",
		"-oProxyCommand=id.aether", "-run.aether", "run-.aether", "Run-ABC.aether", "run_1.aether", "run.other.aether",
		"run-gejd5cbk74.aether.aether", strings.Repeat("a", 64) + ".aether",
		".cloudfield", "*.cloudfield", "$(touch pwned).cloudfield", "run.other.cloudfield", "run-gejd5cbk74.cloudfield.aether",
		"run-gejd5cbk74.aether.cloudfield", "run-gejd5cbk74.cloudfield.cloudfield", "-oProxyCommand=id.cloudfield",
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

// The first line is what v0.10.0 and earlier record, here without the final
// newline OpenSSH does not need; every later key goes under both names into
// both files, and OpenSSH finds each under either.
func TestTrustRunHostKeyRecordsEachKeyOnceUnderBothNames(t *testing.T) {
	home := testhome.Isolate(t)
	one, two := newHostKey(t).PublicKey(), newHostKey(t).PublicKey()
	old := filepath.Join(home, ".ssh", "aether_known_hosts")
	if err := os.MkdirAll(filepath.Dir(old), 0o700); err != nil {
		t.Fatal(err)
	}
	released := strings.TrimSuffix("aether "+string(ssh.MarshalAuthorizedKey(one)), "\n")
	if err := os.WriteFile(old, []byte(released), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, key := range []ssh.PublicKey{one, one, two} {
		if err := TrustRunHostKey(key, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	both := "cloudfield,aether " + string(ssh.MarshalAuthorizedKey(one)) + "cloudfield,aether " + string(ssh.MarshalAuthorizedKey(two))
	for file, want := range map[string]string{"aether_known_hosts": released + "\n" + both, "cloudfield_known_hosts": both} {
		path := filepath.Join(home, ".ssh", file)
		known, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(known) != want {
			t.Fatalf("%s:\n%s\nwant:\n%s", file, known, want)
		}
		if _, err = exec.LookPath("ssh-keygen"); err != nil {
			continue
		}
		for _, name := range []string{"aether", "cloudfield"} {
			out, err := exec.Command("ssh-keygen", "-F", name, "-f", path).Output()
			for _, key := range []ssh.PublicKey{one, two} {
				if err != nil || !strings.Contains(string(out), string(ssh.MarshalAuthorizedKey(key))) {
					t.Fatalf("ssh-keygen -F %s -f %s = %v, lacks %s:\n%s", name, file, err, ssh.FingerprintSHA256(key), out)
				}
			}
		}
	}
}

// A connection needs only the key under aether in aether_known_hosts, which
// is what the block names; the other names are warned about when they cannot
// be written, and a missing pin is still an error.
func TestTrustRunHostKeyFailsOnlyWithoutThePinTheBlockNames(t *testing.T) {
	key, other := newHostKey(t).PublicKey(), newHostKey(t).PublicKey()
	setup := func(t *testing.T, mode os.FileMode, pinned ssh.PublicKey) string {
		t.Helper()
		dir := filepath.Join(testhome.Isolate(t), ".ssh")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "aether_known_hosts")
		if err := os.WriteFile(path, []byte("aether "+string(ssh.MarshalAuthorizedKey(pinned))), 0o600); err != nil {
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
		if err := TrustRunHostKey(key, &warn); err != nil {
			t.Fatalf("TrustRunHostKey = %v, want the connection to go on", err)
		}
		if !strings.Contains(warn.String(), filepath.Join(dir, "aether_known_hosts")) {
			t.Fatalf("warning = %q, want the failed write named", warn.String())
		}
		mirror, err := os.ReadFile(filepath.Join(dir, "cloudfield_known_hosts"))
		if err != nil || string(mirror) != "cloudfield,aether "+string(ssh.MarshalAuthorizedKey(key)) {
			t.Fatalf("cloudfield_known_hosts = %q %v", mirror, err)
		}
	})
	t.Run("read-only file without the pin", func(t *testing.T) {
		readOnly(t)
		setup(t, 0o400, other)
		if err := TrustRunHostKey(key, io.Discard); err == nil {
			t.Fatal("TrustRunHostKey = nil, want the failed write")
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
	block := "# Written by `aether ssh-config`. Run it again instead of editing this file.\nHost *.aether\n"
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
		if !strings.Contains(got["proxycommand"], " ssh --stdio '%h'") || got["hostkeyalias"] != "aether" ||
			got["userknownhostsfile"] != filepath.Join(home, ".ssh", "aether_known_hosts") {
			t.Fatalf("ssh -G %s = %v, want this CLI's ProxyCommand, HostKeyAlias aether and aether_known_hosts", host, got)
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
		resolves(t, home, "run-gejd5cbk74.aether")
		resolves(t, home, "run-gejd5cbk74.cloudfield")
	})
	t.Run("written by a release, then a start", func(t *testing.T) {
		home, hosts := install(t)
		if err := os.WriteFile(hosts, []byte(releasedRunHosts(t)), 0o600); err != nil {
			t.Fatal(err)
		}
		resolves(t, home, "run-gejd5cbk74.aether")
		unresolved(t, home, "run-gejd5cbk74.cloudfield")
		if err := AcceptNewRunHosts(); err != nil {
			t.Fatal(err)
		}
		resolves(t, home, "run-gejd5cbk74.aether")
		resolves(t, home, "run-gejd5cbk74.cloudfield")
	})
	t.Run("the person's own block", func(t *testing.T) {
		home, hosts := install(t)
		own := strings.Replace(releasedRunHosts(t), "# Written by `aether ssh-config`.", "# mine", 1)
		if err := os.WriteFile(hosts, []byte(own), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := AcceptNewRunHosts(); err != nil {
			t.Fatal(err)
		}
		resolves(t, home, "run-gejd5cbk74.aether")
		unresolved(t, home, "run-gejd5cbk74.cloudfield")
	})
}

func TestAcceptNewRunHostsRewritesOnlyAnOldBlockSSHConfigWrote(t *testing.T) {
	released := releasedRunHosts(t)
	unreleased := strings.Replace(released, "`aether ssh-config`", "`cloudfield ssh-config`", 1)
	accepted := strings.Replace(unreleased, "Host *.aether\n", "Host *.aether *.cloudfield\n", 1)
	for name, tc := range map[string]struct{ before, after string }{
		"v0.9.0 and v0.10.0":      {released, strings.Replace(released, "Host *.aether\n", "Host *.aether *.cloudfield\n", 1)},
		"v0.10.0 with CRLF":       {strings.ReplaceAll(released, "\n", "\r\n"), strings.ReplaceAll(strings.Replace(released, "Host *.aether\n", "Host *.aether *.cloudfield\n", 1), "\n", "\r\n")},
		"main before this change": {unreleased, accepted},
		"already accepted":        {accepted, accepted},
		"no header":               {released[strings.Index(released, "\n")+1:], released[strings.Index(released, "\n")+1:]},
		"header not first":        {"\n" + released, "\n" + released},
		"another Host line":       {strings.Replace(released, "Host *.aether\n", "Host *.aether *.example\n", 1), strings.Replace(released, "Host *.aether\n", "Host *.aether *.example\n", 1)},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(testhome.Isolate(t), ".ssh", "aether_config")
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
	disableAgent(t)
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
				Addr: serveRunSSHAck(t, host, tc.ack), Key: filepath.Join(dir, "missing-key"), KnownHosts: filepath.Join(dir, "known_hosts"),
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
