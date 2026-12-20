package store

import (
	"context"
	"fmt"
)

// AssistantMemoryUsed reports whether any entry, rule or conversation mark
// exists. Only a server with -assistant-memory on writes them, so on one
// where it was never on this is false.
func (d *DB) AssistantMemoryUsed(ctx context.Context) (bool, error) {
	var used bool
	err := d.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM assistant_memory) OR EXISTS (SELECT 1 FROM member_rules)
		OR EXISTS (SELECT 1 FROM assistant_sessions WHERE memory_read_session <> '' OR private_read_session <> '')`).Scan(&used)
	if err != nil {
		return false, fmt.Errorf("store: whether the Assistant's memory was used: %w", err)
	}
	return used, nil
}
