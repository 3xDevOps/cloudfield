package guest

import (
	"context"
	"regexp"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var copyName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// ValidCopyName reports whether name is one a working copy may have: 1 to
// 32 lowercase letters, digits and -, starting with a letter or digit.
func ValidCopyName(name string) bool { return copyName.MatchString(name) }

// Copy is a working copy of a session's checkout
// (engineering/vm-guest.md#working-copies), as untrusted as everything the
// VM sends. Broken says why it could not be read.
type Copy struct {
	Name, Path, Branch, Head, Broken string
	Uncommitted                      bool
	OwnBytes                         uint64
}

// KeptBranch is a commit of a removed copy that its checkout took: what the
// copy held it as (Branch), and where the checkout keeps it (Ref).
type KeptBranch struct{ Branch, Ref, Commit string }

// CopyRefusal is a call on working copies the guest refused, in its words:
// Code is the gRPC code it refused with.
type CopyRefusal struct {
	Code    codes.Code
	Message string
}

func (r *CopyRefusal) Error() string { return r.Message }

// copyErr is err of a call on key's working copies: a CopyRefusal where the
// guest refused, else as gitErr has it.
func copyErr(op, key string, err error) error {
	switch st := status.Convert(err); st.Code() {
	case codes.InvalidArgument, codes.NotFound, codes.AlreadyExists, codes.FailedPrecondition:
		return &CopyRefusal{Code: st.Code(), Message: truncate(st.Message())}
	}
	return gitErr(op, key, err)
}

func copyOf(c *guestpb.Copy) Copy {
	return Copy{
		Name: truncate(c.GetName()), Path: truncate(c.GetPath()), Branch: truncate(c.GetBranch()), Head: truncate(c.GetHead()),
		Broken: truncate(c.GetBroken()), Uncommitted: c.GetUncommitted(), OwnBytes: c.GetOwnBytes(),
	}
}

// AddCopy makes copy name of key's checkout, on branch, or on a branch
// named after the checkout's and the copy when branch is empty.
func (g *Git) AddCopy(ctx context.Context, key, name, branch string) (Copy, error) {
	reply, err := g.api.CopyAdd(ctx, &guestpb.CopyAddRequest{Key: key, Name: name, Branch: branch})
	if err != nil {
		return Copy{}, copyErr("copy add", key, err)
	}
	return copyOf(reply), nil
}

// ListCopies lists the working copies of key's checkout and reports whether
// its disk can make them; namesOnly reads none of them. A guest older than
// the call has none and can make none.
func (g *Git) ListCopies(ctx context.Context, key string, namesOnly bool) (clones bool, copies []Copy, err error) {
	reply, err := g.api.CopyList(ctx, &guestpb.CopyListRequest{Key: key, NamesOnly: namesOnly})
	if status.Code(err) == codes.Unimplemented {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, copyErr("copy list", key, err)
	}
	for _, c := range reply.GetCopies() {
		copies = append(copies, copyOf(c))
	}
	return reply.GetClones(), copies, nil
}

// RemoveCopy keeps the commits of copy name in key's checkout and deletes
// the copy, refusing one with uncommitted files unless discard is set.
func (g *Git) RemoveCopy(ctx context.Context, key, name string, discard bool) ([]KeptBranch, error) {
	reply, err := g.api.CopyRemove(ctx, &guestpb.CopyRemoveRequest{Key: key, Name: name, Discard: discard})
	if err != nil {
		return nil, copyErr("copy remove", key, err)
	}
	kept := make([]KeptBranch, len(reply.GetKept()))
	for i, k := range reply.GetKept() {
		kept[i] = KeptBranch{Branch: truncate(k.GetBranch()), Ref: truncate(k.GetRef()), Commit: truncate(k.GetCommit())}
	}
	return kept, nil
}

// CollectCopies commits the files of every working copy of key's checkout,
// with message by the author named, and keeps their commits in the
// checkout. A guest older than the call has no copies.
func (g *Git) CollectCopies(ctx context.Context, key, message, name, email string) error {
	_, err := g.api.CopyCollect(ctx, &guestpb.CopyCollectRequest{Key: key, Message: message, AuthorName: name, AuthorEmail: email})
	if status.Code(err) == codes.Unimplemented {
		return nil
	}
	if err != nil {
		return gitErr("copy collect", key, err)
	}
	return nil
}
