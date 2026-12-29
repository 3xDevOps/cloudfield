package vm

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// cacheTrimTimeout bounds a trim, which walks the whole Go build cache.
const cacheTrimTimeout = time.Minute

var _ runtime.CacheTrimRuntime = (*Runtime)(nil)

func (r *Runtime) TrimCache(ctx context.Context, id runtime.ID, keepBytes int64) error {
	if v, ok := r.onHost(id); ok {
		return v.notHere("trim the cache of")
	}
	key, ok := vmKey(id)
	if !ok {
		return fmt.Errorf("vm runtime: %s is not a VM", id)
	}
	return r.vms.trimCache(ctx, key, keepBytes)
}

// trimCache refuses a VM whose vCPUs are stopped, whose guest would answer
// only after its next wake.
func (e *engine) trimCache(ctx context.Context, key string, keepBytes int64) error {
	if _, err := e.requireRunning(ctx, key, "trim the cache of"); err != nil {
		return err
	}
	if e.halted(ctx, key) {
		return fmt.Errorf("vm runtime: trim the cache of VM %s: it is halted", key)
	}
	h, err := e.helper(key)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, cacheTrimTimeout)
	defer cancel()
	if err = h.TrimCache(ctx, uint64(max(keepBytes, 0))); err != nil && !errors.Is(err, errors.ErrUnsupported) {
		return fmt.Errorf("vm runtime: trim the cache of VM %s: %w", key, err)
	}
	return nil
}
