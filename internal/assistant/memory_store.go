package assistant

import (
	"context"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memfile"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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

// ruleChangeWhat names a stored change of a rules/ entry: the rule's
// words now apply, or no longer do.
var ruleChangeWhat = map[string]string{
	memstore.ChangeCreate:    memfile.ChangeRuleAdded,
	memstore.ChangeOn:        memfile.ChangeRuleAdded,
	memstore.ChangeOff:       memfile.ChangeRuleOff,
	memstore.ChangeRetire:    memfile.ChangeRuleOff,
	memstore.ChangeExpire:    memfile.ChangeRuleOff,
	memstore.ChangeSupersede: memfile.ChangeRuleOff,
}

func (m StoreMemory) MemoryChangesSince(ctx context.Context, member domain.MemberID, t time.Time) ([]memfile.Change, error) {
	stored, err := m.DB.MemoryChangesSince(ctx, member, t)
	if err != nil {
		return nil, err
	}
	var active map[string]memfile.Rule
	out := make([]memfile.Change, 0, len(stored))
	for _, c := range stored {
		what, ok := changeWhat[c.Change]
		if c.Entry.Kind == memstore.KindRule && what != memfile.ChangeForgotten {
			what, ok = ruleChangeWhat[c.Change]
		}
		if !ok {
			continue
		}
		ch := memfile.Change{What: what, At: c.At}
		switch what {
		case memfile.ChangeForgotten:
		case memfile.ChangeRuleAdded:
			if active == nil {
				if active, err = m.activeRules(ctx, member); err != nil {
					return nil, err
				}
			}
			if ch.Rule, ok = active[c.Entry.Path()]; !ok {
				continue
			}
		case memfile.ChangeRuleOff:
			ch.Rule = memfile.Rule{Path: c.Entry.Path()}
		default:
			ch.Entry = c.Entry
		}
		out = append(out, ch)
	}
	return out, nil
}

// activeRules are the member's active rules with words, by entry path.
func (m StoreMemory) activeRules(ctx context.Context, member domain.MemberID) (map[string]memfile.Rule, error) {
	rules, err := m.MemoryRules(ctx, member)
	if err != nil {
		return nil, err
	}
	out := make(map[string]memfile.Rule, len(rules))
	for _, r := range rules {
		if r.Path != "" {
			out[r.Path] = r
		}
	}
	return out, nil
}

// MemoryRules are the member's active rules, held ones included; MEMORY.md
// decides which of them fit.
func (m StoreMemory) MemoryRules(ctx context.Context, member domain.MemberID) ([]memfile.Rule, error) {
	rules, _, err := m.RulesForMemory(ctx, member, time.Now().UTC())
	return rules, err
}
