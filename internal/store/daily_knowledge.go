package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// RefuseEqualKnowledge refuses rule item, not yet stored, as CreateKnowledge
// would: when its text, directive flag and scope equal an active rule's, or
// a proposal its author wrote from the same session. It writes nothing.
func (d *DB) RefuseEqualKnowledge(ctx context.Context, item *KnowledgeItem) error {
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("store: look for an equal rule: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	reachOf := item.Current.RunID
	if item.ScopeKind == KnowledgeScopeRun {
		reachOf = domain.RunID(item.ScopeRef)
	}
	reach, err := runReach(ctx, tx, reachOf)
	if err != nil {
		return err
	}
	if reach == nil {
		return fmt.Errorf("%w: session %s", ErrNotFound, reachOf)
	}
	return refuseEqualRule(ctx, tx, item, reach, "", true)
}
