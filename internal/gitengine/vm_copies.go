package gitengine

import (
	"context"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// CollectCopies has the guest commit the files of every working copy of
// run's VM checkout, with message by author, and the checkout take the
// copies' commits, before the session's final commit
// (engineering/vm-guest.md#working-copies). A copy it cannot collect stays
// on the checkout's disk, and the check for work a commit cannot carry names
// it. A checkout that is not in a VM has no copies.
func (e *Engine) CollectCopies(ctx context.Context, run domain.RunID, message string, author domain.GitIdentity) error {
	meta, err := e.readRunMeta(run)
	if errors.Is(err, ErrRunMetadataNotFound) || err == nil && (!meta.VM || meta.Spare) {
		return nil
	}
	if err != nil {
		return err
	}
	g, err := e.vmGit(ctx, run)
	if err != nil {
		return err
	}
	name, email := committerName, committerEmail
	if author.Name != "" && author.Email != "" {
		name, email = author.Name, author.Email
	}
	return g.CollectCopies(ctx, string(run), message, name, email)
}
