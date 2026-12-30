package helper

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// slotPaths are where the git service finds the helpers: the records only
// PID 1 writes, the checkouts' disks and the trees.
type slotPaths struct {
	records string
	disks   string
	trees   string
}

// A helper's tree is a linked worktree of a repository of the helper's own
// (engineering/vm-guest.md#helpers). Nothing of the helper writes the
// checkout it was cut from: the repository reads that checkout's objects
// in a copy made of hard links, which a later repack or prune in the
// checkout leaves whole, and the git service alone moves the checkout's
// copy of the helper's branch, when it cuts the tree and when it parks it.

// recordedTree finds key's tree in the records, for the life of its helper
// that ref names. Its caller holds s.cutting, so the record it reads is the
// one its cut or park works on.
func (s *gitService) recordedTree(key string, ref *guestpb.HelperRef) (slotRecord, slotTree, error) {
	if s.slots.records == "" {
		return slotRecord{}, slotTree{}, status.Error(codes.FailedPrecondition, "this guest was booted without helpers")
	}
	recs, err := readSlotRecords(s.slots.records)
	if err != nil {
		return slotRecord{}, slotTree{}, status.Errorf(codes.Internal, "read the helpers: %v", err)
	}
	for _, rec := range recs {
		if i := slices.IndexFunc(rec.Trees, func(t slotTree) bool { return t.Key == key }); i >= 0 {
			if rec.Run != ref.GetRunId() || rec.Generation != ref.GetGeneration() || rec.Incarnation != ref.GetIncarnation() {
				return slotRecord{}, slotTree{}, status.Errorf(codes.FailedPrecondition, "tree %q belongs to helper %s, generation %d, incarnation %s", key, rec.Run, rec.Generation, rec.Incarnation)
			}
			return rec, rec.Trees[i], nil
		}
	}
	return slotRecord{}, slotTree{}, status.Errorf(codes.NotFound, "no helper has a tree %q", key)
}

func (s *gitService) Cut(ctx context.Context, req *guestpb.CutRequest) (*guestpb.CutReply, error) {
	s.cutting.Lock()
	defer s.cutting.Unlock()
	rec, tree, err := s.recordedTree(req.GetKey(), req.GetHelper())
	if err != nil {
		return nil, err
	}
	if rec.State != slotActive {
		return nil, status.Errorf(codes.FailedPrecondition, "helper %s is %s", rec.Run, rec.State)
	}
	marker := cutPath(s.slots.records, rec.Run, tree.Key)
	if _, statErr := os.Stat(marker); statErr == nil {
		return &guestpb.CutReply{}, nil
	}
	if err = s.cut(ctx, rec, tree); err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "cut tree %s: %v", tree.Key, err)
	}
	if err = replaceAtomically(marker, []byte(tree.Commit)); err != nil {
		return nil, status.Errorf(codes.Internal, "record that tree %s is cut: %v", tree.Key, err)
	}
	return &guestpb.CutReply{}, nil
}

