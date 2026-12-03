package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
)

// RunHostSuffix turns a run id into the host name ssh reaches it by:
// run-0123456789.aether. A run id is already a valid lowercase host label,
// so the name survives editors' host pickers and deep links unchanged.
const RunHostSuffix = ".aether"

// newRunHostSuffix is the name RunHostSuffix becomes. Hosts under both
// resolve, so a laptop knows the new name before any server shows it.
const newRunHostSuffix = ".cloudfield"

// runHostPatterns is the Host line of the block ssh-config writes.
const runHostPatterns = "Host *" + RunHostSuffix + " *" + newRunHostSuffix

// runHostLabel is a run id as a host name carries it: one lowercase DNS
// label. Every id the server generates is one, and a label holds nothing a
// shell, ssh or an editor link reads as syntax.
var runHostLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

// RunHostID returns the run id that host names: a run id, or a run's host
// name in full.
func RunHostID(host string) (string, error) {
	id, found := strings.CutSuffix(host, RunHostSuffix)
	if !found {
		id = strings.TrimSuffix(host, newRunHostSuffix)
	}
	if !runHostLabel.MatchString(id) {
		return "", fmt.Errorf("%q does not name a session: a session id holds only lowercase letters, digits and hyphens", host)
	}
	return id, nil
}

// runHostKeyAlias is the one known_hosts name every run host checks its key
// under. Runs share the server's host key, so there is one entry per server
// and never a prompt per run.
const runHostKeyAlias = "aether"

// The files Cloudfield keeps in ~/.ssh, beside the user's own config.
// newRunKnownHostsFile and the alias cloudfield are what a later ssh-config
// names; the key is recorded under both names in both files, so a block
// written by either release checks it.
const (
	runHostsFile         = "aether_config"
	runKnownHostsFile    = "aether_known_hosts"
	newRunKnownHostsFile = "cloudfield_known_hosts"
)

var runHostKeyNames = []string{"cloudfield", runHostKeyAlias}

var errSubsystemRefused = errors.New("request refused")

// RunSSH opens the SSH transport into a run's container. The stream carries
// the SSH protocol to a server that presents hostKey, which is the key this
// connection verified and nothing else. A refusal is the server's own reason.
func (c *Conn) RunSSH(runID string) (io.ReadWriteCloser, ssh.PublicKey, error) {
	var ack protocol.RunSSHResponse
	out, err := c.openStream(protocol.SubsystemRunSSH, nil, protocol.RunSSHRequest{RunID: runID}, "ssh", &ack)
	if errors.Is(err, errSubsystemRefused) {
		return nil, nil, errors.New("the server does not support ssh into a session; update aether-server")
	}
	if err != nil {
		return nil, nil, err
	}
	if !ack.OK {
		_ = out.Close()
		if ack.Code == protocol.CodeUpgradeRequired {
			return nil, nil, &protocol.Error{Code: ack.Code, Message: ack.Error, Data: ack.Data}
		}
		return nil, nil, errors.New(ack.Error)
	}
	hostKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(ack.HostKey))
	if err != nil {
		_ = out.Close()
		return nil, nil, fmt.Errorf("cli: the server sent an unreadable host key: %w", err)
	}
	if !c.verified(hostKey) {
		_ = out.Close()
		return nil, nil, fmt.Errorf("cli: the server named %s as the session's host key, which is not the key this link verified", ssh.FingerprintSHA256(hostKey))
	}
	return out, hostKey, nil
}

// verified reports whether key is the host key this connection checked in
// its own handshake. A link with a server id pins the key that derives it.
func (c *Conn) verified(key ssh.PublicKey) bool {
	if c.cfg.ServerID != "" {
		return edgeproto.HostKeyMatches(key, c.cfg.ServerID)
	}
	return c.hostKey != nil && bytes.Equal(key.Marshal(), c.hostKey.Marshal())
}

type SSHOption struct{ Key, Value string }

