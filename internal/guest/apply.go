package guest

import (
	"context"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// ApplyTree writes the files of tree, which Install brought, over the
// checkout of key, which is at head with its index and its files as head
// has them. HEAD, the refs and the index stay as they are. A checkout whose
// files are tree's already is left alone, and any other is refused.
func (g *Git) ApplyTree(ctx context.Context, key, head, tree string) error {
	if _, err := g.api.ApplyTree(ctx, &guestpb.ApplyTreeRequest{Key: key, Head: head, Tree: tree}); err != nil {
		return gitErr("apply tree", key, err)
	}
	return nil
}

// ErrGuestRestoreOutdated reports a VM whose guest predates RestoreTree.
var ErrGuestRestoreOutdated = errors.New("this session's VM runs a guest older than the Cloudfield server, which cannot restore the checkout's files. " +
	"The work is not lost: close the session and relaunch it, so its VM boots the current guest")

// RestoreTree brings the checkout's files from the tree from to the tree to,
// as the server's RestoreFiles does for a checkout on its own disk, or with
// plan answers what its PlanRestore does.
func (g *Git) RestoreTree(ctx context.Context, key, from, to string, plan bool) (before, after string, err error) {
	reply, err := g.api.RestoreTree(ctx, &guestpb.RestoreTreeRequest{Key: key, From: from, To: to, Plan: plan})
	return reply.GetBefore(), reply.GetAfter(), newerCallErr("restore files", key, err, ErrGuestRestoreOutdated)
}
