package helper

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *gitService) Switch(ctx context.Context, req *guestpb.SwitchRequest) (*guestpb.SwitchReply, error) {
	c := req.GetCheckout()
	ws, err := s.workspace(c.GetKey())
	if err != nil {
		return nil, err
	}
	id := guest.Checkout{Key: c.GetKey(), Workspace: string(ws), Branch: c.GetBranch(), Base: c.GetBase(), BaseBranch: c.GetBaseBranch()}
	var steps bootSteps
	if err = s.switchCheckout(ctx, id, req.GetFrom(), &steps); err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "switch checkout %s: %v", id.Key, err)
	}
	go s.syncSwitched(id.Key)
	return &guestpb.SwitchReply{Steps: steps.list()}, nil
}

// switchSyncBound is how long a switched checkout's sync may take before
// the helper says so. The kernel has written the same data back by then.
const switchSyncBound = 30 * time.Second

// syncSwitched writes what a switch left in the page cache to the
// checkout's disk: the objects Install stored unsynced, the files, the
// index and the refs. The session is a person's by then, and a VM that
// stops without a clean shutdown before the kernel writes them back, up to
// 30 seconds later, can keep refs that name missing or empty objects. The
// Switch reply does not wait for it.
func (s *gitService) syncSwitched(key string) {
	at := time.Now()
	done := make(chan error, 1)
	go func() { done <- s.syncFS(s.target(key)) }()
	select {
	case err := <-done:
		if err != nil {
			slog.Warn("guest: sync the switched checkout to disk", "checkout", key, "error", err)
			return
		}
		slog.Info("guest: synced the switched checkout to disk", "checkout", key, "took", time.Since(at))
	case <-time.After(switchSyncBound):
		slog.Warn("guest: the switched checkout's sync to disk is still running", "checkout", key, "after", switchSyncBound)
	}
}

// syncFilesystem syncs only the filesystem dir is on: sync(2) would also
// write every other disk and wait on a frozen root.
func syncFilesystem(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return unix.Syncfs(int(f.Fd()))
}

// switchCheckout leaves id's checkout as its first boot at id.Base would
// have: every file, the index, HEAD and the branch from that commit, and
// nothing recorded of the commit it was at. Only a checkout that is exactly
// the commit from can become that, so anything else in it is refused.
func (s *gitService) switchCheckout(ctx context.Context, id guest.Checkout, from string, steps *bootSteps) error {
	dir, at := s.target(id.Key), time.Now()
	git := func(args ...string) (string, error) {
		out, err := ownerGitOutput(ctx, dir, nil, args...)
		return strings.TrimSpace(out), err
	}
	branch, err := git("symbolic-ref", "HEAD")
	if err != nil {
		return err
	}
	head, err := git("rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if branch != "refs/heads/"+id.Branch || head != from {
		return fmt.Errorf("it is on %s at %s, not on %s at %s", branch, head, id.Branch, from)
	}
	if base, baseErr := git("rev-parse", "--verify", "--end-of-options", id.Base+"^{commit}"); baseErr != nil || base != id.Base {
		return fmt.Errorf("%q is not a commit it holds: %v", id.Base, baseErr)
	}
	at = steps.end("head", at)
	written, err := git("status", "--porcelain", "--ignored", "--untracked-files=all")
	if err != nil {
		return err
	}
	if written != "" {
		lines := strings.SplitN(written, "\n", 6)
		return fmt.Errorf("it holds files a new checkout would not: %s", strings.Join(lines[:min(len(lines), 5)], ", "))
	}
	at = steps.end("status", at)
	changed, err := git("diff", "--name-only", "--no-renames", "-z", from, id.Base)
	if err != nil {
		return err
	}
	at = steps.end("diff", at)
	if err = s.engine.ForgetCheckoutHistory(ctx, domain.RunID(id.Key)); err != nil {
		return err
	}
	at = steps.end("forget", at)
	if _, err = git("checkout", "--quiet", "-B", id.Branch, id.Base); err != nil {
		return err
	}
	at = steps.end("checkout", at)
	reconverted, err := reconvert(git, changed, id.Base)
	if err != nil {
		return err
	}
	if reconverted {
		at = steps.end("attributes", at)
	}
	if id.BaseBranch != "" {
		if _, err = git("update-ref", "refs/remotes/origin/"+id.BaseBranch, id.Base); err != nil {
			return err
		}
	}
	// A spare an earlier release's helper first booted names its keys cloudfield.*.
	baseKey := "cloudfield.base"
	if _, oldErr := git("config", "--get", "cloudfield.base"); oldErr == nil {
		baseKey = "cloudfield.base"
	}
	if _, err = git("config", baseKey, id.Base); err != nil {
		return err
	}
	if err = s.engine.AdoptCheckout(id); err != nil {
		return err
	}
	at = steps.end("identity", at)
	err = s.engine.WatchCheckout(ctx, domain.WorkspaceID(id.Workspace), domain.RunID(id.Key))
	steps.end("watch", at)
	return err
}

// reconvert writes every file of the checkout git runs in again, from the
// commit to it was just checked out at, when a .gitattributes is among
// changed, the NUL-separated files that differ from the commit it was at:
// git writes again only the files whose content differs, so one whose
// attributes alone changed would keep the old conversion. It reports
// whether it did.
func reconvert(git func(args ...string) (string, error), changed, to string) (bool, error) {
	for name := range strings.SplitSeq(changed, "\x00") {
		if path.Base(name) != ".gitattributes" {
			continue
		}
		for _, args := range [][]string{{"read-tree", "--empty"}, {"read-tree", "--reset", "-u", to}} {
			if _, err := git(args...); err != nil {
				return false, err
			}
		}
		return true, nil
	}
	return false, nil
}
