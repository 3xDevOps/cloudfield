package assistant

import (
	"context"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memfile"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// StoreMemory is the store's memory as the memory tools and MEMORY.md read
// it.
type StoreMemory struct{ *store.DB }

var (
	_ MemoryStore = StoreMemory{}
	_ MemoryIndex = StoreMemory{}
)

// changeWhat names a stored change as the delta block does; a change
// missing here, such as a share, is not news to the Assistant.
var changeWhat = map[string]string{
	memstore.ChangeCreate:    memfile.ChangeAdded,
	memstore.ChangeKeep:      memfile.ChangeAdded,
	memstore.ChangeEdit:      memfile.ChangeUpdated,
	memstore.ChangeRestore:   memfile.ChangeUpdated,
	memstore.ChangeRetire:    memfile.ChangeRetired,
	memstore.ChangeExpire:    memfile.ChangeRetired,
	memstore.ChangeSupersede: memfile.ChangeRetired,
	memstore.PurgeForget:     memfile.ChangeForgotten,
	memstore.PurgeDrop:       memfile.ChangeForgotten,
	memstore.PurgeReplay:     memfile.ChangeForgotten,
}

func (m StoreMemory) MemoryChangesSince(ctx context.Context, member domain.MemberID, t time.Time) ([]memfile.Change, error) {
	stored, err := m.DB.MemoryChangesSince(ctx, member, t)
	if err != nil {
		return nil, err
	}
	out := make([]memfile.Change, 0, len(stored))
	for _, c := range stored {
		what, ok := changeWhat[c.Change]
		if !ok {
			continue
		}
		ch := memfile.Change{What: what, At: c.At}
		if what != memfile.ChangeForgotten {
			ch.Entry = c.Entry
		}
		out = append(out, ch)
	}
	return out, nil
}

// MemoryRules are the member's active rules, held ones included; MEMORY.md
// decides which of them fit.
func (m StoreMemory) MemoryRules(ctx context.Context, member domain.MemberID) ([]memfile.Rule, error) {
	rules, _, err := m.RulesForMemory(ctx, member, time.Now().UTC())
	return rules, err
}
