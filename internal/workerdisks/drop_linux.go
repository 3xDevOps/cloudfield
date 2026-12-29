package workerdisks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// tied is the removal a session's bound disks are tied to, kept beside
// their binding until the last of them is gone. Beside a binding it
// refuses nothing but a Drop under another mark: the binding is still
// bound, and a create still finds its disks, whatever it holds. Once its
// Drop has removed the binding the session is that removal's until the tie
// is gone, and no create stages or prepares it (claim).
type tied struct {
	Generation int64  `json:"generation"`
	Mark       string `json:"mark"`
}

func tiePath(root, run string) string { return filepath.Join(root, "removals", run+".json") }

func readTie(root, run string) (tied, bool, error) {
	raw, err := os.ReadFile(tiePath(root, run))
	if errors.Is(err, fs.ErrNotExist) {
		return tied{}, false, nil
	}
	var t tied
	if err == nil {
		err = json.Unmarshal(raw, &t)
	}
	if err != nil {
		return tied{}, false, fmt.Errorf("worker disks: the removal of session %s's disks: %w", run, err)
	}
	return t, true, nil
}

// binding is the record of team's binding of run, and false where it has
// none.
func (p *Provider) binding(team teamkey.Key, run string) (record, string, bool, error) {
	root, err := p.root(team)
	if err != nil {
		return record{}, "", false, err
	}
	rec, _, err := p.load(team, run)
	switch {
	case err == nil:
		return rec, root, true, nil
	case runPattern.MatchString(run) && errors.Is(err, fs.ErrNotExist):
		return record{}, root, false, nil
	}
	return record{}, "", false, err
}

// Mark ties the disks bound for generation of team's session run to the
// removal of mark, in place of any removal they were tied to. A session
// with no disks bound at that generation is left as it is.
func (p *Provider) Mark(_ context.Context, team teamkey.Key, run string, generation int64, mark string) error {
	rec, root, bound, err := p.binding(team, run)
	if err != nil || !bound || rec.Generation != generation {
		return err
	}
	if mark == "" {
		return errors.New("worker disks: a removal has a mark")
	}
	raw, err := json.Marshal(tied{Generation: generation, Mark: mark})
	if err != nil {
		return err
	}
	return writeSynced(tiePath(root, run), raw)
}

// Drop removes the disks bound for generation of team's session run that
// are tied to exactly mark: the binding first, so that no create finds
// them, then the checkout with its disk, the state disk's directory, the
// branch and the claim of the create they were made for and, last, what
// ties them. Asked again after a stop it goes on from what is
// left, and with nothing left it answers nil. Disks of that generation
// tied to another removal or to none are an error and are kept. A session
// whose disks are of another generation has none of this one.
func (p *Provider) Drop(ctx context.Context, team teamkey.Key, run string, generation int64, mark string) error {
	rec, root, bound, err := p.binding(team, run)
	if err != nil {
		return err
	}
	tie, tiedTo, err := readTie(root, run)
	if err != nil {
		return err
	}
	mine := tiedTo && tie.Generation == generation && tie.Mark == mark && mark != ""
	switch {
	case bound && rec.Generation != generation:
		return nil
	case bound && !mine:
		return fmt.Errorf("worker disks: the disks of session %s generation %d are not tied to that removal", run, generation)
	case !bound && !tiedTo:
		return nil
	case !mine:
		return fmt.Errorf("worker disks: what is left of session %s's disks is another removal's", run)
	}
	claimed, isClaimed, err := readClaim(root, run)
	if err != nil {
		return err
	}
	if bound {
		if err = os.Remove(recordPath(root, run)); err != nil {
			return err
		}
		if err = syncDir(filepath.Dir(recordPath(root, run))); err != nil {
			return err
		}
	}
	// A claim of another generation is not this removal's.
	var own *record
	if isClaimed && claimed.Generation == generation {
		own = &claimed
	}
	// The VM is gone: its remover holds the engine's lock of it.
	if err = p.clear(ctx, team, run, generation, root, own); err != nil {
		return err
	}
	if err = os.Remove(tiePath(root, run)); err != nil {
		return err
	}
	return syncDir(filepath.Dir(tiePath(root, run)))
}

// writeSynced replaces the file at path with data, temp file then rename,
// and has it survive a power loss.
func writeSynced(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	if err = errors.Join(werr, tmp.Sync(), tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return syncDir(dir)
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
