// Package hostlink is the host side of the link between a host, a machine
// that runs session VMs for a Cloudfield server, and that server, its
// primary: the join, and the connections the host keeps to the primary.
// engineering/joined-machines.md describes both.
package hostlink

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/3xDevOps/cloudfield/internal/selfupdate"
)

// KeyPath is where a host keeps its SSH key, as a server keeps its host key.
func KeyPath(dataDir string) string { return filepath.Join(dataDir, "ssh", "host_ed25519_key") }

func linkPath(dataDir string) string { return filepath.Join(dataDir, "host", "link.json") }

// LinkPath is where a host keeps the link its join wrote.
func LinkPath(dataDir string) string   { return linkPath(dataDir) }
func statusPath(dataDir string) string { return filepath.Join(dataDir, "host", "status.json") }

// Link is what a host keeps of the primary it joined.
type Link struct {
	Primary  string `json:"primary"`
	ServerID string `json:"server_id"`
	HostID   string `json:"host_id"`
	// Name is what the person who joined this machine called it, and empty
	// for its hostname. Each Hello says it: the primary takes the first.
	Name string `json:"name,omitempty"`
	// Team and PlacementKey are what the primary showed when this machine
	// joined it: the team it speaks for and the public half of the key
	// that signs its placement grants. Only a join writes them, and none
	// replaces them. A primary that signs no grants leaves both empty.
	Team         string `json:"team,omitempty"`
	PlacementKey []byte `json:"placement_key,omitempty"`
	// BareVMs is this machine's own choice, made at its join, to run bare
	// VMs for the primary. It runs none without a pinned placement key.
	BareVMs bool `json:"bare_vms,omitempty"`
}

func epochPath(dataDir string) string { return filepath.Join(dataDir, "host", "epoch") }

// sawEpoch takes the epoch a pinned machine's primary showed in a Hello,
// and returns once the highest one shown is on disk. It refuses none, and
// one below the highest: a pinned machine takes no link of an earlier
// controller, at a join or after a restart.
func sawEpoch(dataDir string, shown int64) error {
	// A join and a serve of one machine may both be here. Each write
	// replaces the file, so their turn is taken on one beside it.
	if err := os.MkdirAll(filepath.Dir(epochPath(dataDir)), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(epochPath(dataDir)+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close() //nolint:errcheck // closing it gives the turn up
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("lock %s: %w", lock.Name(), err)
	}
	seen, err := seenEpoch(dataDir)
	if err != nil {
		return err
	}
	switch {
	case shown < 1:
		return errors.New("the main machine showed no epoch, and this machine pinned its placement key: it takes a link only at an epoch")
	case shown < seen:
		return fmt.Errorf("the main machine showed epoch %d and this machine has seen %d: it takes no link of a lower one", shown, seen)
	case shown == seen:
		return nil
	}
	return selfupdate.WriteFileAtomic(epochPath(dataDir), []byte(strconv.FormatInt(shown, 10)+"\n"))
}

// seenEpoch is the highest epoch on disk, 0 when there is none.
func seenEpoch(dataDir string) (int64, error) {
	b, err := os.ReadFile(epochPath(dataDir))
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	seen, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("read %s: %w", epochPath(dataDir), err)
	}
	return seen, nil
}

// passed is an error once this machine has seen an epoch above the one a
// link's Hello showed: a join to a later controller ends the links of an
// earlier one.
func passed(dataDir string, epoch int64) error {
	seen, err := seenEpoch(dataDir)
	if err != nil {
		return err
	}
	if seen > epoch {
		return fmt.Errorf("this link is of epoch %d and this machine has seen %d: it keeps no link of a lower one", epoch, seen)
	}
	return nil
}

// Pinned reports whether the join pinned a team and a placement key.
func (l Link) Pinned() bool { return l.Team != "" && len(l.PlacementKey) != 0 }

// ErrNotJoined is in ReadLink's error for a machine with no link.
var ErrNotJoined = errors.New("this machine has not joined a Cloudfield server")

// ReadLink reads the link a join wrote.
func ReadLink(dataDir string) (Link, error) {
	var l Link
	b, err := os.ReadFile(linkPath(dataDir))
	if errors.Is(err, fs.ErrNotExist) {
		return l, fmt.Errorf("%w: no %s; run `sudo cloudfield-server host join <address>` first", ErrNotJoined, linkPath(dataDir))
	}
	if err != nil {
		return l, err
	}
	if err := json.Unmarshal(b, &l); err != nil {
		return l, fmt.Errorf("read %s: %w", linkPath(dataDir), err)
	}
	return l, nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return selfupdate.WriteFileAtomic(path, append(b, '\n'))
}

// The states of Status.State.
const (
	StateConnecting  = "connecting"
	StateConnected   = "connected"
	StateUnreachable = "unreachable"
	StateRefused     = "refused"
)

// Status is the link as the host last saw it, which `host serve` writes
// and `host status` reads.
type Status struct {
	State string    `json:"state"`
	Since time.Time `json:"since"`
	// Error is why the primary is unreachable or refused this machine, as
	// the primary or the network said it.
	Error           string  `json:"error,omitempty"`
	RoundTripMillis float64 `json:"round_trip_ms,omitempty"`
	Mode            string  `json:"mode,omitempty"`
	PrimaryRelease  string  `json:"primary_release,omitempty"`
	Primary         string  `json:"primary"`
	ServerID        string  `json:"server_id"`
	HostID          string  `json:"host_id"`
	// UpdatedAt is when `host serve` last wrote the file; it writes at
	// least every ReportInterval while it runs.
	UpdatedAt time.Time `json:"updated_at"`
}

// ReadStatus reads the status `host serve` last wrote.
func ReadStatus(dataDir string) (Status, error) {
	var s Status
	b, err := os.ReadFile(statusPath(dataDir))
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("read %s: %w", statusPath(dataDir), err)
	}
	return s, nil
}

// RefuseServerDataDir refuses a data directory a Cloudfield server uses:
// a host keeps no database and no homes, and must not share a server's
// SSH key.
func RefuseServerDataDir(dataDir string) error {
	for _, name := range []string{"cloudfield.db", "cloudfield.db", "homes"} {
		if _, err := os.Stat(filepath.Join(dataDir, name)); err == nil {
			return fmt.Errorf("%s holds %s: it is a Cloudfield server's data directory, and a host cannot use it; join from a machine that is not a server, or name another directory with --data-dir", dataDir, name)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
