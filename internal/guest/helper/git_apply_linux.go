package helper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// applyIndexName is the index ApplyTree has git stage in, inside the
// checkout's git directory, where its owner can write. It is removed when
// the call ends, and is never the checkout's own index.
const applyIndexName = "cloudfield-apply-index"

// ApplyTree writes the files of a tree over a checkout that is as its head
// has it, as the checkout's owner. The engine reads the checkout before
// and after with its snapshot lock held, so nothing of the helper's stages
// or snapshots it in between. The checkout's filesystem is synced before
// the call is answered, also where the files were the tree's already: an
// earlier call's sync may not have ended.
func (s *gitService) ApplyTree(ctx context.Context, req *guestpb.ApplyTreeRequest) (*guestpb.ApplyTreeReply, error) {
	key, head, tree := req.GetKey(), req.GetHead(), req.GetTree()
	if _, err := s.workspace(key); err != nil {
		return nil, err
	}
	dir := s.target(key)
	err := s.engine.ApplyCheckoutTree(fromOldServer(ctx), domain.RunID(key), head, tree, func() error {
		return writeTreeFiles(ctx, dir, head, tree)
	})
	if err == nil {
		err = s.syncFS(dir)
	}
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "apply tree to checkout %s: %v", key, err)
	}
	return &guestpb.ApplyTreeReply{}, nil
}

// writeTreeFiles makes the files of dir, which are head's, tree's: git merges
// head and tree in an index of its own, seeded from head and refreshed
// against the files, and writes what differs. Git refuses a file that is
// not as head has it. It writes over an ignored file without asking, so a
// tree with a path at, under or above an ignored file or directory is
// refused before anything is written, as is a tree with a submodule: its
// files are another repository's.
func writeTreeFiles(ctx context.Context, dir, head, tree string) error {
	entries, err := ownerGitOutput(ctx, dir, nil, "ls-tree", "-r", "-z", tree)
	if err != nil {
		return err
	}
	// files is each path of the tree, and above each directory over one.
	files, above := map[string]bool{}, map[string]bool{}
	for entry := range strings.SplitSeq(entries, "\x00") {
		meta, name, ok := strings.Cut(entry, "\t")
		if !ok {
			continue
		}
		if strings.HasPrefix(meta, "160000 ") {
			return errors.New("the tree holds a submodule")
		}
		files[name] = true
		for at := path.Dir(name); at != "."; at = path.Dir(at) {
			above[at] = true
		}
	}
	gitDir, err := ownerGitOutput(ctx, dir, nil, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	index := filepath.Join(strings.TrimSpace(gitDir), applyIndexName)
	clear := func() error {
		return errors.Join(removeIfThere(index), removeIfThere(index+".lock"))
	}
	if err = clear(); err != nil {
		return err
	}
	env := []string{"GIT_INDEX_FILE=" + index}
	write := func() error {
		for _, args := range [][]string{{"read-tree", head}, {"update-index", "-q", "--refresh"}} {
			if _, runErr := ownerGitEnv(ctx, dir, env, nil, args...); runErr != nil {
				return runErr
			}
		}
		ignored, listErr := ownerGitEnv(ctx, dir, env, nil, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
		if listErr != nil {
			return listErr
		}
		for name := range strings.SplitSeq(ignored, "\x00") {
			name = strings.TrimSuffix(name, "/")
			if name == "" {
				continue
			}
			under := false
			for at := path.Dir(name); at != "."; at = path.Dir(at) {
				under = under || files[at]
			}
			if files[name] || above[name] || under {
				return fmt.Errorf("an ignored file is in the way of the tree at %q", name)
			}
		}
		_, mergeErr := ownerGitEnv(ctx, dir, env, nil, "read-tree", "-m", "-u", head, tree)
		return mergeErr
	}
	return errors.Join(write(), clear())
}

func removeIfThere(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
