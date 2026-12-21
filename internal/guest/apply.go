package guest

import (
	"context"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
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
