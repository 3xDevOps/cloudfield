package overlap

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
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
	results map[pair]*comparison
}

type comparison struct {
	done     chan struct{}
	findings map[string]string
}

func NewChecker(index *Index, compare Compare) *Checker {
	return &Checker{index: index, compare: compare, slots: make(chan struct{}, 2), results: make(map[pair]*comparison)}
}

// Risks returns nil while checking or busy. A completed check with no
// finding means unknown, not a successful merge. Results are immutable.
func (c *Checker) Risks(ctx context.Context, a, b domain.RunID) map[string]string {
	if b < a {
		a, b = b, a
	}
	c.index.mu.Lock()
	left, right := c.index.state[a], c.index.state[b]
	if left == nil || right == nil || !left.live || !right.live || left.workspace == "" || left.workspace != right.workspace {
		c.index.mu.Unlock()
		return map[string]string{}
	}
	l, r := *left, *right
	c.index.mu.Unlock()
	if l.base == "" || l.base != r.base || l.tree == "" || r.tree == "" {
		return map[string]string{}
	}
	key := pair{a, b, l.base, l.tree, r.tree, l.revision, r.revision}
	c.mu.Lock()
	check := c.results[key]
	if check == nil && ctx.Err() == nil {
		select {
		case c.slots <- struct{}{}:
			if len(c.results) >= 256 {
				clear(c.results)
			}
			check = &comparison{done: make(chan struct{})}
			c.results[key] = check
			// A short hook deadline must not restart the same comparison
			// on every call. Finish it once, with its own bounded deadline.
			go c.check(key, l.files, r.files, check)
		default:
		}
	}
	c.mu.Unlock()
	if check == nil {
		return nil
	}
	select {
	case <-check.done:
		return check.findings
	case <-ctx.Done():
		// A previous peer may have spent the budget. Still use ready results.
		select {
		case <-check.done:
			return check.findings
		default:
			return nil
		}
	}
}

func (c *Checker) check(key pair, left, right map[string]string, check *comparison) {
	defer close(check.done)
	defer func() { <-c.slots }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if len(left) > len(right) {
		left, right = right, left
	}
	var shared []string
	for path := range left {
		if _, ok := right[path]; ok {
			shared = append(shared, path)
		}
	}
	slices.Sort(shared)
	verified, err := c.compare(ctx, key.a, key.b, key.base, key.left, key.right, shared)
	if err != nil {
		slog.Debug("overlap: compare snapshots", "left", key.a, "right", key.b, "error", err)
		c.mu.Lock()
		if c.results[key] == check {
			delete(c.results, key)
		}
		c.mu.Unlock()
		return
	}
	if verified == nil {
		verified = make(map[string]string)
	}
	check.findings = verified
}