// RunSSHOptions are the ssh options under which a <run>.aether host reaches
// its run: this binary carries the connection, and the host key is checked
// against the file TrustRunHostKey maintains.
func RunSSHOptions() ([]SSHOption, error) {
	exe, err := selfPath()
	if err != nil {
		return nil, err
	}
	dir, err := sshDir()
	if err != nil {
		return nil, err
	}
	knownHosts, err := sshConfigPath(filepath.Join(dir, runKnownHostsFile))
	if err != nil {
		return nil, err
	}
	// ssh hands the ProxyCommand to a shell with %h already substituted,
	// and before OpenSSH 9.6 it substituted any host name (CVE-2023-51385).
	// Quoted, only a quote character in the name is still syntax there.
	command, host := shellquote.Quote(exe), "'%h'"
	if runtime.GOOS == "windows" {
		command, host = `"`+exe+`"`, `"%h"`
	}
	return []SSHOption{
		// %h is the host name ssh was given until a HostName replaces it.
		// These options are read first, so this HostName keeps a Host * of
		// the user's own from renaming the run. ProxyCommand's %n would
		// too, but only from OpenSSH 8.1 on.
		{"HostName", "%h"},
		// %% is a literal percent sign to ssh.
		{"ProxyCommand", strings.ReplaceAll(command, "%", "%%") + " ssh --stdio " + host},
		{"UserKnownHostsFile", knownHosts},
		{"HostKeyAlias", runHostKeyAlias},
		{"StrictHostKeyChecking", "yes"},
	}, nil
}

func sshDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cli: locate ~/.ssh: %w", err)
	}
	return filepath.Join(home, ".ssh"), nil
}

// sshConfigPath writes a path as one ssh_config argument. ssh on Windows
// takes forward slashes, which need no escaping inside the quotes. A path
// holding a character ssh expands or globs is refused: how to escape one
// differs between OpenSSH versions and between Include and other keywords.
func sshConfigPath(path string) (string, error) {
	path = filepath.ToSlash(path)
	if strings.ContainsAny(path, "\"%*?[\\\r\n") || strings.Contains(path, "${") {
		return "", fmt.Errorf("cli: an ssh config cannot name %q: ssh reads \" %% ${ * ? [ and \\ in a path as syntax", path)
	}
	return `"` + path + `"`, nil
}

type SSHConfigResult struct {
	// Hosts is the file holding the Host block; Config is the user's own
	// ssh config, which includes it.
	Hosts, Config string
	// Included reports that this call added the Include line.
	Included bool
}

// InstallSSHConfig writes the Host block for runs to a file of its own and
// makes the user's ssh config include it. The Include goes first because ssh
// keeps the first value it reads for an option, and an include does not end
// or extend the block around it. Nothing else in the user's file changes.
func InstallSSHConfig() (SSHConfigResult, error) {
	options, err := RunSSHOptions()
	if err != nil {
		return SSHConfigResult{}, err
	}
	dir, err := sshDir()
	if err != nil {
		return SSHConfigResult{}, err
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return SSHConfigResult{}, fmt.Errorf("cli: create %s: %w", dir, err)
	}
	var hosts strings.Builder
	hosts.WriteString(runHostsHeader + "\n")
	hosts.WriteString(runHostPatterns + "\n")
	for _, o := range options {
		hosts.WriteString("  " + o.Key + " " + o.Value + "\n")
	}
	out := SSHConfigResult{Hosts: filepath.Join(dir, runHostsFile), Config: filepath.Join(dir, "config")}
	hostsPath, err := sshConfigPath(out.Hosts)
	if err != nil {
		return SSHConfigResult{}, err
	}
	if err = os.WriteFile(out.Hosts, []byte(hosts.String()), 0o600); err != nil {
		return SSHConfigResult{}, fmt.Errorf("cli: write %s: %w", out.Hosts, err)
	}
	include := "Include " + hostsPath
	existing, err := os.ReadFile(out.Config)
	if err != nil && !os.IsNotExist(err) {
		return SSHConfigResult{}, fmt.Errorf("cli: read %s: %w", out.Config, err)
	}
	if slices.Contains(strings.Split(strings.ReplaceAll(string(existing), "\r\n", "\n"), "\n"), include) {
		return out, nil
	}
	updated := "# Cloudfield sessions as ssh hosts: <session-id>" + RunHostSuffix + " (cloudfield ssh-config)\n" + include + "\n"
	if len(existing) > 0 {
		updated += "\n" + string(existing)
	}
	if err = replaceFile(out.Config, []byte(updated)); err != nil {
		return SSHConfigResult{}, fmt.Errorf("cli: update %s: %w", out.Config, err)
	}
	out.Included = true
	return out, nil
}

