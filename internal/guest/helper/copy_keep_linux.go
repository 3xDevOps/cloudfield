package helper

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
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

// copyRefs lists every commit the copy at dir holds that neither the
// checkout at main holds nor origin, as the copy's own remote-tracking refs
// of origin say: each local branch's, a detached HEAD's, each other ref's
// that names a commit, a tag's included, and each stash entry's. A ref main
// has under the same name and object is left out. An unborn branch holds
// no commit.
func copyRefs(ctx context.Context, main, dir string) ([]copyRef, error) {
	if !hasRepo(dir) {
		return nil, errNoRepo
	}
	theirs, err := gitRefs(ctx, main)
	if err != nil {
		return nil, fmt.Errorf("read the checkout's refs: %w", err)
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
	// symbolic-ref answers 1 for a detached HEAD alone; a branch, born or
	// not, is among the refs.
	var exit *exec.ExitError
	if _, err = ownerGitOutput(ctx, dir, nil, "symbolic-ref", "--quiet", "HEAD"); errors.As(err, &exit) && exit.ExitCode() == 1 {
		head, headErr := ownerGitOutput(ctx, dir, nil, "rev-parse", "--verify", "HEAD^{commit}")
		if headErr != nil {
			return nil, headErr
		}
		refs = append(refs, copyRef{"HEAD", "HEAD", strings.TrimSpace(head), false})
	} else if err != nil {
		return nil, err
	}
	if _, ok := mine["refs/stash"]; ok {
		stashes, stashErr := stashEntries(ctx, dir)
		if stashErr != nil {
			return nil, stashErr
		}
		var held map[string]bool
		if _, ok = theirs["refs/stash"]; ok {
			if held, err = stashSet(ctx, main); err != nil {
				return nil, fmt.Errorf("read the checkout's stash: %w", err)
			}
		}
		for i, commit := range stashes {
			if !held[commit] {
				refs = append(refs, copyRef{"stash/" + strconv.Itoa(i), commit, commit, false})
			}
		}
	}
	if refs, err = unheld(ctx, main, dir, refs); err != nil {
		return nil, err
	}
	if len(refs) > maxCopyRefs {
		return nil, fmt.Errorf("it holds more than %d refs and stash entries whose commits neither the checkout nor origin has", maxCopyRefs)
	}
	return refs, nil
}

// unheld is refs without those whose commit origin's remote-tracking refs
// in the copy at dir reach, and without those the branches of the checkout
// at main, or the refs it keeps copies' commits in, reach. Each repository
// is asked once for all of them.
func unheld(ctx context.Context, main, dir string, refs []copyRef) ([]copyRef, error) {
	commits := make([]string, len(refs))
	for i, r := range refs {
		commits[i] = r.commit
	}
	beyondOrigin, err := unreached(ctx, dir, commits, "--remotes=origin")
	if err != nil {
		return nil, err
	}
	present, err := hasObjects(ctx, main, commits)
	if err != nil {
		return nil, fmt.Errorf("read the checkout's objects: %w", err)
	}
	beyondMain, err := unreached(ctx, main, slices.DeleteFunc(slices.Clone(commits), func(c string) bool { return !present[c] }), "--branches", "--glob="+keptCopies)
	if err != nil {
		return nil, fmt.Errorf("read the checkout's history: %w", err)
	}
	return slices.DeleteFunc(refs, func(r copyRef) bool {
		return !beyondOrigin[r.commit] || present[r.commit] && !beyondMain[r.commit]
	}), nil
}

// unreached is every commit of the repository at dir that commits reach
// and the refs exclude names do not.
func unreached(ctx context.Context, dir string, commits []string, exclude ...string) (map[string]bool, error) {
	set := map[string]bool{}
	if len(commits) == 0 {
		return set, nil
	}
	out, err := ownerGitOutput(ctx, dir, strings.NewReader(strings.Join(commits, "\n")+"\n"), append([]string{"rev-list", "--stdin", "--not"}, exclude...)...)
	for _, c := range strings.Fields(out) {
		set[c] = true
	}
	return set, err
}

// hasObjects reports which of ids the repository at dir holds.
func hasObjects(ctx context.Context, dir string, ids []string) (map[string]bool, error) {
	set := map[string]bool{}
	if len(ids) == 0 {
		return set, nil
	}
	out, err := ownerGitOutput(ctx, dir, strings.NewReader(strings.Join(ids, "\n")+"\n"), "cat-file", "--batch-check=%(objectname)")
	for line := range strings.Lines(out) {
		if id := strings.TrimSpace(line); !strings.HasSuffix(id, " missing") {
			set[id] = true
		}
	}
	return set, err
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
	out, err := ownerGitOutput(ctx, dir, nil, "log", "--walk-reflogs", "--format=%H", "refs/stash", "--")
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

// keepCopy gives the checkout at main the commits refs, of the copy name at
// dir, name: one fetch puts each where it goes first, and each the fetch
// could not put there goes where keepRef finds room.
func keepCopy(ctx context.Context, main, dir, name string, refs []copyRef) ([]*guestpb.KeptBranch, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	first, specs := make([]string, len(refs)), make([]string, len(refs))
	for i, r := range refs {
		first[i] = keptCopies + name + "/" + r.label
		if r.branch {
			first[i] = "refs/heads/" + r.label
		}
		specs[i] = r.src + ":" + first[i]
	}
	// What this fetch does not update, as a branch main has checked out,
	// is fetched alone below.
	_ = fetchInto(ctx, main, dir, specs...)
	landed, err := gitRefs(ctx, main)
	if err != nil {
		return nil, fmt.Errorf("read the checkout's refs: %w", err)
	}
	var kept []*guestpb.KeptBranch
	for i, r := range refs {
		to := first[i]
		if landed[to].commit != r.commit {
			if to, err = keepRef(ctx, main, dir, name, r); err != nil {
				return kept, fmt.Errorf("keep %s: %w", r.label, err)
			}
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

// fetchInto runs a fetch of refspecs from the copy at dir into the checkout
// at main, never forced: git rejects an update that is not a fast-forward
// with a line that names it [rejected].
func fetchInto(ctx context.Context, main, dir string, refspecs ...string) error {
	return ownerGit(ctx, main, nil, append([]string{"fetch", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", "--no-auto-gc",
		"--end-of-options", dir}, refspecs...)...)
}

// uncarriedCopies names each copy on key's disk whose work its checkout
// does not hold: files no commit holds, a commit copyRefs lists, or work in
// a linked worktree or a nested repository (nestedWork). A copy that
// cannot be read is named too, and with unsaved one that holds what a commit
// passes over (gitengine.UnsavedFiles).
func (s *gitService) uncarriedCopies(ctx context.Context, key string, unsaved bool) ([]gitengine.UncarriedWork, error) {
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
		dir := filepath.Join(main+copiesSuffix, name)
		held := copyHeld(ctx, main, dir, s.copyHomes(key, name))
		if held && unsaved {
			more, unsavedErr := gitengine.UnsavedFiles(dir, func(args ...string) (string, error) { return ownerGitOutput(ctx, dir, nil, args...) })
			held = unsavedErr == nil && !more
		}
		if !held {
			found = append(found, gitengine.UncarriedWork{Kind: gitengine.UncarriedCopy, Name: name})
		}
	}
	return found, nil
}

func copyHeld(ctx context.Context, main, dir string, homes []string) bool {
	changed, err := copyChanged(ctx, dir)
	if err != nil || changed {
		return false
	}
	refs, err := copyRefs(ctx, main, dir)
	if err != nil || len(refs) > 0 {
		return false
	}
	work, err := nestedWork(ctx, main, dir, homes)
	return err == nil && len(work) == 0
}
