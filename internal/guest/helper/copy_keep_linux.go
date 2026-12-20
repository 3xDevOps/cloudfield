package helper

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// copyRef is a commit of a copy a keep looks at, by what the copy calls it
// (label): a local branch's name, HEAD for a detached HEAD, stash/<n> for a
// stash entry, or another ref's name below refs/. src is what a fetch
// asks the copy for.
type copyRef struct {
	label, src, commit string
	branch             bool
}

// maxKeptNames bounds the names a keep tries for one commit beside those a
// checkout already keeps.
const maxKeptNames = 100

// copyRefs lists every commit the copy at dir holds under a name that the
// checkout at main may lack: each local branch, a detached HEAD, each ref
// that points at a commit, a tag's at the commit it names, and each stash
// entry. What main holds under the same name, and the remote-tracking
// refs of origin, whose commits origin has, are left out.
func copyRefs(ctx context.Context, main, dir string) ([]copyRef, error) {
	if !hasRepo(dir) {
		return nil, errNoRepo
	}
	theirs, err := gitRefs(ctx, main)
	if err != nil {
		return nil, err
	}
	mine, err := gitRefs(ctx, dir)
	if err != nil {
		return nil, err
	}
	var refs []copyRef
	for _, name := range slices.Sorted(maps.Keys(mine)) {
		r := mine[name]
		switch {
		case name == "refs/stash", r.commit == "", theirs[name].object == r.object:
		case strings.HasPrefix(name, "refs/heads/"):
			refs = append(refs, copyRef{strings.TrimPrefix(name, "refs/heads/"), name, r.commit, true})
		default:
			refs = append(refs, copyRef{strings.TrimPrefix(name, "refs/"), r.commit, r.commit, false})
		}
	}
	at, err := ownerGitOutput(ctx, dir, nil, "rev-parse", "--symbolic-full-name", "HEAD")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(at) == "HEAD" {
		head, headErr := ownerGitOutput(ctx, dir, nil, "rev-parse", "--verify", "HEAD^{commit}")
		if headErr != nil {
			return nil, headErr
		}
		refs = append(refs, copyRef{"HEAD", "HEAD", strings.TrimSpace(head), false})
	}
	if _, ok := mine["refs/stash"]; ok {
		stashes, stashErr := stashEntries(ctx, dir)
		if stashErr != nil {
			return nil, stashErr
		}
		var held map[string]bool
		if _, ok = theirs["refs/stash"]; ok {
			if held, err = stashSet(ctx, main); err != nil {
				return nil, err
			}
		}
		for i, commit := range stashes {
			if !held[commit] {
				refs = append(refs, copyRef{"stash/" + strconv.Itoa(i), commit, commit, false})
			}
		}
	}
	if len(refs) > maxCopyRefs {
		return nil, fmt.Errorf("it holds more than %d refs and stash entries the checkout lacks", maxCopyRefs)
	}
	return refs, nil
}

// gitRef is a ref's object and, where that object is or names a commit,
// the commit.
type gitRef struct{ object, commit string }

// gitRefs lists the refs of the repository at dir but origin's
// remote-tracking ones.
func gitRefs(ctx context.Context, dir string) (map[string]gitRef, error) {
	out, err := ownerGitOutput(ctx, dir, nil, "for-each-ref",
		"--format=%(refname)%00%(objectname)%00%(objecttype)%00%(*objectname)%00%(*objecttype)")
	if err != nil {
		return nil, err
	}
	refs := map[string]gitRef{}
	for line := range strings.Lines(out) {
		f := strings.Split(strings.TrimSuffix(line, "\n"), "\x00")
		if len(f) != 5 {
			return nil, fmt.Errorf("git listed the ref %q", line)
		}
		if strings.HasPrefix(f[0], "refs/remotes/origin/") {
			continue
		}
		r := gitRef{object: f[1]}
		switch {
		case f[2] == "commit":
			r.commit = f[1]
		case f[4] == "commit":
			r.commit = f[3]
		}
		refs[f[0]] = r
	}
	return refs, nil
}

// stashEntries are the commits of the stash at dir, newest first.
func stashEntries(ctx context.Context, dir string) ([]string, error) {
	out, err := ownerGitOutput(ctx, dir, nil, "log", "--walk-reflogs", "--max-count="+strconv.Itoa(maxCopyRefs+1), "--format=%H", "refs/stash", "--")
	if err != nil {
		return nil, err
	}
	return strings.Fields(out), nil
}

