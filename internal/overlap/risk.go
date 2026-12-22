package overlap

import (
	"context"
	"log/slog"
	"slices"
	"sync"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// A comparison is advisory. It never changes the overlap set used for
// authorization. Only the checked snapshot stores can establish a conflict.
type Compare func(context.Context, domain.RunID, domain.RunID, string, string, string, []string) (map[string]string, error)

type pair struct {
	a, b                        domain.RunID
	base, left, right           string
	leftRevision, rightRevision uint64
}

// Checker shares a bounded number of snapshot results across the two
// sessions and their hooks. Never run Git while holding the index lock.
type Checker struct {
	index   *Index
	compare Compare
	slots   chan struct{}
	mu      sync.Mutex
	results map[pair]map[string]string
}

func NewChecker(index *Index, compare Compare) *Checker {
	return &Checker{index: index, compare: compare, slots: make(chan struct{}, 2), results: make(map[pair]map[string]string)}
}

// Risks returns findings for shared files only. No finding means unknown,
// not a successful merge. Both directions use the same snapshot order.
func (c *Checker) Risks(ctx context.Context, a, b domain.RunID) map[string]string {
	if b < a {
		a, b = b, a
	}
	c.index.mu.Lock()
	left, right := c.index.state[a], c.index.state[b]
	if left == nil || right == nil || !left.live || !right.live || left.workspace == "" || left.workspace != right.workspace {
		c.index.mu.Unlock()
		return nil
	}
	l, r := *left, *right
	c.index.mu.Unlock()
	key := pair{a, b, l.base, l.tree, r.tree, l.revision, r.revision}
	comparable := l.base != "" && l.base == r.base && l.tree != "" && r.tree != ""
	if comparable {
		c.mu.Lock()
		result, found := c.results[key]
		c.mu.Unlock()
		if found {
			return result
		}
	}
	// Use the whole intersection, not a sampled event. Structural changes
	// are actionable even without a comparable patch.
	if len(l.files) > len(r.files) {
		l.files, r.files = r.files, l.files
	}
	result := make(map[string]string)
	var shared []string
	for path, x := range l.files {
		y, ok := r.files[path]
		if !ok {
			continue
		}
		if x == "added" && y == "added" || x == "deleted" && y == "modified" || y == "deleted" && x == "modified" {
			result[path] = "warning"
		}
		if comparable {
			shared = append(shared, path)
		}
	}
	if len(shared) == 0 || ctx.Err() != nil {
		return result
	}
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	default:
		return result
	}
	slices.Sort(shared)
	verified, err := c.compare(ctx, a, b, key.base, key.left, key.right, shared)
	for path, risk := range verified {
		result[path] = risk
	}
	if err != nil {
		slog.Debug("overlap: compare snapshots", "left", a, "right", b, "error", err)
		return result
	}
	c.mu.Lock()
	if len(c.results) >= 256 {
		clear(c.results)
	}
	c.results[key] = result
	c.mu.Unlock()
	return result
}
