package assistant

import (
	"context"
	"fmt"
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
	loaded, left, _, err := m.DB.RulesForMemory(ctx, member, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	out := make([]memfile.Rule, 0, len(loaded)+len(left))
	for _, r := range append(loaded, left...) {
		fr := memfile.Rule{ID: r.ID, Enforced: r.Enforcement == "enforced", Held: r.Held, FromPreference: r.FromPreference,
			Words: r.Words, Workspace: r.Workspace, SaidAt: r.SaidAt, Reason: r.Reason, ReasonBy: r.ReasonBy}
		if r.UntilAt != nil {
			fr.UntilAt = *r.UntilAt
		}
		if r.UntilEvent != "" {
			u, perr := memstore.ParseUntilEvent(r.UntilEvent)
			if perr != nil {
				return nil, fmt.Errorf("assistant: rule %s: %w", r.ID, perr)
			}
			fr.UntilEvent = &u
		}
		if r.EntryID != "" {
			e, gerr := m.DB.GetMemoryEntry(ctx, member, r.EntryID, memstore.AudiencePage)
			if gerr != nil {
				return nil, fmt.Errorf("assistant: rule %s: %w", r.ID, gerr)
			}
			fr.Path = e.Path()
		}
		out = append(out, fr)
	}
	return out, nil
}