func stashSet(ctx context.Context, dir string) (map[string]bool, error) {
	entries, err := stashEntries(ctx, dir)
	set := map[string]bool{}
	for _, e := range entries {
		set[e] = true
	}
	return set, err
}

// reached reports whether a branch of the checkout at main, or a ref it
// keeps a copy's commits in, holds commit.
func reached(ctx context.Context, main, commit string) bool {
	out, err := ownerGitOutput(ctx, main, nil, "rev-list", "-n1", commit, "--not", "--branches", "--glob="+keptCopies)
	return err == nil && strings.TrimSpace(out) == ""
}

// keepCopy gives the checkout at main every commit of refs, of the copy
// name at dir, that main does not hold yet (keepRef).
func keepCopy(ctx context.Context, main, dir, name string, refs []copyRef) ([]*guestpb.KeptBranch, error) {
	var kept []*guestpb.KeptBranch
	for _, r := range refs {
		if reached(ctx, main, r.commit) {
			continue
		}
		to, err := keepRef(ctx, main, dir, name, r)
		if err != nil {
			return kept, fmt.Errorf("keep %s: %w", r.label, err)
		}
		kept = append(kept, &guestpb.KeptBranch{Branch: r.label, Ref: to, Commit: r.commit})
	}
	return kept, nil
}

// keepRef fetches r into the checkout at main: a branch as main's branch of
// that name, which git creates or fast-forwards and refuses to move when
// main has it checked out; else as keptCopies<copy>/<label>, or with -2,
// -3 and so on added, the first name main has not taken or that the commit
// fast-forwards. A commit kept before is never written over.
func keepRef(ctx context.Context, main, dir, name string, r copyRef) (string, error) {
	if r.branch {
		to := "refs/heads/" + r.label
		if fetchInto(ctx, main, dir, r.src+":"+to) == nil {
			return to, nil
		}
	}
	base := keptCopies + name + "/" + r.label
	for n := 1; n <= maxKeptNames; n++ {
		to := base
		if n > 1 {
			to += "-" + strconv.Itoa(n)
		}
		err := fetchInto(ctx, main, dir, r.src+":"+to)
		if err == nil {
			return to, nil
		}
		if !strings.Contains(err.Error(), "[rejected]") {
			return "", err
		}
	}
	return "", fmt.Errorf("the checkout keeps %s and %d more names for other commits", base, maxKeptNames-1)
}

// fetchInto runs a fetch of refspec from the copy at dir into the checkout
// at main, never forced: git rejects an update that is not a fast-forward
// with a line that names it [rejected].
func fetchInto(ctx context.Context, main, dir, refspec string) error {
	return ownerGit(ctx, main, nil, "fetch", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", "--no-auto-gc",
		"--end-of-options", dir, refspec)
}

// uncarriedCopies names each copy on key's disk whose work its checkout
// does not hold: files no commit holds, or a commit copyRefs lists that no
// branch of the checkout, nor a ref it keeps a copy's commits in, reaches.
// A copy that cannot be read is named too.
func (s *gitService) uncarriedCopies(ctx context.Context, key string) ([]gitengine.UncarriedWork, error) {
	release, err := s.enterCopies(ctx, key)
	if err != nil {
		return nil, err
	}
	defer release()
	names, err := copyNames(filepath.Join(s.disks, key))
	if err != nil {
		return nil, err
	}
	main := s.target(key)
	var found []gitengine.UncarriedWork
	for _, name := range names {
		if !copyHeld(ctx, main, filepath.Join(main+copiesSuffix, name)) {
			found = append(found, gitengine.UncarriedWork{Kind: gitengine.UncarriedCopy, Name: name})
		}
	}
	return found, nil
}

func copyHeld(ctx context.Context, main, dir string) bool {
	changed, err := copyChanged(ctx, dir)
	if err != nil || changed {
		return false
	}
	refs, err := copyRefs(ctx, main, dir)
	if err != nil {
		return false
	}
	for _, r := range refs {
		if !reached(ctx, main, r.commit) {
			return false
		}
	}
	return true
}
