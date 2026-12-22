package workerdisks

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// Claimed is one session whose disks are staged or bound on this machine,
// and the create they are for.
type Claimed struct {
	Team       teamkey.Key
	Run        string
	Generation int64
	Create     string
}

// Claims is every session with a claim on this machine, of every team: a
// session has one from before the first of its disks is staged until the
// last is gone, whether or not a VM was made of them. It reads the claims
// and changes nothing. A claim that cannot be read is an error, never a
// session left out.
func (p *Provider) Claims() ([]Claimed, error) {
	paths, err := filepath.Glob(filepath.Join(p.dataDir, "teams", "*", folder, "claims", "*.json"))
	if err != nil {
		return nil, err
	}
	claims := make([]Claimed, 0, len(paths))
	for _, path := range paths {
		team := teamkey.Key(filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path)))))
		run := strings.TrimSuffix(filepath.Base(path), ".json")
		root, err := p.root(team)
		if err != nil {
			return nil, err
		}
		rec, claimed, err := readClaim(root, run)
		switch {
		case err != nil:
			return nil, err
		case !claimed:
			continue
		case rec.Team != team.String() || rec.Run != run:
			return nil, fmt.Errorf("worker disks: the claim kept for session %s of team %s is for %s of %s", run, team, rec.Run, rec.Team)
		}
		claims = append(claims, Claimed{Team: team, Run: run, Generation: rec.Generation, Create: rec.Create})
	}
	return claims, nil
}

// StateStaged is nil while the state disk staged for exactly the create b
// names is on this machine and is of size bytes with digest: the
// session's claim is b's own, and the disk's bytes are read and counted.
// It changes nothing. A session claimed for another create, a disk that
// is not there and one of other bytes are all errors.
func (p *Provider) StateStaged(b hostvm.Binding, size int64, digest [sha256.Size]byte) error {
	root, err := p.root(b.Team)
	if err != nil {
		return err
	}
	if !runPattern.MatchString(b.Run) || b.Generation < 1 || b.Create == "" {
		return errors.New("worker disks: a binding names a session, a generation and a create")
	}
	held, claimed, err := readClaim(root, b.Run)
	switch {
	case err != nil:
		return err
	case !claimed || held != recordOf(b):
		return fmt.Errorf("worker disks: session %s of team %s is not staged for this create", b.Run, b.Team)
	}
	disk, err := os.Open(filepath.Join(statePath(root, b.Run, b.Generation), stateDisk))
	if err != nil {
		return fmt.Errorf("worker disks: session %s generation %d has no staged state disk: %w", b.Run, b.Generation, err)
	}
	defer disk.Close() //nolint:errcheck // read only
	info, err := disk.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != size {
		return fmt.Errorf("worker disks: the state disk staged for session %s is not of the %d bytes asked for", b.Run, size)
	}
	sum := sha256.New()
	if _, err = io.Copy(sum, disk); err != nil {
		return err
	}
	if [sha256.Size]byte(sum.Sum(nil)) != digest {
		return fmt.Errorf("worker disks: the state disk staged for session %s is of other bytes", b.Run)
	}
	return nil
}