const runHostsHeader = "# Written by `cloudfield ssh-config`. Run it again instead of editing this file."

// oldRunHostsHeader is the first line ssh-config wrote up to v0.10.0.
const oldRunHostsHeader = "# Written by `aether ssh-config`. Run it again instead of editing this file."

// AcceptNewRunHosts adds *.cloudfield to a block file ssh-config wrote with
// only *.aether. Installers never run ssh-config, so the CLI does this at
// every start. A file that does not begin with ssh-config's header is the
// person's and stays as it is.
func AcceptNewRunHosts() error {
	dir, err := sshDir()
	if err != nil {
		return err
	}
	path := filepath.Join(dir, runHostsFile)
	content, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("cli: read %s: %w", path, err)
	}
	oldHost := "Host *" + RunHostSuffix
	lines := strings.Split(string(content), "\n")
	if header := strings.TrimSuffix(lines[0], "\r"); header != runHostsHeader && header != oldRunHostsHeader {
		return nil
	}
	at := slices.IndexFunc(lines, func(l string) bool { return strings.TrimSuffix(l, "\r") == oldHost })
	if at < 0 {
		return nil
	}
	lines[at] = runHostPatterns + strings.TrimPrefix(lines[at], oldHost)
	if err = replaceFile(path, []byte(strings.Join(lines, "\n"))); err != nil {
		return fmt.Errorf("cli: update %s: %w", path, err)
	}
	return nil
}

// replaceFile swaps in the new content with a rename, so an interrupted
// write cannot truncate the file. It writes through a symlink and keeps the
// mode of a file that exists.
func replaceFile(path string, content []byte) error {
	mode := os.FileMode(0o600)
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
		if info, serr := os.Stat(path); serr == nil {
			mode = info.Mode().Perm()
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".aether-ssh-config-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(content)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), mode)
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// TrustRunHostKey records the host key a run's SSH server presents in the
// known_hosts files a block file names. RunSSH returns only the key the CLI
// verified on its own connection, so ssh can check it strictly without ever
// prompting. Only the file and alias today's block names must hold the key:
// a write that fails there, when the file already holds the key as v0.10.0
// recorded it, or a write to cloudfield_known_hosts, is a warning, so a
// read-only pin keeps working.
func TrustRunHostKey(key ssh.PublicKey, warn io.Writer) error {
	dir, err := sshDir()
	if err != nil {
		return err
	}
	line := []byte(knownhosts.Line(runHostKeyNames, key))
	active := filepath.Join(dir, runKnownHostsFile)
	if err = addKnownHost(dir, active, line); err != nil {
		if pinned, _, _ := hasKnownHost(active, []byte(knownhosts.Line([]string{runHostKeyAlias}, key))); !pinned {
			return err
		}
		_, _ = fmt.Fprintln(warn, "cloudfield:", err)
	}
	if err = addKnownHost(dir, filepath.Join(dir, newRunKnownHostsFile), line); err != nil {
		_, _ = fmt.Fprintln(warn, "cloudfield:", err)
	}
	return nil
}

func hasKnownHost(path string, line []byte) (bool, []byte, error) {
	existing, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return false, nil, fmt.Errorf("cli: read %s: %w", path, err)
	}
	return slices.ContainsFunc(bytes.Split(existing, []byte("\n")), func(l []byte) bool { return bytes.Equal(l, line) }), existing, nil
}

func addKnownHost(dir, path string, line []byte) error {
	known, existing, err := hasKnownHost(path, line)
	if err != nil || known {
		return err
	}
	record := append(line, '\n')
	if len(existing) > 0 && existing[len(existing)-1] != '\n' {
		record = append([]byte{'\n'}, record...)
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("cli: create %s: %w", dir, err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("cli: update %s: %w", path, err)
	}
	_, err = f.Write(record)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("cli: update %s: %w", path, err)
	}
	return nil
}
