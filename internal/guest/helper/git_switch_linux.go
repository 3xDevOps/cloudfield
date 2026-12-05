package helper

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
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
	return &guestpb.SwitchReply{Steps: steps.list()}, nil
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
	if err = s.engine.ForgetCheckoutHistory(domain.RunID(id.Key)); err != nil {
		return err
	}
	at = steps.end("forget", at)
	if _, err = git("checkout", "--quiet", "-B", id.Branch, id.Base); err != nil {
		return err
	}
	at = steps.end("checkout", at)
	for name := range strings.SplitSeq(changed, "\x00") {
		// git writes again only the files whose content differs, so one
		// whose attributes alone changed would keep the old conversion.
		if path.Base(name) == ".gitattributes" {
			for _, args := range [][]string{{"read-tree", "--empty"}, {"read-tree", "--reset", "-u", id.Base}} {
				if _, err = git(args...); err != nil {
					return err
				}
			}
			at = steps.end("attributes", at)
			break
		}
	}
	if id.BaseBranch != "" {
		if _, err = git("update-ref", "refs/remotes/origin/"+id.BaseBranch, id.Base); err != nil {
			return err
		}
	}
	if _, err = git("config", "aether.base", id.Base); err != nil {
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
