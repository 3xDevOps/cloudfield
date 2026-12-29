package runtime

import (
	"context"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// CopyRuntime runs sandboxes whose primary checkout can have working
// copies: clones of the checkout on its own disk
// (engineering/vm-guest.md#working-copies). A refusal of the guest's is a
// *guest.CopyRefusal.
type CopyRuntime interface {
	// CanCopy reports whether id's checkout disk can make copies.
	CanCopy(ctx context.Context, id ID) (bool, error)
	AddCopy(ctx context.Context, id ID, name, branch string) (guest.Copy, error)
	ListCopies(ctx context.Context, id ID) ([]guest.Copy, error)
	RemoveCopy(ctx context.Context, id ID, name string, discard bool) ([]guest.KeptBranch, error)
}