// cut makes the tree from nothing: no process of the helper ran in it yet,
// so what an earlier cut left half made is removed.
func (s *gitService) cut(ctx context.Context, rec slotRecord, tree slotTree) error {
	parent, shown, disk := s.target(tree.ParentKey), tree.shown(s.slots.trees), tree.disk(s.slots.disks)
	ref := "refs/heads/" + tree.Branch
	if err := ownerGit(ctx, parent, nil, "check-ref-format", ref); err != nil {
		return err
	}
	if err := ownerGit(ctx, parent, nil, "cat-file", "-e", tree.Commit+"^{commit}"); err != nil {
		return fmt.Errorf("checkout %s does not hold commit %s: %w", tree.ParentKey, tree.Commit, err)
	}
	// The checkout's copy of the branch keeps the commit from a prune there
	// and the name from another use, until the tree is parked onto it.
	given := branchPath(s.slots.records, rec.Run, tree.Key)
	if _, err := os.Stat(given); err != nil {
		// A cut that stopped right after this made the branch itself.
		if err = ownerGit(ctx, parent, nil, "update-ref", ref, tree.Commit, ""); err != nil {
			at, _ := ownerGitOutput(ctx, parent, nil, "rev-parse", "--verify", "--quiet", ref)
			if strings.TrimSpace(at) != tree.Commit {
				return fmt.Errorf("checkout %s already has a branch %s: %w", tree.ParentKey, tree.Branch, err)
			}
		}
		if err = replaceAtomically(given, []byte(tree.Commit)); err != nil {
			return err
		}
	}
	for _, sub := range []string{treeFiles, treeGit, treeObjects} {
		entries, err := os.ReadDir(filepath.Join(disk, sub))
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err = os.RemoveAll(filepath.Join(disk, sub, entry.Name())); err != nil {
				return err
			}
		}
	}
	if err := copyObjects(s.slots.disks, tree); err != nil {
		return fmt.Errorf("copy the objects of checkout %s: %w", tree.ParentKey, err)
	}
	git, files := filepath.Join(shown, treeGit), filepath.Join(shown, treeFiles)
	if err := ownerGit(ctx, git, nil, "init", "--bare", "--quiet", "--initial-branch="+gitengine.PreparedBranch); err != nil {
		return err
	}
	// The repository is its owner's to write already, so the guest writes
	// beneath it through no link that leaves it.
	own, err := os.OpenRoot(filepath.Join(disk, treeGit))
	if err != nil {
		return err
	}
	defer func() { _ = own.Close() }()
	const alternates = "objects/info/alternates"
	if err = own.WriteFile(alternates, []byte(filepath.Join(shown, treeObjects)+"\n"), 0o644); err == nil {
		err = own.Lchown(alternates, rec.UID, rec.GID)
	}
	if err != nil {
		return err
	}
	if origin, originErr := ownerGitOutput(ctx, parent, nil, "remote", "get-url", "origin"); originErr == nil {
		if err = ownerGit(ctx, git, nil, "remote", "add", "origin", strings.TrimSpace(origin)); err != nil {
			return err
		}
	}
	if err = ownerGit(ctx, git, nil, "worktree", "add", "--quiet", "-b", tree.Branch, files, tree.Commit); err != nil {
		return err
	}
	// Git noted where the git service sees the worktree. Its helper sees it
	// where the session sees the checkout, and git there reads this file.
	return own.WriteFile(path.Join("worktrees", treeFiles, "gitdir"), []byte(filepath.Join(tree.Target, ".git")+"\n"), 0o644)
}

