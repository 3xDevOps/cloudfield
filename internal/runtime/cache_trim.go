package runtime

import "context"

// CacheTrimRuntime runs containers whose tool caches are on a disk of their
// own. TrimCache has the container delete the least recently used Go build
// cache entries on that disk until it holds keepBytes; an entry used in the
// last 2 hours stays. A guest from before the call trims nothing and
// reports no error.
type CacheTrimRuntime interface {
	TrimCache(ctx context.Context, id ID, keepBytes int64) error
}
