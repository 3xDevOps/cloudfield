// Package serversetup owns the operator-facing installation surface of
// aether-server: the system config file that holds the `serve` options and
// the systemd unit that runs the binary against it. Options live in the
// config file rather than in the unit's ExecStart so that they survive
// binary updates and unit reinstalls.
package serversetup

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/3xDevOps/cloudfield/internal/selfupdate"
)

// DefaultConfigPath is the system config file every release before
// /etc/cloudfield reads, and the one the unit names.
const DefaultConfigPath = "/etc/aether/server.conf"

// NewConfigPath is the system config file under Cloudfield's name.
const NewConfigPath = "/etc/cloudfield/server.conf"

// ConfigFile is the system config file to read: NewConfigPath unless it is
// absent or a link to itself, else DefaultConfigPath. A NewConfigPath that
// cannot be checked for another reason is chosen, so reading it reports why.
func ConfigFile() string { return configFile(NewConfigPath, DefaultConfigPath) }

func configFile(newPath, oldPath string) string {
	if _, err := os.Stat(newPath); errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ELOOP) {
		return oldPath
	}
	return newPath
}

// Parse reads a config body: "key = value" lines, "#" comments, blank lines
// ignored. Keys are exactly the `serve` flag names without their dashes.
// A value runs to the end of its line, so "#" inside a value is not a
// comment. A malformed line is reported with its line number.
func Parse(r io.Reader) (map[string]string, error) {
	values := make(map[string]string)
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return nil, fmt.Errorf("serversetup: line %d: want \"key = value\", got %q", n, line)
		}
		values[key] = strings.TrimSpace(value)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("serversetup: read config: %w", err)
	}
	return values, nil
}

// Load parses the config file at path. A missing file yields an empty map
// and no error: a default install carries no config file and must still run.
//
// tailnet-require-key = true refused a tailnet login without the member's
// SSH key, which no longer signs anyone in, and setup wrote it for every no
// to Tailscale. Load reads it as tailnet-sign-in = false, unless the file
// sets that too, so an upgrade keeps tailnet sign-in off; the next write of
// the file saves it so.
func Load(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]string{}, nil
		}
		return nil, fmt.Errorf("serversetup: open %s: %w", path, err)
	}
	defer f.Close() //nolint:errcheck // read-only handle
	values, err := Parse(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if _, set := values["tailnet-sign-in"]; !set {
		if on, _ := strconv.ParseBool(values["tailnet-require-key"]); on {
			delete(values, "tailnet-require-key")
			values["tailnet-sign-in"] = "false"
		}
	}
	return values, nil
}

// retiredOptions are keys that were real `serve` options in an earlier
// release. A config file is operator-owned and survives upgrades, so one
// of these outliving the flag it named is the normal shape of a removed
// feature rather than a typo. Apply reports them and carries on; refusing
// to start would turn deleting a flag into an outage that only a hand edit
// clears.
//
// Entries stay here permanently. The cost is one line; the cost of taking
// one out is a server that will not boot for whoever upgrades late.
//
// True marks an option `serve` still takes on its command line, with its
// value, and ignores there too (IgnoreRetired): an ExecStart that passes it
// must not stop the first start after an update.
var retiredOptions = map[string]bool{
	// Removed with `aether dash` and the server-hosted dashboard, which
	// `aether gui` replaced.
	"dashboard-port": false,
	"dashboard-addr": false,
	// Removed with session login copies for shared accounts.
	"session-login-accounts": false,
	// Removed with device approval: every server admits a signed-in
	// member's new device.
	"edge-access": false,
	// Removed with SSH key sign-in; Load reads true as tailnet-sign-in
	// false.
	"tailnet-require-key": false,
	// Removed when a tailnet login stopped admitting anyone new: people
	// join with a GitHub invitation.
	"tailnet-auto-join": false,
	// Removed when a session's sandbox and checkout stopped outliving its
	// end.
	"checkout-ttl":      true,
	"run-container-ttl": true,
}

// IgnoreRetired registers on set each retired option marked true as a flag
// that takes a value, ignores it and logs the notice a config file's
// retired key gets.
func IgnoreRetired(set *flag.FlagSet) {
	for key, flagged := range retiredOptions {
		if flagged {
			set.Func(key, "retired: ignored, with a notice", func(string) error {
				slog.Warn("serve: option no longer exists and is ignored", "option", key, "from", "command line")
				return nil
			})
		}
	}
}

// Apply sets values on set, skipping every flag the operator already passed
// explicitly. It must be called after set.Parse: explicitness is read from
// set.Visit, which visits only flags actually set. That yields the precedence
// explicit flag > config file > flag default without naming a single option
// here.
//
// It returns the retired keys it ignored, sorted, so the caller can say so
// once at startup. An unknown key that was never an option is still an
// error: silently dropping a typo means a setting the operator believes is
// in force never was.
//
// Applying is all or nothing. An unparseable value leaves set untouched, so
// a caller that reports the error and carries on cannot run against a
// half-applied config.
func Apply(set *flag.FlagSet, values map[string]string) ([]string, error) {
	explicit := make(map[string]bool)
	set.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	all := slices.Sorted(maps.Keys(values))
	var retired []string
	keys := make([]string, 0, len(all))
	for _, key := range all {
		flagged, gone := retiredOptions[key]
		switch {
		case flagged:
			retired = append(retired, key)
		case set.Lookup(key) != nil:
			keys = append(keys, key)
		case gone:
			retired = append(retired, key)
		default:
			return nil, fmt.Errorf("serversetup: unknown option %q", key)
		}
	}
	// Snapshot what is about to be overwritten so an unparseable value
	// late in the file cannot leave the earlier keys applied. Every flag
	// Value round-trips through its own String form, which is what
	// flag.PrintDefaults relies on.
	prior := make(map[string]string, len(keys))
	for _, key := range keys {
		if explicit[key] {
			continue
		}
		prior[key] = set.Lookup(key).Value.String()
	}
	applied := make([]string, 0, len(keys))
	for _, key := range keys {
		if explicit[key] {
			continue
		}
		if err := set.Set(key, values[key]); err != nil {
			for _, done := range applied {
				_ = set.Set(done, prior[done])
			}
			return nil, fmt.Errorf("serversetup: option %q: %w", key, err)
		}
		applied = append(applied, key)
	}
	return retired, nil
}

// Render writes values back out as a config file body, keys sorted so the
// file is stable across rewrites.
func Render(values map[string]string) string {
	var b strings.Builder
	command := selfupdate.ServerCommand()
	b.WriteString("# Options for the Cloudfield server.\n")
	b.WriteString("#\n" +
		"# This file is operator-owned: binary updates and unit reinstalls never\n" +
		"# rewrite it. Keys are exactly the `" + command + " serve` flag names\n" +
		"# without their leading dashes, and a flag passed on the command line\n" +
		"# wins over the value here.\n" +
		"#\n" +
		"# Change it with `" + command + " config set <key> <value>`, which\n" +
		"# prints the restart that applies it.\n\n")
	for _, key := range slices.Sorted(maps.Keys(values)) {
		fmt.Fprintf(&b, "%s = %s\n", key, values[key])
	}
	return b.String()
}