// copyObjects links every object file of the tree's checkout into the
// tree's objects directory. Object files never change once named, so a
// link is a copy that costs no space. Loose objects go first and packs
// last, again while one vanished meanwhile: a repack names its new pack
// before it removes what the pack replaces, so the copy misses no object
// the checkout held throughout.
func copyObjects(disks string, tree slotTree) error {
	root, err := os.OpenRoot(filepath.Join(disks, tree.ParentKey))
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	from := path.Join(gitengine.PreparedDir, ".git", "objects")
	to := path.Join("helpers", tree.Key, treeObjects)
	link := func(dir string) (vanished bool, err error) {
		entries, err := fs.ReadDir(root.FS(), path.Join(from, dir))
		if err != nil {
			return false, err
		}
		if err = root.Mkdir(path.Join(to, dir), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return false, err
		}
		for _, entry := range entries {
			if !entry.Type().IsRegular() || strings.HasPrefix(entry.Name(), "tmp_") {
				continue
			}
			err = root.Link(path.Join(from, dir, entry.Name()), path.Join(to, dir, entry.Name()))
			switch {
			case errors.Is(err, fs.ErrNotExist):
				vanished = true
			case err != nil && !errors.Is(err, fs.ErrExist):
				return false, err
			}
		}
		return vanished, nil
	}
	dirs, err := fs.ReadDir(root.FS(), from)
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		if dir.IsDir() && len(dir.Name()) == 2 {
			if _, err = link(dir.Name()); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	for range 5 {
		vanished, linkErr := link("pack")
		if linkErr != nil && !errors.Is(linkErr, fs.ErrNotExist) {
			return linkErr
		}
		if !vanished {
			return nil
		}
	}
	return errors.New("the checkout's packs kept changing")
}

func (s *gitService) Park(ctx context.Context, req *guestpb.ParkRequest) (*guestpb.ParkReply, error) {
	s.cutting.Lock()
	defer s.cutting.Unlock()
	rec, tree, err := s.recordedTree(req.GetKey(), req.GetHelper())
	if err != nil {
		return nil, err
	}
	if rec.State != slotQuiesced {
		return nil, status.Errorf(codes.FailedPrecondition, "helper %s is %s: quiesce it first", rec.Run, rec.State)
	}
	marker := parkedPath(s.slots.records, rec.Run, tree.Key)
	reply := func(mark parkedMark) *guestpb.ParkReply {
		return &guestpb.ParkReply{Head: mark.Head, Kept: mark.Kept, Dropped: mark.Dropped}
	}
	discard := req.GetDiscard()
	// A park with discard skipped the checks for work outside the branch.
	if parked, readErr := readParked(marker); readErr == nil && parked.Incarnation == rec.Incarnation &&
		parked.Quiesces == rec.Quiesces && (!parked.Discard || discard) {
		return reply(parked), nil
	} else if readErr != nil && !errors.Is(readErr, fs.ErrNotExist) {
		return nil, status.Errorf(codes.Internal, "read %s: %v", marker, readErr)
	}
	mark := parkedMark{}
	// No process ran in a tree that was never cut.
	if _, statErr := os.Stat(cutPath(s.slots.records, rec.Run, tree.Key)); statErr == nil {
		mark, err = s.park(ctx, rec, tree, discard)
		// A park whose call ended says nothing of what the checkout takes:
		// it writes no new marker, so a repeat parks the tree.
		if ctx.Err() == nil && errors.Is(err, errNotTaken) && discard {
			mark, err = parkedMark{Dropped: true}, nil
		}
		if errors.Is(err, errNotTaken) {
			return nil, guest.GitStatus(&guest.GitError{Reason: guest.ReasonCheckoutNotTaken, Message: fmt.Sprintf("park tree %s: %v", tree.Key, err)})
		}
		if err != nil {
			return nil, status.Errorf(codes.FailedPrecondition, "park tree %s: %v", tree.Key, err)
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	mark.Incarnation, mark.Quiesces = rec.Incarnation, rec.Quiesces
	mark.Discard = discard
	if err = writeParked(marker, mark); err != nil {
		return nil, status.Errorf(codes.Internal, "record that tree %s is parked: %v", tree.Key, err)
	}
	return reply(mark), nil
}

// errNotTaken is a park whose checkout did not take the tree's branch: its
// objects, or the ref that names them.
var errNotTaken = errors.New("the checkout did not take the tree's branch")

// keptRef names where a checkout keeps the branch of a helper's tree once
// its own copy of the branch is no longer the helper's to move: a ref of
// this life of the helper, so a later life cut on the same branch leaves it
// alone. Nothing but Park writes below refs/cloudfield/helpers/, and a
// carry of the checkout (gitengine's ListCarry) takes it as it takes any
// ref.
func keptRef(rec slotRecord, branch string) string {
	return "refs/cloudfield/helpers/" + rec.Run + "/" + rec.Incarnation + "/" + branch
}

// park changes nothing of the tree, so a failure keeps all of it for a
// repeat. Without discard it refuses to leave anything behind: files no
// commit holds, and commits the branch does not.
func (s *gitService) park(ctx context.Context, rec slotRecord, tree slotTree, discard bool) (parkedMark, error) {
	parent, shown := s.target(tree.ParentKey), tree.shown(s.slots.trees)
	git, files := filepath.Join(shown, treeGit), filepath.Join(shown, treeFiles)
	ref := "refs/heads/" + tree.Branch
	if !discard {
		changed, err := ownerGitOutput(ctx, files, nil, "status", "--porcelain", "--untracked-files=normal")
		if err != nil {
			return parkedMark{}, err
		}
		if changed != "" {
			return parkedMark{}, errors.New("the tree has uncommitted files")
		}
		apart, err := ownerGitOutput(ctx, files, nil, "rev-list", "--count", "--all", "HEAD", "--not", ref)
		if err != nil {
			return parkedMark{}, err
		}
		if strings.TrimSpace(apart) != "0" {
			return parkedMark{}, fmt.Errorf("the tree holds %s commits its branch %s does not", strings.TrimSpace(apart), tree.Branch)
		}
	}
	head, err := ownerGitOutput(ctx, git, nil, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return parkedMark{}, err
	}
	head = strings.TrimSpace(head)
	given := branchPath(s.slots.records, rec.Run, tree.Key)
	expected, err := os.ReadFile(given)
	if err != nil {
		return parkedMark{}, err
	}
	landing := landingPath(s.slots.records, rec.Run, tree.Key)
	meant, err := os.ReadFile(landing)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return parkedMark{}, err
	}
	keep := func() (parkedMark, error) {
		kept := keptRef(rec, tree.Branch)
		if keepErr := fetchBranch(ctx, parent, git, ref); keepErr != nil {
			return parkedMark{}, fmt.Errorf("%w: %w", errNotTaken, keepErr)
		}
		// A park that stopped after it wrote the ref left it at the commit:
		// that needs no write, which a lock on the ref would refuse.
		if at, symbolic, atErr := refAt(ctx, parent, kept); atErr == nil && at == head && !symbolic {
			return parkedMark{Head: head, Kept: kept}, nil
		}
		// The name may be a symbolic ref in the checkout: the write replaces
		// it and moves nothing it points at.
		if keepErr := ownerGit(ctx, parent, nil, "update-ref", "--no-deref", kept, head); keepErr != nil {
			return parkedMark{}, fmt.Errorf("%w: %w", errNotTaken, keepErr)
		}
		return parkedMark{Head: head, Kept: kept}, nil
	}
	current, _, err := refAt(ctx, parent, ref)
	if err != nil {
		if discard {
			return keep()
		}
		return parkedMark{}, fmt.Errorf("%w: %w", errNotTaken, err)
	}
	if len(meant) > 0 && current == string(meant) {
		// A park stopped after it moved the branch. Recorded before the
		// next move's intent takes this one's place, so a move that fails
		// leaves nothing unknown.
		if err = replaceAtomically(given, meant); err != nil {
			return parkedMark{}, err
		}
		expected = meant
	}
	if current != string(expected) {
		// The checkout moved or removed its copy of the branch: that copy
		// is the session's now, and the tree's commits go beside it.
		return keep()
	}
	if err = replaceAtomically(landing, []byte(head)); err != nil {
		return parkedMark{}, err
	}
	if err = landBranch(ctx, parent, git, ref, head, string(expected)); err != nil {
		if discard {
			return keep()
		}
		return parkedMark{}, fmt.Errorf("%w: %w", errNotTaken, err)
	}
	if err = replaceAtomically(given, []byte(head)); err != nil {
		return parkedMark{}, err
	}
	return parkedMark{Head: head}, os.Remove(landing)
}

// fetchBranch gives parent the objects of ref from the repository git.
func fetchBranch(ctx context.Context, parent, git, ref string) error {
	return ownerGit(ctx, parent, nil,
		"-c", "safe.directory="+git, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", "--no-auto-gc",
		git, ref)
}

// landBranch gives parent the objects of head from the repository git and
// moves parent's ref to head, only from expected: git refuses the move once
// the checkout put the branch elsewhere, so nothing it committed is lost.
func landBranch(ctx context.Context, parent, git, ref, head, expected string) error {
	if err := fetchBranch(ctx, parent, git, ref); err != nil {
		return err
	}
	return ownerGit(ctx, parent, nil, "update-ref", ref, head, expected)
}

// refAt returns the object the ref of exactly that name is at in the
// checkout parent and whether it is a symbolic ref, or "" when the checkout
// has no such ref. Git completes no name here, as it does for a revision.
func refAt(ctx context.Context, parent, ref string) (at string, symbolic bool, err error) {
	out, err := ownerGitOutput(ctx, parent, nil, "for-each-ref", "--format=%(refname) %(objectname) %(symref)", ref)
	if err != nil {
		return "", false, err
	}
	for line := range strings.Lines(out) {
		if fields := strings.Fields(line); len(fields) >= 2 && fields[0] == ref {
			return fields[1], len(fields) > 2, nil
		}
	}
	return "", false, nil
}
