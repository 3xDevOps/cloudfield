package workerdisks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// tied is the removal a session's bound disks are tied to, kept beside
// their binding until the last of them is gone. It refuses nothing but a
// Drop under another mark: a binding is still bound, and a create still
// finds its disks, whatever it holds.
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
// them, then the checkout with its disk, the state disk's directory and,
// last, what ties them. Asked again after a stop it goes on from what is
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
	if bound {
		if err = os.Remove(recordPath(root, run)); err != nil {
			return err
		}
		if err = syncDir(filepath.Dir(recordPath(root, run))); err != nil {
			return err
		}
	}
	key := checkoutKey(team, run)
	if _, err = os.Lstat(checkoutPath(root, key)); err == nil {
		g, _, gitErr := p.git(team)
		if gitErr != nil {
			return gitErr
		}
		// The VM is gone: its remover holds the engine's lock of it.
		if err = p.whileStopped(domain.RunID(key), func() error { return g.DiscardRunCheckout(ctx, domain.RunID(key)) }); err != nil {
			return fmt.Errorf("worker disks: remove the checkout of session %s: %w", run, err)
		}
		if _, err = os.Lstat(checkoutPath(root, key)); err == nil {
			return fmt.Errorf("worker disks: the checkout of session %s is still there", run)
		}
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	state := statePath(root, run, generation)
	if err = os.RemoveAll(state); err != nil {
		return err
	}
	// The session's own folder goes with its last generation's.
	if err = os.Remove(filepath.Dir(state)); err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if err = syncDir(filepath.Dir(filepath.Dir(state))); err != nil && !errors.Is(err, fs.ErrNotExist) {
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
