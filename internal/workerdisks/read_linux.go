package workerdisks

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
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
	// Each directory is read by name: a team or a claims directory that
	// is not there holds no claim, and one that cannot be read is an
	// error.
	teams, err := os.ReadDir(filepath.Join(p.dataDir, "teams"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("worker disks: the teams of this machine: %w", err)
	}
	var claims []Claimed
	for _, dir := range teams {
		names, listErr := os.ReadDir(filepath.Join(p.dataDir, "teams", dir.Name(), folder, "claims"))
		if errors.Is(listErr, fs.ErrNotExist) {
			continue
		}
		if listErr != nil {
			return nil, fmt.Errorf("worker disks: the claims of team %s: %w", dir.Name(), listErr)
		}
		for _, name := range names {
			run, isClaim := strings.CutSuffix(name.Name(), ".json")
			if !isClaim {
				continue
			}
			team := teamkey.Key(dir.Name())
			root, rootErr := p.root(team)
			if rootErr != nil {
				return nil, rootErr
			}
			rec, claimed, claimErr := readClaim(root, run)
			switch {
			case claimErr != nil:
				return nil, claimErr
			case !claimed:
				continue
			case rec.Team != team.String() || rec.Run != run:
				return nil, fmt.Errorf("worker disks: the claim kept for session %s of team %s is for %s of %s", run, team, rec.Run, rec.Team)
			}
			claims = append(claims, Claimed{Team: team, Run: run, Generation: rec.Generation, Create: rec.Create})
		}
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
