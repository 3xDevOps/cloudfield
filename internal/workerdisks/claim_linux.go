package workerdisks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// claimPath is where a session's claim is kept: the create its disks are
// staged or prepared for on this machine, as a binding's record, from
// before the first of them until the last is gone.
func claimPath(root, run string) string { return filepath.Join(root, "claims", run+".json") }

// readClaim is the claim of session run under root, and false where it has
// none.
func readClaim(root, run string) (record, bool, error) {
	raw, err := os.ReadFile(claimPath(root, run))
	if errors.Is(err, fs.ErrNotExist) {
		return record{}, false, nil
	}
	var rec record
	if err == nil {
		err = json.Unmarshal(raw, &rec)
	}
	if err != nil {
		return record{}, false, fmt.Errorf("worker disks: the claim of session %s's disks: %w", run, err)
	}
	return rec, true, nil
}

// claim makes b's create the one session b.Run's disks are staged for under
// root, or finds that it is. A session claimed for another create, and a
// branch another session's claim names, are refused: the claim is what a
// staged disk, a checkout and its branch are one create's by. So is a
// branch that is a claimed checkout's base branch, and a base branch that
// is a claimed checkout's branch: a base branch moves to each new
// checkout's commit, which no session's branch does. A session whose
// removal has not ended is that removal's, and is refused too.
func (p *Provider) claim(root string, b hostvm.Binding) error {
	if !runPattern.MatchString(b.Run) || b.Generation < 1 || b.Create == "" || b.Checkout.GetBranch() == "" || b.Checkout.GetBranch() == b.Checkout.GetBaseBranch() {
		return errors.New("worker disks: a binding names a generation, a create and its checkout's branch, which is not its base branch")
	}
	if !domain.MachineOriginAllowed(b.Checkout.GetOrigin()) {
		return errors.New("worker disks: invalid checkout origin")
	}
	return p.claimRecord(root, recordOf(b))
}

func (p *Provider) claimRecord(root string, want record) error {
	p.staging.Lock()
	defer p.staging.Unlock()
	// A binding's tie outlives it only while its Drop has not ended.
	if _, removing, err := readTie(root, want.Run); err != nil {
		return err
	} else if removing {
		return fmt.Errorf("worker disks: a removal of session %s's disks has not ended", want.Run)
	}
	if held, claimed, err := readClaim(root, want.Run); err != nil || claimed {
		if err == nil && held != want {
			err = fmt.Errorf("worker disks: session %s of team %s is staged for another create", want.Run, want.Team)
		}
		return err
	}
	entries, err := os.ReadDir(filepath.Dir(claimPath(root, want.Run)))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		run, isClaim := strings.CutSuffix(entry.Name(), ".json")
		if !isClaim || draftRun(run) || draftRun(want.Run) {
			continue
		}
		held, _, readErr := readClaim(root, run)
		if readErr != nil {
			return readErr
		}
		switch {
		case held.Branch == want.Branch, held.Branch == want.BaseBranch:
			return fmt.Errorf("worker disks: branch %q is session %s's on this machine", held.Branch, run)
		case held.BaseBranch == want.Branch:
			return fmt.Errorf("worker disks: branch %q is the base branch of session %s's checkout on this machine", want.Branch, run)
		}
	}
	raw, err := json.Marshal(want)
	if err != nil {
		return err
	}
	return publishNew(claimPath(root, want.Run), raw)
}

// release frees the branch claimed's checkout was made on in its team's
// repository, where it is at the commit it was made at, with the marker
// the git engine made beside it: no VM's checkout moves it on this machine,
// and the claim keeps it from every other session. A base branch is kept
// only for the checkouts made from it, so claimed's goes too once no other
// session's claim names it.
func (p *Provider) release(ctx context.Context, team teamkey.Key, root string, claimed record) error {
	if _, err := os.Lstat(repoPath(root, claimed.Team)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	g, _, err := p.git(team)
	if err != nil {
		return err
	}
	ws := domain.WorkspaceID(claimed.Team)
	p.staging.Lock()
	defer p.staging.Unlock()
	if err = g.DeleteBranch(ctx, ws, claimed.Branch, claimed.Commit); err != nil {
		return err
	}
	entries, err := os.ReadDir(filepath.Dir(claimPath(root, claimed.Run)))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		run, isClaim := strings.CutSuffix(entry.Name(), ".json")
		if !isClaim || run == claimed.Run {
			continue
		}
		held, _, readErr := readClaim(root, run)
		if readErr != nil {
			return readErr
		}
		if held.BaseBranch == claimed.BaseBranch {
			return nil
		}
	}
	return g.DeleteBranch(ctx, ws, claimed.BaseBranch, "")
}

// clear removes what the machine keeps of generation of team's session run
// besides its binding and what ties it: the checkout with its disk, the
// state disk's directory and a binding that was never published. With
// claimed, the session's claim, it then removes what a stop left of the
// files kept only while that create was staged, frees the checkout's
// branch and removes the claim, last. Asked again after a stop it goes on
// from what is left.
func (p *Provider) clear(ctx context.Context, team teamkey.Key, run string, generation int64, root string, claimed *record) error {
	key := checkoutKey(team, run)
	_, err := os.Lstat(checkoutPath(root, key))
	if err == nil && draftRun(run) {
		return errors.New("worker disks: unexpected checkout for a draft")
	}
	if err == nil {
		g, _, gitErr := p.git(team)
		if gitErr != nil {
			return gitErr
		}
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
	bindings := filepath.Dir(recordPath(root, run))
	entries, err := os.ReadDir(bindings)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "."+run+".json.") {
			continue
		}
		if err = os.Remove(filepath.Join(bindings, entry.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if claimed == nil {
		return nil
	}
	// The leftovers go, for good, while the claim still says whose they
	// are.
	prefix := scratchPrefix(run, claimed.Generation, claimed.Create)
	for _, dir := range []string{filepath.Join(root, "received"), filepath.Join(root, "repos")} {
		p.mu.Lock()
		err = p.sweep(dir, prefix)
		p.mu.Unlock()
		if err == nil {
			err = syncDir(dir)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if !draftRun(run) {
		if err = p.release(ctx, team, root, *claimed); err != nil {
			return err
		}
	}
	if err = os.Remove(claimPath(root, run)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return syncDir(filepath.Dir(claimPath(root, run)))
}

// publishNew writes data to a new file at path, whole or not at all: to a
// synced file of another name in its directory, which is then linked to
// path. The link fails where a file is there already, and never replaces
// it.
func publishNew(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, writeErr := tmp.Write(data)
	if err = errors.Join(writeErr, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	if err = os.Link(tmp.Name(), path); err != nil {
		return err
	}
	return syncDir(dir)
}
